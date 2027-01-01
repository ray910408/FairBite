import { expect, test, type Page } from '@playwright/test'

// 捲動與吸附要真的版面才測得到（jsdom 沒有）。只需 vite dev，不需 Go／Supabase。
const column = (page: Page, unit: '時' | '分') => page.getByRole('radiogroup', { name: `用餐時間（${unit}）` })

// 模擬手指捲動 n 列；由元件自己選值
const scrollRows = (page: Page, unit: '時' | '分', n: number) => column(page, unit).evaluate((el, rows) => {
  el.scrollTop += rows * (el.scrollHeight - el.clientHeight) / (el.childElementCount - 1)
}, n)

// 選中那列離滾輪中線幾 px
const offCenter = (page: Page, unit: '時' | '分') => column(page, unit).evaluate(el => {
  const box = el.getBoundingClientRect()
  const row = el.querySelector('label:has(:checked)')?.getBoundingClientRect()
  return row ? Math.abs((row.top + row.bottom) / 2 - (box.top + box.bottom) / 2) : Infinity
})

test.beforeEach(async ({ page }) => { await page.goto('/e2e/time-wheel.html') })

test('打開就停在目前的時間；兩欄同時捲動，各自選到中間那列', async ({ page }) => {
  await expect.poll(() => offCenter(page, '時')).toBeLessThan(2)
  await expect.poll(() => offCenter(page, '分')).toBeLessThan(2)
  await Promise.all([scrollRows(page, '時', 2), scrollRows(page, '分', -3)])
  await expect(page.locator('output')).toHaveText('20:15')
})

// 等停下才選的話，捲完馬上按搜尋會用到舊的時間
test('捲到就選，不等停下', async ({ page }) => {
  const shown = await column(page, '時').evaluate(async el => {
    el.scrollTop += 2 * (el.scrollHeight - el.clientHeight) / (el.childElementCount - 1)
    await new Promise(resolve => setTimeout(resolve, 50))
    return el.ownerDocument.querySelector('output')?.textContent
  })
  expect(shown).toBe('20:30')
})

test('點選遠的列：捲過去的途中不會選到中間經過的列', async ({ page }) => {
  await column(page, '時').getByRole('radio', { name: '20' }).click()
  await expect.poll(() => offCenter(page, '時')).toBeLessThan(2)
  await expect(page.locator('output')).toHaveText('20:30')
  await expect(page.locator('output')).toHaveAttribute('data-changes', '1')
})

test('點選與方向鍵也能選，選中的列會捲到中間', async ({ page }) => {
  await column(page, '時').getByRole('radio', { name: '20' }).click()
  await expect(page.locator('output')).toHaveText('20:30')
  await page.keyboard.press('ArrowDown')
  await page.keyboard.press('ArrowDown')
  await expect(page.locator('output')).toHaveText('22:30')
  await expect.poll(() => offCenter(page, '時')).toBeLessThan(2)
})

test('滾輪捲到底，頁面不會跟著捲；鎖定時滾不動', async ({ page }) => {
  await column(page, '時').hover()
  for (let i = 0; i < 12; i++) await page.mouse.wheel(0, 400)
  await expect(page.locator('output')).toHaveText('23:30')
  await page.mouse.wheel(0, 400)
  expect(await page.locator('html').evaluate(html => html.scrollTop)).toBe(0)

  await page.getByRole('button', { name: '鎖定' }).click()
  await column(page, '時').hover()
  await page.mouse.wheel(0, -400)
  await page.waitForTimeout(400)
  await expect(page.locator('output')).toHaveText('23:30')
})

test('離中間越遠的列越扁：看得出是滾筒', async ({ page }) => {
  await expect.poll(() => offCenter(page, '時')).toBeLessThan(2)
  const heights = await column(page, '時').evaluate(el => ['18', '19', '20'].map(hour =>
    el.querySelector(`label:has([value="${hour}"]) > span`)?.getBoundingClientRect().height ?? 0))
  expect(heights[1] / heights[0]).toBeLessThan(0.9)
  expect(heights[2] / heights[0]).toBeLessThan(0.65)
})

test('只能上下滑：左右推不動', async ({ page }) => {
  await column(page, '時').hover()
  await page.mouse.wheel(300, 0)
  await page.waitForTimeout(300)
  expect(await column(page, '時').evaluate(el => {
    const style = el.ownerDocument.defaultView?.getComputedStyle(el)
    return [el.scrollLeft, style?.overflowX, style?.touchAction]
  })).toEqual([0, 'hidden', 'pan-y'])
  await expect(page.locator('output')).toHaveText('18:30')
})
