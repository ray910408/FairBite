export function normalizeInviteCode(value: string): string {
  return value.trim().toUpperCase()
}

// 從貼上的文字取出邀請碼：房間標頭的邀請碼鈕複製的是 /join 連結，貼進只收 12 碼的欄位
// 會被 maxLength 截成「https://fair」。不是連結就回 null，交給欄位原本的輸入處理
export function inviteCodeFromLink(text: string): string | null {
  return text.match(/#\/join\/([0-9A-F]{12})(?![0-9A-F])/i)?.[1].toUpperCase() ?? null
}

export function buildInviteUrl(code: string, location?: Pick<Location, 'origin' | 'pathname' | 'search'>): string {
  const current = location ?? (typeof window === 'undefined'
    ? { origin: '', pathname: '', search: '' }
    : window.location)
  return `${current.origin}${current.pathname}${current.search}#/join/${encodeURIComponent(normalizeInviteCode(code))}`
}

export type CopyState = 'idle' | 'copied' | 'error'

export async function copyInviteLink(
  url: string,
  clipboard: Pick<Clipboard, 'writeText'> = navigator.clipboard,
): Promise<CopyState> {
  try {
    await clipboard.writeText(url)
    return 'copied'
  } catch {
    return 'error'
  }
}

// 手機的系統分享面板一鍵丟 LINE；使用者取消不算失敗，其他失敗退回複製
export async function shareInviteLink(
  url: string,
  code: string,
  share: Navigator['share'] = data => navigator.share(data),
  clipboard?: Pick<Clipboard, 'writeText'>,
): Promise<CopyState> {
  try {
    await share({ title: '今天吃什麼', text: `一起決定吃哪家！邀請碼 ${code}`, url })
    return 'idle'
  } catch (e) {
    if (e instanceof DOMException && e.name === 'AbortError') return 'idle'
    return copyInviteLink(url, clipboard)
  }
}
