import { useEffect, useState } from 'react'
import { Link } from 'react-router-dom'
import { useApp } from '../App.jsx'
import { api } from '../api.js'
import Ticket from '../components/Ticket.jsx'

export default function MyBookings() {
  const { user } = useApp()
  const [bookings, setBookings] = useState(null)
  const [error, setError] = useState('')

  useEffect(() => {
    api.myBookings().then(setBookings).catch((err) => setError(err.message))
  }, [])

  return (
    <div className="my-bookings">
      <h1>My Bookings</h1>
      <p className="muted">Signed in as {user.email}</p>
      {error && <p className="error">{error}</p>}
      {!bookings && !error && <p className="empty">Loading…</p>}
      {bookings?.length === 0 && (
        <p className="empty">
          You haven't booked anything yet. <Link to="/" className="link">Find a movie</Link>
        </p>
      )}
      {bookings?.map((b) => (
        <Ticket key={b.id} booking={b} />
      ))}
    </div>
  )
}
