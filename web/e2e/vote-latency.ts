import { expect, type Locator } from '@playwright/test'

type Reading = { click: number; dom: number; frame: number }
type Probe = { voteTiming?: Promise<Reading> }

// 同一台電腦的兩個瀏覽器 context，以 timeOrigin 對齊時鐘。等按鈕真的變更，
// 排除 Playwright 點擊準備、跨程序往返與輪詢時間。rAF 是下一幀的繪製機會。
type Target = { attribute?: string; value?: boolean; text?: string; present?: boolean }

async function observe(button: Locator, mine: boolean, target: Target) {
  await button.evaluate((node, action) => {
    const win = node.ownerDocument.defaultView!
    const now = () => win.performance.timeOrigin + win.performance.now()
    let click = 0
    if (action.mine) node.addEventListener('click', () => { click = now() }, { capture: true, once: true })
    const probe: Probe = win as Probe
    probe.voteTiming = new Promise(resolve => {
      const observer = new win.MutationObserver(() => {
        const { attribute, value, text, present } = action.target
        if (attribute && node.getAttribute(attribute) !== String(value)) return
        if (text && node.textContent?.includes(text) !== (present ?? true)) return
        observer.disconnect()
        const dom = now()
        win.requestAnimationFrame(() => resolve({ click, dom, frame: now() }))
      })
      observer.observe(node, { attributes: true, childList: true, characterData: true, subtree: true })
    })
  }, { mine, target })
}

function read(button: Locator) {
  return button.page().evaluate(() => (globalThis as Probe).voteTiming!)
}

export async function measureVotes(voter: Locator, peer: Locator, limit: number) {
  await measureControl('vote', 60, limit, cast => ({
    voter, peer, path: '/vote',
    local: { attribute: 'aria-pressed', value: cast, text: '（1）', present: cast },
    remote: { text: '（1）', present: cast },
  }))
}

// 過半後原本的 checkbox 會卸載。觀察保留的 main，確定兩邊都出現可圈選的清單。
export async function measureShortlistEntry(vote: Locator, peerVote: Locator) {
  const voter = vote.page().getByRole('main')
  const peer = peerVote.page().getByRole('main')
  const target = { text: '已圈 0/' }
  await Promise.all([observe(voter, true, target), observe(peer, false, target)])
  await vote.click()
  const [a, b] = await Promise.all([read(voter), read(peer)])
  console.log(`shortlist majority n=1 voterFrame=${(a.frame - a.click).toFixed(1)} peerFrame=${(b.frame - a.click).toFixed(1)} ms`)
  for (const main of [voter, peer]) {
    await expect(main.getByTestId('candidate-row').first()).toHaveCSS('animation-name', 'none')
    await expect(main.getByRole('heading', { level: 1 }).locator('..')).toHaveCSS('animation-name', 'none')
  }
}

export async function measureControl(label: string, n: number, limit: number, control: (cast: boolean) => {
  voter: Locator; peer: Locator; path: string; local: Target; remote: Target
}) {
  expect(Number.isInteger(limit) && limit > 0).toBe(true)
  const samples = { voterDOM: [] as number[], peerDOM: [] as number[], voterFrame: [] as number[], peerFrame: [] as number[] }
  // 先暖身一組，維持低於每人每秒 2 次的限制。
  for (let i = 0; i < n + 2; i++) {
    const { voter, peer, path, local, remote } = control(i % 2 === 0)
    await new Promise(resolve => setTimeout(resolve, 540))
    await Promise.all([observe(voter, true, local), observe(peer, false, remote)])
    const patch = path === '/rooms'
    const reply = voter.page().waitForResponse(r => new URL(r.url()).pathname.endsWith(path) &&
      r.request().method() === (patch ? 'PATCH' : 'POST'))
    await voter.click()
    expect((await reply).status()).toBe(patch || path === '/vote' ? 204 : 200)
    const [a, b] = await Promise.all([read(voter), read(peer)])
    if (i < 2) continue
    samples.voterDOM.push(a.dom - a.click)
    samples.peerDOM.push(b.dom - a.click)
    samples.voterFrame.push(a.frame - a.click)
    samples.peerFrame.push(b.frame - a.click)
  }
  for (const [key, times] of Object.entries(samples)) {
    times.sort((a, b) => a - b)
    const ms = (q: number) => times[Math.ceil(times.length * q) - 1]
    console.log(`${label} ${key} n=${times.length} p50=${ms(.5).toFixed(1)} p95=${ms(.95).toFixed(1)} max=${ms(1).toFixed(1)} ms`)
    expect.soft(ms(.95), `${label} ${key}`).toBeLessThan(limit)
  }
}
