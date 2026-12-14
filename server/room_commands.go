package main

import (
	"context"
	"errors"
	"net/http"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"server/internal/engine"
)

// 僅供能原文顯示給使用者的業務拒絕使用。
type roomRejected string

func (e roomRejected) Error() string { return string(e) }

// 舊 Web 的房主命令沒有 body。新 Web 一律送畫面上的 search_version，
// 在呼叫外部服務前比對一次，寫入時還要在房間鎖內再驗一次。
func validateHostRound(w http.ResponseWriter, r *http.Request, room RoomRow) bool {
	if r.ContentLength == 0 {
		return true
	}
	var req struct {
		Version *int64 `json:"version"`
	}
	if decodeJSONBody(w, r, maxSmallJSONBodyBytes, &req) != nil || req.Version == nil || *req.Version < 0 {
		jsonError(w, http.StatusBadRequest, "搜尋批次格式不正確")
		return false
	}
	if room.SearchVersion != *req.Version {
		jsonError(w, http.StatusConflict, "搜尋批次已更新")
		return false
	}
	return true
}

// 房主在交易外已驗過。UPDATE 鎖定同一輪同一階段並取得最新資料，
// 若等待期間換房主，連同後續業務失敗都由 BeginFunc 回滾。
func transitionHostRoom(ctx context.Context, pool *pgxpool.Pool, before RoomRow, from, to string,
	apply func(pgx.Tx, RoomRow) error) error {
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		query := `update rooms set status = $3 where id = $1 and status = $2 and search_version = $4 returning `
		if to == statusPending {
			query = `update rooms set status = $3, draw_version = draw_version + 1 where id = $1 and status = $2 and search_version = $4 returning `
		}
		room, err := scanRoom(tx.QueryRow(ctx, query+roomColumns, before.ID, from, to, before.SearchVersion))
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrConflict
		}
		if err != nil {
			return err
		}
		if room.HostID != before.HostID {
			return ErrNotHost
		}
		return apply(tx, room)
	})
}

func prepareVotingCandidates(ctx context.Context, tx pgx.Tx, room RoomRow, from string, weather WeatherProvider) error {
	if from == statusShortlisting {
		if err := freezeShortlist(ctx, tx, room.ID); err != nil {
			return err
		}
	}
	// 舊版候選可能沒有機率。初選定案後也需把未圈選者排除並重新正規化。
	redacted, err := hasRedactedCandidates(ctx, tx, room.ID)
	if err != nil || (!redacted && from != statusShortlisting) {
		return err
	}
	wx := loadWeatherCached(weather, room.CenterLat, room.CenterLng, roomEvalTime(room))
	result, _, err := rescoreRoom(ctx, tx, room, wx)
	if err != nil {
		return err
	}
	if from == statusShortlisting && len(result.Kept) == 0 {
		return roomRejected("入圍的店都已不在候選中（可能已打烊），請取消初選或修改條件")
	}
	return nil
}

type drawOutcome struct {
	Winner  string `json:"winner_restaurant_id"`
	Seed    string `json:"seed"`
	Version int64  `json:"version"`
}

func drawInRoom(ctx context.Context, pool *pgxpool.Pool, room RoomRow, wx *engine.Weather) (drawOutcome, error) {
	var draw drawOutcome
	err := transitionHostRoom(ctx, pool, room, statusVoting, statusPending, func(tx pgx.Tx, locked RoomRow) error {
		result, _, err := rescoreRoom(ctx, tx, locked, wx)
		if err != nil {
			return err
		}
		if len(result.Kept) == 0 {
			return roomRejected(drawDeadEndMessage(result.Excluded))
		}
		draw.Version = locked.DrawVersion
		draw.Winner, draw.Seed, err = insertDrawSnapshot(ctx, tx, locked.ID, draw.Version, result)
		return err
	})
	return draw, err
}
