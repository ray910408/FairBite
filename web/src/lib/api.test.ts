import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

const mocks = vi.hoisted(() => ({ getSession: vi.fn() }))

function deferred<T>() {
  let resolve!: (value: T) => void
  const promise = new Promise<T>(r => { resolve = r })
  return { promise, resolve }
}

vi.mock('./supabase', () => ({
  supabase: { auth: { getSession: mocks.getSession } },
}))

import {
  cancelShortlist, chooseLocation, confirmDraw, editConditions, pickShortlist, redrawRoom, searchRoom, voteLocation,
  voteShortlist, voteRoom, drawRoom, startVoting,
} from './api'

const degradedWarning = '外部搜尋暫時失敗，本次使用 30 天內的快取資料'

describe('searchRoom', () => {
  beforeEach(() => {
    mocks.getSession.mockResolvedValue({ data: { session: { access_token: 'token' } } })
    vi.unstubAllGlobals()
  })

  it('投票要求精簡回應，投票與搜尋的版本 0 不可遺漏', async () => {
    const send = vi.fn()
      .mockResolvedValueOnce(new Response(null, { status: 204 }))
      .mockResolvedValueOnce(new Response(JSON.stringify({ degraded: true })))
    vi.stubGlobal('fetch', send)
    await expect(voteRoom('room-1', { restaurantId: 'a', kind: 'up', op: 'cast', version: 0 })).resolves.toBeNull()
    await expect(searchRoom('room-1', { version: 0 })).resolves.toEqual({ error: null, warning: degradedWarning })
    expect(JSON.parse(send.mock.calls[0][1].body)).toEqual({
      restaurant_id: 'a', kind: 'up', op: 'cast', version: 0, compact: true,
    })
    expect(JSON.parse(send.mock.calls[1][1].body)).toEqual({ version: 0 })
  })

  it.each([startVoting, drawRoom, editConditions, cancelShortlist])('房主命令送出所見的搜尋輪次 %s', async send => {
    const fetch = vi.fn().mockResolvedValue(new Response(null, { status: 204 }))
    vi.stubGlobal('fetch', fetch)
    await send('room-1', 5)
    expect(JSON.parse(fetch.mock.calls[0][1].body)).toEqual({ version: 5 })
  })

  it('搜尋版本過期時回報衝突給畫面補抓', async () => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response(JSON.stringify({ error: '搜尋批次已更新' }), { status: 409 })))
    await expect(searchRoom('room-1', { version: 3 })).resolves.toEqual({
      error: '搜尋批次已更新', warning: null, conflict: true,
    })
  })

  it('422 全排除時保留 degraded warning', async () => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response(JSON.stringify({
      error: 'no_candidates',
      excluded_by: { budget: 2 },
      degraded: true,
    }), { status: 422, headers: { 'Content-Type': 'application/json' } })))

    await expect(searchRoom('room-1')).resolves.toEqual({
      error: '找不到符合所有條件的餐廳。\n最主要原因：預算（排除 2 家）。\n請放寬條件後再試。',
      warning: degradedWarning,
    })
  })

  it('422 菜系排除時顯示菜系 label', async () => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response(JSON.stringify({
      error: 'no_candidates',
      excluded_by: { cuisine: 3 },
    }), { status: 422, headers: { 'Content-Type': 'application/json' } })))

    await expect(searchRoom('room-1')).resolves.toEqual({
      error: '找不到符合所有條件的餐廳。\n最主要原因：菜系（排除 3 家）。\n請放寬條件後再試。',
      warning: null,
    })
  })

  // 嚴格禁忌的定向檢索掛掉＝結果集不完整。這時「請放寬條件」與「請換地點」都是錯的
  // 建議，使用者照做也不會有結果——唯一有用的是重試。
  it('422 嚴格禁忌檢索失敗時改叫人重試，不叫人放寬條件', async () => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response(JSON.stringify({
      error: 'no_candidates',
      excluded_by: { dietary: 4 },
      unfulfilled_dietary_terms: ['vegetarian'],
    }), { status: 422, headers: { 'Content-Type': 'application/json' } })))

    await expect(searchRoom('room-3')).resolves.toEqual({
      error: '「素食」的搜尋暫時失敗，這次的結果不完整，放寬條件不會有幫助。請稍後再試一次。',
      warning: null,
    })
  })

  it('422 no_restaurants_in_range 也吃 unfulfilled_dietary_terms', async () => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response(JSON.stringify({
      error: 'no_restaurants_in_range',
      message: '此位置附近沒有餐廳資料',
      unfulfilled_dietary_terms: ['vegetarian'],
      degraded: true,
    }), { status: 422, headers: { 'Content-Type': 'application/json' } })))

    await expect(searchRoom('room-3')).resolves.toEqual({
      error: '「素食」的搜尋暫時失敗，這次的結果不完整，放寬條件不會有幫助。請稍後再試一次。',
      warning: degradedWarning,
    })
  })

  it('422 unfulfilled_dietary_terms 為空陣列時維持原本的放寬建議', async () => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response(JSON.stringify({
      error: 'no_candidates',
      excluded_by: { dietary: 4 },
      unfulfilled_dietary_terms: [],
    }), { status: 422, headers: { 'Content-Type': 'application/json' } })))

    await expect(searchRoom('room-3')).resolves.toEqual({
      error: '找不到符合所有條件的餐廳。\n最主要原因：飲食禁忌（排除 4 家）。\n請放寬條件後再試。',
      warning: null,
    })
  })

  it('422 無附近餐廳時保留 degraded warning', async () => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response(JSON.stringify({
      error: 'no_restaurants_in_range',
      message: '此位置附近沒有餐廳資料',
      degraded: true,
    }), { status: 422, headers: { 'Content-Type': 'application/json' } })))

    await expect(searchRoom('room-2')).resolves.toEqual({
      error: '此位置附近沒有餐廳資料',
      warning: degradedWarning,
    })
  })

  it('auth 完成後才在 fetch 邊界通知 request start', async () => {
    const auth = deferred<{ data: { session: { access_token: string } } }>()
    const onRequestStart = vi.fn()
    const fetchStub = vi.fn().mockResolvedValue(
      new Response(JSON.stringify({ degraded: false })))
    mocks.getSession.mockReturnValue(auth.promise)
    vi.stubGlobal('fetch', fetchStub)

    const request = searchRoom('room-boundary', { onRequestStart })
    await Promise.resolve()
    expect(onRequestStart).not.toHaveBeenCalled()
    expect(fetchStub).not.toHaveBeenCalled()

    auth.resolve({ data: { session: { access_token: 'token' } } })
    await expect(request).resolves.toEqual({ error: null, warning: null })
    expect(onRequestStart).toHaveBeenCalledTimes(1)
    expect(fetchStub).toHaveBeenCalledTimes(1)
    expect(onRequestStart.mock.invocationCallOrder[0])
      .toBeLessThan(fetchStub.mock.invocationCallOrder[0])
  })

  it('auth pending 時 abort，完成後不通知也不 fetch', async () => {
    const auth = deferred<{ data: { session: { access_token: string } } }>()
    const onRequestStart = vi.fn()
    const fetchStub = vi.fn()
    const controller = new AbortController()
    mocks.getSession.mockReturnValue(auth.promise)
    vi.stubGlobal('fetch', fetchStub)

    const request = searchRoom('room-abort', {
      signal: controller.signal,
      onRequestStart,
    })
    controller.abort()
    auth.resolve({ data: { session: { access_token: 'token' } } })

    await expect(request).rejects.toMatchObject({ name: 'AbortError' })
    expect(onRequestStart).not.toHaveBeenCalled()
    expect(fetchStub).not.toHaveBeenCalled()
  })
})

describe('editConditions', () => {
  beforeEach(() => {
    mocks.getSession.mockResolvedValue({ data: { session: { access_token: 'token' } } })
    vi.unstubAllGlobals()
  })

  it('透過共用 POST action 呼叫 endpoint，204 回傳 null', async () => {
    const fetchStub = vi.fn().mockResolvedValue(new Response(null, { status: 204 }))
    vi.stubGlobal('fetch', fetchStub)

    await expect(editConditions('room-1', 3)).resolves.toBeNull()
    expect(fetchStub).toHaveBeenCalledWith('/api/rooms/room-1/edit-conditions', expect.objectContaining({
      method: 'POST',
      headers: expect.objectContaining({ Authorization: 'Bearer token' }),
    }))
  })

  it('保留 API error，無 JSON error 時用修改條件 fallback', async () => {
    vi.stubGlobal('fetch', vi.fn()
      .mockResolvedValueOnce(new Response(JSON.stringify({ error: '房間狀態已變更' }), { status: 409 }))
      .mockResolvedValueOnce(new Response('down', { status: 500 }))
      .mockResolvedValueOnce(new Response('gone', { status: 404 })))

    await expect(editConditions('room-1', 3)).resolves.toEqual({ conflict: '房間狀態已變更' })
    // 5xx（冷啟動、閘道錯誤）不秀狀態碼；4xx 沒帶訊息時才留狀態碼給回報用
    await expect(editConditions('room-1', 3)).resolves.toBe('修改條件失敗：伺服器暫時沒有回應，請稍後再試')
    await expect(editConditions('room-1', 3)).resolves.toBe('修改條件失敗（404）')
  })
})

describe('pending draw actions', () => {
  beforeEach(() => {
    mocks.getSession.mockResolvedValue({ data: { session: { access_token: 'token' } } })
    vi.unstubAllGlobals()
  })

  it.each([
    ['confirm', confirmDraw],
    ['redraw', redrawRoom],
  ] as const)('%s 綁定所見 draw version', async (action, fn) => {
    const fetchStub = vi.fn().mockResolvedValue(new Response('{}'))
    vi.stubGlobal('fetch', fetchStub)
    await expect(fn('room-1', 7)).resolves.toBeNull()
    expect(fetchStub).toHaveBeenCalledWith(`/api/rooms/room-1/${action}`, expect.objectContaining({
      method: 'POST',
      body: JSON.stringify({ version: 7 }),
    }))
  })
})

describe('location actions', () => {
  beforeEach(() => {
    mocks.getSession.mockResolvedValue({ data: { session: { access_token: 'token' } } })
    vi.unstubAllGlobals()
  })

  it('表決與選點都綁定 search version', async () => {
    const fetchStub = vi.fn().mockResolvedValue(new Response('{}'))
    vi.stubGlobal('fetch', fetchStub)
    await voteLocation('room-1', true, 3)
    await chooseLocation('room-1', 25.1, 121.6, 3)
    expect(fetchStub).toHaveBeenNthCalledWith(1, '/api/rooms/room-1/location-vote', expect.objectContaining({
      body: JSON.stringify({ want: true, version: 3 }),
    }))
    expect(fetchStub).toHaveBeenNthCalledWith(2, '/api/rooms/room-1/location', expect.objectContaining({
      body: JSON.stringify({ lat: 25.1, lng: 121.6, version: 3 }),
    }))
  })
})

describe('shortlist actions', () => {
  beforeEach(() => {
    mocks.getSession.mockResolvedValue({ data: { session: { access_token: 'token' } } })
    vi.unstubAllGlobals()
  })

  it('表決、圈選、取消初選打對 endpoint 與 body', async () => {
    const fetchStub = vi.fn().mockImplementation(async () => new Response('{}'))
    vi.stubGlobal('fetch', fetchStub)
    await expect(voteShortlist('room-1', false, 2)).resolves.toBeNull()
    await expect(pickShortlist('room-1', 'r1', 'retract', 2)).resolves.toBeNull()
    await expect(cancelShortlist('room-1', 2)).resolves.toBeNull()
    expect(fetchStub).toHaveBeenNthCalledWith(1, '/api/rooms/room-1/shortlist-vote', expect.objectContaining({
      body: JSON.stringify({ want: false, version: 2 }),
    }))
    expect(fetchStub).toHaveBeenNthCalledWith(2, '/api/rooms/room-1/pick', expect.objectContaining({
      body: JSON.stringify({ restaurant_id: 'r1', op: 'retract', version: 2 }),
    }))
    expect(fetchStub).toHaveBeenNthCalledWith(3, '/api/rooms/room-1/cancel-shortlist', expect.objectContaining({
      method: 'POST', body: JSON.stringify({ version: 2 }),
    }))
  })

  it('409 原文直達，例如圈選上限', async () => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(
      new Response(JSON.stringify({ error: '每人最多圈選 5 家' }), { status: 409 })))
    await expect(pickShortlist('room-1', 'r1', 'cast', 0)).resolves.toEqual({ conflict: '每人最多圈選 5 家' })
  })
})

describe('leaveRooms', () => {
  const fetchStub = vi.fn()

  beforeEach(() => {
    vi.resetModules()
    mocks.getSession.mockReset().mockResolvedValue({ data: { session: { access_token: 'token' } } })
    fetchStub.mockReset()
    vi.stubGlobal('fetch', fetchStub)
  })

  afterEach(() => {
    vi.restoreAllMocks()
    vi.unstubAllGlobals()
  })

  it('fetch 失敗時傳遞錯誤，下一次可重新離席', async () => {
    fetchStub.mockRejectedValue(new Error('down'))
    const { leaveRooms } = await import('./api')
    await expect(leaveRooms()).rejects.toThrow('down')
    fetchStub.mockResolvedValue(new Response('{}'))
    await expect(leaveRooms()).resolves.toBeUndefined()
    expect(fetchStub).toHaveBeenCalledTimes(2)
  })

  it('HTTP 500 不可視為已成功離席', async () => {
    fetchStub.mockResolvedValue(new Response('{}', { status: 500 }))
    const { leaveRooms } = await import('./api')
    await expect(leaveRooms()).rejects.toThrow('離席失敗（500）')
  })

  it('逾時向呼叫端傳遞，不靜默成功', async () => {
    fetchStub.mockRejectedValue(new DOMException('timed out', 'TimeoutError'))
    const { leaveRooms } = await import('./api')
    await expect(leaveRooms()).rejects.toMatchObject({ name: 'TimeoutError' })
  })

  it('正常路徑打 POST /api/leave 且帶 60 秒 AbortSignal（蓋過 Render 冷啟動）', async () => {
    fetchStub.mockResolvedValue(new Response('{}'))
    const timeoutSpy = vi.spyOn(AbortSignal, 'timeout')
    const { leaveRooms } = await import('./api')
    await leaveRooms()
    const [url, init] = fetchStub.mock.calls.at(-1)!
    expect(String(url)).toContain('/api/leave')
    expect((init as RequestInit).signal).toBeInstanceOf(AbortSignal)
    expect(timeoutSpy).toHaveBeenCalledWith(60_000)
  })

  it('single-flight：飛行中連呼兩次只發一次 fetch（StrictMode 雙 effect）', async () => {
    let resolveFirst!: (response: Response) => void
    fetchStub
      .mockImplementationOnce(() => new Promise<Response>(resolve => { resolveFirst = resolve }))
      .mockResolvedValue(new Response('{}'))
    const { leaveRooms } = await import('./api')
    const p1 = leaveRooms()
    const p2 = leaveRooms()
    expect(p2).toBe(p1)
    await vi.waitFor(() => expect(fetchStub).toHaveBeenCalledTimes(1))
    resolveFirst(new Response('{}'))
    await p1
    await leaveRooms()
    expect(fetchStub).toHaveBeenCalledTimes(2)
  })
})
