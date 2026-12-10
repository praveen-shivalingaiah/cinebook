import { fmtDate, fmtTime, rupees } from '../api.js'

export default function Ticket({ booking: b }) {
  const refunded = b.status === 'refunded' || b.status === 'refund_pending'
  return (
    <div className={`ticket ${refunded ? 'ticket-void' : ''}`}>
      <div className="ticket-main">
        <h3>
          {b.movieTitle}
          {refunded && <span className="status-pill">Refunded</span>}
        </h3>
        <p className="muted">{b.theatreName}</p>
        <div className="ticket-grid">
          <div><small>Date</small>{fmtDate(b.startsAt)}</div>
          <div><small>Time</small>{fmtTime(b.startsAt)}</div>
          <div><small>Screen</small>{b.screen} · {b.format}</div>
          <div><small>Seats</small>{b.seats.join(', ')}</div>
          {b.paymentMethod && <div><small>Paid via</small>{b.paymentMethod}</div>}
          {b.razorpayPaymentId && <div><small>Payment ID</small>{b.razorpayPaymentId}</div>}
        </div>
      </div>
      <div className="ticket-stub">
        <small>Booking ID</small>
        <strong>{b.id}</strong>
        <small>{refunded ? 'Refund' : 'Paid'}</small>
        <strong>{rupees(b.total)}</strong>
      </div>
    </div>
  )
}
