-- Catalogue -------------------------------------------------------------------

CREATE TABLE cities (
    id   TEXT PRIMARY KEY,
    name TEXT NOT NULL
);

CREATE TABLE movies (
    id           TEXT PRIMARY KEY,
    title        TEXT NOT NULL,
    genres       TEXT[] NOT NULL,
    languages    TEXT[] NOT NULL,
    duration_min INT NOT NULL,
    rating       NUMERIC(3,1) NOT NULL,
    certificate  TEXT NOT NULL,
    release_date DATE NOT NULL,
    synopsis     TEXT NOT NULL,
    cast_members TEXT[] NOT NULL,
    poster_color TEXT NOT NULL,
    sort_order   INT NOT NULL
);

CREATE TABLE theatres (
    id      TEXT PRIMARY KEY,
    name    TEXT NOT NULL,
    city_id TEXT NOT NULL REFERENCES cities(id),
    address TEXT NOT NULL
);

CREATE TABLE shows (
    id            TEXT PRIMARY KEY,
    movie_id      TEXT NOT NULL REFERENCES movies(id),
    theatre_id    TEXT NOT NULL REFERENCES theatres(id),
    screen        TEXT NOT NULL,
    format        TEXT NOT NULL,
    language      TEXT NOT NULL,
    starts_at     TIMESTAMPTZ NOT NULL,
    seats_per_row INT NOT NULL,
    tiers         JSONB NOT NULL -- [{name, price, rows}]
);
CREATE INDEX shows_movie_starts_idx ON shows (movie_id, starts_at);

-- Bookings & payments ---------------------------------------------------------

CREATE TABLE bookings (
    id                  TEXT PRIMARY KEY,
    show_id             TEXT NOT NULL REFERENCES shows(id),
    seats               TEXT[] NOT NULL,
    name                TEXT NOT NULL,
    email               TEXT NOT NULL,
    subtotal            INT NOT NULL,
    fee                 INT NOT NULL,
    total               INT NOT NULL,
    -- pending | confirmed | cancelled | expired | refund_pending | refunded
    status              TEXT NOT NULL,
    expires_at          TIMESTAMPTZ NOT NULL,
    razorpay_order_id   TEXT UNIQUE,
    razorpay_payment_id TEXT,
    payment_method      TEXT,
    payment_error       TEXT, -- last failed attempt, from payment.failed
    refund_id           TEXT,
    created_at          TIMESTAMPTZ NOT NULL,
    updated_at          TIMESTAMPTZ NOT NULL,
    confirmed_at        TIMESTAMPTZ
);
CREATE INDEX bookings_email_idx ON bookings (email, created_at DESC);
CREATE INDEX bookings_pending_idx ON bookings (expires_at) WHERE status = 'pending';

-- One row per occupied seat. booking_id NULL = sold outside the app (seed data).
-- A row whose booking is cancelled/expired (or pending past expires_at) is free
-- and may be taken over by a new booking.
CREATE TABLE seat_reservations (
    show_id    TEXT NOT NULL REFERENCES shows(id),
    seat       TEXT NOT NULL,
    booking_id TEXT REFERENCES bookings(id),
    PRIMARY KEY (show_id, seat)
);
CREATE INDEX seat_reservations_booking_idx ON seat_reservations (booking_id);

-- Every Razorpay webhook delivery, stored before processing. Gives an audit
-- trail, deduplicates retries (event_id), and lets failed events be retried.
CREATE TABLE payment_events (
    id           BIGSERIAL PRIMARY KEY,
    event_id     TEXT UNIQUE,          -- X-Razorpay-Event-Id header
    event        TEXT NOT NULL,        -- e.g. payment.captured
    order_id     TEXT,
    payment_id   TEXT,
    payload      JSONB NOT NULL,
    received_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    processed_at TIMESTAMPTZ,
    attempts     INT NOT NULL DEFAULT 0,
    next_attempt_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_error   TEXT
);
CREATE INDEX payment_events_todo_idx ON payment_events (next_attempt_at) WHERE processed_at IS NULL;
CREATE INDEX payment_events_order_idx ON payment_events (order_id);
