import { useEffect, useRef, useState } from 'react'
import type { DeparturePoint } from '../lib/departure'
import { showLocationConfirm, type LocationConfirmStatus } from '../lib/locationConfirm'
import { strictMajority } from '../lib/shortlist'
import LocationPicker from './LocationPicker'

type Props = {
  isHost: boolean
  status: LocationConfirmStatus
  wantChange: boolean
  yesCount: number
  memberCount: number
  busy: boolean
  onVote: (want: boolean) => void
  onChoose: (point: DeparturePoint) => void
  // 本機記得的現任出發點（departure.ts loadRoomDeparture）；只在 lobby 顯示
  current?: DeparturePoint | null
  // rooms.has_location：發起時沒帶出發點、還沒選過就是 false（只在 lobby 有意義）
  hasLocation: boolean
}

function pickerHeading(status: LocationConfirmStatus, hasLocation: boolean): string {
  if (status === 'relocating') return '選擇新地點'
  return hasLocation ? '調整用餐地點' : '選擇用餐地點'
}

export default function RelocationPanel({
  isHost, status, wantChange, yesCount, memberCount, busy, onVote, onChoose, current = null, hasLocation,
}: Props) {
  const [point, setPoint] = useState<DeparturePoint | null>(null)
  // mount 時讀一次：current 每次 render 都是新 parse 的物件，直接往下傳會讓
  // LocationPicker 的 [value] effect 在每次 Realtime refetch 把展開中的地圖拉回原點
  const [initial] = useState(current)
  const majority = strictMajority(memberCount)
  // 現任出發點只在確認成功後改寫：拿它當 LocationPicker 的 key，成功就重掛成收合，失敗則維持展開可以再送
  const savedKey = current ? `${current.lat},${current.lng}` : ''
  const headingRef = useRef<HTMLHeadingElement>(null)
  const shownKey = useRef(savedKey)
  useEffect(() => {
    if (shownKey.current === savedKey) return
    shownKey.current = savedKey
    // 地圖收起、確認鈕消失：焦點與畫面都帶回這張卡，看得到選好的地點
    headingRef.current?.focus()
  }, [savedKey])

  if (status === 'voting') {
    return (
      <section className="card space-y-2" aria-labelledby="relocation-vote-title">
        <h2 id="relocation-vote-title" className="text-base font-semibold">要改用餐地點嗎？</h2>
        <label className="flex min-h-11 items-center gap-3 text-sm">
          <input type="checkbox" className="h-5 w-5 accent-brand" checked={wantChange}
            aria-checked={wantChange} disabled={busy}
            onChange={e => onVote(e.target.checked)} />
          <span>我想換地點</span>
        </label>
        <p className="text-xs text-fg-muted">目前 {yesCount}/{memberCount} 票，需 {majority} 票才會換地點</p>
      </section>
    )
  }

  if (!isHost) {
    return status === 'relocating' ? (
      <section className="card space-y-2" aria-live="polite">
        <p className="text-sm text-fg-muted">等待發起人選擇新地點</p>
      </section>
    ) : null
  }

  const pickerValue = point ?? (status === 'lobby' && hasLocation ? initial : null)
  const fallbackLabel = status === 'lobby' && hasLocation ? '已設定' : undefined

  return (
    <section className="card space-y-3" aria-labelledby="relocation-picker-title">
      <h2 ref={headingRef} tabIndex={-1} id="relocation-picker-title" className="scroll-mt-24 text-base font-semibold">
        {pickerHeading(status, hasLocation)}
      </h2>
      <LocationPicker key={savedKey} value={pickerValue} onChange={setPoint} fallbackLabel={fallbackLabel} />
      {showLocationConfirm(status, point, current) && (
        <button type="button" className="btn btn-primary min-h-11 w-full"
          disabled={busy || !point} onClick={() => point && onChoose(point)}>
          {status === 'relocating' ? '確認新地點' : '確認用餐地點'}
        </button>
      )}
    </section>
  )
}
