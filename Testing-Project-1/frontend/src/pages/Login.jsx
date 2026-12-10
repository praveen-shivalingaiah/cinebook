import { useState } from 'react'
import { Link, Navigate, useNavigate, useSearchParams } from 'react-router-dom'
import { useApp } from '../App.jsx'
import { api } from '../api.js'

// Only allow redirects to paths inside this app (not to other sites).
const safeNext = (next) => (next && next.startsWith('/') && !next.startsWith('//') ? next : '/')

export default function Login({ mode }) {
  const { user, setUser } = useApp()
  const navigate = useNavigate()
  const [params] = useSearchParams()
  const next = safeNext(params.get('next'))
  const [name, setName] = useState('')
  const [email, setEmail] = useState('')
  const [password, setPassword] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const isRegister = mode === 'register'

  if (user) return <Navigate to={next} replace />

  const submit = async (e) => {
    e.preventDefault()
    setBusy(true)
    setError('')
    try {
      const u = isRegister ? await api.register(name, email, password) : await api.login(email, password)
      setUser(u)
      navigate(next, { replace: true })
    } catch (err) {
      setError(err.message)
    } finally {
      setBusy(false)
    }
  }

  const otherLink = `${isRegister ? '/login' : '/register'}${next !== '/' ? `?next=${encodeURIComponent(next)}` : ''}`

  return (
    <div className="auth-page">
      <form className="auth-card" onSubmit={submit}>
        <h1>{isRegister ? 'Create your account' : 'Sign in'}</h1>
        <p className="muted">
          {next.startsWith('/shows/') ? 'Sign in to choose your seats and book.' : 'Book tickets and see your bookings.'}
        </p>
        {isRegister && (
          <label>
            Full name
            <input required autoComplete="name" value={name} onChange={(e) => setName(e.target.value)} />
          </label>
        )}
        <label>
          Email
          <input required type="email" autoComplete="email" value={email} onChange={(e) => setEmail(e.target.value)} />
        </label>
        <label>
          Password
          <input
            required
            type="password"
            minLength={isRegister ? 8 : undefined}
            autoComplete={isRegister ? 'new-password' : 'current-password'}
            value={password}
            onChange={(e) => setPassword(e.target.value)}
          />
          {isRegister && <small className="muted">At least 8 characters</small>}
        </label>
        {error && <p className="error">{error}</p>}
        <button className="btn btn-primary" disabled={busy}>
          {busy ? 'Please wait…' : isRegister ? 'Create account' : 'Sign in'}
        </button>
        <p className="muted small center">
          {isRegister ? 'Already have an account? ' : 'New to CineBook? '}
          <Link to={otherLink} className="link">
            {isRegister ? 'Sign in' : 'Create an account'}
          </Link>
        </p>
      </form>
    </div>
  )
}
