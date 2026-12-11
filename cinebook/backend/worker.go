package main

import (
	"context"
	"errors"
	"log"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const maxEventAttempts = 10

// EventWorker processes stored Razorpay webhook events in the background.
// Events are claimed with FOR UPDATE SKIP LOCKED, so several server instances
// can run workers without handling the same event twice. A failed event is
// retried with exponential backoff (1, 2, 4 … 60 min) up to maxEventAttempts.
type EventWorker struct {
	db     *pgxpool.Pool
	handle func(context.Context, webhookEvent) error
	kick   chan struct{}
}

func NewEventWorker(db *pgxpool.Pool, handle func(context.Context, webhookEvent) error) *EventWorker {
	return &EventWorker{db: db, handle: handle, kick: make(chan struct{}, 1)}
}

// Kick wakes the worker after a new event is stored.
func (w *EventWorker) Kick() {
	select {
	case w.kick <- struct{}{}:
	default:
	}
}

func (w *EventWorker) Run(ctx context.Context) {
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for {
		for {
			ok, err := w.ProcessNext(ctx)
			if err != nil {
				log.Printf("event worker: %v", err)
			}
			if !ok || ctx.Err() != nil {
				break
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-w.kick:
		case <-tick.C:
		}
	}
}

// ProcessNext handles one due event. It reports whether an event was found.
func (w *EventWorker) ProcessNext(ctx context.Context) (bool, error) {
	// Claim the event and push its next attempt into the future in one step, so
	// a crash mid-processing just means it is retried later.
	var id int64
	var payload []byte
	err := w.db.QueryRow(ctx, `UPDATE payment_events SET attempts = attempts + 1,
			next_attempt_at = now() + make_interval(mins => least(power(2, attempts)::int, 60))
		WHERE id = (SELECT id FROM payment_events
			WHERE processed_at IS NULL AND next_attempt_at <= now() AND attempts < $1
			ORDER BY id FOR UPDATE SKIP LOCKED LIMIT 1)
		RETURNING id, payload`, maxEventAttempts).Scan(&id, &payload)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	} else if err != nil {
		return false, err
	}

	ev, err := parseWebhookEvent(payload)
	if err == nil {
		err = w.handle(ctx, ev)
	}
	if err != nil {
		log.Printf("event %d (%s): %v (will retry)", id, ev.Event, err)
		_, dbErr := w.db.Exec(ctx, `UPDATE payment_events SET last_error = $2 WHERE id = $1`, id, err.Error())
		return true, dbErr
	}
	_, err = w.db.Exec(ctx, `UPDATE payment_events SET processed_at = now(), last_error = NULL WHERE id = $1`, id)
	return true, err
}

// runPeriodically calls fn every interval until ctx ends.
func runPeriodically(ctx context.Context, name string, every time.Duration, fn func(context.Context) error) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if err := fn(ctx); err != nil && ctx.Err() == nil {
			log.Printf("%s: %v", name, err)
		}
	}
}
