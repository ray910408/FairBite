import { TREND_HEIGHT, TREND_PAD, TREND_WIDTH, trendPoints } from '../lib/trendPoints'

// 評分走勢（足跡 spec §5.2）：最近 30 筆實評、時間正序、y 軸 ★1–5 可判讀絕對值
export default function TrendChart({ ratings }: { ratings: number[] }) {
  const pts = trendPoints(ratings)
  if (pts.length === 0) return null
  const first = ratings[0]
  const last = ratings[ratings.length - 1]
  const hi = Math.max(...ratings)
  const lo = Math.min(...ratings)
  return (
    <svg viewBox={`0 0 ${TREND_WIDTH} ${TREND_HEIGHT}`} className="w-full overflow-visible text-brand" role="img"
      aria-label={`最近 ${ratings.length} 筆評分走勢：最早 ${first} 星、最新 ${last} 星、最高 ${hi}、最低 ${lo}`}>
      {[5, 1].map(star => {
        const y = TREND_PAD + (5 - star) * ((TREND_HEIGHT - TREND_PAD * 2) / 4)
        return (
          <g key={star} className="text-fg-muted">
            <line x1={TREND_PAD} x2={TREND_WIDTH - TREND_PAD} y1={y} y2={y}
              stroke="currentColor" strokeWidth="0.5" opacity="0.4" />
            <text x={TREND_PAD - 3} y={y + 3} textAnchor="end" fill="currentColor" className="text-[0.5625rem]">
              ★{star}
            </text>
          </g>
        )
      })}
      <polyline points={pts.map(p => `${p.x},${p.y}`).join(' ')}
        fill="none" stroke="currentColor" strokeWidth="2" strokeLinejoin="round" />
      {pts.map(p => (
        <circle key={`${p.x}-${p.y}`} cx={p.x} cy={p.y} r="3" fill="currentColor" />
      ))}
    </svg>
  )
}
