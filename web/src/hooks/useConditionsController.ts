import { useEffect, useRef, useState, type Dispatch, type SetStateAction } from 'react'
import { supabase } from '../lib/supabase'
import type { MemberRow } from '../lib/types'

const SAVE_DEBOUNCE_MS = 400

async function persistMemberConditions(
  roomId: string,
  userId: string,
  value: MemberRow,
  dietary: string[],
): Promise<boolean> {
  try {
    const { error, count } = await supabase.from('room_members').update({
      budget_max: value.budget_max,
      cuisines: value.cuisines,
      dietary,
      max_distance_m: value.max_distance_m,
      transport: value.transport,
      rating_pref: value.rating_pref,
    }, { count: 'exact' }).eq('room_id', roomId).eq('user_id', userId)
    return !error && count !== 0
  } catch {
    return false
  }
}

export type ConditionsControllerProps = {
  me: MemberRow
  isHost: boolean
  searchVersion: number
  disabled: boolean
  onFlushAvailable?: (flush: (() => Promise<boolean>) | null) => void
  onAddCuisinesAvailable?: (add: ((cuisines: string[]) => boolean) | null) => void
}

function useConditionsWriter(
  me: MemberRow,
  setForm: Dispatch<SetStateAction<MemberRow>>,
  setSaveError: (msg: string) => void,
  setCustomError: (msg: string) => void,
) {
  const savedRef = useRef(me)
  const editGeneration = useRef(0)
  const durableGeneration = useRef(0)
  const failedGeneration = useRef(0)
  const writesValid = useRef(true)
  const pendingWrite = useRef<{ generation: number; value: MemberRow } | null>(null)
  const writeChain = useRef(Promise.resolve(true))
  const pushTimer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined)

  useEffect(() => () => {
    clearTimeout(pushTimer.current)
    pushTimer.current = undefined
  }, [])

  function enqueuePending() {
    const pending = pendingWrite.current
    if (!pending) return writeChain.current
    pendingWrite.current = null
    const operation = writeChain.current.then(async () => {
      const dietary = pending.value.dietary.filter(d => d === 'vegetarian')
      const ok = await persistMemberConditions(me.room_id, me.user_id, pending.value, dietary)
      if (!ok) {
        failedGeneration.current = Math.max(failedGeneration.current, pending.generation)
        writesValid.current = false
        if (pending.generation === editGeneration.current) setForm(savedRef.current)
        setSaveError('儲存失敗：聚餐可能已開始選餐，條件已凍結')
        return false
      }
      if (pending.generation > durableGeneration.current) {
        durableGeneration.current = pending.generation
        savedRef.current = { ...pending.value, dietary, ready: savedRef.current.ready }
      }
      if (pending.generation > failedGeneration.current) {
        writesValid.current = true
        setSaveError('')
      }
      return true
    })
    writeChain.current = operation
    return operation
  }

  async function flushPending() {
    clearTimeout(pushTimer.current)
    pushTimer.current = undefined
    enqueuePending()
    await writeChain.current
    return writesValid.current
  }

  function scheduleSave(next: MemberRow) {
    setCustomError('')
    const generation = ++editGeneration.current
    setForm(next)
    pendingWrite.current = { generation, value: next }
    clearTimeout(pushTimer.current)
    pushTimer.current = setTimeout(() => {
      pushTimer.current = undefined
      void enqueuePending()
    }, SAVE_DEBOUNCE_MS)
  }

  return { savedRef, writesValid, flushPending, scheduleSave }
}

export function useConditionsController({
  me, isHost, searchVersion, disabled, onFlushAvailable, onAddCuisinesAvailable,
}: ConditionsControllerProps) {
  const [form, setForm] = useState(me)
  const [saveError, setSaveError] = useState('')
  const [customError, setCustomError] = useState('')
  const [flushingForReady, setFlushingForReady] = useState(false)
  const latestMe = useRef(me)
  const currentVersion = useRef(searchVersion)
  const { savedRef, writesValid, flushPending, scheduleSave } =
    useConditionsWriter(me, setForm, setSaveError, setCustomError)
  const frozen = disabled || flushingForReady || (!isHost && form.ready)

  useEffect(() => {
    latestMe.current = me
    currentVersion.current = searchVersion
  })

  useEffect(() => {
    setForm(latestMe.current)
    savedRef.current = latestMe.current
  }, [me.room_id, me.user_id, savedRef])

  useEffect(() => {
    setForm(f => ({ ...f, ready: me.ready }))
    savedRef.current = { ...savedRef.current, ready: me.ready }
  }, [me.ready, searchVersion, savedRef])

  function save(patch: Partial<MemberRow>) {
    scheduleSave({ ...form, ...patch })
  }

  useEffect(() => {
    onFlushAvailable?.(flushPending)
    return () => onFlushAvailable?.(null)
  })

  useEffect(() => {
    onAddCuisinesAvailable?.(cuisines => {
      if (frozen) return false
      save({ cuisines: [...new Set([...form.cuisines, ...cuisines])] })
      return true
    })
    return () => onAddCuisinesAvailable?.(null)
  })

  async function toggleReady() {
    const next = !form.ready
    if (next) {
      setFlushingForReady(true)
      let flushed = false
      try { flushed = await flushPending() } finally { setFlushingForReady(false) }
      if (!flushed) return
    }
    if (currentVersion.current !== searchVersion) return
    setForm(f => ({ ...f, ready: next }))
    let saved = false
    try {
      const { data, error } = await supabase.rpc('set_member_ready', {
        p_room_id: me.room_id, p_ready: next, p_search_version: searchVersion,
      })
      saved = !error && data === true
    } catch { /* A lost response cannot acknowledge durable readiness. */ }
    if (currentVersion.current !== searchVersion) return
    if (!saved) {
      setForm(f => ({ ...f, ready: !next }))
      setSaveError('準備狀態更新失敗：請確認最新地點與聚餐狀態後再試')
    } else {
      savedRef.current = { ...savedRef.current, ready: next }
      if (writesValid.current) setSaveError('')
    }
  }

  return { form, frozen, saveError, customError, setCustomError, save, toggleReady }
}
