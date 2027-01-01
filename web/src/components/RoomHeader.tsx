import type { MouseEvent } from 'react'
import { Link } from 'react-router-dom'
import { ROOM_STATUS_LABEL } from '../lib/labels'
import type { Room } from '../lib/types'
import { Check, Copy, Logo } from './icons'
import { ThemeMenu } from './ThemeMenu'

const STEPS = [
  { key: 'lobby', label: '設定條件', numeral: '壹' },
  { key: 'candidates', label: '候選出爐', numeral: '貳' },
  { key: 'voting', label: '投票', numeral: '參' },
  { key: 'pending', label: '待確認', numeral: '肆' },
  { key: 'decided', label: '定案', numeral: '伍' },
] as const

function stepLabel(key: typeof STEPS[number]['key'], fallback: string, status: Room['status']): string {
  if (key === 'voting' && status === 'relocating') return '換地點'
  if (key === 'candidates' && status === 'shortlisting') return '初選'
  return fallback
}

function Stepper({ status }: { status: Room['status'] }) {
  // relocating／shortlisting 不是獨立步驟：借用投票／候選出爐那格並改標籤
  let mappedStatus: Room['status'] = status
  if (status === 'relocating') mappedStatus = 'voting'
  else if (status === 'shortlisting') mappedStatus = 'candidates'
  const current = STEPS.findIndex(s => s.key === mappedStatus)
  return (
    <ol className="flex flex-wrap items-center justify-between gap-1 text-xs @max-[17.75rem]:grid @max-[17.75rem]:grid-cols-3 @max-[12.5rem]:grid-cols-2">
      {STEPS.map((s, i) => (
        <li key={s.key} aria-current={i === current ? 'step' : undefined}
          className="flex items-center gap-0.5 whitespace-nowrap">
          {i < current ? <Check className="h-3.5 w-3.5 shrink-0 text-ok" />
            : <span aria-hidden="true" className={`font-serif ${i === current ? 'font-black text-brand' : 'text-fg-muted'}`}>
              {s.numeral}
            </span>}
          <span className={i === current ? 'font-bold text-brand underline decoration-2 underline-offset-[5px]'
            : 'text-fg-muted'}>
            {stepLabel(s.key, s.label, status)}
          </span>
        </li>
      ))}
    </ol>
  )
}

// 房間頁頂部：回首頁（＝離席）、邀請碼、足跡、狀態印章與步驟列。
export function RoomHeader({ room, copied, onCopy, leaveChecking, onLeave }: {
  room: Room
  copied: boolean
  onCopy: () => void
  leaveChecking: boolean
  onLeave: (e: MouseEvent<HTMLAnchorElement>) => void
}) {
  return (
    <header className="sticky top-0 z-20 bg-canvas/85 backdrop-blur">
      {/* 放不下印章時讓印章換行（靠右），不撐出水平捲動。
          左右內距和 main 同為 p-4，logo、步驟列、雙線才對齊下方卡片；手機的間距收成 gap-x-1（同首頁標頭的按鈕組）。
          加了外觀鈕後，預設字級要 360px 以上三字印章才排得進第一列；320px 印章換到第二列，換取房內隨時能改外觀 */}
      <div className="mx-auto flex w-full max-w-lg flex-wrap items-center gap-x-1 gap-y-1 p-4 pb-2 sm:gap-x-3">
        {/* 回首頁＝離席（ADR-0007），代價不可逆——攔下導覽先查再確認 */}
        <Link to="/" aria-label="回首頁"
          aria-busy={leaveChecking} onClick={onLeave}
          className="-ml-1.5 flex h-11 w-11 shrink-0 items-center justify-center rounded-xl">
          <Logo className="h-8 w-8" />
        </Link>
        {/* 12 碼在 320px 塞不下 text-lg + 0.25em 字距，小螢幕縮小、sm 以上維持原樣。
            複製的是邀請連結而非 12 碼：只有 /join/:code 連結能讓訪客不註冊直接入房 */}
        <button type="button" onClick={onCopy} title="複製邀請連結" aria-label={`邀請碼 ${room.code}，點一下複製加入連結`}
          className="btn btn-quiet min-h-11 gap-1.5 px-1.5 font-mono text-sm sm:gap-2 sm:px-3 sm:text-lg sm:tracking-[0.25em]">
          {room.code}
          {copied ? <Check className="h-4 w-4 text-ok" /> : <Copy className="h-4 w-4 text-fg-muted" />}
        </button>
        <span className="sr-only" aria-live="polite">{copied ? '邀請連結已複製' : ''}</span>
        <Link to="/history" state={{ fromRoom: true }} className="btn btn-quiet min-h-11 px-1.5 text-xs sm:px-2 sm:text-sm">足跡</Link>
        {/* 外觀（主題、字級）房內隨時可改，不必回首頁＝離席才改得到。大字級換到第二列最左邊時，
            ThemeMenu 依按鈕位置改往右展開面板，不凸出畫面 */}
        <ThemeMenu />
        <span className="seal ml-auto text-xs min-[375px]:text-sm">
          {ROOM_STATUS_LABEL[room.status]}
        </span>
      </div>
      <div className="@container mx-auto w-full max-w-lg px-4">
        <Stepper status={room.status} />
        <div className="double-rule mt-3" />
      </div>
    </header>
  )
}
