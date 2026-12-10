-- Accounts ----------------------------------------------------------------------

CREATE TABLE users (
    id            BIGSERIAL PRIMARY KEY,
    name          TEXT NOT NULL,
    email         TEXT NOT NULL UNIQUE, -- stored lower-cased
    password_hash TEXT NOT NULL,        -- bcrypt
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Login sessions. Only a SHA-256 hash of the cookie token is stored, so a
-- database leak doesn't expose usable session tokens.
CREATE TABLE sessions (
    token_hash TEXT PRIMARY KEY,
    user_id    BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at TIMESTAMPTZ NOT NULL
);
CREATE INDEX sessions_user_idx ON sessions (user_id);
CREATE INDEX sessions_expires_idx ON sessions (expires_at);

-- Every new booking belongs to a user (NULL only for bookings made before logins existed).
ALTER TABLE bookings ADD COLUMN user_id BIGINT REFERENCES users(id);
CREATE INDEX bookings_user_idx ON bookings (user_id, created_at DESC);

-- Optional poster image (path or URL). Without one the app draws a gradient poster.
ALTER TABLE movies ADD COLUMN poster_url TEXT;
