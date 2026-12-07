import type { ReactNode } from 'react'
import { Link } from 'react-router-dom'
import { leaveNotice } from '../lib/leaveNotice'
import type { LeaveRoom, LeaveTarget } from '../lib/roomMembership'

// 「回首頁＝離席」（ADR-0007）確認框的共用外殼：RoomPage 的 header logo、HistoryPage 的
// 兩個回首頁入口、HomePage 的 mount 攔截。其他「先離房」的確認也借用這個外殼：JoinPage 加入
// 新房前、AuthPage 切換到既有帳號前，以及 RoomPage 的站內確認框（修改條件、取消初選、最後一家重轉）。
//
// 這段版面不是裝飾：多房籍在 320x568 會長到超出畫面，垂直置中時上下一起溢出、
// 「取消」與「確認」都點不到。卡片限高在視窗內（max-h-full + flex-col），只讓中段
// 捲動（min-h-0 flex-1 overflow-y-auto——沒有 min-h-0 這個 flex item 不肯縮），
// 標題與按鈕組 shrink-0 永遠在位。實機量測驗過，第三次手抄必走鐘，故抽出。
//
// 按鈕組由呼叫端帶入：各處的鈕數、順序與 320px 排法都不同（RoomPage、JoinPage、AuthPage
// 在 sm 以上並排，HistoryPage、HomePage 一律直排）。autoFocus 與關閉後的焦點還原也留在呼叫端
// ——觸發元素只有呼叫端知道，HomePage 的 mount 攔截根本沒有觸發元素。
export function LeaveConfirm({ title, onClose, actions, actionsClassName, children }: {
  title: string
  // Esc 關閉；HomePage 的 mount 攔截沒有「留在首頁但不決定」的合法終態，故不給
  onClose?: () => void
  actions: ReactNode
  actionsClassName?: string
  children: ReactNode
}) {
  return (
    // Esc 掛外層：焦點由 autoFocus 進到按鈕，keydown 從 dialog 內冒泡上來。
    // 遮罩用 black 而非 fg：fg 在深色主題是米白，會變成一層亮霧
    <div className="fixed inset-0 z-30 flex animate-fade items-center justify-center bg-black/50 p-3"
      onKeyDown={onClose && (e => { if (e.key === 'Escape') onClose() })}>
      <div role="dialog" aria-modal="true" aria-labelledby="leave-title" aria-describedby="leave-body"
        className="card flex max-h-full w-full max-w-sm animate-rise flex-col space-y-3">
        <h2 id="leave-title" className="shrink-0 text-base font-semibold">{title}</h2>
        <div id="leave-body" className="min-h-0 flex-1 space-y-3 overflow-y-auto">{children}</div>
        <div className={`flex shrink-0 flex-col gap-2 ${actionsClassName ?? ''}`}>{actions}</div>
      </div>
    </div>
  )
}

// 房內可達頁（RoomPage / HistoryPage）的後果內文：兩處字句完全相同，且 `POST /api/leave`
// 是全退不挑房——只講「當前這一間」會漏報殘留房籍（P2-A 在足跡頁修過的同一個洞）。
// 資料一律來自點擊當下的 fetchLeaveRooms()，不讀任何本地快照：useRoom 的 room 在查詢
// 失敗時會保留舊物件（useRoom 的 refetch 只在查到列時更新 room、查無列才清成 null），拿它的 status 講
// 「之後可用邀請碼重新加入」時 join_room 可能早就不匹配了。
//
// HomePage 的 mount 攔截不共用這段引言：它已經在首頁，時態不同；只共用下面的 LeaveRoomsList。
//
// 不同於上面的外殼，各頁（RoomPage、HistoryPage、JoinPage）都以 <LeaveRoomsBody /> 渲染：它是真元件，可以用 hook。
//
// onReturn（JoinPage）：多房時加入頁沒有「取消」接住焦點，回房入口改成 <button> 才能 autoFocus；
// 怎麼導航由呼叫端決定（加入頁用 replace，上一頁才不會回到加入頁再跑一次加入）
// leaveAction：多房引言裡「什麼動作會全部退出」，加入頁是加入新聚餐、不是回首頁；
// disabled：退房送出中別讓人回到正在退出的房
export function LeaveRoomsBody({ target, onReturn, leaveAction = '回首頁', disabled }: {
  target: LeaveTarget; onReturn?: (roomId: string) => void; leaveAction?: string; disabled?: boolean
}) {
  const rooms = target.kind === 'rooms' ? target.rooms : []
  const multi = rooms.length > 1
  return (
    <>
      {target.kind === 'unknown' && (
        <p className="text-sm text-fg-muted">
          你還有進行中的聚餐，回首頁就會退出。聚餐現況查不到（連線可能不穩），
          離開後的影響無法確認——不確定就先取消，稍後再試。
        </p>
      )}
      {rooms.length === 1 && (
        <p className="text-sm text-fg-muted">你目前還有一場進行中的聚餐（{rooms[0].code}）：</p>
      )}
      {multi && (
        <p className="text-sm text-fg-muted">
          你目前有 {rooms.length} 場進行中的聚餐，{leaveAction}會一次全部退出：
        </p>
      )}
      <LeaveRoomsList rooms={rooms} onReturn={onReturn} disabled={disabled} />
    </>
  )
}

// 各房後果清單：LeaveRoomsBody 與 HomePage 的 mount 攔截共用（引言各自寫）。
// 多房時回房入口掛在各房區塊內，不替使用者猜要回哪一間；onReturn 同上，HomePage 也帶（它沒有「取消」）
export function LeaveRoomsList({ rooms, onReturn, disabled }: {
  rooms: LeaveRoom[]; onReturn?: (roomId: string) => void; disabled?: boolean
}) {
  const multi = rooms.length > 1
  return (
    <>
      {rooms.map((r, i) => (
        <div key={r.id} className={multi ? 'space-y-2 rounded-card border border-border p-3' : ''}>
          {multi && <p className="text-sm font-semibold">聚餐 {r.code}</p>}
          <ul className="list-disc space-y-1 pl-5 text-sm text-fg-muted">
            {leaveNotice(r.status, r.memberCount, r.code, r.isHost).map(p => <li key={p}>{p}</li>)}
          </ul>
          {multi && (onReturn
            ? <button type="button" autoFocus={i === 0} className="btn btn-quiet w-full" disabled={disabled}
                onClick={() => onReturn(r.id)}>回到 {r.code}</button>
            : <Link to={`/room/${r.id}`} className="btn btn-quiet w-full">回到 {r.code}</Link>
          )}
        </div>
      ))}
    </>
  )
}
