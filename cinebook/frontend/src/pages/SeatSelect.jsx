import { useEffect, useMemo, useState } from 'react'
import { useNavigate, useParams } from 'react-router-dom'
import { api, fmtDate, fmtTime, rupees } from '../api.js'
import { payWithRazorpay } from '../razorpay.js'
import { useApp } from '../App.jsx'

const MAX_SEATS = 10
const FEE_PCT = 6 // keep in sync with backend convenienceFeePct

export default function SeatSelect() {
  const { id } = useParams()
  const navigate = useNavigate()
  const [show, setShow] = useState(null)
  const [selected, setSelected] = useState([])
  const [error, setError] = useState('')
  const [checkout, setCheckout] = useState(false)

  const load = () =>
    api
      .show(id)
      .then((s) => {
        setShow(s)
        // Drop any selected seats that someone else booked meanwhile.
        setSelected((sel) => sel.filter((x) => !s.bookedSeats.includes(x)))
      })
      .catch((e) => setError(e.message))

  useEffect(() => {
    load()
  }, [id])

  const priceOf = useMemo(() => {
    const map = {}
    show?.tiers.forEach((t) => t.rows.forEach((r) => (map[r] = t.price)))
    return (seat) => map[seat[0]] || 0
  }, [show])

  if (error && !show) return <p className="error">{error}</p>
  if (!show) return <p className="empty">Loading seat map…</p>

  const booked = new Set(show.bookedSeats)
  const subtotal = selected.reduce((sum, s) => sum + priceOf(s), 0)
  const fee = Math.floor((subtotal * FEE_PCT) / 100)

  const toggle = (seat) => {
    setError('')
    if (selected.includes(seat)) setSelected(selected.filter((s) => s !== seat))
    else if (selected.length >= MAX_SEATS) setError(`You can book up to ${MAX_SEATS} seats at a time.`)
    else setSelected([...selected, seat])
  }

  return (
    <div className="seat-page">
      <div className="seat-header">
        <div>
          <h2>{show.movie.title}</h2>
          <p className="muted">
            {show.theatre.name} · {fmtDate(show.startsAt)}, {fmtTime(show.startsAt)} · {show.format} ·{' '}
            {show.language} · {show.screen}
          </p>
        </div>
      </div>

      <div className="seat-map">
        {show.tiers.map((tier) => (
          <div key={tier.name} className="tier">
            <div className="tier-label">
              {tier.name.toUpperCase()} · {rupees(tier.price)}
            </div>
            {tier.rows.map((row) => (
              <div key={row} className="seat-row">
                <span className="row-label">{row}</span>
                {Array.from({ length: show.seatsPerRow }, (_, i) => {
                  const seat = `${row}${i + 1}`
                  const isBooked = booked.has(seat)
                  const isSel = selected.includes(seat)
                  return (
                    <button
                      key={seat}
                      className={`seat ${isBooked ? 'seat-booked' : ''} ${isSel ? 'seat-selected' : ''} ${
                        i === Math.floor(show.seatsPerRow / 2) - 1 ? 'seat-aisle' : ''
                      }`}
                      disabled={isBooked}
                      onClick={() => toggle(seat)}
                      title={isBooked ? `${seat} (booked)` : `${seat} · ${rupees(tier.price)}`}
                    >
                      {i + 1}
                    </button>
                  )
                })}
              </div>
            ))}
          </div>
        ))}
        <div className="screen">All eyes this way, please</div>
        <div className="legend">
          <span><i className="seat-dot" /> Available</span>
          <span><i className="seat-dot dot-selected" /> Selected</span>
          <span><i className="seat-dot dot-booked" /> Sold</span>
        </div>
      </div>

      {error && <p className="error">{error}</p>}

      {selected.length > 0 && (
        <div className="pay-bar">
          <span>
            {selected.length} seat{selected.length > 1 ? 's' : ''}: {[...selected].sort().join(', ')}
          </span>
          <button className="btn btn-primary" onClick={() => setCheckout(true)}>
            Pay {rupees(subtotal + fee)}
          </button>
        </div>
      )}

      {checkout && (
        <CheckoutModal
          show={show}
          seats={selected}
          subtotal={subtotal}
          fee={fee}
          onClose={() => setCheckout(false)}
          onConflict={(msg) => {
            setCheckout(false)
            setError(msg + '. The seat map has been refreshed. Please pick again.')
            load()
          }}
          onBooked={(b) => navigate(`/bookings/${b.id}`)}
        />
      )}
    </div>
  )
}

function CheckoutModal({ show, seats, subtotal, fee, onClose, onConflict, onBooked }) {
  const { user } = useApp()
  const [stage, setStage] = useState('form') // form | paying
  const [err, setErr] = useState('')

  const submit = async (e) => {
    e.preventDefault()
    setErr('')
    setStage('paying')
    let booking
    try {
      // 1. Server holds the seats and creates a Razorpay order.
      const res = await api.book({ showId: show.id, seats })
      booking = res.booking

      // 2. Customer pays in Razorpay Checkout (UPI QR / UPI app / card).
      const paid = await payWithRazorpay({
        checkout: res.checkout,
        booking,
        onFailure: (msg) => setErr(`${msg}. You can retry in the payment window.`),
      })
      if (!paid) {
        await api.cancelBooking(booking.id).catch(() => {})
        setErr('Payment cancelled. Your seats have been released.')
        setStage('form')
        return
      }

      // 3. Don't wait for confirmation: hand the payment to the server in the
      // background and go straight to the booking page, which updates live.
      // The Razorpay webhook confirms the booking even if this request is lost.
      api.verifyPayment(booking.id, paid).catch(() => {})
      onBooked(booking)
    } catch (e) {
      if (e.status === 409 && !booking) {
        onConflict(e.message) // seats taken before payment started
      } else if (booking && e.status !== 400) {
        // Paid but verification hit a problem (network, refund, etc.):
        // the confirmation page shows the booking's real status.
        onBooked(booking)
      } else {
        setErr(e.message)
        setStage('form')
      }
    }
  }

  const busy = stage !== 'form'

  return (
    <div className="modal-backdrop" onClick={busy ? undefined : onClose}>
      <form className="modal" onClick={(e) => e.stopPropagation()} onSubmit={submit}>
        <h3>Booking summary</h3>
        <p className="muted">
          {show.movie.title} · {fmtDate(show.startsAt)}, {fmtTime(show.startsAt)}
        </p>
        <div className="summary-line">
          <span>Seats ({[...seats].sort().join(', ')})</span>
          <span>{rupees(subtotal)}</span>
        </div>
        <div className="summary-line">
          <span>Convenience fee</span>
          <span>{rupees(fee)}</span>
        </div>
        <div className="summary-line total">
          <span>Amount payable</span>
          <span>{rupees(subtotal + fee)}</span>
        </div>
        <p className="booking-as">
          Booking as <strong>{user.name}</strong> · {user.email}
        </p>
        <div className="pay-methods">
          <span>UPI</span>
          <span>QR code</span>
          <span>Credit card</span>
          <span>Debit card</span>
        </div>
        {err && <p className="error">{err}</p>}
        <p className="muted small">
          Secure payment via Razorpay. Seats are held for 10 minutes while you pay.
        </p>
        <div className="modal-actions">
          <button type="button" className="btn btn-outline" onClick={onClose} disabled={busy}>
            Cancel
          </button>
          <button className="btn btn-primary" disabled={busy}>
            {stage === 'paying' ? 'Waiting for payment…' : `Pay ${rupees(subtotal + fee)}`}
          </button>
        </div>
      </form>
    </div>
  )
}
