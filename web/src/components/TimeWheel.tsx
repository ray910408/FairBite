import { useEffect, useEffectEvent, useId, useLayoutEffect, useRef } from 'react'
import { scrollBehavior } from '../lib/scrollBehavior'

const HOURS = Array.from({ length: 24 }, (_, h) => String(h).padStart(2, '0'))
const MINUTES = Array.from({ length: 12 }, (_, i) => String(i * 5).padStart(2, '0'))
// 不用 scrollend：較舊的 Safari 沒有。捲動事件停這麼久就算停下
const SETTLE_MS = 120

// 列高跟著根字級變，從可捲距離反推；不量列本身，它的外框會被傾斜改掉
const rowHeight = (el: HTMLElement) => (el.scrollHeight - el.clientHeight) / (el.childElementCount - 1)

// 一欄滾輪：每列是原生 radio，點選、方向鍵與報讀器照原生；捲動停下時選中間那列。傾斜與淡出在 index.css 的 .wheel-row
function WheelColumn({ label, options, value, disabled, onChange }: {
  label: string
  options: string[]
  value: string
  disabled: boolean
  onChange: (value: string) => void
}) {
  const name = useId()
  const ref = useRef<HTMLDivElement>(null)
  const mounted = useRef(false)
  const index = options.indexOf(value)

  useLayoutEffect(() => {
    const el = ref.current
    if (!el || index < 0) return
    const row = rowHeight(el)
    // 值是使用者捲出來的話已經在中間，再捲一次會和手指或慣性搶
    if (Math.round(el.scrollTop / row) !== index) {
      el.scrollTo({ top: index * row, behavior: mounted.current ? scrollBehavior() : 'auto' })
    }
    mounted.current = true
  }, [index])

  // 兩欄可能同時在轉：停下時要讀最新的 props，不能用掛上監聽那次 render 的
  const settle = useEffectEvent((el: HTMLElement) => {
    const next = options[Math.round(el.scrollTop / rowHeight(el))]
    if (!disabled && next !== undefined && next !== value) onChange(next)
  })

  useEffect(() => {
    const el = ref.current
    if (!el) return
    let timer: ReturnType<typeof setTimeout> | undefined
    const onScroll = () => {
      clearTimeout(timer)
      timer = setTimeout(() => settle(el), SETTLE_MS)
    }
    el.addEventListener('scroll', onScroll, { passive: true })
    return () => {
      clearTimeout(timer)
      el.removeEventListener('scroll', onScroll)
    }
  }, [])

  return (
    <div ref={ref} role="radiogroup" aria-label={label}
      className={`wheel-column ${disabled ? 'overflow-y-hidden' : 'overflow-y-auto'}`}>
      {options.map(option => (
        <label key={option} className="wheel-row">
          <input type="radio" name={name} value={option} checked={option === value} disabled={disabled}
            className="absolute inset-0 appearance-none rounded-btn enabled:cursor-pointer"
            onChange={() => onChange(option)} />
          {option}
        </label>
      ))}
    </div>
  )
}

export function TimeWheel({ hh, mm, disabled, onChange }: {
  hh: string
  mm: string
  disabled: boolean
  onChange: (hh: string, mm: string) => void
}) {
  // 兩欄幾乎同時停下時，第二欄的 onChange 早於重繪；從 props 拿另一欄會拿到舊值，把第一欄剛選的蓋掉
  const latest = useRef({ hh, mm })
  useLayoutEffect(() => { latest.current = { hh, mm } }, [hh, mm])

  function pick(part: { hh?: string; mm?: string }) {
    latest.current = { ...latest.current, ...part }
    onChange(latest.current.hh, latest.current.mm)
  }

  return (
    <div className={`relative flex items-center justify-center gap-2 ${disabled ? 'opacity-50' : ''}`}>
      <div aria-hidden="true" className="absolute h-11 w-48 rounded-btn bg-brand-soft" />
      <WheelColumn label="用餐時間（時）" options={HOURS} value={hh} disabled={disabled}
        onChange={next => pick({ hh: next })} />
      <span aria-hidden="true" className="relative text-xl font-semibold">:</span>
      <WheelColumn label="用餐時間（分）" options={MINUTES} value={mm} disabled={disabled}
        onChange={next => pick({ mm: next })} />
    </div>
  )
}
