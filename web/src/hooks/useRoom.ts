import { useCallback, useEffect, useRef, useState } from 'react'
import { pickShortlist, voteRoom } from '../lib/api'
import { classifyRoomLoad } from '../lib/roomLoad'
import { applyPickMirror, hasMyPick } from '../lib/shortlist'
import { supabase } from '../lib/supabase'
import type {
  CandidateRow, DrawRow, LocationVoteRow, MemberRow, Room, ShortlistPickRow, ShortlistVoteRow, VoteRow,
} from '../lib/types'
import { getUid } from '../lib/uid'
import { VETO_QUOTA, applyVoteMirror, hasMyVote, myVetoCount, upCounts, voteCountsByMember } from '../lib/votes'

const LOBBY_POLL_MS = 5_000

const ROOM_SELECT_COLUMNS =
  'id, code, host_id, status, exploration, meal_time, cuisine_filter, accessibility_mode, draw_version, search_version, has_location'

const CANDIDATE_SELECT_COLUMNS =
  '*, restaurants(name, address, lat, lng, place_id, source, rating, price_level, cuisine_tags, wheelchair_entrance)'

function roomRealtimeTables(roomId: string) {
  return [
    { table: 'rooms', filter: `id=eq.${roomId}` },
    { table: 'room_members', filter: `room_id=eq.${roomId}` },
    { table: 'draws', filter: `room_id=eq.${roomId}` },
    { table: 'votes', filter: `room_id=eq.${roomId}` },
    { table: 'location_change_votes', filter: `room_id=eq.${roomId}` },
    { table: 'shortlist_votes', filter: `room_id=eq.${roomId}` },
    { table: 'shortlist_picks', filter: `room_id=eq.${roomId}` },
  ]
}

async function fetchRoomBundle(roomId: string) {
  return Promise.all([
    // 欄位得寫明：select('*') 會展開成全欄位，撞上 0015 的欄級 grant（center_* 只給 service role）
    supabase.from('rooms').select(ROOM_SELECT_COLUMNS).eq('id', roomId).single(),
    supabase.from('room_members').select('*, profiles(display_name)').eq('room_id', roomId),
    supabase.from('room_candidates').select(CANDIDATE_SELECT_COLUMNS).eq('room_id', roomId).order('restaurant_id'),
    supabase.from('draws').select('*').eq('room_id', roomId).order('version', { ascending: false }).limit(1).maybeSingle(),
    supabase.from('votes').select('*').eq('room_id', roomId),
    supabase.from('location_change_votes').select('*').eq('room_id', roomId),
    supabase.from('shortlist_votes').select('*').eq('room_id', roomId),
    supabase.from('shortlist_picks').select('*').eq('room_id', roomId),
  ])
}

async function runLockedMutation(
  lock: { current: boolean },
  networkError: string,
  send: () => Promise<string | null>,
  onSuccess: () => void,
): Promise<string | null> {
  if (lock.current) return null
  lock.current = true
  try {
    const msg = await send().catch(() => networkError)
    if (msg) return msg
    onSuccess()
    return null
  } finally {
    lock.current = false
  }
}

function useRoomRealtime(
  roomId: string,
  refetch: () => Promise<void>,
  setMyUserId: (uid: string) => void,
  setConnected: (connected: boolean) => void,
) {
  useEffect(() => {
    let live = true
    void getUid()
      .then(uid => { if (live) setMyUserId(uid ?? '') })
      .catch(() => { if (live) setMyUserId('') })
    const refetchQuietly = () => { void refetch().catch(() => undefined) }
    refetchQuietly()
    let coveredCommit: string | undefined
    const onChange = ({ commit_timestamp: commit }: { commit_timestamp?: string }) => {
      if (!live || (commit && commit === coveredCommit)) return
      coveredCommit = commit
      refetchQuietly()
    }
    let ch = supabase.channel(`room-${roomId}`)
    for (const t of roomRealtimeTables(roomId)) {
      ch = ch.on('postgres_changes', { event: '*', schema: 'public', table: t.table, filter: t.filter }, onChange)
    }
    ch.subscribe(status => {
      if (!live) return
      if (status === 'SUBSCRIBED') {
        setConnected(true)
        refetchQuietly()
      } else if (status === 'CHANNEL_ERROR' || status === 'TIMED_OUT' || status === 'CLOSED') {
        setConnected(false)
      }
    })
    return () => {
      live = false
      supabase.removeChannel(ch)
    }
  }, [roomId, refetch, setMyUserId, setConnected])
}

function useLobbyPolling(status: Room['status'] | undefined, refetch: () => Promise<void>) {
  useEffect(() => {
    if (status !== 'lobby') return
    let cancelled = false
    let timer: ReturnType<typeof setTimeout>
    const poll = async () => {
      await refetch().catch(() => undefined)
      if (!cancelled) timer = setTimeout(poll, LOBBY_POLL_MS)
    }
    timer = setTimeout(poll, LOBBY_POLL_MS)
    return () => {
      cancelled = true
      clearTimeout(timer)
    }
  }, [status, refetch])
}

function applyIfOk<T>(result: { data: T | null; error: unknown }, setter: (value: T) => void, fallback: T) {
  if (!result.error) setter(result.data ?? fallback)
}

export function useRoom(roomId: string) {
  const [room, setRoom] = useState<Room | null>(null)
  const [members, setMembers] = useState<MemberRow[]>([])
  const [candidates, setCandidates] = useState<CandidateRow[]>([])
  const [draw, setDraw] = useState<DrawRow | null>(null)
  const [votes, setVotes] = useState<VoteRow[]>([])
  const [locationVotes, setLocationVotes] = useState<LocationVoteRow[]>([])
  const [shortlistVotes, setShortlistVotes] = useState<ShortlistVoteRow[]>([])
  const [shortlistPicks, setShortlistPicks] = useState<ShortlistPickRow[]>([])
  const [myUserId, setMyUserId] = useState('')
  const [connected, setConnected] = useState(true)
  const [notFound, setNotFound] = useState(false)
  const [loadError, setLoadError] = useState(false)
  const refetchGen = useRef(0)
  const lastDone = useRef({ gen: 0, outcome: Promise.resolve() })
  const refetchWaiters = useRef<Array<(outcome: Promise<void>) => void>>([])
  const voteInFlight = useRef(false)
  const pickInFlight = useRef(false)

  const loadRoom = useCallback(async (gen: number): Promise<boolean> => {
    const [r, m, c, d, v, lv, sv, sp] = await fetchRoomBundle(roomId)
    if (gen !== refetchGen.current) return false
    const state = classifyRoomLoad(r.data, r.error)
    const siblingError = [m, c, d, v, lv, sv, sp].some(x => x.error)
    setNotFound(state === 'not-found')
    setLoadError(state === 'error' || siblingError)
    if (r.data) setRoom(r.data)
    else if (state === 'not-found') setRoom(null)
    applyIfOk(m, setMembers, [])
    applyIfOk(c, setCandidates, [])
    applyIfOk(d, setDraw, null)
    applyIfOk(v, setVotes, [])
    applyIfOk(lv, setLocationVotes, [])
    applyIfOk(sv, setShortlistVotes, [])
    applyIfOk(sp, setShortlistPicks, [])
    return true
  }, [roomId])

  const refetch = useCallback(async (): Promise<void> => {
    const gen = ++refetchGen.current
    let outcome = Promise.resolve()
    try {
      if (!await loadRoom(gen)) {
        if (lastDone.current.gen === refetchGen.current) return lastDone.current.outcome
        return new Promise<void>(resolve => { refetchWaiters.current.push(resolve) })
      }
    } catch (error) {
      if (gen !== refetchGen.current) throw error
      outcome = Promise.reject(error)
    }
    if (gen > lastDone.current.gen) lastDone.current = { gen, outcome }
    for (const settle of refetchWaiters.current.splice(0)) settle(outcome)
    return outcome
  }, [loadRoom])

  useRoomRealtime(roomId, refetch, setMyUserId, setConnected)
  useLobbyPolling(room?.status, refetch)

  function toggleVote(restaurantId: string, kind: 'up' | 'veto'): Promise<string | null> {
    const op = hasMyVote(votes, myUserId, restaurantId, kind) ? 'retract' : 'cast'
    const vote: VoteRow = { room_id: roomId, user_id: myUserId, restaurant_id: restaurantId, kind }
    return runLockedMutation(voteInFlight, '投票失敗：無法連線到伺服器',
      () => voteRoom(roomId, restaurantId, kind, op),
      () => setVotes(vs => applyVoteMirror(vs, vote, op)))
  }

  function togglePick(restaurantId: string): Promise<string | null> {
    if (!room) return Promise.resolve(null)
    const searchVersion = room.search_version
    const op = hasMyPick(shortlistPicks, myUserId, restaurantId) ? 'retract' : 'cast'
    const pick: ShortlistPickRow = { room_id: roomId, user_id: myUserId, restaurant_id: restaurantId }
    return runLockedMutation(pickInFlight, '圈選失敗：無法連線到伺服器',
      () => pickShortlist(roomId, restaurantId, op, searchVersion),
      () => setShortlistPicks(ps => applyPickMirror(ps, pick, op)))
  }

  const hasMyVoteForRestaurant = (rid: string, kind: VoteRow['kind']) =>
    hasMyVote(votes, myUserId, rid, kind)
  return {
    room, members, candidates, draw, locationVotes, shortlistVotes, shortlistPicks, myUserId, connected,
    notFound, loadError, refetch, toggleVote, togglePick, hasMyVote: hasMyVoteForRestaurant,
    ups: upCounts(votes), vetoesRemaining: VETO_QUOTA - myVetoCount(votes, myUserId),
    votesByMember: voteCountsByMember(votes),
  }
}
