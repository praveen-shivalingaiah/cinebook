package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	testKeyID         = "rzp_test_key"
	testKeySecret     = "test_secret"
	testWebhookSecret = "whsec"
)

// fakeRazorpay mimics the Razorpay endpoints the app calls.
type fakeRazorpay struct {
	mu       sync.Mutex
	orders   map[string]RzpOrder
	payments map[string]RzpPayment
	captures int
	refunds  []string
	n        int
}

func newFakeRazorpay() *fakeRazorpay {
	return &fakeRazorpay{orders: map[string]RzpOrder{}, payments: map[string]RzpPayment{}}
}

func (f *fakeRazorpay) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if u, p, ok := r.BasicAuth(); !ok || u != testKeyID || p != testKeySecret {
		w.WriteHeader(401)
		fmt.Fprint(w, `{"error":{"code":"BAD_REQUEST_ERROR","description":"auth failed"}}`)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	path := strings.TrimPrefix(r.URL.Path, "/v1")
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	switch {
	case r.Method == "POST" && path == "/orders":
		f.n++
		o := RzpOrder{ID: fmt.Sprintf("order_%d", f.n), Amount: int(body["amount"].(float64)), Currency: "INR", Status: "created"}
		f.orders[o.ID] = o
		json.NewEncoder(w).Encode(o)
	case r.Method == "GET" && strings.HasPrefix(path, "/payments/"):
		p, ok := f.payments[strings.TrimPrefix(path, "/payments/")]
		if !ok {
			w.WriteHeader(400)
			fmt.Fprint(w, `{"error":{"code":"BAD_REQUEST_ERROR","description":"no such payment"}}`)
			return
		}
		json.NewEncoder(w).Encode(p)
	case r.Method == "POST" && strings.HasSuffix(path, "/capture"):
		id := strings.TrimSuffix(strings.TrimPrefix(path, "/payments/"), "/capture")
		p := f.payments[id]
		if p.Status != "authorized" {
			w.WriteHeader(400)
			fmt.Fprint(w, `{"error":{"code":"BAD_REQUEST_ERROR","description":"already captured"}}`)
			return
		}
		p.Status = "captured"
		f.payments[id] = p
		f.captures++
		json.NewEncoder(w).Encode(p)
	case r.Method == "POST" && strings.HasSuffix(path, "/refund"):
		id := strings.TrimSuffix(strings.TrimPrefix(path, "/payments/"), "/refund")
		f.refunds = append(f.refunds, id)
		json.NewEncoder(w).Encode(RzpRefund{ID: "rfnd_" + id, Status: "processed"})
	default:
		w.WriteHeader(404)
	}
}

// pay simulates a customer paying an order in Checkout; returns what Checkout
// would hand to the browser.
func (f *fakeRazorpay) pay(orderID, method, cardType string) VerifyRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.n++
	o := f.orders[orderID]
	p := RzpPayment{ID: fmt.Sprintf("pay_%d", f.n), OrderID: orderID, Amount: o.Amount, Currency: "INR", Status: "authorized", Method: method}
	if method == "upi" {
		p.VPA = "user@okbank"
	}
	if method == "card" {
		p.Card = &struct {
			Type    string `json:"type"`
			Network string `json:"network"`
			Last4   string `json:"last4"`
		}{Type: cardType, Last4: "1111"}
	}
	f.payments[p.ID] = p
	return VerifyRequest{OrderID: orderID, PaymentID: p.ID, Signature: sign(orderID+"|"+p.ID, testKeySecret)}
}

func sign(msg, secret string) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(msg))
	return hex.EncodeToString(m.Sum(nil))
}

type env struct {
	clients map[string]*http.Client // one logged-in client (cookie jar) per user email
	cur     *http.Client
	t       *testing.T
	api     *API
	srv     *httptest.Server
	rzp     *fakeRazorpay
	clock   *time.Time
	show    Show
	seats   []string
}

func newEnv(t *testing.T) *env {
	t.Helper()
	clock := testStart
	e := &env{t: t, clock: &clock, rzp: newFakeRazorpay()}
	rzpSrv := httptest.NewServer(e.rzp)
	t.Cleanup(rzpSrv.Close)
	store := NewStore(testDB(t, clock), func() time.Time { return *e.clock }, holdDuration)
	e.api = &API{store: store, rzp: NewRazorpay(testKeyID, testKeySecret, testWebhookSecret, rzpSrv.URL+"/v1")}
	e.api.events = NewEventWorker(store.db, e.api.handleEvent) // driven manually via ProcessNext
	e.srv = httptest.NewServer(e.api.Routes())
	t.Cleanup(e.srv.Close)
	e.show, e.seats = pickShow(t, store)
	e.clients = map[string]*http.Client{}
	e.as("a@x.com")
	return e
}

func (e *env) call(method, path string, body any, out any) int {
	e.t.Helper()
	var buf bytes.Buffer
	if body != nil {
		json.NewEncoder(&buf).Encode(body)
	}
	req, _ := http.NewRequest(method, e.srv.URL+path, &buf)
	req.Header.Set("Content-Type", "application/json")
	res, err := e.cur.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer res.Body.Close()
	if out != nil {
		json.NewDecoder(res.Body).Decode(out)
	}
	return res.StatusCode
}

// as switches the current client to a logged-in session for email,
// registering the account the first time.
func (e *env) as(email string) {
	e.t.Helper()
	if c, ok := e.clients[email]; ok {
		e.cur = c
		return
	}
	jar, _ := cookiejar.New(nil)
	e.cur = &http.Client{Jar: jar}
	e.clients[email] = e.cur
	if code := e.call("POST", "/api/auth/register", credentials{Name: "User " + email, Email: email, Password: "password123"}, nil); code != 201 {
		e.t.Fatalf("register %s: got %d", email, code)
	}
}

func (e *env) checkout(seats []string, email string) CheckoutResponse {
	e.t.Helper()
	e.as(email)
	var cr CheckoutResponse
	code := e.call("POST", "/api/bookings", BookingRequest{ShowID: e.show.ID, Seats: seats}, &cr)
	if code != 201 {
		e.t.Fatalf("checkout: got %d", code)
	}
	return cr
}

func TestPaymentHappyPathUPI(t *testing.T) {
	e := newEnv(t)
	cr := e.checkout(e.seats[:2], "a@x.com")
	if cr.Checkout.KeyID != testKeyID || cr.Checkout.Amount != cr.Booking.Total*100 || cr.Booking.Status != StatusPending {
		t.Fatalf("unexpected checkout response: %+v", cr)
	}

	var b Booking
	code := e.call("POST", "/api/bookings/"+cr.Booking.ID+"/verify", e.rzp.pay(cr.Checkout.OrderID, "upi", ""), &b)
	if code != 200 || b.Status != StatusConfirmed || b.PaymentMethod != "UPI (user@okbank)" {
		t.Fatalf("verify: code %d booking %+v", code, b)
	}
	if e.rzp.captures != 1 {
		t.Fatalf("expected 1 capture, got %d", e.rzp.captures)
	}
	var list []Booking
	e.call("GET", "/api/bookings", nil, &list)
	if len(list) != 1 {
		t.Fatalf("my bookings: got %d", len(list))
	}
}

func TestPaymentCardTypes(t *testing.T) {
	e := newEnv(t)
	for i, typ := range []string{"credit", "debit"} {
		cr := e.checkout(e.seats[i:i+1], "c@x.com")
		var b Booking
		e.call("POST", "/api/bookings/"+cr.Booking.ID+"/verify", e.rzp.pay(cr.Checkout.OrderID, "card", typ), &b)
		want := map[string]string{"credit": "Credit card •••• 1111", "debit": "Debit card •••• 1111"}[typ]
		if b.Status != StatusConfirmed || b.PaymentMethod != want {
			t.Fatalf("%s: got %+v", typ, b)
		}
	}
}

func TestPaymentBadSignatureRejected(t *testing.T) {
	e := newEnv(t)
	cr := e.checkout(e.seats[:1], "a@x.com")
	vr := e.rzp.pay(cr.Checkout.OrderID, "upi", "")
	vr.Signature = sign(vr.OrderID+"|"+vr.PaymentID, "wrong-secret")
	if code := e.call("POST", "/api/bookings/"+cr.Booking.ID+"/verify", vr, nil); code != 400 {
		t.Fatalf("expected 400, got %d", code)
	}
	// A valid signature for a different booking's order must not confirm this one.
	other := e.checkout(e.seats[1:2], "b@x.com")
	vr2 := e.rzp.pay(other.Checkout.OrderID, "upi", "")
	e.as("a@x.com")
	if code := e.call("POST", "/api/bookings/"+cr.Booking.ID+"/verify", vr2, nil); code != 400 {
		t.Fatalf("cross-booking verify: expected 400, got %d", code)
	}
	b, _ := e.api.store.Booking(context.Background(), cr.Booking.ID)
	if b.Status != StatusPending {
		t.Fatalf("booking should still be pending, got %s", b.Status)
	}
}

func TestHoldBlocksOthersAndCancelReleases(t *testing.T) {
	e := newEnv(t)
	cr := e.checkout(e.seats[:1], "a@x.com")
	e.as("b@x.com")
	code := e.call("POST", "/api/bookings", BookingRequest{ShowID: e.show.ID, Seats: e.seats[:1]}, nil)
	if code != 409 {
		t.Fatalf("held seat should be unavailable, got %d", code)
	}
	// b can't cancel a's hold…
	if code := e.call("POST", "/api/bookings/"+cr.Booking.ID+"/cancel", nil, nil); code != 404 {
		t.Fatalf("cancelling someone else's booking: expected 404, got %d", code)
	}
	// …but a can.
	e.as("a@x.com")
	e.call("POST", "/api/bookings/"+cr.Booking.ID+"/cancel", nil, nil)
	e.checkout(e.seats[:1], "b@x.com") // now succeeds
}

func TestExpiredHoldThenSeatTakenRefunds(t *testing.T) {
	e := newEnv(t)
	slow := e.checkout(e.seats[:1], "slow@x.com")
	*e.clock = e.clock.Add(holdDuration + time.Second)

	fast := e.checkout(e.seats[:1], "fast@x.com") // hold lapsed: seat is free again
	e.call("POST", "/api/bookings/"+fast.Booking.ID+"/verify", e.rzp.pay(fast.Checkout.OrderID, "upi", ""), nil)

	var errResp map[string]string
	e.as("slow@x.com")
	code := e.call("POST", "/api/bookings/"+slow.Booking.ID+"/verify", e.rzp.pay(slow.Checkout.OrderID, "upi", ""), &errResp)
	if code != 409 || !strings.Contains(errResp["error"], "refund") {
		t.Fatalf("expected 409 with refund message, got %d %v", code, errResp)
	}
	if len(e.rzp.refunds) != 1 {
		t.Fatalf("expected 1 refund, got %d", len(e.rzp.refunds))
	}
	b, _ := e.api.store.Booking(context.Background(), slow.Booking.ID)
	if b.Status != StatusRefunded || b.RefundID == "" {
		t.Fatalf("expected refunded, got %+v", b)
	}
}

func TestExpiredHoldStillFreeConfirms(t *testing.T) {
	e := newEnv(t)
	cr := e.checkout(e.seats[:1], "a@x.com")
	*e.clock = e.clock.Add(holdDuration + time.Second)
	var b Booking
	e.call("POST", "/api/bookings/"+cr.Booking.ID+"/verify", e.rzp.pay(cr.Checkout.OrderID, "upi", ""), &b)
	if b.Status != StatusConfirmed {
		t.Fatalf("late payment with seats still free should confirm, got %s", b.Status)
	}
}

// postWebhook sends a signed (or mis-signed) webhook and returns the status code.
func (e *env) postWebhook(event map[string]any, eventID, secret string) int {
	e.t.Helper()
	body, _ := json.Marshal(event)
	req, _ := http.NewRequest("POST", e.srv.URL+"/api/payments/webhook", bytes.NewReader(body))
	req.Header.Set("X-Razorpay-Signature", sign(string(body), secret))
	if eventID != "" {
		req.Header.Set("X-Razorpay-Event-Id", eventID)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	res.Body.Close()
	return res.StatusCode
}

func paymentEvent(name, paymentID, orderID string, extra map[string]any) map[string]any {
	entity := map[string]any{"id": paymentID, "order_id": orderID}
	for k, v := range extra {
		entity[k] = v
	}
	return map[string]any{"event": name, "payload": map[string]any{"payment": map[string]any{"entity": entity}}}
}

func (e *env) drainEvents() {
	e.t.Helper()
	for {
		ok, err := e.api.events.ProcessNext(context.Background())
		if err != nil {
			e.t.Fatal(err)
		}
		if !ok {
			return
		}
	}
}

func TestWebhookConfirmsAsyncAndIsIdempotent(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	cr := e.checkout(e.seats[:1], "a@x.com")
	vr := e.rzp.pay(cr.Checkout.OrderID, "upi", "")
	ev := paymentEvent("payment.authorized", vr.PaymentID, vr.OrderID, nil)

	if code := e.postWebhook(ev, "evt_1", "nope"); code != 401 {
		t.Fatalf("bad webhook signature: expected 401, got %d", code)
	}
	// Acknowledged immediately, before any processing.
	if code := e.postWebhook(ev, "evt_1", testWebhookSecret); code != 200 {
		t.Fatalf("webhook: expected 200, got %d", code)
	}
	if b, _ := e.api.store.Booking(ctx, cr.Booking.ID); b.Status != StatusPending {
		t.Fatalf("webhook should only enqueue, got %s", b.Status)
	}
	// Razorpay redelivers the same event: stored only once.
	e.postWebhook(ev, "evt_1", testWebhookSecret)
	var stored int
	e.api.store.db.QueryRow(ctx, `SELECT count(*) FROM payment_events`).Scan(&stored)
	if stored != 1 {
		t.Fatalf("expected 1 stored event, got %d", stored)
	}

	e.drainEvents()
	b, _ := e.api.store.Booking(ctx, cr.Booking.ID)
	if b.Status != StatusConfirmed {
		t.Fatalf("worker should confirm, got %s", b.Status)
	}
	// Browser callback arriving afterwards: still fine, no second capture.
	if code := e.call("POST", "/api/bookings/"+cr.Booking.ID+"/verify", vr, nil); code != 200 {
		t.Fatalf("verify after webhook: got %d", code)
	}
	if e.rzp.captures != 1 {
		t.Fatalf("expected exactly 1 capture, got %d", e.rzp.captures)
	}
	var processed bool
	e.api.store.db.QueryRow(ctx, `SELECT processed_at IS NOT NULL FROM payment_events`).Scan(&processed)
	if !processed {
		t.Fatal("event not marked processed")
	}
}

func TestWebhookPaymentFailedRecorded(t *testing.T) {
	e := newEnv(t)
	cr := e.checkout(e.seats[:1], "a@x.com")
	e.postWebhook(paymentEvent("payment.failed", "pay_x", cr.Checkout.OrderID,
		map[string]any{"error_description": "Insufficient funds"}), "evt_f", testWebhookSecret)
	e.drainEvents()
	b, _ := e.api.store.Booking(context.Background(), cr.Booking.ID)
	if b.Status != StatusPending || b.PaymentError != "Insufficient funds" {
		t.Fatalf("expected pending with error, got %s / %q", b.Status, b.PaymentError)
	}
}

func TestWebhookEventRetriedOnFailure(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	cr := e.checkout(e.seats[:1], "a@x.com")
	// Payment id unknown to Razorpay: fetching it fails, so processing fails.
	e.postWebhook(paymentEvent("payment.captured", "pay_unknown", cr.Checkout.OrderID, nil), "evt_r", testWebhookSecret)
	e.drainEvents()
	var attempts int
	var lastErr *string
	var processed bool
	e.api.store.db.QueryRow(ctx, `SELECT attempts, last_error, processed_at IS NOT NULL FROM payment_events`).
		Scan(&attempts, &lastErr, &processed)
	if attempts != 1 || lastErr == nil || processed {
		t.Fatalf("expected one failed attempt awaiting retry, got attempts=%d err=%v processed=%v", attempts, lastErr, processed)
	}
	// Not due again yet (backoff), so another pass does nothing.
	if ok, _ := e.api.events.ProcessNext(ctx); ok {
		t.Fatal("event retried before its backoff elapsed")
	}
}

func TestWebhookUnknownOrderIgnored(t *testing.T) {
	e := newEnv(t)
	e.postWebhook(paymentEvent("payment.captured", "pay_1", "order_not_ours", nil), "evt_u", testWebhookSecret)
	e.drainEvents()
	var processed bool
	e.api.store.db.QueryRow(context.Background(), `SELECT processed_at IS NOT NULL FROM payment_events`).Scan(&processed)
	if !processed {
		t.Fatal("event for unknown order should be marked processed")
	}
}

func TestPaymentsDisabledWithoutKeys(t *testing.T) {
	e := newEnv(t)
	e.api.rzp = nil
	srv := httptest.NewServer(e.api.Routes())
	defer srv.Close()
	req, _ := http.NewRequest("POST", srv.URL+"/api/bookings", strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "application/json")
	res, _ := e.cur.Do(req) // logged in, but no Razorpay keys
	if res.StatusCode != 503 {
		t.Fatalf("expected 503, got %d", res.StatusCode)
	}
}
