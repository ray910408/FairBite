package main

import (
	"context"
	"errors"
	"math"
	"net/http"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Caller owns the room lock, shared with restaurant voting, drawing and leaving.
func passLocationMajority(ctx context.Context, tx pgx.Tx, roomID string) (bool, error) {
	var passed bool
	err := tx.QueryRow(ctx, `with counts as (
		select count(*) members, count(v.user_id) yes
		from room_members m left join location_change_votes v
		on v.room_id=m.room_id and v.user_id=m.user_id where m.room_id=$1
	), changed as (
		update rooms set status='relocating' from counts
		where rooms.id=$1 and rooms.status='voting' and counts.yes > counts.members/2
		returning rooms.id
	) select exists(select 1 from changed)`, roomID).Scan(&passed)
	return passed, err
}

// locationError：改地點兩個端點的錯誤對映（薄 wrapper，log 深度見 writeError）。
// 409 是房間版本或階段變了，不是抽選結果，所以不走 pendingError。
func locationError(w http.ResponseWriter, err error) {
	writeError(w, err, "聚餐狀態已更新，請重新整理")
}

func validCoordinates(lat, lng float64) bool {
	if math.IsNaN(lat) || math.IsNaN(lng) || math.IsInf(lat, 0) || math.IsInf(lng, 0) {
		return false
	}
	return lat >= -90 && lat <= 90 && lng >= -180 && lng <= 180
}

func handleLocationVote(w http.ResponseWriter, r *http.Request, pool *pgxpool.Pool) {
	var req struct {
		Want    *bool  `json:"want"`
		Version *int64 `json:"version"`
	}
	if decodeJSONBody(w, r, maxSmallJSONBodyBytes, &req) != nil || req.Want == nil || req.Version == nil || *req.Version < 0 {
		jsonError(w, http.StatusBadRequest, "改地點意願格式不正確")
		return
	}
	roomID, ok := roomIDFromPath(w, r)
	if !ok {
		return
	}
	ctx, uid := r.Context(), UserID(r)
	var status string
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		var err error
		if status, err = lockRoomForMember(ctx, tx, roomID, uid, *req.Version); err != nil {
			return err
		}
		if status != statusVoting {
			return ErrConflict
		}
		if *req.Want {
			_, err = tx.Exec(ctx, `insert into location_change_votes(room_id,user_id) values($1,$2) on conflict do nothing`, roomID, uid)
		} else {
			_, err = tx.Exec(ctx, `delete from location_change_votes where room_id=$1 and user_id=$2`, roomID, uid)
		}
		if err != nil {
			return err
		}
		passed, err := passLocationMajority(ctx, tx, roomID)
		if passed {
			status = statusRelocating
		}
		return err
	})
	if err != nil {
		locationError(w, err)
		return
	}
	jsonOK(w, map[string]any{"status": status})
}

type chooseLocationRequest struct {
	lat     float64
	lng     float64
	version int64
}

func decodeChooseLocationRequest(w http.ResponseWriter, r *http.Request) (chooseLocationRequest, bool) {
	var req struct {
		Lat     *float64 `json:"lat"`
		Lng     *float64 `json:"lng"`
		Version *int64   `json:"version"`
	}
	if decodeJSONBody(w, r, maxSmallJSONBodyBytes, &req) != nil ||
		req.Lat == nil || req.Lng == nil || req.Version == nil ||
		*req.Version < 0 || !validCoordinates(*req.Lat, *req.Lng) {
		jsonError(w, http.StatusBadRequest, "出發點格式不正確")
		return chooseLocationRequest{}, false
	}
	return chooseLocationRequest{lat: *req.Lat, lng: *req.Lng, version: *req.Version}, true
}

func handleChooseLocation(w http.ResponseWriter, r *http.Request, pool *pgxpool.Pool) {
	req, ok := decodeChooseLocationRequest(w, r)
	if !ok {
		return
	}
	roomID, ok := roomIDFromPath(w, r)
	if !ok {
		return
	}
	ctx, uid := r.Context(), UserID(r)
	var nextVersion int64
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		var host, status string
		var version int64
		var hasLocation bool
		if err := tx.QueryRow(ctx, `select host_id,status,search_version,has_location from rooms where id=$1 for update`, roomID).
			Scan(&host, &status, &version, &hasLocation); err != nil {
			return roomRowErr(err)
		}
		if host != uid {
			return ErrNotHost
		}
		if (status != statusLobby && status != statusRelocating) || version != req.version {
			return ErrConflict
		}
		if _, err := tx.Exec(ctx, `update rooms set center_lat=$2,center_lng=$3,status='lobby',search_version=search_version+1 where id=$1`,
			roomID, req.lat, req.lng); err != nil {
			return err
		}
		nextVersion = version + 1
		// 發起時沒帶出發點（20261105000100）：第一次選點只是補上地點，不清成員準備。
		if status != statusLobby || hasLocation {
			return clearRoomBatch(ctx, tx, roomID)
		}
		return nil
	})
	if err != nil {
		locationError(w, err)
		return
	}
	jsonOK(w, map[string]any{"status": statusLobby, "version": nextVersion})
}

var ErrSearchChanged = errors.New("search location or round changed during search")

func checkSearchSnapshot(ctx context.Context, q querier, roomID string, version int64, lat, lng float64) error {
	var currentVersion int64
	var currentLat, currentLng float64
	if err := q.QueryRow(ctx, `select search_version, center_lat, center_lng from rooms where id=$1`, roomID).
		Scan(&currentVersion, &currentLat, &currentLng); err != nil {
		return roomRowErr(err)
	}
	if currentVersion != version || currentLat != lat || currentLng != lng {
		return ErrSearchChanged
	}
	return nil
}
