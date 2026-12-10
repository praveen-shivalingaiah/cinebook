package main

import (
	"context"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	testPoolOnce sync.Once
	testPool     *pgxpool.Pool
	testPoolErr  error
)

// testDB returns a migrated, freshly seeded test database (TEST_DATABASE_URL,
// default cinebook_test on localhost). Tests are skipped if it's unreachable.
func testDB(t *testing.T, now time.Time) *pgxpool.Pool {
	t.Helper()
	ctx := context.Background()
	testPoolOnce.Do(func() {
		url := os.Getenv("TEST_DATABASE_URL")
		if url == "" {
			url = "postgres://localhost:5432/cinebook_test?sslmode=disable"
		}
		if testPool, testPoolErr = openDB(ctx, url); testPoolErr == nil {
			testPoolErr = migrate(ctx, testPool)
		}
	})
	if testPoolErr != nil {
		t.Skipf("test database unavailable: %v", testPoolErr)
	}
	if _, err := testPool.Exec(ctx, `TRUNCATE payment_events, seat_reservations, bookings, sessions, users, shows, theatres, movies, cities
		RESTART IDENTITY CASCADE`); err != nil {
		t.Fatal(err)
	}
	if err := seedCatalogue(ctx, testPool); err != nil {
		t.Fatal(err)
	}
	if err := ensureShows(ctx, testPool, now); err != nil {
		t.Fatal(err)
	}
	return testPool
}

var testStart = time.Date(2026, 12, 10, 8, 0, 0, 0, time.Local)

func testStore(t *testing.T) *Store {
	return NewStore(testDB(t, testStart), func() time.Time { return testStart }, holdDuration)
}

// testUser returns the user with this email, creating it if needed.
func testUser(t *testing.T, s *Store, email string) User {
	t.Helper()
	ctx := context.Background()
	u, err := s.CreateUser(ctx, "Test "+email, email, "password123")
	if errors.Is(err, ErrEmailTaken) {
		err = s.db.QueryRow(ctx, `SELECT id, name, email, created_at FROM users WHERE email = $1`, normalizeEmail(email)).
			Scan(&u.ID, &u.Name, &u.Email, &u.CreatedAt)
	}
	if err != nil {
		t.Errorf("creating user: %v", err)
	}
	return u
}

var probeSeats = []string{"A1", "A2", "C5", "C6", "J14"}

// pickShow returns an upcoming show where all probeSeats are free.
func pickShow(t *testing.T, s *Store) (Show, []string) {
	t.Helper()
	var id string
	err := s.db.QueryRow(context.Background(), `SELECT id FROM shows sh WHERE starts_at > $1
		AND NOT EXISTS (SELECT 1 FROM seat_reservations r WHERE r.show_id = sh.id AND r.seat = ANY($2))
		ORDER BY id LIMIT 1`, s.now(), probeSeats).Scan(&id)
	if err != nil {
		t.Fatalf("no show with free seats: %v", err)
	}
	d, err := s.ShowDetail(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return d.Show, append([]string(nil), probeSeats...)
}

func TestHoldPricingAndConflict(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	sh, seats := pickShow(t, s)

	b, err := s.HoldSeats(ctx, testUser(t, s, "Asha@Example.com"), BookingRequest{ShowID: sh.ID, Seats: seats[:2]})
	if err != nil {
		t.Fatalf("hold failed: %v", err)
	}
	want := 2 * sh.Tiers[0].Price // A1, A2 are Recliner (first tier)
	if b.Subtotal != want || b.Total != want+want*convenienceFeePct/100 {
		t.Fatalf("pricing: got subtotal %d total %d, want subtotal %d", b.Subtotal, b.Total, want)
	}
	if b.Email != "asha@example.com" || b.Status != StatusPending || b.MovieTitle == "" {
		t.Fatalf("unexpected booking: %+v", b)
	}

	_, err = s.HoldSeats(ctx, testUser(t, s, "ben@x.com"), BookingRequest{ShowID: sh.ID, Seats: []string{seats[1], seats[2]}})
	if !errors.Is(err, ErrSeatTaken) {
		t.Fatalf("expected ErrSeatTaken, got %v", err)
	}
	// The failed hold must not have reserved C5 (transaction rolled back).
	d, _ := s.ShowDetail(ctx, sh.ID)
	for _, seat := range d.BookedSeats {
		if seat == seats[2] {
			t.Fatal("failed hold leaked a reservation")
		}
	}
}

func TestBookingValidation(t *testing.T) {
	s := testStore(t)
	sh, _ := pickShow(t, s)
	u := testUser(t, s, "a@b.co")
	cases := []BookingRequest{
		{ShowID: sh.ID, Seats: []string{"Z1"}},
		{ShowID: sh.ID, Seats: []string{"A99"}},
		{ShowID: sh.ID, Seats: []string{"A3", "A3"}},
		{ShowID: sh.ID, Seats: []string{}},
		{ShowID: "nope", Seats: []string{"A3"}},
	}
	for i, c := range cases {
		if _, err := s.HoldSeats(context.Background(), u, c); err == nil {
			t.Errorf("case %d: expected error", i)
		}
	}
	if _, err := s.HoldSeats(context.Background(), User{}, BookingRequest{ShowID: sh.ID, Seats: []string{"A3"}}); !errors.Is(err, ErrUnauthorized) {
		t.Errorf("anonymous hold: expected ErrUnauthorized, got %v", err)
	}
}

func TestConcurrentHoldSameSeat(t *testing.T) {
	s := testStore(t)
	sh, seats := pickShow(t, s)
	var wg sync.WaitGroup
	var mu sync.Mutex
	wins := 0
	for range 30 {
		wg.Go(func() {
			_, err := s.HoldSeats(context.Background(), testUser(t, s, "x@y.z"), BookingRequest{ShowID: sh.ID, Seats: []string{seats[3]}})
			if err == nil {
				mu.Lock()
				wins++
				mu.Unlock()
			} else if !errors.Is(err, ErrSeatTaken) {
				t.Errorf("unexpected error: %v", err)
			}
		})
	}
	wg.Wait()
	if wins != 1 {
		t.Fatalf("expected exactly 1 successful hold, got %d", wins)
	}
}

func TestPastShowsHidden(t *testing.T) {
	s := testStore(t)
	groups, err := s.ShowsForMovie(context.Background(), "m1", "bengaluru", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(groups) == 0 {
		t.Fatal("expected some shows")
	}
	for _, g := range groups {
		for _, sh := range g.Shows {
			if !sh.StartsAt.After(s.now()) {
				t.Fatalf("past show %s returned", sh.ID)
			}
		}
	}
}

func TestEnsureShowsIsIdempotent(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	count := func() (n int) {
		s.db.QueryRow(ctx, `SELECT count(*) FROM shows`).Scan(&n)
		return
	}
	before := count()
	if err := ensureShows(ctx, s.db, testStart); err != nil {
		t.Fatal(err)
	}
	if after := count(); after != before {
		t.Fatalf("re-running ensureShows changed show count %d -> %d", before, after)
	}
	if err := ensureShows(ctx, s.db, testStart.AddDate(0, 0, 1)); err != nil {
		t.Fatal(err)
	}
	if count() <= before {
		t.Fatal("next day's shows were not added")
	}
}

func TestDataSurvivesRestart(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	sh, seats := pickShow(t, s)
	b, err := s.HoldSeats(ctx, testUser(t, s, "a@x.com"), BookingRequest{ShowID: sh.ID, Seats: seats[:1]})
	if err != nil {
		t.Fatal(err)
	}
	restarted := NewStore(s.db, s.now, holdDuration) // a fresh process sees the same data
	got, err := restarted.Booking(ctx, b.ID)
	if err != nil || got.Seats[0] != seats[0] {
		t.Fatalf("booking not persisted: %v %+v", err, got)
	}
}

func TestExpireStaleFreesSeats(t *testing.T) {
	ctx := context.Background()
	clock := testStart
	s := NewStore(testDB(t, clock), func() time.Time { return clock }, holdDuration)
	sh, seats := pickShow(t, s)
	b, _ := s.HoldSeats(ctx, testUser(t, s, "a@x.com"), BookingRequest{ShowID: sh.ID, Seats: seats[:1]})
	clock = clock.Add(holdDuration + time.Second)
	if n, err := s.ExpireStale(ctx); err != nil || n != 1 {
		t.Fatalf("expected 1 expired, got %d (%v)", n, err)
	}
	var status string
	s.db.QueryRow(ctx, `SELECT status FROM bookings WHERE id = $1`, b.ID).Scan(&status)
	if status != StatusExpired {
		t.Fatalf("stored status %q, want expired", status)
	}
	if _, err := s.HoldSeats(ctx, testUser(t, s, "b@x.com"), BookingRequest{ShowID: sh.ID, Seats: seats[:1]}); err != nil {
		t.Fatalf("seat should be free after expiry: %v", err)
	}
}
