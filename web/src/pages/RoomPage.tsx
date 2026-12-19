import { useEffect, useRef, useState } from 'react'
import { useParams } from 'react-router-dom'
import { useConfirmDialog, type ConfirmAsk } from '../hooks/useConfirmDialog'
import { useLeaveDialog } from '../hooks/useLeaveDialog'
import { useMidnightRerender } from '../hooks/useMidnightRerender'
import { useRoom } from '../hooks/useRoom'
import { useRoomActions } from '../hooks/useRoomActions'
import { useRoomSearch } from '../hooks/useRoomSearch'
import { useRoomSettingsWrites } from '../hooks/useRoomSettingsWrites'
import { useStageTransition } from '../hooks/useStageTransition'
import { loadRoomDeparture } from '../lib/departure'
import { buildInviteUrl } from '../lib/invite'
import { EXPLORATION_OPTIONS, ROOM_STATUS_LABEL } from '../lib/labels'
import { formatMealTime } from '../lib/mealTime'
import { keptPickCounts, shortlistOpen } from '../lib/shortlist'
import { supabase } from '../lib/supabase'
import type { CandidateRow, DrawRow, LocationVoteRow, MemberRow, Room, ShortlistPickRow, ShortlistVoteRow } from '../lib/types'
import { CandidatesStage } from '../components/CandidatesStage'
import DrawPanel from '../components/DrawPanel'
import { LobbyStage } from '../components/LobbyStage'
import { MemberList } from '../components/MemberList'
import PrefsSuggestion from '../components/PrefsSuggestion'
import RelocationPanel from '../components/RelocationPanel'
import { RoomBanners } from '../components/RoomBanners'
import { ConfirmDialog, LeaveRoomDialog } from '../components/RoomDialogs'
import { RoomHeader } from '../components/RoomHeader'
import { RoomLoadScreen } from '../components/RoomLoadScreen'
import { ShortlistStage } from '../components/ShortlistStage'
import { VotingStage } from '../components/VotingStage'

type GuestHintInput = {
  status: Room['status']
  isHost: boolean
  me: MemberRow | undefined
  guestsReady: boolean
  guestsNotReady: number
  keptCount: number
  memberCount: number
}

// 非房主看不到房主的按鈕：講清楚現在在等誰、輪到自己做什麼。
// uid 還沒讀到時不知道是不是房主，先不講；候選全滅另有死路橫幅，不能再叫人等轉盤；
// 初選表決開放時成員自己有事可做，不能只叫人等
function computeGuestHint(input: GuestHintInput): string | undefined {
  if (input.isHost || !input.me) return undefined
  if (input.status === 'lobby') {
    if (!input.me.ready) return '設好條件後，按畫面下方的「我準備好了」'
    return input.guestsReady ? '已準備好，等發起人開始搜尋' : `已準備好，還在等 ${input.guestsNotReady} 人`
  }
  if (input.status === 'candidates') {
    return shortlistOpen(input.keptCount, input.memberCount)
      ? '候選很多：可以先表決要不要初選，之後等發起人開始投票'
      : '候選出爐了，等發起人開始投票'
  }
  if (input.status === 'voting') {
    return input.keptCount > 0 ? '投完票後，等發起人啟動轉盤' : undefined
  }
  if (input.status === 'pending') return '等發起人確認，或排除這家重轉'
  return undefined
}

type StageContentProps = {
  room: Room
  me: MemberRow | undefined
  isHost: boolean
  isGuest: boolean
  myUserId: string
  members: MemberRow[]
  candidates: CandidateRow[]
  keptCount: number
  guestsNotReady: number
  draw: DrawRow | null
  currentDraw: DrawRow | null
  spun: boolean
  onSpun: () => void
  locationVotes: LocationVoteRow[]
  shortlistVotes: ShortlistVoteRow[]
  shortlistPicks: ShortlistPickRow[]
  pendingPickIds: ReadonlySet<string>
  pendingVoteIds: ReadonlySet<string>
  picksByMember: Record<string, number>
  votesByMember: Record<string, number>
  hasMyVote: (cid: string, kind: 'up' | 'veto') => boolean
  ups: Record<string, number>
  vetoesRemaining: number
  settings: ReturnType<typeof useRoomSettingsWrites>
  search: ReturnType<typeof useRoomSearch>
  actions: ReturnType<typeof useRoomActions>
  finishing: boolean
  onFinish: (e: React.MouseEvent<HTMLAnchorElement>) => void
  askConfirm: (e: React.MouseEvent<HTMLElement>, ask: ConfirmAsk) => void
  onFlushAvailable: (flush: (() => Promise<boolean>) | null) => void
  onAddCuisinesAvailable: (add: ((cuisines: string[]) => boolean) | null) => void
}

function RoomDrawStage({ props, onRedraw }: {
  props: StageContentProps
  onRedraw: (e: React.MouseEvent<HTMLElement>) => void
}) {
  if (props.draw && !props.currentDraw) {
    return <p role="status" className="banner bg-brand-soft text-brand-strong">正在同步最新抽選結果…</p>
  }
  if (!props.currentDraw) return null
  return (
    <DrawPanel room={props.room} draw={props.currentDraw} candidates={props.candidates} spun={props.spun} onSpun={props.onSpun}
      me={props.me} myUserId={props.myUserId} isHost={props.isHost} isGuest={props.isGuest}
      pendingAction={props.actions.pendingAction} lastCandidate={props.keptCount <= 1} onConfirm={props.actions.onConfirmDraw}
      onFinish={props.onFinish} finishing={props.finishing} onRedraw={onRedraw} />
  )
}

function RoomStageContent(props: StageContentProps) {
  const { room, me, isHost, members, candidates, keptCount, locationVotes, actions } = props
  const showMeta = room.status === 'candidates' || room.status === 'shortlisting' || room.status === 'voting'
  const inDrawStage = room.status === 'pending' || room.status === 'decided'

  // 投票／換地點時在階段最上面；lobby 排在房主設定中間（探索檔位之後）
  function renderRelocation(status: 'lobby' | 'voting' | 'relocating') {
    return (
      <RelocationPanel key={room.id} isHost={isHost} status={status}
        wantChange={locationVotes.some(v => v.user_id === props.myUserId)} hasLocation={room.has_location}
        yesCount={locationVotes.length} memberCount={members.length} busy={actions.relocationBusy}
        onVote={actions.onLocationVote} onChoose={actions.onChooseLocation} current={loadRoomDeparture(room.id)} />
    )
  }

  // 只剩這一家時重轉必然排光候選、全房回準備階段：先講清楚再送
  function handleRedraw(e: React.MouseEvent<HTMLElement>) {
    if (keptCount > 1) {
      actions.onRedraw()
      return
    }
    props.askConfirm(e, {
      title: '這是最後一家候選',
      body: '排除後就沒有候選了：整場聚餐會回到準備階段，要調整條件或換地點後重新搜尋。',
      confirmLabel: '排除並回到準備階段',
      onConfirm: actions.onRedraw,
    })
  }

  return (
    <>
      {(room.status === 'voting' || room.status === 'relocating') && renderRelocation(room.status)}
      {room.status === 'lobby' && (
        <LobbyStage room={room} me={me} isHost={isHost} guestsNotReady={props.guestsNotReady}
          settings={props.settings} search={props.search} relocation={isHost ? renderRelocation('lobby') : null}
          onFlushAvailable={props.onFlushAvailable} onAddCuisinesAvailable={props.onAddCuisinesAvailable} />
      )}
      {showMeta && (
        <p className="text-xs text-fg-muted">
          用餐時間：{formatMealTime(room.meal_time)}
          ・選店方向：{EXPLORATION_OPTIONS.find(([k]) => k === room.exploration)?.[1]}
          {/* 開了才寫：被排除的店只寫各自原因，大家要看得出整個房間開著這個模式 */}
          {room.accessibility_mode && '・無障礙模式：開啟'}
        </p>
      )}
      {room.status === 'candidates' && (
        <CandidatesStage candidates={candidates} keptCount={keptCount} memberCount={members.length}
          shortlistVotes={props.shortlistVotes} myUserId={props.myUserId} isHost={isHost} actions={actions} />
      )}
      {room.status === 'shortlisting' && (
        <ShortlistStage candidates={candidates} members={members} shortlistPicks={props.shortlistPicks}
          pendingPickIds={props.pendingPickIds}
          picksByMember={props.picksByMember} myUserId={props.myUserId} isHost={isHost} actions={actions} />
      )}
      {room.status === 'voting' && (
        <VotingStage candidates={candidates} keptCount={keptCount} members={members} votesByMember={props.votesByMember}
          hasMyVote={props.hasMyVote} ups={props.ups} vetoesRemaining={props.vetoesRemaining}
          pendingVoteIds={props.pendingVoteIds} isHost={isHost} actions={actions} />
      )}
      {inDrawStage && <RoomDrawStage props={props} onRedraw={handleRedraw} />}
    </>
  )
}

function useInviteCopy(setActionError: (msg: string) => void) {
  const [copied, setCopied] = useState(false)
  const copyTimer = useRef<number | null>(null)
  useEffect(() => () => {
    if (copyTimer.current !== null) clearTimeout(copyTimer.current)
  }, [])

  // 複製連結而非 12 碼：收到碼的人得先註冊，/join/:code 連結才能讓訪客直接入房
  async function copyInvite(code: string) {
    try {
      await navigator.clipboard.writeText(buildInviteUrl(code))
      setCopied(true)
      if (copyTimer.current !== null) clearTimeout(copyTimer.current)
      copyTimer.current = window.setTimeout(() => {
        copyTimer.current = null
        setCopied(false)
      }, 1500)
    } catch {
      setActionError('複製失敗，請手動記下邀請碼')
    }
  }

  return { copied, copyInvite }
}

function useIsGuest() {
  const [isGuest, setIsGuest] = useState(false)
  useEffect(() => {
    let active = true
    void supabase.auth.getUser()
      .then(({ data }) => { if (active) setIsGuest(data.user?.is_anonymous === true) })
      .catch(() => {})
    return () => { active = false }
  }, [])
  return isGuest
}

function countUnreadyGuests(room: Room | null, members: MemberRow[]): number {
  if (!room) return 0
  return members.filter(m => m.user_id !== room.host_id && !m.ready).length
}

function shouldShowPrefsSuggestion(room: Room, me: MemberRow | undefined, searching: boolean, isHost: boolean): boolean {
  return room.status === 'lobby' && Boolean(me) && !searching && (isHost || !me?.ready)
}

export default function RoomPage() {
  const { id = '' } = useParams()
  const roomState = useRoom(id)
  const { room, members, candidates, draw, myUserId } = roomState
  const [spun, setSpun] = useState(false)
  const [actionError, setActionError] = useState('')
  const [actionWarning, setActionWarning] = useState('')
  const [finishRequested, setFinishRequested] = useState(false)
  const conditionsFlush = useRef<() => Promise<boolean>>(async () => true)
  const addConditionCuisines = useRef<(cuisines: string[]) => boolean>(() => false)
  const guestsReadyRef = useRef(true)
  const isGuest = useIsGuest()
  const { copied, copyInvite } = useInviteCopy(setActionError)
  const currentDraw = draw && room && draw.version === room.draw_version ? draw : null

  const settings = useRoomSettingsWrites(room, { setActionError, refetch: roomState.refetch })
  const search = useRoomSearch(room, { conditionsFlush, flushRoomWrites: settings.flushRoomWrites,
    guestsReady: guestsReadyRef, refetch: roomState.refetch, setActionError, setActionWarning })
  useEffect(() => { setSpun(false) }, [draw?.version])
  useMidnightRerender()
  const { confirmAsk, setConfirmAsk, askConfirm, closeConfirm } = useConfirmDialog()
  const { leaveDialog, leaveChecking, askLeave, closeLeave } = useLeaveDialog({ onOpen: () => setConfirmAsk(null) })
  const actions = useRoomActions(room, { currentDraw, myUserId, refetch: roomState.refetch,
    toggleVote: roomState.toggleVote, togglePick: roomState.togglePick,
    conditionsFlush, flushRoomWrites: settings.flushRoomWrites, setActionError, askConfirm })
  const { stageRef, stageHeadingRef } = useStageTransition(id, room, { setActionWarning, setConfirmAsk })

  const guestsNotReady = countUnreadyGuests(room, members)
  const guestsReady = guestsNotReady === 0
  useEffect(() => { guestsReadyRef.current = guestsReady }, [guestsReady])

  const retryLoad = () => { void roomState.refetch().catch(() => undefined) }
  if (!room) {
    return (
      <RoomLoadScreen loadError={roomState.loadError} notFound={roomState.notFound}
        onRetry={retryLoad} />
    )
  }

  const activeRoom = room
  const me = members.find(m => m.user_id === myUserId)
  const isHost = activeRoom.host_id === myUserId
  const keptCount = candidates.filter(c => c.status === 'kept').length
  const guestHint = computeGuestHint({
    status: activeRoom.status, isHost, me, guestsReady, guestsNotReady, keptCount, memberCount: members.length,
  })
  const picksByMember = keptPickCounts(roomState.shortlistPicks, candidates)

  return (
    <>
      <div className="min-h-screen" inert={Boolean(leaveDialog || confirmAsk)}>
        <RoomHeader room={activeRoom} copied={copied} onCopy={() => { void copyInvite(activeRoom.code) }}
          leaveChecking={leaveChecking} onLeave={askLeave} />

        <main className="mx-auto w-full max-w-lg space-y-4 p-4">
          <RoomBanners connected={roomState.connected} loadError={roomState.loadError}
            onRetry={retryLoad} actionError={actionError} actionWarning={actionWarning} />

          {shouldShowPrefsSuggestion(activeRoom, me, search.searching, isHost) && (
            <PrefsSuggestion onApply={cuisines => addConditionCuisines.current(cuisines)} />
          )}

          <MemberList room={activeRoom} members={members} picksByMember={picksByMember}
            votesByMember={roomState.votesByMember} />
          {guestHint && <p role="status" className="banner bg-brand-soft text-brand-strong">{guestHint}</p>}

          {/* 初選沿用已在看的候選，過半後直接顯示圈選按鈕，避免整份清單再淡入一次。 */}
          <div key={activeRoom.status === 'decided' ? 'pending' : activeRoom.status} ref={stageRef}
            className={activeRoom.status === 'shortlisting'
              ? 'space-y-4 [&_.animate-row-in]:animate-none [&_.animate-lead]:animate-none'
              : 'animate-fade space-y-4'}>
            <h1 ref={stageHeadingRef} tabIndex={-1} className="sr-only">
              目前階段：{ROOM_STATUS_LABEL[activeRoom.status]}
            </h1>
            <RoomStageContent room={activeRoom} me={me} isHost={isHost} isGuest={isGuest} myUserId={myUserId}
              members={members} candidates={candidates} keptCount={keptCount} guestsNotReady={guestsNotReady}
              draw={draw} currentDraw={currentDraw} spun={spun} onSpun={() => setSpun(true)}
              locationVotes={roomState.locationVotes} shortlistVotes={roomState.shortlistVotes}
              shortlistPicks={roomState.shortlistPicks} picksByMember={picksByMember}
              pendingPickIds={roomState.pendingPickIds} pendingVoteIds={roomState.pendingVoteIds}
              votesByMember={roomState.votesByMember} hasMyVote={roomState.hasMyVote} ups={roomState.ups}
              vetoesRemaining={roomState.vetoesRemaining} settings={settings} search={search} actions={actions}
              finishing={finishRequested && leaveChecking} askConfirm={askConfirm}
              onFinish={e => {
                setFinishRequested(true)
                void askLeave(e, activeRoom.id).finally(() => setFinishRequested(false))
              }}
              onFlushAvailable={flush => { conditionsFlush.current = flush ?? (async () => false) }}
              onAddCuisinesAvailable={add => { addConditionCuisines.current = add ?? (() => false) }} />
          </div>
        </main>
      </div>

      {leaveDialog && <LeaveRoomDialog target={leaveDialog} onClose={closeLeave} />}
      {confirmAsk && <ConfirmDialog ask={confirmAsk} onClose={closeConfirm} />}
    </>
  )
}
