package main

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"strings"
)

type API struct {
	store    *Store
	rzp      *Razorpay // nil when Razorpay keys aren't configured
	events   *EventWorker
	payLocks keyedMutex
	logins   loginLimiter

	staticDir string // built frontend to serve at /, if set (STATIC_DIR)
}

func (a *API) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, r *http.Request) {
		if err := a.store.db.Ping(r.Context()); err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "database unavailable"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /api/cities", a.listCities)
	mux.HandleFunc("GET /api/movies", a.listMovies)
	mux.HandleFunc("GET /api/movies/{id}", a.getMovie)
	mux.HandleFunc("GET /api/movies/{id}/shows", a.listShows)
	mux.HandleFunc("GET /api/movies/{id}/dates", a.listShowDates)
	mux.HandleFunc("GET /api/shows/{id}", a.getShow)

	// Accounts
	mux.HandleFunc("POST /api/auth/register", a.register)
	mux.HandleFunc("POST /api/auth/login", a.login)
	mux.HandleFunc("POST /api/auth/logout", a.logout)
	mux.HandleFunc("GET /api/auth/me", a.requireAuth(a.me))

	// Booking requires a logged-in user.
	mux.HandleFunc("POST /api/bookings", a.requireAuth(a.createBooking))
	mux.HandleFunc("GET /api/bookings", a.requireAuth(a.listBookings))
	mux.HandleFunc("GET /api/bookings/{id}", a.requireAuth(a.getBooking))
	mux.HandleFunc("POST /api/bookings/{id}/verify", a.requireAuth(a.verifyPayment))
	mux.HandleFunc("POST /api/bookings/{id}/cancel", a.requireAuth(a.cancelBooking))

	// Server-to-server from Razorpay (authenticated by signature, not session).
	mux.HandleFunc("POST /api/payments/webhook", a.webhook)

	if a.staticDir != "" {
		mux.Handle("GET /", spaHandler(a.staticDir))
	}
	return withCORS(withLogging(mux))
}

func (a *API) listCities(w http.ResponseWriter, r *http.Request) {
	respond[[]City](w, http.StatusOK)(a.store.Cities(r.Context()))
}

func (a *API) listMovies(w http.ResponseWriter, r *http.Request) {
	respond[[]Movie](w, http.StatusOK)(a.store.Movies(r.Context(), r.URL.Query().Get("city")))
}

func (a *API) getMovie(w http.ResponseWriter, r *http.Request) {
	m, err := a.store.Movie(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, m)
}

func (a *API) listShows(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if q.Get("city") == "" {
		writeJSON(w, http.StatusBadRequest, errBody("city query parameter is required"))
		return
	}
	shows, err := a.store.ShowsForMovie(r.Context(), r.PathValue("id"), q.Get("city"), q.Get("date"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, shows)
}

func (a *API) listShowDates(w http.ResponseWriter, r *http.Request) {
	city := r.URL.Query().Get("city")
	if city == "" {
		writeJSON(w, http.StatusBadRequest, errBody("city query parameter is required"))
		return
	}
	respond[[]string](w, http.StatusOK)(a.store.ShowDates(r.Context(), r.PathValue("id"), city))
}

func (a *API) getShow(w http.ResponseWriter, r *http.Request) {
	d, err := a.store.ShowDetail(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, d)
}

// listBookings returns the logged-in user's booking history.
func (a *API) listBookings(w http.ResponseWriter, r *http.Request) {
	respond[[]Booking](w, http.StatusOK)(a.store.BookingsByUser(r.Context(), currentUser(r).ID))
}

func (a *API) getBooking(w http.ResponseWriter, r *http.Request) {
	respond[Booking](w, http.StatusOK)(a.ownBooking(r))
}

// ownBooking loads the booking in the URL if it belongs to the logged-in user.
// Someone else's booking is reported as not found, so IDs can't be probed.
func (a *API) ownBooking(r *http.Request) (Booking, error) {
	b, err := a.store.Booking(r.Context(), r.PathValue("id"))
	if err != nil {
		return Booking{}, err
	}
	if b.UserID != currentUser(r).ID {
		return Booking{}, ErrNotFound
	}
	return b, nil
}

// --- helpers ---

// respond writes v as JSON, or the error.
func respond[T any](w http.ResponseWriter, status int) func(T, error) {
	return func(v T, err error) {
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, status, v)
	}
}

func errBody(msg string) map[string]string { return map[string]string{"error": msg} }

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	msg := err.Error()
	var rzpErr *RzpError
	switch {
	case errors.Is(err, ErrNotFound):
		status = http.StatusNotFound
	case errors.Is(err, ErrSeatTaken), errors.Is(err, ErrSeatsLost), errors.Is(err, ErrNotPending):
		status = http.StatusConflict
	case errors.Is(err, ErrInvalidSeat), errors.Is(err, ErrInvalidInput), errors.Is(err, ErrShowStarted),
		errors.Is(err, ErrBadSignature), errors.Is(err, ErrOrderMismatch):
		status = http.StatusBadRequest
	case errors.Is(err, ErrPaymentNotPaid):
		status = http.StatusPaymentRequired
	case errors.Is(err, ErrUnauthorized), errors.Is(err, ErrBadCredentials):
		status = http.StatusUnauthorized
	case errors.Is(err, ErrEmailTaken):
		status = http.StatusConflict
	case errors.Is(err, ErrTooManyAttempts):
		status = http.StatusTooManyRequests
	case errors.As(err, &rzpErr):
		log.Printf("razorpay error: %v", err)
		status, msg = http.StatusBadGateway, "payment provider error, please try again"
	}
	if status == http.StatusInternalServerError {
		log.Printf("internal error: %v", err)
		msg = "internal error"
	}
	writeJSON(w, status, errBody(msg))
}

func withLogging(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log.Printf("%s %q", r.Method, r.URL.RequestURI()) // #nosec G706 -- %q escapes control characters
		next.ServeHTTP(w, r)
	})
}

// withCORS allows the Vite dev server (or ALLOWED_ORIGINS) to call the API.
func withCORS(next http.Handler) http.Handler {
	allowed := map[string]bool{"http://localhost:5173": true, "http://127.0.0.1:5173": true}
	if v := os.Getenv("ALLOWED_ORIGINS"); v != "" {
		for _, o := range strings.Split(v, ",") {
			allowed[strings.TrimSpace(o)] = true
		}
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if origin := r.Header.Get("Origin"); allowed[origin] {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Vary", "Origin")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
			w.Header().Set("Access-Control-Allow-Credentials", "true")
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}
