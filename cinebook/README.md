# CineBook: movie ticket booking (React + Go)

A movie-ticket booking app: browse movies by city, pick a date and showtime,
choose seats on a live seat map, check out, and view your bookings.

```
backend/   Go REST API (Postgres via pgx; tables are created automatically on startup)
frontend/  React 19 + Vite + React Router
```

## Run it

**0. Postgres.** Either a local install (Homebrew):

```bash
brew services start postgresql@15
createdb cinebook
```

or Docker: `docker compose up -d`, then set
`DATABASE_URL=postgres://cinebook:cinebook@localhost:5432/cinebook?sslmode=disable` in `backend/.env`.
The server creates the tables (`backend/migrations/`) and seeds movies, theatres and a rolling 5-day
window of shows on startup.

**1. Razorpay keys.** Sign up at razorpay.com, switch the Dashboard to **Test Mode**, and generate
API keys (Account & Settings → API Keys). Then:

```bash
cd backend
cp .env.example .env   # paste RAZORPAY_KEY_ID and RAZORPAY_KEY_SECRET
```

`.env` is git-ignored. Never commit the key secret, and never put it in the frontend.

**2. Backend** (port 8080):

```bash
cd backend
go run .
```

**3. Frontend** (port 5173; proxies `/api` to the Go server):

```bash
cd frontend
npm install
npm run dev
```

Open http://localhost:5173.

## Features

- City selector (5 cities), search, and genre/language filters
- Movie detail page with a 5-day date strip and showtimes grouped by theatre
- **Accounts:** sign up / sign in is required to pick seats, pay, and see bookings (browsing is public)
- Advance booking: upcoming releases (Dune: Part Three, Avengers: Doomsday) are bookable from release day, up to 14 days ahead
- Seat map with price tiers (Recliner / Prime / Classic), sold seats, max 10 per booking
- Razorpay payments with **UPI QR code, UPI apps, credit cards and debit cards** (other methods hidden)
- Seats are held for 10 minutes while paying; closing the payment window releases them
- Booking confirmation ticket and a "My Bookings" history per account
- Seat booking can't be double-booked: concurrent requests for the same seat get exactly one winner (HTTP 409 for the rest), and the UI refreshes the seat map when that happens

## Payments (Razorpay)

```
Browser                         Go server                          Razorpay
  | POST /api/bookings  -------->  hold seats (10 min)
  |                                create order  -------------------> /v1/orders
  | <-------- {booking, checkout: keyId, orderId, amount}
  | open Checkout (UPI QR / UPI app / card) ------------------------> customer pays
  | <---------------------------------- {payment_id, order_id, signature}
  | POST /api/bookings/{id}/verify ->  check HMAC signature
  |                                fetch payment, check order+amount, capture --> /v1/payments
  | <-------- confirmed booking    confirm seats
                                   POST /api/payments/webhook <------ payment.captured etc.
```

- **Signature check:** `HMAC-SHA256(order_id|payment_id, key_secret)` is verified on the server, and the
  payment is fetched from Razorpay to confirm it belongs to this booking's order and matches the amount.
- **Capture:** authorised payments are captured by the server, so it works whatever your account's
  auto-capture setting is.
- **Webhook:** the main way bookings get confirmed, so the browser never waits on it. Each
  delivery is signature-checked, stored in `payment_events`, and acknowledged with 200 straight away.
  A background worker then processes it: confirms the booking, records failed attempts, and retries
  errors with backoff. Duplicate deliveries are ignored (by `X-Razorpay-Event-Id`), and events
  survive restarts. Setup:
  1. Expose the backend publicly. Locally: `brew install cloudflared && cloudflared tunnel --url http://localhost:8080`
     (or ngrok), and note the `https://…` URL it prints.
  2. Razorpay Dashboard (Test Mode) → Webhooks → Add: URL `https://<that-host>/api/payments/webhook`,
     choose a secret, and tick `payment.authorized`, `payment.captured`, `payment.failed`, `order.paid`.
  3. Put the same secret in `backend/.env` as `RAZORPAY_WEBHOOK_SECRET` and restart.

  Without the webhook, bookings are still confirmed by the browser's call to `/verify`, but a customer
  who closes the tab mid-payment stays "pending" until their hold expires.
- **Late payments:** if a hold expires and someone else takes the seats before the payment lands, the
  payment is refunded automatically and the booking shows as refunded.
- Payment methods are restricted in `frontend/src/razorpay.js` (`config.display`).

**Testing:** in Test Mode, use Razorpay's test cards and test UPI IDs from their docs
("Test Card and UPI Details"). The backend tests use a fake Razorpay server, so `go test` needs no keys.

**Going live:** complete KYC, swap in `rzp_live_` keys, serve over HTTPS, and set `ALLOWED_ORIGINS` if
the frontend is on another domain.

## Accounts & login

- Passwords are hashed with bcrypt. Sessions are random tokens in an `HttpOnly`, `SameSite=Lax`
  cookie (7 days), and only a SHA-256 hash of each token is stored (`sessions` table).
- The `requireAuth` middleware (`backend/auth.go`) guards `/api/bookings*` and `/api/auth/me`. Users
  only ever see their own bookings; anyone else's booking ID returns 404.
- POST requests to protected endpoints must be `application/json`, which together with the SameSite
  cookie blocks cross-site request forgery. Repeated failed logins for an email are temporarily blocked.
- In production behind HTTPS, set `COOKIE_SECURE=true`.

## Posters

`movies.poster_url` points at an image; movies without one get a generated gradient poster. The Dune
and Doomsday posters in `frontend/public/posters/` are **original artwork, not the official posters**.
If you have licensed official posters, replace those files (or change `PosterURL` in
`backend/seed.go`). The catalogue in `seed.go` is re-synced into the database on every start.

## Database

| Table | Holds |
| ----- | ----- |
| `cities`, `movies`, `theatres`, `shows` | Catalogue (seeded) |
| `users`, `sessions` | Accounts and login sessions |
| `bookings` | Every booking with status (`pending`, `confirmed`, `cancelled`, `expired`, `refunded` …), amounts, Razorpay order/payment IDs, payment method, last payment error |
| `seat_reservations` | Which booking holds each seat (`booking_id` NULL = pre-sold seed seat) |
| `payment_events` | Every Razorpay webhook received: payload, processing attempts, errors |

Seat safety: holding or confirming seats locks the show's row (`SELECT … FOR UPDATE`), so two
customers can never get the same seat, even with several server instances.

```bash
psql cinebook -c "select id, status, total, payment_method, created_at from bookings order by created_at desc limit 20"
```

## API

| Method | Path | Description |
| ------ | ---- | ----------- |
| GET  | `/api/cities` | List cities |
| GET  | `/api/movies?city=bengaluru` | Movies with upcoming shows in a city |
| GET  | `/api/movies/{id}` | Movie details |
| GET  | `/api/movies/{id}/dates?city=…` | Dates with upcoming shows (for the date picker) |
| GET  | `/api/movies/{id}/shows?city=…&date=YYYY-MM-DD` | Shows grouped by theatre |
| POST | `/api/auth/register` | `{name, email, password}` → user + session cookie |
| POST | `/api/auth/login` | `{email, password}` → user + session cookie |
| POST | `/api/auth/logout` | End the session |
| GET  | `/api/auth/me` 🔒 | Current user |
| GET  | `/api/shows/{id}` | Show + seat layout + booked seats |
| POST | `/api/bookings` 🔒 | `{showId, seats: ["D4","D5"]}` → hold seats + Razorpay order |
| POST | `/api/bookings/{id}/verify` 🔒 | Checkout success response → confirmed booking |
| POST | `/api/bookings/{id}/cancel` 🔒 | Release a pending hold |
| POST | `/api/payments/webhook` | Razorpay webhook (signature-checked, stored, processed async) |
| GET  | `/api/bookings/{id}` 🔒 | One of your bookings |
| GET  | `/api/bookings` 🔒 | Your booking history |

🔒 = requires login.

## Tests

Tests use a separate `cinebook_test` database (`createdb cinebook_test`; override with
`TEST_DATABASE_URL`). They are skipped if it isn't reachable.

```bash
cd backend && go test -race ./...
```

## Notes / next steps

- All movies and theatres are fictional seed data.
- No password reset or email verification yet.

## Docker & CI/CD

`docker build -t cinebook .` builds a single image: the Go API plus the built frontend, served on
port 8080. Run it with `DATABASE_URL`, `RAZORPAY_KEY_ID`, `RAZORPAY_KEY_SECRET`,
`RAZORPAY_WEBHOOK_SECRET` and `COOKIE_SECURE=true` (behind HTTPS).

GitHub Actions (`.github/workflows/cinebook.yml` in the repo root) runs on every push and PR
that touches `cinebook/`: golangci-lint, Go tests against Postgres, the frontend build, and an
end-to-end booking flow (`e2e/`) against the Docker image with a fake Razorpay. Pushes to `main`
then publish `ghcr.io/<owner>/cinebook:latest`.
