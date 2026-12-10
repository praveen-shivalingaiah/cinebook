package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

// Razorpay is a minimal client for the parts of the Razorpay REST API this app
// uses: orders, fetching/capturing payments, refunds, and signature checks.
type Razorpay struct {
	KeyID         string
	KeySecret     string
	WebhookSecret string
	BaseURL       string // https://api.razorpay.com/v1 (overridable for tests)
	HTTP          *http.Client
}

func NewRazorpay(keyID, keySecret, webhookSecret, baseURL string) *Razorpay {
	if baseURL == "" {
		baseURL = "https://api.razorpay.com/v1"
	}
	return &Razorpay{
		KeyID:         keyID,
		KeySecret:     keySecret,
		WebhookSecret: webhookSecret,
		BaseURL:       baseURL,
		HTTP:          &http.Client{Timeout: 15 * time.Second},
	}
}

type RzpOrder struct {
	ID       string `json:"id"`
	Amount   int    `json:"amount"`
	Currency string `json:"currency"`
	Receipt  string `json:"receipt"`
	Status   string `json:"status"`
}

type RzpPayment struct {
	ID       string `json:"id"`
	OrderID  string `json:"order_id"`
	Amount   int    `json:"amount"`
	Currency string `json:"currency"`
	Status   string `json:"status"` // created | authorized | captured | refunded | failed
	Method   string `json:"method"` // upi | card | ...
	VPA      string `json:"vpa"`
	Card     *struct {
		Type    string `json:"type"` // credit | debit | prepaid
		Network string `json:"network"`
		Last4   string `json:"last4"`
	} `json:"card"`
}

type RzpRefund struct {
	ID     string `json:"id"`
	Amount int    `json:"amount"`
	Status string `json:"status"`
}

// RzpError is returned for non-2xx responses.
type RzpError struct {
	StatusCode  int
	Code        string
	Description string
}

func (e *RzpError) Error() string {
	return fmt.Sprintf("razorpay: %d %s: %s", e.StatusCode, e.Code, e.Description)
}

func (r *Razorpay) CreateOrder(ctx context.Context, amountPaise int, receipt string, notes map[string]string) (RzpOrder, error) {
	var o RzpOrder
	err := r.do(ctx, http.MethodPost, "/orders", map[string]any{
		"amount":   amountPaise,
		"currency": "INR",
		"receipt":  receipt,
		"notes":    notes,
	}, &o)
	return o, err
}

func (r *Razorpay) FetchPayment(ctx context.Context, paymentID string) (RzpPayment, error) {
	var p RzpPayment
	err := r.do(ctx, http.MethodGet, "/payments/"+url.PathEscape(paymentID)+"?expand[]=card", nil, &p)
	return p, err
}

func (r *Razorpay) CapturePayment(ctx context.Context, paymentID string, amountPaise int) (RzpPayment, error) {
	var p RzpPayment
	err := r.do(ctx, http.MethodPost, "/payments/"+url.PathEscape(paymentID)+"/capture",
		map[string]any{"amount": amountPaise, "currency": "INR"}, &p)
	return p, err
}

func (r *Razorpay) Refund(ctx context.Context, paymentID string, amountPaise int, notes map[string]string) (RzpRefund, error) {
	var rf RzpRefund
	err := r.do(ctx, http.MethodPost, "/payments/"+url.PathEscape(paymentID)+"/refund",
		map[string]any{"amount": amountPaise, "speed": "normal", "notes": notes}, &rf)
	return rf, err
}

// VerifyPaymentSignature checks the signature Checkout returns to the browser:
// HMAC-SHA256(order_id + "|" + payment_id, key_secret).
func (r *Razorpay) VerifyPaymentSignature(orderID, paymentID, signature string) bool {
	return validHMAC(orderID+"|"+paymentID, signature, r.KeySecret)
}

// VerifyWebhookSignature checks X-Razorpay-Signature: HMAC-SHA256(raw body, webhook secret).
func (r *Razorpay) VerifyWebhookSignature(body []byte, signature string) bool {
	if r.WebhookSecret == "" {
		return false
	}
	return validHMAC(string(body), signature, r.WebhookSecret)
}

func validHMAC(msg, signatureHex, secret string) bool {
	got, err := hex.DecodeString(signatureHex)
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(msg))
	return hmac.Equal(got, mac.Sum(nil))
}

func (r *Razorpay) do(ctx context.Context, method, path string, body any, out any) error {
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, r.BaseURL+path, rdr)
	if err != nil {
		return err
	}
	req.SetBasicAuth(r.KeyID, r.KeySecret)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := r.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("razorpay: %w", err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("razorpay: reading response: %w", err)
	}
	if res.StatusCode/100 != 2 {
		var e struct {
			Error struct {
				Code        string `json:"code"`
				Description string `json:"description"`
			} `json:"error"`
		}
		_ = json.Unmarshal(raw, &e)
		return &RzpError{StatusCode: res.StatusCode, Code: e.Error.Code, Description: e.Error.Description}
	}
	return json.Unmarshal(raw, out)
}
