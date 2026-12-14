package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/jackc/pgx/v5"
)

func TestCommandsRejectStaleScreen(t *testing.T) {
	for _, tc := range []struct {
		path   string
		status string
	}{
		{"search", statusLobby},
		{"start-voting", statusCandidates},
		{"edit-conditions", statusCandidates},
		{"cancel-shortlist", statusShortlisting},
		{"draw", statusVoting},
		{"vote", statusVoting},
	} {
		t.Run(tc.path, func(t *testing.T) {
			pool, id, users, restaurants := seedShortlistRoom(t, tc.status, 1, 4)
			// 回到相同階段，候選也有同一家店。舊畫面的版本是 0。
			ctx := context.Background()
			if _, err := pool.Exec(ctx, "update rooms set search_version=search_version+1 where id=$1", id); err != nil {
				t.Fatal(err)
			}
			body := `{"version":0}`
			if tc.path == "vote" {
				body = fmt.Sprintf(`{"version":0,"restaurant_id":%q,"kind":"up","op":"cast","compact":true}`, restaurants[0])
			}
			w := pendingPost(t, newTestApp(t, pool), users[0], "/api/rooms/"+id+"/"+tc.path, body)
			if w.Code != http.StatusConflict {
				t.Fatalf("stale command: %d %s", w.Code, w.Body.String())
			}
			room, err := LoadRoom(ctx, pool, id)
			if err != nil || room.Status != tc.status || room.DrawVersion != 0 || room.SearchVersion != 1 {
				t.Fatalf("room after stale command: %+v %v", room, err)
			}
			if n := shortlistCount(t, pool, "select count(*) from votes where room_id=$1", id); n != 0 {
				t.Fatalf("stale screen wrote %d votes", n)
			}
		})
	}
}

func TestHostTransitionChecksVersionAgainUnderLock(t *testing.T) {
	pool, id, _, _ := seedShortlistRoom(t, statusCandidates, 1, 4)
	ctx := context.Background()
	before, err := LoadRoom(ctx, pool, id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "update rooms set search_version=search_version+1 where id=$1", id); err != nil {
		t.Fatal(err)
	}
	err = transitionHostRoom(ctx, pool, before, statusCandidates, statusLobby, func(pgx.Tx, RoomRow) error {
		t.Fatal("stale transition must not clear the new round")
		return nil
	})
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("expected version conflict, got %v", err)
	}
}

func TestCompactVoteAndLegacyResponse(t *testing.T) {
	pool, id, users, restaurants := seedShortlistRoom(t, statusVoting, 1, 4)
	h := newTestApp(t, pool)
	path := "/api/rooms/" + id + "/vote"
	vote := fmt.Sprintf(`"restaurant_id":%q,"kind":"up","op":"cast"`, restaurants[0])
	for _, invalid := range []string{`"compact":true`, `"version":null,"compact":true`, `"version":-1`} {
		w := pendingPost(t, h, users[0], path, "{"+invalid+","+vote+"}")
		if w.Code != http.StatusBadRequest {
			t.Fatalf("invalid version %s: %d %s", invalid, w.Code, w.Body.String())
		}
	}
	w := pendingPost(t, h, users[0], path, `{"version":0,"compact":true,`+vote+"}")
	if w.Code != http.StatusNoContent || w.Body.Len() != 0 {
		t.Fatalf("compact vote response: %d %s", w.Code, w.Body.String())
	}
	if n := shortlistCount(t, pool, "select count(*) from votes where room_id=$1", id); n != 1 {
		t.Fatal("compact vote not persisted")
	}
	w = pendingPost(t, h, users[0], path, "{"+vote+"}")
	if w.Code != http.StatusOK || w.Body.Len() == 0 {
		t.Fatalf("legacy vote response: %d %s", w.Code, w.Body.String())
	}
}

func TestHostRoundRejectsMalformedVersion(t *testing.T) {
	pool, id, users, _ := seedShortlistRoom(t, statusCandidates, 1, 4)
	for _, body := range []string{`{"version":-1}`, `{"version":"0"}`, `{"version":null}`, `{`} {
		shortlistCall(t, pool, handleEditConditions, id, users[0], body, http.StatusBadRequest)
	}
	shortlistCall(t, pool, handleEditConditions, id, users[0], `{"version":0}`, http.StatusNoContent)
}
