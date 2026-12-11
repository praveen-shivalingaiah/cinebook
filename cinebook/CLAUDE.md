# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

CineBook is a movie-ticket booking app: React (Vite) frontend in `frontend/`, Go API in `backend/`, Postgres for storage, Razorpay for payments. This folder lives inside a larger git repo (a portfolio site) whose root is one level up.

## Commands

Backend (run from `backend/`; it reads `.env` from the current directory):

```bash
go run .                               # API on :8080; migrates + seeds the DB on startup
go test -race ./...                    # all tests (needs Postgres, see below)
go test -race -run TestWebhook ./...   # single test / pattern
go vet ./... && gofmt -l .
golangci-lint run ./...                # config: ../.golangci.yml (shared with e2e/); v2.x
```

End-to-end (`e2e/`, its own stdlib-only Go module): drives a running server over HTTP through catalogue → sign-up → hold → pay (verify and webhook paths) → cancel, while serving a fake Razorpay API on :9100. Start the server against a scratch DB with `RAZORPAY_KEY_ID=rzp_test_e2e RAZORPAY_KEY_SECRET=e2e_secret RAZORPAY_WEBHOOK_SECRET=e2e_webhook_secret RAZORPAY_API_BASE=http://127.0.0.1:9100/v1` (plus `STATIC_DIR=../frontend/dist` to check the frontend, or pass `-frontend=false`), then `cd e2e && go run . -base http://localhost:8080`. It needs a DB with free seats, so don't point it at real data.

CI/CD: `.github/workflows/cinebook.yml` at the **outer repo root** runs lint, `go test -race` (fails on any SKIP), and the frontend build in parallel; then builds the Docker image (`Dockerfile` here) and runs the e2e driver against it; on `main` it pushes `ghcr.io/<owner>/cinebook:{latest,sha-…}`.

Frontend (run from `frontend/`; Node is installed via nvm, so `export PATH="$HOME/.nvm/versions/node/v22.22.2/bin:$PATH"` if `npm` is missing):

```bash
npm run dev     # :5173, proxies /api to :8080 (override with API_URL=http://localhost:PORT)
npm run build   # the only frontend check; there are no frontend tests or lint
```

Postgres: Homebrew `postgresql@15` (`brew services start postgresql@15`), databases `cinebook` (app) and `cinebook_test` (tests), or `docker compose up -d` at this folder's root. Config: `DATABASE_URL`, `TEST_DATABASE_URL`, `RAZORPAY_KEY_ID`, `RAZORPAY_KEY_SECRET`, `RAZORPAY_WEBHOOK_SECRET`, `COOKIE_SECURE`, `ALLOWED_ORIGINS`, `PORT`, `STATIC_DIR`, `RAZORPAY_API_BASE` (tests/e2e only) (see `backend/.env.example`). Without Razorpay keys the server runs, but `POST /api/bookings` returns 503.

Tests **skip** (rather than fail) when the test DB is unreachable, so check the `-v` output for `SKIP`. Each test TRUNCATEs every table in `cinebook_test` and re-seeds it, so tests must not run in parallel. Payment tests run against an in-process fake Razorpay (`fakeRazorpay` in `payments_test.go`), not the real API.

## Architecture

Backend is a single `package main` using the standard library `net/http` (Go 1.22+ method/path patterns) plus `pgx/v5`. No ORM, no web framework.

- **`handlers.go`**: route table, error→status mapping in `writeError` (add a case there for any new sentinel error), CORS. **`auth.go`**: users, sessions, `requireAuth` middleware, login throttling. **`payments.go`**: booking/checkout/verify/cancel/webhook handlers and `finalize`. **`worker.go`**: webhook event worker and periodic jobs. **`store.go`**: all SQL. **`seed.go`**: catalogue + show generation. **`razorpay.go`**: minimal REST client + HMAC checks.
- **`static.go`**: when `STATIC_DIR` is set (the Docker image sets it), serves the built frontend at `/` with an `index.html` fallback for client-side routes; unknown `/api/` paths stay JSON 404.
- **Migrations**: `backend/migrations/NNN_*.sql`, embedded and applied in order at startup (`db.go`), tracked in `schema_migrations`. Add a new numbered file; never edit an applied one.
- **Time**: `Store.now` is injected so tests control the clock. Use `s.now()` (not `time.Now()` or SQL `now()`) for anything compared with holds and show times. Dates are in server-local time.

### Booking lifecycle (spans store.go, payments.go, worker.go)

1. `POST /api/bookings` → `HoldSeats` creates a `pending` booking with `expires_at = now + 10 min` and points `seat_reservations` rows at it, then a Razorpay order is created (`AttachOrder`). If order creation fails, the hold is released.
2. The browser opens Razorpay Checkout (`frontend/src/razorpay.js`). Its success response goes to `POST /api/bookings/{id}/verify` **without the UI waiting**: the frontend navigates to `/bookings/{id}`, which polls until the status changes.
3. `finalize` (shared by verify and the webhook worker) fetches the payment from Razorpay, checks order ID and amount, captures it if only `authorized`, then calls `Store.Confirm`. A per-booking `keyedMutex` stops verify and the webhook from capturing twice.
4. `Confirm` is idempotent. If the hold lapsed and another booking has since taken a seat, the booking becomes `refund_pending`, `finalize` issues a refund, and it becomes `refunded` (the API returns 409 `ErrSeatsLost`).
5. Statuses: `pending | confirmed | cancelled | expired | refund_pending | refunded`. A lapsed `pending` is *reported* as `expired` by `scanBooking` before the minutely `ExpireStale` job persists it.

**Seat availability** is defined in one place, `takenCond()` in `store.go`: a reservation row blocks a seat if `booking_id IS NULL` (pre-sold seed seat), its booking is `confirmed`, or it's `pending` and unexpired. Rows belonging to expired/cancelled bookings are free and get overwritten by `claimSeats` (upsert). **Concurrency safety comes from locking the show row (`SELECT … FROM shows … FOR UPDATE`) before checking/claiming seats**; any new code path that takes seats must do the same.

**Webhook** (`POST /api/payments/webhook`): verifies `X-Razorpay-Signature`, inserts into `payment_events` (deduped by `X-Razorpay-Event-Id`), returns 200 immediately, and kicks `EventWorker`. The worker claims events with `FOR UPDATE SKIP LOCKED`, retries failures with exponential backoff (max 10 attempts), and calls `API.handleEvent`. Events for unknown orders are marked processed, not retried.

### Auth

Session tokens are random. Only their SHA-256 hash is stored (`sessions`), in an `HttpOnly`, `SameSite=Lax` cookie scoped to `/api`. `requireAuth` puts the `User` in the request context (`currentUser(r)`) and rejects non-JSON POSTs (CSRF defence). It guards `/api/bookings*` and `/api/auth/me`; catalogue endpoints are public. Handlers load bookings through `ownBooking`, which returns 404 (not 403) for other users' bookings. Booking name/email come from the account, not the request body.

### Catalogue & seed data

`seed.go` is the source of truth for cities, theatres and movies: they're **upserted on every start**, so edit `seedMovies` rather than the DB. `ensureShows` generates a rolling 14-day window of shows with deterministic IDs (`<theatre>-<movie>-<YYYYMMDD>-<HHMM>`) and a hash-seeded RNG, so re-running it is idempotent. Pre-sold seats are only added to newly inserted shows. No shows are created before a movie's `ReleaseDate` (advance booking), and `blockbuster` movies play in every theatre. The first two movies (Dune: Part Three, Avengers: Doomsday) are real releases with details as announced. Their posters in `frontend/public/posters/` are original artwork, not official posters; all other titles are fictional.

### Frontend

React 19 + React Router 7, plain CSS (`src/styles.css`), no state library. `App.jsx` holds global context (`useApp()`: city, search, `user`; `undefined` = session check in progress, `null` = logged out) and the `RequireLogin` route wrapper. `src/api.js` is the only place that calls the backend: it sends cookies (`credentials: 'include'`) and dispatches an `auth:expired` window event on any 401 outside `/auth/*`, which logs the user out in `App`.

Coupled values to keep in sync by hand: the convenience fee (`convenienceFeePct` in `store.go` ↔ `FEE_PCT` in `SeatSelect.jsx`) and the max seats per booking (`maxSeatsPerBooking` ↔ `MAX_SEATS`). The seat-hold duration (`holdDuration`) drives the Razorpay Checkout `timeout`, via `booking.expiresAt`.

Razorpay payment methods are limited to UPI QR, UPI intent, and credit/debit cards via `config.display` in `razorpay.js`. The `flows`/`types` instrument keys there were not confirmed in Razorpay's docs; if Razorpay ignores them it shows all UPI/card options. UPI Collect was deprecated by Razorpay in Feb 2026, so it's intentionally left out.
