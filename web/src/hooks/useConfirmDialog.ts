import { useRef, useState, type MouseEvent } from 'react'

// 站內確認框（取代原生 confirm()）：清掉全房資料的動作先講後果
export type ConfirmAsk = { title: string; body: string; confirmLabel: string; onConfirm: () => Promise<void> }

// 房間頁站內確認框的開關：開框時記下觸發的按鈕，closeConfirm 關框後把焦點還給它。
// setConfirmAsk 是 useState 原生的 setter（identity 穩定，可放進 effect 的 deps）：換階段、
// 退房框要開時直接 setConfirmAsk(null) 收框，不還焦點
export function useConfirmDialog() {
  const [confirmAsk, setConfirmAsk] = useState<ConfirmAsk | null>(null)
  const confirmTriggerRef = useRef<HTMLElement | null>(null)

  function askConfirm(e: MouseEvent<HTMLElement>, ask: ConfirmAsk) {
    confirmTriggerRef.current = e.currentTarget
    setConfirmAsk(ask)
  }

  function closeConfirm() {
    setConfirmAsk(null)
    // 同 closeLeave：背景 inert 要等這次 commit 移除，焦點才回得去觸發的按鈕。
    // preventScroll：觸發鈕剛被按過、一定在畫面上；它在底部操作列時正好落在 html 的 scroll-padding 區，
    // 瀏覽器會當它被遮住而把整頁往下捲
    requestAnimationFrame(() => confirmTriggerRef.current?.focus({ preventScroll: true }))
  }

  return { confirmAsk, setConfirmAsk, askConfirm, closeConfirm }
}
