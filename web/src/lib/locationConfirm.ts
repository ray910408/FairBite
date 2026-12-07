import type { DeparturePoint } from './departure'

export type LocationConfirmStatus = 'lobby' | 'voting' | 'relocating'

// 確認鈕只在有東西可確認時出現：換地點一定要選新點；lobby 要選了和現任不同的點。
export function showLocationConfirm(
  status: LocationConfirmStatus,
  point: DeparturePoint | null,
  current: DeparturePoint | null,
): boolean {
  if (status === 'relocating') return true
  return point !== null && (point.lat !== current?.lat || point.lng !== current?.lng)
}
