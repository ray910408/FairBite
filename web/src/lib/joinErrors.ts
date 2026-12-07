export const MAX_GUEST_NICKNAME_CHARS = 80

export function validGuestNickname(value: string): boolean {
  const trimmed = value.trim()
  return trimmed.length > 0 && [...trimmed].length <= MAX_GUEST_NICKNAME_CHARS
}

export function guestNicknameValidationMessage(value: string): string {
  if (!value) return ''
  const trimmed = value.trim()
  if (trimmed.length === 0) return '請輸入暱稱'
  if ([...trimmed].length > MAX_GUEST_NICKNAME_CHARS) return `暱稱最多 ${MAX_GUEST_NICKNAME_CHARS} 字`
  return ''
}

export function joinRoomErrorMessage(message?: string | null): string {
  if (message?.includes('頻繁')) return '嘗試過於頻繁，請稍後再試'
  if (message?.includes('人數已滿')) return '聚餐人數已滿'
  return '找不到這場聚餐，或聚餐已開始'
}

export function resolveInviteErrorMessage(message?: string | null): string {
  if (message?.includes('頻繁')) return '嘗試過於頻繁，請稍後再試'
  return '找不到這場聚餐，或聚餐已開始'
}
