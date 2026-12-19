// @vitest-environment jsdom
import { act, renderHook } from '@testing-library/react'
import { useState } from 'react'
import { beforeEach, describe, expect, it, onTestFinished, vi } from 'vitest'
import type { Room, ShortlistPickRow, VoteRow } from '../lib/types'
import { deferred } from '../test/dom'
import { pickShortlist, voteRoom } from '../lib/api'
import { VETO_QUOTA } from '../lib/votes'
import { useRoom } from './useRoom'

vi.mock('../lib/api', () => ({ voteRoom: vi.fn(), pickShortlist: vi.fn() }))

// 行為測試：真的 React hooks 跑在 jsdom 上，只在模組邊界 mock——lib/supabase（PostgREST 查詢與
// Realtime channel）、lib/uid。斷言只看 hook 每次重畫回傳的值、refetch() 的 resolve／reject，
// 以及送出去的查詢，不看 hook 內部有幾個 state、effect 排第幾個。

type RoomsReply = { data: Room | null; error: { code: string } | null }

const mocks = vi.hoisted(() => {
  const state = { room: null as unknown, roomsReplies: [] as Promise<RoomsReply>[], picks: [] as ShortlistPickRow[],
    votes: [] as VoteRow[] }
  const rpc = vi.fn((_name: string, _args: { p_room_id: string }) => ({
    abortSignal: () => (state.roomsReplies.shift() ?? Promise.resolve({ data: state.room, error: null }))
      .then(({ data, error }) => ({ data: data ? { room: data, members: [], candidates: [], draw: null, votes: state.votes,
        locationVotes: [], shortlistVotes: [], shortlistPicks: state.picks } : null, error })),
  }))
  // Realtime：記下每個 channel 各表的 postgres_changes handler 與 subscribe 的狀態回呼，測試拿來推事件
  type Change = (payload: { commit_timestamp?: string }) => void
  type Channel = { handlers: Map<string, Change>; status?: (status: string) => void }
  const channels: Channel[] = []
  const channel = vi.fn((_topic: string, _options?: unknown) => {
    const record: Channel = { handlers: new Map() }
    channels.push(record)
    const api = {
      on(event: string, filter: { table: string; event: string }, handler: Change) {
        record.handlers.set(event === 'broadcast' ? filter.event : filter.table, handler)
        return api
      },
      subscribe(callback?: (status: string) => void) {
        record.status = callback
        return api
      },
    }
    return api
  })
  return { state, rpc, channel, channels, removeChannel: vi.fn() }
})

vi.mock('../lib/supabase', () => ({
  supabase: { rpc: mocks.rpc, channel: mocks.channel, removeChannel: mocks.removeChannel },
}))
vi.mock('../lib/uid', () => ({ getUid: vi.fn(async () => 'me') }))

const ROOM_TABLES = ['rooms', 'room_members', 'room_candidates', 'draws', 'votes', 'location_change_votes',
  'shortlist_votes', 'shortlist_picks']

// draw_version 當作「哪一輪的資料」的標記
function room(status: Room['status'], drawVersion = 0): Room {
  return {
    id: 'room-1', code: 'ABC123', host_id: 'host-1', status,
    exploration: 'balanced', meal_time: null, cuisine_filter: false, accessibility_mode: false, draw_version: drawVersion, search_version: 0,
    has_location: true,
  }
}

const found = (data: Room): RoomsReply => ({ data, error: null })

// 下一輪 rooms 查詢的回應：resolve 放行、reject 模擬查詢拋錯、不動就一直卡著
function nextRooms() {
  const reply = deferred<RoomsReply>()
  mocks.state.roomsReplies.push(reply.promise)
  return reply
}

const rounds = () => mocks.rpc.mock.calls.length

// fake timers 下推進時間並把途中的 state 更新畫出來：RTL 的 waitFor 不會推 vitest 的假時鐘
async function advance(ms: number) {
  await act(() => vi.advanceTimersByTimeAsync(ms))
}

// 跟 runAction 一樣在 await refetch() 之後才解鎖按鈕：記下每次重畫時的房間與鎖，
// 看得出解鎖的那一刻畫面上是不是新資料
function renderRoom() {
  const renders: Array<{ room: Room | null; released: boolean }> = []
  const view = renderHook(() => {
    const data = useRoom('room-1')
    const [released, setReleased] = useState(false)
    renders.push({ room: data.room, released })
    return { ...data, release: () => setReleased(true) }
  })
  const versions = () => renders.map(r => r.room?.draw_version)
  const releasedVersions = () => [...new Set(renders.filter(r => r.released).map(r => r.room?.draw_version))]
  return { ...view, versions, releasedVersions }
}

// 進房那輪（mount 的 refetch）已寫進 state
async function mountRoom(status: Room['status'] = 'voting') {
  mocks.state.room = room(status, 1)
  const view = renderRoom()
  await advance(0)
  expect(view.result.current.room).toEqual(room(status, 1))
  return view
}

// 背景重抓沒人 await：reject 沒接住會變成 unhandled rejection，這裡收集起來直接斷言
function captureUnhandled() {
  const reasons: unknown[] = []
  const listener = (reason: unknown) => { reasons.push(reason) }
  process.on('unhandledRejection', listener)
  onTestFinished(() => { process.off('unhandledRejection', listener) })
  return reasons
}

beforeEach(() => {
  vi.useFakeTimers()
  mocks.state.room = null
  mocks.state.picks = []
  mocks.state.votes = []
  vi.mocked(pickShortlist).mockReset()
  vi.mocked(voteRoom).mockReset()
  mocks.state.roomsReplies.length = 0
  mocks.channels.length = 0
  mocks.channel.mockClear()
  mocks.removeChannel.mockClear()
  mocks.rpc.mockClear()
})

describe('useRoom lobby Realtime fallback', () => {
  it('lobby 單飛 refetch 完成後才排下一輪，in-flight cleanup 不重排', async () => {
    const { unmount } = await mountRoom('lobby')
    expect(rounds()).toBe(1)

    const second = nextRooms()
    await advance(4_999)
    expect(rounds()).toBe(1)
    await advance(1)
    expect(rounds()).toBe(2)
    expect(mocks.rpc.mock.calls).toEqual([
      ['room_snapshot', { p_room_id: 'room-1' }],
      ['room_snapshot', { p_room_id: 'room-1' }],
    ])

    await advance(10_000)
    expect(rounds()).toBe(2) // 上一輪還在飛，不疊新的

    second.resolve(found(room('lobby')))
    await advance(0)
    const third = nextRooms()
    await advance(4_999)
    expect(rounds()).toBe(2)
    await advance(1)
    expect(rounds()).toBe(3)

    unmount() // 第三輪還在飛時卸載：它回來之後不再排下一輪
    third.resolve(found(room('lobby')))
    await advance(10_000)
    expect(rounds()).toBe(3)
  })

  it('非 lobby 不輪詢', async () => {
    await mountRoom('voting')
    await advance(60_000)
    expect(rounds()).toBe(1)
  })

  it('離開 lobby 就取消已排好的下一輪', async () => {
    const { result } = await mountRoom('lobby')
    await advance(3_000)
    nextRooms().resolve(found(room('voting')))
    await act(() => result.current.refetch())
    expect(result.current.room?.status).toBe('voting')
    await advance(60_000)
    expect(rounds()).toBe(2)
  })

  it('輪詢某一輪失敗：不外漏 unhandled rejection，照樣排下一輪', async () => {
    const unhandled = captureUnhandled()
    await mountRoom('lobby')
    const failed = nextRooms()
    await advance(5_000)
    expect(rounds()).toBe(2)
    failed.reject(new Error('boom'))
    await advance(0)
    await advance(5_000)
    expect(rounds()).toBe(3)
    expect(unhandled).toEqual([])
  })
})

describe('useRoom 背景重抓', () => {
  it('進房、連上 Realtime、收到變更（合併在途事件並補抓）都會重抓；查詢拋錯不外漏 unhandled rejection', async () => {
    const unhandled = captureUnhandled()
    const boom = new Error('boom')
    mocks.state.room = room('voting')

    const onMount = nextRooms()
    const { unmount } = renderRoom()
    expect(rounds()).toBe(1)
    onMount.reject(boom)
    await advance(0)

    const onSubscribed = nextRooms()
    act(() => { mocks.channels[0].status?.('SUBSCRIBED') })
    expect(rounds()).toBe(2)
    onSubscribed.reject(boom)
    await advance(0)

    // 改寫候選的交易一定也寫 rooms，所以不訂閱逐列候選事件。
    expect([...mocks.channels[0].handlers.keys()].sort())
      .toEqual(ROOM_TABLES.filter(t => t !== 'room_candidates').sort())
    const change = (table: string, commit_timestamp?: string) =>
      mocks.channels[0].handlers.get(table)?.({ commit_timestamp })
    const onVote = nextRooms()
    change('votes', '2026-10-20T12:00:00.100Z')
    expect(rounds()).toBe(3) // 第一個事件就抓，不等
    change('rooms', '2026-10-20T12:00:00.100Z')
    await advance(1_000)
    expect(rounds()).toBe(3) // 同一筆交易（同 commit_timestamp）的其餘事件不再重抓

    // 在途期間多筆交易合成一次補抓，失敗也要放行。
    const onNextCommit = nextRooms()
    change('rooms', '2026-10-20T12:00:00.250Z')
    change('votes', '2026-10-20T12:00:00.350Z')
    expect(rounds()).toBe(3)
    onVote.reject(boom)
    await advance(0)
    expect(rounds()).toBe(4)
    onNextCommit.reject(boom)
    await advance(0)

    const unstamped = [nextRooms(), nextRooms()]
    change('votes')
    change('votes')
    expect(rounds()).toBe(5)
    unstamped[0].resolve(found(room('voting', 2)))
    await advance(0)
    expect(rounds()).toBe(6)
    change('votes')
    unmount()
    unstamped[1].reject(boom)
    await advance(0)
    change('votes', '2026-10-20T12:00:01.000Z')
    expect(rounds()).toBe(6) // 卸載後舊 channel 還在派發的事件不重抓

    expect(unhandled).toEqual([])
  })
})

it('投票私人訊號立刻重抓，和原訂閱共用在途限制，離房後兩個訂閱都清除', async () => {
  const { unmount } = await mountRoom()
  expect(mocks.channel).toHaveBeenCalledWith('vote:me:room-1', { config: { private: true } })
  const refresh = mocks.channels[1].handlers.get('refresh')!
  const pending = nextRooms()
  refresh({})
  expect(rounds()).toBe(2)
  refresh({})
  mocks.channels[0].handlers.get('votes')!({})
  expect(rounds()).toBe(2)
  pending.resolve(found(room('voting', 2)))
  await advance(0)
  expect(rounds()).toBe(3)
  unmount()
  expect(mocks.removeChannel).toHaveBeenCalledTimes(2)
  refresh({})
  expect(rounds()).toBe(3)
})

describe('useRoom refetch 房間消失', () => {
  it('查無列（房間已刪）清掉舊 room，頁面才會顯示找不到房間', async () => {
    const { result } = await mountRoom()
    nextRooms().resolve({ data: null, error: { code: 'PGRST116' } })
    await act(() => result.current.refetch())
    expect(result.current.room).toBeNull()
    expect(result.current.notFound).toBe(true)
    expect(result.current.loadError).toBe(false)
  })

  it('暫時性錯誤保留舊 room（只亮 loadError）', async () => {
    const { result } = await mountRoom()
    const before = result.current.room
    nextRooms().resolve({ data: null, error: { code: '57014' } })
    await act(async () => {
      await expect(result.current.refetch()).rejects.toMatchObject({ code: '57014' })
    })
    expect(result.current.room).toBe(before)
    expect(result.current.loadError).toBe(true)
    expect(result.current.notFound).toBe(false)
  })
})

// 動作成功後 await refetch() 才解鎖按鈕：Realtime 剛好觸發新的一輪時，舊輪若提早 resolve，
// 按鈕會在新資料寫入前就解鎖，按下去伺服器回「房間狀態已變更」
describe('useRoom refetch 被新一輪取代', () => {
  it('舊輪等到新一輪把資料寫進 state 才 resolve', async () => {
    const { result, versions, releasedVersions } = await mountRoom()
    const a = nextRooms()
    const b = nextRooms()
    let aDone = false
    const first = result.current.refetch().then(() => {
      aDone = true
      result.current.release()
    })
    const second = result.current.refetch()

    a.resolve(found(room('voting', 2)))
    await advance(0)
    expect(aDone).toBe(false) // A 的結果作廢，但不能先 resolve
    expect(result.current.room?.draw_version).toBe(1)

    b.resolve(found(room('voting', 3)))
    await advance(0)
    await Promise.all([first, second])
    expect(result.current.room?.draw_version).toBe(3)
    expect(releasedVersions()).toEqual([3]) // 解鎖的那一刻畫面已是新一輪的資料
    expect(versions()).not.toContain(2) // A 的資料從沒寫進 state
  })

  // supabase-js 沒有預設 timeout：行動網路半開連線時，中間那一輪可能永遠不回來
  it('取代它的那一輪卡住時，舊輪等到之後任何一輪寫進 state 就 resolve', async () => {
    const { result, versions, releasedVersions } = await mountRoom()
    const a = nextRooms()
    nextRooms() // B 卡住
    let aDone = false
    void result.current.refetch().then(() => {
      aDone = true
      result.current.release()
    })
    void result.current.refetch()

    a.resolve(found(room('voting', 2)))
    await advance(0)
    expect(aDone).toBe(false) // A 完成時已被 B 取代

    const c = nextRooms()
    const third = result.current.refetch() // A 完成之後才開始的 C
    c.resolve(found(room('voting', 3)))
    await advance(0)
    await third
    expect(aDone).toBe(true)
    expect(result.current.room?.draw_version).toBe(3)
    expect(releasedVersions()).toEqual([3])
    expect(versions()).not.toContain(2)
  })

  it('舊輪比新一輪晚完成：新一輪已寫進 state，舊輪直接 resolve 不空等', async () => {
    const { result, versions } = await mountRoom()
    const a = nextRooms()
    let aDone = false
    void result.current.refetch().then(() => { aDone = true })
    nextRooms().resolve(found(room('voting', 3)))
    await act(() => result.current.refetch())
    expect(result.current.room?.draw_version).toBe(3)

    a.resolve(found(room('voting', 2)))
    await advance(0)
    expect(aDone).toBe(true)
    expect(result.current.room?.draw_version).toBe(3)
    expect(versions()).not.toContain(2)
  })

  it('取代它的那一輪失敗時，舊輪一起 reject（runAction 才會說重新載入失敗）', async () => {
    const { result } = await mountRoom()
    const a = nextRooms()
    const b = nextRooms()
    const settled = Promise.allSettled([result.current.refetch(), result.current.refetch()])

    a.resolve(found(room('voting', 2)))
    await advance(0)
    const offline = new Error('offline')
    b.reject(offline)
    await advance(0)
    expect(await settled).toEqual([
      { status: 'rejected', reason: offline }, { status: 'rejected', reason: offline },
    ])
  })

  it('被取代的那一輪失敗只影響自己：排隊的舊輪照樣等最新一輪', async () => {
    const { result } = await mountRoom()
    const a = nextRooms()
    const b = nextRooms()
    const c = nextRooms()
    let aOutcome: 'resolved' | 'rejected' | undefined
    void result.current.refetch().then(() => { aOutcome = 'resolved' }, () => { aOutcome = 'rejected' })
    const second = Promise.allSettled([result.current.refetch()])
    const third = result.current.refetch()

    a.resolve(found(room('voting', 2)))
    await advance(0)
    const offline = new Error('offline')
    b.reject(offline)
    await advance(0)
    expect(await second).toEqual([{ status: 'rejected', reason: offline }])
    expect(aOutcome).toBeUndefined() // B 失敗時已被 C 取代，不連累 A

    c.resolve(found(room('voting', 3)))
    await advance(0)
    await third
    expect(aOutcome).toBe('resolved')
    expect(result.current.room?.draw_version).toBe(3)
  })
})

describe('useRoom 快照與延遲回應', () => {
  it('下一輪快照先抵達，舊投票成功也不能把票加回來', async () => {
    const { result } = await mountRoom()
    const old = deferred<null>()
    vi.mocked(voteRoom).mockReturnValueOnce(old.promise)
    const request = result.current.toggleVote('r1', 'up')
    expect(voteRoom).toHaveBeenCalledWith('room-1', { restaurantId: 'r1', kind: 'up', op: 'cast', version: 0 })
    mocks.state.room = { ...room('voting', 1), search_version: 1 }
    await act(() => result.current.refetch())
    expect(result.current.pendingVoteIds.size).toBe(0)
    expect(result.current.ups.r1).toBeUndefined()
    await act(async () => { old.resolve(null); await request })
    expect(result.current.room?.search_version).toBe(1)
    expect(result.current.hasMyVote('r1', 'up')).toBe(false)
    expect(result.current.ups.r1).toBeUndefined()
  })

  it('連續圈選可同時預覽，擋同店重送，失敗只撤回該店', async () => {
    const { result } = await mountRoom('shortlisting')
    const first = deferred<string>()
    const second = deferred<null>()
    vi.mocked(pickShortlist).mockReturnValueOnce(first.promise).mockReturnValueOnce(second.promise)
    let a!: Promise<string | null>
    let b!: Promise<string | null>
    act(() => {
      a = result.current.togglePick('r1')
      void result.current.togglePick('r1')
      b = result.current.togglePick('r2')
    })
    expect(pickShortlist).toHaveBeenCalledTimes(2)
    expect(result.current.pendingPickIds).toEqual(new Set(['r1', 'r2']))
    expect(result.current.shortlistPicks.map(p => p.restaurant_id)).toEqual(['r1', 'r2'])
    await act(async () => { second.resolve(null); await b })
    expect(result.current.pendingPickIds).toEqual(new Set(['r1']))
    await act(async () => { first.resolve('額度已滿'); expect(await a).toBe('額度已滿') })
    expect(result.current.shortlistPicks.map(p => p.restaurant_id)).toEqual(['r2'])
    expect(result.current.pendingPickIds.size).toBe(0)

    const retract = deferred<null>()
    vi.mocked(pickShortlist).mockReturnValueOnce(retract.promise)
    act(() => { a = result.current.togglePick('r2') })
    expect(pickShortlist).toHaveBeenLastCalledWith('room-1', 'r2', 'retract', 0)
    expect(result.current.shortlistPicks).toEqual([])
    await act(async () => { retract.reject(new Error('offline')); expect(await a).toContain('無法連線') })
    expect(result.current.shortlistPicks.map(p => p.restaurant_id)).toEqual(['r2'])
  })

  it('圈選途中有其他快照抵達，保留預覽到提交後補抓，不重複計數', async () => {
    const { result } = await mountRoom('shortlisting')
    const sent = deferred<null>()
    vi.mocked(pickShortlist).mockReturnValueOnce(sent.promise)
    let request!: Promise<string | null>
    act(() => { request = result.current.togglePick('r1') })
    mocks.state.room = room('shortlisting', 2)
    await act(() => result.current.refetch())
    expect(result.current.shortlistPicks).toHaveLength(1)
    const refresh = nextRooms()
    sent.resolve(null)
    await advance(0)
    expect(result.current.pendingPickIds.has('r1')).toBe(true)
    mocks.state.picks = [{ room_id: 'room-1', user_id: 'me', restaurant_id: 'r1' }]
    await act(async () => { refresh.resolve(found(room('shortlisting', 3))); await request })
    expect(result.current.pendingPickIds.size).toBe(0)
    expect(result.current.shortlistPicks).toEqual(mocks.state.picks)
  })

  it('同輪取消初選再開始時，舊圈選回應不能覆寫新快照', async () => {
    const { result } = await mountRoom('shortlisting')
    const old = deferred<null>()
    vi.mocked(pickShortlist).mockReturnValueOnce(old.promise)
    let request!: Promise<string | null>
    act(() => { request = result.current.togglePick('r1') })
    mocks.state.room = room('candidates', 1)
    await act(() => result.current.refetch())
    expect(result.current.pendingPickIds.size).toBe(0)
    expect(result.current.shortlistPicks).toEqual([])
    mocks.state.room = room('shortlisting', 1)
    await act(() => result.current.refetch())
    await act(async () => { old.resolve(null); await request })
    expect(result.current.shortlistPicks).toEqual([])
  })

  it('409 補抓一次，保留伺服器錯誤且不重送投票', async () => {
    const { result } = await mountRoom()
    vi.mocked(voteRoom).mockClear().mockResolvedValueOnce({ conflict: '搜尋批次已更新' })
    mocks.state.room = { ...room('candidates', 1), search_version: 1 }
    await act(async () => {
      expect(await result.current.toggleVote('r1', 'up')).toBe('搜尋批次已更新')
    })
    expect(voteRoom).toHaveBeenCalledOnce()
    expect(rounds()).toBe(2)
    expect(result.current.room?.status).toBe('candidates')
  })

  it('快照格式不符就保留舊資料，下一次成功時復原', async () => {
    const { result } = await mountRoom()
    const before = result.current.room
    mocks.state.room = { ...before, search_version: null }
    await act(async () => { await expect(result.current.refetch()).rejects.toThrow('room_snapshot') })
    expect(result.current.room).toBe(before)
    expect(result.current.loadError).toBe(true)
    mocks.state.room = room('voting', 2)
    await act(() => result.current.refetch())
    expect(result.current.loadError).toBe(false)
    expect(result.current.room?.draw_version).toBe(2)
  })

  it('Realtime 斷線時，投票成功主動抓回權威快照', async () => {
    const { result } = await mountRoom()
    act(() => mocks.channels[0].status?.('CHANNEL_ERROR'))
    expect(result.current.connected).toBe(false)
    vi.mocked(voteRoom).mockResolvedValueOnce(null)
    mocks.state.room = room('pending', 2)
    await act(async () => { await result.current.toggleVote('r1', 'up') })
    expect(rounds()).toBe(2)
    expect(result.current.room?.status).toBe('pending')
  })

  it('投票送出前就顯示，擋同店重送，不同店可同時送，失敗只撤回該店', async () => {
    const { result } = await mountRoom()
    const up = deferred<string>()
    const veto = deferred<null>()
    vi.mocked(voteRoom).mockReturnValueOnce(up.promise).mockReturnValueOnce(veto.promise)
    let a!: Promise<string | null>
    let b!: Promise<string | null>
    act(() => {
      a = result.current.toggleVote('r1', 'up')
      void result.current.toggleVote('r1', 'up')
      b = result.current.toggleVote('r2', 'veto')
    })
    expect(voteRoom).toHaveBeenCalledTimes(2)
    expect(result.current.hasMyVote('r1', 'up')).toBe(true)
    expect(result.current.ups.r1).toBe(1)
    expect(result.current.vetoesRemaining).toBe(VETO_QUOTA - 1)
    expect(result.current.votesByMember.me).toBe(2)
    expect(result.current.pendingVoteIds).toEqual(new Set(['r1', 'r2']))
    await act(async () => { veto.resolve(null); await b })
    expect(result.current.pendingVoteIds).toEqual(new Set(['r1']))
    await act(async () => { up.resolve('投票失敗'); expect(await a).toBe('投票失敗') })
    expect(result.current.hasMyVote('r1', 'up')).toBe(false)
    expect(result.current.ups.r1).toBeUndefined()
    expect(result.current.hasMyVote('r2', 'veto')).toBe(true)
    expect(result.current.pendingVoteIds.size).toBe(0)
    expect(rounds()).toBe(1)
  })

  it('投票途中有其他快照抵達，保留預覽到提交後補抓，不重複計票', async () => {
    const { result } = await mountRoom()
    const sent = deferred<null>()
    vi.mocked(voteRoom).mockReturnValueOnce(sent.promise)
    let request!: Promise<string | null>
    act(() => { request = result.current.toggleVote('r1', 'up') })
    mocks.state.room = room('voting', 2)
    await act(() => result.current.refetch())
    expect(result.current.ups.r1).toBe(1)
    const refresh = nextRooms()
    sent.resolve(null)
    await advance(0)
    expect(result.current.pendingVoteIds.has('r1')).toBe(true)
    mocks.state.votes = [{ room_id: 'room-1', user_id: 'me', restaurant_id: 'r1', kind: 'up' }]
    await act(async () => { refresh.resolve(found(room('voting', 3))); await request })
    expect(result.current.pendingVoteIds.size).toBe(0)
    expect(result.current.ups.r1).toBe(1)
  })

  it('同一份快照上仍會即時反映投票和收回', async () => {
    const { result } = await mountRoom()
    vi.mocked(voteRoom).mockResolvedValue(null)
    await act(async () => { await result.current.toggleVote('r1', 'up') })
    expect(result.current.ups.r1).toBe(1)
    await act(async () => { await result.current.toggleVote('r1', 'up') })
    expect(voteRoom).toHaveBeenLastCalledWith('room-1', { restaurantId: 'r1', kind: 'up', op: 'retract', version: 0 })
    expect(result.current.ups.r1).toBeUndefined()
  })
})
