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

type RoomSnapshot = {
  room: Room
  members: MemberRow[]
  candidates: CandidateRow[]
  draw: DrawRow | null
  votes: VoteRow[]
  locationVotes: LocationVoteRow[]
  shortlistVotes: ShortlistVoteRow[]
  shortlistPicks: ShortlistPickRow[]
}

const emptySnapshot = {
  room: null, members: [], candidates: [], draw: null, votes: [],
  locationVotes: [], shortlistVotes: [], shortlistPicks: [],
}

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
    // 只合併背景事件。手動 refetch 仍能立即取代慢請求，動作按鈕要等最新一輪。
    let loading = false
    let dirty = false
    const refetchQuietly = () => {
      if (!live) return
      if (loading) {
        dirty = true
        return
      }
      loading = true
      void refetch().catch(() => undefined).finally(() => {
        loading = false
        if (dirty && live) {
          dirty = false
          refetchQuietly()
        }
      })
    }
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
    // 半開連線也必須釋放背景佇列，讓最後一個事件有機會補抓。
    const { data, error } = await supabase.rpc('room_snapshot', { p_room_id: roomId })
      .abortSignal(AbortSignal.timeout(15_000))
    if (gen !== refetchGen.current) return false
    const state = classifyRoomLoad(data, error)
    setNotFound(state === 'not-found')
    setLoadError(state === 'error')
    if (state === 'error') return true
    // PostgREST 的 jsonb 回傳型別只有 Json，欄位合約由 room_snapshot_test.sql 驗證。
    const snapshot = (data as RoomSnapshot | null) ?? emptySnapshot
    setRoom(snapshot.room)
    setMembers(snapshot.members)
    setCandidates(snapshot.candidates)
    setDraw(snapshot.draw)
    setVotes(snapshot.votes)
    setLocationVotes(snapshot.locationVotes)
    setShortlistVotes(snapshot.shortlistVotes)
    setShortlistPicks(snapshot.shortlistPicks)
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
