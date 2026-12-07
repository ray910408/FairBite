import { useEffect, useRef, useState } from 'react'
import { buildMealTimeISO } from '../lib/mealTime'
import { supabase } from '../lib/supabase'
import type { Room } from '../lib/types'

const MEAL_TIME_DEBOUNCE_MS = 400

type RoomSettingPatch = Partial<Pick<Room, 'exploration' | 'meal_time' | 'cuisine_filter' | 'accessibility_mode'>>

type WriteOutcome = {
  ok: boolean
  generation: number
  patch: RoomSettingPatch
  errorMessage: string
  onLatestFailure?: () => void
}

export type RoomSettingsWrites = ReturnType<typeof useRoomSettingsWrites>

function splitMealTimeDraft(iso: string | null): { hh: string; mm: string } {
  if (!iso) return { hh: '', mm: '' }
  const d = new Date(iso)
  return {
    hh: String(d.getHours()).padStart(2, '0'),
    mm: String(d.getMinutes()).padStart(2, '0'),
  }
}

async function writeRoomPatch(roomId: string, patch: RoomSettingPatch): Promise<boolean> {
  try {
    const { error, count } = await supabase.from('rooms').update(patch, { count: 'exact' }).eq('id', roomId)
    return !error && count !== 0
  } catch {
    return false
  }
}

function useMealTimeDraft(room: Room | null) {
  const [editingCustom, setEditingCustom] = useState(false)
  const [draftHH, setDraftHH] = useState('')
  const [draftMM, setDraftMM] = useState('')
  const durableMealTime = useRef<string | null>(room?.meal_time ?? null)
  const durableMealTimeGeneration = useRef(0)

  useEffect(() => {
    const { hh, mm } = splitMealTimeDraft(room?.meal_time ?? null)
    setDraftHH(hh)
    setDraftMM(mm)
  }, [room?.meal_time])

  useEffect(() => {
    durableMealTime.current = room?.meal_time ?? null
  }, [room?.id, room?.meal_time])

  function showMealTime(iso: string | null) {
    const { hh, mm } = splitMealTimeDraft(iso)
    setEditingCustom(iso !== null)
    setDraftHH(hh)
    setDraftMM(mm)
  }

  function recordMealTimeSuccess(generation: number, iso: string | null) {
    if (generation <= durableMealTimeGeneration.current) return
    durableMealTimeGeneration.current = generation
    durableMealTime.current = iso
    if (iso === null) showMealTime(null)
  }

  return {
    editingCustom, setEditingCustom, draftHH, setDraftHH, draftMM, setDraftMM,
    durableMealTime, showMealTime, recordMealTimeSuccess,
  }
}

function recordWriteFailureState(
  failures: Set<keyof RoomSettingPatch>,
  patch: RoomSettingPatch,
  ok: boolean,
): boolean {
  const fields = Object.keys(patch) as Array<keyof RoomSettingPatch>
  if (!ok) {
    for (const field of fields) failures.add(field)
    return false
  }
  for (const field of fields) failures.delete(field)
  return failures.size === 0
}

function initialWriteQueueState() {
  return {
    timer: undefined as ReturnType<typeof setTimeout> | undefined,
    pendingMealTime: null as { generation: number; iso: string | null } | null,
    chain: Promise.resolve(),
    generation: 0,
    queued: 0,
    failures: new Set<keyof RoomSettingPatch>(),
    valid: true,
    mealTimeGeneration: 0,
  }
}

export function useRoomSettingsWrites(room: Room | null, { setActionError }: {
  setActionError: (message: string) => void
}) {
  const [roomSettingsBlocked, setRoomSettingsBlocked] = useState(false)
  const mealDraft = useMealTimeDraft(room)
  const state = useRef(initialWriteQueueState())

  useEffect(() => () => {
    clearTimeout(state.current.timer)
    state.current.timer = undefined
  }, [])

  function updateGate() {
    const s = state.current
    setRoomSettingsBlocked(s.queued > 0 || s.pendingMealTime !== null || !s.valid)
  }

  function applyWriteOutcome({ ok, generation, patch, errorMessage, onLatestFailure }: WriteOutcome) {
    const valid = recordWriteFailureState(state.current.failures, patch, ok)
    state.current.valid = valid
    if (!ok) {
      onLatestFailure?.()
      setActionError(errorMessage)
      return
    }
    if ('meal_time' in patch) mealDraft.recordMealTimeSuccess(generation, patch.meal_time ?? null)
    if (valid) setActionError('')
  }

  function enqueueRoomWrite(generation: number, patch: RoomSettingPatch, errorMessage: string, onLatestFailure?: () => void) {
    const roomId = room?.id
    if (!roomId) return Promise.resolve(false)
    state.current.queued++
    updateGate()
    const settled = state.current.chain.then(async () => {
      const ok = await writeRoomPatch(roomId, patch)
      applyWriteOutcome({ ok, generation, patch, errorMessage, onLatestFailure })
      return ok
    }).finally(() => {
      state.current.queued--
      updateGate()
    })
    state.current.chain = settled.then(() => undefined)
    return settled
  }

  function enqueuePendingMealTime() {
    clearTimeout(state.current.timer)
    state.current.timer = undefined
    const pending = state.current.pendingMealTime
    if (!pending) return state.current.chain
    state.current.pendingMealTime = null
    return enqueueRoomWrite(pending.generation, { meal_time: pending.iso }, '用餐時間更新失敗', () => {
      if (pending.generation === state.current.mealTimeGeneration) mealDraft.showMealTime(mealDraft.durableMealTime.current)
    })
  }

  function saveRoomSetting(patch: Partial<Pick<Room, 'exploration' | 'cuisine_filter' | 'accessibility_mode'>>, errorMessage: string) {
    void enqueuePendingMealTime()
    setActionError('')
    return enqueueRoomWrite(++state.current.generation, patch, errorMessage)
  }

  async function flushRoomWrites() {
    enqueuePendingMealTime()
    await state.current.chain
    const s = state.current
    return s.valid && s.queued === 0 && s.pendingMealTime === null
  }

  function cancelPendingMealTime() {
    clearTimeout(state.current.timer)
    state.current.timer = undefined
    state.current.pendingMealTime = null
    updateGate()
  }

  function saveMealTime(iso: string | null) {
    setActionError('')
    cancelPendingMealTime()
    const generation = ++state.current.generation
    state.current.mealTimeGeneration = generation
    state.current.pendingMealTime = { generation, iso }
    updateGate()
    state.current.timer = setTimeout(() => { void enqueuePendingMealTime() }, MEAL_TIME_DEBOUNCE_MS)
  }

  function updateMealTime(hhmm: string) {
    setActionError('')
    const r = buildMealTimeISO(hhmm)
    if ('error' in r) setActionError(r.error)
    else saveMealTime(r.iso)
  }

  return {
    saveRoomSetting, saveMealTime, updateMealTime, cancelPendingMealTime, flushRoomWrites, roomSettingsBlocked,
    editingCustom: mealDraft.editingCustom, setEditingCustom: mealDraft.setEditingCustom,
    draftHH: mealDraft.draftHH, setDraftHH: mealDraft.setDraftHH, draftMM: mealDraft.draftMM, setDraftMM: mealDraft.setDraftMM,
  }
}
