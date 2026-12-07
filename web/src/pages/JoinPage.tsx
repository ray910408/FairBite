import { useCallback, useEffect, useRef, useState } from 'react'
import { useNavigate, useParams } from 'react-router-dom'
import { leaveRooms } from '../lib/api'
import { applyDefaultPrefs } from '../lib/defaultPrefs'
import { normalizeInviteCode } from '../lib/invite'
import {
  guestNicknameValidationMessage, joinRoomErrorMessage, resolveInviteErrorMessage, validGuestNickname,
} from '../lib/joinErrors'
import { fetchLeaveRooms, type LeaveTarget } from '../lib/roomMembership'
import { supabase } from '../lib/supabase'
import { Alert, Logo, Spinner } from '../components/icons'
import { LeaveConfirm, LeaveRoomsBody } from '../components/LeaveConfirm'
import { ThemeMenu } from '../components/ThemeMenu'

type InviteRow = { room_id: string; status: string; is_member: boolean }

type ResolveCallbacks = {
  code: string
  isStale: () => boolean
  goRoom: (roomId: string) => void
  setError: (msg: string) => void
  setBusy: (busy: boolean) => void
  setLeaveTarget: (target: LeaveTarget | null) => void
}

async function leaveRoomsForJoin(cb: ResolveCallbacks): Promise<boolean> {
  try {
    await leaveRooms()
  } catch {
    if (!cb.isStale()) {
      cb.setError('原本的聚餐還沒退出完成；請重新確認聚餐狀態後再試')
      cb.setBusy(false)
    }
    return false
  }
  if (cb.isStale()) return false
  cb.setLeaveTarget(null)
  return true
}

async function joinResolvedRow(row: InviteRow, cb: ResolveCallbacks): Promise<'done' | 'retry'> {
  if (row.is_member) {
    cb.goRoom(row.room_id)
    return 'done'
  }
  const memberships = await fetchLeaveRooms()
  if (cb.isStale()) return 'done'
  if (memberships === null) {
    cb.setError('目前無法確認你的聚餐狀態，請稍後再試')
    return 'done'
  }
  if (memberships.length > 0) {
    if (memberships.every(r => r.stale)) return (await leaveRoomsForJoin(cb)) ? 'retry' : 'done'
    cb.setLeaveTarget({ kind: 'rooms', rooms: memberships })
    return 'done'
  }
  const { data, error: joinError } = await supabase.rpc('join_room', { p_code: cb.code })
  if (cb.isStale()) return 'done'
  if (joinError || !data) {
    cb.setError(joinRoomErrorMessage(joinError?.message))
    return 'done'
  }
  await applyDefaultPrefs(data)
  if (!cb.isStale()) cb.goRoom(data)
  return 'done'
}

async function resolveInviteAttempt(cb: ResolveCallbacks): Promise<'done' | 'retry'> {
  const { data, error: resolveError } = await supabase.rpc('resolve_room_invite', { p_code: cb.code })
  if (cb.isStale()) return 'done'
  const row = data?.[0]
  if (resolveError || !row) {
    cb.setError(resolveInviteErrorMessage(resolveError?.message))
    return 'done'
  }
  return joinResolvedRow(row, cb)
}

function JoinLeaveDialog({ target, busy, error, onReturn, onConfirmLeave }: {
  target: LeaveTarget
  busy: boolean
  error: string
  onReturn: (roomId: string) => void
  onConfirmLeave: () => void
}) {
  return (
    <LeaveConfirm title="你目前在另一場聚餐" actionsClassName="sm:flex-row"
      actions={<>
        {/* 多房時各房區塊各有「回到 XXX」（LeaveRoomsBody，焦點落在第一顆），不替使用者猜要回哪一間 */}
        {target.kind === 'rooms' && target.rooms.length === 1 && (
          <button autoFocus className="btn btn-quiet flex-1" type="button" disabled={busy}
            onClick={() => onReturn(target.rooms[0].id)}>取消並回原本的聚餐</button>
        )}
        <button className="btn btn-primary flex-1" type="button" disabled={busy}
          onClick={onConfirmLeave}>退出並加入</button>
      </>}>
      {error && <p role="alert" className="banner bg-danger-soft text-danger">{error}</p>}
      <p className="text-sm text-fg-muted">加入新的聚餐前必須先退出目前的聚餐；不會自動切換，也不會同時留在兩場聚餐。</p>
      <LeaveRoomsBody target={target} onReturn={onReturn} leaveAction="加入新的聚餐" disabled={busy} />
    </LeaveConfirm>
  )
}

function useJoinInviteFlow(code: string) {
  const nav = useNavigate()
  const [needsNickname, setNeedsNickname] = useState(false)
  const [leaveTarget, setLeaveTarget] = useState<LeaveTarget | null>(null)
  const [busy, setBusy] = useState(true)
  const [error, setError] = useState('')
  const inviteGeneration = useRef(0)
  const navRef = useRef(nav)
  useEffect(() => { navRef.current = nav }, [nav])

  const resolveInvite = useCallback(async (generation = inviteGeneration.current, options?: { leaveFirst?: boolean }) => {
    const cb: ResolveCallbacks = {
      code,
      isStale: () => generation !== inviteGeneration.current,
      goRoom: roomId => navRef.current(`/room/${roomId}`, { replace: true }),
      setError, setBusy, setLeaveTarget,
    }
    if (cb.isStale()) return
    setBusy(true)
    setError('')
    if (options?.leaveFirst && !(await leaveRoomsForJoin(cb))) return

    try {
      for (let attempt = 0; attempt < 2; attempt++) {
        if (await resolveInviteAttempt(cb) === 'done') return
      }
    } catch {
      if (!cb.isStale()) setError('目前無法確認邀請，請檢查網路後再試')
    } finally {
      if (!cb.isStale()) setBusy(false)
    }
  }, [code])

  useEffect(() => {
    const generation = ++inviteGeneration.current
    setBusy(true)
    setError('')
    setNeedsNickname(false)
    setLeaveTarget(null)
    void supabase.auth.getSession().then(({ data }) => {
      if (generation !== inviteGeneration.current) return
      if (data.session) void resolveInvite(generation)
      else {
        setNeedsNickname(true)
        setBusy(false)
      }
    }).catch(() => {
      if (generation !== inviteGeneration.current) return
      setError('目前無法確認登入狀態，請稍後再試')
      setBusy(false)
    })
    return () => { inviteGeneration.current = generation + 1 }
  }, [code, resolveInvite])

  return {
    needsNickname, setNeedsNickname, leaveTarget, busy, setBusy, error, setError,
    inviteGeneration, resolveInvite,
  }
}

export default function JoinPage() {
  const nav = useNavigate()
  const { code: rawCode = '' } = useParams()
  const code = normalizeInviteCode(rawCode)
  const [nickname, setNickname] = useState('')
  const {
    needsNickname, setNeedsNickname, leaveTarget, busy, setBusy, error, setError,
    inviteGeneration, resolveInvite,
  } = useJoinInviteFlow(code)

  async function continueAsGuest(e: React.FormEvent) {
    e.preventDefault()
    const generation = inviteGeneration.current
    const displayName = nickname.trim()
    if (!validGuestNickname(displayName)) return
    setBusy(true)
    setError('')
    try {
      const { error: signInError } = await supabase.auth.signInAnonymously({
        options: { data: { display_name: displayName } },
      })
      if (signInError) throw signInError
    } catch {
      if (generation !== inviteGeneration.current) return
      setError('訪客登入失敗，請稍後再試')
      setBusy(false)
      return
    }
    if (generation !== inviteGeneration.current) return
    setNeedsNickname(false)
    await resolveInvite(generation)
  }

  return (
    <>
      <main className="mx-auto flex min-h-screen w-full max-w-sm flex-col justify-center gap-5 p-4"
        inert={!!leaveTarget}>
        <div className="absolute top-4 right-4"><ThemeMenu /></div>
        <div className="flex flex-col items-center gap-3 text-center">
          <Logo className="h-14 w-14" />
          <h1 className="text-2xl font-bold">加入聚餐 {code}</h1>
        </div>

        {busy && !leaveTarget && (
          <div className="flex items-center justify-center gap-2 text-sm text-fg-muted">
            <Spinner className="h-5 w-5" /> 正在確認邀請…
          </div>
        )}

        {needsNickname && (
          <form className="card space-y-4" onSubmit={continueAsGuest}>
            <div className="space-y-1">
              <label className="label" htmlFor="nickname">你的暱稱</label>
              <input id="nickname" className="field" autoComplete="nickname" autoFocus required
                value={nickname} onChange={e => {
                  e.target.setCustomValidity(guestNicknameValidationMessage(e.target.value))
                  setNickname(e.target.value)
                }} placeholder="聚餐裡看到的名字" />
            </div>
            <button className="btn btn-primary w-full" type="submit" disabled={busy}>以訪客身分加入</button>
          </form>
        )}

        {error && (
          <p role="alert" className="banner bg-danger-soft text-danger">
            <Alert className="h-5 w-5 shrink-0" /><span>{error}</span>
          </p>
        )}
        {error && !busy && (
          <>
            <button className="btn btn-quiet w-full" type="button" onClick={() => { void resolveInvite() }}>重新嘗試</button>
            <button className="btn btn-quiet w-full" type="button" onClick={() => nav('/')}>回首頁</button>
          </>
        )}
      </main>
      {leaveTarget && (
        <JoinLeaveDialog target={leaveTarget} busy={busy} error={error}
          onReturn={roomId => nav(`/room/${roomId}`, { replace: true })}
          onConfirmLeave={() => { void resolveInvite(inviteGeneration.current, { leaveFirst: true }) }} />
      )}
    </>
  )
}
