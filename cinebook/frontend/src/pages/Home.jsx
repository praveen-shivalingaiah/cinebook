import { useEffect, useMemo, useState } from 'react'
import { Link } from 'react-router-dom'
import { useApp } from '../App.jsx'
import { api } from '../api.js'
import Poster from '../components/Poster.jsx'

export default function Home() {
  const { city, cities, search } = useApp()
  const [movies, setMovies] = useState([])
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [genre, setGenre] = useState('All')
  const [language, setLanguage] = useState('All')

  useEffect(() => {
    setLoading(true)
    setError('')
    api
      .movies(city)
      .then(setMovies)
      .catch((e) => setError(e.message))
      .finally(() => setLoading(false))
  }, [city])

  const genres = useMemo(() => ['All', ...new Set(movies.flatMap((m) => m.genres))], [movies])
  const languages = useMemo(() => ['All', ...new Set(movies.flatMap((m) => m.languages))], [movies])

  const visible = movies.filter(
    (m) =>
      (genre === 'All' || m.genres.includes(genre)) &&
      (language === 'All' || m.languages.includes(language)) &&
      m.title.toLowerCase().includes(search.trim().toLowerCase()),
  )
  const cityName = cities.find((c) => c.id === city)?.name || city

  return (
    <>
      <section className="hero">
        <h1>Now showing in {cityName}</h1>
        <p>Pick a movie, choose your seats, and you're in.</p>
      </section>

      <div className="filters">
        <FilterRow label="Genre" options={genres} value={genre} onChange={setGenre} />
        <FilterRow label="Language" options={languages} value={language} onChange={setLanguage} />
      </div>

      {loading && <p className="empty">Loading movies…</p>}
      {error && <p className="error">Couldn't load movies: {error}. Is the Go server running?</p>}
      {!loading && !error && visible.length === 0 && <p className="empty">No movies match your filters.</p>}

      <div className="movie-grid">
        {visible.map((m) => (
          <Link key={m.id} to={`/movies/${m.id}`} className="movie-card">
            <Poster movie={m} />
            <h3>{m.title}</h3>
            <p className="muted">{m.genres.join(' / ')}</p>
          </Link>
        ))}
      </div>
    </>
  )
}

function FilterRow({ label, options, value, onChange }) {
  return (
    <div className="filter-row">
      <span className="filter-label">{label}</span>
      {options.map((o) => (
        <button key={o} className={`chip ${value === o ? 'chip-active' : ''}`} onClick={() => onChange(o)}>
          {o}
        </button>
      ))}
    </div>
  )
}
