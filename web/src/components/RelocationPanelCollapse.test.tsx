// @vitest-environment jsdom
import { useState } from 'react'
import { fireEvent, render, screen } from '@testing-library/react'
import { expect, it, vi } from 'vitest'
import '../test/dom'
import type { DeparturePoint } from '../lib/departure'
import { getPosition } from '../lib/geolocation'
import RelocationPanel from './RelocationPanel'

vi.mock('leaflet', () => { throw new Error('no map in jsdom') })
vi.mock('../lib/geolocation')

// saves：伺服器收下才會改寫現任出發點（useRoomActions 的 saveRoomDeparture）
function Lobby({ saves }: { saves: boolean }) {
  const [current, setCurrent] = useState<DeparturePoint | null>({ lat: 25, lng: 121.5, label: '台北車站' })
  return <RelocationPanel isHost status="lobby" wantChange={false} yesCount={0} memberCount={1} busy={false}
    hasLocation current={current} onVote={() => {}} onChoose={p => { if (saves) setCurrent(p) }} />
}

async function confirmGPS(saves: boolean) {
  vi.mocked(getPosition).mockResolvedValue({ lat: 25.1, lng: 121.6 })
  render(<Lobby saves={saves} />)
  fireEvent.click(screen.getByRole('button', { name: '變更' }))
  fireEvent.click(screen.getByRole('button', { name: '使用目前位置' }))
  fireEvent.click(await screen.findByRole('button', { name: '確認用餐地點' }))
}

it('確認地點成功後地圖自己收起，顯示新地點，焦點回到這張卡', async () => {
  await confirmGPS(true)
  expect(screen.queryByRole('textbox', { name: '搜尋出發點' })).toBeNull()
  expect(screen.getByRole('button', { name: '變更' })).toBeTruthy()
  expect(screen.getByText('目前位置')).toBeTruthy()
  expect(document.activeElement).toBe(screen.getByRole('heading', { name: '調整用餐地點' }))
})

it('確認失敗時維持展開，可以再送一次', async () => {
  await confirmGPS(false)
  expect(screen.getByRole('textbox', { name: '搜尋出發點' })).toBeTruthy()
  expect(screen.getByRole('button', { name: '確認用餐地點' })).toBeTruthy()
})
