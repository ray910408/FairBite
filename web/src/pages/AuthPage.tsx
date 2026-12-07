import { useEffect, useState } from 'react'
import { Navigate, useNavigate, useSearchParams } from 'react-router-dom'
import type { User } from '@supabase/supabase-js'
import { leaveRooms, validateUpgradeEmail, wakeApi } from '../lib/api'
import { authErrorMessage } from '../lib/authErrors'
import { emailCallback, supabase } from '../lib/supabase'
import { Alert, Logo, Spinner } from '../components/icons'
import { LeaveConfirm } from '../components/LeaveConfirm'
import { ThemeMenu } from '../components/ThemeMenu'

// Same format policy as server/signup_email.go; DNS MX is enforced by the Supabase hook.
const registrationEmailPattern = /^[a-z0-9!#$%&'*+/=?^_`{|}~-]+(?:\.[a-z0-9!#$%&'*+/=?^_`{|}~-]+)*@[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)*\.[a-z]{2,63}$/i

function guestUpgradeState(user: User, marker: string | null) {
  const pending = !user.is_anonymous && !!marker
  const confirmed = pending && !!user.email_confirmed_at && user.email?.toLowerCase() === marker
  return { pending: pending && !confirmed, confirmed }
}

// 封鎖網站資料時 localStorage 讀取會丟錯：當作沒有升級標記（比照 HomePage）。
// 升級寄信前 submit 會先探測寫入，封鎖時直接說明、不打後端
function readUpgradeMarker(userId: string) {
  try { return localStorage.getItem(`guest-upgrade:${userId}`) } catch { return null }
}

export default function AuthPage() {
  const nav = useNavigate()
  const [searchParams] = useSearchParams()
  const [mode, setMode] = useState<'login' | 'register'>(() => searchParams.get('mode') === 'register' ? 'register' : 'login')
  const [email, setEmail] = useState('')
  const [password, setPassword] = useState('')
  const [displayName, setDisplayName] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [user, setUser] = useState<User | null>(null)
  const [confirmExistingLogin, setConfirmExistingLogin] = useState(false)
  const [upgradeNotice, setUpgradeNotice] = useState('')
  const [resumeUpgrade, setResumeUpgrade] = useState(false)
  const [pendingUpgrade, setPendingUpgrade] = useState(false)
  const [confirmedFromEmail, setConfirmedFromEmail] = useState(false)

  useEffect(() => {
    const controller = new AbortController()
    // 預熱後端，讓填表時間與冷啟動重疊；失敗不阻擋 Supabase 登入／註冊。
    wakeApi(controller.signal)
    let active = true
    const applyUser = (current: User | null) => {
      if (!active) return
      setUser(current)
      const upgradeEmail = current && readUpgradeMarker(current.id)
      if (current && !current.is_anonymous && upgradeEmail) {
        const upgrade = guestUpgradeState(current, upgradeEmail)
        setResumeUpgrade(upgrade.confirmed)
        setPendingUpgrade(upgrade.pending)
        setMode('register')
        setEmail(upgradeEmail)
      } else {
        setResumeUpgrade(false)
        setPendingUpgrade(false)
      }
    }
    const refreshUser = () => void supabase.auth.getUser().then(({ data }) => applyUser(data.user)).catch(() => {})
    refreshUser()
    // 同步 setState：StrictMode 第二輪看到旗標已消耗就不再設，第一輪設的 state 保留
    if (emailCallback.failed) {
      emailCallback.failed = false
      setUpgradeNotice('驗證連結已失效或已使用過。請重新寄送驗證信，或直接用 Email 與密碼登入。')
    }
    // getSession 會等 auth-js 初始化（含 PKCE 換 code）完成才回來
    if (emailCallback.pending) void supabase.auth.getSession().then(({ data }) => {
      if (!active) return
      emailCallback.pending = false
      const url = new URL(window.location.href)
      if (url.searchParams.has('code')) {
        // code 沒被換掉：別的裝置點信（沒有 code_verifier），或同瀏覽器換失敗（flow state 過期）。GoTrue 驗證成功
        // 才會發 code，所以 Email 已驗證。同瀏覽器的訪客升級（session 帶升級標記）交給 refreshUser 接續設密碼，
        // 不提示；其餘（沒有 session，或別台裝置上無關的 session）提示登入，訪客升級只能回原裝置設密碼
        url.searchParams.delete('code')
        window.history.replaceState(window.history.state, '', url)
        if (!data.session || !readUpgradeMarker(data.session.user.id)) setUpgradeNotice('Email 已完成驗證。請用 Email 與密碼登入；若是訪客升級，請回到寄出驗證信的裝置設定密碼。')
      } else if (data.session && !data.session.user.is_anonymous && !readUpgradeMarker(data.session.user.id)) {
        // 同一個瀏覽器點了註冊確認信：已換到 session，直接進首頁（訪客升級留在這頁設密碼）
        setConfirmedFromEmail(true)
      }
    }).catch(() => {})
    const { data: authSub } = supabase.auth.onAuthStateChange(() => {
      // Supabase advises against awaiting another auth call inside this callback.
      queueMicrotask(refreshUser)
    })
    return () => {
      active = false
      controller.abort()
      authSub.subscription.unsubscribe()
    }
  }, [])

  async function submit(e: React.FormEvent) {
    e.preventDefault()
    setError('')
    const registrationEmail = email.trim()
    if (mode === 'register' && (registrationEmail.length > 254 || registrationEmail.split('@')[0].length > 64 || !registrationEmailPattern.test(registrationEmail))) {
      setError('請輸入完整的 Email，例如 you@example.com')
      return
    }
    setBusy(true)
    try {
      const { data: sessionData, error: sessionError } = await supabase.auth.getSession()
      if (sessionError) throw sessionError
      const currentUser = sessionData.session?.user ?? null
      const upgradeEmail = currentUser && readUpgradeMarker(currentUser.id)
      const upgrade = currentUser ? guestUpgradeState(currentUser, upgradeEmail) : null
      if (mode === 'register' && currentUser && (resumeUpgrade || upgrade?.confirmed)) {
        if (!upgrade?.confirmed) {
          setResumeUpgrade(false)
          setPendingUpgrade(!!upgradeEmail)
          setUpgradeNotice('請先完成 Email 驗證，再回來設定密碼。')
          return
        }
        const { error: passwordError } = await supabase.auth.updateUser({ password })
        if (passwordError) throw passwordError
        localStorage.removeItem(`guest-upgrade:${currentUser.id}`)
        const returnTo = sessionStorage.getItem(`guest-upgrade-return:${currentUser.id}`) ?? '/'
        sessionStorage.removeItem(`guest-upgrade-return:${currentUser.id}`)
        nav(returnTo, { replace: true })
        return
      }
      if (mode === 'register' && currentUser && (currentUser.is_anonymous || upgrade?.pending)) {
        if (!sessionData.session?.access_token) throw new Error('missing session')
        // 標記要等後端檢查通過才寫（被拒時不留標記），但封鎖網站資料時那一步必丟錯：
        // 先探測，免得白打一次後端檢查（MX 查詢、吃限流額度）又只看到籠統的失敗
        try {
          localStorage.setItem('storage-probe', '1')
          localStorage.removeItem('storage-probe')
        } catch {
          setError('瀏覽器無法儲存網站資料，無法完成註冊；請允許本站儲存資料後再試')
          return
        }
        await validateUpgradeEmail(registrationEmail)
        const emailRedirectTo = `${window.location.origin}${window.location.pathname}${window.location.search}#/auth`
        localStorage.setItem(`guest-upgrade:${currentUser.id}`, registrationEmail.toLowerCase())
        const { error: updateError } = await supabase.auth.updateUser({ email: registrationEmail }, { emailRedirectTo })
        if (updateError) throw updateError
        setUpgradeNotice('驗證信已寄出。請先完成 Email 驗證，再回來設定密碼；目前訪客身分的聚餐與紀錄都會保留。')
        return
      }
      if (mode === 'login' && currentUser && (currentUser.is_anonymous || !!upgradeEmail)) {
        setConfirmExistingLogin(true)
        return
      }
      if (mode === 'register') {
        const emailRedirectTo = `${window.location.origin}${window.location.pathname}${window.location.search}#/auth`
        const { data, error } = await supabase.auth.signUp({
          email: registrationEmail,
          password,
          options: { data: { display_name: displayName }, emailRedirectTo },
        })
        if (error) setError(authErrorMessage(error))
        else if (!data.session) setUpgradeNotice('驗證信已寄出。請完成 Email 驗證後回來登入。')
        else nav('/')
      } else {
        const { error } = await supabase.auth.signInWithPassword({ email, password })
        if (error) setError(authErrorMessage(error))
        else nav('/')
      }
    } catch (error) {
      setError(authErrorMessage(error instanceof Error ? error : { message: '' }))
    } finally {
      setBusy(false)
    }
  }

  async function switchToExistingAccount() {
    setBusy(true)
    setError('')
    try {
      const { data } = await supabase.auth.getSession()
      if (!data.session?.access_token) throw new Error('missing session')
      // 沒 token 的 post() 會帶空 Bearer 打出去，所以上面先擋；HTTP、斷線、逾時一律同一句
      try {
        await leaveRooms()
      } catch {
        setError('退出目前的聚餐失敗，仍保留訪客身分；請稍後再試')
        return
      }
      const { error: loginError } = await supabase.auth.signInWithPassword({ email, password })
      if (loginError) setError(authErrorMessage(loginError))
      else nav('/')
    } catch (caught) {
      setError(authErrorMessage(caught instanceof Error ? caught : { message: '' }))
    } finally {
      setBusy(false)
    }
  }

  if (confirmedFromEmail) return <Navigate to="/" replace />

  return (
    <>
    <main className="mx-auto flex min-h-screen w-full max-w-sm flex-col justify-center gap-6 p-4"
      inert={confirmExistingLogin}>
      <div className="absolute top-4 right-4"><ThemeMenu /></div>
      <div className="animate-rise flex flex-col items-center gap-3 text-center">
        <Logo className="h-14 w-14" />
        <h1 className="text-3xl font-bold tracking-tight">今天吃什麼</h1>
        <p className="text-sm text-fg-muted">一群人各自設條件，五分鐘內轉出今天的店</p>
      </div>

      <div className="card animate-rise space-y-4">
        <div className="grid grid-cols-2 divide-x divide-rule rounded-btn border border-rule">
          {(['login', 'register'] as const).map(m => (
            <button key={m} type="button" aria-pressed={mode === m}
              className={`min-h-11 text-sm font-semibold tracking-widest transition-colors duration-150 ${
                mode === m ? 'bg-fg text-surface' : 'text-fg hover:bg-brand-soft'
              }`}
              onClick={() => {
                if (mode === m) return
                setMode(m)
                setPassword('')
                setError('')
              }}>
              {m === 'login' ? '登入' : '註冊'}
            </button>
          ))}
        </div>

        <form onSubmit={submit} className="space-y-3">
          {mode === 'register' && !user?.is_anonymous && !resumeUpgrade && !pendingUpgrade && (
            <div className="space-y-1">
              <label className="label" htmlFor="displayName">顯示名稱</label>
              <input id="displayName" className="field" placeholder="聚餐裡看到的名字"
                value={displayName} onChange={e => setDisplayName(e.target.value)} required maxLength={80} />
            </div>
          )}
          {(mode === 'login' || !resumeUpgrade) && <div className="space-y-1">
            <label className="label" htmlFor="email">Email</label>
            <input id="email" className="field" type="email" autoComplete="email"
              placeholder="you@example.com"
              value={email} onChange={e => setEmail(e.target.value)} required />
          </div>}
          {!(mode === 'register' && (user?.is_anonymous || pendingUpgrade)) && <div className="space-y-1">
            <label className="label" htmlFor="password">密碼</label>
            <input id="password" className="field" type="password"
              autoComplete={mode === 'register' ? 'new-password' : 'current-password'}
              placeholder={mode === 'register' ? '至少 8 碼' : undefined}
              // 8 碼是新密碼的下限（config.toml minimum_password_length）；登入不套，舊規則 6 碼的帳號照樣登得進來
              value={password} onChange={e => setPassword(e.target.value)} required minLength={mode === 'register' ? 8 : 6} />
          </div>}
          {error && !confirmExistingLogin && (
            <p role="alert" className="banner bg-danger-soft text-danger">
              <Alert className="h-5 w-5 shrink-0" />
              <span>{error}</span>
            </p>
          )}
          {upgradeNotice && <p role="status" className="banner bg-brand-soft text-brand-strong">{upgradeNotice}</p>}
          <button className="btn btn-primary w-full" type="submit" disabled={busy}>
            {busy && <Spinner className="h-5 w-5" />}
            {mode === 'login' ? '登入' : resumeUpgrade ? '完成註冊' : user?.is_anonymous || pendingUpgrade ? '寄送驗證信' : '建立帳號'}
          </button>
        </form>
      </div>

    </main>
      {confirmExistingLogin && (
        <LeaveConfirm title="切換到既有帳號？" onClose={() => setConfirmExistingLogin(false)}
          actionsClassName="sm:flex-row"
          actions={<>
            <button autoFocus className="btn btn-quiet flex-1" type="button"
              onClick={() => setConfirmExistingLogin(false)}>取消</button>
            <button className="btn btn-primary flex-1" type="button" disabled={busy}
              onClick={switchToExistingAccount}>退出聚餐並登入</button>
          </>}>
          <p className="text-sm text-fg-muted">必須先退出目前的聚餐。訪客紀錄不會合併到既有帳號；離席或登入失敗時不會切換身分。</p>
          {error && <p role="alert" className="banner bg-danger-soft text-danger">
            <Alert className="h-5 w-5 shrink-0" />
            <span>{error}</span>
          </p>}
        </LeaveConfirm>
      )}
    </>
  )
}
