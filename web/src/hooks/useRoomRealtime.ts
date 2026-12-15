import { useEffect, useState } from 'react'
import { supabase } from '../lib/supabase'
import type { Room } from '../lib/types'
import { getUid } from '../lib/uid'

const LOBBY_POLL_MS = 5_000

function roomRealtimeTables(roomId: string) {
  return [
    { table: 'rooms', filter: `id=eq.${roomId}` },
    { table: 'room_members', filter: `room_id=eq.${roomId}` },
    { table: 'draws', filter: `room_id=eq.${roomId}` },
    { table: 'votes', filter: `room_id=eq.${roomId}` },
    { table: 'location_change_votes', filter: `room_id=eq.${roomId}` },
    { table: 'shortlist_votes', filter: `room_id=eq.${roomId}` },
    { table: 'shortlist_picks', filter: `room_id=eq.${roomId}` },
  ]
}

export function useRoomRealtime(roomId: string, roomStatus: Room['status'] | undefined, refetch: () => Promise<void>) {
  const [myUserId, setMyUserId] = useState('')
  const [connected, setConnected] = useState(true)
  useEffect(() => {
    let live = true
    // 只合併背景事件。手動 refetch 仍能立即取代慢請求，動作按鈕要等最新一輪。
    let loading = false
    let dirty = false
    const refetchQuietly = () => {
      if (!live) return
      if (loading) {
        dirty = true
        return
      }
      loading = true
      void refetch().catch(() => undefined).finally(() => {
        loading = false
        if (dirty && live) {
          dirty = false
          refetchQuietly()
        }
      })
    }
    refetchQuietly()
    let coveredCommit: string | undefined
    const onChange = ({ commit_timestamp: commit }: { commit_timestamp?: string }) => {
      if (!live || (commit && commit === coveredCommit)) return
      coveredCommit = commit
      refetchQuietly()
    }
    let ch = supabase.channel(`room-${roomId}`)
    for (const t of roomRealtimeTables(roomId)) {
      ch = ch.on('postgres_changes', { event: '*', schema: 'public', table: t.table, filter: t.filter }, onChange)
    }
    ch.subscribe(status => {
      if (!live) return
      if (status === 'SUBSCRIBED') {
        setConnected(true)
        refetchQuietly()
      } else if (status === 'CHANNEL_ERROR' || status === 'TIMED_OUT' || status === 'CLOSED') {
        setConnected(false)
      }
    })
    // 私人廣播只提示重抓，沒有票數。保留 postgres_changes 做斷線或舊服務的備援。
    let votes: ReturnType<typeof supabase.channel> | undefined
    void getUid().then(uid => {
      if (!live) return
      setMyUserId(uid ?? '')
      if (!uid) return
      votes = supabase.channel(`vote:${uid}:${roomId}`, { config: { private: true } })
        .on('broadcast', { event: 'refresh' }, refetchQuietly)
        .subscribe()
    }, () => { if (live) setMyUserId('') })
    return () => {
      live = false
      supabase.removeChannel(ch)
      if (votes) supabase.removeChannel(votes)
    }
  }, [roomId, refetch])
  useLobbyPolling(roomStatus, refetch)
  return { myUserId, connected }
}

function useLobbyPolling(status: Room['status'] | undefined, refetch: () => Promise<void>) {
  useEffect(() => {
    if (status !== 'lobby') return
    let cancelled = false
    let timer: ReturnType<typeof setTimeout>
    const poll = async () => {
      await refetch().catch(() => undefined)
      if (!cancelled) timer = setTimeout(poll, LOBBY_POLL_MS)
    }
    timer = setTimeout(poll, LOBBY_POLL_MS)
    return () => {
      cancelled = true
      clearTimeout(timer)
    }
  }, [status, refetch])
}
