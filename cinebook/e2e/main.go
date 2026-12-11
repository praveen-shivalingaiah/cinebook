// Command e2e drives a running CineBook server through the whole booking flow
// over HTTP: catalogue → sign-up → hold seats → pay → confirm (via both the
// browser verify call and the Razorpay webhook) → cancel. It also serves a fake
// Razorpay API that the server must be pointed at:
//
//	RAZORPAY_KEY_ID=rzp_test_e2e RAZORPAY_KEY_SECRET=e2e_secret \
//	RAZORPAY_WEBHOOK_SECRET=e2e_webhook_secret \
//	RAZORPAY_API_BASE=http://127.0.0.1:9100/v1  go run .     # in backend/
//	go run . -base http://localhost:8080                        # in e2e/
//
// It exits non-zero on the first failed check.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/cookiejar"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	keyID         = "rzp_test_e2e"
	keySecret     = "e2e_secret"
	webhookSecret = "e2e_webhook_secret" // #nosec G101 -- test-only secret shared with the CI server config
)

var (
	base           = flag.String("base", envOr("E2E_BASE_URL", "http://localhost:8080"), "CineBook server URL")
	fakeAddr       = flag.String("fake-razorpay", envOr("E2E_FAKE_RAZORPAY_ADDR", "127.0.0.1:9100"), "listen address for the fake Razorpay API")
	expectFrontend = flag.Bool("frontend", true, "also check that the server serves the built frontend at /")
	wait           = flag.Duration("wait", 90*time.Second, "how long to wait for the server to become healthy")
)

func main() {
	flag.Parse()
	log.SetFlags(0)

	rzp := newFakeRazorpay(keyID, keySecret)
	ln, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", *fakeAddr)
	if err != nil {
		log.Fatalf("fake Razorpay: %v", err)
	}
	go func() { _ = (&http.Server{Handler: rzp, ReadHeaderTimeout: 5 * time.Second}).Serve(ln) }()
	log.Printf("fake Razorpay listening on http://%s/v1", ln.Addr())

	start := time.Now()
	if err := run(rzp); err != nil {
		log.Printf("\nE2E FAILED after %s: %v", time.Since(start).Round(time.Millisecond), err)
		os.Exit(1)
	}
	log.Printf("\nE2E PASSED in %s", time.Since(start).Round(time.Millisecond))
}

func run(rzp *fakeRazorpay) error {
	anon := newClient()
	step("server is healthy")
	if err := waitHealthy(anon, *wait); err != nil {
		return err
	}

	if *expectFrontend {
		step("frontend is served at / and on client-side routes")
		for _, p := range []string{"/", "/movies/some-movie"} {
			body, status, err := anon.raw(http.MethodGet, p, nil)
			if err != nil {
				return err
			}
			if status != 200 || !strings.Contains(string(body), `id="root"`) {
				return fmt.Errorf("GET %s: status %d, want 200 with the React root element", p, status)
			}
		}
	}

	step("catalogue: cities, movies, shows")
	var cities []struct{ ID string }
	if err := anon.json(http.MethodGet, "/api/cities", nil, 200, &cities); err != nil {
		return err
	}
	if len(cities) == 0 {
		return errors.New("no cities")
	}
	city := cities[0].ID
	var movies []struct{ ID, Title string }
	if err := anon.json(http.MethodGet, "/api/movies?city="+city, nil, 200, &movies); err != nil {
		return err
	}
	if len(movies) == 0 {
		return fmt.Errorf("no movies in %s", city)
	}
	show, free, err := findShow(anon, city, movies)
	if err != nil {
		return err
	}
	log.Printf("    using show %s (%d free seats)", show, len(free))
	if len(free) < 6 {
		return fmt.Errorf("show %s has only %d free seats", show, len(free))
	}

	step("bookings require login")
	if err := anon.json(http.MethodPost, "/api/bookings", map[string]any{"showId": show, "seats": free[:1]}, 401, nil); err != nil {
		return err
	}

	alice, err := signUp("alice")
	if err != nil {
		return err
	}
	bob, err := signUp("bob")
	if err != nil {
		return err
	}

	step("hold seats and pay (browser verify path)")
	seats1 := free[0:2]
	b1, err := hold(alice, show, seats1)
	if err != nil {
		return err
	}
	payID, sig, _ := rzp.pay(b1.Checkout.OrderID)
	var confirmed booking
	if err := alice.json(http.MethodPost, "/api/bookings/"+b1.Booking.ID+"/verify", map[string]string{
		"razorpay_order_id": b1.Checkout.OrderID, "razorpay_payment_id": payID, "razorpay_signature": sig,
	}, 200, &confirmed); err != nil {
		return err
	}
	if confirmed.Status != "confirmed" {
		return fmt.Errorf("after verify: status %q, want confirmed", confirmed.Status)
	}

	step("confirmed seats show as booked and the booking is listed")
	if err := expectBooked(anon, show, seats1, true); err != nil {
		return err
	}
	var mine []booking
	if err := alice.json(http.MethodGet, "/api/bookings", nil, 200, &mine); err != nil {
		return err
	}
	if !slices.ContainsFunc(mine, func(b booking) bool { return b.ID == b1.Booking.ID }) {
		return fmt.Errorf("booking %s missing from GET /api/bookings", b1.Booking.ID)
	}

	step("other users cannot see the booking or take its seats")
	if err := bob.json(http.MethodGet, "/api/bookings/"+b1.Booking.ID, nil, 404, nil); err != nil {
		return err
	}
	if err := bob.json(http.MethodPost, "/api/bookings", map[string]any{"showId": show, "seats": seats1}, 409, nil); err != nil {
		return err
	}

	step("payment confirmed by signed webhook only (browser never calls verify)")
	b2, err := hold(bob, show, free[2:4])
	if err != nil {
		return err
	}
	pay2, _, p2 := rzp.pay(b2.Checkout.OrderID)
	if err := sendWebhook(anon, "evt_e2e_"+pay2, "payment.authorized", p2); err != nil {
		return err
	}
	if err := pollStatus(bob, b2.Booking.ID, "confirmed", 30*time.Second); err != nil {
		return err
	}
	step("webhooks with a bad signature are rejected")
	if err := anon.json(http.MethodPost, "/api/payments/webhook", map[string]string{"event": "payment.captured"}, 401, nil); err != nil {
		return err
	}

	step("cancelling a hold releases its seats")
	seats3 := free[4:6]
	b3, err := hold(alice, show, seats3)
	if err != nil {
		return err
	}
	if err := expectBooked(anon, show, seats3, true); err != nil {
		return err
	}
	var cancelled booking
	if err := alice.json(http.MethodPost, "/api/bookings/"+b3.Booking.ID+"/cancel", map[string]any{}, 200, &cancelled); err != nil {
		return err
	}
	if cancelled.Status != "cancelled" {
		return fmt.Errorf("after cancel: status %q, want cancelled", cancelled.Status)
	}
	if err := expectBooked(anon, show, seats3, false); err != nil {
		return err
	}

	step("each payment was captured exactly once")
	if captures, refunds := rzp.counts(); captures != 2 || refunds != 0 {
		return fmt.Errorf("fake Razorpay saw %d captures and %d refunds, want 2 and 0", captures, refunds)
	}

	step("logout ends the session")
	if err := alice.json(http.MethodPost, "/api/auth/logout", map[string]any{}, 0, nil); err != nil {
		return err
	}
	return alice.json(http.MethodGet, "/api/auth/me", nil, 401, nil)
}

// --- Flow helpers -------------------------------------------------------------

type booking struct {
	ID     string   `json:"id"`
	Status string   `json:"status"`
	Seats  []string `json:"seats"`
}

type checkout struct {
	Booking  booking `json:"booking"`
	Checkout struct {
		KeyID   string `json:"keyId"`
		OrderID string `json:"orderId"`
		Amount  int    `json:"amount"`
	} `json:"checkout"`
}

func signUp(name string) (*client, error) {
	step("sign up " + name)
	c := newClient()
	email := fmt.Sprintf("e2e-%s-%d@example.com", name, time.Now().UnixNano())
	if err := c.json(http.MethodPost, "/api/auth/register", map[string]string{
		"name": "E2E " + name, "email": email, "password": "e2e-password-123",
	}, 201, nil); err != nil {
		return nil, err
	}
	var me struct{ Email string }
	if err := c.json(http.MethodGet, "/api/auth/me", nil, 200, &me); err != nil {
		return nil, err
	}
	if me.Email != email {
		return nil, fmt.Errorf("/api/auth/me returned %q, want %q", me.Email, email)
	}
	return c, nil
}

func hold(c *client, show string, seats []string) (checkout, error) {
	var co checkout
	if err := c.json(http.MethodPost, "/api/bookings", map[string]any{"showId": show, "seats": seats}, 201, &co); err != nil {
		return co, err
	}
	if co.Booking.Status != "pending" || co.Checkout.OrderID == "" || co.Checkout.KeyID != keyID || co.Checkout.Amount <= 0 {
		return co, fmt.Errorf("unexpected checkout response: %+v", co)
	}
	return co, nil
}

// findShow returns the first upcoming show (across movies) and its free seats.
func findShow(c *client, city string, movies []struct{ ID, Title string }) (string, []string, error) {
	for _, m := range movies {
		var theatres []struct {
			Shows []struct{ ID string } `json:"shows"`
		}
		if err := c.json(http.MethodGet, "/api/movies/"+m.ID+"/shows?city="+city, nil, 200, &theatres); err != nil {
			return "", nil, err
		}
		for _, t := range theatres {
			for _, s := range t.Shows {
				free, err := freeSeats(c, s.ID)
				if err != nil {
					return "", nil, err
				}
				if len(free) >= 6 {
					return s.ID, free, nil
				}
			}
		}
	}
	return "", nil, fmt.Errorf("no upcoming show with free seats in %s", city)
}

type showDetail struct {
	SeatsPerRow int                       `json:"seatsPerRow"`
	Tiers       []struct{ Rows []string } `json:"tiers"`
	BookedSeats []string                  `json:"bookedSeats"`
}

func freeSeats(c *client, showID string) ([]string, error) {
	var d showDetail
	if err := c.json(http.MethodGet, "/api/shows/"+showID, nil, 200, &d); err != nil {
		return nil, err
	}
	var free []string
	for _, t := range d.Tiers {
		for _, row := range t.Rows {
			for n := 1; n <= d.SeatsPerRow; n++ {
				if id := row + strconv.Itoa(n); !slices.Contains(d.BookedSeats, id) {
					free = append(free, id)
				}
			}
		}
	}
	return free, nil
}

func expectBooked(c *client, showID string, seats []string, want bool) error {
	var d showDetail
	if err := c.json(http.MethodGet, "/api/shows/"+showID, nil, 200, &d); err != nil {
		return err
	}
	for _, s := range seats {
		if got := slices.Contains(d.BookedSeats, s); got != want {
			return fmt.Errorf("seat %s of show %s: booked=%v, want %v", s, showID, got, want)
		}
	}
	return nil
}

func sendWebhook(c *client, eventID, event string, p payment) error {
	body, _ := json.Marshal(map[string]any{
		"event":   event,
		"payload": map[string]any{"payment": map[string]any{"entity": p}},
	})
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, *base+"/api/payments/webhook", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Razorpay-Signature", hmacHex(string(body), webhookSecret))
	req.Header.Set("X-Razorpay-Event-Id", eventID)
	res, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		b, _ := io.ReadAll(res.Body)
		return fmt.Errorf("webhook: status %d: %s", res.StatusCode, b)
	}
	return nil
}

func pollStatus(c *client, id, want string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	var b booking
	for time.Now().Before(deadline) {
		if err := c.json(http.MethodGet, "/api/bookings/"+id, nil, 200, &b); err != nil {
			return err
		}
		if b.Status == want {
			return nil
		}
		time.Sleep(500 * time.Millisecond)
	}
	return fmt.Errorf("booking %s: status %q after %s, want %q", id, b.Status, timeout, want)
}

func waitHealthy(c *client, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	var last error
	for time.Now().Before(deadline) {
		_, status, err := c.raw(http.MethodGet, "/api/health", nil)
		if err == nil && status == 200 {
			return nil
		}
		last = fmt.Errorf("status %d, err %w", status, err)
		time.Sleep(time.Second)
	}
	return fmt.Errorf("server at %s not healthy after %s: %w", *base, timeout, last)
}

// --- HTTP client --------------------------------------------------------------

type client struct{ http *http.Client }

func newClient() *client {
	jar, _ := cookiejar.New(nil)
	return &client{http: &http.Client{Jar: jar, Timeout: 20 * time.Second}}
}

func (c *client) raw(method, path string, body any) ([]byte, int, error) {
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, 0, err
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(context.Background(), method, *base+path, rdr)
	if err != nil {
		return nil, 0, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.http.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	return b, res.StatusCode, err
}

// json sends body as JSON, checks the status (0 = any 2xx) and decodes into out.
func (c *client) json(method, path string, body any, wantStatus int, out any) error {
	b, status, err := c.raw(method, path, body)
	if err != nil {
		return fmt.Errorf("%s %s: %w", method, path, err)
	}
	if (wantStatus == 0 && status/100 != 2) || (wantStatus != 0 && status != wantStatus) {
		return fmt.Errorf("%s %s: status %d, want %d: %s", method, path, status, wantStatus, bytes.TrimSpace(b))
	}
	if out != nil {
		if err := json.Unmarshal(b, out); err != nil {
			return fmt.Errorf("%s %s: decoding response: %w", method, path, err)
		}
	}
	return nil
}

func step(s string) { log.Printf("==> %s", s) }

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
