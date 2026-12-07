import { useEffect, useRef, type Dispatch, type SetStateAction } from 'react'
import { scrollBehavior } from '../lib/scrollBehavior'
import { loadSeenStage, saveSeenStage } from '../lib/seenStage'
import type { Room } from '../lib/types'

const LIST_STAGES = new Set<string>(['candidates', 'shortlisting', 'voting'])
const EXHAUSTED_NOTICE = '候選已經全部排除（或都打烊了），回到準備階段：可以放寬條件或換地點後重新搜尋'

function nextStageWarning(current: string, exhausted: boolean): string {
  if (exhausted) return EXHAUSTED_NOTICE
  return current === EXHAUSTED_NOTICE ? '' : current
}

function alignStageViewport(stage: HTMLDivElement, heading: HTMLHeadingElement | null, sameList: boolean) {
  // 量 sticky 標頭的實際底緣（320px 時印章會換行、標頭變高），不靠固定的 scroll-margin
  const headerBottom = document.querySelector('header')?.getBoundingClientRect().bottom ?? 0
  const hidden = stage.getBoundingClientRect().top - headerBottom
  // 留 16px（同 main 的 p-4），不貼著標頭的雙線
  if (!sameList && hidden < 0) scrollBy({ top: hidden - 16, behavior: scrollBehavior() })
  // 排到 rAF 才看焦點：上面關掉的確認框要等下一次 commit 才卸載、背景也那時才解除 inert，
  // 同步檢查時焦點還在框裡，卸載後掉回 body 就沒人接手
  requestAnimationFrame(() => {
    if (document.activeElement === document.body) heading?.focus({ preventScroll: true })
  })
}

// 房間換階段時的畫面交接：回傳的 stageRef 掛在階段區塊、stageHeadingRef 掛在階段標題。
// 兩個 setter 都要傳 useState 原生的（identity 穩定）：它們在 effect 的 deps 裡，換成每次 render 新建的函式
// 會讓這段每次 render 都重跑
export function useStageTransition(id: string, room: Room | null, { setActionWarning, setConfirmAsk }: {
  setActionWarning: Dispatch<SetStateAction<string>>
  setConfirmAsk: (ask: null) => void
}) {
  const stageRef = useRef<HTMLDivElement>(null)
  const stageHeadingRef = useRef<HTMLHeadingElement>(null)
  const shownStatus = useRef<Room['status'] | undefined>(undefined)
  const shownVersion = useRef<number | undefined>(undefined)
  const status = room?.status
  const searchVersion = room?.search_version

  useEffect(() => {
    // 剛掛載（重整、重開分頁）時沒有上一個階段：拿這台裝置記下的來比，排光後才回來的成員也看得到原因
    const fresh = shownStatus.current === undefined
    const seen = fresh ? loadSeenStage(id) : undefined
    const prev = fresh ? seen?.status : shownStatus.current
    const prevVersion = fresh ? seen?.searchVersion : shownVersion.current
    shownStatus.current = status
    shownVersion.current = searchVersion
    if (!status) return
    saveSeenStage(id, status, searchVersion)
    if (!prev || prev === status) return
    // pending 回 lobby 只有一條路：重轉／確認時候選排光（pending.go resetExhaustedBatch）。
    // search_version 每次進 lobby 和換地點各 +1、搜尋不加，剛好 +1 才代表最後一次回 lobby 是排光。
    const exhausted = prev === 'pending' && status === 'lobby' && searchVersion === (prevVersion ?? NaN) + 1
    setActionWarning(w => nextStageWarning(w, exhausted))
    setConfirmAsk(null) // 開框時看到的後果已經不是現在這一步了
    if (fresh || !stageRef.current) return // 剛載入的頁面只補說明，不捲到階段開頭、不搶焦點
    // 候選出爐／初選／投票之間是同一份清單換按鈕：別人推進階段時不拉走正在讀第幾家的人
    const sameList = LIST_STAGES.has(prev) && LIST_STAGES.has(status)
    alignStageViewport(stageRef.current, stageHeadingRef.current, sameList)
  }, [status, searchVersion, id, setActionWarning, setConfirmAsk])

  return { stageRef, stageHeadingRef }
}
