package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"net/mail"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"golang.org/x/crypto/bcrypt"
)

const (
	sessionCookie     = "cinebook_session"
	sessionTTL        = 7 * 24 * time.Hour
	minPasswordLength = 8
	maxPasswordBytes  = 72 // bcrypt limit
)

var (
	ErrUnauthorized    = errors.New("please log in to continue")
	ErrBadCredentials  = errors.New("incorrect email or password")
	ErrEmailTaken      = errors.New("an account with this email already exists")
	ErrTooManyAttempts = errors.New("too many failed login attempts, please try again in a few minutes")
)

// --- Store: users & sessions --------------------------------------------------

func normalizeEmail(e string) string { return strings.ToLower(strings.TrimSpace(e)) }

func (s *Store) CreateUser(ctx context.Context, name, email, password string) (User, error) {
	name, email = strings.TrimSpace(name), normalizeEmail(email)
	if name == "" || utf8.RuneCountInString(name) > 100 {
		return User{}, fmt.Errorf("%w: please enter your name", ErrInvalidInput)
	}
	if addr, err := mail.ParseAddress(email); err != nil || addr.Address != email {
		return User{}, fmt.Errorf("%w: please enter a valid email address", ErrInvalidInput)
	}
	if utf8.RuneCountInString(password) < minPasswordLength || len(password) > maxPasswordBytes {
		return User{}, fmt.Errorf("%w: password must be %d to %d characters", ErrInvalidInput, minPasswordLength, maxPasswordBytes)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return User{}, err
	}
	var u User
	err = s.db.QueryRow(ctx, `INSERT INTO users (name, email, password_hash, created_at) VALUES ($1, $2, $3, $4)
		RETURNING id, name, email, created_at`, name, email, string(hash), s.now()).
		Scan(&u.ID, &u.Name, &u.Email, &u.CreatedAt)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" { // unique_violation
		return User{}, ErrEmailTaken
	}
	return u, err
}

// dummyHash is compared against when the email doesn't exist, so a login for
// an unknown email takes as long as one with a wrong password.
var dummyHash, _ = bcrypt.GenerateFromPassword([]byte("not-a-real-password"), bcrypt.DefaultCost)

func (s *Store) Authenticate(ctx context.Context, email, password string) (User, error) {
	var u User
	var hash string
	err := s.db.QueryRow(ctx, `SELECT id, name, email, created_at, password_hash FROM users WHERE email = $1`,
		normalizeEmail(email)).Scan(&u.ID, &u.Name, &u.Email, &u.CreatedAt, &hash)
	if errors.Is(err, pgx.ErrNoRows) {
		_ = bcrypt.CompareHashAndPassword(dummyHash, []byte(password))
		return User{}, ErrBadCredentials
	} else if err != nil {
		return User{}, err
	}
	if bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) != nil {
		return User{}, ErrBadCredentials
	}
	return u, nil
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// CreateSession returns a new random session token (only its hash is stored).
func (s *Store) CreateSession(ctx context.Context, userID int64) (string, time.Time, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", time.Time{}, err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	expires := s.now().Add(sessionTTL)
	_, err := s.db.Exec(ctx, `INSERT INTO sessions (token_hash, user_id, created_at, expires_at) VALUES ($1, $2, $3, $4)`,
		hashToken(token), userID, s.now(), expires)
	return token, expires, err
}

func (s *Store) UserBySession(ctx context.Context, token string) (User, error) {
	var u User
	err := s.db.QueryRow(ctx, `SELECT u.id, u.name, u.email, u.created_at FROM sessions se
		JOIN users u ON u.id = se.user_id WHERE se.token_hash = $1 AND se.expires_at > $2`,
		hashToken(token), s.now()).Scan(&u.ID, &u.Name, &u.Email, &u.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, ErrUnauthorized
	}
	return u, err
}

func (s *Store) DeleteSession(ctx context.Context, token string) error {
	_, err := s.db.Exec(ctx, `DELETE FROM sessions WHERE token_hash = $1`, hashToken(token))
	return err
}

func (s *Store) DeleteExpiredSessions(ctx context.Context) error {
	_, err := s.db.Exec(ctx, `DELETE FROM sessions WHERE expires_at <= $1`, s.now())
	return err
}

// --- Login throttling ---------------------------------------------------------

// loginLimiter blocks an email after too many failed logins in a time window,
// to slow down password guessing.
type loginLimiter struct {
	mu    sync.Mutex
	fails map[string][]time.Time
}

const (
	maxLoginFailures = 10
	loginFailWindow  = 15 * time.Minute
)

func (l *loginLimiter) recent(key string, now time.Time) []time.Time {
	kept := l.fails[key][:0]
	for _, t := range l.fails[key] {
		if now.Sub(t) < loginFailWindow {
			kept = append(kept, t)
		}
	}
	if len(kept) == 0 {
		delete(l.fails, key)
		return nil
	}
	l.fails[key] = kept
	return kept
}

func (l *loginLimiter) Blocked(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.recent(key, time.Now())) >= maxLoginFailures
}

func (l *loginLimiter) Fail(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.fails == nil {
		l.fails = map[string][]time.Time{}
	}
	l.fails[key] = append(l.recent(key, time.Now()), time.Now())
}

func (l *loginLimiter) Reset(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.fails, key)
}

// --- Middleware ---------------------------------------------------------------

type ctxKey int

const userKey ctxKey = iota

// currentUser returns the logged-in user set by requireAuth.
func currentUser(r *http.Request) User {
	u, _ := r.Context().Value(userKey).(User)
	return u
}

// requireAuth only lets requests with a valid session cookie through, and makes
// the user available via currentUser. State-changing requests must also be
// JSON: browsers can't send that cross-site without a CORS preflight, which
// (with the SameSite cookie) protects against CSRF.
func (a *API) requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/json" {
				writeJSON(w, http.StatusUnsupportedMediaType, errBody("Content-Type must be application/json"))
				return
			}
		}
		c, err := r.Cookie(sessionCookie)
		if err != nil || c.Value == "" {
			writeError(w, ErrUnauthorized)
			return
		}
		u, err := a.store.UserBySession(r.Context(), c.Value)
		if err != nil {
			if errors.Is(err, ErrUnauthorized) {
				clearSessionCookie(w, r)
			}
			writeError(w, err)
			return
		}
		next(w, r.WithContext(context.WithValue(r.Context(), userKey, u)))
	}
}

func secureCookies(r *http.Request) bool {
	return r.TLS != nil || os.Getenv("COOKIE_SECURE") == "true"
}

func setSessionCookie(w http.ResponseWriter, r *http.Request, token string, expires time.Time) {
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: token, Path: "/api", Expires: expires,
		HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: secureCookies(r),
	})
}

func clearSessionCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: "", Path: "/api", MaxAge: -1,
		HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: secureCookies(r),
	})
}

// --- Handlers -----------------------------------------------------------------

type credentials struct {
	Name     string `json:"name"`
	Email    string `json:"email"`
	Password string `json:"password"`
}

func decodeJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<16)
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		writeJSON(w, http.StatusBadRequest, errBody("invalid JSON body"))
		return false
	}
	return true
}

func (a *API) startSession(w http.ResponseWriter, r *http.Request, u User, status int) {
	token, expires, err := a.store.CreateSession(r.Context(), u.ID)
	if err != nil {
		writeError(w, err)
		return
	}
	setSessionCookie(w, r, token, expires)
	writeJSON(w, status, u)
}

func (a *API) register(w http.ResponseWriter, r *http.Request) {
	var c credentials
	if !decodeJSON(w, r, &c) {
		return
	}
	u, err := a.store.CreateUser(r.Context(), c.Name, c.Email, c.Password)
	if err != nil {
		writeError(w, err)
		return
	}
	a.startSession(w, r, u, http.StatusCreated)
}

func (a *API) login(w http.ResponseWriter, r *http.Request) {
	var c credentials
	if !decodeJSON(w, r, &c) {
		return
	}
	key := normalizeEmail(c.Email)
	if a.logins.Blocked(key) {
		writeError(w, ErrTooManyAttempts)
		return
	}
	u, err := a.store.Authenticate(r.Context(), c.Email, c.Password)
	if errors.Is(err, ErrBadCredentials) {
		a.logins.Fail(key)
	}
	if err != nil {
		writeError(w, err)
		return
	}
	a.logins.Reset(key)
	a.startSession(w, r, u, http.StatusOK)
}

func (a *API) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil && c.Value != "" {
		_ = a.store.DeleteSession(r.Context(), c.Value)
	}
	clearSessionCookie(w, r)
	writeJSON(w, http.StatusOK, map[string]string{"status": "logged out"})
}

func (a *API) me(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, currentUser(r))
}
