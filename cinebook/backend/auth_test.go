package main

import (
	"net/http"
	"net/http/cookiejar"
	"strings"
	"testing"
)

func TestBookingEndpointsRequireLogin(t *testing.T) {
	e := newEnv(t)
	anon := &http.Client{}
	for _, c := range []struct{ method, path string }{
		{"POST", "/api/bookings"},
		{"GET", "/api/bookings"},
		{"GET", "/api/bookings/CB123"},
		{"POST", "/api/bookings/CB123/verify"},
		{"POST", "/api/bookings/CB123/cancel"},
		{"GET", "/api/auth/me"},
	} {
		req, _ := http.NewRequest(c.method, e.srv.URL+c.path, strings.NewReader(`{}`))
		req.Header.Set("Content-Type", "application/json")
		res, err := anon.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != 401 {
			t.Errorf("%s %s without login: got %d, want 401", c.method, c.path, res.StatusCode)
		}
	}
	// Browsing stays public.
	res, _ := anon.Get(e.srv.URL + "/api/movies?city=bengaluru")
	res.Body.Close()
	if res.StatusCode != 200 {
		t.Errorf("public movie list: got %d", res.StatusCode)
	}
}

func TestRegisterLoginLogout(t *testing.T) {
	e := newEnv(t) // already registered and logged in as a@x.com
	var me User
	if code := e.call("GET", "/api/auth/me", nil, &me); code != 200 || me.Email != "a@x.com" {
		t.Fatalf("me: %d %+v", code, me)
	}

	// Duplicate email (case-insensitive).
	if code := e.call("POST", "/api/auth/register", credentials{Name: "X", Email: "A@X.com", Password: "password123"}, nil); code != 409 {
		t.Fatalf("duplicate register: got %d, want 409", code)
	}
	// Weak password / bad email.
	if code := e.call("POST", "/api/auth/register", credentials{Name: "X", Email: "new@x.com", Password: "short"}, nil); code != 400 {
		t.Fatalf("short password: got %d, want 400", code)
	}
	if code := e.call("POST", "/api/auth/register", credentials{Name: "X", Email: "not-an-email", Password: "password123"}, nil); code != 400 {
		t.Fatalf("bad email: got %d, want 400", code)
	}

	// Logout ends the session server-side.
	e.call("POST", "/api/auth/logout", nil, nil)
	if code := e.call("GET", "/api/auth/me", nil, nil); code != 401 {
		t.Fatalf("after logout: got %d, want 401", code)
	}

	// Wrong password, unknown email, then the right password.
	if code := e.call("POST", "/api/auth/login", credentials{Email: "a@x.com", Password: "wrong-password"}, nil); code != 401 {
		t.Fatalf("wrong password: got %d", code)
	}
	if code := e.call("POST", "/api/auth/login", credentials{Email: "nobody@x.com", Password: "password123"}, nil); code != 401 {
		t.Fatalf("unknown email: got %d", code)
	}
	if code := e.call("POST", "/api/auth/login", credentials{Email: " A@X.COM ", Password: "password123"}, nil); code != 200 {
		t.Fatalf("login: got %d", code)
	}
	if code := e.call("GET", "/api/auth/me", nil, nil); code != 200 {
		t.Fatalf("me after login: got %d", code)
	}
}

func TestSessionCookieIsHttpOnly(t *testing.T) {
	e := newEnv(t)
	jar, _ := cookiejar.New(nil)
	e.cur = &http.Client{Jar: jar}
	req, _ := http.NewRequest("POST", e.srv.URL+"/api/auth/login", strings.NewReader(`{"email":"a@x.com","password":"password123"}`))
	req.Header.Set("Content-Type", "application/json")
	res, err := e.cur.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	var found bool
	for _, c := range res.Cookies() {
		if c.Name == sessionCookie {
			found = true
			if !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || c.Value == "" {
				t.Fatalf("insecure session cookie: %+v", c)
			}
		}
	}
	if !found {
		t.Fatal("no session cookie set")
	}
}

func TestLoginThrottled(t *testing.T) {
	e := newEnv(t)
	for range maxLoginFailures {
		e.call("POST", "/api/auth/login", credentials{Email: "a@x.com", Password: "wrong-password"}, nil)
	}
	// Even the right password is refused while blocked.
	if code := e.call("POST", "/api/auth/login", credentials{Email: "a@x.com", Password: "password123"}, nil); code != 429 {
		t.Fatalf("expected 429 after repeated failures, got %d", code)
	}
}

func TestUsersOnlySeeTheirOwnBookings(t *testing.T) {
	e := newEnv(t)
	cr := e.checkout(e.seats[:1], "a@x.com")
	e.call("POST", "/api/bookings/"+cr.Booking.ID+"/verify", e.rzp.pay(cr.Checkout.OrderID, "upi", ""), nil)

	e.as("b@x.com")
	if code := e.call("GET", "/api/bookings/"+cr.Booking.ID, nil, nil); code != 404 {
		t.Fatalf("other user's booking: got %d, want 404", code)
	}
	var list []Booking
	e.call("GET", "/api/bookings", nil, &list)
	if len(list) != 0 {
		t.Fatalf("b should have no bookings, got %d", len(list))
	}

	e.as("a@x.com")
	e.call("GET", "/api/bookings", nil, &list)
	if len(list) != 1 || list[0].Name != "User a@x.com" || list[0].Email != "a@x.com" {
		t.Fatalf("a's history: %+v", list)
	}
}

func TestStateChangingRequestsMustBeJSON(t *testing.T) {
	e := newEnv(t)
	req, _ := http.NewRequest("POST", e.srv.URL+"/api/bookings", strings.NewReader(`showId=x`))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded") // what a cross-site form would send
	res, err := e.cur.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("form post: got %d, want 415", res.StatusCode)
	}
}

func TestAdvanceBookingDates(t *testing.T) {
	e := newEnv(t)
	var dates []string
	e.call("GET", "/api/movies/dune-part-three/dates?city=bengaluru", nil, &dates)
	if len(dates) == 0 || dates[0] != "2026-12-18" {
		t.Fatalf("Dune dates should start on release day, got %v", dates)
	}
	var movies []Movie
	e.call("GET", "/api/movies?city=mumbai", nil, &movies)
	var dune, doom bool
	for _, m := range movies {
		dune = dune || (m.ID == "dune-part-three" && m.PosterURL != "")
		doom = doom || (m.ID == "avengers-doomsday" && m.PosterURL != "")
	}
	if !dune || !doom {
		t.Fatalf("expected Dune and Doomsday with posters in listing")
	}
}
