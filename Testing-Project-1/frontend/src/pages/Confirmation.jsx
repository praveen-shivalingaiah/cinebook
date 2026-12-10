import { useEffect, useState } from 'react'
import { Link, useParams } from 'react-router-dom'
import { api, rupees } from '../api.js'
import Ticket from '../components/Ticket.jsx'

const POLL_MS = 2000
const POLL_LIMIT = 90 // ~3 minutes

export default function Confirmation() {
  const { id } = useParams()
  const [booking, setBooking] = useState(null)
  const [error, setError] = useState('')
  const [polls, setPolls] = useState(0)

  useEffect(() => {
    api.booking(id).then(setBooking).catch((e) => setError(e.message))
  }, [id, polls])

  // A payment may still be confirming (e.g. via webhook) — check again shortly.
  useEffect(() => {
    if (booking?.status !== 'pending' || polls >= POLL_LIMIT) return
    const t = setTimeout(() => setPolls((n) => n + 1), POLL_MS)
    return () => clearTimeout(t)
  }, [booking, polls])

  if (error) return <p className="error">{error}</p>
  if (!booking) return <p className="empty">Loading…</p>

  const actions = (
    <div className="confirm-actions">
      <Link to="/" className="btn btn-outline">Book another movie</Link>
      <Link to="/my-bookings" className="btn btn-primary">My Bookings</Link>
    </div>
  )

  switch (booking.status) {
    case 'confirmed':
      return (
        <div className="confirm">
          <div className="confirm-badge">✓</div>
          <h1>Booking confirmed!</h1>
          <p className="muted">A copy is saved under My Bookings for {booking.email}.</p>
          <Ticket booking={booking} />
          {actions}
        </div>
      )
    case 'pending':
      return (
        <div className="confirm">
          <div className="confirm-badge badge-wait">…</div>
          <h1>Confirming your payment</h1>
          <p className="muted">
            {polls < POLL_LIMIT
              ? 'This page updates automatically as soon as Razorpay confirms your payment. Please don’t pay again.'
              : `Still waiting on the payment provider. If you were charged, your booking (${booking.id}) will be confirmed automatically or refunded. Check My Bookings later.`}
          </p>
          {booking.paymentError && <p className="error">Last payment attempt failed: {booking.paymentError}</p>}
          <p className="muted small">Booking ID {booking.id} · seats held until {new Date(booking.expiresAt).toLocaleTimeString('en-IN', { hour: '2-digit', minute: '2-digit' })}</p>
        </div>
      )
    case 'refunded':
    case 'refund_pending':
      return (
        <div className="confirm">
          <div className="confirm-badge badge-warn">!</div>
          <h1>Seats no longer available</h1>
          <p className="muted">
            Your seat hold expired before the payment completed and the seats were booked by someone
            else. {booking.status === 'refunded'
              ? `A full refund of ${rupees(booking.total)} has been initiated (ref ${booking.refundId}). It usually reaches you in 5–7 working days.`
              : `A full refund of ${rupees(booking.total)} will be processed. Quote booking ${booking.id} if you contact support.`}
          </p>
          {actions}
        </div>
      )
    default: // cancelled / expired
      return (
        <div className="confirm">
          <div className="confirm-badge badge-warn">!</div>
          <h1>Payment not completed</h1>
          <p className="muted">Your seats have been released. No money was taken for this booking.</p>
          {actions}
        </div>
      )
  }
}
