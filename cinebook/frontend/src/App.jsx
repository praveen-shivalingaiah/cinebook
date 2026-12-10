import { createContext, useContext, useEffect, useState } from 'react'
import { Navigate, Route, Routes, useLocation } from 'react-router-dom'
import Header from './components/Header.jsx'
import Home from './pages/Home.jsx'
import MovieDetail from './pages/MovieDetail.jsx'
import SeatSelect from './pages/SeatSelect.jsx'
import Confirmation from './pages/Confirmation.jsx'
import MyBookings from './pages/MyBookings.jsx'
import Login from './pages/Login.jsx'
import { api } from './api.js'

const AppContext = createContext(null)
export const useApp = () => useContext(AppContext)

export default function App() {
  const [cities, setCities] = useState([])
  const [city, setCityState] = useState(() => localStorage.getItem('city') || 'bengaluru')
  const [search, setSearch] = useState('')
  // undefined = still checking the session, null = logged out
  const [user, setUser] = useState(undefined)

  useEffect(() => {
    api.cities().then(setCities).catch(() => setCities([]))
    api.me().then(setUser).catch(() => setUser(null))
    const onExpired = () => setUser(null)
    window.addEventListener('auth:expired', onExpired)
    return () => window.removeEventListener('auth:expired', onExpired)
  }, [])

  const setCity = (c) => {
    localStorage.setItem('city', c)
    setCityState(c)
  }

  const logout = async () => {
    await api.logout().catch(() => {})
    setUser(null)
  }

  return (
    <AppContext.Provider value={{ cities, city, setCity, search, setSearch, user, setUser, logout }}>
      <Header />
      <main className="container">
        <Routes>
          <Route path="/" element={<Home />} />
          <Route path="/movies/:id" element={<MovieDetail />} />
          <Route path="/login" element={<Login mode="login" />} />
          <Route path="/register" element={<Login mode="register" />} />
          <Route path="/shows/:id" element={<RequireLogin><SeatSelect /></RequireLogin>} />
          <Route path="/bookings/:id" element={<RequireLogin><Confirmation /></RequireLogin>} />
          <Route path="/my-bookings" element={<RequireLogin><MyBookings /></RequireLogin>} />
          <Route path="*" element={<p className="empty">Page not found.</p>} />
        </Routes>
      </main>
    </AppContext.Provider>
  )
}

// RequireLogin sends logged-out visitors to the login page, then back here.
function RequireLogin({ children }) {
  const { user } = useApp()
  const location = useLocation()
  if (user === undefined) return <p className="empty">Loading…</p>
  if (!user) {
    const next = encodeURIComponent(location.pathname + location.search)
    return <Navigate to={`/login?next=${next}`} replace />
  }
  return children
}
