import { Link, useLocation, useNavigate } from 'react-router-dom'
import { useApp } from '../App.jsx'

export default function Header() {
  const { cities, city, setCity, search, setSearch, user, logout } = useApp()
  const navigate = useNavigate()
  const { pathname } = useLocation()

  return (
    <header className="header">
      <div className="container header-inner">
        <Link to="/" className="logo">
          cine<span>book</span>
        </Link>
        <input
          className="search"
          type="search"
          placeholder="Search for movies"
          value={search}
          onChange={(e) => {
            setSearch(e.target.value)
            if (pathname !== '/') navigate('/')
          }}
        />
        <select className="city-select" value={city} onChange={(e) => setCity(e.target.value)} aria-label="City">
          {cities.map((c) => (
            <option key={c.id} value={c.id}>
              {c.name}
            </option>
          ))}
        </select>
        {user ? (
          <>
            <Link to="/my-bookings" className="btn btn-outline">
              My Bookings
            </Link>
            <span className="user-chip" title={user.email}>
              Hi, {user.name.split(' ')[0]}
            </span>
            <button
              className="btn btn-ghost"
              onClick={async () => {
                await logout()
                navigate('/')
              }}
            >
              Log out
            </button>
          </>
        ) : (
          user === null && (
            <Link to={`/login?next=${encodeURIComponent(pathname)}`} className="btn btn-primary">
              Sign in
            </Link>
          )
        )}
      </div>
    </header>
  )
}
