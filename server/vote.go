package main

import (
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"server/internal/weights"
)

// 投票錯誤模式：handler 據此對映 HTTP 狀態。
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

// 一個命令一個 SQL statement。pgx 按順序送出，同一人的下一票會讀到前一票的結果。
// 只數其他店的否決，扣掉 cast 後必有的那一票，重送也不會重扣。
// 鎖內驗證失敗就不寫該票，仍回傳原因；真正的 SQL 錯誤才中止整筆交易。
const voteChecksSQL = `
	with checks as (
		select exists (select 1 from room_members where room_id=$1 and user_id=$2) as member_ok,
		       exists (select 1 from room_candidates where room_id=$1 and restaurant_id=$3) as candidate_ok,
		       $5::int - (select count(*) from votes where room_id=$1 and user_id=$2 and kind='veto'
		                   and ($4::text <> 'veto' or restaurant_id <> $3)) as remaining
	), applied as (`

const voteOutcomeSQL = `) select member_ok, candidate_ok, remaining from checks`

const castVoteSQL = voteChecksSQL + `
	insert into votes(room_id,user_id,restaurant_id,kind,created_at)
	select $1,$2,$3,$4,clock_timestamp() from checks
	where member_ok and candidate_ok and ($4 <> 'veto' or remaining >= 0)
	on conflict do nothing` + voteOutcomeSQL

const retractVoteSQL = voteChecksSQL + `
	delete from votes using checks
	where member_ok and candidate_ok and room_id=$1 and user_id=$2 and restaurant_id=$3 and kind=$4` + voteOutcomeSQL

func (v *pendingVote) queue(batch *pgx.Batch, roomID string) {
	sql, quota := retractVoteSQL, weights.VetoQuota
	if v.cmd.Op == "cast" {
		sql = castVoteSQL
		if v.cmd.Kind == "veto" {
			quota--
		}
	}
	batch.Queue(sql, roomID, v.uid, v.cmd.RestaurantID, v.cmd.Kind, quota).QueryRow(func(row pgx.Row) error {
		var member, candidate bool
		if err := row.Scan(&member, &candidate, &v.remaining); err != nil {
			return fmt.Errorf("更新投票: %w", err)
		}
		switch {
		case !member:
			v.err = ErrNotMember
		case !candidate:
			v.err = ErrNotCandidate
		case v.cmd.Kind == "veto" && v.cmd.Op == "cast" && v.remaining < 0:
			v.err = ErrVetoQuotaExceeded
		}
		return nil
	})
}
