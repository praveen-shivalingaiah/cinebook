package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
)

// fakeRazorpay stands in for api.razorpay.com: the server under test is started
// with RAZORPAY_API_BASE pointing here. It implements only the endpoints the
// app calls (orders, fetch/capture payment, refund).
type fakeRazorpay struct {
	keyID, keySecret string

	mu       sync.Mutex
	n        int
	orders   map[string]order
	payments map[string]payment
	captures int
	refunds  int
}

type order struct {
	ID       string `json:"id"`
	Amount   int    `json:"amount"`
	Currency string `json:"currency"`
	Status   string `json:"status"`
}

type payment struct {
	ID       string `json:"id"`
	OrderID  string `json:"order_id"`
	Amount   int    `json:"amount"`
	Currency string `json:"currency"`
	Status   string `json:"status"`
	Method   string `json:"method"`
	VPA      string `json:"vpa,omitempty"`
}

func newFakeRazorpay(keyID, keySecret string) *fakeRazorpay {
	return &fakeRazorpay{keyID: keyID, keySecret: keySecret, orders: map[string]order{}, payments: map[string]payment{}}
}

func (f *fakeRazorpay) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if u, p, ok := r.BasicAuth(); !ok || u != f.keyID || p != f.keySecret {
		rzpError(w, http.StatusUnauthorized, "authentication failed")
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	path := strings.TrimPrefix(r.URL.Path, "/v1")
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)

	switch {
	case r.Method == http.MethodPost && path == "/orders":
		amount, _ := body["amount"].(float64)
		f.n++
		o := order{ID: fmt.Sprintf("order_e2e%d", f.n), Amount: int(amount), Currency: "INR", Status: "created"}
		f.orders[o.ID] = o
		_ = json.NewEncoder(w).Encode(o)
	case r.Method == http.MethodPost && strings.HasSuffix(path, "/capture"):
		id := strings.TrimSuffix(strings.TrimPrefix(path, "/payments/"), "/capture")
		p, ok := f.payments[id]
		if !ok || p.Status != "authorized" {
			rzpError(w, http.StatusBadRequest, "payment not capturable")
			return
		}
		p.Status = "captured"
		f.payments[id] = p
		f.captures++
		_ = json.NewEncoder(w).Encode(p)
	case r.Method == http.MethodPost && strings.HasSuffix(path, "/refund"):
		id := strings.TrimSuffix(strings.TrimPrefix(path, "/payments/"), "/refund")
		f.refunds++
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "rfnd_" + id, "status": "processed"})
	case r.Method == http.MethodGet && strings.HasPrefix(path, "/payments/"):
		p, ok := f.payments[strings.TrimPrefix(path, "/payments/")]
		if !ok {
			rzpError(w, http.StatusBadRequest, "no such payment")
			return
		}
		_ = json.NewEncoder(w).Encode(p)
	default:
		rzpError(w, http.StatusNotFound, "unknown endpoint "+r.Method+" "+path)
	}
}

// pay simulates the customer completing Checkout for an order: it records an
// authorized UPI payment and returns what Checkout hands to the browser.
func (f *fakeRazorpay) pay(orderID string) (paymentID, signature string, p payment) {
	f.mu.Lock()
	defer f.mu.Unlock()
	o := f.orders[orderID]
	f.n++
	p = payment{ID: fmt.Sprintf("pay_e2e%d", f.n), OrderID: orderID, Amount: o.Amount, Currency: "INR",
		Status: "authorized", Method: "upi", VPA: "e2e@okbank"}
	f.payments[p.ID] = p
	return p.ID, hmacHex(orderID+"|"+p.ID, f.keySecret), p
}

func (f *fakeRazorpay) counts() (captures, refunds int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.captures, f.refunds
}

func rzpError(w http.ResponseWriter, status int, desc string) {
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"code": "BAD_REQUEST_ERROR", "description": desc}})
}

func hmacHex(msg, secret string) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(msg))
	return hex.EncodeToString(m.Sum(nil))
}
