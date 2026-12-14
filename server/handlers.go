package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"server/internal/engine"
	"server/internal/places"
	"server/internal/weights"
)

func buildRoutes(v *Verifier, pool *pgxpool.Pool, places places.PlacesProvider, weather WeatherProvider, rl *limiterStore) http.Handler {
	// single-flight 狀態綁在路由實例上，避免跨測試/跨實例透過 process 全域耦合
	var searchInFlight sync.Map
	mux := http.NewServeMux()
	// Supabase signs this hook before a user/session exists; do not put it behind JWT middleware.
	mux.Handle("POST /api/auth/before-user-created", newSignupHook(os.Getenv("SIGNUP_HOOK_SECRET"), net.DefaultResolver.LookupMX))
	// commit 是 Render 注入的 RENDER_GIT_COMMIT（本機為空字串）：deploy-pages.yml 的 deploy-api
	// 輪詢到它等於這次的 SHA，才放行前端部署
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		jsonOK(w, map[string]any{"ok": true, "commit": os.Getenv("RENDER_GIT_COMMIT")})
	})
	api := http.NewServeMux()
	api.HandleFunc("POST /api/auth/validate-upgrade-email", func(w http.ResponseWriter, r *http.Request) {
		handleValidateUpgradeEmail(w, r, postgresGuestAuthStore{pool: pool}, net.DefaultResolver.LookupMX)
	})
	api.HandleFunc("POST /api/rooms/{id}/search", func(w http.ResponseWriter, r *http.Request) {
		handleSearch(w, r, pool, places, weather, &searchInFlight)
	})
	api.HandleFunc("POST /api/rooms/{id}/start-voting", func(w http.ResponseWriter, r *http.Request) {
		handleStartVoting(w, r, pool, weather)
	})
	api.HandleFunc("POST /api/rooms/{id}/edit-conditions", func(w http.ResponseWriter, r *http.Request) {
		handleEditConditions(w, r, pool)
	})
	api.HandleFunc("POST /api/rooms/{id}/vote", func(w http.ResponseWriter, r *http.Request) {
		handleVote(w, r, pool, weather)
	})
	api.HandleFunc("POST /api/rooms/{id}/draw", func(w http.ResponseWriter, r *http.Request) {
		handleDraw(w, r, pool, weather)
	})
	api.HandleFunc("POST /api/rooms/{id}/confirm", func(w http.ResponseWriter, r *http.Request) {
		handleConfirmDraw(w, r, pool, weather)
	})
	api.HandleFunc("POST /api/rooms/{id}/redraw", func(w http.ResponseWriter, r *http.Request) {
		handleRedraw(w, r, pool, weather)
	})
	api.HandleFunc("POST /api/rooms/{id}/location-vote", func(w http.ResponseWriter, r *http.Request) {
		handleLocationVote(w, r, pool)
	})
	api.HandleFunc("POST /api/rooms/{id}/location", func(w http.ResponseWriter, r *http.Request) {
		handleChooseLocation(w, r, pool)
	})
	api.HandleFunc("POST /api/rooms/{id}/shortlist-vote", func(w http.ResponseWriter, r *http.Request) {
		handleShortlistVote(w, r, pool)
	})
	api.HandleFunc("POST /api/rooms/{id}/pick", func(w http.ResponseWriter, r *http.Request) {
		handlePick(w, r, pool)
	})
	api.HandleFunc("POST /api/rooms/{id}/cancel-shortlist", func(w http.ResponseWriter, r *http.Request) {
		handleCancelShortlist(w, r, pool)
	})
	api.HandleFunc("POST /api/leave", func(w http.ResponseWriter, r *http.Request) {
		handleLeave(w, r, pool, weather)
	})
	mux.Handle("/api/", v.Middleware(rateLimit(rl, api)))
	return cors(mux)
}

// loadWeather：天氣是加分資料，失敗不阻斷（比 Places 降級更輕：連橫幅都不用）
func loadWeather(ctx context.Context, wp WeatherProvider, lat, lng float64, at time.Time) *engine.Weather {
	w, err := wp.Current(ctx, lat, lng, at)
	if err != nil {
		if ctx.Err() != nil {
			return nil // 請求已結束（搜尋提早回錯會取消並行中的天氣）：不是天氣故障，也沒有要評分
		}
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		log.Printf("weather provider failed, scoring without weather: %v", err)
		return nil
	}
	return &w
}

// loadWeatherCached：vote 熱路徑版——只讀快取、永不發網路（eng review D6）。
// miss 就當無資料（中性）；快取由前一次 search/draw 的 blocking fetch 餵飽。
func loadWeatherCached(wp WeatherProvider, lat, lng float64, at time.Time) *engine.Weather {
	if w, ok := wp.CurrentCached(lat, lng, at); ok {
		return &w
	}
	return nil
}

func roomIDFromPath(w http.ResponseWriter, r *http.Request) (string, bool) {
	roomID := r.PathValue("id")
	var parsed pgtype.UUID
	if err := parsed.Scan(roomID); err != nil {
		jsonError(w, http.StatusNotFound, "找不到這場聚餐")
		return "", false
	}
	return roomID, true
}

func loadRoomFromRequest(w http.ResponseWriter, r *http.Request, pool *pgxpool.Pool) (RoomRow, bool) {
	roomID, ok := roomIDFromPath(w, r)
	if !ok {
		return RoomRow{}, false
	}
	room, err := LoadRoom(r.Context(), pool, roomID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			jsonError(w, http.StatusNotFound, "找不到這場聚餐")
		} else {
			serverError(w, err, "資料庫錯誤，請稍後再試")
		}
		return room, false
	}
	return room, true
}

// loadHostRoom 驗證房主身分並回房間；非房主回 403、找不到回 404、DB 故障回 500
func loadHostRoom(w http.ResponseWriter, r *http.Request, pool *pgxpool.Pool) (RoomRow, bool) {
	room, ok := loadRoomFromRequest(w, r, pool)
	if !ok {
		return room, false
	}
	if room.HostID != UserID(r) {
		jsonError(w, http.StatusForbidden, "只有發起人可以執行此操作")
		return room, false
	}
	return room, validateHostRound(w, r, room)
}

// ErrNotHost：host-gated 交易鎖內重驗失敗——呼叫者已非房主（退房繼任，ADR-0007）。
var ErrNotHost = errors.New("caller is no longer the room host")

// assertHostInTx：取得（或沿用）rooms row lock 後重驗 host_id；呼叫端後續 room transition
// 與 members lock 必須留在同一交易，保持 rooms → room_members 鎖序。
// loadHostRoom 的檢查在交易外，search 的 Places 呼叫是秒級窗口，
// 繼任（leaveOneRoom）可在其間 commit——比照 castVote 的成員重驗（ErrNotMember）。
func assertHostInTx(ctx context.Context, tx pgx.Tx, roomID, uid string) error {
	var hostID string
	if err := tx.QueryRow(ctx, `select host_id from rooms where id = $1 for update`, roomID).Scan(&hostID); err != nil {
		return roomRowErr(err)
	}
	if hostID != uid {
		return ErrNotHost
	}
	return nil
}

// ErrRoomNotFound：房間列本身已不存在（例如末位退房刪房）。只在讀取／鎖定房間列的地方
// 由 roomRowErr 轉出；draws 等其他列查無仍是 pgx.ErrNoRows，代表的是狀態已變，不是房間不見。
var ErrRoomNotFound = errors.New("room not found")

func roomRowErr(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrRoomNotFound
	}
	return err
}

// writeError：房間動作共用的錯誤對映。conflictMsg 是各端點自己的 409 文案（使用者看得到，彼此不同）。
// 只經 pendingError、shortlistError 這類薄 wrapper 呼叫：500 的 log 位置取 wrapper 的呼叫端（Output 深度 3）。
func writeError(w http.ResponseWriter, err error, conflictMsg string) {
	var rejected roomRejected
	switch {
	case errors.As(err, &rejected):
		jsonError(w, http.StatusConflict, string(rejected))
	case errors.Is(err, ErrRoomNotFound):
		jsonError(w, http.StatusNotFound, "找不到這場聚餐")
	case errors.Is(err, ErrNotHost):
		jsonError(w, http.StatusForbidden, "只有發起人可以執行此操作")
	case errors.Is(err, ErrNotMember):
		jsonError(w, http.StatusForbidden, "你不是這場聚餐的成員")
	case errors.Is(err, ErrConflict), errors.Is(err, pgx.ErrNoRows):
		jsonError(w, http.StatusConflict, conflictMsg)
	default:
		_ = serverErrorLog.Output(3, fmt.Sprint(err))
		jsonError(w, http.StatusInternalServerError, "資料庫錯誤，請稍後再試")
	}
}

// roomError：沒有自己 wrapper 的房間交易步驟用這個，conflictMsg 照該步驟原本的 409 文案傳入。
func roomError(w http.ResponseWriter, err error, conflictMsg string) {
	writeError(w, err, conflictMsg)
}

// 交易前只需確認成員與搜尋批次。castVote 在鎖內再次確認成員資格。
func votePreflight(w http.ResponseWriter, r *http.Request, pool *pgxpool.Pool) (string, int64, bool) {
	roomID, ok := roomIDFromPath(w, r)
	if !ok {
		return "", 0, false
	}
	var member bool
	var version int64
	err := pool.QueryRow(r.Context(), `select search_version,
		exists(select 1 from room_members where room_id=$1 and user_id=$2)
		from rooms where id=$1`, roomID, UserID(r)).Scan(&version, &member)
	if err != nil {
		roomError(w, roomRowErr(err), "聚餐狀態已變更")
		return "", 0, false
	}
	if !member {
		jsonError(w, http.StatusForbidden, "你不是這場聚餐的成員")
		return "", 0, false
	}
	return roomID, version, true
}

func startVotingFromStatus(current string) string {
	if current == statusShortlisting {
		return statusShortlisting
	}
	return statusCandidates
}

func hasRedactedCandidates(ctx context.Context, tx pgx.Tx, roomID string) (bool, error) {
	var redacted bool
	err := tx.QueryRow(ctx, `select exists (select 1 from room_candidates
		where room_id=$1 and status='kept' and probability is null)`, roomID).Scan(&redacted)
	return redacted, err
}

func handleStartVoting(w http.ResponseWriter, r *http.Request, pool *pgxpool.Pool, weather WeatherProvider) {
	room, ok := loadHostRoom(w, r, pool)
	if !ok {
		return
	}
	ctx := r.Context()
	from := startVotingFromStatus(room.Status)
	err := transitionHostRoom(ctx, pool, room, from, statusVoting, func(tx pgx.Tx, locked RoomRow) error {
		return prepareVotingCandidates(ctx, tx, locked, from, weather)
	})
	if err != nil {
		roomError(w, err, "聚餐狀態已變更")
		return
	}
	jsonOK(w, map[string]string{"status": statusVoting})
}

func handleEditConditions(w http.ResponseWriter, r *http.Request, pool *pgxpool.Pool) {
	room, ok := loadHostRoom(w, r, pool)
	if !ok {
		return
	}
	ctx := r.Context()
	// 回準備時 advance_room_search_version 另會清空初選和改地點意願。
	err := transitionHostRoom(ctx, pool, room, startVotingFromStatus(room.Status), statusLobby, func(tx pgx.Tx, locked RoomRow) error {
		return clearRoomBatch(ctx, tx, locked.ID)
	})
	if err != nil {
		roomError(w, err, "聚餐狀態已變更")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func decodeVoteCommand(w http.ResponseWriter, r *http.Request) (VoteCommand, bool) {
	var req VoteCommand
	if decodeJSONBody(w, r, maxSmallJSONBodyBytes, &req) != nil ||
		(req.Kind != "up" && req.Kind != "veto") ||
		(req.Op != "cast" && req.Op != "retract") ||
		(req.Compact && req.Version == nil) || (req.Version != nil && *req.Version < 0) {
		jsonError(w, http.StatusBadRequest, "投票內容格式不正確")
		return req, false
	}
	var restaurantID pgtype.UUID
	if err := restaurantID.Scan(req.RestaurantID); err != nil {
		jsonError(w, http.StatusUnprocessableEntity, "餐廳 ID 格式不正確")
		return req, false
	}
	return req, true
}

func writeVoteError(w http.ResponseWriter, err error) {
	switch {
	// 僅在 votePreflight 檢查後、投票交易取鎖前被退房的競態窗內可達；覆蓋率看不到，勿誤刪
	case errors.Is(err, ErrNotMember):
		jsonError(w, http.StatusForbidden, "你不是這場聚餐的成員")
	case errors.Is(err, ErrNotCandidate):
		jsonError(w, http.StatusUnprocessableEntity, "這家餐廳不在這場聚餐的候選名單中")
	case errors.Is(err, ErrVetoQuotaExceeded):
		jsonError(w, http.StatusConflict,
			fmt.Sprintf("否決額度已用完（每人在同一場聚餐最多 %d 個）", weights.VetoQuota))
	default:
		serverError(w, err, "資料庫錯誤，請稍後再試")
	}
}

// handleVote：spec §3（Task 0 修訂）— 投票/否決/收回的唯一入口（D15 領域命令）。
//
//	POST /vote {restaurant_id, kind: up|veto, op: cast|retract, version, compact?}
//	     │ 單一交易
//	     ▼
//	SELECT … FOR UPDATE ─ 條件鎖：驗階段 + room row lock
//	     │                           （序列化同房投票；draw 後回 409 — D2 防線）
//	     ├─ castVote：成員與候選驗證+限額+冪等（vote.go）
//	     └─ inline rescore（同交易讀取）→ updateScores → commit
func handleVote(w http.ResponseWriter, r *http.Request, pool *pgxpool.Pool, weather WeatherProvider) {
	ctx := r.Context()
	roomID, expectedSearchVersion, ok := votePreflight(w, r, pool)
	if !ok {
		return
	}

	req, ok := decodeVoteCommand(w, r)
	if !ok {
		return
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		serverError(w, err, "資料庫錯誤，請稍後再試")
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// 只鎖房間。新增票、刪票 trigger 與重算差異各自發出 Realtime 通知。
	room, err := scanRoom(tx.QueryRow(ctx,
		`select `+roomColumns+` from rooms where id=$1 and status=$2 for update`, roomID, statusVoting))
	if err != nil {
		roomError(w, err, "聚餐不在投票階段")
		return
	}
	if room.SearchVersion != expectedSearchVersion || (req.Version != nil && *req.Version != room.SearchVersion) {
		jsonError(w, http.StatusConflict, "搜尋批次已更新")
		return
	}
	wx := loadWeatherCached(weather, room.CenterLat, room.CenterLng, roomEvalTime(room))
	vetoesRemaining, err := castVote(ctx, tx, room.ID, UserID(r), req)
	if err != nil {
		writeVoteError(w, err)
		return
	}
	// inline rescore（ADR-0003）：載入順序、baseline 與落盤細節見 rescoreRoom
	result, _, err := rescoreRoom(ctx, tx, room, wx)
	if err != nil {
		serverError(w, err, "重算失敗，請稍後再試")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		serverError(w, err, "資料庫錯誤，請稍後再試")
		return
	}
	if req.Compact {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	resp := resultJSON(result)
	resp["vetoes_remaining"] = vetoesRemaining
	jsonOK(w, resp)
}

type keptJSON struct {
	RestaurantID string              `json:"restaurant_id"`
	Name         string              `json:"name"`
	Probability  float64             `json:"probability"`
	Trace        []engine.TraceEntry `json:"trace"`
}

type excludedJSON struct {
	Name   string   `json:"name"`
	Reason string   `json:"reason"`
	Kinds  []string `json:"kinds"`
}

// nonNilKinds 保證編碼端拿到 non-nil slice：DB 欄位 not null、JSON 出 [] 而非 null
func nonNilKinds(kinds []string) []string {
	if kinds == nil {
		return []string{}
	}
	return kinds
}

func resultJSON(result engine.EngineResult) map[string]any {
	kept := []keptJSON{}
	for _, c := range result.Kept {
		kept = append(kept, keptJSON{c.Restaurant.ID, c.Name, c.Probability, c.Trace})
	}
	ex := []excludedJSON{}
	for _, e := range result.Excluded {
		ex = append(ex, excludedJSON{e.Name, e.Reason, nonNilKinds(e.Kinds)})
	}
	return map[string]any{"kept": kept, "excluded": ex}
}

func restaurantIDs(rs []places.Restaurant) []string {
	ids := make([]string, len(rs))
	for i, r := range rs {
		ids[i] = r.ID
	}
	return ids
}

func drawDeadEndMessage(excluded []engine.Excluded) string {
	for _, e := range excluded {
		if engine.HasKind(e.Kinds, "veto") {
			return "候選已全數被否決，請成員收回否決後再抽選"
		}
	}
	return "候選已全數失效（可能都打烊了），請發起新的聚餐重新搜尋"
}

func handleDraw(w http.ResponseWriter, r *http.Request, pool *pgxpool.Pool, weather WeatherProvider) {
	room, ok := loadHostRoom(w, r, pool)
	if !ok {
		return
	}
	if room.Status != statusVoting {
		jsonError(w, http.StatusConflict, "聚餐狀態不允許抽選")
		return
	}
	ctx := r.Context()
	wx := loadWeather(ctx, weather, room.CenterLat, room.CenterLng, roomEvalTime(room))
	draw, err := drawInRoom(ctx, pool, room, wx)
	if err != nil {
		roomError(w, err, "聚餐狀態已變更")
		return
	}
	jsonOK(w, draw)
}
