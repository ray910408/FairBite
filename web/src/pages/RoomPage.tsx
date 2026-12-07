import { useEffect, useRef, useState } from 'react'
import { useParams } from 'react-router-dom'
import { useConfirmDialog } from '../hooks/useConfirmDialog'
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
import type { Room } from '../lib/types'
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

export default function RoomPage() {
  const { id = '' } = useParams()
  const { room, members, candidates, draw, locationVotes, shortlistVotes, shortlistPicks, myUserId,
    connected, notFound, loadError, refetch, toggleVote, togglePick, hasMyVote, ups, vetoesRemaining, votesByMember } = useRoom(id)
  const [spun, setSpun] = useState(false)
  const [actionError, setActionError] = useState('')
  const [actionWarning, setActionWarning] = useState('')
  const [copied, setCopied] = useState(false)
  const [isGuest, setIsGuest] = useState(false)
  // 查房籍中是不是「完成」按的：header 的 logo 也會讓 leaveChecking 為真，忙碌狀態不能掛到「完成」上
  const [finishRequested, setFinishRequested] = useState(false)
  const conditionsFlush = useRef<() => Promise<boolean>>(async () => true)
  const addConditionCuisines = useRef<(cuisines: string[]) => boolean>(() => false)
  const guestsReadyRef = useRef(true)
  const currentDraw = draw?.version === room?.draw_version ? draw : null

  const settings = useRoomSettingsWrites(room, { setActionError })
  const search = useRoomSearch(room, { conditionsFlush, flushRoomWrites: settings.flushRoomWrites,
    guestsReady: guestsReadyRef, setActionError, setActionWarning })
  useEffect(() => { setSpun(false) }, [draw?.version])
  useEffect(() => {
    void supabase.auth.getUser().then(({ data }) => setIsGuest(data.user?.is_anonymous === true)).catch(() => {})
  }, [])
  useMidnightRerender()
  const { confirmAsk, setConfirmAsk, askConfirm, closeConfirm } = useConfirmDialog()
  // 退房確認（ADR-0007：回首頁＝離席）
  const { leaveDialog, leaveChecking, askLeave, closeLeave } = useLeaveDialog({ onOpen: () => setConfirmAsk(null) })
  const actions = useRoomActions(room, { currentDraw, myUserId, refetch, toggleVote, togglePick,
    conditionsFlush, flushRoomWrites: settings.flushRoomWrites, setActionError, askConfirm })
  const { stageRef, stageHeadingRef } = useStageTransition(id, room, { setActionWarning, setConfirmAsk })
  if (!room) return <RoomLoadScreen loadError={loadError} notFound={notFound} onRetry={() => { void refetch() }} />

  const me = members.find(m => m.user_id === myUserId)
  const isHost = room.host_id === myUserId
  const guestsNotReady = members.filter(m => m.user_id !== room.host_id && !m.ready).length
  const guestsReady = guestsNotReady === 0
  guestsReadyRef.current = guestsReady
  // 非房主看不到房主的按鈕：講清楚現在在等誰、輪到自己做什麼。
  // uid 還沒讀到時不知道是不是房主，先不講；候選全滅另有死路橫幅，不能再叫人等轉盤；
  // 初選表決開放時成員自己有事可做，不能只叫人等
  const keptCount = candidates.filter(c => c.status === 'kept').length
  const guestHint = isHost || !me ? undefined : ({
    lobby: !me.ready ? '設好條件後，按畫面下方的「我準備好了」'
      : guestsReady ? '已準備好，等發起人開始搜尋' : `已準備好，還在等 ${guestsNotReady} 人`,
    candidates: shortlistOpen(keptCount, members.length)
      ? '候選很多：可以先表決要不要初選，之後等發起人開始投票' : '候選出爐了，等發起人開始投票',
    voting: keptCount > 0 ? '投完票後，等發起人啟動轉盤' : undefined,
    pending: '等發起人確認，或排除這家重轉',
  } as Partial<Record<Room['status'], string>>)[room.status]
  // 初選：圈選只算仍是 kept 的候選（同 server keptPicksSQL）
  const picksByMember = keptPickCounts(shortlistPicks, candidates)

  // 複製連結而非 12 碼：收到碼的人得先註冊，/join/:code 連結才能讓訪客直接入房
  async function copyInvite() {
    try {
      await navigator.clipboard.writeText(buildInviteUrl(room!.code))
      setCopied(true)
      setTimeout(() => setCopied(false), 1500)
    } catch {
      setActionError('複製失敗，請手動記下邀請碼')
    }
  }

  // 投票／換地點時在階段最上面；lobby 排在房主設定中間（探索檔位之後）
  function relocationPanel(status: 'lobby' | 'voting' | 'relocating') {
    return <RelocationPanel key={room!.id} isHost={isHost} status={status}
      wantChange={locationVotes.some(v => v.user_id === myUserId)} hasLocation={room!.has_location}
      yesCount={locationVotes.length} memberCount={members.length} busy={actions.relocationBusy}
      onVote={actions.onLocationVote} onChoose={actions.onChooseLocation} current={loadRoomDeparture(room!.id)} />
  }

  return (
    <>
      {/* dialog 開著時整塊背景 inert：fixed 遮罩擋得住指標（elementFromPoint 實測），
          對 tab 順序毫無作用——沒有它鍵盤使用者可以 tab 到「開始搜尋餐廳」按 Enter（Codex P2） */}
      <div className="min-h-screen" inert={!!leaveDialog || !!confirmAsk}>
      <RoomHeader room={room} copied={copied} onCopy={copyInvite} leaveChecking={leaveChecking} onLeave={askLeave} />

      <main className="mx-auto w-full max-w-lg space-y-4 p-4">
        <RoomBanners connected={connected} loadError={loadError} onRetry={() => { void refetch() }}
          actionError={actionError} actionWarning={actionWarning} />

        {/* 口味建議放最上方：進房設條件時先看到，套用即併進下方的料理偏好。條件凍結（搜尋中、已準備）時不出，免得套用只改到預設偏好 */}
        {room.status === 'lobby' && me && !search.searching && (isHost || !me.ready) && (
          <PrefsSuggestion onApply={cuisines => addConditionCuisines.current(cuisines)} />
        )}

        <MemberList room={room} members={members} picksByMember={picksByMember} votesByMember={votesByMember} />
        {guestHint && <p role="status" className="banner bg-brand-soft text-brand-strong">{guestHint}</p>}

        {/* 階段區塊：key 讓換階段時整段重新掛載並淡入（候選逐行浮現也跟著重播）。只淡入不位移：
            換階段 effect 量的是它的位置，帶著 translateY 量會少捲 8px、開頭被標頭蓋住。
            pending→decided 共用一段：結果卡不重掛，只由 ResultCard 換印章。
            各階段元件回傳 fragment：操作列（ACTION_BAR）必須是這一層的直接子元素 */}
        <div key={room.status === 'decided' ? 'pending' : room.status} ref={stageRef}
          className="animate-fade space-y-4">
        <h1 ref={stageHeadingRef} tabIndex={-1} className="sr-only">
          目前階段：{ROOM_STATUS_LABEL[room.status]}
        </h1>
        {(room.status === 'voting' || room.status === 'relocating') && relocationPanel(room.status)}
        {room.status === 'lobby' && (
          <LobbyStage room={room} me={me} isHost={isHost} guestsNotReady={guestsNotReady}
            settings={settings} search={search} relocation={isHost ? relocationPanel('lobby') : null}
            onFlushAvailable={flush => { conditionsFlush.current = flush ?? (async () => false) }}
            onAddCuisinesAvailable={add => { addConditionCuisines.current = add ?? (() => false) }} />
        )}
        {(room.status === 'candidates' || room.status === 'shortlisting' || room.status === 'voting') && (
          <p className="text-xs text-fg-muted">
            用餐時間：{formatMealTime(room.meal_time)}
            ・選店方向：{EXPLORATION_OPTIONS.find(([k]) => k === room.exploration)?.[1]}
            {/* 開了才寫：被排除的店只寫各自原因，大家要看得出整個房間開著這個模式 */}
            {room.accessibility_mode && '・無障礙模式：開啟'}
          </p>
        )}
        {room.status === 'candidates' && (
          <CandidatesStage candidates={candidates} keptCount={keptCount} memberCount={members.length}
            shortlistVotes={shortlistVotes} myUserId={myUserId} isHost={isHost} actions={actions} />
        )}
        {room.status === 'shortlisting' && (
          <ShortlistStage candidates={candidates} members={members} shortlistPicks={shortlistPicks}
            picksByMember={picksByMember} myUserId={myUserId} isHost={isHost} actions={actions} />
        )}
        {room.status === 'voting' && (
          <VotingStage candidates={candidates} keptCount={keptCount} members={members} votesByMember={votesByMember}
            hasMyVote={hasMyVote} ups={ups} vetoesRemaining={vetoesRemaining} isHost={isHost} actions={actions} />
        )}
        {(room.status === 'pending' || room.status === 'decided') && draw && !currentDraw && (
          <p role="status" className="banner bg-brand-soft text-brand-strong">正在同步最新抽選結果…</p>
        )}
        {(room.status === 'pending' || room.status === 'decided') && currentDraw && (
          <DrawPanel room={room} draw={currentDraw} candidates={candidates} spun={spun} onSpun={() => setSpun(true)}
            me={me} myUserId={myUserId} isHost={isHost} isGuest={isGuest}
            pendingAction={actions.pendingAction} lastCandidate={keptCount <= 1} onConfirm={actions.onConfirmDraw}
            onFinish={e => {
              setFinishRequested(true)
              void askLeave(e, room.id).finally(() => setFinishRequested(false))
            }} finishing={finishRequested && leaveChecking}
            // 只剩這一家時重轉必然排光候選、全房回準備階段：先講清楚再送
            onRedraw={keptCount > 1 ? actions.onRedraw : e => askConfirm(e, { title: '這是最後一家候選',
              body: '排除後就沒有候選了：整場聚餐會回到準備階段，要調整條件或換地點後重新搜尋。',
              confirmLabel: '排除並回到準備階段', onConfirm: actions.onRedraw })} />
        )}
        </div>
      </main>
      </div>

      {leaveDialog && <LeaveRoomDialog target={leaveDialog} onClose={closeLeave} />}
      {confirmAsk && <ConfirmDialog ask={confirmAsk} onClose={closeConfirm} />}
    </>
  )
}
