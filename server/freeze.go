package main

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/jackc/pgx/v5"

	"server/internal/engine"
	"server/internal/places"
)

// ErrMembersChanged：tx 內重讀發現成員條件已放寬（fetch envelope under-fetch），host 需重搜。
var ErrMembersChanged = errors.New("member conditions changed during search")

// ErrNotReady：非房主在 search preflight 後取消 ready；deferred rollback 留在 lobby。
var ErrNotReady = errors.New("guest not ready")

// 成員條件凍結（search 交易半場）——條件凍結不變式的 Go 半場唯一所在。
// SQL 半場（勿在別處重複解釋）：0001 members_update RLS 僅限 lobby + guard_room_columns
// 凍結 room 欄位、0003 擴充 guard 至 exploration、0005 is_room_lobby_locked 與
// rooms→members 的鎖序、0006 join_room 對 rooms 的 for update。
// 本函式在同一交易內：轉場 lobby→candidates（取得 room row lock、凍結生效）→
// 鎖序一致地重讀 exploration/meal_time/cuisine_filter 與成員（LoadMembersForUpdate 的 order by user_id 即鎖序 pin）→
// 對照 call-time fetchedRadius 收斂半徑：放大代表 fetch envelope under-fetch，回
// ErrMembersChanged 讓 host 重搜（deferred rollback 留在 lobby）；縮小則就地重濾 found。
// 成功時就地更新 room.Exploration、room.MealTime、room.CuisineFilter 與 room.AccessibilityMode 並回傳權威成員與存活的 found。
func freezeAndLoadMembers(ctx context.Context, tx pgx.Tx, room *RoomRow, fetchedRadius int, fetchedCuisines []string, found []places.Restaurant) ([]engine.Member, []places.Restaurant, error) {
	// handleSearch 已由 assertHostInTx 取得 rooms row lock；TransitionRoom 沿用同一鎖，
	// 再由 LoadMembersForUpdate 依 user_id 取得 member locks（rooms → members）。
	if err := checkSearchSnapshot(ctx, tx, room.ID, room.SearchVersion, room.CenterLat, room.CenterLng); err != nil {
		return nil, nil, err
	}
	if err := TransitionRoom(ctx, tx, room.ID, statusLobby, statusCandidates); err != nil {
		// ErrConflict 原樣透傳，呼叫端據以回 409。
		return nil, nil, err
	}
	// host_id 可能在 provider call 期間因房主離席而繼任；連同 lobby 可變設定一起鎖定後重讀。
	if err := tx.QueryRow(ctx,
		`select host_id, exploration, meal_time, cuisine_filter, accessibility_mode from rooms where id = $1`,
		room.ID).Scan(&room.HostID, &room.Exploration, &room.MealTime, &room.CuisineFilter, &room.AccessibilityMode); err != nil {
		return nil, nil, fmt.Errorf("凍結重讀 host_id/exploration/meal_time/cuisine_filter/accessibility_mode: %w", err)
	}
	members, err := LoadMembersForUpdate(ctx, tx, room.ID)
	if err != nil {
		return nil, nil, fmt.Errorf("凍結重讀成員: %w", err)
	}
	if len(members) == 0 {
		return nil, nil, fmt.Errorf("凍結重讀成員: 房間無成員")
	}
	if !engine.AllGuestsReady(members, room.HostID) {
		return nil, nil, ErrNotReady
	}
	if isSearchTermsUnderFetched(members, fetchedCuisines, room.CuisineFilter) {
		return nil, nil, ErrMembersChanged
	}
	filtered, err := reconcileSearchRadius(room, members, fetchedRadius, found)
	if err != nil {
		return nil, nil, err
	}
	return members, filtered, nil
}

// isSearchTermsUnderFetched：檢索詞聯集在檢索後、凍結前被改動＝定向檢索 under-fetch。
// 菜系部分只在硬過濾開啟時阻斷；嚴格禁忌（DietaryRequires）不受過濾開關限制，且只看新增方向。
func isSearchTermsUnderFetched(members []engine.Member, fetchedCuisines []string, cuisineFilter bool) bool {
	reloadedTerms := engine.CuisineUnion(members)
	if slices.Equal(reloadedTerms, fetchedCuisines) {
		return false
	}
	return cuisineFilter || engine.StrictDietaryUnderFetched(reloadedTerms, fetchedCuisines)
}

// reconcileSearchRadius：全員平均距離放大代表 fetch envelope under-fetch（回 ErrMembersChanged）；
// 縮小則就地重濾 found，相等則直接沿用。
func reconcileSearchRadius(room *RoomRow, members []engine.Member, fetchedRadius int, found []places.Restaurant) ([]places.Restaurant, error) {
	reloadedRadius := averageMemberRadius(members)
	if reloadedRadius > fetchedRadius {
		return nil, ErrMembersChanged
	}
	if reloadedRadius == fetchedRadius {
		return found, nil
	}
	within := found[:0]
	for _, restaurant := range found {
		if places.Haversine(room.CenterLat, room.CenterLng, restaurant.Lat, restaurant.Lng) <= float64(reloadedRadius) {
			within = append(within, restaurant)
		}
	}
	return within, nil
}
