import { useRef, useState, type MouseEvent, type RefObject } from 'react'
import {
  type CommandResult, cancelShortlist, chooseLocation, confirmDraw, drawRoom, editConditions, redrawRoom, startVoting, voteLocation,
  voteShortlist,
} from '../lib/api'
import { saveLastDeparture, saveRoomDeparture, type DeparturePoint } from '../lib/departure'
import type { DrawRow, Room } from '../lib/types'
import type { ConfirmAsk } from './useConfirmDialog'

export type RoomActions = ReturnType<typeof useRoomActions>

type UseRoomActionsDeps = {
  currentDraw: DrawRow | null
  myUserId: string
  refetch: () => Promise<void>
  toggleVote: (restaurantId: string, kind: 'up' | 'veto') => Promise<string | null>
  togglePick: (restaurantId: string) => Promise<string | null>
  conditionsFlush: RefObject<() => Promise<boolean>>
  flushRoomWrites: () => Promise<boolean>
  setActionError: (message: string) => void
  askConfirm: (e: MouseEvent<HTMLElement>, ask: ConfirmAsk) => void
}

async function executeRoomAction(
  inFlight: { current: boolean },
  setBusy: (busy: boolean) => void,
  label: string,
  opts: {
    send: () => Promise<CommandResult | false>
    refetch: () => Promise<void>
    setActionError: (message: string) => void
  },
) {
  if (inFlight.current) return
  inFlight.current = true
  setBusy(true)
  opts.setActionError('')
  try {
    let msg: CommandResult | false
    try {
      msg = await opts.send()
    } catch {
      msg = `${label}失敗：無法連線到伺服器`
    }
    if (msg === false) return
    if (msg) {
      if (typeof msg === 'string') {
        opts.setActionError(msg)
      } else {
        opts.setActionError(msg.conflict)
        await opts.refetch().catch(() => undefined) // 快照錯誤另由 loadError 顯示
      }
      return
    }
    try {
      await opts.refetch()
    } catch {
      opts.setActionError(`${label}成功，但重新載入失敗，請重新整理頁面`)
    }
  } finally {
    inFlight.current = false
    setBusy(false)
  }
}

export function useRoomActions(room: Room | null, deps: UseRoomActionsDeps) {
  const { currentDraw, myUserId, refetch, toggleVote, togglePick,
    conditionsFlush, flushRoomWrites, setActionError, askConfirm } = deps
  const [startingVoting, setStartingVoting] = useState(false)
  const [editingConditions, setEditingConditions] = useState(false)
  const [pendingAction, setPendingAction] = useState<'draw' | 'confirm' | 'redraw' | null>(null)
  const [relocationBusy, setRelocationBusy] = useState(false)
  const [shortlistBusy, setShortlistBusy] = useState(false)
  const startVotingInFlight = useRef(false)
  const editConditionsInFlight = useRef(false)
  const pendingActionInFlight = useRef(false)
  const shortlistInFlight = useRef(false)
  const relocationInFlight = useRef(false)

  const runAction = (
    inFlight: { current: boolean },
    setBusy: (busy: boolean) => void,
    label: string,
    send: () => Promise<CommandResult | false>,
  ) => executeRoomAction(inFlight, setBusy, label, { send, refetch, setActionError })

  const withRoom = (fn: (activeRoom: Room) => Promise<CommandResult | false>) => () => {
    if (!room) throw new Error('missing room')
    return fn(room)
  }

  async function onToggleVote(restaurantId: string, kind: 'up' | 'veto') {
    setActionError('')
    const msg = await toggleVote(restaurantId, kind)
    if (msg) setActionError(msg)
  }

  async function onTogglePick(restaurantId: string) {
    setActionError('')
    const msg = await togglePick(restaurantId)
    if (msg) setActionError(msg)
  }

  const onStartVoting = () =>
    runAction(startVotingInFlight, setStartingVoting, '開始投票', withRoom(r => startVoting(r.id, r.search_version)))

  const onShortlistVote = (want: boolean) =>
    runAction(shortlistInFlight, setShortlistBusy, '初選表決',
      withRoom(r => voteShortlist(r.id, want, r.search_version)))

  const onCancelShortlist = () =>
    runAction(shortlistInFlight, setShortlistBusy, '取消初選', withRoom(r => cancelShortlist(r.id, r.search_version)))

  function askCancelShortlist(e: MouseEvent<HTMLElement>) {
    if (shortlistInFlight.current) return
    askConfirm(e, { title: '取消初選？', body: '取消初選會清除所有人的圈選，回到候選出爐。',
      confirmLabel: '清除圈選', onConfirm: onCancelShortlist })
  }

  const onEditConditions = () =>
    runAction(editConditionsInFlight, setEditingConditions, '修改條件', withRoom(r => editConditions(r.id, r.search_version)))

  function askEditConditions(e: MouseEvent<HTMLElement>) {
    if (editConditionsInFlight.current) return
    askConfirm(e, { title: '修改條件？', body: '修改條件會清除目前候選，並請所有成員重新準備。',
      confirmLabel: '清除候選並修改', onConfirm: onEditConditions })
  }

  const onLocationVote = (want: boolean) =>
    runAction(relocationInFlight, setRelocationBusy, '改地點表決',
      withRoom(r => voteLocation(r.id, want, r.search_version)))

  const onChooseLocation = (point: DeparturePoint) =>
    runAction(relocationInFlight, setRelocationBusy, '更新地點', withRoom(async r => {
      const [conditionsOK, roomSettingsOK] = await Promise.all([
        r.status === 'lobby' ? conditionsFlush.current() : true,
        flushRoomWrites(),
      ])
      if (!conditionsOK || !roomSettingsOK) return false
      const msg = await chooseLocation(r.id, point.lat, point.lng, r.search_version)
      if (!msg) {
        saveRoomDeparture(r.id, point)
        saveLastDeparture(myUserId, point)
      }
      return msg
    }))

  const onDraw = () =>
    runAction(pendingActionInFlight, busy => setPendingAction(busy ? 'draw' : null), '抽選',
      withRoom(r => drawRoom(r.id, r.search_version)))

  const onRedraw = () =>
    runAction(pendingActionInFlight, busy => setPendingAction(busy ? 'redraw' : null), '重轉', withRoom(r => {
      if (!currentDraw) throw new Error('missing draw')
      return redrawRoom(r.id, currentDraw.version)
    }))

  const onConfirmDraw = () =>
    runAction(pendingActionInFlight, busy => setPendingAction(busy ? 'confirm' : null), '確認', withRoom(r => {
      if (!currentDraw) throw new Error('missing draw')
      return confirmDraw(r.id, currentDraw.version)
    }))

  return {
    startingVoting, editingConditions, pendingAction, relocationBusy, shortlistBusy,
    onToggleVote, onTogglePick, onStartVoting, onShortlistVote, askCancelShortlist, askEditConditions,
    onLocationVote, onChooseLocation, onDraw, onRedraw, onConfirmDraw,
  }
}
