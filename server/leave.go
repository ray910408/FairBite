package main

// 退房（Leave，ADR-0007）：回首頁即離席。刪票屬 vote 集中寫入路徑（ADR-0003）、
// host_id 屬 rooms 敏感欄位（0001 系統連線限定），因此走 Go service role，
// 不開 SQL definer 旁路。

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// handleLeave：POST /api/leave — 退掉呼叫者的所有 membership（正常一間；
// 關分頁殘留的舊房下次進首頁一併自癒）。冪等：無 membership 回 200。
func handleLeave(w http.ResponseWriter, r *http.Request, pool *pgxpool.Pool, weather WeatherProvider) {
	ctx := r.Context()
	uid := UserID(r)
	rows, err := pool.Query(ctx, `select room_id from room_members where user_id = $1`, uid)
	if err != nil {
		serverError(w, err, "資料庫錯誤，請稍後再試")
		return
	}
	roomIDs, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		serverError(w, err, "資料庫錯誤，請稍後再試")
		return
	}
	for _, roomID := range roomIDs {
		if err := leaveOneRoom(ctx, pool, weather, roomID, uid); err != nil {
			serverError(w, fmt.Errorf("leave room %s: %w", roomID, err), "退出聚餐失敗，請稍後再試")
			return
		}
	}
	jsonOK(w, map[string]bool{"ok": true})
}

func statusNeedsLeaveRescore(status string) bool {
	return status == statusCandidates || status == statusShortlisting ||
		status == statusVoting || status == statusPending
}

func reconcileRoomAfterLeave(ctx context.Context, tx pgx.Tx, weather WeatherProvider, room RoomRow) error {
	if room.Status == statusVoting {
		if _, err := passLocationMajority(ctx, tx, room.ID); err != nil {
			return err
		}
	}
	if statusNeedsLeaveRescore(room.Status) {
		wx := loadWeatherCached(weather, room.CenterLat, room.CenterLng, roomEvalTime(room))
		if _, _, err := rescoreRoom(ctx, tx, room, wx); err != nil {
			return err
		}
	}
	// 重算之後才判：kept 數要用新分割，退房可讓剩下的初選表決湊成嚴格過半（比照改地點）
	if room.Status == statusCandidates {
		if _, err := passShortlistMajority(ctx, tx, room.ID); err != nil {
			return err
		}
	}
	return nil
}

// leaveOneRoom：單房退出交易（ADR-0007）。
func leaveOneRoom(ctx context.Context, pool *pgxpool.Pool, weather WeatherProvider, roomID, uid string) error {
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		room, err := scanRoom(tx.QueryRow(ctx, `select `+roomColumns+` from rooms where id = $1 for update`, roomID))
		if errors.Is(err, pgx.ErrNoRows) {
			return nil // 並發退房已刪房：冪等
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx,
			`delete from votes where room_id = $1 and user_id = $2`, roomID, uid); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx,
			`delete from room_members where room_id = $1 and user_id = $2`, roomID, uid)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return nil // 並發已退：冪等
		}
		var successor string
		// 註冊成員優先繼任：訪客房主不能動用付費搜尋（migration 20261022000100）
		err = tx.QueryRow(ctx, `
			select user_id from room_members where room_id = $1
			order by not public.is_registered_account(user_id), joined_at, user_id limit 1`, roomID).Scan(&successor)
		if errors.Is(err, pgx.ErrNoRows) {
			_, err = tx.Exec(ctx, `delete from rooms where id = $1`, roomID)
			return err
		}
		if err != nil {
			return err
		}
		if room.HostID == uid {
			if _, err := tx.Exec(ctx,
				`update rooms set host_id = $2 where id = $1`, roomID, successor); err != nil {
				return err
			}
		}
		return reconcileRoomAfterLeave(ctx, tx, weather, room)
	})
}
