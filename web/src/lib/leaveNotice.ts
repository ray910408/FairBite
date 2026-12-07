import type { Room } from './types'

type NoticeContext = {
  solo: boolean
  deletePoint: string
  code: string
  memberCount: number | null
}

const REJOIN_LATER = '目前無法用邀請碼重新加入；若候選耗盡回到等待階段，同一邀請碼才會重新開放'
const REJOIN_LATER_AFTER = '目前無法用邀請碼重新加入；若之後候選耗盡回到等待階段，同一邀請碼才會重新開放'

function lobbyNotice({ solo, deletePoint, code, memberCount }: NoticeContext): string[] {
  if (solo) {
    return [deletePoint, `邀請碼 ${code} 會跟著失效，要再約只能重開一場`, '你設定的條件也會一起消失']
  }
  const rejoin = memberCount === null
    ? '目前還在等待中：只要聚餐還在（你不是最後一位），之後仍可用邀請碼重新加入；發起人一開始搜尋就不能再加入'
    : '目前還在等待中，之後可用邀請碼重新加入；發起人一開始搜尋就不能再加入'
  return ['你設定的條件會作廢，不再影響這場決策', deletePoint, rejoin]
}

const STATUS_NOTICES: Record<Exclude<Room['status'], 'lobby' | 'decided'>, (ctx: NoticeContext) => string[]> = {
  pending: ({ solo, deletePoint }) => solo
    ? [deletePoint, '待確認結果與整份候選名單會跟著刪除，不會寫入足跡', '離開後無法用邀請碼重新加入']
    : ['待確認結果不會因你離開而寫入足跡，發起人仍可確認或排除重轉', deletePoint, REJOIN_LATER],
  relocating: ({ solo, deletePoint }) => solo
    ? [deletePoint, '等待選擇的新地點與聚餐條件會一起消失', '離開後無法用邀請碼重新加入']
    : ['你的條件會退出這場重新搜尋', deletePoint, '發起人選好新地點並回到等待階段後，只要聚餐還在就能再用同一邀請碼加入'],
  // candidates 階段還沒有票；離席在這裡是條件退出重算（ADR-0007、leave.go 的 rescore）
  candidates: ({ solo, deletePoint }) => solo
    ? [deletePoint, '已經跑出來的候選名單會跟著刪除，不會留下任何紀錄', '你設定的條件與偏好也會一起消失，離開後無法用邀請碼重新加入']
    : ['你的條件與偏好會退出重算，候選名單會重新分割', deletePoint, REJOIN_LATER_AFTER],
  // 初選階段只有圈選、沒有票；開始投票前退房者的圈選即刻作廢（ADR-0010）
  shortlisting: ({ solo, deletePoint }) => solo
    ? [deletePoint, '已經跑出來的候選名單與你的圈選會跟著刪除，不會留下任何紀錄', '你設定的條件與偏好也會一起消失，離開後無法用邀請碼重新加入']
    : ['你的圈選會作廢，條件與偏好退出重算', deletePoint, REJOIN_LATER_AFTER],
  voting: ({ solo, deletePoint }) => solo
    ? [deletePoint, '你的票和整份候選名單會跟著刪除，不會留下任何紀錄', REJOIN_LATER]
    : ['你的投票會即刻作廢，候選盤面會重新計算', deletePoint, REJOIN_LATER],
}

// 「回首頁＝離席」（ADR-0007）的後果清單，RoomPage 與 HistoryPage 共用一份。
// memberCount = null 或 isHost = null 代表不可判定，退回兩種人數下都成立的條件句。
export function leaveNotice(
  status: Room['status'], memberCount: number | null, code: string, isHost: boolean | null,
): string[] {
  // 定案後房間沒有下一步（單次房，ADR-0004）：票、房主移交、末位刪房都不再影響任何人，
  // 同席紀錄也不隨刪房消失（CONTEXT.md 房間）。講了只是嚇人，只留看結果的地方與回不來這件事
  if (status === 'decided') {
    return ['聚餐已定案，抽中的結果之後在「足跡」查看', '離開後就回不到這場聚餐了']
  }
  const solo = memberCount !== null && memberCount <= 1
  const deletePoint = solo
    ? '你是這場聚餐唯一的成員，離開後這場聚餐會直接刪除'
    : '你若是最後一位成員，這場聚餐會直接被刪除'
  // 肯定句要「確定是房主」且「確定還有別人」；任一不可判定就退回「你若是房主」
  const hostPrefix = isHost && memberCount !== null ? '你是發起人：離開後' : '你若是發起人，'
  const hostPoint = solo || isHost === false
    ? null
    : `${hostPrefix}發起人身分會移交給其餘成員（已註冊者優先，再依加入先後），你重新加入也不會拿回發起人權限`
  const ctx: NoticeContext = { solo, deletePoint, code, memberCount }
  const base = status === 'lobby' ? lobbyNotice(ctx) : STATUS_NOTICES[status](ctx)
  return hostPoint ? [...base, hostPoint] : base
}
