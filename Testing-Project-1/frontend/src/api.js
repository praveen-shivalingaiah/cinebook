const BASE = import.meta.env.VITE_API_BASE || '/api'

async function request(path, options = {}) {
  const res = await fetch(BASE + path, {
    headers: { 'Content-Type': 'application/json' },
    credentials: 'include', // send the session cookie
    ...options,
  })
  const body = await res.json().catch(() => ({}))
  if (!res.ok) {
    const err = new Error(body.error || `Request failed (${res.status})`)
    err.status = res.status
    // Session missing or expired: let the app send the user to the login page.
    if (res.status === 401 && !path.startsWith('/auth/')) window.dispatchEvent(new Event('auth:expired'))
    throw err
  }
  return body
}

export const api = {
  cities: () => request('/cities'),
  movies: (city) => request(`/movies?city=${encodeURIComponent(city)}`),
  movie: (id) => request(`/movies/${id}`),
  shows: (movieId, city, date) =>
    request(`/movies/${movieId}/shows?city=${encodeURIComponent(city)}&date=${date}`),
  showDates: (movieId, city) => request(`/movies/${movieId}/dates?city=${encodeURIComponent(city)}`),
  show: (id) => request(`/shows/${id}`),

  me: () => request('/auth/me'),
  login: (email, password) => request('/auth/login', { method: 'POST', body: JSON.stringify({ email, password }) }),
  register: (name, email, password) =>
    request('/auth/register', { method: 'POST', body: JSON.stringify({ name, email, password }) }),
  logout: () => request('/auth/logout', { method: 'POST' }),

  // Holds the seats and creates a Razorpay order: returns { booking, checkout }.
  book: (payload) => request('/bookings', { method: 'POST', body: JSON.stringify(payload) }),
  verifyPayment: (bookingId, rzpResponse) =>
    request(`/bookings/${bookingId}/verify`, { method: 'POST', body: JSON.stringify(rzpResponse) }),
  cancelBooking: (bookingId) => request(`/bookings/${bookingId}/cancel`, { method: 'POST' }),
  booking: (id) => request(`/bookings/${id}`),
  myBookings: () => request('/bookings'),
}

export const rupees = (n) => '₹' + n.toLocaleString('en-IN')

export const fmtTime = (iso) =>
  new Date(iso).toLocaleTimeString('en-IN', { hour: '2-digit', minute: '2-digit' })

export const fmtDate = (iso) =>
  new Date(iso).toLocaleDateString('en-IN', { weekday: 'short', day: 'numeric', month: 'short' })

export const fmtDuration = (min) => `${Math.floor(min / 60)}h ${min % 60}m`

// Local YYYY-MM-DD (not UTC) so date tabs match the server's local show times.
export const isoDate = (d) =>
  `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`
