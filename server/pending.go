package main

import (
	"context"
	"net/http"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"server/internal/engine"
	"server/internal/places"
)

type drawVersionCommand struct {
	Version int64 `json:"version"`
}

func decodeDrawVersion(w http.ResponseWriter, r *http.Request) (drawVersionCommand, bool) {
	var req drawVersionCommand
	if decodeJSONBody(w, r, maxSmallJSONBodyBytes, &req) != nil || req.Version < 1 {
		jsonError(w, http.StatusBadRequest, "抽選版本格式不正確")
		return req, false
	}
	return req, true
}

func resetExhaustedBatch(ctx context.Context, tx pgx.Tx, roomID string) error {
	if _, err := tx.Exec(ctx, `update rooms set status='lobby' where id=$1 and status='pending'`, roomID); err != nil {
		return err
	}
	return clearRoomBatch(ctx, tx, roomID)
}

func currentWinner(ctx context.Context, tx pgx.Tx, roomID string, version int64) (string, error) {
	var winner string
	err := tx.QueryRow(ctx, `select winner_restaurant_id from draws
		where room_id=$1 and version=$2`, roomID, version).Scan(&winner)
	return winner, err
}

func lockPendingRoom(ctx context.Context, tx pgx.Tx, roomID, uid string, version int64) (RoomRow, error) {
	room, err := scanRoom(tx.QueryRow(ctx, `select `+roomColumns+` from rooms where id=$1 for update`, roomID))
	if err != nil {
		return room, roomRowErr(err)
	}
	if room.HostID != uid {
		return room, ErrNotHost
	}
	if room.Status != statusPending || room.DrawVersion != version {
		return room, ErrConflict
	}
	return room, nil
}

func writePendingSnapshot(ctx context.Context, tx pgx.Tx, room RoomRow, result engine.EngineResult) (int64, string, error) {
	version := room.DrawVersion + 1
	if _, err := tx.Exec(ctx, `update rooms set draw_version=$2 where id=$1`, room.ID, version); err != nil {
		return 0, "", err
	}
	winner, _, err := insertDrawSnapshot(ctx, tx, room.ID, version, result)
	return version, winner, err
}

func pendingError(w http.ResponseWriter, err error) {
	writeError(w, err, "抽選結果已更新，請重新整理")
}

func commitExhaustedBatch(w http.ResponseWriter, ctx context.Context, tx pgx.Tx, roomID string) {
	if err := resetExhaustedBatch(ctx, tx, roomID); err != nil {
		pendingError(w, err)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		pendingError(w, err)
		return
	}
	jsonOK(w, map[string]any{"status": statusLobby, "exhausted": true})
}

func findKeptRestaurant(kept []engine.Candidate, id string) (places.Restaurant, bool) {
	for _, c := range kept {
		if c.Restaurant.ID == id {
			return c.Restaurant, true
		}
	}
	return places.Restaurant{}, false
}

func handleRedraw(w http.ResponseWriter, r *http.Request, pool *pgxpool.Pool, weather WeatherProvider) {
	req, ok := decodeDrawVersion(w, r)
	if !ok {
		return
	}
	roomID, ok := roomIDFromPath(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	tx, err := pool.Begin(ctx)
	if err != nil {
		pendingError(w, err)
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()
	room, err := lockPendingRoom(ctx, tx, roomID, UserID(r), req.Version)
	if err != nil {
		pendingError(w, err)
		return
	}
	winner, err := currentWinner(ctx, tx, room.ID, req.Version)
	if err != nil {
		pendingError(w, err)
		return
	}
	if _, err := tx.Exec(ctx, `update room_candidates set batch_excluded=true
		where room_id=$1 and restaurant_id=$2`, room.ID, winner); err != nil {
		pendingError(w, err)
		return
	}
	wx := loadWeatherCached(weather, room.CenterLat, room.CenterLng, roomEvalTime(room))
	result, _, err := rescoreRoom(ctx, tx, room, wx)
	if err != nil {
		serverError(w, err, "重算失敗，請稍後再試")
		return
	}
	if len(result.Kept) == 0 {
		commitExhaustedBatch(w, ctx, tx, room.ID)
		return
	}
	version, next, err := writePendingSnapshot(ctx, tx, room, result)
	if err != nil {
		pendingError(w, err)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		pendingError(w, err)
		return
	}
	jsonOK(w, map[string]any{"status": statusPending, "version": version, "winner_restaurant_id": next})
}

func isAlreadyConfirmedDraw(ctx context.Context, pool *pgxpool.Pool, roomID, uid string, version int64) bool {
	pre, err := LoadRoom(ctx, pool, roomID)
	return err == nil && pre.HostID == uid && pre.Status == statusDecided && pre.DrawVersion == version
}

func handleConfirmDraw(w http.ResponseWriter, r *http.Request, pool *pgxpool.Pool, weather WeatherProvider) {
	req, ok := decodeDrawVersion(w, r)
	if !ok {
		return
	}
	roomID, ok := roomIDFromPath(w, r)
	if !ok {
		return
	}
	ctx, uid := r.Context(), UserID(r)
	// Idempotent retry after a successful commit: same host and same final version is already done.
	if isAlreadyConfirmedDraw(ctx, pool, roomID, uid, req.Version) {
		jsonOK(w, map[string]any{"status": statusDecided, "version": req.Version})
		return
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		pendingError(w, err)
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()
	room, err := lockPendingRoom(ctx, tx, roomID, uid, req.Version)
	if err != nil {
		pendingError(w, err)
		return
	}
	winner, err := currentWinner(ctx, tx, room.ID, req.Version)
	if err != nil {
		pendingError(w, err)
		return
	}
	wx := loadWeatherCached(weather, room.CenterLat, room.CenterLng, roomEvalTime(room))
	result, members, err := rescoreRoom(ctx, tx, room, wx)
	if err != nil {
		serverError(w, err, "重算失敗，請稍後再試")
		return
	}
	if len(result.Kept) == 0 {
		commitExhaustedBatch(w, ctx, tx, room.ID)
		return
	}
	winnerRest, ok := findKeptRestaurant(result.Kept, winner)
	if !ok {
		if err := tx.Commit(ctx); err != nil {
			pendingError(w, err)
			return
		}
		jsonError(w, http.StatusConflict, "這家餐廳已失效，請排除並重轉")
		return
	}
	if err := TransitionRoom(ctx, tx, room.ID, statusPending, statusDecided); err != nil {
		pendingError(w, err)
		return
	}
	if err := RecordDecision(ctx, tx, room.ID, members, winnerRest); err != nil {
		serverError(w, err, "寫入同席紀錄失敗")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		pendingError(w, err)
		return
	}
	jsonOK(w, map[string]any{"status": statusDecided, "version": req.Version})
}
