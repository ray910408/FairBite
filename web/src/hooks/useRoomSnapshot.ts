import { useCallback, useReducer, useRef } from 'react'
import { classifyRoomLoad } from '../lib/roomLoad'
import { isRoomSnapshot, type RoomSnapshot } from '../lib/roomSnapshot'
import { applyPickMirror } from '../lib/shortlist'
import { supabase } from '../lib/supabase'
import type { Room, ShortlistPickRow, VoteRow } from '../lib/types'
import { applyVoteMirror } from '../lib/votes'

type SnapshotState = {
  snapshot: RoomSnapshot | null
  pendingPicks: PickIntent[]
  loadError: boolean
  notFound: boolean
}

export type PickIntent = { source: Room; pick: ShortlistPickRow; op: 'cast' | 'retract' }

type Change =
  | { type: 'loaded'; snapshot: RoomSnapshot | null }
  | { type: 'failed' }
  | { type: 'vote'; source: Room; vote: VoteRow; op: 'cast' | 'retract' }
  | { type: 'picking'; intent: PickIntent }
  | { type: 'picked'; intent: PickIntent; ok: boolean }

function loadSnapshot(state: SnapshotState, snapshot: RoomSnapshot | null): SnapshotState {
  const next = snapshot?.room
  const prev = state.snapshot?.room
  // 取消後重開初選可能沿用 search_version，離開階段就丟棄舊的預覽。
  const sameRound = next?.status === 'shortlisting' && prev?.status === 'shortlisting' &&
    next.id === prev.id && next.search_version === prev.search_version
  return { snapshot, pendingPicks: sameRound ? state.pendingPicks : [],
    loadError: false, notFound: snapshot === null }
}

function roomReducer(state: SnapshotState, change: Change): SnapshotState {
  if (change.type === 'loaded') return loadSnapshot(state, change.snapshot)
  if (change.type === 'failed') return { ...state, loadError: true, notFound: false }
  const { snapshot } = state
  if (change.type === 'picking') {
    return snapshot?.room === change.intent.source
      ? { ...state, pendingPicks: [...state.pendingPicks, change.intent] } : state
  }
  if (change.type === 'picked') {
    if (!snapshot || !state.pendingPicks.includes(change.intent)) return state
    const pendingPicks = state.pendingPicks.filter(p => p !== change.intent)
    const { source, pick, op } = change.intent
    if (!change.ok || snapshot.room !== source) return { ...state, pendingPicks }
    const shortlistPicks = applyPickMirror(snapshot.shortlistPicks, pick, op)
    return { ...state, pendingPicks, snapshot: { ...snapshot, shortlistPicks } }
  }
  // 每次 RPC 都產生新的 room 物件。收到更新的快照後，舊 HTTP 回應不得再修改它，
  // 包含同輪取消初選後再進初選（search_version 不變）。
  if (!snapshot || snapshot.room !== change.source) return state
  const votes = applyVoteMirror(snapshot.votes, change.vote, change.op)
  return { ...state, snapshot: { ...snapshot, votes } }
}

export function useRoomSnapshot(roomId: string) {
  const [state, dispatch] = useReducer(roomReducer, { snapshot: null, pendingPicks: [], loadError: false, notFound: false })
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

  // 寫入期間若有舊讀取可能覆蓋結果，要等提交後取回的快照再移除預覽。
  const settledGeneration = () => lastDone.current.gen
  const unchangedSince = (gen: number) => refetchGen.current === gen
  return { ...state, refetch, dispatch, settledGeneration, unchangedSince }
}
