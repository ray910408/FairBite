import { useEffect, useRef, useState } from 'react'
import { useNavigate } from 'react-router-dom'
import type { User } from '@supabase/supabase-js'
import { leaveRooms, validateUpgradeEmail, wakeApi } from '../lib/api'
import { authErrorMessage } from '../lib/authErrors'
import {
  clearUpgradeMarker, consumeUpgradeReturnPath, guestUpgradeState,
  probeStorageWritable, readUpgradeMarker, writeUpgradeMarker,
} from '../lib/guestUpgrade'
import { emailCallback, supabase } from '../lib/supabase'

// Same format policy as server/signup_email.go; DNS MX is enforced by the Supabase hook.
const registrationEmailPattern = /^[a-z0-9!#$%&'*+/=?^_`{|}~-]+(?:\.[a-z0-9!#$%&'*+/=?^_`{|}~-]+)*@[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)*\.[a-z]{2,63}$/i

export type AuthMode = 'login' | 'register'

function isValidRegistrationEmail(email: string): boolean {
  return email.length <= 254 && email.split('@')[0].length <= 64 && registrationEmailPattern.test(email)
}

function authCallbackUrl(): string {
  return `${window.location.origin}${window.location.pathname}${window.location.search}#/auth`
}

export function submitButtonLabel(mode: AuthMode, resumeUpgrade: boolean, sendingUpgradeEmail: boolean): string {
  if (mode === 'login') return '登入'
  if (resumeUpgrade) return '完成註冊'
  if (sendingUpgradeEmail) return '寄送驗證信'
  return '建立帳號'
}

type SubmitIntent =
  | { kind: 'complete-upgrade'; user: User; confirmed: boolean; hasMarker: boolean }
  | { kind: 'send-upgrade-email'; user: User; accessToken: string | undefined }
  | { kind: 'confirm-switch' }
  | { kind: 'standard' }

function classifySubmitIntent(
  mode: AuthMode,
  resumeUpgrade: boolean,
  session: { user: User; access_token?: string } | null,
): SubmitIntent {
  const currentUser = session?.user ?? null
  if (!currentUser) return { kind: 'standard' }
  const upgradeEmail = readUpgradeMarker(currentUser.id)
  const upgrade = guestUpgradeState(currentUser, upgradeEmail)
  if (mode === 'register' && (resumeUpgrade || upgrade.confirmed)) {
    return { kind: 'complete-upgrade', user: currentUser, confirmed: upgrade.confirmed, hasMarker: Boolean(upgradeEmail) }
  }
  if (mode === 'register' && (currentUser.is_anonymous || upgrade.pending)) {
    return { kind: 'send-upgrade-email', user: currentUser, accessToken: session?.access_token }
  }
  if (mode === 'login' && (currentUser.is_anonymous || Boolean(upgradeEmail))) {
    return { kind: 'confirm-switch' }
  }
  return { kind: 'standard' }
}

type AuthSyncSetters = {
  setUser: (user: User | null) => void
  setResumeUpgrade: (v: boolean) => void
  setPendingUpgrade: (v: boolean) => void
  setMode: (mode: AuthMode) => void
  setEmail: (email: string) => void
  setUpgradeNotice: (msg: string) => void
  setConfirmedFromEmail: (v: boolean) => void
}

export function useAuthSync(setters: AuthSyncSetters) {
  const settersRef = useRef(setters)
  useEffect(() => { settersRef.current = setters }, [setters])

  useEffect(() => {
    const controller = new AbortController()
    // 預熱後端，讓填表時間與冷啟動重疊；失敗不阻擋 Supabase 登入／註冊。
    wakeApi(controller.signal)
    let active = true
    const applyUser = (current: User | null) => {
      if (!active) return
      const s = settersRef.current
      s.setUser(current)
      const upgradeEmail = current && readUpgradeMarker(current.id)
      if (current && !current.is_anonymous && upgradeEmail) {
        const upgrade = guestUpgradeState(current, upgradeEmail)
        s.setResumeUpgrade(upgrade.confirmed)
        s.setPendingUpgrade(upgrade.pending)
        s.setMode('register')
        s.setEmail(upgradeEmail)
      } else {
        s.setResumeUpgrade(false)
        s.setPendingUpgrade(false)
      }
    }
    const refreshUser = () => {
      void supabase.auth.getUser().then(({ data }) => applyUser(data.user)).catch(() => {})
    }
    refreshUser()
    if (emailCallback.failed) {
      emailCallback.failed = false
      settersRef.current.setUpgradeNotice('驗證連結已失效或已使用過。請重新寄送驗證信，或直接用 Email 與密碼登入。')
    }
    if (emailCallback.pending) {
      void supabase.auth.getSession().then(({ data }) => {
        if (!active) return
        emailCallback.pending = false
        const url = new URL(window.location.href)
        if (url.searchParams.has('code')) {
          url.searchParams.delete('code')
          window.history.replaceState(window.history.state, '', url)
          if (!data.session || !readUpgradeMarker(data.session.user.id)) {
            settersRef.current.setUpgradeNotice('Email 已完成驗證。請用 Email 與密碼登入；若是訪客升級，請回到寄出驗證信的裝置設定密碼。')
          }
        } else if (data.session && !data.session.user.is_anonymous && !readUpgradeMarker(data.session.user.id)) {
          settersRef.current.setConfirmedFromEmail(true)
        }
      }).catch(() => {})
    }
    const { data: authSub } = supabase.auth.onAuthStateChange(() => {
      queueMicrotask(refreshUser)
    })
    return () => {
      active = false
      controller.abort()
      authSub.subscription.unsubscribe()
    }
  }, [])
}

async function sendGuestUpgradeEmailAction(
  currentUser: User,
  accessToken: string | undefined,
  registrationEmail: string,
  callbacks: { setError: (msg: string) => void; setUpgradeNotice: (msg: string) => void },
) {
  if (!accessToken) throw new Error('missing session')
  if (!probeStorageWritable()) {
    callbacks.setError('瀏覽器無法儲存網站資料，無法完成註冊；請允許本站儲存資料後再試')
    return
  }
  await validateUpgradeEmail(registrationEmail)
  writeUpgradeMarker(currentUser.id, registrationEmail)
  const { error: updateError } = await supabase.auth.updateUser(
    { email: registrationEmail },
    { emailRedirectTo: authCallbackUrl() },
  )
  if (updateError) throw updateError
  callbacks.setUpgradeNotice('驗證信已寄出。請先完成 Email 驗證，再回來設定密碼；目前訪客身分的聚餐與紀錄都會保留。')
}

export type AuthActionParams = {
  mode: AuthMode
  email: string
  password: string
  displayName: string
  resumeUpgrade: boolean
  setError: (msg: string) => void
  setBusy: (busy: boolean) => void
  setResumeUpgrade: (v: boolean) => void
  setPendingUpgrade: (v: boolean) => void
  setUpgradeNotice: (msg: string) => void
  setConfirmExistingLogin: (v: boolean) => void
}

export function useAuthSubmitActions(p: AuthActionParams) {
  const nav = useNavigate()

  async function completePasswordUpgrade(currentUser: User, confirmed: boolean, hasMarker: boolean) {
    if (!confirmed) {
      p.setResumeUpgrade(false)
      p.setPendingUpgrade(hasMarker)
      p.setUpgradeNotice('請先完成 Email 驗證，再回來設定密碼。')
      return
    }
    const { error: passwordError } = await supabase.auth.updateUser({ password: p.password })
    if (passwordError) throw passwordError
    clearUpgradeMarker(currentUser.id)
    nav(consumeUpgradeReturnPath(currentUser.id), { replace: true })
  }

  async function submitStandardAuth(registrationEmail: string) {
    if (p.mode === 'register') {
      const { data, error: signUpError } = await supabase.auth.signUp({
        email: registrationEmail,
        password: p.password,
        options: { data: { display_name: p.displayName }, emailRedirectTo: authCallbackUrl() },
      })
      if (signUpError) p.setError(authErrorMessage(signUpError))
      else if (!data.session) p.setUpgradeNotice('驗證信已寄出。請完成 Email 驗證後回來登入。')
      else nav('/')
      return
    }
    const { error: signInError } = await supabase.auth.signInWithPassword({ email: p.email, password: p.password })
    if (signInError) p.setError(authErrorMessage(signInError))
    else nav('/')
  }

  async function submit(e: React.FormEvent) {
    e.preventDefault()
    p.setError('')
    const registrationEmail = p.email.trim()
    if (p.mode === 'register' && !isValidRegistrationEmail(registrationEmail)) {
      p.setError('請輸入完整的 Email，例如 you@example.com')
      return
    }
    p.setBusy(true)
    try {
      const { data: sessionData, error: sessionError } = await supabase.auth.getSession()
      if (sessionError) throw sessionError
      const intent = classifySubmitIntent(p.mode, p.resumeUpgrade, sessionData.session)
      if (intent.kind === 'complete-upgrade') {
        await completePasswordUpgrade(intent.user, intent.confirmed, intent.hasMarker)
      } else if (intent.kind === 'send-upgrade-email') {
        await sendGuestUpgradeEmailAction(intent.user, intent.accessToken, registrationEmail, p)
      } else if (intent.kind === 'confirm-switch') {
        p.setConfirmExistingLogin(true)
      } else {
        await submitStandardAuth(registrationEmail)
      }
    } catch (caught) {
      p.setError(authErrorMessage(caught instanceof Error ? caught : { message: '' }))
    } finally {
      p.setBusy(false)
    }
  }

  async function switchToExistingAccount() {
    p.setBusy(true)
    p.setError('')
    try {
      const { data } = await supabase.auth.getSession()
      if (!data.session?.access_token) throw new Error('missing session')
      try {
        await leaveRooms()
      } catch {
        p.setError('退出目前的聚餐失敗，仍保留訪客身分；請稍後再試')
        return
      }
      const { error: loginError } = await supabase.auth.signInWithPassword({ email: p.email, password: p.password })
      if (loginError) p.setError(authErrorMessage(loginError))
      else nav('/')
    } catch (caught) {
      p.setError(authErrorMessage(caught instanceof Error ? caught : { message: '' }))
    } finally {
      p.setBusy(false)
    }
  }

  return { submit, switchToExistingAccount }
}

export function useAuthState(initialMode: AuthMode) {
  const [mode, setMode] = useState<AuthMode>(initialMode)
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

  useAuthSync({ setUser, setResumeUpgrade, setPendingUpgrade, setMode, setEmail, setUpgradeNotice, setConfirmedFromEmail })

  const actions = useAuthSubmitActions({
    mode, email, password, displayName, resumeUpgrade,
    setError, setBusy, setResumeUpgrade, setPendingUpgrade, setUpgradeNotice, setConfirmExistingLogin,
  })

  return {
    mode, setMode, email, setEmail, password, setPassword, displayName, setDisplayName,
    error, setError, busy, user, confirmExistingLogin, setConfirmExistingLogin,
    upgradeNotice, resumeUpgrade, pendingUpgrade, confirmedFromEmail, ...actions,
  }
}
