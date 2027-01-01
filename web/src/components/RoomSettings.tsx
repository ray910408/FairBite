import type { RoomSettingsWrites } from '../hooks/useRoomSettingsWrites'
import { EXPLORATION_OPTIONS } from '../lib/labels'
import { formatMealTime, nextMealSlot } from '../lib/mealTime'
import type { Room } from '../lib/types'
import { TimeWheel } from './TimeWheel'

const BINARY_OPTIONS = [[false, '關閉'], [true, '開啟']] as const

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
  const shownTime = () => draftHH && draftMM ? [draftHH, draftMM] : nextMealSlot()
  const [hh, mm] = shownTime()

  function pick(nextHH: string, nextMM: string) {
    setDraftHH(nextHH)
    setDraftMM(nextMM)
    settings.updateMealTime(`${nextHH}:${nextMM}`)
  }

  return (
    <section className="card animate-rise">
      <h2 className="mb-1 text-sm font-semibold text-fg-muted">用餐時間</h2>
      <p className="mb-3 text-xs text-fg-muted">{formatMealTime(editingCustom ? room.meal_time : null)}</p>
      <div className="space-y-2">
        <div className="segmented">
          <button type="button" className="min-h-11" aria-pressed={!editingCustom} disabled={searching}
            onClick={() => settings.saveMealTime(null)}>
            馬上出發
          </button>
          <button type="button" className="min-h-11" aria-pressed={editingCustom} disabled={searching}
            onClick={() => {
              if (editingCustom) return
              setEditingCustom(true)
              // 滾輪一打開就停在某個時刻，立刻存起來，畫面上的時間才是真的設定。
              // 按下才算：上次 render 算的刻度可能剛過，會被當成明天
              const [nowHH, nowMM] = shownTime()
              pick(nowHH, nowMM)
            }}>
            自訂時間
          </button>
        </div>
        {editingCustom && <TimeWheel hh={hh} mm={mm} disabled={searching} onChange={pick} />}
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
      <div className="segmented">
        {EXPLORATION_OPTIONS.map(([key, label]) => (
          <button key={key} type="button" className="min-h-11" aria-pressed={room.exploration === key} disabled={searching}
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
      <div className="segmented">
        {BINARY_OPTIONS.map(([optionValue, label]) => (
          <button key={label} type="button" className="min-h-11" aria-pressed={value === optionValue}
            aria-label={ariaPrefix ? `${ariaPrefix}${label}` : undefined}
            disabled={searching}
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
