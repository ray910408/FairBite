import { useCallback, useEffect, useMemo, useRef, useState, type RefObject } from 'react'
import { Link, useLocation, useNavigate } from 'react-router-dom'
import { useLeaveDialog } from '../hooks/useLeaveDialog'
import { formatDay, groupByMonth, knownCuisineLabels, summarize, trendRatings, type FootprintRow } from '../lib/footprint'
import type { LeaveTarget } from '../lib/roomMembership'
import { supabase } from '../lib/supabase'
import { Chevron, Logo, Spinner, Star } from '../components/icons'
import { LeaveConfirm, LeaveRoomsBody } from '../components/LeaveConfirm'
import StarRow from '../components/StarRow'
import { ThemeMenu } from '../components/ThemeMenu'
import TrendChart from '../components/TrendChart'

// 足跡頁（spec 2026-08-14）：同席紀錄的個人視圖。單一查詢直讀 Supabase
//（RLS 只回自己的列），統計全在前端現算；補評成功只更新本地列，不 refetch。
type LoadState =
  | { phase: 'loading' }
  | { phase: 'error' }
  | { phase: 'ready'; rows: FootprintRow[]; total: number }

// 模組層常數：非 ready 時 useMemo 的依賴才不會每次 render 都換新陣列
const NO_ROWS: FootprintRow[] = []
const STAR_LEVELS = [1, 2, 3, 4, 5] as const

function RatingStars({ rating }: { rating: number }) {
  return (
    <span role="img" aria-label={`已評 ${rating} 顆星`}
      className="flex shrink-0 items-center gap-0.5 text-brand">
      {STAR_LEVELS.map(level => (
        <Star key={level} className="h-4 w-4" filled={level <= rating} />
      ))}
    </span>
  )
}

function HistorySummaryCard({ summary, shownCount, total }: {
  summary: ReturnType<typeof summarize>
  shownCount: number
  total: number
}) {
  return (
    <section className="card animate-rise space-y-3">
      <h1 className="text-2xl font-bold tracking-tight">足跡</h1>
      <div>
        <p className="text-3xl font-bold">
          {summary.total} <span className="text-base font-semibold">餐</span>
        </p>
        <p className="text-sm text-fg-muted">
          已評 {summary.ratedCount} 筆
          {summary.avgRating !== null && ` · 平均 ${summary.avgRating.toFixed(1)} ★`}
        </p>
        {shownCount < total && (
          <p className="mt-1 text-xs text-fg-muted">
            總餐數為全部紀錄；其餘統計依最近 {shownCount} 筆
          </p>
        )}
      </div>
      {summary.cuisineTop.length > 0 && (
        <div className="space-y-1">
          <h2 className="text-sm font-semibold text-fg-muted">常吃菜系</h2>
          {summary.cuisineTop.map(([label, n]) => (
            <div key={label} className="flex items-center gap-2 text-sm">
              <span className="w-12 shrink-0">{label}</span>
              <div className="h-2 flex-1 bg-brand-soft">
                <div className="h-2 bg-brand"
                  style={{ width: `${(n / summary.cuisineTop[0][1]) * 100}%` }} />
              </div>
              <span className="w-6 shrink-0 text-right text-xs text-fg-muted">{n}</span>
            </div>
          ))}
        </div>
      )}
    </section>
  )
}

function HistoryMonthSection({ label, rows, expandedId, expandedLiRef, onExpand, onRated }: {
  label: string
  rows: FootprintRow[]
  expandedId: string | null
  expandedLiRef: RefObject<HTMLLIElement | null>
  onExpand: (id: string) => void
  onRated: (id: string, rating: number) => void
}) {
  return (
    <section className="space-y-1">
      <h2 className="text-sm font-semibold text-fg-muted">{label}</h2>
      <ul className="divide-y divide-border">
        {rows.map(r => (
          <li key={r.id} tabIndex={-1}
            ref={r.id === expandedId ? expandedLiRef : undefined}
            className="space-y-2 py-3">
            <div className="flex items-center justify-between gap-2">
              <div className="min-w-0">
                <p className="truncate font-semibold">
                  {r.restaurants?.name ?? '（餐廳已下架）'}
                </p>
                <div className="mt-0.5 flex flex-wrap items-center gap-1 text-xs text-fg-muted">
                  <span>{formatDay(r.decided_at)}</span>
                  {knownCuisineLabels(r.restaurants?.cuisine_tags ?? [])
                    .slice(0, 3).map(cuisineLabel => (
                      <span key={cuisineLabel} className="rounded-btn bg-brand-soft px-2 py-0.5">
                        {cuisineLabel}
                      </span>
                    ))}
                </div>
              </div>
              {r.rating !== null && <RatingStars rating={r.rating} />}
            </div>
            {/* 未評列：預設收合為「補評」chip，點擊才展開（design review D4——
                推翻 grilled「免展開」：積壓多筆時整頁會變待辦清單；
                .chip 是既有可點篩選元件 class，44px 觸控目標內建） */}
            {r.rating === null && (
              expandedId === r.id ? (
                <div role="group" aria-label={`補評《${r.restaurants?.name ?? '這一餐'}》`}>
                  <StarRow historyId={r.id} onRated={n => onRated(r.id, n)} />
                </div>
              ) : (
                <button type="button" className="chip text-fg-muted" onClick={() => onExpand(r.id)}>
                  尚未評分 · 補評
                </button>
              )
            )}
          </li>
        ))}
      </ul>
    </section>
  )
}

function HistoryLeaveDialog({ target, onClose }: { target: LeaveTarget; onClose: () => void }) {
  const rooms = target.kind === 'rooms' ? target.rooms : []
  // 按鈕在 320px 一律直排。「回到房間」補上 ADR-0007 說的不經首頁入口；
  // 多房時改掛在各房區塊內（LeaveRoomsBody），不替使用者猜要回哪一間
  return (
    <LeaveConfirm title="回首頁會退出聚餐" onClose={onClose}
      actions={<>
        {rooms.length === 1 && (
          <Link to={`/room/${rooms[0].id}`} className="btn btn-primary w-full">回到聚餐</Link>
        )}
        <button type="button" autoFocus className="btn btn-quiet w-full" onClick={onClose}>取消</button>
        {/* 使用者在這裡已經看過後果：帶旗標過去讓 HomePage mount 直接退房，不再問第二次 */}
        <Link to="/" state={{ leaveConfirmed: true }}
          className="btn w-full bg-danger text-on-danger">仍要回首頁</Link>
      </>}>
      <LeaveRoomsBody target={target} />
    </LeaveConfirm>
  )
}

function HistoryHeader({ leaveChecking, askLeave }: {
  leaveChecking: boolean
  askLeave: (e: React.MouseEvent<HTMLAnchorElement>) => void
}) {
  const navigate = useNavigate()
  // 從房間頁點進來的（RoomHeader）：「回首頁」等於離席，要另給一條回房間的路
  const fromRoom = Boolean((useLocation().state as { fromRoom?: boolean } | null)?.fromRoom)
  return (
    <header className="sticky top-0 z-20 bg-canvas/85 backdrop-blur">
      {/* 標題不折行：系統字級再加特大時並排不下，「回首頁」換到下一列並靠右（同首頁標頭） */}
      <div className="mx-auto flex w-full max-w-md flex-wrap items-center justify-between gap-y-1 px-4 pt-4">
        {fromRoom ? (
          <button type="button" className="btn btn-quiet min-h-11 w-11 px-0" aria-label="回上一步" onClick={() => navigate(-1)}>
            <Chevron className="h-5 w-5 rotate-90" />
          </button>
        ) : (
          <div className="flex items-center gap-2">
            <Logo className="h-8 w-8" />
            <span className="font-serif text-lg font-black tracking-[0.12em] whitespace-nowrap sm:text-xl">今天吃什麼</span>
          </div>
        )}
        {/* 一律攔下當場查（ADR-0007）；查到真的沒房才放行導覽 */}
        <div className="ml-auto flex items-center gap-1">
          <ThemeMenu />
          <Link to="/" className="btn btn-quiet min-h-11 px-3 text-sm"
            aria-busy={leaveChecking} onClick={askLeave}>回首頁</Link>
        </div>
      </div>
      <div className="mx-auto w-full max-w-md px-4">
        <div className="double-rule mt-4" />
      </div>
    </header>
  )
}

function HistoryStatusView({ phase, leaveChecking, onRetry, onLeave }: {
  phase: 'loading' | 'error' | 'empty'
  leaveChecking: boolean
  onRetry: () => void
  onLeave: (e: React.MouseEvent<HTMLAnchorElement>) => void
}) {
  if (phase === 'loading') {
    return (
      <div className="flex flex-col items-center gap-3 p-8 text-fg-muted">
        <Spinner className="h-7 w-7 text-brand" />
        <p className="text-sm">載入中…</p>
      </div>
    )
  }
  if (phase === 'error') {
    return (
      <section className="card space-y-3 text-center">
        <p role="alert" className="text-sm text-danger">足跡載入失敗</p>
        <button type="button" className="btn btn-quiet min-h-11 px-4 text-sm" onClick={onRetry}>重試</button>
      </section>
    )
  }
  return (
    <section className="card animate-rise space-y-3 text-center">
      <Logo className="mx-auto h-12 w-12 opacity-60" />
      <p className="text-sm font-semibold">還沒有足跡</p>
      <p className="text-sm text-fg-muted">開一場聚餐決策，定案後這裡就會留下紀錄。</p>
      <Link to="/" className="btn btn-primary min-h-11 px-4 text-sm"
        aria-busy={leaveChecking} onClick={onLeave}>回首頁開一場</Link>
    </section>
  )
}

export default function HistoryPage() {
  const [state, setState] = useState<LoadState>({ phase: 'loading' })
  // 未評列補評 chip 的展開狀態（一次一列，design review D4）
  const [expandedId, setExpandedId] = useState<string | null>(null)
  // 足跡頁也是「房內可達頁」：回首頁＝離席（ADR-0007），離開前要問
  const { leaveDialog, leaveChecking, askLeave, closeLeave } = useLeaveDialog()
  const expandedLiRef = useRef<HTMLLIElement | null>(null)
  const requestGen = useRef(0)

  const invalidateRequests = useCallback(() => {
    requestGen.current++
  }, [])

  const load = useCallback(async () => {
    const request = ++requestGen.current
    setState({ phase: 'loading' })
    const { data, error, count } = await supabase.from('dining_history')
      .select('id, decided_at, rating, restaurants(name, cuisine_tags)', { count: 'exact' })
      .order('decided_at', { ascending: false })
      .limit(500)
    if (request !== requestGen.current) return
    if (error) setState({ phase: 'error' })
    else {
      const rows = data ?? []
      setState({ phase: 'ready', rows, total: count ?? rows.length })
    }
  }, [])

  useEffect(() => {
    void load()
    return invalidateRequests
  }, [load, invalidateRequests])

  const onExpand = useCallback((id: string) => {
    setExpandedId(id)
    requestAnimationFrame(() =>
      expandedLiRef.current?.querySelector<HTMLButtonElement>('button')?.focus())
  }, [])

  const onRated = useCallback((id: string, n: number) => {
    setState(prev => prev.phase === 'ready'
      ? { ...prev, rows: prev.rows.map(r => r.id === id ? { ...r, rating: n } : r) }
      : prev)
    const li = expandedLiRef.current
    setExpandedId(null)
    requestAnimationFrame(() => li?.focus())
  }, [])

  const rows = state.phase === 'ready' ? state.rows : NO_ROWS
  const total = state.phase === 'ready' ? state.total : 0
  const summary = useMemo(() => summarize(rows, total), [rows, total])
  const ratings = useMemo(() => trendRatings(rows), [rows])
  const groups = useMemo(() => groupByMonth(rows), [rows])

  return (
    <>
      <div className="min-h-screen" inert={!!leaveDialog}>
        <HistoryHeader leaveChecking={leaveChecking} askLeave={askLeave} />
        <main className="mx-auto w-full max-w-md space-y-4 p-4">
          {state.phase !== 'ready' && (
            <HistoryStatusView phase={state.phase} leaveChecking={leaveChecking}
              onRetry={() => { void load() }} onLeave={askLeave} />
          )}
          {state.phase === 'ready' && total === 0 && (
            <HistoryStatusView phase="empty" leaveChecking={leaveChecking}
              onRetry={() => { void load() }} onLeave={askLeave} />
          )}
          {state.phase === 'ready' && total > 0 && (
            <>
              <HistorySummaryCard summary={summary} shownCount={rows.length} total={total} />
              {ratings.length >= 2 && (
                <section className="space-y-2">
                  <h2 className="text-sm font-semibold text-fg-muted">
                    評分走勢（最近 {ratings.length} 筆實評）
                  </h2>
                  <TrendChart ratings={ratings} />
                </section>
              )}
              {groups.map(g => (
                <HistoryMonthSection key={g.label} label={g.label} rows={g.rows}
                  expandedId={expandedId} expandedLiRef={expandedLiRef} onExpand={onExpand} onRated={onRated} />
              ))}
              {rows.length < total && (
                <p className="text-center text-xs text-fg-muted">僅顯示最近 {rows.length} 筆</p>
              )}
            </>
          )}
        </main>
      </div>
      {leaveDialog && <HistoryLeaveDialog target={leaveDialog} onClose={closeLeave} />}
    </>
  )
}
