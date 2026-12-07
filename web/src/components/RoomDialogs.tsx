import { Link } from 'react-router-dom'
import type { ConfirmAsk } from '../hooks/useConfirmDialog'
import type { LeaveTarget } from '../lib/roomMembership'
import { LeaveConfirm, LeaveRoomsBody } from './LeaveConfirm'

// 房間頁的兩個確認框。按鈕組 320px 直排、sm 以上並排——按鈕不壓縮成兩行字

// 退房確認（ADR-0007：回首頁＝離席），開關由 useLeaveDialog 管
export function LeaveRoomDialog({ target, onClose }: { target: LeaveTarget; onClose: () => void }) {
  return (
    <LeaveConfirm title="退出聚餐？" onClose={onClose} actionsClassName="sm:flex-row"
      actions={<>
        <button type="button" autoFocus className="btn btn-quiet w-full sm:flex-1"
          onClick={onClose}>
          取消
        </button>
        {/* 使用者在這裡已經看過後果：帶旗標過去讓 HomePage mount 直接退房，不再問第二次 */}
        <Link to="/" state={{ leaveConfirmed: true }}
          className="btn w-full bg-danger text-on-danger sm:flex-1">退出聚餐</Link>
      </>}>
      <LeaveRoomsBody target={target} />
    </LeaveConfirm>
  )
}

// 站內確認框（修改條件、取消初選、最後一家重轉），開關由 useConfirmDialog 管
export function ConfirmDialog({ ask, onClose }: { ask: ConfirmAsk; onClose: () => void }) {
  return (
    <LeaveConfirm title={ask.title} onClose={onClose} actionsClassName="sm:flex-row"
      actions={<>
        <button type="button" autoFocus className="btn btn-quiet w-full sm:flex-1" onClick={onClose}>
          取消
        </button>
        <button type="button" className="btn w-full bg-danger text-on-danger sm:flex-1"
          onClick={() => { onClose(); void ask.onConfirm() }}>
          {ask.confirmLabel}
        </button>
      </>}>
      <p className="text-sm text-fg-muted">{ask.body}</p>
    </LeaveConfirm>
  )
}
