package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	maxSeatsPerBooking = 10
	convenienceFeePct  = 6 // percent of subtotal
)

var (
	ErrNotFound      = errors.New("not found")
	ErrSeatTaken     = errors.New("one or more seats are already booked")
	ErrInvalidSeat   = errors.New("invalid seat")
	ErrInvalidInput  = errors.New("invalid input")
	ErrShowStarted   = errors.New("show has already started")
	ErrNotPending    = errors.New("booking is no longer awaiting payment")
	ErrOrderMismatch = errors.New("payment does not belong to this booking")
)

// Store is the Postgres-backed data store.
//
// Seat safety: every operation that takes seats (HoldSeats, Confirm) first
// locks the show's row (SELECT … FOR UPDATE), so seat checks and claims for one
// show are serialised across all server instances.
type Store struct {
	db      *pgxpool.Pool
	now     func() time.Time
	holdFor time.Duration
}

func NewStore(db *pgxpool.Pool, now func() time.Time, holdFor time.Duration) *Store {
	return &Store{db: db, now: now, holdFor: holdFor}
}

// takenCond is true when reservation r (joined to its booking b) makes the
// seat unavailable: sold outside the app, confirmed, or held by an unexpired
// pending booking. nowParam is the placeholder bound to the current time.
func takenCond(nowParam string) string {
	return `(r.booking_id IS NULL OR b.status = 'confirmed' OR (b.status = 'pending' AND b.expires_at > ` + nowParam + `))`
}

// --- Catalogue ---------------------------------------------------------------

func (s *Store) Cities(ctx context.Context) ([]City, error) {
	rows, _ := s.db.Query(ctx, `SELECT id, name FROM cities ORDER BY name`)
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (City, error) {
		var c City
		return c, r.Scan(&c.ID, &c.Name)
	})
}

const movieCols = `m.id, m.title, m.genres, m.languages, m.duration_min, m.rating::float8, m.certificate,
	to_char(m.release_date, 'YYYY-MM-DD'), m.synopsis, m.cast_members, m.poster_color, coalesce(m.poster_url, '')`

func scanMovie(r pgx.Row) (Movie, error) {
	var m Movie
	err := r.Scan(&m.ID, &m.Title, &m.Genres, &m.Languages, &m.DurationMin, &m.Rating, &m.Certificate,
		&m.ReleaseDate, &m.Synopsis, &m.Cast, &m.PosterColor, &m.PosterURL)
	return m, err
}

// Movies returns movies with at least one upcoming show in the city (all
// cities when cityID is empty).
func (s *Store) Movies(ctx context.Context, cityID string) ([]Movie, error) {
	rows, _ := s.db.Query(ctx, `SELECT `+movieCols+` FROM movies m
		WHERE EXISTS (
			SELECT 1 FROM shows sh JOIN theatres t ON t.id = sh.theatre_id
			WHERE sh.movie_id = m.id AND sh.starts_at > $1 AND ($2 = '' OR t.city_id = $2))
		ORDER BY m.sort_order`, s.now(), cityID)
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Movie, error) { return scanMovie(r) })
}

func (s *Store) Movie(ctx context.Context, id string) (Movie, error) {
	m, err := scanMovie(s.db.QueryRow(ctx, `SELECT `+movieCols+` FROM movies m WHERE m.id = $1`, id))
	return m, notFound(err)
}

const showCols = `sh.id, sh.movie_id, sh.theatre_id, sh.screen, sh.format, sh.language, sh.starts_at, sh.seats_per_row, sh.tiers`

func scanShow(r pgx.Row, extra ...any) (Show, error) {
	var sh Show
	var tiers []byte
	dest := append([]any{&sh.ID, &sh.MovieID, &sh.TheatreID, &sh.Screen, &sh.Format, &sh.Language,
		&sh.StartsAt, &sh.SeatsPerRow, &tiers}, extra...)
	if err := r.Scan(dest...); err != nil {
		return sh, err
	}
	sh.StartsAt = sh.StartsAt.Local()
	return sh, json.Unmarshal(tiers, &sh.Tiers)
}

// ShowsForMovie returns upcoming shows for a movie in a city on a date
// (YYYY-MM-DD, server-local), grouped by theatre.
func (s *Store) ShowsForMovie(ctx context.Context, movieID, cityID, date string) ([]TheatreShows, error) {
	if _, err := s.Movie(ctx, movieID); err != nil {
		return nil, err
	}
	from, to := s.now(), time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)
	if date != "" {
		d, err := time.ParseInLocation("2006-01-02", date, time.Local)
		if err != nil {
			return nil, fmt.Errorf("%w: date must be YYYY-MM-DD", ErrInvalidInput)
		}
		to = d.AddDate(0, 0, 1)
		if d.After(from) {
			from = d
		}
	}
	rows, err := s.db.Query(ctx, `SELECT `+showCols+`, t.name, t.address
		FROM shows sh JOIN theatres t ON t.id = sh.theatre_id
		WHERE sh.movie_id = $1 AND t.city_id = $2 AND sh.starts_at > $3 AND sh.starts_at < $4
		ORDER BY t.name, sh.starts_at`, movieID, cityID, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TheatreShows{}
	for rows.Next() {
		var tName, tAddr string
		sh, err := scanShow(rows, &tName, &tAddr)
		if err != nil {
			return nil, err
		}
		if len(out) == 0 || out[len(out)-1].Theatre.ID != sh.TheatreID {
			out = append(out, TheatreShows{Theatre: Theatre{ID: sh.TheatreID, Name: tName, CityID: cityID, Address: tAddr}})
		}
		out[len(out)-1].Shows = append(out[len(out)-1].Shows, sh)
	}
	return out, rows.Err()
}

// ShowDates lists the dates (YYYY-MM-DD, server-local) with upcoming shows of
// a movie in a city, for the date picker. Supports advance booking.
func (s *Store) ShowDates(ctx context.Context, movieID, cityID string) ([]string, error) {
	if _, err := s.Movie(ctx, movieID); err != nil {
		return nil, err
	}
	rows, _ := s.db.Query(ctx, `SELECT sh.starts_at FROM shows sh JOIN theatres t ON t.id = sh.theatre_id
		WHERE sh.movie_id = $1 AND t.city_id = $2 AND sh.starts_at > $3 ORDER BY sh.starts_at`, movieID, cityID, s.now())
	starts, err := pgx.CollectRows(rows, pgx.RowTo[time.Time])
	if err != nil {
		return nil, err
	}
	dates := []string{}
	for _, t := range starts {
		d := t.Local().Format("2006-01-02")
		if len(dates) == 0 || dates[len(dates)-1] != d {
			dates = append(dates, d)
		}
	}
	return dates, nil
}

func (s *Store) ShowDetail(ctx context.Context, id string) (ShowDetail, error) {
	var t Theatre
	sh, err := scanShow(s.db.QueryRow(ctx, `SELECT `+showCols+`, t.id, t.name, t.city_id, t.address
		FROM shows sh JOIN theatres t ON t.id = sh.theatre_id WHERE sh.id = $1`, id),
		&t.ID, &t.Name, &t.CityID, &t.Address)
	if err != nil {
		return ShowDetail{}, notFound(err)
	}
	m, err := s.Movie(ctx, sh.MovieID)
	if err != nil {
		return ShowDetail{}, err
	}
	rows, _ := s.db.Query(ctx, `SELECT r.seat FROM seat_reservations r LEFT JOIN bookings b ON b.id = r.booking_id
		WHERE r.show_id = $1 AND `+takenCond("$2")+` ORDER BY r.seat`, id, s.now())
	seats, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return ShowDetail{}, err
	}
	return ShowDetail{Show: sh, Movie: m, Theatre: t, BookedSeats: seats}, nil
}

// seatPrice validates a seat label like "C7" against the show layout and
// returns its price.
func seatPrice(sh Show, seat string) (int, error) {
	if len(seat) < 2 {
		return 0, fmt.Errorf("%w: %q", ErrInvalidSeat, seat)
	}
	row, numStr := seat[:1], seat[1:]
	n, err := strconv.Atoi(numStr)
	if err != nil || n < 1 || n > sh.SeatsPerRow {
		return 0, fmt.Errorf("%w: %q", ErrInvalidSeat, seat)
	}
	for _, t := range sh.Tiers {
		if slices.Contains(t.Rows, row) {
			return t.Price, nil
		}
	}
	return 0, fmt.Errorf("%w: %q", ErrInvalidSeat, seat)
}

// --- Bookings ----------------------------------------------------------------

// HoldSeats validates the request and holds the seats for holdFor, returning a
// pending booking that is confirmed later by Confirm once paid.
func (s *Store) HoldSeats(ctx context.Context, u User, req BookingRequest) (Booking, error) {
	if u.ID == 0 {
		return Booking{}, ErrUnauthorized
	}
	if len(req.Seats) == 0 || len(req.Seats) > maxSeatsPerBooking {
		return Booking{}, fmt.Errorf("%w: select between 1 and %d seats", ErrInvalidInput, maxSeatsPerBooking)
	}

	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Booking{}, err
	}
	defer tx.Rollback(ctx)

	sh, err := scanShow(tx.QueryRow(ctx, `SELECT `+showCols+` FROM shows sh WHERE sh.id = $1 FOR UPDATE`, req.ShowID))
	if err != nil {
		return Booking{}, notFound(err)
	}
	now := s.now()
	if sh.StartsAt.Before(now) {
		return Booking{}, ErrShowStarted
	}

	seen := map[string]bool{}
	subtotal := 0
	seats := make([]string, 0, len(req.Seats))
	for _, raw := range req.Seats {
		seat := strings.ToUpper(strings.TrimSpace(raw))
		if seen[seat] {
			return Booking{}, fmt.Errorf("%w: duplicate seat %q", ErrInvalidSeat, seat)
		}
		seen[seat] = true
		price, err := seatPrice(sh, seat)
		if err != nil {
			return Booking{}, err
		}
		subtotal += price
		seats = append(seats, seat)
	}
	sort.Strings(seats)

	var taken string
	err = tx.QueryRow(ctx, `SELECT r.seat FROM seat_reservations r LEFT JOIN bookings b ON b.id = r.booking_id
		WHERE r.show_id = $1 AND r.seat = ANY($2) AND `+takenCond("$3")+` ORDER BY r.seat LIMIT 1`,
		sh.ID, seats, now).Scan(&taken)
	if err == nil {
		return Booking{}, fmt.Errorf("%w: %s", ErrSeatTaken, taken)
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return Booking{}, err
	}

	fee := subtotal * convenienceFeePct / 100
	id := newBookingID()
	if _, err := tx.Exec(ctx, `INSERT INTO bookings
		(id, user_id, show_id, seats, name, email, subtotal, fee, total, status, expires_at, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,'pending',$10,$11,$11)`,
		id, u.ID, sh.ID, seats, u.Name, u.Email, subtotal, fee, subtotal+fee, now.Add(s.holdFor), now); err != nil {
		return Booking{}, err
	}
	if err := claimSeats(ctx, tx, sh.ID, seats, id); err != nil {
		return Booking{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Booking{}, err
	}
	return s.Booking(ctx, id)
}

// claimSeats points the seats' reservation rows at bookingID. Caller must hold
// the show row lock and have checked the seats are free.
func claimSeats(ctx context.Context, tx pgx.Tx, showID string, seats []string, bookingID string) error {
	_, err := tx.Exec(ctx, `INSERT INTO seat_reservations (show_id, seat, booking_id)
		SELECT $1, unnest($2::text[]), $3
		ON CONFLICT (show_id, seat) DO UPDATE SET booking_id = EXCLUDED.booking_id`, showID, seats, bookingID)
	return err
}

// AttachOrder records the Razorpay order created for a pending booking.
func (s *Store) AttachOrder(ctx context.Context, bookingID, orderID string) error {
	tag, err := s.db.Exec(ctx, `UPDATE bookings SET razorpay_order_id = $2, updated_at = $3 WHERE id = $1`,
		bookingID, orderID, s.now())
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

// Release cancels a pending booking and frees its seats.
func (s *Store) Release(ctx context.Context, bookingID string) (Booking, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Booking{}, err
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, `UPDATE bookings SET status = 'cancelled', updated_at = $2
		WHERE id = $1 AND status = 'pending'`, bookingID, s.now())
	if err != nil {
		return Booking{}, err
	}
	if tag.RowsAffected() == 0 {
		b, err := s.Booking(ctx, bookingID)
		if err != nil {
			return Booking{}, err
		}
		return b, ErrNotPending
	}
	if _, err := tx.Exec(ctx, `DELETE FROM seat_reservations WHERE booking_id = $1`, bookingID); err != nil {
		return Booking{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Booking{}, err
	}
	return s.Booking(ctx, bookingID)
}

// Confirm marks a paid booking as confirmed. Idempotent: the browser and the
// webhook may both report the same payment. If the hold lapsed and someone
// else has since taken a seat, the booking moves to refund_pending and
// needsRefund is true.
func (s *Store) Confirm(ctx context.Context, bookingID, orderID, paymentID, method string) (Booking, bool, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Booking{}, false, err
	}
	defer tx.Rollback(ctx)

	var status, showID string
	var curOrder *string
	var seats []string
	err = tx.QueryRow(ctx, `SELECT status, show_id, seats, razorpay_order_id FROM bookings WHERE id = $1 FOR UPDATE`,
		bookingID).Scan(&status, &showID, &seats, &curOrder)
	if err != nil {
		return Booking{}, false, notFound(err)
	}
	if curOrder == nil || *curOrder != orderID {
		return Booking{}, false, ErrOrderMismatch
	}
	switch status {
	case StatusConfirmed, StatusRefunded:
		b, err := s.Booking(ctx, bookingID)
		return b, false, err
	case StatusRefundPending:
		b, err := s.Booking(ctx, bookingID)
		return b, true, err
	}

	// Pending, or cancelled/expired but paid late: try to (re)claim the seats.
	if _, err := tx.Exec(ctx, `SELECT 1 FROM shows WHERE id = $1 FOR UPDATE`, showID); err != nil {
		return Booking{}, false, err
	}
	now := s.now()
	var lost bool
	err = tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM seat_reservations r LEFT JOIN bookings b ON b.id = r.booking_id
		WHERE r.show_id = $1 AND r.seat = ANY($2) AND r.booking_id IS DISTINCT FROM $3 AND `+takenCond("$4")+`)`,
		showID, seats, bookingID, now).Scan(&lost)
	if err != nil {
		return Booking{}, false, err
	}
	newStatus := StatusConfirmed
	if lost {
		newStatus = StatusRefundPending
	} else if err := claimSeats(ctx, tx, showID, seats, bookingID); err != nil {
		return Booking{}, false, err
	}
	if _, err := tx.Exec(ctx, `UPDATE bookings SET status = $2, razorpay_payment_id = $3, payment_method = $4,
			updated_at = $5, confirmed_at = CASE WHEN $2 = 'confirmed' THEN $5::timestamptz END
		WHERE id = $1`, bookingID, newStatus, paymentID, method, now); err != nil {
		return Booking{}, false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Booking{}, false, err
	}
	b, err := s.Booking(ctx, bookingID)
	return b, lost, err
}

// MarkRefunded records a refund issued for a refund_pending booking.
func (s *Store) MarkRefunded(ctx context.Context, bookingID, refundID string) (Booking, error) {
	if _, err := s.db.Exec(ctx, `UPDATE bookings SET status = 'refunded', refund_id = $2, updated_at = $3 WHERE id = $1`,
		bookingID, refundID, s.now()); err != nil {
		return Booking{}, err
	}
	return s.Booking(ctx, bookingID)
}

// RecordPaymentFailure stores the reason for a failed payment attempt. The
// booking stays pending so the customer can retry until the hold expires.
func (s *Store) RecordPaymentFailure(ctx context.Context, orderID, reason string) error {
	_, err := s.db.Exec(ctx, `UPDATE bookings SET payment_error = $2, updated_at = $3 WHERE razorpay_order_id = $1`,
		orderID, reason, s.now())
	return err
}

// ExpireStale marks lapsed pending bookings as expired and frees their seats.
// (Seat checks already ignore lapsed holds; this keeps stored statuses accurate.)
func (s *Store) ExpireStale(ctx context.Context) (int64, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, `UPDATE bookings SET status = 'expired', updated_at = $1
		WHERE status = 'pending' AND expires_at <= $1`, s.now())
	if err != nil {
		return 0, err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM seat_reservations r USING bookings b
		WHERE r.booking_id = b.id AND b.status IN ('expired', 'cancelled')`); err != nil {
		return 0, err
	}
	return tag.RowsAffected(), tx.Commit(ctx)
}

const bookingSelect = `SELECT b.id, coalesce(b.user_id, 0), b.show_id, b.seats, b.name, b.email, b.subtotal, b.fee, b.total, b.status,
	b.expires_at, coalesce(b.razorpay_order_id, ''), coalesce(b.razorpay_payment_id, ''),
	coalesce(b.payment_method, ''), coalesce(b.payment_error, ''), coalesce(b.refund_id, ''), b.created_at,
	m.title, t.name, sh.starts_at, sh.format, sh.screen
	FROM bookings b JOIN shows sh ON sh.id = b.show_id
	JOIN movies m ON m.id = sh.movie_id JOIN theatres t ON t.id = sh.theatre_id `

func (s *Store) scanBooking(r pgx.Row) (Booking, error) {
	var b Booking
	err := r.Scan(&b.ID, &b.UserID, &b.ShowID, &b.Seats, &b.Name, &b.Email, &b.Subtotal, &b.Fee, &b.Total, &b.Status,
		&b.ExpiresAt, &b.RazorpayOrderID, &b.RazorpayPaymentID, &b.PaymentMethod, &b.PaymentError, &b.RefundID,
		&b.CreatedAt, &b.MovieTitle, &b.TheatreName, &b.StartsAt, &b.Format, &b.Screen)
	if err != nil {
		return b, err
	}
	b.ExpiresAt, b.CreatedAt, b.StartsAt = b.ExpiresAt.Local(), b.CreatedAt.Local(), b.StartsAt.Local()
	if b.Status == StatusPending && !s.now().Before(b.ExpiresAt) {
		b.Status = StatusExpired // lapsed; the sweeper will persist this
	}
	return b, nil
}

func (s *Store) Booking(ctx context.Context, id string) (Booking, error) {
	b, err := s.scanBooking(s.db.QueryRow(ctx, bookingSelect+`WHERE b.id = $1`, id))
	return b, notFound(err)
}

func (s *Store) BookingByOrder(ctx context.Context, orderID string) (Booking, error) {
	b, err := s.scanBooking(s.db.QueryRow(ctx, bookingSelect+`WHERE b.razorpay_order_id = $1`, orderID))
	return b, notFound(err)
}

// BookingsByUser returns a user's booking history: every booking that was paid
// for (confirmed, refunded or awaiting refund), newest first.
func (s *Store) BookingsByUser(ctx context.Context, userID int64) ([]Booking, error) {
	rows, err := s.db.Query(ctx, bookingSelect+`WHERE b.user_id = $1
		AND b.status IN ('confirmed', 'refunded', 'refund_pending') ORDER BY b.created_at DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Booking{}
	for rows.Next() {
		b, err := s.scanBooking(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func notFound(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

func newBookingID() string {
	b := make([]byte, 5)
	_, _ = rand.Read(b)
	return "CB" + strings.ToUpper(hex.EncodeToString(b))
}
