import { Navigate, useSearchParams } from 'react-router-dom'
import { submitButtonLabel, useAuthState, type AuthMode } from '../hooks/useAuthFlow'
import { Alert, Logo, Spinner } from '../components/icons'
import { LeaveConfirm } from '../components/LeaveConfirm'
import { ThemeMenu } from '../components/ThemeMenu'

function SwitchAccountDialog({ busy, error, onClose, onConfirm }: {
  busy: boolean
  error: string
  onClose: () => void
  onConfirm: () => void
}) {
  return (
    <LeaveConfirm title="切換到既有帳號？" onClose={onClose}
      actionsClassName="sm:flex-row"
      actions={<>
        <button autoFocus className="btn btn-quiet flex-1" type="button" onClick={onClose}>取消</button>
        <button className="btn btn-primary flex-1" type="button" disabled={busy}
          onClick={onConfirm}>退出聚餐並登入</button>
      </>}>
      <p className="text-sm text-fg-muted">必須先退出目前的聚餐。訪客紀錄不會合併到既有帳號；離席或登入失敗時不會切換身分。</p>
      {error && (
        <p role="alert" className="banner bg-danger-soft text-danger">
          <Alert className="h-5 w-5 shrink-0" />
          <span>{error}</span>
        </p>
      )}
    </LeaveConfirm>
  )
}

function AuthModeTabs({ mode, onSelect }: { mode: AuthMode; onSelect: (next: AuthMode) => void }) {
  return (
    <div className="grid grid-cols-2 divide-x divide-rule rounded-btn border border-rule">
      {(['login', 'register'] as const).map(m => (
        <button key={m} type="button" aria-pressed={mode === m}
          className={`min-h-11 text-sm font-semibold tracking-widest transition-colors duration-150 ${
            mode === m ? 'bg-fg text-surface' : 'text-fg hover:bg-brand-soft'
          }`}
          onClick={() => onSelect(m)}>
          {m === 'login' ? '登入' : '註冊'}
        </button>
      ))}
    </div>
  )
}

function AuthForm({
  mode, displayName, email, password, error, upgradeNotice, busy,
  showDisplayName, showEmail, showPassword, submitLabel,
  onDisplayNameChange, onEmailChange, onPasswordChange, onSubmit,
}: {
  mode: AuthMode
  displayName: string
  email: string
  password: string
  error: string
  upgradeNotice: string
  busy: boolean
  showDisplayName: boolean
  showEmail: boolean
  showPassword: boolean
  submitLabel: string
  onDisplayNameChange: (value: string) => void
  onEmailChange: (value: string) => void
  onPasswordChange: (value: string) => void
  onSubmit: (e: React.FormEvent) => void
}) {
  return (
    <form onSubmit={onSubmit} className="space-y-3">
      {showDisplayName && (
        <div className="space-y-1">
          <label className="label" htmlFor="displayName">顯示名稱</label>
          <input id="displayName" className="field" placeholder="聚餐裡看到的名字"
            value={displayName} onChange={e => onDisplayNameChange(e.target.value)} required maxLength={80} />
        </div>
      )}
      {showEmail && (
        <div className="space-y-1">
          <label className="label" htmlFor="email">Email</label>
          <input id="email" className="field" type="email" autoComplete="email"
            placeholder="you@example.com"
            value={email} onChange={e => onEmailChange(e.target.value)} required />
        </div>
      )}
      {showPassword && (
        <div className="space-y-1">
          <label className="label" htmlFor="password">密碼</label>
          <input id="password" className="field" type="password"
            autoComplete={mode === 'register' ? 'new-password' : 'current-password'}
            placeholder={mode === 'register' ? '至少 8 碼' : undefined}
            // 8 碼是新密碼的下限（config.toml minimum_password_length）；登入不套，舊規則 6 碼的帳號照樣登得進來
            value={password} onChange={e => onPasswordChange(e.target.value)} required minLength={mode === 'register' ? 8 : 6} />
        </div>
      )}
      {error && (
        <p role="alert" className="banner bg-danger-soft text-danger">
          <Alert className="h-5 w-5 shrink-0" />
          <span>{error}</span>
        </p>
      )}
      {upgradeNotice && <p role="status" className="banner bg-brand-soft text-brand-strong">{upgradeNotice}</p>}
      <button className="btn btn-primary w-full" type="submit" disabled={busy}>
        {busy && <Spinner className="h-5 w-5" />}
        {submitLabel}
      </button>
    </form>
  )
}

export default function AuthPage() {
  const [searchParams] = useSearchParams()
  const auth = useAuthState(searchParams.get('mode') === 'register' ? 'register' : 'login')

  if (auth.confirmedFromEmail) return <Navigate to="/" replace />

  const sendingUpgradeEmail = auth.user?.is_anonymous === true || auth.pendingUpgrade
  const showDisplayName = auth.mode === 'register' && !sendingUpgradeEmail && !auth.resumeUpgrade
  const showEmail = auth.mode === 'login' || !auth.resumeUpgrade
  const showPassword = !(auth.mode === 'register' && sendingUpgradeEmail)

  return (
    <>
      <main className="mx-auto flex min-h-screen w-full max-w-sm flex-col justify-center gap-6 p-4"
        inert={auth.confirmExistingLogin}>
        <div className="absolute top-4 right-4"><ThemeMenu /></div>
        <div className="animate-rise flex flex-col items-center gap-3 text-center">
          <Logo className="h-14 w-14" />
          <h1 className="text-3xl font-bold tracking-tight">今天吃什麼</h1>
          <p className="text-sm text-fg-muted">一群人各自設條件，五分鐘內轉出今天的店</p>
        </div>

        <div className="card animate-rise space-y-4">
          <AuthModeTabs mode={auth.mode} onSelect={next => {
            if (auth.mode === next) return
            auth.setMode(next)
            auth.setPassword('')
            auth.setError('')
          }} />
          <AuthForm mode={auth.mode} displayName={auth.displayName} email={auth.email} password={auth.password}
            error={auth.confirmExistingLogin ? '' : auth.error} upgradeNotice={auth.upgradeNotice} busy={auth.busy}
            showDisplayName={showDisplayName} showEmail={showEmail} showPassword={showPassword}
            submitLabel={submitButtonLabel(auth.mode, auth.resumeUpgrade, sendingUpgradeEmail)}
            onDisplayNameChange={auth.setDisplayName} onEmailChange={auth.setEmail}
            onPasswordChange={auth.setPassword} onSubmit={auth.submit} />
        </div>
      </main>
      {auth.confirmExistingLogin && (
        <SwitchAccountDialog busy={auth.busy} error={auth.error}
          onClose={() => auth.setConfirmExistingLogin(false)}
          onConfirm={() => { void auth.switchToExistingAccount() }} />
      )}
    </>
  )
}
