// @vitest-environment jsdom
import { fireEvent, render, screen } from '@testing-library/react'
import { expect, it, vi } from 'vitest'
import '../test/dom'
import LocationPicker from './LocationPicker'

// Leaflet 是展開時才動態載入的 chunk：離線或部署後舊 chunk 不在時 import 會失敗
vi.mock('leaflet', () => { throw new Error('Failed to fetch dynamically imported module') })

it('地圖載入失敗時顯示中文說明，不是只剩灰框', async () => {
  render(<LocationPicker value={null} onChange={() => {}} />)
  fireEvent.click(screen.getByRole('button', { name: '選擇出發點' }))
  expect((await screen.findByRole('alert')).textContent)
    .toBe('地圖載入失敗，請重新整理頁面；也可以先用上面的搜尋或目前位置選點')
  // 其他選點方式照常可用
  expect(screen.getByRole('button', { name: '使用目前位置' })).toBeTruthy()
})

it('改用定位（失敗）後地圖載入失敗的說明仍在', async () => {
  render(<LocationPicker value={null} onChange={() => {}} />)
  fireEvent.click(screen.getByRole('button', { name: '選擇出發點' }))
  await screen.findByRole('alert')
  // jsdom 沒有 navigator.geolocation：定位會失敗，開始定位時會先清掉搜尋／定位的錯誤
  fireEvent.click(screen.getByRole('button', { name: '使用目前位置' }))
  await screen.findByText('瀏覽器無法使用定位功能')
  expect(screen.getAllByRole('alert').map(a => a.textContent))
    .toContain('地圖載入失敗，請重新整理頁面；也可以先用上面的搜尋或目前位置選點')
})
