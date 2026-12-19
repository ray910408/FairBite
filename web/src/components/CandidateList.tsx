import { useRef } from 'react'
import type { CandidateRow, TraceEntry } from '../lib/types'
import { buildGoogleMapsPlaceUrl } from '../lib/maps'
import { isGoogleSourced } from '../lib/placesSource'
import { restaurantFacts } from '../lib/labels'
import { chipLabel, decisiveFactors, formatPercents, sortExcluded, sortKept } from '../lib/probability'
import { SHORTLIST_PICK_MAX } from '../lib/shortlist'
import { VETO_QUOTA } from '../lib/votes'
import { ArrowDown, ArrowUp, Chevron } from './icons'

type VotingProps = {
  hasMyVote: (rid: string, kind: 'up' | 'veto') => boolean
  ups: Record<string, number>
  vetoesRemaining: number
  pending?: ReadonlySet<string>
  onToggle: (restaurantId: string, kind: 'up' | 'veto') => void
}

type PickingProps = {
  pending?: ReadonlySet<string>
  isPicked: (rid: string) => boolean
  counts: Record<string, number>
  myCount: number
  onToggle: (restaurantId: string) => void
}

const ACTION_BTN = 'btn shrink-0 whitespace-nowrap px-3.5 text-sm tracking-widest'
const PRESSED_BTN = 'btn-primary border border-brand'

const isVetoed = (c: CandidateRow) => c.status === 'excluded' && c.exclusion_kinds?.includes('veto')
const staggerMs = (ci: number) => Math.min(ci, 8) * 120

function VetoedCandidateBody({ c, ci, voting }: { c: CandidateRow; ci: number; voting: VotingProps }) {
  return (
    <>
      <div className="flex items-baseline gap-2 font-serif">
        <span aria-hidden="true" className="text-[0.8125rem] font-bold">{String(ci + 1).padStart(2, '0')}</span>
        <span className="min-w-0 text-[1.0625rem] font-bold line-through decoration-brand decoration-[1.5px]">
          {c.restaurants.name}
        </span>
      </div>
      <div className="flex flex-wrap items-center justify-end gap-x-3 gap-y-1">
        <span className="mr-auto text-xs">{c.exclusion_reason}</span>
        {voting.hasMyVote(c.restaurant_id, 'veto') && (
          <button type="button" aria-busy={voting.pending?.has(c.restaurant_id) ?? false}
            disabled={voting.pending?.has(c.restaurant_id) ?? false}
            className={`${ACTION_BTN} btn-quiet disabled:opacity-100`}
            onClick={() => voting.onToggle(c.restaurant_id, 'veto')}>
            收回否決
          </button>
        )}
      </div>
    </>
  )
}

function VotingButtons({ restaurantId, voting }: { restaurantId: string; voting: VotingProps }) {
  const upVoted = voting.hasMyVote(restaurantId, 'up')
  const vetoed = voting.hasMyVote(restaurantId, 'veto')
  const upCount = voting.ups[restaurantId] ?? 0
  // 送出中維持預覽的外觀，只擋重送；額度用完的否決鈕維持淡色
  const pending = voting.pending?.has(restaurantId) ?? false
  const vetoBlocked = !vetoed && voting.vetoesRemaining <= 0
  return (
    <div className="flex flex-wrap justify-end gap-1.5">
      <button type="button" aria-pressed={upVoted} aria-busy={pending} disabled={pending}
        className={`${ACTION_BTN} disabled:opacity-100 ${upVoted ? PRESSED_BTN : 'btn-quiet'}`}
        onClick={() => voting.onToggle(restaurantId, 'up')}>
        贊成{upCount > 0 ? `（${upCount}）` : ''}
      </button>
      <button type="button" aria-pressed={vetoed} aria-busy={pending}
        disabled={pending || vetoBlocked}
        className={`${ACTION_BTN} btn-quiet text-danger ${pending && !vetoBlocked ? 'disabled:opacity-100' : 'disabled:opacity-40'}`}
        onClick={() => voting.onToggle(restaurantId, 'veto')}>
        否決
      </button>
    </div>
  )
}

function PickButton({ restaurantId, picking }: { restaurantId: string; picking: PickingProps }) {
  const picked = picking.isPicked(restaurantId)
  const pending = picking.pending?.has(restaurantId) ?? false
  const pickCount = picking.counts[restaurantId] ?? 0
  return (
    <button type="button" aria-pressed={picked}
      aria-busy={pending} disabled={pending || (!picked && picking.myCount >= SHORTLIST_PICK_MAX)}
      className={`${ACTION_BTN} transition-none ${pending ? 'disabled:opacity-100' : 'disabled:opacity-40'} ${picked ? PRESSED_BTN : 'btn-quiet'}`}
      onClick={() => picking.onToggle(restaurantId)}>
      圈選{pickCount > 0 ? `（${pickCount} 人）` : ''}
    </button>
  )
}

function CandidateActionRow({ c, google, voting, picking }: {
  c: CandidateRow; google: boolean; voting?: VotingProps; picking?: PickingProps
}) {
  if (!google && !voting && !picking) return null
  return (
    <div className="flex flex-wrap items-center justify-end gap-x-1.5 gap-y-1">
      {google && (
        <span className="flex-1 text-xs">
          <a className="text-brand underline underline-offset-[3px]"
            href={buildGoogleMapsPlaceUrl(c.restaurants)}
            target="_blank" rel="noopener noreferrer">
            在 Google Maps 查看
          </a>
        </span>
      )}
      {voting && <VotingButtons restaurantId={c.restaurant_id} voting={voting} />}
      {picking && <PickButton restaurantId={c.restaurant_id} picking={picking} />}
    </div>
  )
}

function ActiveCandidateBody({ c, ci, oddsKnown, percent, decisive, voting, picking }: {
  c: CandidateRow
  ci: number
  oddsKnown: boolean
  percent: string | undefined
  decisive: (e: TraceEntry) => boolean
  voting?: VotingProps
  picking?: PickingProps
}) {
  const google = isGoogleSourced(c.restaurants.source)
  const facts = restaurantFacts(c.restaurants)
  const factors = c.weight_breakdown.filter(decisive)
  return (
    <>
      <div className="flex items-baseline gap-2 font-serif">
        <span aria-hidden="true" className="text-[0.8125rem] font-bold text-brand">{String(ci + 1).padStart(2, '0')}</span>
        <span data-testid="candidate-name" className="min-w-0 text-[1.0625rem] font-bold">{c.restaurants.name}</span>
        {voting?.hasMyVote(c.restaurant_id, 'up') && (
          <span aria-hidden="true"
            className="inline-flex h-5 w-5 shrink-0 animate-stamp-sm items-center justify-center self-center rounded-[2px] border-[1.5px] border-brand text-[0.6875rem] font-black text-brand"
            style={{ animationDelay: '200ms' }}>
            贊
          </span>
        )}
        <span aria-hidden="true" className="leader origin-left animate-lead"
          style={{ animationDelay: `${staggerMs(ci) + 200}ms` }} />
        <span className={`shrink-0 font-bold ${oddsKnown ? 'text-[1.0625rem]' : 'text-sm text-fg-muted'}`}>
          {oddsKnown ? percent : '機率未提供'}
        </span>
      </div>
      {facts.length > 0 && <p className="text-[0.8125rem]">{facts.join('・')}</p>}
      {factors.length > 0 && (
        <div className="flex flex-wrap gap-x-3 gap-y-0.5 text-[0.78125rem] leading-relaxed">
          {factors.map(e => (
            <span key={`${e.factor}:${e.reason}`}
              className={`inline-flex items-start gap-[3px] ${e.mult > 1 ? 'text-ok' : 'text-warn'}`}>
              {e.mult > 1 && <ArrowUp className="h-[1lh] w-[0.6875rem] shrink-0" />}
              {e.mult < 1 && <ArrowDown className="h-[1lh] w-[0.6875rem] shrink-0" />}
              {chipLabel(e)}
            </span>
          ))}
        </div>
      )}
      <CandidateActionRow c={c} google={google} voting={voting} picking={picking} />
    </>
  )
}

function ExcludedCandidatesDetails({ excluded }: { excluded: CandidateRow[] }) {
  if (excluded.length === 0) return null
  return (
    <details className="border-t-2 border-rule/60 px-1 pb-2">
      <summary className="flex min-h-11 list-none items-center gap-2 font-serif text-sm font-bold text-fg-muted [&::-webkit-details-marker]:hidden">
        <Chevron className="disclosure-chevron h-4 w-4" />
        被排除的 {excluded.length} 家
      </summary>
      <ul className="space-y-1">
        {excluded.map(c => (
          <li key={c.restaurant_id} className="flex flex-wrap items-baseline gap-x-3 gap-y-0.5 text-[0.8125rem] text-fg-muted">
            <span className="font-serif line-through decoration-brand decoration-[1.5px]">{c.restaurants.name}</span>
            <span className="ml-auto text-right text-xs">{c.exclusion_reason}</span>
          </li>
        ))}
      </ul>
    </details>
  )
}

export default function CandidateList({ rows, voting, picking }: {
  rows: CandidateRow[]; voting?: VotingProps; picking?: PickingProps
}) {
  const kept = sortKept(rows)
  const oddsKnown = kept.every(c => c.probability != null)
  const percents = formatPercents(kept.map(c => c.probability ?? 0))
  const percentOf = new Map(kept.map((c, i) => [c.restaurant_id, percents[i]]))
  // 投票中順序固定：每家店第一次出現時依當下機率接到最後，之後位置不再變動
  const votingOrder = useRef<string[]>([])
  if (voting) {
    for (const c of [...kept, ...rows.filter(isVetoed)]) {
      if (!votingOrder.current.includes(c.restaurant_id)) votingOrder.current.push(c.restaurant_id)
    }
  }
  const listed = voting
    ? rows.filter(c => c.status === 'kept' || isVetoed(c))
      .sort((a, b) => votingOrder.current.indexOf(a.restaurant_id) - votingOrder.current.indexOf(b.restaurant_id))
    : kept
  const excluded = sortExcluded(rows).filter(c => !voting || !isVetoed(c))
  const decisive = decisiveFactors(kept)
  const showGoogleAttribution = rows.some(c => isGoogleSourced(c.restaurants.source))

  return (
    <div className="space-y-2">
      <section className="menu-frame px-4 pt-5 pb-1">
        <div className="text-center">
          <h2 className="font-serif text-[1.375rem] font-black tracking-[0.08em]">候選餐廳（{kept.length}）</h2>
          {voting && (
            <p className="mt-0.5 text-xs text-fg-muted">否決額度 {voting.vetoesRemaining}/{VETO_QUOTA}（可收回）</p>
          )}
        </div>
        <ul className="mt-3">
          {listed.map((c, ci) => {
            const vetoedRow = Boolean(voting && isVetoed(c))
            return (
              <li key={c.restaurant_id} data-testid={vetoedRow ? 'vetoed-row' : 'candidate-row'}
                className={vetoedRow
                  ? 'flex animate-row-in flex-col gap-1.5 border-t-2 border-rule/60 px-1 py-3.5 text-fg-muted'
                  : 'flex animate-row-in flex-col gap-2 border-t-2 border-rule/60 px-1 py-3.5'}
                style={{ animationDelay: `${staggerMs(ci)}ms` }}>
                {vetoedRow && voting
                  ? <VetoedCandidateBody c={c} ci={ci} voting={voting} />
                  : <ActiveCandidateBody c={c} ci={ci} oddsKnown={oddsKnown}
                      percent={percentOf.get(c.restaurant_id)} decisive={decisive} voting={voting} picking={picking} />}
              </li>
            )
          })}
        </ul>
        <ExcludedCandidatesDetails excluded={excluded} />
      </section>
      {showGoogleAttribution && (
        <p className="text-center text-xs text-fg-muted">餐廳資料 Powered by Google</p>
      )}
      {rows.some(c => c.weight_breakdown.some(e => e.factor === 'weather')) && (
        <p className="text-center text-xs text-fg-muted">天氣資料 Open-Meteo.com（CC BY 4.0）</p>
      )}
    </div>
  )
}
