import { useEffect, useRef, useState, type RefObject } from 'react'
import { searchRoom } from '../lib/api'
import type { Room } from '../lib/types'

const SEARCH_SLOW_STATUS_MS = 3000

export type RoomSearch = ReturnType<typeof useRoomSearch>

// 房主「開始搜尋餐廳」的請求生命週期：送出前先把條件與房間層設定寫完（任一沒落庫就不送）、
// 同一瞬間的連點只送一次、超過 3 秒亮「搜尋仍在進行」、離開頁面就作廢並 abort。
// ref 管互斥（同步）、state 管 loading 畫面（非同步）——分工見 e2e 快速連點斷言。
// 搜尋結果的錯誤與警告接到頁首橫幅（setActionError／setActionWarning）
export function useRoomSearch(room: Room | null, { conditionsFlush, flushRoomWrites, guestsReady, refetch,
  setActionError, setActionWarning }: {
  refetch: () => Promise<void>
  conditionsFlush: RefObject<() => Promise<boolean>>
  flushRoomWrites: () => Promise<boolean>
  // 頁面每次 render 寫入的最新值：送出前、以及等寫入落庫之後各看一次（等待期間可能有人取消準備）
  guestsReady: RefObject<boolean>
  setActionError: (message: string) => void
  setActionWarning: (message: string) => void
}) {
  const [searching, setSearching] = useState(false)
  const [searchSlow, setSearchSlow] = useState(false)
  const searchInFlight = useRef(false)
  const searchSlowTimer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined)
  const searchMounted = useRef(true)
  const searchGeneration = useRef(0)
  const searchAbort = useRef<AbortController | undefined>(undefined)

  useEffect(() => {
    const mounted = searchMounted
    const generation = searchGeneration
    const abort = searchAbort
    const inFlight = searchInFlight
    const slowTimer = searchSlowTimer
    mounted.current = true
    return () => {
      mounted.current = false
      generation.current++
      abort.current?.abort()
      abort.current = undefined
      inFlight.current = false
      const timer = slowTimer.current
      slowTimer.current = undefined
      if (timer !== undefined) clearTimeout(timer)
    }
  }, [])

  function armSlowTimer(isCurrent: () => boolean) {
    if (!isCurrent()) return
    const slowTimer = setTimeout(() => {
      if (searchSlowTimer.current === slowTimer && isCurrent()) setSearchSlow(true)
    }, SEARCH_SLOW_STATUS_MS)
    searchSlowTimer.current = slowTimer
  }

  function finishSearch(controller: AbortController, currentRequest: boolean) {
    if (searchAbort.current === controller) {
      searchAbort.current = undefined
      searchInFlight.current = false
    }
    if (!currentRequest) return
    const timer = searchSlowTimer.current
    searchSlowTimer.current = undefined
    if (timer !== undefined) {
      clearTimeout(timer)
      setSearchSlow(false)
    }
    setSearching(false)
  }

  async function onSearch() {
    if (!room || searchInFlight.current || !guestsReady.current) return
    const roomId = room.id
    searchInFlight.current = true
    const generation = ++searchGeneration.current
    const controller = new AbortController()
    searchAbort.current = controller
    const isCurrent = () => searchMounted.current &&
      searchGeneration.current === generation && !controller.signal.aborted
    setSearching(true)
    setActionError('')
    try {
      const [conditionsOK, roomSettingsOK] = await Promise.all([
        conditionsFlush.current(),
        flushRoomWrites(),
      ])
      if (!isCurrent() || !conditionsOK || !roomSettingsOK || !guestsReady.current) return
      const outcome = await searchRoom(roomId, {
        version: room.search_version,
        signal: controller.signal,
        onRequestStart: () => armSlowTimer(isCurrent),
      })
      if (!isCurrent()) return
      setActionError(outcome.error ?? '')
      setActionWarning(outcome.warning ?? '')
      if (outcome.conflict) await refetch().catch(() => undefined)
    } catch {
      if (isCurrent()) setActionError('搜尋失敗：無法連線到伺服器')
    } finally {
      finishSearch(controller, isCurrent())
    }
  }

  return { searching, searchSlow, onSearch }
}
