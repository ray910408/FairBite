import { useRef } from 'react'
import { pickShortlist, voteRoom } from '../lib/api'
import { applyPickMirror, hasMyPick } from '../lib/shortlist'
import type { ShortlistPickRow, VoteRow } from '../lib/types'
import { VETO_QUOTA, applyVoteMirror, hasMyVote, myVetoCount, upCounts, voteCountsByMember } from '../lib/votes'
import { useRoomRealtime } from './useRoomRealtime'
import { useRoomSnapshot, type PickIntent, type VoteIntent } from './useRoomSnapshot'

const emptySnapshot = {
  room: null, members: [], candidates: [], draw: null, votes: [],
  locationVotes: [], shortlistVotes: [], shortlistPicks: [],
}

export function useRoom(roomId: string) {
  const { snapshot, pendingPicks, pendingVotes, notFound, loadError, refetch, dispatch,
    settledGeneration, unchangedSince } = useRoomSnapshot(roomId)
  const { room, members, candidates, draw, votes: savedVotes, locationVotes, shortlistVotes, shortlistPicks: savedPicks } = snapshot ?? emptySnapshot
  const shortlistPicks = pendingPicks.reduce<ShortlistPickRow[]>((rows, p) => applyPickMirror(rows, p.pick, p.op), savedPicks)
  const votes = pendingVotes.reduce<VoteRow[]>((rows, v) => applyVoteMirror(rows, v.vote, v.op), savedVotes)
  const { myUserId, connected } = useRoomRealtime(roomId, room?.status, refetch)
  const votesInFlight = useRef(new Set<string>())
  const picksInFlight = useRef(new Set<string>())

  function reconcile() {
    return refetch().catch(() => undefined)
  }

  // 先顯示再送出，失敗撤回預覽。同店連點會依預覽算出相反操作，每店只允許一筆進行中。
  async function toggleVote(restaurantId: string, kind: 'up' | 'veto'): Promise<string | null> {
    if (!room || votesInFlight.current.has(restaurantId)) return null
    const op = hasMyVote(votes, myUserId, restaurantId, kind) ? 'retract' : 'cast'
    const vote: VoteRow = { room_id: roomId, user_id: myUserId, restaurant_id: restaurantId, kind }
    const intent: VoteIntent = { source: room, vote, op }
    const generation = settledGeneration()
    votesInFlight.current.add(restaurantId)
    dispatch({ type: 'voting', intent })
    try {
      const msg = await voteRoom(roomId, { restaurantId, kind, op, version: room.search_version })
        .catch(() => '投票失敗：無法連線到伺服器')
      const conflict = msg && typeof msg === 'object' ? msg.conflict : null
      if (conflict || (!msg && (!connected || !unchangedSince(generation)))) await reconcile()
      dispatch({ type: 'voted', intent, ok: !msg })
      return typeof msg === 'string' ? msg : conflict
    } finally {
      votesInFlight.current.delete(restaurantId)
    }
  }

  async function togglePick(restaurantId: string): Promise<string | null> {
    if (!room || room.status !== 'shortlisting' || picksInFlight.current.has(restaurantId)) return null
    const searchVersion = room.search_version
    const op = hasMyPick(shortlistPicks, myUserId, restaurantId) ? 'retract' : 'cast'
    const pick: ShortlistPickRow = { room_id: roomId, user_id: myUserId, restaurant_id: restaurantId }
    const intent: PickIntent = { source: room, pick, op }
    const generation = settledGeneration()
    picksInFlight.current.add(restaurantId)
    dispatch({ type: 'picking', intent })
    try {
      const msg = await pickShortlist(roomId, restaurantId, op, searchVersion)
        .catch(() => '圈選失敗：無法連線到伺服器')
      const conflict = msg && typeof msg === 'object' ? msg.conflict : null
      if (conflict || (!msg && (!connected || !unchangedSince(generation)))) await reconcile()
      dispatch({ type: 'picked', intent, ok: !msg })
      return typeof msg === 'string' ? msg : conflict
    } finally {
      picksInFlight.current.delete(restaurantId)
    }
  }

  const hasMyVoteForRestaurant = (rid: string, kind: VoteRow['kind']) =>
    hasMyVote(votes, myUserId, rid, kind)
  return {
    room, members, candidates, draw, locationVotes, shortlistVotes, shortlistPicks, myUserId, connected,
    pendingPickIds: new Set(pendingPicks.map(p => p.pick.restaurant_id)),
    pendingVoteIds: new Set(pendingVotes.map(v => v.vote.restaurant_id)),
    notFound, loadError, refetch, toggleVote, togglePick, hasMyVote: hasMyVoteForRestaurant,
    ups: upCounts(votes), vetoesRemaining: VETO_QUOTA - myVetoCount(votes, myUserId),
    votesByMember: voteCountsByMember(votes),
  }
}
