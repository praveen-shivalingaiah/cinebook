package main

import "time"

type City struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type Movie struct {
	ID          string   `json:"id"`
	Title       string   `json:"title"`
	Genres      []string `json:"genres"`
	Languages   []string `json:"languages"`
	DurationMin int      `json:"durationMin"`
	Rating      float64  `json:"rating"`
	Certificate string   `json:"certificate"`
	ReleaseDate string   `json:"releaseDate"`
	Synopsis    string   `json:"synopsis"`
	Cast        []string `json:"cast"`
	PosterColor string   `json:"posterColor"`         // gradient used when there is no poster image
	PosterURL   string   `json:"posterUrl,omitempty"` // poster image path or URL

	blockbuster bool // seed hint: plays in every theatre, more shows
}

type Theatre struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	CityID  string `json:"cityId"`
	Address string `json:"address"`
}

// SeatTier describes a block of rows that share a price.
type SeatTier struct {
	Name  string   `json:"name"`
	Price int      `json:"price"`
	Rows  []string `json:"rows"`
}

type Show struct {
	ID          string     `json:"id"`
	MovieID     string     `json:"movieId"`
	TheatreID   string     `json:"theatreId"`
	Screen      string     `json:"screen"`
	Format      string     `json:"format"`
	Language    string     `json:"language"`
	StartsAt    time.Time  `json:"startsAt"`
	Tiers       []SeatTier `json:"tiers"`
	SeatsPerRow int        `json:"seatsPerRow"`
}

// ShowDetail is what the seat-selection page needs in one call.
type ShowDetail struct {
	Show
	Movie       Movie    `json:"movie"`
	Theatre     Theatre  `json:"theatre"`
	BookedSeats []string `json:"bookedSeats"`
}

// TheatreShows groups a movie's shows by theatre for the listing page.
type TheatreShows struct {
	Theatre Theatre `json:"theatre"`
	Shows   []Show  `json:"shows"`
}

type Booking struct {
	ID          string    `json:"id"`
	UserID      int64     `json:"-"`
	ShowID      string    `json:"showId"`
	Seats       []string  `json:"seats"`
	Name        string    `json:"name"`
	Email       string    `json:"email"`
	Subtotal    int       `json:"subtotal"`
	Fee         int       `json:"fee"`
	Total       int       `json:"total"`
	CreatedAt   time.Time `json:"createdAt"`
	MovieTitle  string    `json:"movieTitle"`
	TheatreName string    `json:"theatreName"`
	StartsAt    time.Time `json:"startsAt"`
	Format      string    `json:"format"`
	Screen      string    `json:"screen"`

	// Payment state. A booking starts "pending" (seats held until ExpiresAt)
	// and becomes "confirmed" once Razorpay payment is verified.
	Status            string    `json:"status"`
	ExpiresAt         time.Time `json:"expiresAt"`
	RazorpayOrderID   string    `json:"razorpayOrderId,omitempty"`
	RazorpayPaymentID string    `json:"razorpayPaymentId,omitempty"`
	PaymentMethod     string    `json:"paymentMethod,omitempty"`
	PaymentError      string    `json:"paymentError,omitempty"` // last failed attempt
	RefundID          string    `json:"refundId,omitempty"`
}

const (
	StatusPending       = "pending"
	StatusConfirmed     = "confirmed"
	StatusCancelled     = "cancelled"
	StatusExpired       = "expired"
	StatusRefundPending = "refund_pending" // paid after the hold lapsed and the seats were taken
	StatusRefunded      = "refunded"
)

// BookingRequest is what the client sends; the customer's name and email come
// from their logged-in account.
type BookingRequest struct {
	ShowID string   `json:"showId"`
	Seats  []string `json:"seats"`
}

type User struct {
	ID        int64     `json:"id"`
	Name      string    `json:"name"`
	Email     string    `json:"email"`
	CreatedAt time.Time `json:"createdAt"`
}
