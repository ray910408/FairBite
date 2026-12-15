import type { RoomActions } from '../hooks/useRoomActions'
import { ACTION_BAR } from '../lib/actionBar'
import { shortlistOpen } from '../lib/shortlist'
import type { CandidateRow, ShortlistVoteRow } from '../lib/types'
import CandidateList from './CandidateList'
import ShortlistVotePanel from './ShortlistVotePanel'
import { Spinner } from './icons'

// 候選出爐：候選很多時的初選表決、候選清單、房主的「修改條件／開始投票」操作列。
// 回傳 fragment：操作列必須是階段區塊的直接子元素（ACTION_BAR）
export function CandidatesStage({ candidates, keptCount, memberCount, shortlistVotes, myUserId, isHost, actions }: {
  candidates: CandidateRow[]
  keptCount: number
  memberCount: number
  shortlistVotes: ShortlistVoteRow[]
  myUserId: string
  isHost: boolean
  actions: RoomActions
}) {
  const { editingConditions, startingVoting } = actions
  return (
    <>
      {/* 門檻開放時候選清單必然很長，表決放在清單前面才看得到 */}
      {shortlistOpen(keptCount, memberCount) && (
        <ShortlistVotePanel wantShortlist={shortlistVotes.some(v => v.user_id === myUserId)}
          yesCount={shortlistVotes.length} memberCount={memberCount} busy={actions.shortlistBusy}
          onVote={actions.onShortlistVote} />
      )}
      <CandidateList rows={candidates} />
      {isHost && (
        <div data-action-bar className={`${ACTION_BAR} grid grid-cols-2 gap-3`}>
          <button type="button" className="btn btn-secondary w-full" disabled={editingConditions || startingVoting || actions.shortlistBusy}
            aria-busy={editingConditions} onClick={actions.askEditConditions}>
            {editingConditions ? <><Spinner className="h-5 w-5" />處理中…</> : '修改條件'}
          </button>
          <button type="button" className="btn btn-primary w-full" disabled={startingVoting || editingConditions || actions.shortlistBusy}
            aria-busy={startingVoting} onClick={actions.onStartVoting}>
            {startingVoting ? <><Spinner className="h-5 w-5" />處理中…</> : '開始投票'}
          </button>
        </div>
      )}
    </>
  )
}
