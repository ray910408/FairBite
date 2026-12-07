import { useEffect, useRef, useState } from 'react'
import { ACTION_BAR } from '../lib/actionBar'
import { supabase } from '../lib/supabase'
import type { MemberRow } from '../lib/types'
import { budgetTierLabel, CUISINE_OPTIONS, DIETARY_OPTIONS, TRANSPORT_LABELS } from '../lib/labels'
import { Alert, Check } from './icons'

const TRANSPORTS = Object.entries(TRANSPORT_LABELS) as [MemberRow['transport'], string][]
// 自訂菜系（選單外自填）存成 custom:<文字>，伺服器拿原文當定向檢索詞；
// 上限與 DB 的 room_members_cuisines_bounds 同步：每人 1 個、1–10 字
const CUSTOM_PREFIX = 'custom:'
const CUSTOM_MAX = 10

export default function ConditionsForm({ me, isHost, searchVersion, disabled = false, onFlushAvailable, onAddCuisinesAvailable }:
  { me: MemberRow; isHost: boolean; searchVersion: number; disabled?: boolean;
    onFlushAvailable?: (flush: (() => Promise<boolean>) | null) => void
    onAddCuisinesAvailable?: (add: ((cuisines: string[]) => boolean) | null) => void }) {
  const [form, setForm] = useState(me)
  const [saveError, setSaveError] = useState('')
  const [customDraft, setCustomDraft] = useState('')
  const [customError, setCustomError] = useState('')
  // 按下準備後要先等條件寫完：這段期間拖出的值會在準備成立後才寫入，其他人就看到已準備的人條件還在變
  const [flushingForReady, setFlushingForReady] = useState(false)
  const savedRef = useRef(me)   // 最後一次確認寫入成功的值（失敗時還原用）
  const editGeneration = useRef(0)
  const durableGeneration = useRef(0)
  const failedGeneration = useRef(0)
  const writesValid = useRef(true)
  const pendingWrite = useRef<{ generation: number; value: MemberRow } | null>(null)
  const writeChain = useRef(Promise.resolve(true))
  // 凍結（CONTEXT.md「準備」）：房主端搜尋 in-flight（disabled prop）或成員已按準備（含等條件寫完那段）。
  // ready 鈕不受 frozen 影響——取消準備即解凍。
  const frozen = disabled || flushingForReady || (!isHost && form.ready)
  const pushTimer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined)
  const currentVersion = useRef(searchVersion)
  currentVersion.current = searchVersion
  useEffect(() => {
    setForm(me)
    savedRef.current = me
    // 表單是本地草稿、以本分頁的寫入為準：只在換房／換成員時整份重設，ready 另由下一個 effect 同步
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [me.room_id, me.user_id])

  // 同成員多分頁：ready 是權威房態（Realtime 收斂）——另一分頁按下準備後，
  // 本分頁的凍結與後續寫入都要以最新 ready 為準，否則 stale ready:false 會
  // 繞過凍結並隱性取消準備（PR #16 review）
  useEffect(() => {
    setForm(f => ({ ...f, ready: me.ready }))
    savedRef.current = { ...savedRef.current, ready: me.ready }
  }, [me.ready, searchVersion])

  function enqueuePending() {
    const pending = pendingWrite.current
    if (!pending) return writeChain.current
    pendingWrite.current = null
    const operation = writeChain.current.then(async () => {
      const dietary = pending.value.dietary.filter(d => d === 'vegetarian')
      // count: 'exact'：RLS 凍結時 UPDATE 影響 0 列且回 204 無 error，只看 error 會誤判成功
      let failed = false
      try {
        const { error, count } = await supabase.from('room_members').update({
          budget_max: pending.value.budget_max,
          cuisines: pending.value.cuisines,
          dietary,
          max_distance_m: pending.value.max_distance_m,
          transport: pending.value.transport,
          rating_pref: pending.value.rating_pref,
        }, { count: 'exact' }).eq('room_id', me.room_id).eq('user_id', me.user_id)
        failed = !!error || count === 0
      } catch {
        failed = true
      }
      if (failed) {
        failedGeneration.current = Math.max(failedGeneration.current, pending.generation)
        writesValid.current = false
        // 舊 request 失敗只能立 error gate，不能抹掉更新 generation 的畫面。
        if (pending.generation === editGeneration.current) setForm(savedRef.current)
        setSaveError('儲存失敗：聚餐可能已開始選餐，條件已凍結')
      } else {
        if (pending.generation > durableGeneration.current) {
          durableGeneration.current = pending.generation
          savedRef.current = { ...pending.value, dietary, ready: savedRef.current.ready }
        }
        // 只有失敗 generation 之後的成功，才解除 stale-search gate。
        if (pending.generation > failedGeneration.current) {
          writesValid.current = true
          setSaveError('')
        }
      }
      return !failed
    })
    writeChain.current = operation
    return operation
  }

  async function flushPending() {
    clearTimeout(pushTimer.current)
    pushTimer.current = undefined
    enqueuePending()
    await writeChain.current
    return writesValid.current
  }

  useEffect(() => {
    onFlushAvailable?.(flushPending)
    return () => onFlushAvailable?.(null)
  })

  // 房間頁頂端口味建議卡的「套用」：併進料理偏好，走同一條 debounce 寫入。凍結時（含按下準備、
  // 伺服器還沒回 ready 的那段）不動並回 false，讓卡片照實說這次條件沒變。去重：建議的菜系可能已經勾了，
  // 重複值會被 room_members_cuisines_bounds 拒收、誤報成條件已凍結
  useEffect(() => {
    onAddCuisinesAvailable?.(cuisines => {
      if (frozen) return false
      save({ cuisines: [...new Set([...form.cuisines, ...cuisines])] })
      return true
    })
    return () => onAddCuisinesAvailable?.(null)
  })

  // debounce 400ms：slider 拖曳每格都會觸發 onChange，直接連發 update 會逆序落庫
  function save(patch: Partial<MemberRow>) {
    const next = { ...form, ...patch }
    setCustomError('') // 勾了飲食禁忌或改了其他條件，自訂菜系的提示就過時了
    const generation = ++editGeneration.current
    setForm(next)
    pendingWrite.current = { generation, value: next }
    clearTimeout(pushTimer.current)
    pushTimer.current = setTimeout(() => {
      pushTimer.current = undefined
      void enqueuePending()
    }, 400)
  }

  // ready 是獨立房態動作，不隨條件批次寫入——pending 條件寫入永遠不可能
  // 夾帶 stale ready。RPC 在 room lock 內核對點擊時的版本，換地點後舊請求不得恢復準備。
  async function toggleReady() {
    const next = !form.ready
    if (next) {
      setFlushingForReady(true)
      let flushed = false
      try {
        flushed = await flushPending()
      } finally {
        setFlushingForReady(false) // 與下面的 setForm(ready) 同批 commit，中間沒有解凍的一幀
      }
      if (!flushed) return
    }
    if (currentVersion.current !== searchVersion) return
    setForm(f => ({ ...f, ready: next }))
    let saved = false
    try {
      const { data, error } = await supabase.rpc('set_member_ready', {
        p_room_id: me.room_id, p_ready: next, p_search_version: searchVersion,
      })
      saved = !error && data === true
    } catch { /* A lost response cannot acknowledge durable readiness. */ }
    if (currentVersion.current !== searchVersion) return
    if (!saved) {
      setForm(f => ({ ...f, ready: !next }))
      setSaveError('準備狀態更新失敗：請確認最新地點與聚餐狀態後再試')
    } else {
      savedRef.current = { ...savedRef.current, ready: next }
      // ready=false 只解除凍結；不能掩蓋仍未由較新 condition generation 修復的 failure gate。
      if (writesValid.current) setSaveError('')
    }
  }

  function toggle(list: string[], v: string) {
    return list.includes(v) ? list.filter(x => x !== v) : [...list, v]
  }

  const custom = form.cuisines.find(c => c.startsWith(CUSTOM_PREFIX))?.slice(CUSTOM_PREFIX.length)

  function addCustom(e: React.FormEvent) {
    e.preventDefault()
    // 空白與控制字元壓成單一空格（DB 拒收控制字元）
    const text = customDraft.replace(/[\s\p{Cc}]+/gu, ' ').trim()
    if (!text || frozen) return
    // 字數照 DB char_length 算 code point；maxLength 算 UTF-16，只當寬鬆上限
    if (Array.from(text).length > CUSTOM_MAX) return setCustomError(`自訂菜系最多 ${CUSTOM_MAX} 個字`)
    // 飲食禁忌是硬性條件，收成偏好會讓人以為已排除（CONTEXT.md 料理偏好：不與飲食禁忌混用）
    if (DIETARY_OPTIONS.some(([, label]) => label === text)) return setCustomError(`${text}是飲食禁忌，請勾下方的「${text}」`)
    // 打成選單上已有的名稱就選那顆，不多花一支付費檢索
    const preset = CUISINE_OPTIONS.find(([, label]) => label === text)?.[0]
    const cuisines = preset ? (form.cuisines.includes(preset) ? form.cuisines : [...form.cuisines, preset])
      : [...form.cuisines, CUSTOM_PREFIX + text]
    save({ cuisines })
    setCustomDraft('')
  }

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

      {/* 距離、交通排最前面：和出發點有關的先填（房主畫面上，地點卡就排在這張卡上面） */}
      <label className="block space-y-1">
        <span className="flex items-baseline justify-between">
          {/* 「距離偏好」不是「可接受距離」：半徑取全員平均，這個值不是個人的硬上限，
              設得再緊也可能收到更遠的候選（見 search.go averageMemberRadius） */}
          <span className="label">距離偏好</span>
          <span className="font-mono text-sm font-semibold text-brand">{form.max_distance_m} 公尺</span>
        </span>
        <input type="range" min={300} max={3000} step={100} className="h-6 w-full"
          disabled={frozen}
          value={form.max_distance_m}
          onChange={e => save({ max_distance_m: +e.target.value })} />
      </label>

      <div role="group" aria-labelledby="transport-label">
        <span id="transport-label" className="label">交通方式</span>
        {/* 字級大／特大的窄螢幕三顆並排不下：整顆換到下一列，不把「大眾運輸」折成直排 */}
        <div className="mt-2 flex flex-wrap gap-2">
          {TRANSPORTS.map(([v, label]) => (
            <button key={v} type="button" aria-pressed={form.transport === v}
              disabled={frozen}
              className={`chip flex-1 justify-center whitespace-nowrap ${form.transport === v
                ? 'border-brand bg-brand-fill text-on-brand hover:bg-brand-fill-hover' : ''}`}
              onClick={() => save({ transport: v })}>{label}</button>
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
          disabled={frozen}
          value={form.budget_max}
          onChange={e => save({ budget_max: +e.target.value })} />
        <span className="block text-xs text-fg-muted">Google 提供粗略價位層級，不保證每人實際 TWD 價格。</span>
      </label>

      {/* 偏好不是門檻：伺服器取有選的人的平均當基準（engine.go ratingFactor），只加減權、不排除 */}
      <label className="block space-y-1">
        <span className="flex items-baseline justify-between">
          <span className="label">Google 評分偏好</span>
          <span className="font-mono text-sm font-semibold text-brand">
            {form.rating_pref > 0 ? `★ ${form.rating_pref.toFixed(1)}` : '不在意'}
          </span>
        </span>
        <input type="range" min={0} max={5} step={0.1} className="h-6 w-full"
          disabled={frozen}
          value={form.rating_pref}
          onChange={e => save({ rating_pref: +e.target.value })} />
        <span className="block text-xs text-fg-muted">
          取有選的人的平均：Google 評分高於平均的店加權、低於的降權，不會排除。拉到 0 是不在意。
        </span>
      </label>

      <div role="group" aria-labelledby="cuisine-label">
        <span id="cuisine-label" className="label">料理偏好</span>
        {/* 等寬欄而非 flex-wrap：每列左右都貼齊卡片內緣，上下列的 chip 也對齊欄位。
            4rem 欄寬讓欄數和原本自然換行時一樣（375px 四欄、320px 三欄、特大字級二到三欄） */}
        <div className="mt-2 grid grid-cols-[repeat(auto-fill,minmax(4rem,1fr))] gap-2">
          {CUISINE_OPTIONS.map(([v, label]) => (
            <button key={v} type="button" aria-pressed={form.cuisines.includes(v)}
              disabled={frozen}
              className={`chip justify-center px-2 ${form.cuisines.includes(v)
                ? 'border-brand bg-brand-fill text-on-brand hover:bg-brand-fill-hover' : ''}`}
              onClick={() => save({ cuisines: toggle(form.cuisines, v) })}>{label}</button>
          ))}
        </div>
        {custom
          ? (
            <div className="mt-2 flex items-center gap-2">
              <span className="chip min-w-0 flex-1 border-brand bg-brand-fill wrap-anywhere text-on-brand hover:bg-brand-fill">
                {custom}
              </span>
              <button type="button" className="btn btn-quiet shrink-0 px-3 text-sm" aria-label={`移除 ${custom}`}
                disabled={frozen}
                onClick={() => save({ cuisines: form.cuisines.filter(c => !c.startsWith(CUSTOM_PREFIX)) })}>移除</button>
            </div>
          )
          : (
            <form className="mt-2 flex gap-2" onSubmit={addCustom}>
              <input className="field min-w-0 flex-1" aria-label="其他想吃的菜系" placeholder="選單沒有的？例：泰式"
                maxLength={CUSTOM_MAX * 2} autoComplete="off" disabled={frozen}
                value={customDraft} onChange={e => { setCustomDraft(e.target.value); setCustomError('') }} />
              <button type="submit" className="btn btn-quiet shrink-0" disabled={frozen}>加入</button>
            </form>
          )}
        {customError && <p role="alert" className="mt-1 text-sm text-danger">{customError}</p>}
      </div>

      <div role="group" aria-labelledby="dietary-label">
        <span id="dietary-label" className="label">飲食禁忌</span>
        <p className="mt-0.5 text-xs text-fg-muted">硬性排除：不符合的店不會出現在轉盤上</p>
        <div className="mt-2 grid grid-cols-[repeat(auto-fill,minmax(4rem,1fr))] gap-2">
          {DIETARY_OPTIONS.map(([v, label]) => (
            <button key={v} type="button" aria-pressed={form.dietary.includes(v)}
              disabled={frozen}
              className={`chip justify-center px-2 ${form.dietary.includes(v)
                ? 'border-danger bg-danger text-on-danger hover:bg-danger' : ''}`}
              onClick={() => save({ dietary: toggle(form.dietary, v) })}>{label}</button>
          ))}
        </div>
      </div>

    </div>
    {/* 成員在 lobby 唯一的主要動作：主按鈕樣式、黏在畫面底部（卡片外、階段區塊的直接子元素，才黏得住整段） */}
    {!isHost && (
      <div data-action-bar className={ACTION_BAR}>
        <button type="button" aria-pressed={form.ready}
          disabled={disabled}
          className={`btn w-full ${form.ready
            ? 'bg-ok text-on-ok hover:bg-ok/90' : 'btn-primary'}`}
          onClick={() => toggleReady()}>
          {form.ready && <Check className="h-5 w-5" />}
          {form.ready ? '已準備（點擊取消）' : '我準備好了'}
        </button>
      </div>
    )}
    </>
  )
}
