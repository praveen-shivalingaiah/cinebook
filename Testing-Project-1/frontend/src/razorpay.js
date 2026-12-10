const SCRIPT_URL = 'https://checkout.razorpay.com/v1/checkout.js'
let scriptPromise = null

function loadCheckoutScript() {
  if (window.Razorpay) return Promise.resolve()
  if (!scriptPromise) {
    scriptPromise = new Promise((resolve, reject) => {
      const s = document.createElement('script')
      s.src = SCRIPT_URL
      s.async = true
      s.onload = resolve
      s.onerror = () => {
        scriptPromise = null
        reject(new Error('Could not load Razorpay. Check your internet connection and try again.'))
      }
      document.body.appendChild(s)
    })
  }
  return scriptPromise
}

// Payment options shown in Checkout: UPI QR, UPI apps, and credit/debit cards.
// Everything else (netbanking, wallets, EMI, pay later) is hidden.
const paymentMethodsConfig = {
  display: {
    blocks: {
      upi_qr: {
        name: 'Scan QR code with any UPI app',
        instruments: [{ method: 'upi', flows: ['qr'] }],
      },
      upi_apps: {
        name: 'Pay with UPI app',
        instruments: [{ method: 'upi', flows: ['intent'] }],
      },
      cards: {
        name: 'Credit / Debit card',
        instruments: [{ method: 'card', types: ['credit', 'debit'] }],
      },
    },
    sequence: ['block.upi_qr', 'block.upi_apps', 'block.cards'],
    preferences: { show_default_blocks: false },
  },
}

/**
 * Opens Razorpay Checkout for an order created by the backend.
 * Resolves with Checkout's success response ({razorpay_order_id,
 * razorpay_payment_id, razorpay_signature}), or with null if the user closed
 * the window without paying.
 */
export async function payWithRazorpay({ checkout, booking, onFailure }) {
  await loadCheckoutScript()
  const secondsLeft = Math.floor((new Date(booking.expiresAt) - Date.now()) / 1000)

  return new Promise((resolve) => {
    const rzp = new window.Razorpay({
      key: checkout.keyId,
      order_id: checkout.orderId,
      amount: checkout.amount,
      currency: checkout.currency,
      name: 'CineBook',
      description: `${booking.movieTitle} · ${booking.seats.join(', ')}`,
      prefill: { name: booking.name, email: booking.email },
      notes: { booking_id: booking.id },
      theme: { color: '#e5334b' },
      // Close Checkout when the seat hold runs out so people don't pay for lapsed seats.
      timeout: Math.max(60, secondsLeft - 15),
      config: paymentMethodsConfig,
      handler: (response) => resolve(response),
      modal: {
        confirm_close: true,
        ondismiss: () => resolve(null),
      },
    })
    // Fired per failed attempt; Checkout stays open so the user can retry.
    rzp.on('payment.failed', (resp) => onFailure?.(resp.error?.description || 'Payment failed'))
    rzp.open()
  })
}
