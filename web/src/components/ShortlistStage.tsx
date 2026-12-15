import type { RoomActions } from '../hooks/useRoomActions'
import { ACTION_BAR } from '../lib/actionBar'
import { SHORTLIST_PICK_MAX, SHORTLIST_PICK_MIN, hasMyPick, membersBelowMin, pickCounts } from '../lib/shortlist'
import type { CandidateRow, MemberRow, ShortlistPickRow } from '../lib/types'
import CandidateList from './CandidateList'
import { Spinner } from './icons'

// 初選：每人圈選、圈選進度，以及房主的「修改條件／取消初選／開始投票」操作列。
// 回傳 fragment：操作列必須是階段區塊的直接子元素（ACTION_BAR）
export function ShortlistStage({ candidates, members, shortlistPicks, pendingPickIds, picksByMember, myUserId, isHost, actions }: {
  candidates: CandidateRow[]
  members: MemberRow[]
  shortlistPicks: ShortlistPickRow[]
  pendingPickIds: ReadonlySet<string>
  // 每人圈了幾家（只算仍是 kept 的候選，keptPickCounts）
  picksByMember: Record<string, number>
  myUserId: string
  isHost: boolean
  actions: RoomActions
}) {
  const { editingConditions, startingVoting, shortlistBusy } = actions
  const busy = editingConditions || startingVoting || shortlistBusy || pendingPickIds.size > 0
  const shortlistUnfinished = membersBelowMin(members, picksByMember)
  return (
    <>
      <p className="text-sm text-fg-muted">
        全員圈滿 {SHORTLIST_PICK_MIN} 家後發起人可以開始投票；沒人圈的店不進轉盤
      </p>
      <CandidateList rows={candidates} picking={{
        isPicked: rid => hasMyPick(shortlistPicks, myUserId, rid),
        counts: pickCounts(shortlistPicks),
        pending: pendingPickIds,
        myCount: picksByMember[myUserId] ?? 0,
        onToggle: actions.onTogglePick,
      }} />
      {/* 圈選進度也放進操作列：圈到一半不必捲回清單頂端看還差幾家 */}
      <div data-action-bar className={`${ACTION_BAR} space-y-3`}>
        <p className="text-center text-sm text-fg-muted">
          已圈 {picksByMember[myUserId] ?? 0}/{SHORTLIST_PICK_MAX}（至少 {SHORTLIST_PICK_MIN} 家）
        </p>
        {isHost && (
          <div className="space-y-3">
            <div className="grid grid-cols-2 gap-3">
              <button type="button" className="btn btn-secondary w-full"
                disabled={busy}
                aria-busy={editingConditions} onClick={actions.askEditConditions}>
                {editingConditions ? <><Spinner className="h-5 w-5" />處理中…</> : '修改條件'}
              </button>
              <button type="button" className="btn btn-quiet w-full"
                disabled={busy}
                aria-busy={shortlistBusy} onClick={actions.askCancelShortlist}>
                {shortlistBusy ? <><Spinner className="h-5 w-5" />處理中…</> : '取消初選'}
              </button>
            </div>
            <button type="button" className="btn btn-primary w-full"
              disabled={shortlistUnfinished > 0 || busy}
              aria-busy={startingVoting} onClick={actions.onStartVoting}>
              {startVotingButtonContent(startingVoting, shortlistUnfinished)}
            </button>
          </div>
        )}
      </div>
    </>
  )
}

function startVotingButtonContent(startingVoting: boolean, unfinished: number) {
  if (startingVoting) return <><Spinner className="h-5 w-5" />處理中…</>
  if (unfinished > 0) return `還有 ${unfinished} 人沒圈滿 ${SHORTLIST_PICK_MIN} 家`
  return '開始投票'
}
