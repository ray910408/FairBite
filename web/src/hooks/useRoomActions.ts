import { useRef, useState, type MouseEvent, type RefObject } from 'react'
import {
  cancelShortlist, chooseLocation, confirmDraw, drawRoom, editConditions, redrawRoom, startVoting, voteLocation,
  voteShortlist,
} from '../lib/api'
import { saveLastDeparture, saveRoomDeparture, type DeparturePoint } from '../lib/departure'
import type { DrawRow, Room } from '../lib/types'
import type { ConfirmAsk } from './useConfirmDialog'

export type RoomActions = ReturnType<typeof useRoomActions>

// 房間頁送往伺服器的動作：投票／圈選（規則在 useRoom），以及開始投票、初選表決／取消、修改條件、
// 改地點表決／選地點、抽選／重轉／確認。每組動作各一把連點鎖與 busy 狀態，錯誤一律接到頁首橫幅。
// ref 管互斥（同步）、state 管 loading 畫面（非同步）——分工見 e2e 快速連點斷言
export function useRoomActions(room: Room | null, { currentDraw, myUserId, refetch, toggleVote, togglePick,
  conditionsFlush, flushRoomWrites, setActionError, askConfirm }: {
  currentDraw: DrawRow | null
  myUserId: string
  refetch: () => Promise<void>
  toggleVote: (restaurantId: string, kind: 'up' | 'veto') => Promise<string | null>
  togglePick: (restaurantId: string) => Promise<string | null>
  conditionsFlush: RefObject<() => Promise<boolean>>
  flushRoomWrites: () => Promise<boolean>
  setActionError: (message: string) => void
  askConfirm: (e: MouseEvent<HTMLElement>, ask: ConfirmAsk) => void
}) {
  const [startingVoting, setStartingVoting] = useState(false)
  const [editingConditions, setEditingConditions] = useState(false)
  const [pendingAction, setPendingAction] = useState<'draw' | 'confirm' | 'redraw' | null>(null)
  const [relocationBusy, setRelocationBusy] = useState(false)
  // 初選表決／取消初選共用（兩者不會同時出現：表決只在 candidates、取消只在 shortlisting）
  const [shortlistBusy, setShortlistBusy] = useState(false)
  const startVotingInFlight = useRef(false)
  const editConditionsInFlight = useRef(false)
  const pendingActionInFlight = useRef(false)
  const shortlistInFlight = useRef(false)
  const relocationInFlight = useRef(false)

  // 投票規則（op 判定/連點鎖/本地鏡射）都在 useRoom；這裡只負責把錯誤接到畫面
  async function onToggleVote(restaurantId: string, kind: 'up' | 'veto') {
    setActionError('')
    const msg = await toggleVote(restaurantId, kind)
    if (msg) setActionError(msg) // D4：伺服器訊息直達（額度用盡/不在投票階段都有明確下一步）
  }

  // 圈選規則（op 判定/連點鎖/本地鏡射）同投票都在 useRoom
  async function onTogglePick(restaurantId: string) {
    setActionError('')
    const msg = await togglePick(restaurantId)
    if (msg) setActionError(msg)
  }

  // 房間動作的共用流程。ref 鎖保證同一瞬間的連點只送一次（busy state 只管畫面：要等重繪才生效，
  // aria-busy 也擋不住點擊）。send 回傳伺服器訊息、成功回 null；前置步驟沒過、沒送出就回 false
  // （不顯示錯誤、不 refetch）。成功後等 refetch 完成才解鎖：否則 Realtime 到之前按鈕又能按，第二下回 409
  async function runAction(inFlight: { current: boolean }, setBusy: (busy: boolean) => void, label: string,
    send: () => Promise<string | null | false>) {
    if (inFlight.current) return
    inFlight.current = true
    setBusy(true)
    setActionError('')
    try {
      // try/await 而非 send().catch：send 同步拋錯（例如 room! 為 null）也要接到
      let msg: string | null | false
      try {
        msg = await send()
      } catch {
        msg = `${label}失敗：無法連線到伺服器`
      }
      if (msg === false) return
      if (msg) {
        setActionError(msg)
        return
      }
      // 動作已經成功：重新載入失敗不能說成「無法連線」
      try {
        await refetch()
      } catch {
        setActionError(`${label}成功，但重新載入失敗，請重新整理頁面`)
      }
    } finally {
      inFlight.current = false
      setBusy(false)
    }
  }

  // candidates 與 shortlisting 共用：初選未圈滿時伺服器回 409 原文
  function onStartVoting() {
    return runAction(startVotingInFlight, setStartingVoting, '開始投票', () => startVoting(room!.id))
  }

  function onShortlistVote(want: boolean) {
    return runAction(shortlistInFlight, setShortlistBusy, '初選表決',
      () => voteShortlist(room!.id, want, room!.search_version))
  }

  function askCancelShortlist(e: MouseEvent<HTMLElement>) {
    if (shortlistInFlight.current) return
    askConfirm(e, { title: '取消初選？', body: '取消初選會清除所有人的圈選，回到候選出爐。',
      confirmLabel: '清除圈選', onConfirm: onCancelShortlist })
  }

  function onCancelShortlist() {
    return runAction(shortlistInFlight, setShortlistBusy, '取消初選', () => cancelShortlist(room!.id))
  }

  function askEditConditions(e: MouseEvent<HTMLElement>) {
    if (editConditionsInFlight.current) return
    askConfirm(e, { title: '修改條件？', body: '修改條件會清除目前候選，並請所有成員重新準備。',
      confirmLabel: '清除候選並修改', onConfirm: onEditConditions })
  }

  function onEditConditions() {
    return runAction(editConditionsInFlight, setEditingConditions, '修改條件', () => editConditions(room!.id))
  }

  function onLocationVote(want: boolean) {
    return runAction(relocationInFlight, setRelocationBusy, '改地點表決',
      () => voteLocation(room!.id, want, room!.search_version))
  }

  function onChooseLocation(point: DeparturePoint) {
    return runAction(relocationInFlight, setRelocationBusy, '更新地點', async () => {
      // Relocating uses frozen conditions; its ConditionsForm is already unmounted.
      const [conditionsOK, roomSettingsOK] = await Promise.all([
        room!.status === 'lobby' ? conditionsFlush.current() : true,
        flushRoomWrites(),
      ])
      if (!conditionsOK || !roomSettingsOK) return false
      const msg = await chooseLocation(room!.id, point.lat, point.lng, room!.search_version)
      if (!msg) {
        saveRoomDeparture(room!.id, point)
        // 下次發起聚餐沿用（HomePage）：出發點現在都是進房後才選
        saveLastDeparture(myUserId, point)
      }
      return msg
    })
  }

  // 抽選與抽中待確認的兩個房主動作共用一把鎖
  function onDraw() {
    return runAction(pendingActionInFlight, busy => setPendingAction(busy ? 'draw' : null), '抽選',
      () => drawRoom(room!.id))
  }

  function onRedraw() {
    return runAction(pendingActionInFlight, busy => setPendingAction(busy ? 'redraw' : null), '重轉',
      () => redrawRoom(room!.id, currentDraw!.version))
  }

  function onConfirmDraw() {
    return runAction(pendingActionInFlight, busy => setPendingAction(busy ? 'confirm' : null), '確認',
      () => confirmDraw(room!.id, currentDraw!.version))
  }

  return {
    startingVoting, editingConditions, pendingAction, relocationBusy, shortlistBusy,
    onToggleVote, onTogglePick, onStartVoting, onShortlistVote, askCancelShortlist, askEditConditions,
    onLocationVote, onChooseLocation, onDraw, onRedraw, onConfirmDraw,
  }
}
