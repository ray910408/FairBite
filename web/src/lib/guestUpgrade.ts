import type { User } from '@supabase/supabase-js'

export function guestRegistrationDismissKey(userId: string) {
  return `guest-registration-dismissed:${userId}`
}

export function wasGuestRegistrationDismissed(userId: string): boolean {
  try {
    return localStorage.getItem(guestRegistrationDismissKey(userId)) === '1'
  } catch {
    return false
  }
}

export function dismissGuestRegistration(userId: string): void {
  try {
    localStorage.setItem(guestRegistrationDismissKey(userId), '1')
  } catch {
    // Component state still hides the prompt when storage is blocked.
  }
}

// 封鎖網站資料時 localStorage 讀取會丟錯：當作沒有升級標記。
export function readUpgradeMarker(userId: string): string | null {
  try {
    return localStorage.getItem(`guest-upgrade:${userId}`)
  } catch {
    return null
  }
}

export function writeUpgradeMarker(userId: string, email: string): void {
  localStorage.setItem(`guest-upgrade:${userId}`, email.toLowerCase())
}

export function clearUpgradeMarker(userId: string): void {
  localStorage.removeItem(`guest-upgrade:${userId}`)
}

export function saveUpgradeReturnPath(userId: string, path: string): void {
  try {
    sessionStorage.setItem(`guest-upgrade-return:${userId}`, path)
  } catch {
    // Falls back to "/" after registration when storage is unavailable.
  }
}

export function consumeUpgradeReturnPath(userId: string): string {
  const key = `guest-upgrade-return:${userId}`
  const returnTo = sessionStorage.getItem(key) ?? '/'
  sessionStorage.removeItem(key)
  return returnTo
}

export function probeStorageWritable(): boolean {
  try {
    localStorage.setItem('storage-probe', '1')
    localStorage.removeItem('storage-probe')
    return true
  } catch {
    return false
  }
}

export function guestUpgradeState(user: User, marker: string | null) {
  const pending = !user.is_anonymous && !!marker
  const confirmed = pending && !!user.email_confirmed_at && user.email?.toLowerCase() === marker
  return { pending: pending && !confirmed, confirmed }
}
