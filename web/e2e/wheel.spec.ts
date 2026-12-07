import { expect, test } from '@playwright/test'

// 抽選結果晚一拍才到時，轉盤掛上去與設定終點角度之間瀏覽器若沒算過一次樣式，
// CSS transition 沒有起點，轉盤直接跳到終點（電腦上偶發「轉盤沒在轉」）。只需 vite dev，不需 Go／Supabase。
test('每次抽選轉盤都真的在轉（transition 有跑起來）', async ({ page }) => {
  await page.goto('/e2e/wheel.html')
  const disc = page.locator('svg.rounded-full')
  for (let i = 0; i < 8; i++) {
    // 上一輪的轉盤做記號：等的是新掛上的轉盤，不讓還在轉的舊轉盤冒充
    if (i > 0) await disc.evaluate(svg => svg.setAttribute('data-previous', ''))
    await page.getByRole('button', { name: '抽選', exact: true }).click()
    const fresh = page.locator('svg.rounded-full:not([data-previous])')
    await fresh.waitFor()
    // 輪詢 transform transition 進入 running（取代固定 300ms sleep），兼驗過場真的有跑起來
    await expect.poll(
      () => fresh.evaluate(svg =>
        // e2e 的 tsconfig 沒有 DOM lib：CSSTransition 型別寫成結構型別
        svg.getAnimations().some((a: { transitionProperty?: string; playState?: string }) =>
          a.transitionProperty === 'transform' && a.playState === 'running')),
      { message: `第 ${i + 1} 次抽選`, intervals: [30, 50, 100], timeout: 2000 },
    ).toBe(true)
  }
})
