import type { RoomSettingsWrites } from '../hooks/useRoomSettingsWrites'
import { EXPLORATION_OPTIONS } from '../lib/labels'
import { formatMealTime } from '../lib/mealTime'
import type { Room } from '../lib/types'

const SEGMENTED = 'divide-x divide-rule rounded-btn border border-rule'
const HOUR_OPTIONS = Array.from({ length: 24 }, (_, h) => String(h).padStart(2, '0'))
const MINUTE_OPTIONS = Array.from({ length: 12 }, (_, i) => String(i * 5).padStart(2, '0'))
const BINARY_OPTIONS = [[false, '關閉'], [true, '開啟']] as const

function segment(active: boolean) {
  return `min-h-11 text-sm font-semibold tracking-[0.1em] transition-colors duration-150 ${
    active ? 'bg-fg text-canvas' : 'text-fg enabled:hover:bg-brand-soft'}`
}

type SettingProps = { room: Room; searching: boolean; settings: RoomSettingsWrites }

export function RoomSettingsSummary({ room }: { room: Room }) {
  const exploration = EXPLORATION_OPTIONS.find(([k]) => k === room.exploration)
  return (
    <section className="card animate-rise space-y-1">
      <h2 className="text-sm font-semibold text-fg-muted">發起人的設定</h2>
      <p className="text-sm">
        <span className="whitespace-nowrap">用餐時間：{formatMealTime(room.meal_time)}</span>
        ・<span className="whitespace-nowrap">選店方向：{exploration?.[1]}</span>
        ・<span className="whitespace-nowrap">無障礙模式：{room.accessibility_mode ? '開啟' : '關閉'}</span>
        ・<span className="whitespace-nowrap">菜系過濾：{room.cuisine_filter ? '開啟' : '關閉'}</span>
      </p>
      <p className="text-xs text-fg-muted">{exploration?.[2]}</p>
      <p className="text-xs text-fg-muted">選店方向要等大家在這裡一起吃過幾次，才會看出差別</p>
      {room.accessibility_mode && (
        <p className="text-xs text-fg-muted">無障礙模式：排除 Google 標示入口沒有無障礙通道的店；沒有資料的店照常保留</p>
      )}
      {room.cuisine_filter && (
        <p className="text-xs text-fg-muted">菜系過濾：只保留符合成員菜系偏好的店；大家都沒選菜系時不會作用</p>
      )}
    </section>
  )
}

export function MealTimeSetting({ room, searching, settings }: SettingProps) {
  const { editingCustom, setEditingCustom, draftHH, setDraftHH, draftMM, setDraftMM } = settings
  return (
    <section className="card animate-rise">
      <h2 className="mb-1 text-sm font-semibold text-fg-muted">用餐時間</h2>
      <p className="mb-3 text-xs text-fg-muted">{formatMealTime(room.meal_time)}</p>
      <div className="space-y-2">
        <div className={`grid grid-cols-2 ${SEGMENTED}`}>
          <button type="button" aria-pressed={room.meal_time === null && !editingCustom}
            disabled={searching} className={segment(room.meal_time === null && !editingCustom)}
            onClick={() => settings.saveMealTime(null)}>
            馬上出發
          </button>
          <button type="button" aria-pressed={room.meal_time !== null || editingCustom}
            disabled={searching} className={segment(room.meal_time !== null || editingCustom)}
            onClick={() => {
              settings.cancelPendingMealTime()
              setEditingCustom(true)
            }}>
            自訂時間
          </button>
        </div>
        {(editingCustom || room.meal_time !== null) && (
          <div className="flex items-center gap-2">
            <select className="field flex-1" aria-label="用餐時間（時）" disabled={searching}
              value={draftHH} onChange={e => {
                const hh = e.target.value
                setDraftHH(hh)
                if (hh && draftMM) void settings.updateMealTime(`${hh}:${draftMM}`)
              }}>
              <option value="" disabled>時</option>
              {HOUR_OPTIONS.map(h => <option key={h} value={h}>{h}</option>)}
            </select>
            <span className="text-fg-muted">:</span>
            <select className="field flex-1" aria-label="用餐時間（分）" disabled={searching}
              value={draftMM} onChange={e => {
                const mm = e.target.value
                setDraftMM(mm)
                if (draftHH && mm) void settings.updateMealTime(`${draftHH}:${mm}`)
              }}>
              <option value="" disabled>分</option>
              {MINUTE_OPTIONS.map(m => <option key={m} value={m}>{m}</option>)}
            </select>
          </div>
        )}
      </div>
    </section>
  )
}

export function ExplorationSetting({ room, searching, settings }: SettingProps) {
  return (
    <section className="card animate-rise">
      <h2 className="mb-1 text-sm font-semibold text-fg-muted">選店方向</h2>
      <p className="mb-3 text-xs text-fg-muted">
        {EXPLORATION_OPTIONS.find(([k]) => k === room.exploration)?.[2]}
      </p>
      <p className="mb-3 text-xs text-fg-muted">要等大家在這裡一起吃過幾次，才會看出差別</p>
      <div className={`grid grid-cols-3 ${SEGMENTED}`}>
        {EXPLORATION_OPTIONS.map(([key, label]) => (
          <button key={key} type="button" aria-pressed={room.exploration === key} disabled={searching}
            className={segment(room.exploration === key)}
            onClick={() => settings.saveRoomSetting({ exploration: key }, '選店方向更新失敗')}>
            {label}
          </button>
        ))}
      </div>
    </section>
  )
}

function BinaryToggleSetting({ title, description, value, searching, ariaPrefix, onSelect }: {
  title: string
  description: string
  value: boolean
  searching: boolean
  ariaPrefix?: string
  onSelect: (next: boolean) => void
}) {
  return (
    <section className="card animate-rise">
      <h2 className="mb-1 text-sm font-semibold text-fg-muted">{title}</h2>
      <p className="mb-3 text-xs text-fg-muted">{description}</p>
      <div className={`grid grid-cols-2 ${SEGMENTED}`}>
        {BINARY_OPTIONS.map(([optionValue, label]) => (
          <button key={label} type="button" aria-pressed={value === optionValue}
            aria-label={ariaPrefix ? `${ariaPrefix}${label}` : undefined}
            disabled={searching} className={segment(value === optionValue)}
            onClick={() => onSelect(optionValue)}>
            {label}
          </button>
        ))}
      </div>
    </section>
  )
}

export function CuisineFilterSetting({ room, searching, settings }: SettingProps) {
  return (
    <BinaryToggleSetting
      title="菜系過濾"
      description="開啟後只保留符合成員菜系偏好的店；大家都沒選菜系時不會作用"
      value={room.cuisine_filter}
      searching={searching}
      onSelect={value => settings.saveRoomSetting({ cuisine_filter: value }, '菜系過濾更新失敗')}
    />
  )
}

export function AccessibilityModeSetting({ room, searching, settings }: SettingProps) {
  return (
    <BinaryToggleSetting
      title="無障礙模式"
      description="開啟後排除 Google 標示入口沒有無障礙通道的店；沒有資料的店照常保留"
      value={room.accessibility_mode}
      searching={searching}
      ariaPrefix="無障礙模式"
      onSelect={value => settings.saveRoomSetting({ accessibility_mode: value }, '無障礙模式更新失敗')}
    />
  )
}
