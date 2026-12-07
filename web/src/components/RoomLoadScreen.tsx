import { Link } from 'react-router-dom'
import { Logo, Spinner } from './icons'

// 房間還沒載到（useRoom 的 room 為 null）時的整頁畫面：載入失敗、找不到（或不是成員）、讀取中
export function RoomLoadScreen({ loadError, notFound, onRetry }: {
  loadError: boolean
  notFound: boolean
  onRetry: () => void
}) {
  if (loadError) return (
    <main className="mx-auto flex min-h-screen max-w-sm flex-col items-center justify-center gap-4 p-6 text-center">
      <Logo className="h-12 w-12 opacity-60" />
      <p className="text-fg-muted">聚餐載入失敗，請稍後再試</p>
      <button type="button" className="btn btn-primary px-6" onClick={onRetry}>重試</button>
    </main>
  )
  return notFound ? (
    <main className="mx-auto flex min-h-screen max-w-sm flex-col items-center justify-center gap-4 p-6 text-center">
      <Logo className="h-12 w-12 opacity-60" />
      <p className="text-fg-muted">找不到這場聚餐，或你不是成員</p>
      <Link to="/" className="btn btn-primary px-6">回首頁</Link>
      {/* 背景分頁 token 過期且刷新失敗時，查詢會以 anon 身分送出而查無列；給一條不必離房的復原路 */}
      <button type="button" className="btn btn-quiet px-6" onClick={onRetry}>重試</button>
    </main>
  ) : (
    <div className="flex min-h-screen flex-col items-center justify-center gap-3 text-fg-muted">
      <Spinner className="h-7 w-7 text-brand" />
      <p className="text-sm">讀取聚餐…</p>
    </div>
  )
}
