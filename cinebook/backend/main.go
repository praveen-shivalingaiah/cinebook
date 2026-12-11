package main

import (
	"bufio"
	"context"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

func main() {
	loadDotEnv(".env")
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		dbURL = defaultDatabaseURL
	}
	db, err := openDB(ctx, dbURL)
	if err != nil {
		log.Fatalf("%v\nIs Postgres running and does the database exist? (see README)", err)
	}
	defer db.Close()
	if err := migrate(ctx, db); err != nil {
		log.Fatalf("migrating database: %v", err)
	}
	if err := seedCatalogue(ctx, db); err != nil {
		log.Fatalf("seeding catalogue: %v", err)
	}
	started := time.Now()
	if err := ensureShows(ctx, db, started); err != nil {
		log.Fatalf("creating shows: %v", err)
	}
	log.Printf("catalogue ready (%s)", time.Since(started).Round(time.Millisecond))

	api := &API{store: NewStore(db, time.Now, holdDuration), staticDir: os.Getenv("STATIC_DIR")}

	keyID, secret := os.Getenv("RAZORPAY_KEY_ID"), os.Getenv("RAZORPAY_KEY_SECRET")
	if keyID != "" && secret != "" {
		api.rzp = NewRazorpay(keyID, secret, os.Getenv("RAZORPAY_WEBHOOK_SECRET"), os.Getenv("RAZORPAY_API_BASE"))
		mode := "LIVE"
		if strings.HasPrefix(keyID, "rzp_test_") {
			mode = "test"
		}
		log.Printf("Razorpay enabled (%s mode)", mode)
		if api.rzp.WebhookSecret == "" {
			log.Printf("RAZORPAY_WEBHOOK_SECRET not set: webhook endpoint disabled")
		}
		api.events = NewEventWorker(db, api.handleEvent)
		go api.events.Run(ctx)
	} else {
		log.Printf("WARNING: RAZORPAY_KEY_ID / RAZORPAY_KEY_SECRET not set; bookings will fail until configured")
	}

	// Keep a rolling window of upcoming shows, and expire lapsed seat holds.
	go runPeriodically(ctx, "ensure shows", time.Hour, func(ctx context.Context) error {
		if err := api.store.DeleteExpiredSessions(ctx); err != nil {
			return err
		}
		return ensureShows(ctx, db, time.Now())
	})
	go runPeriodically(ctx, "expire holds", time.Minute, func(ctx context.Context) error {
		_, err := api.store.ExpireStale(ctx)
		return err
	})

	srv := &http.Server{
		Addr:              listenAddr(),
		Handler:           api.Routes(),
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	}()
	log.Printf("CineBook API listening on %s", srv.Addr)
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatal(err)
	}
}

func listenAddr() string {
	if p := os.Getenv("PORT"); p != "" {
		return ":" + p
	}
	return ":8080"
}

// loadDotEnv reads KEY=VALUE lines from path into the environment without
// overriding variables that are already set. A missing file is fine.
func loadDotEnv(path string) {
	f, err := os.Open(path) // #nosec G304 -- path is the fixed ".env" name, not user input
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k, v = strings.TrimSpace(k), strings.Trim(strings.TrimSpace(v), `"'`)
		if _, set := os.LookupEnv(k); !set {
			os.Setenv(k, v)
		}
	}
}
