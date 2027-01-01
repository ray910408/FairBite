import { useEffect, useEffectEvent, useId, useLayoutEffect, useRef } from 'react'
import { scrollBehavior } from '../lib/scrollBehavior'

const HOURS = Array.from({ length: 24 }, (_, h) => String(h).padStart(2, '0'))
const MINUTES = Array.from({ length: 12 }, (_, i) => String(i * 5).padStart(2, '0'))

// 列高跟著根字級變，從可捲距離反推（offsetHeight 會捨入成整數）
const rowHeight = (el: HTMLElement) => (el.scrollHeight - el.clientHeight) / (el.childElementCount - 1)

// 一欄滾輪：每列是原生 radio，點選、方向鍵與報讀器照原生；捲到哪列就立刻選哪列，
// 不等停下：等待期間按搜尋，會用到舊的時間。傾斜與淡出在 index.css 的 .wheel-row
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
  // 程式正在捲去的那列；途中經過的列不算選取
  const target = useRef<number | null>(null)
  // 使用者剛捲到的值：已經在手指下，不必再捲一次去和慣性搶
  const scrolledTo = useRef<string | null>(null)
  const index = options.indexOf(value)

  useLayoutEffect(() => {
    const el = ref.current
    if (!el || index < 0) return
    const row = rowHeight(el)
    const settled = target.current === null && Math.round(el.scrollTop / row) === index
    if (scrolledTo.current !== value && !settled) {
      const behavior = mounted.current ? scrollBehavior() : 'auto'
      target.current = behavior === 'smooth' ? index : null // 瞬間到位沒有途中的列
      el.scrollTo({ top: index * row, behavior })
    }
    scrolledTo.current = null
    mounted.current = true
  }, [index, value, disabled])

  const selectCentred = useEffectEvent((el: HTMLElement) => {
    const centred = Math.round(el.scrollTop / rowHeight(el))
    if (target.current !== null) {
      if (centred === target.current) target.current = null
      return
    }
    const next = options[centred]
    if (disabled || next === undefined || next === value) return
    scrolledTo.current = next
    onChange(next)
  })

  useEffect(() => {
    const el = ref.current
    if (!el) return
    const onScroll = () => selectCentred(el)
    // 使用者中途接手，程式的捲動就被瀏覽器取消，之後的捲動都是使用者的
    const takeOver = () => { target.current = null }
    el.addEventListener('scroll', onScroll, { passive: true })
    el.addEventListener('wheel', takeOver, { passive: true })
    el.addEventListener('touchstart', takeOver, { passive: true })
    return () => {
      el.removeEventListener('scroll', onScroll)
      el.removeEventListener('wheel', takeOver)
      el.removeEventListener('touchstart', takeOver)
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
          <span>{option}</span>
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
  // 兩欄同時在捲時，第二欄的 onChange 早於重繪；從 props 拿另一欄會拿到舊值，把第一欄剛選的蓋掉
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
