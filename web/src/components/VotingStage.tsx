import type { RoomActions } from '../hooks/useRoomActions'
import { ACTION_BAR } from '../lib/actionBar'
import { isVetoDeadEnd } from '../lib/deadEnd'
import type { CandidateRow, MemberRow } from '../lib/types'
import CandidateList from './CandidateList'
import { Alert, Spinner } from './icons'

// 投票：候選清單（贊成／否決）、候選全滅的死路說明、房主的投票進度與「啟動轉盤」操作列。
// 回傳 fragment：操作列必須是階段區塊的直接子元素（ACTION_BAR）
export function VotingStage({ candidates, keptCount, members, votesByMember, hasMyVote, ups, vetoesRemaining,
  pendingVoteIds, isHost, actions }: {
  candidates: CandidateRow[]
  keptCount: number
  members: MemberRow[]
  votesByMember: Record<string, number>
  hasMyVote: (rid: string, kind: 'up' | 'veto') => boolean
  ups: Record<string, number>
  vetoesRemaining: number
  pendingVoteIds: ReadonlySet<string>
  isHost: boolean
  actions: RoomActions
}) {
  const { pendingAction } = actions
  return (
    <>
      <CandidateList rows={candidates}
        voting={{ hasMyVote, ups, vetoesRemaining, pending: pendingVoteIds, onToggle: actions.onToggleVote }} />
      {keptCount > 0 ? null : (
        // D16：「全否決」和「全打烊」是兩種死路——用結構化 exclusion_kinds 分辨（deadEnd.ts）
        <p role="status" className="banner bg-warn-soft text-warn">
          <Alert className="h-5 w-5 shrink-0" />
          <span>{isVetoDeadEnd(candidates)
            ? '候選已全數被否決，需有人收回否決才能抽選'
            : '候選已全數失效（可能都打烊了），請發起新的聚餐重新搜尋'}</span>
        </p>
      )}
      {isHost && (
        // 投票進度放進操作列：成員列在頁首，捲到清單中段時房主看不到誰還沒投
        <div data-action-bar className={`${ACTION_BAR} space-y-3`}>
          {/* role=status：票數靠 Realtime 默默更新，報讀器要聽得到變化 */}
          <p role="status" className="text-center text-sm text-fg-muted">
            {members.filter(m => (votesByMember[m.user_id] ?? 0) > 0).length}/{members.length} 人已投票
          </p>
          <button type="button" className="btn btn-primary w-full"
            disabled={keptCount === 0 || pendingAction !== null || pendingVoteIds.size > 0}
            aria-busy={pendingAction === 'draw'} onClick={actions.onDraw}>
            {pendingAction === 'draw' ? <><Spinner className="h-5 w-5" />抽選中…</> : '啟動轉盤'}
          </button>
        </div>
      )}
    </>
  )
}
