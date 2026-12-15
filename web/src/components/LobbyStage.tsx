import type { ReactNode } from 'react'
import type { RoomSearch } from '../hooks/useRoomSearch'
import type { RoomSettingsWrites } from '../hooks/useRoomSettingsWrites'
import { ACTION_BAR } from '../lib/actionBar'
import type { MemberRow, Room } from '../lib/types'
import ConditionsForm from './ConditionsForm'
import { InviteQRCode } from './InviteQRCode'
import { AccessibilityModeSetting, CuisineFilterSetting, ExplorationSetting, MealTimeSetting, RoomSettingsSummary } from './RoomSettings'
import { Chevron, Spinner } from './icons'

// 準備階段（lobby）：邀請卡、房間層設定、我的條件、菜系過濾、房主的搜尋操作列。
// 回傳 fragment：操作列必須是階段區塊的直接子元素（ACTION_BAR）
export function LobbyStage({ room, me, isHost, guestsNotReady, settings, search, relocation,
  onFlushAvailable, onAddCuisinesAvailable }: {
  room: Room
  me: MemberRow | undefined
  isHost: boolean
  guestsNotReady: number
  settings: RoomSettingsWrites
  search: RoomSearch
  // 房主的改地點卡（RelocationPanel），排在房主設定中間
  relocation: ReactNode
  onFlushAvailable: (flush: (() => Promise<boolean>) | null) => void
  onAddCuisinesAvailable: (add: ((cuisines: string[]) => boolean) | null) => void
}) {
  const { searching, searchSlow, onSearch } = search
  const guestsReady = guestsNotReady === 0
  const modes = settings.preview ?? room
  return (
    <>
      {isHost ? (
        <section className="card space-y-3">
          <h2 className="text-base font-semibold">邀請成員</h2>
          <InviteQRCode code={room.code} />
        </section>
      ) : (
        // 非房主不是主要邀請人：收起來，自己的條件不必捲過整張 QR 卡
        <details className="card py-0">
          {/* 箭頭放右邊（同首頁自製轉盤）：標題才和其他卡片的標題對齊同一條左緣 */}
          <summary className="flex min-h-12 list-none items-center justify-between gap-2 font-serif text-base font-semibold [&::-webkit-details-marker]:hidden">
            邀請其他人加入
            <Chevron className="disclosure-chevron h-5 w-5 shrink-0" />
          </summary>
          <div className="pb-4"><InviteQRCode code={room.code} /></div>
        </details>
      )}
      {/* 房主 lobby 依設定的先後排：邀請→用餐時間→探索檔位→無障礙模式→地點→我的條件（距離在前）→菜系過濾→搜尋。
          菜系過濾放在條件後面：它篩的是大家填的料理偏好 */}
      {isHost ? (
        <>
          <MealTimeSetting room={room} searching={searching} settings={settings} />
          <ExplorationSetting room={modes} searching={searching} settings={settings} />
          <AccessibilityModeSetting room={modes} searching={searching} settings={settings} />
          {relocation}
        </>
      ) : <RoomSettingsSummary room={room} />}
      {me && <ConditionsForm me={me} isHost={isHost} searchVersion={room.search_version} disabled={searching}
        onFlushAvailable={onFlushAvailable} onAddCuisinesAvailable={onAddCuisinesAvailable} />}
      {isHost && <CuisineFilterSetting room={modes} searching={searching} settings={settings} />}
      {/* lobby 有兩三個畫面長：搜尋鈕（與誰還沒準備）黏在底部，房主不必捲到最後才看得到 */}
      {isHost && (
        <div data-action-bar className={`${ACTION_BAR} space-y-3`}>
          <button type="button" className="btn btn-primary w-full"
            disabled={searching || settings.roomSettingsBlocked || !guestsReady || !room.has_location}
            aria-busy={searching} onClick={onSearch}>
            {searchButtonContent(searching, room.has_location, guestsReady, guestsNotReady)}
          </button>
          {searchSlow && (
            <p role="status" className="text-center text-sm text-fg-muted">
              搜尋仍在進行；首次使用可能需要約 15 秒。
            </p>
          )}
        </div>
      )}
    </>
  )
}

function searchButtonContent(searching: boolean, hasLocation: boolean, guestsReady: boolean, guestsNotReady: number) {
  if (searching) return <><Spinner className="h-5 w-5" />搜尋中…</>
  if (!hasLocation) return '請先選擇用餐地點'
  return guestsReady ? '開始搜尋餐廳' : `還有 ${guestsNotReady} 人還沒準備好`
}
