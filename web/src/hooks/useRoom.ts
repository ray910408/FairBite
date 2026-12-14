import { useRef } from 'react'
import { pickShortlist, voteRoom, type CommandResult } from '../lib/api'
import { hasMyPick } from '../lib/shortlist'
import type { ShortlistPickRow, VoteRow } from '../lib/types'
import { VETO_QUOTA, hasMyVote, myVetoCount, upCounts, voteCountsByMember } from '../lib/votes'
import { useRoomRealtime } from './useRoomRealtime'
import { useRoomSnapshot } from './useRoomSnapshot'

const emptySnapshot = {
  room: null, members: [], candidates: [], draw: null, votes: [],
  locationVotes: [], shortlistVotes: [], shortlistPicks: [],
}

export function useRoom(roomId: string) {
  const { snapshot, notFound, loadError, refetch, dispatch } = useRoomSnapshot(roomId)
  const { room, members, candidates, draw, votes, locationVotes, shortlistVotes, shortlistPicks } = snapshot ?? emptySnapshot
  const { myUserId, connected } = useRoomRealtime(roomId, room?.status, refetch)
  const voteInFlight = useRef(false)
  const pickInFlight = useRef(false)

  function reconcile() {
    return refetch().catch(() => undefined)
  }

  async function runLockedMutation(
    lock: { current: boolean },
    networkError: string,
    send: () => Promise<CommandResult>,
    onSuccess: () => void,
  ): Promise<string | null> {
    if (lock.current) return null
    lock.current = true
    try {
      const msg = await send().catch(() => networkError)
      if (msg && typeof msg === 'object') {
        await reconcile()
        return msg.conflict
      }
      if (msg) return msg
      onSuccess()
      if (!connected) await reconcile()
      return null
    } finally {
      lock.current = false
    }
  }

  function toggleVote(restaurantId: string, kind: 'up' | 'veto'): Promise<string | null> {
    if (!room) return Promise.resolve(null)
    const op = hasMyVote(votes, myUserId, restaurantId, kind) ? 'retract' : 'cast'
    const vote: VoteRow = { room_id: roomId, user_id: myUserId, restaurant_id: restaurantId, kind }
    return runLockedMutation(voteInFlight, '投票失敗：無法連線到伺服器',
      () => voteRoom(roomId, { restaurantId, kind, op, version: room.search_version }),
      () => dispatch({ type: 'vote', source: room, vote, op }))
  }

  function togglePick(restaurantId: string): Promise<string | null> {
    if (!room) return Promise.resolve(null)
    const searchVersion = room.search_version
    const op = hasMyPick(shortlistPicks, myUserId, restaurantId) ? 'retract' : 'cast'
    const pick: ShortlistPickRow = { room_id: roomId, user_id: myUserId, restaurant_id: restaurantId }
    return runLockedMutation(pickInFlight, '圈選失敗：無法連線到伺服器',
      () => pickShortlist(roomId, restaurantId, op, searchVersion),
      () => dispatch({ type: 'pick', source: room, pick, op }))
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
