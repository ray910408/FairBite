import { useEffect, useState } from 'react'
// HashRouter：GitHub Pages 是純靜態，/room/:id 深連結在 BrowserRouter 下會 404，
// 站內連結一律 hash URL，手打的路徑形式深連結由 public/404.html 轉回 hash 路由。
import { HashRouter, Routes, Route, Navigate, useParams } from 'react-router-dom'
import type { Session } from '@supabase/supabase-js'
import { supabase } from './lib/supabase'
import { Spinner } from './components/icons'
import AuthPage from './pages/AuthPage'
import HomePage from './pages/HomePage'
import HistoryPage from './pages/HistoryPage'
import RoomPage from './pages/RoomPage'
import JoinPage from './pages/JoinPage'

function useSession() {
  const [session, setSession] = useState<Session | null>(null)
  const [loading, setLoading] = useState(true)
  useEffect(() => {
    let active = true
    void supabase.auth.getSession()
      .then(({ data }) => {
        if (!active) return
        setSession(data.session)
        setLoading(false)
      })
      .catch(() => {
        if (active) setLoading(false)
      })
    const { data: sub } = supabase.auth.onAuthStateChange((_e, s) => setSession(s))
    return () => {
      active = false
      sub.subscription.unsubscribe()
    }
  }, [])
  return { session, loading }
}

function PageLoading({ text = '載入中…' }: { text?: string }) {
  return (
    <div className="flex min-h-screen flex-col items-center justify-center gap-3 text-fg-muted">
      <Spinner className="h-7 w-7 text-brand" />
      <p className="text-sm">{text}</p>
    </div>
  )
}

function Guard({ children }: { children: React.ReactNode }) {
  const { session, loading } = useSession()
  if (loading) return <PageLoading />
  if (!session) return <Navigate to="/auth" replace />
  return <>{children}</>
}

// /room/A → /room/B（多房籍退房框的「回到 X」）不換元件實例的話，上一房的 state、ref
// （useRoom 快照、凍結的投票順序、上一個階段）會帶進新房；以房號當 key 強制重新掛載
function RoomRoute() {
  const { id } = useParams()
  return <RoomPage key={id} />
}

export default function App() {
  return (
    <HashRouter>
      <Routes>
        <Route path="/auth" element={<AuthPage />} />
        <Route path="/join/:code" element={<JoinPage />} />
        <Route path="/" element={<Guard><HomePage /></Guard>} />
        <Route path="/history" element={<Guard><HistoryPage /></Guard>} />
        <Route path="/room/:id" element={<Guard><RoomRoute /></Guard>} />
        <Route path="*" element={<Navigate to="/" replace />} />
      </Routes>
    </HashRouter>
  )
}
