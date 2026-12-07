export const TREND_WIDTH = 320
export const TREND_HEIGHT = 120
export const TREND_PAD = 16 // 左側 ★5／★1 標籤需要的空間

export function trendPoints(
  ratings: number[],
  w = TREND_WIDTH,
  h = TREND_HEIGHT,
  pad = TREND_PAD,
): { x: number; y: number }[] {
  if (ratings.length < 2) return []
  const step = (w - pad * 2) / (ratings.length - 1)
  const unit = (h - pad * 2) / 4 // ★1–★5 共 4 格
  return ratings.map((r, i) => ({ x: pad + i * step, y: pad + (5 - r) * unit }))
}
