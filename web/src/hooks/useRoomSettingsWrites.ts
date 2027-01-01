import { startTransition, useEffect, useOptimistic, useRef, useState, type RefObject } from 'react'
import { buildMealTimeISO } from '../lib/mealTime'
import { supabase } from '../lib/supabase'
import type { Room } from '../lib/types'

const MEAL_TIME_DEBOUNCE_MS = 400

type RoomSettingPatch = Partial<Pick<Room, 'exploration' | 'meal_time' | 'cuisine_filter' | 'accessibility_mode'>>
type ModePatch = Omit<RoomSettingPatch, 'meal_time'>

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

function useMealTimeDraft(room: Room | null, writes: RefObject<WriteQueueState>, refetch: () => Promise<void>) {
  // 自訂時間一按就開，寫入還在路上。較早的「馬上出發」回應不能將它關掉。
  const [choice, setEditingCustom] = useState<boolean | null>(null)
  const editingCustom = choice ?? Boolean(room?.meal_time)
  const [draftHH, setDraftHH] = useState('')
  const [draftMM, setDraftMM] = useState('')
  const durableMealTime = useRef<string | null>(room?.meal_time ?? null)
  const durableMealTimeGeneration = useRef(0)
  const [syncTick, setSyncTick] = useState(0)

  useEffect(() => {
    setEditingCustom(current => current === Boolean(room?.meal_time) ? null : current)
  }, [room?.meal_time])

  useEffect(() => {
    // 用餐時間還有寫入在路上：這是較早那次的回音，蓋掉草稿會把滾輪拉回舊時間。
    // 略過的快照也可能是另一個分頁改的，寫完重抓後由 syncTick 再對齊一次
    if (writes.current.mealTimeWrites > 0 || writes.current.pendingMealTime) return
    const { hh, mm } = splitMealTimeDraft(room?.meal_time ?? null)
    setDraftHH(hh)
    setDraftMM(mm)
  }, [room?.meal_time, writes, syncTick])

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
  }

  function syncAfter(saved: Promise<boolean>) {
    writes.current.mealTimeWrites++
    void saved.then(refetch).catch(() => undefined).then(() => {
      writes.current.mealTimeWrites--
      setSyncTick(tick => tick + 1)
    })
  }

  return {
    editingCustom, setEditingCustom, draftHH, setDraftHH, draftMM, setDraftMM,
    durableMealTime, showMealTime, recordMealTimeSuccess, syncAfter,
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
    mealTimeWrites: 0, // 送出到重抓完成之間的用餐時間寫入數
    failures: new Set<keyof RoomSettingPatch>(),
    valid: true,
    mealTimeGeneration: 0,
  }
}

type WriteQueueState = ReturnType<typeof initialWriteQueueState>

function takePendingMealTime(state: WriteQueueState) {
  clearTimeout(state.timer)
  state.timer = undefined
  const pending = state.pendingMealTime
  state.pendingMealTime = null
  return pending
}

function useModePreview(room: Room | null, refetch: () => Promise<void>) {
  const latest = useRef<Promise<boolean> | null>(null)
  // 只預覽房主的選項。搜尋仍以已確認的房間和寫入佇列為準。
  const [preview, showMode] = useOptimistic(room, (current, change: { source: Room; patch: ModePatch }) =>
    current?.status === 'lobby' && current.id === change.source.id &&
    current.search_version === change.source.search_version && current.host_id === change.source.host_id
      ? { ...current, ...change.patch } : current)

  function previewMode(patch: ModePatch, saved: Promise<boolean>) {
    if (!room) return
    latest.current = saved
    startTransition(async () => {
      showMode({ source: room, patch })
      await saved
      // 快速切換只在隊尾補抓，保留最新預覽到伺服器確認。
      if (latest.current === saved) await refetch().catch(() => undefined)
    })
  }
  return { preview, previewMode }
}

export function useRoomSettingsWrites(room: Room | null, { setActionError, refetch }: {
  setActionError: (message: string) => void
  refetch: () => Promise<void>
}) {
  const [roomSettingsBlocked, setRoomSettingsBlocked] = useState(false)
  const state = useRef(initialWriteQueueState())
  const mealDraft = useMealTimeDraft(room, state, refetch)
  const { preview, previewMode } = useModePreview(room, refetch)

  useEffect(() => () => {
    takePendingMealTime(state.current)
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
    const pending = takePendingMealTime(state.current)
    if (!pending) return state.current.chain
    const saved = enqueueRoomWrite(pending.generation, { meal_time: pending.iso }, '用餐時間更新失敗', () => {
      if (pending.generation === state.current.mealTimeGeneration) mealDraft.showMealTime(mealDraft.durableMealTime.current)
    })
    mealDraft.syncAfter(saved)
    return saved
  }

  function saveRoomSetting(patch: ModePatch, errorMessage: string) {
    void enqueuePendingMealTime()
    setActionError('')
    const saved = enqueueRoomWrite(++state.current.generation, patch, errorMessage)
    previewMode(patch, saved)
    return saved
  }

  async function flushRoomWrites() {
    enqueuePendingMealTime()
    await state.current.chain
    const s = state.current
    return s.valid && s.queued === 0 && s.pendingMealTime === null
  }

  function cancelPendingMealTime() {
    takePendingMealTime(state.current)
    updateGate()
  }

  function saveMealTime(iso: string | null) {
    setActionError('')
    if (iso === null) mealDraft.setEditingCustom(false)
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
    preview, saveRoomSetting, saveMealTime, updateMealTime, flushRoomWrites, roomSettingsBlocked,
    editingCustom: mealDraft.editingCustom, setEditingCustom: mealDraft.setEditingCustom,
    draftHH: mealDraft.draftHH, setDraftHH: mealDraft.setDraftHH, draftMM: mealDraft.draftMM, setDraftMM: mealDraft.setDraftMM,
  }
}
