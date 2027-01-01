import { expect, test, type Page } from '@playwright/test'
import { measureControl, measureShortlistEntry, measureVotes } from './vote-latency.ts'

// 雙使用者完整閉環：註冊 → 建房/加入 → 探索檔位 → 條件 → 搜尋 →
// 開始投票 → 贊成/否決/收回 → 額度與全否決防線 → 抽選 → 結果同步
const run = Date.now()

function roomRealtimeReady(payload: string | Buffer) {
  let decoded: unknown
  try {
    decoded = JSON.parse(payload.toString())
  } catch {
    return false
  }
  const message = Array.isArray(decoded)
    ? { topic: decoded[2], event: decoded[3], payload: decoded[4] }
    : decoded as Record<string, unknown>
  const body = message.payload as { extension?: unknown; status?: unknown } | undefined
  return typeof message.topic === 'string' && message.topic.startsWith('realtime:room-') &&
    message.event === 'system' && body?.extension === 'postgres_changes' && body.status === 'ok'
}

function waitForRoomRealtime(page: Page) {
  return new Promise<void>((resolve, reject) => {
    const timeout = setTimeout(() => reject(new Error('room Realtime subscription timed out')), 10_000)
    page.on('websocket', socket => {
      socket.on('framereceived', ({ payload }) => {
        if (roomRealtimeReady(payload)) {
          clearTimeout(timeout)
          resolve()
        }
      })
    })
  })
}

// 被測試壓住的請求放行時，可能重用到 Vite 剛關掉的閒置連線而 socket hang up。只重試 ECONNRESET；
// 轉送的都是寫入固定值的請求，重送結果相同
const RETRY_RESET = { maxRetries: 2 }

// e2e 一律選午後的固定時段，結果不隨執行時刻變動：凌晨跑 CI 也是午後的 mock 營業池，不會夜間假紅。
// 已過所選時刻就是明天（buildMealTimeISO 的規則），所以畫面上的標籤是「今天」或「明天」。
// 用餐時間在房內 lobby 設：所選時刻幾分鐘內就到的話，跑到搜尋時已經過了，營業判定改以當下計算
//（server roomEvalTime 的 max(now, meal_time)）；15:00 前 5 分鐘內改選 15:30 避開這個邊界——兩個時段 mock 營業中的店完全相同
function mealTimeForE2E(now = new Date()): string {
  const at1500 = new Date(now)
  at1500.setHours(15, 0, 0, 0)
  const msLeft = at1500.getTime() - now.getTime()
  return msLeft > 0 && msLeft <= 5 * 60_000 ? '15:30' : '15:00'
}

async function signup(page: Page, name: string, verifyTouch = false) {
  await page.goto('/')
  if (verifyTouch) {
    await expect375Layout(page)
    await expectButtonsAtLeast44px(page, ['登入', '註冊'])
  }
  await page.getByRole('button', { name: '註冊', exact: true }).click()
  await page.getByLabel('顯示名稱').fill(name)
  const email = `e2e-${name}-${run}@gmail.com`
  await page.getByLabel('Email').fill(email)
  await page.getByLabel('密碼').fill('e2e-password-123')
  await page.getByRole('button', { name: '建立帳號' }).click()
  if (process.env.TEST_MAILPIT_URL) {
    await expect(page.getByText('驗證信已寄出。請完成 Email 驗證後回來登入。')).toBeVisible()
    let verificationUrl = ''
    await expect.poll(async () => {
      const mailbox = await page.request.get(`${process.env.TEST_MAILPIT_URL}/api/v1/search`, {
        params: { query: `to:${email}` },
      })
      const { messages } = await mailbox.json() as { messages: { ID: string }[] }
      if (!messages.length) return false
      const message = await page.request.get(`${process.env.TEST_MAILPIT_URL}/api/v1/message/${messages[0].ID}`)
      const body = await message.json() as { HTML?: string; Text?: string }
      verificationUrl = ((body.HTML ?? body.Text ?? '').match(/https?:\/\/[^\s"<>]+\/auth\/v1\/verify\?[^\s"<>]+/)?.[0] ?? '').replaceAll('&amp;', '&')
      return Boolean(verificationUrl)
    }).toBe(true)
    await page.goto(verificationUrl)
    // PKCE：同一個瀏覽器點信，回跳的 ?code= 用本機的 code_verifier 換成 session，直接進首頁、網址不留 code
    await expect(page.getByRole('button', { name: '發起聚餐' })).toBeVisible()
    expect(new URL(page.url()).searchParams.has('code')).toBe(false)
  }
  await expect(page.getByRole('button', { name: '發起聚餐' })).toBeVisible()
}

// 新帳號沒有上次出發點，發起時不帶座標（20261105000100）：進房用目前位置選好，搜尋鈕才會開。
// 房主的 context 都給了 geolocation 權限
async function chooseCurrentLocation(page: Page) {
  await page.getByRole('button', { name: '選擇出發點', exact: true }).click()
  await page.getByRole('button', { name: '使用目前位置' }).click()
  await page.getByRole('button', { name: '確認用餐地點' }).click()
  // rooms.has_location 經 refetch 回來才算落庫
  await expect(page.getByRole('heading', { name: '調整用餐地點' })).toBeVisible()
  await expect(page.getByRole('button', { name: '變更', exact: true })).toBeVisible() // 確認成功後地圖自己收起
}

// 首頁不選點也不選用餐時間：出發點與用餐時間都進房後在 lobby 設（首頁建房一律「馬上出發」）
async function createRoom(a: Page) {
  const aRealtimeReady = waitForRoomRealtime(a)
  await a.getByRole('button', { name: '發起聚餐' }).click()
  await expect(a.getByText('成員（1）')).toBeVisible()
  await aRealtimeReady
  await chooseCurrentLocation(a)
  const code = (await a.locator('header button.font-mono').innerText()).trim()
  expect(code).toMatch(/^[A-Z0-9]{12}$/)
  const meal = mealTimeForE2E()
  const [hh, mm] = meal.split(':')
  await a.getByRole('button', { name: '自訂時間' }).click()
  await a.getByRole('radiogroup', { name: '用餐時間（時）' }).getByRole('radio', { name: hh }).check()
  await a.getByRole('radiogroup', { name: '用餐時間（分）' }).getByRole('radio', { name: mm }).check()
  // 卡片上的時刻來自 rooms 列（寫入後經 Realtime 回來），看得到才算落庫
  await expect(a.getByText(new RegExp(`(今天|明天) ${meal}`))).toBeVisible()
  return { code, meal }
}

async function createAndJoinRoom(a: Page, b: Page, verifyTouch = false) {
  const { code, meal } = await createRoom(a)
  const bRealtimeReady = waitForRoomRealtime(b)
  await b.getByLabel('邀請碼').fill(code)
  await b.getByRole('button', { name: '加入', exact: true }).click()
  await expect(b.getByText('成員（2）')).toBeVisible()
  await bRealtimeReady
  await expect(a.getByText('成員（2）')).toBeVisible()
  if (verifyTouch) {
    await expect375Layout(a)
    await expectButtonsAtLeast44px(a, [
      '常去的店', '都可以', '多試新店', '馬上出發', '自訂時間', '關閉', '開啟',
      '步行', '開車', '大眾運輸',
    ])
  }
  // meal_time 經 Realtime 同步到加入方；跨午夜時「今天／明天」會翻面，只認時刻
  await expect(b.getByText(new RegExp(`(今天|明天) ${meal}`))).toBeVisible()
}

async function expectButtonsAtLeast44px(page: Page, labels: string[]) {
  for (const label of labels) {
    // 菜系過濾與無障礙模式都有「開啟／關閉」：同字的每一顆都要量
    const all = await page.locator('button[aria-pressed]').filter({ hasText: label })
      .evaluateAll(buttons => buttons.map(button => ({
        height: button.getBoundingClientRect().height,
        minHeight: button.ownerDocument.defaultView?.getComputedStyle(button).minHeight,
      })))
    expect(all.length, `${label} found`).toBeGreaterThan(0)
    for (const geometry of all) {
      expect(geometry.minHeight, `${label} computed min-height`).toBe('44px')
      expect(geometry.height, `${label} touch target`).toBeGreaterThanOrEqual(44 - 0.001)
    }
  }
}

async function expect375Layout(page: Page) {
  expect(page.viewportSize()?.width).toBe(375)
  expect(await page.locator('html').evaluate(html => html.scrollWidth <= 375)).toBe(true)
}

test('Realtime subscription readiness guard waits for postgres_changes system OK', () => {
  const topic = 'realtime:room-test'
  const joinAck = JSON.stringify([null, '1', topic, 'phx_reply', { status: 'ok', response: {} }])
  const systemReady = JSON.stringify([null, null, topic, 'system', {
    extension: 'postgres_changes', status: 'ok', message: 'Subscribed to PostgreSQL',
  }])

  expect(roomRealtimeReady(joinAck)).toBe(false)
  expect(roomRealtimeReady(systemReady)).toBe(true)
})

test('邀請碼由 browser native validation 阻擋無效 join_room RPC', async ({ page }) => {
  const requests: Array<{ method: string; body: unknown }> = []
  await page.route('**/rest/v1/rpc/join_room', async route => {
    requests.push({
      method: route.request().method(),
      body: route.request().postDataJSON(),
    })
    await route.fulfill({ status: 200, contentType: 'application/json', body: 'null' })
  })

  await signup(page, 'invite-native')
  const input = page.getByLabel('邀請碼')
  const submit = page.getByRole('button', { name: '加入', exact: true })
  await expect(submit).toBeEnabled()

  for (const invalid of ['', 'ABC123', 'GGGGGGGGGGGG']) {
    await input.fill(invalid)
    expect(await input.evaluate(el =>
      (el as unknown as { checkValidity(): boolean }).checkValidity())).toBe(false)
    await submit.click()
  }
  await page.waitForTimeout(100)
  expect(requests).toHaveLength(0)

  await input.fill('A1B2C3D4E5F6')
  expect(await input.evaluate(el =>
    (el as unknown as { checkValidity(): boolean }).checkValidity())).toBe(true)
  await submit.click()
  await expect.poll(() => requests.length).toBe(1)
  expect(requests).toEqual([{
    method: 'POST',
    body: { p_code: 'A1B2C3D4E5F6' },
  }])
})

// Round 5（ADR-0007 2026-08-16 修訂）：回首頁不再靜默退房——HomePage mount 查到房籍
// 就跳確認，按下「離開房間」才真的退。「加入」只由 leavePending 閘門控制，而且會員與訪客
// 都有（訪客看到的是「註冊後建立房間」連結，沒有「建立房間」鈕），拿它當 settle 訊號對兩邊都成立。
async function leaveViaHome(page: Page) {
  await page.goto('/')
  await page.getByRole('button', { name: '退出聚餐' }).click()
  await expect(page.getByRole('button', { name: '加入', exact: true })).toBeEnabled()
}

// 焦點含納的唯一真實驗證點（inert 只有真瀏覽器實作，jsdom 沒有）：
// 回傳「背景那顆按鈕能不能拿到焦點」——dialog 開著時必須是 false
// 用 CSS locator 而非 getByRole：inert 子樹會從 a11y 樹消失，用 role 找會找不到而逾時
function canFocusBackground(page: Page, label: string) {
  return page.locator('button').filter({ hasText: label }).first().evaluate(btn => {
    btn.focus()
    return btn.ownerDocument.activeElement === btn
  })
}

async function setConditions(page: Page, budget: number, distance = 3000) {
  await page.getByRole('slider', { name: /價位偏好/ }).fill(String(budget))
  await expect(page.getByText(`偏好刻度 ${budget}`, { exact: true })).toBeVisible()
  await page.getByRole('slider', { name: /距離偏好/ }).fill(String(distance))
  await expect(page.getByText(`${distance} 公尺`, { exact: true })).toBeVisible()
}

async function setConditionsAndReady(page: Page, budget: number, distance = 3000) {
  await setConditions(page, budget, distance)
  await page.getByRole('button', { name: '我準備好了' }).click()
  await expect(page.getByRole('button', { name: '已準備（點擊取消）' })).toBeVisible()
}

function votingCard(page: Page, restaurantName: string) {
  return page.getByTestId('candidate-row')
    .filter({ has: page.getByText(restaurantName, { exact: true }) })
    .filter({ has: page.getByRole('button', { name: /^贊成/ }) })
}

// 被否決的店在投票中留在原位（CandidateList 的 vetoed-row），不再收進「被排除」
function excludedRow(page: Page, restaurantName: string) {
  return page.getByTestId('vetoed-row')
    .filter({ has: page.getByText(restaurantName, { exact: true }) })
}

function quota(page: Page, remaining: number) {
  return page.getByText(`否決額度 ${remaining}/2（可收回）`, { exact: true })
}

async function castVeto(page: Page, restaurantName: string, memberName: string) {
  await votingCard(page, restaurantName)
    .getByRole('button', { name: '否決', exact: true }).click()
  await expect(excludedRow(page, restaurantName)
    .getByText(`遭 ${memberName} 否決（可收回）`, { exact: true })).toBeVisible()
}

async function retractVeto(page: Page, restaurantName: string) {
  await excludedRow(page, restaurantName)
    .getByRole('button', { name: '收回否決', exact: true }).click()
  await expect(votingCard(page, restaurantName)).toBeVisible()
  await expect(excludedRow(page, restaurantName)).toHaveCount(0)
}

test('Task 10 慢搜尋提示、卸載清理與登出閘門', async ({ browser }) => {
  const ctx = await browser.newContext({
    viewport: { width: 375, height: 812 },
    geolocation: { latitude: 25.0478, longitude: 121.517 },
    permissions: ['geolocation'],
  })
  const page = await ctx.newPage()

  try {
    await signup(page, 'task10')
    await page.getByRole('button', { name: '發起聚餐' }).click()
    await expect(page.getByText('成員（1）')).toBeVisible()
    await chooseCurrentLocation(page) // 有定位權限：進房用目前位置

    let searchArrivedResolve: (() => void) | undefined
    let releaseSearch: (() => void) | undefined
    const armSearch = () => new Promise<void>(resolve => { searchArrivedResolve = resolve })
    await page.route('**/api/rooms/*/search', async route => {
      searchArrivedResolve?.()
      searchArrivedResolve = undefined
      await new Promise<void>(resolve => { releaseSearch = resolve })
      await route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({ degraded: false }),
      })
    })

    const search = page.getByRole('button', { name: '開始搜尋餐廳' })
    const slowStatus = page.locator('[role="status"]')
      .filter({ hasText: '搜尋仍在進行；首次使用可能需要約 15 秒。' })
    let searchArrived = armSearch()
    await search.click()
    await searchArrived
    await page.waitForTimeout(2500)
    await expect(slowStatus).toHaveCount(0)
    await expect(slowStatus).toBeVisible({ timeout: 1500 })
    releaseSearch?.()
    await expect(slowStatus).toHaveCount(0)
    await expect(search).toBeEnabled()

    await page.evaluate(() => {
      type Task10Window = {
        setTimeout(handler: () => void, timeout?: number, ...args: unknown[]): number
        clearTimeout(id?: number): void
        __task10Timer?: { tracked: number; cleared: boolean }
      }
      const taskWindow = globalThis as unknown as Task10Window
      const originalSet = taskWindow.setTimeout.bind(taskWindow)
      const originalClear = taskWindow.clearTimeout.bind(taskWindow)
      const state = { tracked: -1, cleared: false }
      taskWindow.__task10Timer = state
      taskWindow.setTimeout = (handler, timeout, ...args) => {
        const id = originalSet(handler, timeout, ...args)
        if (timeout === 3000) {
          state.tracked = id
          state.cleared = false
        }
        return id
      }
      taskWindow.clearTimeout = id => {
        if (id === state.tracked) state.cleared = true
        originalClear(id)
      }
    })

    let membershipArrivedResolve!: () => void
    let releaseMembership!: () => void
    const membershipArrived = new Promise<void>(resolve => { membershipArrivedResolve = resolve })
    const membershipRelease = new Promise<void>(resolve => { releaseMembership = resolve })
    await page.route('**/rest/v1/room_members*', async route => {
      if (route.request().method() !== 'GET') return route.continue()
      membershipArrivedResolve()
      await membershipRelease
      await route.continue()
    })

    searchArrived = armSearch()
    await search.click()
    await searchArrived
    await page.evaluate(() => {
      const browserGlobal = globalThis as unknown as {
        history: { pushState(data: unknown, unused: string, url?: string): void }
        dispatchEvent(event: unknown): boolean
        PopStateEvent: new (type: string) => unknown
      }
      browserGlobal.history.pushState(null, '', '/')
      browserGlobal.dispatchEvent(new browserGlobal.PopStateEvent('popstate'))
    })
    await membershipArrived

    const logout = page.getByRole('button', { name: '登出' })
    await expect(logout).toBeDisabled()
    await expect(page.locator('[role="status"]')
      .filter({ hasText: '正在確認聚餐狀態，確認後才能登出' })).toBeVisible()
    expect(await page.evaluate(() =>
      (globalThis as unknown as { __task10Timer?: { cleared: boolean } })
        .__task10Timer?.cleared)).toBe(true)

    await page.waitForTimeout(3200)
    await expect(slowStatus).toHaveCount(0)
    releaseSearch?.()
    releaseMembership()
    await expect(page.getByRole('dialog', { name: '你還有進行中的聚餐' })).toBeVisible()
    await expect(logout).toBeDisabled()
    await page.getByRole('button', { name: '退出聚餐' }).click()
    await expect(logout).toBeEnabled()
  } finally {
    await ctx.close()
  }
})

test('模式及初選延遲', async ({ browser }) => {
  test.skip(!process.env.FAIRBITE_SHORTLIST_P95_MS, '請在獨立環境指定延遲門檻')
  test.setTimeout(180_000)
  const limit = Number(process.env.FAIRBITE_SHORTLIST_P95_MS)
  const host = await browser.newPage({ geolocation: { latitude: 25.0478, longitude: 121.517 }, permissions: ['geolocation'] })
  const guest = await browser.newPage()
  try {
    await Promise.all([signup(host, 'modeHost'), signup(guest, 'modeGuest')])
    await createAndJoinRoom(host, guest)
    for (const [label, summary, prefix, active, initial] of [
      ['accessibility', /^無障礙模式：(開啟|關閉)$/, '無障礙模式', '開啟', '關閉'],
      ['exploration', /^選店方向：(多試新店|都可以)$/, '', '多試新店', '都可以'],
      ['cuisine', /^菜系過濾：(開啟|關閉)$/, '', '開啟', '關閉'],
    ] as const) {
      await measureControl(label, 20, limit, on => ({
        voter: host.getByRole('button', { name: prefix + (on ? active : initial), exact: true }),
        local: { attribute: 'aria-pressed', value: true }, path: '/rooms',
        peer: guest.getByText(summary), remote: { text: on ? active : initial },
      }))
    }
    await setConditionsAndReady(guest, 1600)
    await setConditions(host, 1600)
    await host.getByRole('button', { name: '開始搜尋餐廳' }).click()
    const vote = (page: Page) => page.getByRole('checkbox', { name: '我想先初選' })
    await expect(vote(guest)).toBeVisible()
    await measureControl('shortlist', 20, limit, on => ({
      voter: vote(guest), local: { attribute: 'aria-checked', value: on }, path: '/shortlist-vote',
      peer: host.getByText(/^目前 .\/2 票/), remote: { text: on ? '1/2' : '0/2' },
    }))
    await vote(host).click()
    await expect(vote(host)).toBeChecked()
    await expect(guest.getByText(/^目前 1\/2 票/)).toBeVisible()
    await measureShortlistEntry(vote(guest), vote(host))
    const pick = (page: Page) => page.getByRole('button', { name: /^圈選/ }).first()
    await expect(pick(host)).toBeVisible()
    await measureControl('pick', 20, limit, on => ({
      voter: pick(guest), local: { attribute: 'aria-pressed', value: on }, path: '/pick',
      peer: pick(host), remote: { text: '（1 人）', present: on },
    }))
    await Promise.all([host, guest].map(async page => {
      const buttons = page.getByRole('button', { name: /^圈選/ })
      for (let i = 0; i < 3; i++) await buttons.nth(i).click()
      await expect(page.getByText(/^已圈 3\/5/)).toBeVisible()
      await expect(page.getByRole('button', { name: '圈選（2 人）' })).toHaveCount(3)
    }))
    await expect(host.getByRole('button', { name: '開始投票' })).toBeEnabled()
  } finally {
    await Promise.all([host.close(), guest.close()])
  }
})

test('雙使用者完整閉環（投票版）', async ({ browser }) => {
  // 轉盤動畫本身由 wheel.spec.ts／custom-wheel.spec.ts 驗證；完整閉環開 reducedMotion 跳過 4.2s 轉動等待
  const ctxA = await browser.newContext({
    viewport: { width: 375, height: 812 },
    geolocation: { latitude: 25.0478, longitude: 121.517 },
    permissions: ['geolocation'],
    reducedMotion: 'reduce',
  })
  const ctxB = await browser.newContext({
    viewport: { width: 375, height: 812 },
    permissions: [],
    reducedMotion: 'reduce',
  })
  const a = await ctxA.newPage()
  const b = await ctxB.newPage()

  try {
    await Promise.all([signup(a, 'hostA', true), signup(b, 'memberB')])

    // A 建房、B 以十二碼邀請碼加入；雙方都看到 2 位成員。
    await createAndJoinRoom(a, b, true)

    // D10 #3：房主切到探索；成員同步在摘要卡看到狀態與說明，且沒有可改的開關。
    await a.getByRole('button', { name: '多試新店', exact: true }).click()
    await expect(b.getByText(/・選店方向：多試新店・/)).toBeVisible()
    await expect(b.getByText('優先推薦大家沒吃過的新店，常去的店少推一點', { exact: true })).toBeVisible()
    for (const label of ['常去的店', '都可以', '多試新店']) {
      await expect(b.getByRole('button', { name: label, exact: true })).toHaveCount(0)
    }

    // Task 3：台式偏好必須寫入、重載後仍回讀為 selected；菜系過濾再用同一個真實房間流程開啟。
    const taiwanese = a.getByRole('button', { name: '台式', exact: true })
    const taiwanesePersisted = a.waitForResponse(response => {
      const request = response.request()
      if (request.method() !== 'PATCH' || !request.url().includes('/rest/v1/room_members')) return false
      const body = request.postDataJSON() as Record<string, unknown>
      return Array.isArray(body.cuisines) && body.cuisines.includes('taiwanese')
    })
    await taiwanese.click()
    await expect(taiwanese).toHaveAttribute('aria-pressed', 'true')
    await taiwanesePersisted
    await a.reload()
    await expect(a.getByRole('button', { name: '台式', exact: true })).toHaveAttribute('aria-pressed', 'true')

    const cuisineFilterEnabled = a.waitForResponse(response => {
      const request = response.request()
      if (request.method() !== 'PATCH' || !request.url().includes('/rest/v1/rooms')) return false
      const body = request.postDataJSON() as Record<string, unknown>
      return body.cuisine_filter === true
    })
    await a.getByRole('button', { name: '開啟', exact: true }).click()
    await expect(a.getByRole('button', { name: '開啟', exact: true })).toHaveAttribute('aria-pressed', 'true')
    await cuisineFilterEnabled

    // BUG-007：guest Ready 先完成；room write 與 host condition flush 再分開驗證。
    const durabilityEvents: string[] = []
    await b.route(/\/rest\/v1\/(room_members|rpc\/set_member_ready)(\?|$)/, async route => {
      const request = route.request()
      const isReady = request.url().includes('/rpc/set_member_ready')
      if (request.method() !== (isReady ? 'POST' : 'PATCH')) return route.continue()
      const kind = isReady ? 'ready' : 'conditions'
      durabilityEvents.push(`guest-${kind}:start`)
      await new Promise(resolve => setTimeout(resolve, 250))
      const response = await route.fetch(RETRY_RESET)
      durabilityEvents.push(`guest-${kind}:complete`)
      await route.fulfill({ response })
    })

    // 先完成 guest conditions → Ready，避免 host debounce 在 guest 流程等待期間偷跑完。
    await setConditionsAndReady(b, 1600)
    await expect(a.getByText('已準備', { exact: true })).toHaveCount(1)

    let searchRequestCount = 0
    a.on('request', request => {
      if (request.method() === 'POST' && request.url().endsWith('/search')) {
        searchRequestCount++
        durabilityEvents.push('search:start')
      }
    })
    const search = a.getByRole('button', { name: '開始搜尋餐廳' })

    // room-setting gate 獨立驗證：PATCH 未釋放時按鈕 disabled 且沒有 search POST。
    let roomSettingStartedResolve!: () => void
    let releaseRoomSetting!: () => void
    let roomSettingCompleteResolve!: () => void
    const roomSettingStarted = new Promise<void>(resolve => { roomSettingStartedResolve = resolve })
    const roomSettingRelease = new Promise<void>(resolve => { releaseRoomSetting = resolve })
    const roomSettingComplete = new Promise<void>(resolve => { roomSettingCompleteResolve = resolve })
    await a.route('**/rest/v1/rooms**', async route => {
      const request = route.request()
      if (request.method() !== 'PATCH') return route.continue()
      durabilityEvents.push('room-setting:start')
      roomSettingStartedResolve()
      await roomSettingRelease
      const response = await route.fetch(RETRY_RESET)
      durabilityEvents.push('room-setting:complete')
      await route.fulfill({ response })
      roomSettingCompleteResolve()
    })
    await a.getByRole('button', { name: '開啟', exact: true }).click()
    await roomSettingStarted
    await expect(search).toBeDisabled()
    expect(searchRequestCount).toBe(0)
    releaseRoomSetting()
    await roomSettingComplete
    await expect(search).toBeEnabled()

    // 再 hold host condition PATCH；搜尋鈕本身可點，但 handler 必須 await child flush。
    let hostConditionStartedResolve!: () => void
    let releaseHostCondition!: () => void
    let hostConditionCompleteResolve!: () => void
    const hostConditionStarted = new Promise<void>(resolve => { hostConditionStartedResolve = resolve })
    const hostConditionRelease = new Promise<void>(resolve => { releaseHostCondition = resolve })
    const hostConditionComplete = new Promise<void>(resolve => { hostConditionCompleteResolve = resolve })
    await a.route('**/rest/v1/room_members**', async route => {
      const request = route.request()
      if (request.method() !== 'PATCH') return route.continue()
      const payload = request.postDataJSON() as Record<string, unknown>
      if (Object.hasOwn(payload, 'ready')) return route.continue()
      durabilityEvents.push('host-conditions:start')
      hostConditionStartedResolve()
      await hostConditionRelease
      const response = await route.fetch(RETRY_RESET)
      durabilityEvents.push('host-conditions:complete')
      await route.fulfill({ response })
      hostConditionCompleteResolve()
    })
    await setConditions(a, 1600)
    await expect(search).toBeEnabled()
    const searchResponse = a.waitForResponse(response =>
      response.request().method() === 'POST' && response.url().endsWith('/search'))
    await search.evaluate(button => {
      button.click()
      button.click()
    })
    await hostConditionStarted
    expect(searchRequestCount).toBe(0)
    releaseHostCondition()
    await hostConditionComplete

    const candidateHeadingA = a.getByText(/候選餐廳（\d+）/)
    const candidateHeadingB = b.getByText(/候選餐廳（\d+）/)
    await expect(candidateHeadingA).toBeVisible()
    await expect(candidateHeadingB).toBeVisible()
    expect(searchRequestCount).toBe(1)
    const eventIndex = (event: string) => {
      const index = durabilityEvents.indexOf(event)
      expect(index, `${event} missing from ${durabilityEvents.join(', ')}`).toBeGreaterThanOrEqual(0)
      return index
    }
    expect(eventIndex('guest-conditions:complete')).toBeLessThan(eventIndex('guest-ready:start'))
    expect(eventIndex('guest-ready:complete')).toBeLessThan(eventIndex('search:start'))
    expect(eventIndex('host-conditions:complete')).toBeLessThan(eventIndex('search:start'))
    expect(eventIndex('room-setting:complete')).toBeLessThan(eventIndex('search:start'))
    const restaurantNames = await b.getByTestId('candidate-name').allInnerTexts()
    const keptCount = restaurantNames.length
    expect(keptCount).toBeGreaterThan(0)
    await expect(candidateHeadingA).toHaveText(`候選餐廳（${keptCount}）`)
    await expect(candidateHeadingB).toHaveText(`候選餐廳（${keptCount}）`)
    // 台式偏好有進引擎：菜系過濾開啟時每家都是 1/2 命中，全場同倍率不改變機率，
    // 畫面會收起這個倍率（probability.ts decisiveFactors），所以改看 /search 回的 trace
    const searchBody = await (await searchResponse).json() as { kept: { trace: { reason: string }[] }[] }
    expect(searchBody.kept.flatMap(k => k.trace).some(t => /1\/2 位成員偏好命中/.test(t.reason))).toBe(true)
    if (keptCount > 1) await expect(b.getByText(/位成員偏好命中/)).toHaveCount(0) // 只剩一家時不套全場規則
    console.log(`[task-13] runtime kept count: ${keptCount}`)

    // BUG-003：只有房主能回到條件階段；交易清空候選並把全員 ready 歸零，
    // Realtime/refetch 必須讓兩個 client 收斂後才能修改、重新準備與再次搜尋。
    await expect(a.getByRole('button', { name: '修改條件' })).toBeVisible()
    await expect(a.getByRole('button', { name: '開始投票' })).toBeVisible()
    await expect(b.getByRole('button', { name: '修改條件' })).toHaveCount(0)
    await expect(b.getByRole('button', { name: '開始投票' })).toHaveCount(0)
    const emptyCandidates = (page: Page) => page.waitForResponse(async response => {
      const request = response.request()
      if (request.method() !== 'POST' || !request.url().includes('/rest/v1/rpc/room_snapshot')) return false
      try {
        const snapshot = await response.json()
        return snapshot?.room?.status === 'lobby' && snapshot.candidates?.length === 0
      } catch {
        return false
      }
    })
    const clearedA = emptyCandidates(a)
    const clearedB = emptyCandidates(b)
    await a.getByRole('button', { name: '修改條件' }).click()
    await a.getByRole('dialog', { name: '修改條件？' }).getByRole('button', { name: '清除候選並修改' }).click()
    await Promise.all([clearedA, clearedB])
    await expect(candidateHeadingA).toHaveCount(0)
    await expect(candidateHeadingB).toHaveCount(0)
    // 成員準備被重設：房主鈕直接講還差幾人，不是只變灰
    await expect(a.getByRole('button', { name: '還有 1 人還沒準備好' })).toBeDisabled()
    await expect(b.getByRole('button', { name: '我準備好了' })).toBeVisible()
    await expect(a.getByText('已準備', { exact: true })).toHaveCount(0)

    await setConditions(a, 1500)
    await setConditionsAndReady(b, 1500)
    await expect(a.getByText('已準備', { exact: true })).toHaveCount(1)
    await expect(search).toBeEnabled()
    await search.click()
    await expect(candidateHeadingA).toBeVisible()
    await expect(candidateHeadingB).toBeVisible()
    await expect(candidateHeadingA).toHaveText(`候選餐廳（${keptCount}）`)
    await expect(candidateHeadingB).toHaveText(`候選餐廳（${keptCount}）`)
    expect(searchRequestCount).toBe(2)

    // A 開始投票 → B 在已命名卡片上看到投票控制。
    await a.getByRole('button', { name: '開始投票' }).click()
    const upName = restaurantNames[0]
    await expect(votingCard(b, upName)
      .getByRole('button', { name: '贊成', exact: true })).toBeVisible()

    // B 對指定餐廳投贊成 → A 在同名卡片看到真實按鈕文案與票數。
    if (process.env.FAIRBITE_VOTE_P95_MS) {
      test.setTimeout(150_000)
      const up = (p: Page) => votingCard(p, upName).getByRole('button', { name: /^贊成/ })
      await measureVotes(up(b), up(a), Number(process.env.FAIRBITE_VOTE_P95_MS))
    }
    await votingCard(b, upName)
      .getByRole('button', { name: '贊成', exact: true }).click()
    await expect(votingCard(a, upName)
      .getByRole('button', { name: '贊成（1）', exact: true })).toBeVisible()
    await expect(votingCard(a, upName).getByText(/1 張贊成票/)).toBeVisible()

    // BUG-002：同店 up 與 veto 是獨立列。兩端 refresh 後收回 veto，up tally 必須仍是 1。
    await castVeto(b, upName, 'memberB')
    await expect(excludedRow(a, upName)
      .getByText('遭 memberB 否決（可收回）', { exact: true })).toBeVisible()
    await Promise.all([a.reload(), b.reload()])
    await expect(excludedRow(a, upName)).toBeVisible()
    await expect(excludedRow(b, upName)).toBeVisible()
    await retractVeto(b, upName)
    await Promise.all([a.reload(), b.reload()])
    await expect(votingCard(a, upName)
      .getByRole('button', { name: '贊成（1）', exact: true })).toBeVisible()
    await expect(votingCard(b, upName)
      .getByRole('button', { name: '贊成（1）', exact: true })).toBeVisible()

    // D10 #1：候選足夠時用滿 B 的兩個否決額度；否則驗證唯一可達變體。
    let quotaVariant: string
    if (keptCount >= 2) {
      await castVeto(b, restaurantNames[0], 'memberB')
      await castVeto(b, restaurantNames[1], 'memberB')
      await expect(quota(b, 0)).toBeVisible()
      if (keptCount > 2) {
        for (const name of restaurantNames.slice(2)) {
          await expect(votingCard(b, name)
            .getByRole('button', { name: '否決', exact: true })).toBeDisabled()
        }
        quotaVariant = 'quota-exhausted-with-disabled-remaining-cards'
      } else {
        quotaVariant = 'quota-exhausted-with-no-remaining-card'
      }
      await retractVeto(b, restaurantNames[0])
      await expect(quota(b, 1)).toBeVisible()
      await expect(votingCard(b, restaurantNames[0])
        .getByRole('button', { name: '否決', exact: true })).toBeEnabled()
      await retractVeto(b, restaurantNames[1])
      await expect(quota(b, 2)).toBeVisible()
    } else {
      await castVeto(b, restaurantNames[0], 'memberB')
      await expect(quota(b, 1)).toBeVisible()
      quotaVariant = 'single-candidate-quota-partial'
      await retractVeto(b, restaurantNames[0])
      await expect(quota(b, 2)).toBeVisible()
      await expect(votingCard(b, restaurantNames[0])
        .getByRole('button', { name: '否決', exact: true })).toBeEnabled()
    }
    console.log(`[task-13] D10 quota variant: ${quotaVariant}`)

    // D10 #2：四個額度能覆蓋時驗證全否決防線；否則驗證可達的部分否決變體。
    const allVetoBanner = '候選已全數被否決，需有人收回否決才能抽選'
    let allVetoVariant: string
    if (keptCount <= 4) {
      const bNames = restaurantNames.slice(0, Math.min(2, keptCount))
      const aNames = restaurantNames.slice(bNames.length)
      for (const name of bNames) await castVeto(b, name, 'memberB')
      for (const name of aNames) await castVeto(a, name, 'hostA')

      await expect(a.getByText(allVetoBanner, { exact: true })).toBeVisible()
      await expect(b.getByText(allVetoBanner, { exact: true })).toBeVisible()
      await expect(a.getByRole('button', { name: '啟動轉盤' })).toBeDisabled()

      await retractVeto(b, bNames[0])
      await expect(a.getByText(allVetoBanner, { exact: true })).toHaveCount(0)
      await expect(b.getByText(allVetoBanner, { exact: true })).toHaveCount(0)
      await expect(a.getByRole('button', { name: '啟動轉盤' })).toBeEnabled()
      allVetoVariant = 'full-all-veto-block-and-retract'
    } else {
      for (const name of restaurantNames.slice(0, 2)) await castVeto(a, name, 'hostA')
      const remoteVetoes = restaurantNames.slice(2, 4)
      for (const name of remoteVetoes) await castVeto(b, name, 'memberB')

      // 先確認最後一票已透過 Realtime 傳到 A，再驗證穩態 UI，避免在傳播前假通過。
      await expect(excludedRow(a, remoteVetoes[remoteVetoes.length - 1])).toBeVisible()
      await expect(a.getByText(allVetoBanner, { exact: true })).toHaveCount(0)
      await expect(b.getByText(allVetoBanner, { exact: true })).toHaveCount(0)
      await expect(a.getByRole('button', { name: '啟動轉盤' })).toBeEnabled()
      allVetoVariant = 'partial-veto-no-banner-candidate-count-over-four'
    }
    console.log(`[task-13] D10 all-veto variant: ${allVetoVariant}`)

    // A 啟動轉盤 → 兩邊最終都看到真實結果卡導航文字。
    await a.getByRole('button', { name: '啟動轉盤' }).click()
    const navigationName = /^從目前位置用 Google Maps 導航（.+）$/
    await expect(a.getByRole('link', { name: navigationName })).toBeVisible({ timeout: 30_000 })
    await expect(b.getByRole('link', { name: navigationName })).toBeVisible({ timeout: 30_000 })

    // 抽中尚未定案：其他成員不能確認，兩邊都不得先出現餐後評分。
    await expect(a.getByRole('button', { name: '確認就吃這家' })).toBeVisible()
    await expect(b.getByRole('button', { name: '確認就吃這家' })).toHaveCount(0)
    await expect(a.getByText('今天就吃', { exact: true })).toHaveCount(0)
    await expect(b.getByText(/滿意嗎？/)).toHaveCount(0)
    await a.getByRole('button', { name: '確認就吃這家' }).click()
    await expect(a.getByText('今天就吃', { exact: true })).toBeVisible()
    await expect(b.getByText('今天就吃', { exact: true })).toBeVisible()

    // 店名先取（eng review C6）：B 段的 RLS 斷言需要它
    const winnerName = (await a.locator('div.card').filter({ hasText: '今天就吃' })
      .getByRole('heading').textContent())?.trim() ?? ''
    expect(winnerName).not.toBe('')

    // P3 餐後評分觸點（OV#24 雙觸點自 Round 2 起擴為三處）：A 的寫入改在足跡頁
    // （StarRow 已共用，同一寫入路徑）；房內 RatingPrompt 改驗已評靜態回讀；
    // B 維持首頁「最近 1 筆未評」提示評 5 星。
    // Round 4（ADR-0007）：B 回首頁即退房。eng review C6：settle 後 reload 再斷言
    // 《店名》全文——prompt 查詢必然發生在退房 commit 之後，且 fallback「上一餐」
    // 騙不過全文比對，這才是 0022 RLS 條款的 E2E 證據。
    await leaveViaHome(b) // 確認後才退房、settle 才繼續
    await b.reload()
    await expect(b.getByText(`上次吃的《${winnerName}》滿意嗎？`)).toBeVisible()
    await b.getByRole('button', { name: '5 顆星' }).click()
    await b.getByRole('button', { name: '送出評分' }).click()
    await expect(b.getByText(/滿意嗎？/)).toBeHidden()
    await b.reload()
    await expect(b.getByText(/滿意嗎？/)).toBeHidden()

    // Round 2 足跡頁閉環：Round 4 起 A 改走房內足跡入口（不經首頁、不觸發退房）。
    const roomUrl = a.url()
    await a.getByRole('link', { name: '足跡' }).click()
    await expect(a.getByRole('heading', { name: '足跡' })).toBeVisible()
    const firstRow = a.getByRole('listitem').first()
    await expect(firstRow).toContainText(winnerName)
    // 未評列預設收合為 chip，點擊展開 StarRow（design review D4）
    await firstRow.getByRole('button', { name: '尚未評分 · 補評' }).click()
    await firstRow.getByRole('button', { name: '3 顆星' }).click()
    await firstRow.getByRole('button', { name: '送出評分' }).click()
    const ratingStars = firstRow.getByLabel('已評 3 顆星').locator('svg')
    await expect(ratingStars).toHaveCount(5)
    for (let i = 0; i < 5; i++) {
      await expect(ratingStars.nth(i)).toHaveAttribute('fill', i < 3 ? 'currentColor' : 'none')
    }
    // hero 彙總卡：主數字「1 餐」驗 count:'exact' 接線；已評行驗本地補列重算
    await expect(a.getByText(/^1 餐$/)).toBeVisible()
    await expect(a.getByText('已評 1 筆 · 平均 3.0 ★')).toBeVisible()
    // 房內 RatingPrompt 的已評靜態分支：goBack 一次回房（history 由房內進入）
    await a.goBack()
    // 回房是真重載；這台已看過這次轉盤（wheelSeen）不會重播，但 15s 預算留著給冷啟動的 RatingPrompt 回讀
    await expect(a.getByText('已評分 3 顆星')).toBeVisible({ timeout: 15_000 })

    // Round 4 退房全鏈：A（末位成員）回首頁 → 房被刪 → 重訪房間 URL 得 not-found。
    await leaveViaHome(a)
    await a.goto(roomUrl)
    await expect(a.getByText('找不到這場聚餐，或你不是成員')).toBeVisible()
  } finally {
    await ctxA.close()
    await ctxB.close()
  }
})

test('QR 訪客、改地點、房主繼任與排除重轉閉環', async ({ browser }) => {
  test.setTimeout(120_000)
  const hostContext = await browser.newContext({
    viewport: { width: 375, height: 812 },
    geolocation: { latitude: 25.0478, longitude: 121.517 },
    permissions: ['geolocation', 'clipboard-read', 'clipboard-write'],
    reducedMotion: 'reduce',
  })
  const guestContext = await browser.newContext({
    viewport: { width: 375, height: 812 },
    permissions: [],
    reducedMotion: 'reduce',
  })
  const otherContext = await browser.newContext({
    viewport: { width: 375, height: 812 },
    permissions: [],
    reducedMotion: 'reduce',
  })
  const host = await hostContext.newPage()
  const guest = await guestContext.newPage()
  const other = await otherContext.newPage()
  try {
    // host 與 other 的註冊彼此獨立，平行完成再依序進房（other 仍晚於訪客甲加入，維持繼任順序斷言）
    await Promise.all([signup(host, 'qrHost'), signup(other, 'qrMember')])
    const { code } = await createRoom(host)
    await expect(host.locator('svg').filter({ has: host.locator('title', { hasText: `加入聚餐 ${code}` }) })).toBeVisible()
    await host.getByRole('button', { name: '複製邀請連結' }).click()
    await expect(host.getByText('邀請連結已複製')).toBeVisible()
    const invitation = await host.evaluate(() =>
      (navigator as unknown as { clipboard: { readText(): Promise<string> } }).clipboard.readText())
    expect(invitation).toContain(`#/join/${code}`)

    const guestReady = waitForRoomRealtime(guest)
    await guest.goto(invitation)
    await expect(guest.getByLabel('你的暱稱')).toBeVisible()
    await expect(guest.getByLabel('Email')).toHaveCount(0)
    await guest.getByLabel('你的暱稱').fill('訪客甲')
    await guest.getByRole('button', { name: '以訪客身分加入' }).click()
    await guestReady
    await expect(guest.getByText('訪客甲', { exact: true })).toBeVisible()
    await expect(guest.getByText('保留這次聚餐紀錄？')).toHaveCount(0)
    await setConditionsAndReady(guest, 1600)
    // other 是比訪客甲晚加入的註冊成員：房主退房時註冊成員優先繼任（訪客房主不能動用付費搜尋）
    const otherReady = waitForRoomRealtime(other)
    await other.getByLabel('邀請碼').fill(code)
    await other.getByRole('button', { name: '加入', exact: true }).click()
    await otherReady
    await setConditionsAndReady(other, 1600)
    await expect(host.getByText('成員（3）')).toBeVisible()
    await setConditions(host, 1600)
    await host.getByRole('button', { name: '開始搜尋餐廳' }).click()
    await host.getByRole('button', { name: '開始投票' }).click()
    await expect(guest.getByLabel('我想換地點')).toBeVisible()
    await guest.getByLabel('我想換地點').click()
    await expect(host.getByText('目前 1/3 票，需 2 票才會換地點')).toBeVisible()
    await expect(guest.getByLabel('我想換地點')).toBeChecked()
    await expect(host.getByRole('button', { name: '啟動轉盤' })).toBeEnabled()
    await host.getByLabel('我想換地點').click()
    await expect(guest.getByText('等待發起人選擇新地點')).toBeVisible()
    await expect(host.getByRole('button', { name: '啟動轉盤' })).toHaveCount(0)

    await leaveViaHome(host)
    // 較早加入的訪客甲沒有繼任：由註冊成員接手選點與後續房主操作
    await expect(other.getByRole('heading', { name: '選擇新地點' })).toBeVisible()
    await expect(guest.getByRole('heading', { name: '選擇新地點' })).toHaveCount(0)
    await other.getByRole('button', { name: '選擇出發點' }).click()
    await other.locator('.leaflet-container').click({ position: { x: 160, y: 100 } })
    await other.getByRole('button', { name: '完成', exact: true }).click()
    await other.getByRole('button', { name: '確認新地點' }).click()
    await expect(guest.getByRole('button', { name: '我準備好了' })).toBeVisible()
    await expect(guest.getByRole('slider', { name: /價位偏好/ })).toHaveValue('1600')
    await guest.getByRole('button', { name: '我準備好了' }).click()
    await other.getByRole('button', { name: '開始搜尋餐廳' }).click()
    await other.getByRole('button', { name: '開始投票' }).click()
    await other.getByRole('button', { name: '啟動轉盤' }).click()
    await expect(other.getByRole('button', { name: '排除這家並重轉' })).toBeVisible({ timeout: 30_000 })
    const pendingCard = (page: Page) => page.locator('div.card').filter({ has: page.getByText('抽中待確認', { exact: true }) })
    const firstWinner = await pendingCard(other).getByRole('heading').innerText()
    await expect(guest.getByRole('button', { name: '確認就吃這家' })).toHaveCount(0)
    await expect(guest.getByLabel('我想換地點')).toHaveCount(0)
    await expect(guest.getByText('保留這次聚餐紀錄？')).toHaveCount(0)
    await other.getByRole('button', { name: '排除這家並重轉' }).click()
    await expect(pendingCard(other).getByRole('heading')).not.toHaveText(firstWinner, { timeout: 30_000 })
    const finalWinner = await pendingCard(other).getByRole('heading').innerText()
    await expect(pendingCard(guest).getByRole('heading')).toHaveText(finalWinner, { timeout: 30_000 })
    await other.getByRole('button', { name: '確認就吃這家' }).click()
    await expect(guest.getByText('今天就吃', { exact: true })).toBeVisible()
    await expect(guest.getByText('保留這次聚餐紀錄？')).toBeVisible()
    await guest.getByRole('button', { name: '這次先不要' }).click()
    await expect(guest.getByText('保留這次聚餐紀錄？')).toHaveCount(0)
    await guest.goto(invitation)
    await expect(guest.getByText('今天就吃', { exact: true })).toBeVisible({ timeout: 15_000 })
    await expect(guest.getByLabel('你的暱稱')).toHaveCount(0)
    await expect(guest.getByText('保留這次聚餐紀錄？')).toHaveCount(0)
    await other.getByRole('link', { name: '足跡', exact: true }).click()
    await expect(other.getByRole('listitem')).toHaveCount(1)
    await expect(other.getByRole('listitem')).toContainText(finalWinner)
    await expect(other.getByRole('listitem')).not.toContainText(firstWinner)
    await leaveViaHome(guest)
    await expect(guest.getByRole('button', { name: '發起聚餐' })).toHaveCount(0)
    await expect(guest.getByRole('link', { name: '註冊後發起聚餐' })).toBeVisible()
  } finally {
    await hostContext.close()
    await guestContext.close()
    await otherContext.close()
  }
})

test('全否決擋抽選（嚴格條件房）', async ({ browser }) => {
  const ctxA = await browser.newContext({
    geolocation: { latitude: 25.0478, longitude: 121.517 },
    permissions: ['geolocation'],
    reducedMotion: 'reduce',
  })
  const ctxB = await browser.newContext({ permissions: [], reducedMotion: 'reduce' })
  const a = await ctxA.newPage()
  const b = await ctxB.newPage()

  try {
    await Promise.all([signup(a, 'strictHostA'), signup(b, 'strictMemberB')])
    await createAndJoinRoom(a, b)

    // Budget 100 maps to level 1. At 500m the mock fixture stays within the room's four-veto quota.
    await setConditions(a, 1600, 500)
    await setConditionsAndReady(b, 100, 500)
    await expect(a.getByText('已準備', { exact: true })).toHaveCount(1)

    const searchResponsePromise = a.waitForResponse(response =>
      response.request().method() === 'POST' && response.url().endsWith('/search'))
    await a.getByRole('button', { name: '開始搜尋餐廳' }).click()
    const searchResponse = await searchResponsePromise
    expect(searchResponse.status()).toBe(200)

    const candidateHeadingA = a.getByText(/候選餐廳（\d+）/)
    const candidateHeadingB = b.getByText(/候選餐廳（\d+）/)
    await expect(candidateHeadingA).toBeVisible()
    await expect(candidateHeadingB).toBeVisible()
    await expect(b.getByText('餐廳資料 Powered by Google', { exact: true })).toHaveCount(0)
    const restaurantNames = await b.getByTestId('candidate-name').allInnerTexts()
    const keptCount = restaurantNames.length
    expect(keptCount).toBeGreaterThan(0)
    expect(keptCount).toBeLessThanOrEqual(4)
    await expect(candidateHeadingA).toHaveText(`候選餐廳（${keptCount}）`)
    await expect(candidateHeadingB).toHaveText(`候選餐廳（${keptCount}）`)
    console.log(`[task-13-strict] runtime kept count: ${keptCount}`)

    await a.getByRole('button', { name: '開始投票' }).click()
    await expect(votingCard(b, restaurantNames[0])
      .getByRole('button', { name: '否決', exact: true })).toBeVisible()

    const bNames = restaurantNames.slice(0, Math.min(2, keptCount))
    const aNames = restaurantNames.slice(bNames.length)
    for (const name of bNames) await castVeto(b, name, 'strictMemberB')
    for (const name of aNames) await castVeto(a, name, 'strictHostA')

    const allVetoBanner = '候選已全數被否決，需有人收回否決才能抽選'
    await expect(a.getByText(allVetoBanner, { exact: true })).toBeVisible()
    await expect(b.getByText(allVetoBanner, { exact: true })).toBeVisible()
    await expect(a.getByRole('button', { name: '啟動轉盤' })).toBeDisabled()

    await retractVeto(b, bNames[0])
    await expect(a.getByText(allVetoBanner, { exact: true })).toHaveCount(0)
    await expect(b.getByText(allVetoBanner, { exact: true })).toHaveCount(0)
    await expect(a.getByRole('button', { name: '啟動轉盤' })).toBeEnabled()
  } finally {
    await ctxA.close()
    await ctxB.close()
  }
})

// Round 4（ADR-0007）：房主回首頁＝退房，joined_at 最早者繼任（註冊成員優先）；
// 驗留房者 UI 的 Realtime 膠水——搜尋鈕浮現、成員數縮減、ready 鈕消失（isHost 重算）。
test('房主繼任（lobby 中房主回首頁）', async ({ browser }) => {
  const ctxA = await browser.newContext({
    geolocation: { latitude: 25.0478, longitude: 121.517 },
    permissions: ['geolocation'],
  })
  const ctxB = await browser.newContext({ permissions: [] })
  try {
    const a = await ctxA.newPage()
    const b = await ctxB.newPage()
    await Promise.all([signup(a, 'suc-hostA'), signup(b, 'suc-memberB')])
    await createAndJoinRoom(a, b)
    // 繼任前：B 是普通成員——有 ready 鈕、無房主搜尋鈕
    await expect(b.getByRole('button', { name: '我準備好了' })).toBeVisible()
    await expect(b.getByRole('button', { name: /開始搜尋餐廳|還沒準備好/ })).toHaveCount(0)
    // readiness 成為 search invariant 後，先讓 B ready，房主搜尋鈕才是可聚焦的背景控制項。
    await b.getByRole('button', { name: '我準備好了' }).click()
    await expect(a.getByText('已準備', { exact: true })).toHaveCount(1)
    // Round 5（Codex P2）：dialog 開著時背景整塊 inert——fixed 遮罩只擋得住指標，
    // 擋不住 tab 順序。開啟前後各量一次，證明斷言不是恆為 false 的空話。
    expect(await canFocusBackground(a, '開始搜尋餐廳')).toBe(true)
    await a.getByRole('link', { name: '回首頁' }).click()
    await expect(a.getByRole('dialog')).toBeVisible() // 房籍重查是非同步的，等它開
    expect(await canFocusBackground(a, '開始搜尋餐廳')).toBe(false)
    await a.getByRole('button', { name: '取消' }).click()
    await expect(a.getByRole('dialog')).toHaveCount(0)
    expect(await canFocusBackground(a, '開始搜尋餐廳')).toBe(true)

    // 房主回首頁＝退房（Round 5 起須確認）
    await leaveViaHome(a)
    // B 繼任：房主控制項浮現、成員數 2→1、ready 鈕消失（ConditionsForm isHost 分支）
    await expect(b.getByRole('button', { name: '開始搜尋餐廳' })).toBeVisible({ timeout: 10_000 })
    await expect(b.getByText('成員（1）')).toBeVisible()
    await expect(b.getByRole('button', { name: '我準備好了' })).toHaveCount(0)
    // 末位退房收尾（eng review C7）：不留永久房污染本地 DB，順帶再走一次末位刪房鏈
    await leaveViaHome(b) // settle 後房已刪
  } finally {
    await ctxA.close()
    await ctxB.close()
  }
})
