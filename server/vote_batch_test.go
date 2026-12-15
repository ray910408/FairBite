package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"server/internal/weights"
)

func TestVoteBatchPreservesCommandOrder(t *testing.T) {
	pool, id, users, restaurants := seedShortlistRoom(t, statusVoting, 2, 4)
	v := voteBatcher{pool: pool, weather: failingWeather{}}
	b := &voteBatch{}
	add := func(user, rid, kind, op string) *pendingVote {
		vote := &pendingVote{ctx: t.Context(), uid: user,
			cmd: VoteCommand{RestaurantID: rid, Kind: kind, Op: op}}
		b.votes = append(b.votes, vote)
		return vote
	}
	one := add(users[0], restaurants[0], "up", "cast")
	two := add(users[1], restaurants[0], "up", "cast")
	first := add(users[0], restaurants[0], "veto", "cast")
	repeat := add(users[0], restaurants[0], "veto", "cast")
	second := add(users[0], restaurants[1], "veto", "cast")
	over := add(users[0], restaurants[2], "veto", "cast")
	invalid := add(users[0], id, "up", "cast")
	stale := add(users[1], restaurants[3], "up", "cast")
	stale.version++
	retract := add(users[0], restaurants[0], "veto", "retract")
	last := add(users[0], restaurants[2], "veto", "cast")
	last.cmd.Compact = true
	if err := v.execute(id, b); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(over.err, ErrVetoQuotaExceeded) || !errors.Is(invalid.err, ErrNotCandidate) ||
		!errors.Is(stale.err, roomRejected("搜尋批次已更新")) {
		t.Fatalf("wrong rejections: %v / %v / %v", over.err, invalid.err, stale.err)
	}
	for vote, want := range map[*pendingVote]int{
		one: weights.VetoQuota, two: weights.VetoQuota, first: 1, repeat: 1,
		second: 0, retract: 1, last: 0,
	} {
		if vote.err != nil || vote.remaining != want {
			t.Fatalf("%+v: remaining=%d want %d, err=%v", vote.cmd, vote.remaining, want, vote.err)
		}
	}
	if one.tally[restaurants[0]].Ups != 1 || two.tally[restaurants[0]].Ups != 2 ||
		len(b.resultFor(one).Excluded) != 0 || len(b.resultFor(first).Excluded) != 1 ||
		len(b.resultFor(second).Excluded) != 2 || len(b.resultFor(retract).Excluded) != 1 {
		t.Fatal("legacy response did not use the tally after its own command")
	}
	votes, err := LoadVotes(t.Context(), pool, id)
	if err != nil || len(votes) != 3 || votes[restaurants[0]].Ups != 2 ||
		len(votes[restaurants[0]].Vetoers) != 0 || len(votes[restaurants[1]].Vetoers) != 1 ||
		len(votes[restaurants[2]].Vetoers) != 1 {
		t.Fatalf("persisted votes = %+v, err=%v", votes, err)
	}
	if n := shortlistCount(t, pool, `select count(*) from room_candidates
		where room_id=$1 and status='excluded' and restaurant_id=any($2::uuid[])`, id, restaurants[1:3]); n != 2 {
		t.Fatalf("persisted exclusions = %d, want 2", n)
	}
}

func TestVoteBatchConcurrentCommit(t *testing.T) {
	pool, id, users, restaurants := seedShortlistRoom(t, statusVoting, 3, 3)
	v := voteBatcher{pool: pool, weather: failingWeather{}, pending: make(map[string]*voteBatch)}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	// 用真實的房間鎖固定合併時機，不靠排程快慢決定兩票是否同批。
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, "select id from rooms where id=$1 for update", id); err != nil {
		t.Fatal(err)
	}
	first, disconnect := context.WithCancel(ctx)
	defer disconnect()
	replies := make(chan int, len(users))
	for i, uid := range users {
		requestCtx := ctx
		if i == 0 {
			requestCtx = first
		}
		body := fmt.Sprintf(`{"restaurant_id":%q,"kind":"up","op":"cast","version":0,"compact":true}`, restaurants[i])
		r := httptest.NewRequestWithContext(context.WithValue(requestCtx, userIDKey, uid), "POST", "/", strings.NewReader(body))
		r.SetPathValue("id", id)
		go func() {
			w := httptest.NewRecorder()
			v.handleVote(w, r)
			replies <- w.Code
		}()
		for {
			v.mu.Lock()
			b := v.pending[id]
			queued := b != nil && len(b.votes) == i+1
			v.mu.Unlock()
			if queued {
				break
			}
			select {
			case code := <-replies:
				t.Fatalf("response before lock release: %d", code)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			case <-time.After(time.Millisecond):
			}
		}
	}
	disconnect()
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	success := 0
	for range users {
		select {
		case code := <-replies:
			if code == http.StatusNoContent {
				success++
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	if success != 2 || len(v.pending) != 0 {
		t.Fatalf("success=%d pending=%d", success, len(v.pending))
	}
	if n := shortlistCount(t, pool, `select count(*) from votes where room_id=$1 and user_id<>$2`, id, users[0]); n != 2 {
		t.Fatalf("other clients' votes = %d", n)
	}
	if n := shortlistCount(t, pool, `select count(*) from votes where room_id=$1 and user_id=$2`, id, users[0]); n != 0 {
		t.Fatal("disconnected leader wrote a vote")
	}
	if n := shortlistCount(t, pool, `select count(distinct xmin::text) from votes where room_id=$1`, id); n != 1 {
		t.Fatalf("want one committed transaction, got %d", n)
	}
	if n := shortlistCount(t, pool, `select count(*) from realtime.messages m
		join room_members rm on m.topic='vote:' || rm.user_id::text || ':' || rm.room_id::text
		where rm.room_id=$1 and m.private and m.event='refresh' and m.payload - 'id' = '{}'`, id); n != len(users) {
		t.Fatalf("want one empty private signal per member, got %d", n)
	}
}

func TestVoteBatchRollsBackWhenScoringFails(t *testing.T) {
	pool, id, users, restaurants := seedShortlistRoom(t, statusVoting, 2, 3)
	// 強制分數變更通知的 bigint + 1 失敗，不需替換資料庫函式或建立全域 trigger。
	if _, err := pool.Exec(t.Context(), "update rooms set delete_version=9223372036854775807 where id=$1", id); err != nil {
		t.Fatal(err)
	}
	v := voteBatcher{pool: pool, weather: failingWeather{}}
	b := &voteBatch{}
	for i, uid := range users {
		b.votes = append(b.votes, &pendingVote{ctx: t.Context(), uid: uid,
			cmd: VoteCommand{RestaurantID: restaurants[i], Kind: "up", Op: "cast", Compact: true}})
	}
	if err := v.execute(id, b); !errors.Is(err, errVoteRescore) {
		t.Fatalf("expected scoring failure, got %v", err)
	}
	if n := shortlistCount(t, pool, "select count(*) from votes where room_id=$1", id); n != 0 {
		t.Fatalf("failed batch persisted %d votes", n)
	}
	if n := shortlistCount(t, pool, `select count(*) from realtime.messages where topic like 'vote:%:' || $1::text`, id); n != 0 {
		t.Fatalf("failed batch published %d refresh messages", n)
	}
}
