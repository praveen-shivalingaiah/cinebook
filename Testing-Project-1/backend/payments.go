package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"
)

var (
	ErrPaymentsDisabled = errors.New("payments are not configured: set RAZORPAY_KEY_ID and RAZORPAY_KEY_SECRET on the server")
	ErrBadSignature     = errors.New("payment signature verification failed")
	ErrPaymentNotPaid   = errors.New("payment has not been completed")
	ErrSeatsLost        = errors.New("your seat hold expired and the seats were booked by someone else; a full refund has been initiated")
)

// keyedMutex serialises payment finalisation per booking so the browser
// callback and the webhook can't both capture the same payment.
type keyedMutex struct {
	mu    sync.Mutex
	locks map[string]*sync.Mutex
}

func (k *keyedMutex) lock(key string) func() {
	k.mu.Lock()
	if k.locks == nil {
		k.locks = map[string]*sync.Mutex{}
	}
	l, ok := k.locks[key]
	if !ok {
		l = &sync.Mutex{}
		k.locks[key] = l
	}
	k.mu.Unlock()
	l.Lock()
	return l.Unlock
}

type CheckoutResponse struct {
	Booking  Booking         `json:"booking"`
	Checkout CheckoutOptions `json:"checkout"`
}

// CheckoutOptions is what the frontend passes to Razorpay Checkout.
type CheckoutOptions struct {
	KeyID    string `json:"keyId"`
	OrderID  string `json:"orderId"`
	Amount   int    `json:"amount"` // paise
	Currency string `json:"currency"`
}

type VerifyRequest struct {
	OrderID   string `json:"razorpay_order_id"`
	PaymentID string `json:"razorpay_payment_id"`
	Signature string `json:"razorpay_signature"`
}

func paise(rupees int) int { return rupees * 100 }

// createBooking holds the seats and opens a Razorpay order for them.
func (a *API) createBooking(w http.ResponseWriter, r *http.Request) {
	if a.rzp == nil {
		writeJSON(w, http.StatusServiceUnavailable, errBody(ErrPaymentsDisabled.Error()))
		return
	}
	var req BookingRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	b, err := a.store.HoldSeats(r.Context(), currentUser(r), req)
	if err != nil {
		writeError(w, err)
		return
	}
	order, err := a.rzp.CreateOrder(r.Context(), paise(b.Total), b.ID, map[string]string{
		"booking_id": b.ID,
		"show_id":    b.ShowID,
		"seats":      strings.Join(b.Seats, ","),
	})
	if err != nil {
		log.Printf("create order for %s: %v", b.ID, err)
		_, _ = a.store.Release(context.WithoutCancel(r.Context()), b.ID)
		writeJSON(w, http.StatusBadGateway, errBody("could not start payment, please try again"))
		return
	}
	if err := a.store.AttachOrder(r.Context(), b.ID, order.ID); err != nil {
		writeError(w, err)
		return
	}
	b.RazorpayOrderID = order.ID
	writeJSON(w, http.StatusCreated, CheckoutResponse{
		Booking: b,
		Checkout: CheckoutOptions{
			KeyID:    a.rzp.KeyID,
			OrderID:  order.ID,
			Amount:   order.Amount,
			Currency: order.Currency,
		},
	})
}

// verifyPayment is called by the browser with Checkout's success response.
func (a *API) verifyPayment(w http.ResponseWriter, r *http.Request) {
	if a.rzp == nil {
		writeJSON(w, http.StatusServiceUnavailable, errBody(ErrPaymentsDisabled.Error()))
		return
	}
	var req VerifyRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	b, err := a.ownBooking(r)
	if err != nil {
		writeError(w, err)
		return
	}
	if req.OrderID != b.RazorpayOrderID {
		writeError(w, ErrOrderMismatch)
		return
	}
	if !a.rzp.VerifyPaymentSignature(req.OrderID, req.PaymentID, req.Signature) {
		writeError(w, ErrBadSignature)
		return
	}
	b, err = a.finalize(r.Context(), b.ID, req.PaymentID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, b)
}

// cancelBooking releases a pending hold when the user closes Checkout.
func (a *API) cancelBooking(w http.ResponseWriter, r *http.Request) {
	b, err := a.ownBooking(r)
	if err != nil {
		writeError(w, err)
		return
	}
	b, err = a.store.Release(r.Context(), b.ID)
	if err != nil && !errors.Is(err, ErrNotPending) {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, b)
}

// webhook receives Razorpay server-to-server events. It only verifies the
// signature and stores the event, then answers 200 straight away; the
// EventWorker does the actual processing (with retries). Storing first means
// no event is lost if processing fails or the server restarts, and Razorpay's
// duplicate deliveries are ignored via X-Razorpay-Event-Id.
func (a *API) webhook(w http.ResponseWriter, r *http.Request) {
	if a.rzp == nil || a.rzp.WebhookSecret == "" {
		writeJSON(w, http.StatusServiceUnavailable, errBody("webhook secret not configured"))
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, errBody("could not read body"))
		return
	}
	if !a.rzp.VerifyWebhookSignature(body, r.Header.Get("X-Razorpay-Signature")) {
		writeJSON(w, http.StatusUnauthorized, errBody("invalid signature"))
		return
	}
	ev, err := parseWebhookEvent(body)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, errBody("invalid JSON"))
		return
	}
	var eventID *string
	if id := r.Header.Get("X-Razorpay-Event-Id"); id != "" {
		eventID = &id
	}
	if _, err := a.store.db.Exec(r.Context(), `INSERT INTO payment_events (event_id, event, order_id, payment_id, payload)
		VALUES ($1, $2, NULLIF($3, ''), NULLIF($4, ''), $5) ON CONFLICT (event_id) DO NOTHING`,
		eventID, ev.Event, ev.OrderID(), ev.Payload.Payment.Entity.ID, body); err != nil {
		log.Printf("webhook: storing event: %v", err)
		writeJSON(w, http.StatusInternalServerError, errBody("could not store event")) // Razorpay will retry
		return
	}
	if a.events != nil {
		a.events.Kick()
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

type webhookEvent struct {
	Event   string `json:"event"`
	Payload struct {
		Payment struct {
			Entity struct {
				RzpPayment
				ErrorDescription string `json:"error_description"`
			} `json:"entity"`
		} `json:"payment"`
		Order struct {
			Entity struct {
				ID string `json:"id"`
			} `json:"entity"`
		} `json:"order"`
	} `json:"payload"`
}

func (e webhookEvent) OrderID() string {
	if id := e.Payload.Payment.Entity.OrderID; id != "" {
		return id
	}
	return e.Payload.Order.Entity.ID
}

func parseWebhookEvent(body []byte) (webhookEvent, error) {
	var ev webhookEvent
	err := json.Unmarshal(body, &ev)
	return ev, err
}

// handleEvent applies one stored webhook event. Returning an error schedules a retry.
func (a *API) handleEvent(ctx context.Context, ev webhookEvent) error {
	switch ev.Event {
	case "payment.authorized", "payment.captured", "order.paid":
		b, err := a.store.BookingByOrder(ctx, ev.OrderID())
		if errors.Is(err, ErrNotFound) {
			log.Printf("webhook %s: no booking for order %s (ignored)", ev.Event, ev.OrderID())
			return nil // not one of ours (e.g. another app on the same Razorpay account)
		} else if err != nil {
			return err
		}
		paymentID := ev.Payload.Payment.Entity.ID
		if paymentID == "" {
			return fmt.Errorf("%s event without payment id", ev.Event)
		}
		if _, err := a.finalize(ctx, b.ID, paymentID); err != nil && !errors.Is(err, ErrSeatsLost) {
			return err
		}
		return nil
	case "payment.failed":
		reason := ev.Payload.Payment.Entity.ErrorDescription
		if reason == "" {
			reason = "Payment failed"
		}
		return a.store.RecordPaymentFailure(ctx, ev.OrderID(), reason)
	default:
		return nil // stored for the record; nothing to do
	}
}

// finalize confirms a booking for a payment after checking with Razorpay that
// the payment belongs to the booking's order and is for the right amount. It
// captures authorised payments, and refunds if the seats are no longer
// available. Safe to call more than once for the same payment.
func (a *API) finalize(ctx context.Context, bookingID, paymentID string) (Booking, error) {
	unlock := a.payLocks.lock(bookingID)
	defer unlock()

	b, err := a.store.Booking(ctx, bookingID)
	if err != nil {
		return Booking{}, err
	}
	switch b.Status {
	case StatusConfirmed:
		return b, nil
	case StatusRefunded, StatusRefundPending:
		return b, ErrSeatsLost
	}

	p, err := a.rzp.FetchPayment(ctx, paymentID)
	if err != nil {
		return Booking{}, fmt.Errorf("fetching payment: %w", err)
	}
	if p.OrderID != b.RazorpayOrderID {
		return Booking{}, ErrOrderMismatch
	}
	if p.Amount != paise(b.Total) || !strings.EqualFold(p.Currency, "INR") {
		return Booking{}, fmt.Errorf("%w: amount mismatch", ErrOrderMismatch)
	}
	switch p.Status {
	case "captured":
	case "authorized":
		captured, err := a.rzp.CapturePayment(ctx, paymentID, p.Amount)
		if err != nil {
			// Possibly captured meanwhile (auto-capture, or another server instance).
			again, ferr := a.rzp.FetchPayment(ctx, paymentID)
			if ferr != nil || again.Status != "captured" {
				return Booking{}, fmt.Errorf("capturing payment: %w", err)
			}
			captured = again
		}
		p = captured
	default:
		return Booking{}, fmt.Errorf("%w (status %q)", ErrPaymentNotPaid, p.Status)
	}

	b, needsRefund, err := a.store.Confirm(ctx, b.ID, p.OrderID, p.ID, describeMethod(p))
	if err != nil {
		return Booking{}, err
	}
	if !needsRefund {
		return b, nil
	}
	rf, err := a.rzp.Refund(ctx, p.ID, p.Amount, map[string]string{"booking_id": b.ID, "reason": "seat hold expired"})
	if err != nil {
		// Left as refund_pending; needs manual follow-up from the dashboard.
		log.Printf("REFUND FAILED for booking %s payment %s: %v", b.ID, p.ID, err)
		return b, ErrSeatsLost
	}
	b, _ = a.store.MarkRefunded(ctx, b.ID, rf.ID)
	return b, ErrSeatsLost
}

func describeMethod(p RzpPayment) string {
	switch p.Method {
	case "upi":
		if p.VPA != "" {
			return "UPI (" + p.VPA + ")"
		}
		return "UPI"
	case "card":
		if p.Card == nil {
			return "Card"
		}
		kind := "Card"
		switch p.Card.Type {
		case "credit":
			kind = "Credit card"
		case "debit":
			kind = "Debit card"
		}
		if p.Card.Last4 != "" {
			kind += " •••• " + p.Card.Last4
		}
		return kind
	case "":
		return ""
	default:
		return strings.ToUpper(p.Method[:1]) + p.Method[1:]
	}
}

// holdDuration is how long seats stay reserved while the user pays.
const holdDuration = 10 * time.Minute
