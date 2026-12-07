import { useCallback, useEffect, useRef, useState } from 'react'
import { Link, useLocation, useNavigate } from 'react-router-dom'
import { leaveRooms, wakeApi } from '../lib/api'
import { applyDefaultPrefs } from '../lib/defaultPrefs'
import { loadLastDeparture, saveRoomDeparture } from '../lib/departure'
import { readUpgradeMarker } from '../lib/guestUpgrade'
import { inviteCodeFromLink } from '../lib/invite'
import { joinRoomErrorMessage } from '../lib/joinErrors'
import { fetchLeaveRooms, type LeaveTarget } from '../lib/roomMembership'
import { supabase } from '../lib/supabase'
import { getUid } from '../lib/uid'
import { Alert, Logo, LogOut, Spinner } from '../components/icons'
import CustomWheel from '../components/CustomWheel'
import { LeaveConfirm, LeaveRoomsList } from '../components/LeaveConfirm'
import { RecentRatingPrompt } from '../components/RatingPrompt'
import { ThemeMenu } from '../components/ThemeMenu'

// create_room 的 raise exception 原文還是舊用詞；改 DB 文案要動 migration，前端換成畫面用詞。
// 其餘錯誤（網路、PostgREST 英文訊息、DB 內部檢查）不透傳原文，比照 joinRoom 給固定文案
const CREATE_ROOM_MESSAGES: Record<string, string> = {
  '建房額度已用完，請稍後再試': '發起聚餐的次數已達上限，請稍後再試',
  '訪客需完成註冊後才能建立房間': '訪客需完成註冊後才能發起聚餐',
  '未登入': '登入狀態已失效，請重新登入後再試',
}
const CREATE_ROOM_FAILED = '發起聚餐失敗，請稍後再試'

type AuthState = 'checking' | 'guest' | 'member' | 'error'

function hasLeaveConfirmedState(state: unknown): boolean {
  return typeof state === 'object' && state !== null && 'leaveConfirmed' in state
    && (state as { leaveConfirmed?: unknown }).leaveConfirmed === true
}

function HomeAuthAction({ authState, busy, leavePending, onCreateRoom, onRetryAuth }: {
  authState: AuthState
  busy: boolean
  leavePending: boolean
  onCreateRoom: () => void
  onRetryAuth: () => void
}) {
  if (authState === 'guest') {
    return <Link to="/auth?mode=register" className="btn btn-primary w-full">註冊後發起聚餐</Link>
  }
  if (authState === 'member') {
    return (
      <button type="button" onClick={onCreateRoom} disabled={busy || leavePending} className="btn btn-primary w-full">
        {busy && <Spinner className="h-5 w-5" />}
        {busy ? '發起中…' : '發起聚餐'}
      </button>
    )
  }
  if (authState === 'error') {
    return (
      <div className="space-y-2">
        <p className="flex items-center gap-2 text-sm text-danger" role="alert">
          <Alert className="h-5 w-5 shrink-0" />
          無法確認帳號狀態，請重新檢查
        </p>
        <button type="button" className="btn btn-primary w-full" onClick={onRetryAuth}>重新檢查</button>
      </div>
    )
  }
  return <p role="status" className="text-sm text-fg-muted">正在確認帳號狀態…</p>
}

function HomeLeaveDialog({ target, onReturn, onConfirmLeave }: {
  target: LeaveTarget
  onReturn: (roomId: string) => void
  onConfirmLeave: () => void
}) {
  // leave 是全退（POST /api/leave 不挑房），所以每個房籍都要講
  const rooms = target.kind === 'rooms' ? target.rooms : []
  const multi = rooms.length > 1
  // 「回到聚餐」是 button 不是 Link：React 的 autoFocus 只對表單控制項生效，
  // 焦點必須落在安全那顆，不能落在「退出聚餐」上。
  // 不給 onClose（Esc）：留在首頁又不決定會讓建房/加入永遠禁用，不是合法終態。
  return (
    <LeaveConfirm title="你還有進行中的聚餐"
      actions={<>
        {rooms.length === 1 && (
          <button type="button" autoFocus className="btn btn-primary w-full"
            onClick={() => onReturn(rooms[0].id)}>回到聚餐</button>
        )}
        {target.kind === 'unknown' && (
          <button type="button" autoFocus className="btn btn-quiet w-full"
            onClick={() => window.location.reload()}>重新整理再試</button>
        )}
        <button type="button" className="btn w-full bg-danger text-on-danger"
          onClick={onConfirmLeave}>退出聚餐</button>
      </>}>
      {target.kind === 'unknown' && (
        <p className="text-sm text-fg-muted">
          你可能還有進行中的聚餐，但聚餐現況查不到（連線可能不穩），離開後的影響無法確認
          ——不確定就先重新整理再試，確定要走再按退出聚餐。
        </p>
      )}
      {rooms.length === 1 && (
        <p className="text-sm text-fg-muted">
          你回到首頁了，但你還有一場進行中的聚餐（{rooms[0].code}）。退出後果如下：
        </p>
      )}
      {multi && (
        <p className="text-sm text-fg-muted">
          你回到首頁了，但你還有 {rooms.length} 場進行中的聚餐，退出會一次全部退出：
        </p>
      )}
      {/* 多房時回房入口掛在各房區塊內，不替使用者猜要回哪一間（比照 HistoryPage） */}
      <LeaveRoomsList rooms={rooms} onReturn={onReturn} />
    </LeaveConfirm>
  )
}

function HomeHeader({ leavePending }: { leavePending: boolean }) {
  return (
    <header className="mx-auto w-full max-w-md px-4 pt-4">
      {/* 字級特大時 320px 並排不下：按鈕組換到下一行並靠右，不撐出水平捲動 */}
      <div className="flex flex-wrap items-center justify-between gap-y-1">
        <div className="flex items-center gap-2">
          <Logo className="h-8 w-8" />
          {/* 320px 要和兩顆按鈕並排：手機 text-lg，sm 以上才放大 */}
          <span className="font-serif text-lg font-black tracking-[0.12em] whitespace-nowrap sm:text-xl">今天吃什麼</span>
        </div>
        {/* grow：同一行時吃滿標題右邊的空間（狀態文字照舊能排成一行），換行後佔滿整行、按鈕靠右 */}
        <div className="flex grow flex-col items-end gap-1">
          <div className="flex items-center gap-1 sm:gap-1.5">
            <ThemeMenu />
            <Link to="/history" className="btn btn-quiet min-h-11 px-2 text-sm sm:px-3">足跡</Link>
            {/* 登出走同一道 leavePending 閘門（比照建房/加入）：查房籍還在飛、或確認 dialog
                開著時登出，App.tsx 的 auth listener 會卸載本頁，doLeave() 永遠不會執行，
                伺服器端房籍留著——該使用者變成幽靈成員，條件與票繼續約束房間盤面。
                閘門不會鎖死：fetchLeaveRooms 有逾時（查詢 5 秒、等飛行中退房另限 60 秒），逾時也會開出 dialog，
                兩顆按鈕都會讓 leavePending settle（roomMembership.test.ts 釘住那條出口） */}
            {/* 320px 要塞外觀鈕＋足跡＋登出：手機只留圖示，「登出」仍是按鈕的可及名稱 */}
            <button type="button" className="btn btn-quiet min-h-11 min-w-11 px-3 text-sm" disabled={leavePending}
              onClick={() => { void supabase.auth.signOut() }}>
              <LogOut className="h-4 w-4" />
              <span className="sr-only sm:not-sr-only">登出</span>
            </button>
          </div>
          {leavePending && (
            // w-0 min-w-full：寬度跟著按鈕欄，不拿自己的字寬撐按鈕欄。否則換行判斷會算進這行字，
            // 每次進首頁查房籍的那一下，320／360px 預設字級的按鈕就會掉到第二行
            <p role="status" className="w-0 min-w-full text-right text-xs text-fg-muted">
              正在確認聚餐狀態，確認後才能登出
            </p>
          )}
        </div>
      </div>
      <div className="double-rule mt-4" />
    </header>
  )
}

function JoinCodeCard({ code, joinError, disabled, onCodeChange, onSubmit }: {
  code: string
  joinError: string
  disabled: boolean
  onCodeChange: (value: string) => void
  onSubmit: (e: React.FormEvent) => void
}) {
  return (
    <section className="card animate-rise space-y-3">
      <h2 className="text-base font-semibold">已經有邀請碼？</h2>
      <form onSubmit={onSubmit} className="flex gap-2">
        <input className="field flex-1 font-mono text-lg tracking-[0.3em] uppercase"
          aria-label="邀請碼" placeholder="A1B2C3D4E5F6" autoCapitalize="characters"
          value={code} onChange={e => onCodeChange(e.target.value)}
          onPaste={e => {
            const pasted = inviteCodeFromLink(e.clipboardData.getData('text'))
            if (!pasted) return
            e.preventDefault()
            onCodeChange(pasted)
          }}
          required minLength={12} maxLength={12} pattern="[0-9A-Fa-f]{12}" />
        <button className="btn btn-quiet px-5" type="submit" disabled={disabled}>加入</button>
      </form>
      {joinError && (
        <p role="alert" className="banner bg-danger-soft text-danger">
          <Alert className="h-5 w-5 shrink-0" />
          <span>{joinError}</span>
        </p>
      )}
    </section>
  )
}

function useHomeLeaveGate(mountedRef: React.RefObject<boolean>) {
  const nav = useNavigate()
  const location = useLocation()
  // 回首頁＝離席（ADR-0007）：settle 前禁用建房/加入，避免晚到的 leave 誤刪新房
  const [leavePending, setLeavePending] = useState(true)
  const [leaveTarget, setLeaveTarget] = useState<LeaveTarget | null>(null)
  const leaveDecided = useRef(false)

  const doLeave = useCallback(() => {
    void leaveRooms()
      .catch(() => { /* 首頁維持 best-effort；下次進首頁再確認房籍。 */ })
      .finally(() => { if (mountedRef.current) setLeavePending(false) })
  }, [mountedRef])

  useEffect(() => {
    if (leaveDecided.current) return
    leaveDecided.current = true
    if (hasLeaveConfirmedState(location.state)) {
      nav(location.pathname, { replace: true, state: null })
      doLeave()
      return
    }
    void fetchLeaveRooms().then(rooms => {
      if (!mountedRef.current) return
      if (rooms && rooms.length === 0) setLeavePending(false)
      else if (rooms?.every(r => r.stale)) doLeave()
      else setLeaveTarget(rooms ? { kind: 'rooms', rooms } : { kind: 'unknown' })
    })
  }, [location, nav, doLeave, mountedRef])

  function confirmLeave() {
    setLeaveTarget(null)
    doLeave()
  }

  return { leavePending, leaveTarget, confirmLeave }
}

function useHomeAuthState(mountedRef: React.RefObject<boolean>) {
  const [authState, setAuthState] = useState<AuthState>('checking')
  const loadAuthState = useCallback(async () => {
    setAuthState('checking')
    try {
      const { data, error } = await supabase.auth.getUser()
      if (error || !data.user) throw error ?? new Error('Missing user')
      if (!mountedRef.current) return
      const user = data.user
      const upgrading = readUpgradeMarker(user.id) !== null
      setAuthState(user.is_anonymous === true || upgrading ? 'guest' : 'member')
    } catch {
      if (mountedRef.current) setAuthState('error')
    }
  }, [mountedRef])
  useEffect(() => { void loadAuthState() }, [loadAuthState])
  return { authState, loadAuthState }
}

export default function HomePage() {
  const nav = useNavigate()
  const [code, setCode] = useState('')
  const [createError, setCreateError] = useState('')
  const [joinError, setJoinError] = useState('')
  const [busy, setBusy] = useState(false)
  const mountedRef = useRef(true)

  useEffect(() => {
    mountedRef.current = true
    return () => { mountedRef.current = false }
  }, [])

  const { leavePending, leaveTarget, confirmLeave } = useHomeLeaveGate(mountedRef)
  const { authState, loadAuthState } = useHomeAuthState(mountedRef)

  // 已登入的人不經過 AuthPage，先喚醒 API 讓冷啟動不整段算在搜尋上
  useEffect(() => { wakeApi() }, [])

  async function createRoom() {
    setBusy(true)
    setCreateError('')
    setJoinError('')
    try {
      const creatorUid = await getUid()
      if (!creatorUid) return
      const pos = loadLastDeparture(creatorUid)
      const { data, error } = await supabase.rpc('create_room', pos ? { p_lat: pos.lat, p_lng: pos.lng } : {})
      if (error) {
        setCreateError(CREATE_ROOM_MESSAGES[error.message] ?? CREATE_ROOM_FAILED)
        return
      }
      await applyDefaultPrefs(data)
      if (pos) saveRoomDeparture(data, pos)
      nav(`/room/${data}`)
    } finally {
      setBusy(false)
    }
  }

  async function joinRoom(e: React.FormEvent) {
    e.preventDefault()
    setJoinError('')
    setCreateError('')
    setBusy(true)
    try {
      const { data, error } = await supabase.rpc('join_room', { p_code: code })
      if (error || !data) {
        setJoinError(joinRoomErrorMessage(error?.message))
      } else {
        await applyDefaultPrefs(data)
        nav(`/room/${data}`)
      }
    } finally {
      setBusy(false)
    }
  }

  return (
    <>
      <div className="min-h-screen" inert={!!leaveTarget}>
        <HomeHeader leavePending={leavePending} />
        <main className="mx-auto w-full max-w-md space-y-4 p-4">
          <CustomWheel />
          <section className="card animate-rise space-y-4 p-5">
            <div aria-hidden="true" className="flex items-center gap-2.5 text-xs tracking-[0.3em] text-brand">
              本次聚餐
              <span className="h-px flex-1 bg-brand/30" />
            </div>
            <h1 className="text-3xl leading-tight font-black tracking-[0.04em]">開一場聚餐決策</h1>
            <p className="text-sm leading-relaxed text-fg-muted">
              發起聚餐後再設定用餐時間與地點，把邀請連結給大家，各自設好條件就能開始搜尋。
            </p>
            <HomeAuthAction authState={authState} busy={busy} leavePending={leavePending}
              onCreateRoom={() => { void createRoom() }} onRetryAuth={() => { void loadAuthState() }} />
            {createError && (
              <p role="alert" className="banner bg-danger-soft text-danger">
                <Alert className="h-5 w-5 shrink-0" />
                <span>{createError}</span>
              </p>
            )}
          </section>
          <JoinCodeCard code={code} joinError={joinError} disabled={busy || leavePending}
            onCodeChange={next => { setCode(next); setJoinError('') }} onSubmit={joinRoom} />
          <RecentRatingPrompt />
        </main>
      </div>
      {leaveTarget && (
        <HomeLeaveDialog target={leaveTarget} onReturn={id => nav(`/room/${id}`)} onConfirmLeave={confirmLeave} />
      )}
    </>
  )
}
