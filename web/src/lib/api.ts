import { DIETARY_LABEL } from './labels'
import { supabase } from './supabase'

type PostOptions = {
  signal?: AbortSignal
  onRequestStart?: () => void
}

async function post(path: string, body?: unknown, options: PostOptions = {}): Promise<Response> {
  const { data } = await supabase.auth.getSession()
  options.signal?.throwIfAborted()
  const token = data.session?.access_token ?? ''
  options.onRequestStart?.()
  return fetch(`${import.meta.env.VITE_API_URL ?? ''}${path}`, {
    method: 'POST',
    headers: {
      Authorization: `Bearer ${token}`,
      ...(body === undefined ? {} : { 'Content-Type': 'application/json' }),
    },
    body: body === undefined ? undefined : JSON.stringify(body),
    signal: options.signal,
  })
}

// 只發不等：喚醒閒置休眠的 Render，讓冷啟動和使用者填表／設條件的時間重疊；失敗靜默
export function wakeApi(signal?: AbortSignal): void {
  void fetch(`${import.meta.env.VITE_API_URL ?? ''}/healthz`, {
    method: 'GET',
    cache: 'no-store',
    credentials: 'omit',
    signal,
  }).catch(() => {})
}

// 沒有 body.error 時的後備文案：5xx 多半是 Render 冷啟動或部署中的閘道錯誤，狀態碼對使用者沒有意義
function fallbackError(fallback: string, status: number): string {
  return status >= 500 ? `${fallback}：伺服器暫時沒有回應，請稍後再試` : `${fallback}（${status}）`
}

// 409 即使操作遭拒，伺服器也可能已提交重算結果，呼叫端要補抓快照。
export type CommandResult = string | null | { conflict: string }

// 共用錯誤萃取：伺服器 body.error 優先，沒有才用 fallback
async function postAction(path: string, fallback: string, body?: unknown): Promise<CommandResult> {
  const res = await post(path, body)
  if (res.ok) return null
  const msg = await res.json().then(b => b.error as string).catch(() => null)
  const message = msg || fallbackError(fallback, res.status)
  return res.status === 409 ? { conflict: message } : message
}

export type SearchOutcome = { error: string | null; warning: string | null; conflict?: boolean }

const degradedWarning = '外部搜尋暫時失敗，本次使用 30 天內的快取資料'

export async function searchRoom(roomId: string, options: PostOptions & { version?: number } = {}): Promise<SearchOutcome> {
  const request = options.version === undefined ? undefined : { version: options.version }
  const res = await post(`/api/rooms/${roomId}/search`, request, options)
  if (res.status === 422) {
    const body = await res.json()
    const warning = body.degraded ? degradedWarning : null
    // 嚴格禁忌（素食）的定向檢索掛掉時結果集不完整，這時叫人放寬條件或換地點都是錯的
    // 建議——該叫人重試。伺服器只把嚴格禁忌詞放進這個欄位（菜系檢索失敗只少了補召回，
    // spec §7 容忍），所以有值就代表這次的結果不能當成「真的沒有」。兩種 422 都可能帶。
    const unfulfilled = (body.unfulfilled_dietary_terms ?? []) as string[]
    if (unfulfilled.length > 0) {
      const names = unfulfilled.map(t => DIETARY_LABEL[t] ?? t).join('、')
      return { error: `「${names}」的搜尋暫時失敗，這次的結果不完整，放寬條件不會有幫助。請稍後再試一次。`, warning }
    }
    // 附近沒餐廳 ≠ 條件太嚴：後者叫人放寬條件才有用，前者要叫人換地點
    if (body.error === 'no_restaurants_in_range') return { error: body.message, warning }
    const by = Object.entries((body.excluded_by ?? {}) as Record<string, number>)
      .sort((a, b) => b[1] - a[1])
    const label: Record<string, string> = { budget: '預算', dietary: '飲食禁忌', closed: '營業時間', cuisine: '菜系', accessibility: '無障礙模式' }
    // excluded_by 缺席/空物件時別把 undefined 插進字串
    return {
      error: by.length === 0
        ? '找不到符合條件的餐廳，請放寬條件'
        : `找不到符合所有條件的餐廳。\n最主要原因：${label[by[0][0]] ?? by[0][0]}（排除 ${by[0][1]} 家）。\n請放寬條件後再試。`,
      warning,
    }
  }
  if (!res.ok) {
    const msg = await res.json().then(b => b.error as string).catch(() => null)
    const error = msg || fallbackError('搜尋失敗', res.status)
    return res.status === 409 ? { error, warning: null, conflict: true } : { error, warning: null }
  }
  const body = await res.json()
  return {
    error: null,
    warning: body.degraded ? degradedWarning : null,
  }
}

export async function drawRoom(roomId: string, version: number): Promise<CommandResult> {
  return postAction(`/api/rooms/${roomId}/draw`, '抽選失敗', { version })
}

export async function confirmDraw(roomId: string, version: number): Promise<CommandResult> {
  return postAction(`/api/rooms/${roomId}/confirm`, '確認失敗', { version })
}

export async function redrawRoom(roomId: string, version: number): Promise<CommandResult> {
  return postAction(`/api/rooms/${roomId}/redraw`, '重轉失敗', { version })
}

export async function startVoting(roomId: string, version: number): Promise<CommandResult> {
  return postAction(`/api/rooms/${roomId}/start-voting`, '開始投票失敗', { version })
}

export async function editConditions(roomId: string, version: number): Promise<CommandResult> {
  return postAction(`/api/rooms/${roomId}/edit-conditions`, '修改條件失敗', { version })
}

export async function voteLocation(roomId: string, want: boolean, version: number): Promise<CommandResult> {
  return postAction(`/api/rooms/${roomId}/location-vote`, '改地點表決失敗', { want, version })
}

export async function chooseLocation(roomId: string, lat: number, lng: number, version: number): Promise<CommandResult> {
  return postAction(`/api/rooms/${roomId}/location`, '更新地點失敗', { lat, lng, version })
}

// 初選（ADR-0010）：過半由伺服器在同一交易內直接把房間轉進 shortlisting
export async function voteShortlist(roomId: string, want: boolean, version: number): Promise<CommandResult> {
  return postAction(`/api/rooms/${roomId}/shortlist-vote`, '初選表決失敗', { want, version })
}

export async function pickShortlist(roomId: string, restaurantId: string,
  op: 'cast' | 'retract', version: number): Promise<CommandResult> {
  return postAction(`/api/rooms/${roomId}/pick`, '圈選失敗', { restaurant_id: restaurantId, op, version })
}

export async function cancelShortlist(roomId: string, version: number): Promise<CommandResult> {
  return postAction(`/api/rooms/${roomId}/cancel-shortlist`, '取消初選失敗', { version })
}

// 投票/否決/收回的唯一入口（D15）：Go 單一交易寫票 + 權威重算，Realtime 推回全員
export async function voteRoom(roomId: string, vote: {
  restaurantId: string; kind: 'up' | 'veto'; op: 'cast' | 'retract'; version: number
}): Promise<CommandResult> {
  const { restaurantId, kind, op, version } = vote
  return postAction(`/api/rooms/${roomId}/vote`, '投票失敗',
    { restaurant_id: restaurantId, kind, op, version, compact: true })
}

// 回首頁＝離席（ADR-0007）：mount 時打一次，退掉自己的所有房（殘留舊房自癒）。
// 錯誤交給呼叫端：加入新房必須先確認離席成功；首頁另採 best-effort。
// 60 秒 timeout（eng review 1A）：建房/加入鈕等本函式 settle 才解禁，Go 懸而不斷時
// 不能讓只需 Supabase 的建房入口被懸掛的 fetch 鎖死。原本 5 秒，但 Render free 閒置 15 分鐘
// 就休眠、冷啟動約 50 秒（docs/deploy.md）——吃完飯回來按退房必定逾時、請求被 abort，
// 首頁又吞掉錯誤，房籍就留著（2026-10-01 回報：末位退房幾天後還問要不要回房）。
// single-flight（eng review D12）：StrictMode dev 會雙跑 mount effect，第二發若晚於
// 新建房落地會誤刪新房——飛行中共用同一 promise，第二發不出網路。
let leaveInFlight: Promise<void> | null = null

export function leaveRooms(): Promise<void> {
  leaveInFlight ??= (async () => {
    try {
      const response = await post('/api/leave', undefined, { signal: AbortSignal.timeout(60_000) })
      if (!response.ok) throw new Error(`離席失敗（${response.status}）`)
    } finally {
      leaveInFlight = null
    }
  })()
  return leaveInFlight
}

// 退房還在飛（null = 沒有）：房籍查詢要等它落地，否則會把馬上要刪的房當成還在
export function pendingLeave(): Promise<void> | null {
  return leaveInFlight
}

// 訪客升級前的 Email 檢查（server/guest_auth.go）。body.error 是錯誤碼，原樣當 message 丟出，
// 由 authErrorMessage 對照中文。逾時同 leaveRooms：Render 冷啟動約 50 秒
export async function validateUpgradeEmail(email: string): Promise<void> {
  const res = await post('/api/auth/validate-upgrade-email', { email }, { signal: AbortSignal.timeout(60_000) })
  if (!res.ok) {
    const body = await res.json().catch(() => ({})) as { error?: string }
    throw new Error(body.error ?? 'upgrade validation failed')
  }
}
