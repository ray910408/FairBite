import { useState } from 'react'
import { useConditionsController } from '../hooks/useConditionsController'
import { ACTION_BAR } from '../lib/actionBar'
import { budgetTierLabel, CUISINE_OPTIONS, DIETARY_OPTIONS, TRANSPORT_LABELS } from '../lib/labels'
import type { MemberRow } from '../lib/types'
import { Alert, Check } from './icons'

const TRANSPORTS = Object.entries(TRANSPORT_LABELS) as [MemberRow['transport'], string][]
const CUSTOM_PREFIX = 'custom:'
const CUSTOM_MAX = 10

function toggleItem(list: string[], value: string): string[] {
  return list.includes(value) ? list.filter(x => x !== value) : [...list, value]
}

function CuisinePickerSection({ cuisines, frozen, customError, setCustomError, onSave }: {
  cuisines: string[]
  frozen: boolean
  customError: string
  setCustomError: (msg: string) => void
  onSave: (patch: Partial<MemberRow>) => void
}) {
  const [customDraft, setCustomDraft] = useState('')
  const custom = cuisines.find(c => c.startsWith(CUSTOM_PREFIX))?.slice(CUSTOM_PREFIX.length)

  function addCustom(e: React.FormEvent) {
    e.preventDefault()
    const text = customDraft.replace(/[\s\p{Cc}]+/gu, ' ').trim()
    if (!text || frozen) return
    if (Array.from(text).length > CUSTOM_MAX) return setCustomError(`自訂菜系最多 ${CUSTOM_MAX} 個字`)
    if (DIETARY_OPTIONS.some(([, label]) => label === text)) return setCustomError(`${text}是飲食禁忌，請勾下方的「${text}」`)
    const preset = CUISINE_OPTIONS.find(([, label]) => label === text)?.[0]
    let nextCuisines: string[]
    if (preset) {
      nextCuisines = cuisines.includes(preset) ? cuisines : [...cuisines, preset]
    } else {
      nextCuisines = [...cuisines, CUSTOM_PREFIX + text]
    }
    onSave({ cuisines: nextCuisines })
    setCustomDraft('')
  }

  return (
    <div role="group" aria-labelledby="cuisine-label">
      <span id="cuisine-label" className="label">料理偏好</span>
      <div className="mt-2 grid grid-cols-[repeat(auto-fill,minmax(4rem,1fr))] gap-2">
        {CUISINE_OPTIONS.map(([v, label]) => (
          <button key={v} type="button" aria-pressed={cuisines.includes(v)} disabled={frozen}
            className={`chip justify-center px-2 ${cuisines.includes(v)
              ? 'border-brand bg-brand-fill text-on-brand hover:bg-brand-fill-hover' : ''}`}
            onClick={() => onSave({ cuisines: toggleItem(cuisines, v) })}>{label}</button>
        ))}
      </div>
      {custom ? (
        <div className="mt-2 flex items-center gap-2">
          <span className="chip min-w-0 flex-1 border-brand bg-brand-fill wrap-anywhere text-on-brand hover:bg-brand-fill">
            {custom}
          </span>
          <button type="button" className="btn btn-quiet shrink-0 px-3 text-sm" aria-label={`移除 ${custom}`}
            disabled={frozen}
            onClick={() => onSave({ cuisines: cuisines.filter(c => !c.startsWith(CUSTOM_PREFIX)) })}>移除</button>
        </div>
      ) : (
        <form className="mt-2 flex gap-2" onSubmit={addCustom}>
          <input className="field min-w-0 flex-1" aria-label="其他想吃的菜系" placeholder="選單沒有的？例：泰式"
            maxLength={CUSTOM_MAX * 2} autoComplete="off" disabled={frozen}
            value={customDraft} onChange={e => { setCustomDraft(e.target.value); setCustomError('') }} />
          <button type="submit" className="btn btn-quiet shrink-0" disabled={frozen}>加入</button>
        </form>
      )}
      {customError && <p role="alert" className="mt-1 text-sm text-danger">{customError}</p>}
    </div>
  )
}

function RangeConditionsSection({ form, frozen, onSave }: {
  form: MemberRow; frozen: boolean; onSave: (patch: Partial<MemberRow>) => void
}) {
  return (
    <>
      <label className="block space-y-1">
        <span className="flex items-baseline justify-between">
          <span className="label">距離偏好</span>
          <span className="font-mono text-sm font-semibold text-brand">{form.max_distance_m} 公尺</span>
        </span>
        <input type="range" min={300} max={3000} step={100} className="h-6 w-full"
          disabled={frozen} value={form.max_distance_m}
          onChange={e => onSave({ max_distance_m: +e.target.value })} />
      </label>

      <div role="group" aria-labelledby="transport-label">
        <span id="transport-label" className="label">交通方式</span>
        <div className="mt-2 flex flex-wrap gap-2">
          {TRANSPORTS.map(([v, label]) => (
            <button key={v} type="button" aria-pressed={form.transport === v} disabled={frozen}
              className={`chip flex-1 justify-center whitespace-nowrap ${form.transport === v
                ? 'border-brand bg-brand-fill text-on-brand hover:bg-brand-fill-hover' : ''}`}
              onClick={() => onSave({ transport: v })}>{label}</button>
          ))}
        </div>
      </div>

      <label className="block space-y-1">
        <span className="flex items-baseline justify-between">
          <span className="label">價位偏好</span>
          <span className="text-sm font-semibold text-brand">{budgetTierLabel(form.budget_max)}</span>
        </span>
        <span className="block text-xs text-fg-muted">偏好刻度 {form.budget_max}</span>
        <input type="range" min={100} max={1600} step={100} className="h-6 w-full"
          disabled={frozen} value={form.budget_max}
          onChange={e => onSave({ budget_max: +e.target.value })} />
        <span className="block text-xs text-fg-muted">Google 提供粗略價位層級，不保證每人實際 TWD 價格。</span>
      </label>

      <label className="block space-y-1">
        <span className="flex items-baseline justify-between">
          <span className="label">Google 評分偏好</span>
          <span className="font-mono text-sm font-semibold text-brand">
            {form.rating_pref > 0 ? `★ ${form.rating_pref.toFixed(1)}` : '不在意'}
          </span>
        </span>
        <input type="range" min={0} max={5} step={0.1} className="h-6 w-full"
          disabled={frozen} value={form.rating_pref}
          onChange={e => onSave({ rating_pref: +e.target.value })} />
        <span className="block text-xs text-fg-muted">
          取有選的人的平均：Google 評分高於平均的店加權、低於的降權，不會排除。拉到 0 是不在意。
        </span>
      </label>
    </>
  )
}

export default function ConditionsForm({ me, isHost, searchVersion, disabled = false, onFlushAvailable, onAddCuisinesAvailable }: {
  me: MemberRow
  isHost: boolean
  searchVersion: number
  disabled?: boolean
  onFlushAvailable?: (flush: (() => Promise<boolean>) | null) => void
  onAddCuisinesAvailable?: (add: ((cuisines: string[]) => boolean) | null) => void
}) {
  const { form, frozen, saveError, customError, setCustomError, save, toggleReady } =
    useConditionsController({ me, isHost, searchVersion, disabled, onFlushAvailable, onAddCuisinesAvailable })

  return (
    <>
      <div className="card animate-rise space-y-5">
        <h2 className="text-base font-semibold">我的條件</h2>
        {saveError && (
          <p role="alert" className="banner bg-danger-soft text-danger">
            <Alert className="h-5 w-5 shrink-0" />
            <span>{saveError}</span>
          </p>
        )}
        <RangeConditionsSection form={form} frozen={frozen} onSave={save} />
        <CuisinePickerSection cuisines={form.cuisines} frozen={frozen}
          customError={customError} setCustomError={setCustomError} onSave={save} />
        <div role="group" aria-labelledby="dietary-label">
          <span id="dietary-label" className="label">飲食禁忌</span>
          <p className="mt-0.5 text-xs text-fg-muted">硬性排除：不符合的店不會出現在轉盤上</p>
          <div className="mt-2 grid grid-cols-[repeat(auto-fill,minmax(4rem,1fr))] gap-2">
            {DIETARY_OPTIONS.map(([v, label]) => (
              <button key={v} type="button" aria-pressed={form.dietary.includes(v)} disabled={frozen}
                className={`chip justify-center px-2 ${form.dietary.includes(v)
                  ? 'border-danger bg-danger text-on-danger hover:bg-danger' : ''}`}
                onClick={() => save({ dietary: toggleItem(form.dietary, v) })}>{label}</button>
            ))}
          </div>
        </div>
      </div>
      {!isHost && (
        <div data-action-bar className={ACTION_BAR}>
          <button type="button" aria-pressed={form.ready} disabled={disabled}
            className={`btn w-full ${form.ready ? 'bg-ok text-on-ok hover:bg-ok/90' : 'btn-primary'}`}
            onClick={() => void toggleReady()}>
            {form.ready && <Check className="h-5 w-5" />}
            {form.ready ? '已準備（點擊取消）' : '我準備好了'}
          </button>
        </div>
      )}
    </>
  )
}
