package main

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"server/internal/weights"
)

// castVote 錯誤模式：handler 據此對映 HTTP 狀態。
var (
	ErrNotMember         = errors.New("voter no longer a room member")
	ErrNotCandidate      = errors.New("restaurant not in room candidates")
	ErrVetoQuotaExceeded = errors.New("veto quota exceeded")
)

// VoteCommand：POST /vote 的領域命令內容（ADR-0003）。
type VoteCommand struct {
	Version      *int64 `json:"version"` // nil 僅供未更新的 Web 相容
	Compact      bool   `json:"compact"`
	RestaurantID string `json:"restaurant_id"`
	Kind         string `json:"kind"` // up|veto
	Op           string `json:"op"`   // cast|retract
}

// castVote：在呼叫端交易內執行投票命令的全部不變式——候選驗證、
// 否決限額（現存 veto ≤ VetoQuota）、
// 冪等寫入/收回——並回傳該成員剩餘否決額度。
// 前置：呼叫端已持有 room row lock 並驗過階段（voting→voting）。
func castVote(ctx context.Context, tx pgx.Tx, roomID, uid string, cmd VoteCommand) (vetoesRemaining int, err error) {
	// 退房制（ADR-0007）後 membership 可能在 handler 的交易外檢查後消失：
	// 命令本體交易內權威重驗，杜絕已離席者的孤兒票（孤兒否決無人能收回，轉盤永久毒化）
	// 房間鎖序列化所有寫票。否決命令只算「其他店」的票，這家店在
	// cast 後必有一票、retract 後必為零，重送也成立。贊成票不影響否決。
	var isMember, inRoom bool
	var vetoes int
	if err := tx.QueryRow(ctx, `
		select exists (select 1 from room_members where room_id=$1 and user_id=$2),
		       exists (select 1 from room_candidates where room_id=$1 and restaurant_id=$3),
		       (select count(*) from votes where room_id=$1 and user_id=$2 and kind='veto'
		         and ($4::text <> 'veto' or restaurant_id <> $3))`,
		roomID, uid, cmd.RestaurantID, cmd.Kind).Scan(&isMember, &inRoom, &vetoes); err != nil {
		return 0, fmt.Errorf("驗證投票資格與額度: %w", err)
	}
	if !isMember {
		return 0, ErrNotMember
	}
	if !inRoom {
		return 0, ErrNotCandidate
	}
	sql := `delete from votes where room_id=$1 and user_id=$2 and restaurant_id=$3 and kind=$4`
	if cmd.Op == "cast" {
		if cmd.Kind == "veto" {
			if vetoes >= weights.VetoQuota {
				return 0, ErrVetoQuotaExceeded
			}
			vetoes++
		}
		sql = `insert into votes(room_id,user_id,restaurant_id,kind) values ($1,$2,$3,$4) on conflict do nothing`
	}
	if _, err := tx.Exec(ctx, sql, roomID, uid, cmd.RestaurantID, cmd.Kind); err != nil {
		return 0, fmt.Errorf("更新投票: %w", err)
	}
	return weights.VetoQuota - vetoes, nil
}
