package main

import (
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"math/rand"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var seedCities = []City{
	{ID: "bengaluru", Name: "Bengaluru"},
	{ID: "mumbai", Name: "Mumbai"},
	{ID: "delhi", Name: "Delhi NCR"},
	{ID: "hyderabad", Name: "Hyderabad"},
	{ID: "chennai", Name: "Chennai"},
}

// The first two are real upcoming releases. Release dates, runtimes and cast
// are as announced at the time of writing; check and update them here (the
// catalogue is re-synced from this file on every start). Their posters are
// original artwork in frontend/public/posters/; replace those files with
// licensed official posters if you have them. All other titles are fictional.
var seedMovies = []Movie{
	{ID: "dune-part-three", Title: "Dune: Part Three", Genres: []string{"Sci-Fi", "Adventure", "Drama"}, Languages: []string{"English", "Hindi"},
		DurationMin: 165, Rating: 0, Certificate: "U/A 13+", ReleaseDate: "2026-12-18",
		Synopsis:    "Years after his rise to power, Paul Atreides rules as Emperor, but the holy war waged in his name has spread across the universe, and conspirators move against his throne. Denis Villeneuve concludes his adaptation of Frank Herbert's saga, based on Dune Messiah.",
		Cast:        []string{"Timothée Chalamet", "Zendaya", "Florence Pugh", "Jason Momoa", "Robert Pattinson", "Anya Taylor-Joy"},
		PosterColor: "#c2410c", PosterURL: "/posters/dune-part-three.svg", blockbuster: true},
	{ID: "avengers-doomsday", Title: "Avengers: Doomsday", Genres: []string{"Action", "Sci-Fi", "Adventure"}, Languages: []string{"English", "Hindi", "Tamil", "Telugu"},
		DurationMin: 150, Rating: 0, Certificate: "U/A 13+", ReleaseDate: "2026-12-18",
		Synopsis:    "Earth's mightiest heroes face their greatest threat yet as Victor von Doom rises, uniting heroes from across the multiverse in a fight for the fate of every reality. Directed by Anthony and Joe Russo.",
		Cast:        []string{"Robert Downey Jr.", "Chris Hemsworth", "Anthony Mackie", "Sebastian Stan", "Florence Pugh", "Pedro Pascal", "Vanessa Kirby", "Patrick Stewart"},
		PosterColor: "#166534", PosterURL: "/posters/avengers-doomsday.svg", blockbuster: true},
	{ID: "m1", Title: "The Last Monsoon", Genres: []string{"Drama", "Romance"}, Languages: []string{"Hindi", "English"}, DurationMin: 142, Rating: 8.6, Certificate: "U/A", ReleaseDate: "2026-11-28",
		Synopsis: "Two strangers stranded in a hill town during the year's final storm discover that some journeys only begin when the roads close.",
		Cast:     []string{"Aarav Mehta", "Isha Rao", "Kabir Sen"}, PosterColor: "#1e6091"},
	{ID: "m2", Title: "Circuit Breaker", Genres: []string{"Action", "Sci-Fi"}, Languages: []string{"English", "Hindi", "Tamil"}, DurationMin: 128, Rating: 7.9, Certificate: "U/A", ReleaseDate: "2026-12-05",
		Synopsis: "A rogue engineer has 24 hours to shut down the city-wide AI grid she helped build before it locks millions out of their own homes.",
		Cast:     []string{"Nina Kapoor", "Rohan Das", "Meera Iyer"}, PosterColor: "#c1121f"},
	{ID: "m3", Title: "Kitchen Kings", Genres: []string{"Comedy", "Family"}, Languages: []string{"Kannada", "Telugu"}, DurationMin: 118, Rating: 8.1, Certificate: "U", ReleaseDate: "2026-11-21",
		Synopsis: "Three feuding brothers must run their late grandmother's restaurant together for one month to claim their inheritance.",
		Cast:     []string{"Suresh Gowda", "Pavan Kumar", "Lakshmi N"}, PosterColor: "#f4a261"},
	{ID: "m4", Title: "Silent Frequency", Genres: []string{"Thriller", "Mystery"}, Languages: []string{"English", "Hindi"}, DurationMin: 134, Rating: 8.3, Certificate: "A", ReleaseDate: "2026-12-01",
		Synopsis: "A late-night radio host starts receiving calls that predict crimes one hour before they happen.",
		Cast:     []string{"Vikram Joshi", "Ananya Pillai"}, PosterColor: "#3d405b"},
	{ID: "m5", Title: "Paper Kites", Genres: []string{"Animation", "Adventure"}, Languages: []string{"English", "Hindi", "Tamil", "Telugu"}, DurationMin: 102, Rating: 8.8, Certificate: "U", ReleaseDate: "2026-11-14",
		Synopsis: "A shy kite-maker's paper creations come alive on the eve of the city's great kite festival.",
		Cast:     []string{"Voice: Tara Bose", "Voice: Dev Arora"}, PosterColor: "#2a9d8f"},
	{ID: "m6", Title: "Ironwood", Genres: []string{"Action", "Drama"}, Languages: []string{"Tamil", "Telugu", "Hindi"}, DurationMin: 156, Rating: 7.4, Certificate: "U/A", ReleaseDate: "2026-12-08",
		Synopsis: "A forest ranger takes on a timber cartel when the last old-growth forest in the valley is marked for clearing.",
		Cast:     []string{"Arjun Reddy", "Kavya Menon", "Prakash Raj"}, PosterColor: "#386641"},
	{ID: "m7", Title: "Midnight Express Lane", Genres: []string{"Comedy", "Crime"}, Languages: []string{"Hindi"}, DurationMin: 124, Rating: 7.2, Certificate: "U/A", ReleaseDate: "2026-11-30",
		Synopsis: "A cab driver accidentally becomes the getaway driver for the clumsiest heist crew in Mumbai.",
		Cast:     []string{"Rajat Malhotra", "Simran Gill"}, PosterColor: "#7b2cbf"},
	{ID: "m8", Title: "Orbit of Echoes", Genres: []string{"Sci-Fi", "Drama"}, Languages: []string{"English"}, DurationMin: 149, Rating: 8.5, Certificate: "U/A", ReleaseDate: "2026-11-07",
		Synopsis: "The sole crew member of a deep-space relay station begins hearing messages from a ship that vanished 40 years ago.",
		Cast:     []string{"Elena Ward", "Sam Okafor"}, PosterColor: "#023047"},
}

var theatreNames = []string{"Aurora Cineplex", "Lumiere Screens", "Starline Multiplex", "Moonbeam Cinemas"}
var areas = map[string][]string{
	"bengaluru": {"Koramangala", "Whitefield", "Indiranagar", "Jayanagar"},
	"mumbai":    {"Andheri West", "Lower Parel", "Powai", "Bandra"},
	"delhi":     {"Saket", "Gurugram Cyber Hub", "Noida Sector 18", "Connaught Place"},
	"hyderabad": {"Hitech City", "Banjara Hills", "Kukatpally", "Gachibowli"},
	"chennai":   {"T. Nagar", "Velachery", "Anna Nagar", "OMR"},
}

var standardTiers = []SeatTier{
	{Name: "Recliner", Price: 450, Rows: []string{"A", "B"}},
	{Name: "Prime", Price: 250, Rows: []string{"C", "D", "E", "F", "G"}},
	{Name: "Classic", Price: 160, Rows: []string{"H", "I", "J"}},
}

var showTimes = []struct{ h, m int }{{10, 0}, {13, 15}, {16, 30}, {19, 45}, {22, 30}}

const showWindowDays = 14 // shows are bookable up to two weeks ahead

// rngFor returns a random source that is stable for a key, so the generated
// catalogue is identical on every run and restarts never change existing shows.
func rngFor(key string) *rand.Rand {
	h := fnv.New64a()
	h.Write([]byte(key))
	return rand.New(rand.NewSource(int64(h.Sum64()))) // #nosec G404 G115 -- deterministic seed (wraparound intended), not security-sensitive
}

func theatreID(cityID string, i int) string { return fmt.Sprintf("%s-t%d", cityID, i+1) }

// seedCatalogue inserts cities, movies and theatres. Safe to run on every start.
func seedCatalogue(ctx context.Context, db *pgxpool.Pool) error {
	b := &pgx.Batch{}
	for _, c := range seedCities {
		b.Queue(`INSERT INTO cities (id, name) VALUES ($1, $2) ON CONFLICT (id) DO NOTHING`, c.ID, c.Name)
		for i, tn := range theatreNames {
			b.Queue(`INSERT INTO theatres (id, name, city_id, address) VALUES ($1, $2, $3, $4) ON CONFLICT (id) DO NOTHING`,
				theatreID(c.ID, i), fmt.Sprintf("%s: %s", tn, areas[c.ID][i]), c.ID, fmt.Sprintf("%s, %s", areas[c.ID][i], c.Name))
		}
	}
	for i, m := range seedMovies {
		// Upsert: seed.go is the source of truth for the catalogue.
		b.Queue(`INSERT INTO movies (id, title, genres, languages, duration_min, rating, certificate, release_date,
				synopsis, cast_members, poster_color, poster_url, sort_order)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,NULLIF($12, ''),$13)
			ON CONFLICT (id) DO UPDATE SET title = EXCLUDED.title, genres = EXCLUDED.genres,
				languages = EXCLUDED.languages, duration_min = EXCLUDED.duration_min, rating = EXCLUDED.rating,
				certificate = EXCLUDED.certificate, release_date = EXCLUDED.release_date, synopsis = EXCLUDED.synopsis,
				cast_members = EXCLUDED.cast_members, poster_color = EXCLUDED.poster_color,
				poster_url = EXCLUDED.poster_url, sort_order = EXCLUDED.sort_order`,
			m.ID, m.Title, m.Genres, m.Languages, m.DurationMin, m.Rating, m.Certificate, m.ReleaseDate,
			m.Synopsis, m.Cast, m.PosterColor, m.PosterURL, i)
	}
	return db.SendBatch(ctx, b).Close()
}

// ensureShows creates shows for today and the next few days if they don't exist
// yet, plus some pre-sold seats on each new show so seat maps look realistic.
// Run at startup and periodically so the window keeps rolling forward.
func ensureShows(ctx context.Context, db *pgxpool.Pool, now time.Time) error {
	day0 := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	type newShow struct {
		Show
		sold []string
	}
	var shows []newShow
	for _, c := range seedCities {
		for i := range theatreNames {
			tid := theatreID(c.ID, i)
			for _, m := range seedMovies {
				pick := rngFor(tid + "/" + m.ID)
				if pick.Intn(10) < 3 && !m.blockbuster { // ~30% of theatres don't play a given movie
					continue
				}
				release, err := time.ParseInLocation("2006-01-02", m.ReleaseDate, now.Location())
				if err != nil {
					return fmt.Errorf("movie %s: bad release date: %w", m.ID, err)
				}
				skipSlot := 4 // out of 10
				if m.blockbuster {
					skipSlot = 1
				}
				lang := m.Languages[pick.Intn(len(m.Languages))]
				format := []string{"2D", "2D", "3D", "IMAX 2D", "4DX"}[pick.Intn(5)]
				screen := fmt.Sprintf("Audi %d", pick.Intn(6)+1)
				for d := 0; d < showWindowDays; d++ {
					day := day0.AddDate(0, 0, d)
					if day.Before(release) {
						continue // advance booking opens for release day onwards
					}
					for _, st := range showTimes {
						id := fmt.Sprintf("%s-%s-%s-%02d%02d", tid, m.ID, day.Format("20060102"), st.h, st.m)
						r := rngFor(id)
						if r.Intn(10) < skipSlot {
							continue
						}
						tiers := make([]SeatTier, len(standardTiers))
						copy(tiers, standardTiers)
						if format != "2D" {
							for k := range tiers {
								tiers[k].Price += 100
							}
						}
						sh := newShow{Show: Show{
							ID: id, MovieID: m.ID, TheatreID: tid, Screen: screen, Format: format, Language: lang,
							StartsAt:    day.Add(time.Duration(st.h)*time.Hour + time.Duration(st.m)*time.Minute),
							Tiers:       tiers,
							SeatsPerRow: 14,
						}}
						seen := map[string]bool{}
						for n := r.Intn(45); n > 0; n-- {
							seat := fmt.Sprintf("%c%d", 'A'+r.Intn(10), r.Intn(sh.SeatsPerRow)+1)
							if !seen[seat] {
								seen[seat] = true
								sh.sold = append(sh.sold, seat)
							}
						}
						shows = append(shows, sh)
					}
				}
			}
		}
	}

	tx, err := db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	b := &pgx.Batch{}
	for _, sh := range shows {
		tiers, _ := json.Marshal(sh.Tiers)
		b.Queue(`INSERT INTO shows (id, movie_id, theatre_id, screen, format, language, starts_at, seats_per_row, tiers)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9) ON CONFLICT (id) DO NOTHING`,
			sh.ID, sh.MovieID, sh.TheatreID, sh.Screen, sh.Format, sh.Language, sh.StartsAt, sh.SeatsPerRow, tiers)
	}
	br := tx.SendBatch(ctx, b)
	var rows [][]any
	for _, sh := range shows {
		tag, err := br.Exec()
		if err != nil {
			br.Close()
			return fmt.Errorf("inserting show %s: %w", sh.ID, err)
		}
		if tag.RowsAffected() == 1 { // newly created: add its pre-sold seats
			for _, seat := range sh.sold {
				rows = append(rows, []any{sh.ID, seat})
			}
		}
	}
	if err := br.Close(); err != nil {
		return err
	}
	if len(rows) > 0 {
		if _, err := tx.CopyFrom(ctx, pgx.Identifier{"seat_reservations"}, []string{"show_id", "seat"}, pgx.CopyFromRows(rows)); err != nil {
			return fmt.Errorf("seeding sold seats: %w", err)
		}
	}
	return tx.Commit(ctx)
}
