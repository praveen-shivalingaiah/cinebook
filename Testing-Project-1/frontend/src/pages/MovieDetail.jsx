import { useEffect, useState } from 'react'
import { Link, useParams } from 'react-router-dom'
import { useApp } from '../App.jsx'
import { api, fmtDuration, fmtTime } from '../api.js'
import Poster, { isUpcoming } from '../components/Poster.jsx'

export default function MovieDetail() {
  const { id } = useParams()
  const { city } = useApp()
  const [movie, setMovie] = useState(null)
  const [groups, setGroups] = useState([])
  const [error, setError] = useState('')
  const [loadingShows, setLoadingShows] = useState(true)

  const [dates, setDates] = useState(null) // YYYY-MM-DD strings that have shows
  const [date, setDate] = useState('')

  useEffect(() => {
    api.movie(id).then(setMovie).catch((e) => setError(e.message))
  }, [id])

  // Dates with shows in this city (may start in the future for advance booking).
  useEffect(() => {
    setDates(null)
    api
      .showDates(id, city)
      .then((ds) => {
        setDates(ds)
        setDate((cur) => (ds.includes(cur) ? cur : ds[0] || ''))
      })
      .catch((e) => setError(e.message))
  }, [id, city])

  useEffect(() => {
    if (!date) {
      setGroups([])
      setLoadingShows(false)
      return
    }
    setLoadingShows(true)
    api
      .shows(id, city, date)
      .then(setGroups)
      .catch((e) => setError(e.message))
      .finally(() => setLoadingShows(false))
  }, [id, city, date])

  if (error) return <p className="error">{error}</p>
  if (!movie) return <p className="empty">Loading…</p>

  return (
    <>
      <section className="movie-hero" style={{ '--accent': movie.posterColor }}>
        <Poster movie={movie} large />
        <div className="movie-info">
          <h1>{movie.title}</h1>
          <div className="tags">
            {movie.languages.map((l) => (
              <span key={l} className="tag">{l}</span>
            ))}
          </div>
          <p className="muted">
            {fmtDuration(movie.durationMin)} · {movie.genres.join(', ')} · {movie.certificate} · Released{' '}
            {new Date(movie.releaseDate).toLocaleDateString('en-IN', { day: 'numeric', month: 'short', year: 'numeric' })}
          </p>
          <p className="synopsis">{movie.synopsis}</p>
          <p className="muted">
            <strong>Cast:</strong> {movie.cast.join(', ')}
          </p>
        </div>
      </section>

      {isUpcoming(movie) && (
        <p className="advance-note">
          Releases {new Date(movie.releaseDate + 'T00:00:00').toLocaleDateString('en-IN', { day: 'numeric', month: 'long' })}. Advance booking is open.
        </p>
      )}

      <div className="date-strip">
        {dates?.map((key) => {
          const d = new Date(key + 'T00:00:00')
          return (
            <button key={key} className={`date-btn ${key === date ? 'date-active' : ''}`} onClick={() => setDate(key)}>
              <small>{d.toLocaleDateString('en-IN', { weekday: 'short' }).toUpperCase()}</small>
              <strong>{d.getDate()}</strong>
              <small>{d.toLocaleDateString('en-IN', { month: 'short' }).toUpperCase()}</small>
            </button>
          )
        })}
      </div>

      {loadingShows && <p className="empty">Loading shows…</p>}
      {dates?.length === 0 && <p className="empty">No upcoming shows for this movie in your city.</p>}
      {!loadingShows && dates?.length > 0 && groups.length === 0 && (
        <p className="empty">No shows available for this date in your city. Try another date.</p>
      )}

      <div className="theatres">
        {groups.map(({ theatre, shows }) => (
          <div key={theatre.id} className="theatre-row">
            <div className="theatre-name">
              <strong>{theatre.name}</strong>
              <span className="muted">{theatre.address}</span>
            </div>
            <div className="showtimes">
              {shows.map((s) => (
                <Link key={s.id} to={`/shows/${s.id}`} className="showtime">
                  {fmtTime(s.startsAt)}
                  <small>
                    {s.format} · {s.language}
                  </small>
                </Link>
              ))}
            </div>
          </div>
        ))}
      </div>
    </>
  )
}
