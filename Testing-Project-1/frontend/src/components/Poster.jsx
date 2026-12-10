import { useState } from 'react'

export const isUpcoming = (movie) => new Date(movie.releaseDate + 'T00:00:00') > new Date()

// Shows the movie's poster image if it has one, otherwise a generated
// gradient poster with the title.
export default function Poster({ movie, large = false }) {
  const [imgFailed, setImgFailed] = useState(false)
  const hasImage = movie.posterUrl && !imgFailed
  const badge = isUpcoming(movie) ? 'ADVANCE BOOKING' : movie.rating > 0 ? `★ ${movie.rating.toFixed(1)}/10` : 'NEW'

  return (
    <div
      className={`poster ${large ? 'poster-lg' : ''} ${hasImage ? 'poster-img' : ''}`}
      style={hasImage ? undefined : { background: `linear-gradient(160deg, ${movie.posterColor} 0%, #0b0b12 100%)` }}
    >
      {hasImage && (
        <img src={movie.posterUrl} alt={`${movie.title} poster`} loading="lazy" onError={() => setImgFailed(true)} />
      )}
      <span className="poster-cert">{movie.certificate}</span>
      {!hasImage && <span className="poster-title">{movie.title}</span>}
      <span className={`poster-rating ${badge === 'ADVANCE BOOKING' ? 'badge-advance' : ''}`}>{badge}</span>
    </div>
  )
}
