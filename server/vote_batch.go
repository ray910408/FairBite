package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"server/internal/engine"
)

// 同房第一張票立刻取鎖，取鎖期間抵達的票共用同一交易。沒有定時器或常駐 worker。
// 限制單次鎖內工作量；其他 API 實例仍由 PostgreSQL 的房間列鎖序列化。
const maxVoteBatch = 20

var errVoteRescore = errors.New("投票重算失敗")

type voteBatcher struct {
	pool    *pgxpool.Pool
	weather WeatherProvider
	mu      sync.Mutex
	pending map[string]*voteBatch
}

type pendingVote struct {
	ctx       context.Context
	uid       string
	version   int64
	cmd       VoteCommand
	err       error
	remaining int
	tally     map[string]engine.VoteInfo
}

type voteBatch struct {
	votes  []*pendingVote
	done   chan struct{}
	err    error
	input  engine.EngineInput
	result engine.EngineResult
}

func (v *voteBatcher) submit(roomID string, vote *pendingVote) *voteBatch {
	v.mu.Lock()
	b := v.pending[roomID]
	first := b == nil
	if first {
		b = &voteBatch{done: make(chan struct{}), err: errors.New("投票交易中斷")}
		v.pending[roomID] = b
	}
	b.votes = append(b.votes, vote)
	if len(b.votes) == maxVoteBatch {
		delete(v.pending, roomID)
	}
	v.mu.Unlock()

	if first {
		defer close(b.done)
		defer v.seal(roomID, b) // BEGIN 失敗或 panic 也不能留下未完成的批次。
		b.err = v.execute(roomID, b)
	} else {
		select {
		case <-b.done:
		case <-vote.ctx.Done():
			return nil
		}
	}
	return b
}

func (v *voteBatcher) seal(roomID string, b *voteBatch) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.pending[roomID] == b {
		delete(v.pending, roomID)
	}
}

func (v *voteBatcher) execute(roomID string, b *voteBatch) error {
	// 任一瀏覽器斷線都不能取消其他人的交易。尚未開始寫入的取消請求由 apply 略過。
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tx, err := v.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	room, err := scanRoom(tx.QueryRow(ctx,
		`select `+roomColumns+` from rooms where id=$1 and status=$2 for update`, roomID, statusVoting))
	v.seal(roomID, b)
	if err != nil {
		return err
	}
	if err := b.apply(ctx, tx, room); err != nil {
		return err
	}
	if !slices.ContainsFunc(b.votes, func(vote *pendingVote) bool { return vote.err == nil }) {
		return nil // 整批被拒絕，rollback。
	}
	wx := loadWeatherCached(v.weather, room.CenterLat, room.CenterLng, roomEvalTime(room))
	b.result, b.input, err = rescoreRoom(ctx, tx, room, wx)
	if err != nil {
		return fmt.Errorf("%w: %w", errVoteRescore, err)
	}
	return tx.Commit(ctx)
}

func (b *voteBatch) apply(ctx context.Context, tx pgx.Tx, room RoomRow) error {
	var batch pgx.Batch
	for i, vote := range b.votes {
		if vote.err = vote.ctx.Err(); vote.err != nil {
			continue
		}
		if vote.version != room.SearchVersion || (vote.cmd.Version != nil && *vote.cmd.Version != room.SearchVersion) {
			vote.err = roomRejected("搜尋批次已更新")
			continue
		}
		vote.queue(&batch, room.ID)
		// 舊版完整回應需看見自己這一票之後、下一票之前的票數。
		if !vote.cmd.Compact && i < len(b.votes)-1 {
			batch.Queue(loadVotesSQL, room.ID).Query(collectInto(&vote.tally, scanVotes))
		}
	}
	if batch.Len() == 0 {
		return nil
	}
	// 與寫票同一次往返，COMMIT 才會送出。只通知鎖內仍在房裡的人，
	// 退房後即使舊分頁還連著，也不會再收到訊號。實際票數仍走 room_snapshot。
	batch.Queue(`select realtime.send('{}'::jsonb, 'refresh',
		'vote:' || user_id::text || ':' || room_id::text, true)
		from room_members where room_id=$1`, room.ID)
	return tx.SendBatch(ctx, &batch).Close()
}

// 提交後才產生舊版回應，避免在鎖內重複計算中間結果。
func (b *voteBatch) resultFor(vote *pendingVote) engine.EngineResult {
	if vote.tally == nil {
		return b.result
	}
	in := b.input
	in.Votes = vote.tally
	return engine.Evaluate(in)
}
