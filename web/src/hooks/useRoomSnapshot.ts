import { useCallback, useReducer, useRef } from 'react'
import { classifyRoomLoad } from '../lib/roomLoad'
import { isRoomSnapshot, type RoomSnapshot } from '../lib/roomSnapshot'
import { applyPickMirror } from '../lib/shortlist'
import { supabase } from '../lib/supabase'
import type { Room, ShortlistPickRow, VoteRow } from '../lib/types'
import { applyVoteMirror } from '../lib/votes'

type SnapshotState = {
  snapshot: RoomSnapshot | null
  loadError: boolean
  notFound: boolean
}

type Change =
  | { type: 'loaded'; snapshot: RoomSnapshot | null }
  | { type: 'failed' }
  | { type: 'vote'; source: Room; vote: VoteRow; op: 'cast' | 'retract' }
  | { type: 'pick'; source: Room; pick: ShortlistPickRow; op: 'cast' | 'retract' }

function roomReducer(state: SnapshotState, change: Change): SnapshotState {
  if (change.type === 'loaded') {
    return { snapshot: change.snapshot, loadError: false, notFound: change.snapshot === null }
  }
  if (change.type === 'failed') return { ...state, loadError: true, notFound: false }
  const { snapshot } = state
  // 每次 RPC 都產生新的 room 物件。收到更新的快照後，舊 HTTP 回應不得再修改它，
  // 包含同輪取消初選後再進初選（search_version 不變）。
  if (!snapshot || snapshot.room !== change.source) return state
  if (change.type === 'vote') {
    const votes = applyVoteMirror(snapshot.votes, change.vote, change.op)
    return { ...state, snapshot: { ...snapshot, votes } }
  }
  const shortlistPicks = applyPickMirror(snapshot.shortlistPicks, change.pick, change.op)
  return { ...state, snapshot: { ...snapshot, shortlistPicks } }
}

export function useRoomSnapshot(roomId: string) {
  const [state, dispatch] = useReducer(roomReducer, { snapshot: null, loadError: false, notFound: false })
  const refetchGen = useRef(0)
  const lastDone = useRef({ gen: 0, outcome: Promise.resolve() })
  const refetchWaiters = useRef<Array<(outcome: Promise<void>) => void>>([])

  const loadRoom = useCallback(async (gen: number): Promise<boolean> => {
    // 半開連線也必須釋放背景佇列，讓最後一個事件有機會補抓。
    const { data, error } = await supabase.rpc('room_snapshot', { p_room_id: roomId })
      .abortSignal(AbortSignal.timeout(15_000))
    if (gen !== refetchGen.current) return false
    const outcome = classifyRoomLoad(data, error)
    if (outcome === 'not-found') {
      dispatch({ type: 'loaded', snapshot: null })
    } else if (outcome === 'error' || !isRoomSnapshot(data, roomId)) {
      throw error ?? new Error('Invalid room_snapshot response')
    } else {
      dispatch({ type: 'loaded', snapshot: data })
    }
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
      dispatch({ type: 'failed' })
      outcome = Promise.reject(error)
    }
    if (gen > lastDone.current.gen) lastDone.current = { gen, outcome }
    for (const settle of refetchWaiters.current.splice(0)) settle(outcome)
    return outcome
  }, [loadRoom])

  return { ...state, refetch, dispatch }
}
