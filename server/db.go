package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"server/internal/engine"
	"server/internal/places"
	"server/internal/weights"
)

var ErrConflict = errors.New("status conflict")

// D2/D15：讀取函式吃 querier（*pgxpool.Pool 與 pgx.Tx 皆滿足），
// vote 交易才能在 room row lock 之後於 tx 內讀，杜絕 stale 讀寫競態
// 寫入函式（TransitionRoom/ReplaceCandidates/RecordExposure/RecordDecision/UpsertRestaurants）刻意吃 pgx.Tx——型別即「必須與呼叫端其他寫入同交易」的不變式，勿放寬成 querier。
type querier interface {
	Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

type RoomRow struct {
	ID                string
	HostID            string
	Status            string
	CenterLat         float64
	CenterLng         float64
	HasLocation       bool // false = 發起時沒帶出發點、房主還沒選（center_* 讀成 0）
	Exploration       string
	MealTime          *time.Time // NULL = 馬上出發（spec §4）
	CuisineFilter     bool
	AccessibilityMode bool
	DrawVersion       int64
	SearchVersion     int64
}

// roomColumns 與 scanRoom 成對：每個讀出整列 RoomRow 的查詢都用這份欄位清單，
// RoomRow 加欄位時只改這兩處，不會有哪個查詢漏改而默默讀到零值。
const roomColumns = `id, host_id, status, coalesce(center_lat, 0), coalesce(center_lng, 0), has_location, exploration, meal_time, cuisine_filter, accessibility_mode, draw_version, search_version`

func scanRoom(row pgx.Row) (RoomRow, error) {
	var r RoomRow
	err := row.Scan(&r.ID, &r.HostID, &r.Status, &r.CenterLat, &r.CenterLng, &r.HasLocation, &r.Exploration, &r.MealTime, &r.CuisineFilter, &r.AccessibilityMode, &r.DrawVersion, &r.SearchVersion)
	return r, err
}

func LoadRoom(ctx context.Context, q querier, roomID string) (RoomRow, error) {
	return scanRoom(q.QueryRow(ctx, `select `+roomColumns+` from rooms where id = $1`, roomID))
}

// user_id 排序是鎖順序 pin：room_members FOR UPDATE 與後續 exposure_stats upsert 都沿用。
const loadMembersSQL = `select rm.user_id, coalesce(nullif(p.display_name, ''), '成員'), rm.budget_max,
       rm.cuisines, rm.dietary, rm.max_distance_m, rm.transport, rm.rating_pref, rm.ready
from room_members rm join profiles p on p.id = rm.user_id
where rm.room_id = $1
order by rm.user_id`

func LoadMembers(ctx context.Context, q querier, roomID string) ([]engine.Member, error) {
	return loadMembers(ctx, q, roomID, loadMembersSQL)
}

func LoadMembersForUpdate(ctx context.Context, q querier, roomID string) ([]engine.Member, error) {
	// TransitionRoom 已先鎖 rooms；再依 user_id 固定順序鎖 room_members，
	// 保證凍結快照與並發條件更新的原子性。
	return loadMembers(ctx, q, roomID, loadMembersSQL+"\nfor update of rm")
}

func loadMembers(ctx context.Context, q querier, roomID, query string) ([]engine.Member, error) {
	rows, err := q.Query(ctx, query, roomID)
	if err != nil {
		return nil, err
	}
	return scanMembers(rows)
}

func scanMembers(rows pgx.Rows) ([]engine.Member, error) {
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (engine.Member, error) {
		var m engine.Member
		var cuisines, dietary []byte
		if err := row.Scan(&m.UserID, &m.DisplayName, &m.BudgetMax, &cuisines, &dietary,
			&m.MaxDistanceM, &m.Transport, &m.RatingPref, &m.Ready); err != nil {
			return m, err
		}
		// 信任邊界：JSON shape 異常是錯誤，不靜默當空值
		if err := json.Unmarshal(cuisines, &m.Cuisines); err != nil {
			return m, fmt.Errorf("member %s cuisines: %w", m.UserID, err)
		}
		if err := json.Unmarshal(dietary, &m.Dietary); err != nil {
			return m, fmt.Errorf("member %s dietary: %w", m.UserID, err)
		}
		return m, nil
	})
}

func memberIDs(ms []engine.Member) []string {
	ids := make([]string, len(ms))
	for i, m := range ms {
		ids[i] = m.UserID
	}
	return ids
}

func LoadVotes(ctx context.Context, q querier, roomID string) (map[string]engine.VoteInfo, error) {
	rows, err := q.Query(ctx, loadVotesSQL, roomID)
	if err != nil {
		return nil, err
	}
	return scanVotes(rows)
}

const loadVotesSQL = `select v.restaurant_id, v.kind, coalesce(nullif(p.display_name, ''), '成員')
		 from votes v join profiles p on p.id = v.user_id
		 where v.room_id = $1
		 order by v.created_at`

func scanVotes(rows pgx.Rows) (map[string]engine.VoteInfo, error) {
	out := map[string]engine.VoteInfo{}
	var rid, kind, name string
	_, err := pgx.ForEachRow(rows, []any{&rid, &kind, &name}, func() error {
		v := out[rid]
		if kind == "up" {
			v.Ups++
		} else {
			v.Vetoers = append(v.Vetoers, name)
		}
		out[rid] = v
		return nil
	})
	return out, err
}

// LoadRecency：每位成員對每家餐廳取「最近一次同席」，分 14 天內 / 15–30 天兩桶（spec §5 近期去過）
func LoadRecency(ctx context.Context, q querier, memberIDs, restaurantIDs []string) (map[string]engine.RecencyCount, error) {
	rows, err := q.Query(ctx, loadRecencySQL, memberIDs, restaurantIDs)
	if err != nil {
		return nil, err
	}
	return scanRecency(rows)
}

const loadRecencySQL = `
		select restaurant_id,
		       count(*) filter (where last_at > now() - interval '14 days'),
		       count(*) filter (where last_at <= now() - interval '14 days')
		from (
			select restaurant_id, user_id, max(decided_at) as last_at
			from dining_history
			where user_id = any($1::uuid[]) and restaurant_id = any($2::uuid[])
			  and decided_at > now() - interval '30 days'
			group by 1, 2
		) t group by 1`

func scanRecency(rows pgx.Rows) (map[string]engine.RecencyCount, error) {
	out := map[string]engine.RecencyCount{}
	var rid string
	var c engine.RecencyCount
	_, err := pgx.ForEachRow(rows, []any{&rid, &c.Fresh, &c.Fading}, func() error {
		out[rid] = c
		return nil
	})
	return out, err
}

// LoadExposure：房內成員對每家餐廳的曝光聚合（P3 spec §5 曝光/新店因素）。
// handleSearch 必須在 RecordExposure 之前呼叫，否則本次搜尋的 +1
// 會讓「全員 recommended_count = 0」的新店判定永遠不成立。
func LoadExposure(ctx context.Context, q querier, memberIDs, restaurantIDs []string) (map[string]engine.ExposureCount, error) {
	rows, err := q.Query(ctx, loadExposureSQL, memberIDs, restaurantIDs)
	if err != nil {
		return nil, err
	}
	return scanExposure(rows)
}

const loadExposureSQL = `
		select restaurant_id, sum(recommended_count)::int, sum(chosen_count)::int
		from exposure_stats
		where user_id = any($1::uuid[]) and restaurant_id = any($2::uuid[])
		group by 1`

func scanExposure(rows pgx.Rows) (map[string]engine.ExposureCount, error) {
	out := map[string]engine.ExposureCount{}
	var rid string
	var c engine.ExposureCount
	_, err := pgx.ForEachRow(rows, []any{&rid, &c.Recommended, &c.Chosen}, func() error {
		out[rid] = c
		return nil
	})
	return out, err
}

// RecordExposure：搜尋成功時為「每位成員 × 每家 kept」+1（P3 曝光平衡的資料來源）
func RecordExposure(ctx context.Context, tx pgx.Tx, memberIDs, keptRestaurantIDs []string) error {
	_, err := tx.Exec(ctx, `
		insert into exposure_stats (user_id, restaurant_id, recommended_count)
		select u, r, 1 from unnest($1::uuid[]) u cross join unnest($2::uuid[]) r
		on conflict (user_id, restaurant_id) do update
		  set recommended_count = exposure_stats.recommended_count + 1`,
		memberIDs, keptRestaurantIDs)
	return err
}

// prefHit：中選餐廳對單一成員的偏好命中分（spec §5 滿足度樣本的估計值）。
// 沒設偏好 = 無訊號 → ok=false 不寫樣本（D22/OV#9：0.5 假中性會稀釋所有人的 EMA、
// 讓 FairnessMinGap 在預設狀態永不觸發——無訊號不得混充中性訊號；
// 這些成員的真訊號來源是餐後評分 rating）。
// 命中定義沿用 MemberLikes（engine.go）——與偏好因素同源（eng review D11）。
func prefHit(m engine.Member, r places.Restaurant) (float64, bool) {
	if len(m.Cuisines) == 0 {
		return 0, false
	}
	if engine.MemberLikes(m, r) {
		return 1, true
	}
	return 0, true
}

// RecordDecision：房間 decided 時為每位成員寫一筆同席紀錄（ADR-0002）並更新 winner 曝光統計。
// P3 起同時記下 pref_hit —— 滿足度樣本在成員跳過餐後評分時的後備值；空偏好寫 null。
func RecordDecision(ctx context.Context, tx pgx.Tx, roomID string, members []engine.Member, winner places.Restaurant) error {
	ids := memberIDs(members)
	hits := make([]*float64, len(members)) // nil = 無樣本（D22）；pgx 編碼為 float8[] 的 NULL
	for i, m := range members {
		if v, ok := prefHit(m, winner); ok {
			hit := v
			hits[i] = &hit
		}
	}
	if _, err := tx.Exec(ctx, `
		insert into dining_history (user_id, restaurant_id, room_id, pref_hit)
		select u, $2, $1, h from unnest($3::uuid[], $4::float8[]) as t(u, h)
		on conflict (room_id, user_id) do nothing`,
		roomID, winner.ID, ids, hits); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `
		insert into exposure_stats (user_id, restaurant_id, chosen_count, last_chosen_at)
		select u, $1, 1, now() from unnest($2::uuid[]) u
		on conflict (user_id, restaurant_id) do update
		  set chosen_count = exposure_stats.chosen_count + 1, last_chosen_at = now()`,
		winner.ID, ids)
	return err
}

// LoadSatisfaction：每位成員取最近 EMASampleWindow 筆樣本（rating 優先、否則 pref_hit），
// 由舊到新折入 EMA。兩者皆缺的歷史列（0009 之前的資料）跳過。
func LoadSatisfaction(ctx context.Context, q querier, memberIDs []string) (map[string]float64, error) {
	// decided_at 可能同值；LATERAL 選樣本與 EMA 折入皆以 id 作穩定 tie-break。
	rows, err := q.Query(ctx, loadSatisfactionSQL, memberIDs, weights.EMASampleWindow)
	if err != nil {
		return nil, err
	}
	return scanSatisfaction(rows)
}

// 0022 的 (user_id, decided_at DESC) 讓每位成員取滿樣本即可停下。
// DISTINCT 與原先 ANY 一樣避免重複使用者，最後由舊至新折入 EMA。
const loadSatisfactionSQL = `
		select u.user_id, sample::float8
		from (select distinct unnest($1::uuid[]) as user_id) u
		cross join lateral (
		  select id, decided_at, coalesce((rating - 1) / 4.0, pref_hit) as sample
		  from dining_history h
		  where h.user_id = u.user_id and (rating is not null or pref_hit is not null)
		  order by decided_at desc, id desc limit $2
		) t
		order by u.user_id, t.decided_at, t.id`

func scanSatisfaction(rows pgx.Rows) (map[string]float64, error) {
	samples := map[string][]float64{}
	var uid string
	var s float64
	if _, err := pgx.ForEachRow(rows, []any{&uid, &s}, func() error {
		samples[uid] = append(samples[uid], s)
		return nil
	}); err != nil {
		return nil, err
	}
	out := map[string]float64{}
	for uid, ss := range samples {
		out[uid] = engine.SatisfactionEMA(ss)
	}
	return out, nil
}

// UpsertRestaurants 寫入快取，回傳帶 DB uuid（ID）的副本；傳入的 rs 不會被改動，
// 呼叫端要接回回傳值才拿得到 ID。
// source 是寫入 provider 的出身（PlacesProvider.Source）；conflict 時一併更新——
// 同一列被不同 provider 重抓時，provenance 跟著最新寫入者走。
// 整批一趟送出（同 ReplaceCandidates）：一次搜尋 25–60 家，逐列 QueryRow 是 N 趟循序往返。
// batch 依 Queue 順序執行，呼叫端依 place_id 排好的鎖序（防跨房 deadlock）照舊成立。
func UpsertRestaurants(ctx context.Context, tx pgx.Tx, rs []places.Restaurant, source string) ([]places.Restaurant, error) {
	rs = slices.Clone(rs)
	b := &pgx.Batch{}
	for i := range rs {
		// migration 0021 的 cuisine_tags CHECK 只接受字串陣列；nil slice 必須寫成 []，不能是 JSON null。
		if rs[i].CuisineTags == nil {
			rs[i].CuisineTags = []string{}
		}
		tags, err := json.Marshal(rs[i].CuisineTags)
		if err != nil {
			return nil, fmt.Errorf("marshal %s tags: %w", rs[i].PlaceID, err)
		}
		hours, err := json.Marshal(rs[i].Hours)
		if err != nil {
			return nil, fmt.Errorf("marshal %s hours: %w", rs[i].PlaceID, err)
		}
		b.Queue(`
			insert into restaurants (place_id, name, primary_type, cuisine_tags, price_level, lat, lng, address, opening_hours, rating, source, time_zone, wheelchair_entrance, fetched_at)
			values ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, nullif($12, ''), $13, now())
			on conflict (place_id) do update set
			  name = excluded.name, primary_type = excluded.primary_type, cuisine_tags = excluded.cuisine_tags,
			  price_level = excluded.price_level, lat = excluded.lat, lng = excluded.lng,
			  address = excluded.address, opening_hours = excluded.opening_hours,
			  rating = excluded.rating, source = excluded.source, time_zone = coalesce(excluded.time_zone, restaurants.time_zone),
			  wheelchair_entrance = excluded.wheelchair_entrance, fetched_at = now()
			returning id`,
			rs[i].PlaceID, rs[i].Name, rs[i].PrimaryType, tags, rs[i].PriceLevel, rs[i].Lat, rs[i].Lng,
			rs[i].Address, hours, rs[i].Rating, source, rs[i].TimeZone, rs[i].WheelchairEntrance).QueryRow(func(row pgx.Row) error {
			if err := row.Scan(&rs[i].ID); err != nil {
				return fmt.Errorf("upsert %s: %w", rs[i].PlaceID, err)
			}
			return nil
		})
	}
	// Close 回傳第一個錯誤：逐列的錯誤已由 callback 包上 place_id；送出前就失敗的（prepare、
	// 參數編碼、連線）沒有對應的列，原樣回傳。交易照常由呼叫端 rollback。
	if err := tx.SendBatch(ctx, b).Close(); err != nil {
		return nil, err
	}
	return rs, nil
}

// StaleOutRestaurants：歇業訊號只將既有 row 推出快取窗；不可 DELETE：舊房的 room_candidates 仍有 FK 參照。
func StaleOutRestaurants(ctx context.Context, q querier, placeIDs []string) error {
	if len(placeIDs) == 0 {
		return nil
	}
	_, err := q.Exec(ctx, `update restaurants set fetched_at = now() - interval '31 days' where place_id = any($1)`, placeIDs)
	return err
}

// LoadCachedRestaurants：快取 fallback（spec §8）。只取 30 天內（快取條款：fetched_at 為準）。
// excludeMock = 只接受 Google 出身的快取，故用正面表列 source = 'google'：
// 第三個 provider 進來時「不是 mock」不等於「是 google」。
// 先用包住搜尋圓的矩形做粗篩，精確邊界仍由 Haversine 決定。
func LoadCachedRestaurants(ctx context.Context, q querier, lat, lng float64, radiusM int, excludeMock bool) ([]places.Restaurant, error) {
	query := `
		select id, place_id, name, primary_type, cuisine_tags, price_level, lat, lng, address, opening_hours, coalesce(rating, 0),
		       coalesce(time_zone, ''), wheelchair_entrance
		from restaurants where fetched_at > now() - interval '30 days'
		  and lat between $1 and $2`
	bounds := places.SearchBounds(lat, lng, radiusM)
	if bounds.West > bounds.East {
		query += ` and (lng >= $3 or lng <= $4)`
	} else {
		query += ` and lng between $3 and $4`
	}
	if excludeMock {
		query += ` and source = 'google'`
	}
	// Deterministic order pins exposure upsert lock order, matching the fresh-path sort.
	query += ` order by place_id`
	rows, err := q.Query(ctx, query, bounds.South, bounds.North, bounds.West, bounds.East)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []places.Restaurant
	for rows.Next() {
		var r places.Restaurant
		var tags, hours []byte
		var primaryType pgtype.Text
		if err := rows.Scan(&r.ID, &r.PlaceID, &r.Name, &primaryType, &tags, &r.PriceLevel,
			&r.Lat, &r.Lng, &r.Address, &hours, &r.Rating, &r.TimeZone, &r.WheelchairEntrance); err != nil {
			return nil, err
		}
		// 升級前資料沒有 primary_type；未知資格一律 fail-closed。正常舊餐廳會在下次成功搜尋時重新入庫。
		if !primaryType.Valid || !places.IsMealPrimaryType(primaryType.String) {
			continue
		}
		r.PrimaryType = primaryType.String
		if err := unmarshalRestaurantJSON(&r, tags, hours); err != nil {
			return nil, err
		}
		if places.Haversine(lat, lng, r.Lat, r.Lng) <= float64(radiusM) {
			out = append(out, r)
		}
	}
	return out, rows.Err()
}

// 只有新一輪搜尋才替換整組候選。既有批次的重算走 updateScores。
func ReplaceCandidates(ctx context.Context, tx pgx.Tx, roomID string, res engine.EngineResult, exposureCounted map[string]bool) error {
	b := &pgx.Batch{}
	b.Queue(`delete from room_candidates where room_id = $1`, roomID)
	for _, c := range res.Kept {
		trace, err := json.Marshal(c.Trace)
		if err != nil {
			return fmt.Errorf("marshal trace for %s: %w", c.Restaurant.ID, err)
		}
		b.Queue(`
			insert into room_candidates
				(room_id, restaurant_id, status, probability, weight_breakdown, exposure_counted, query_matches, batch_excluded)
			values ($1, $2, 'kept', $3, $4, $5, $6, false)`,
			roomID, c.Restaurant.ID, c.Probability, trace, exposureCounted[c.Restaurant.ID],
			nonNilKinds(c.Restaurant.QueryMatches))
	}
	for _, e := range res.Excluded {
		// arch c3：結構化 kinds 隨列持久化（kept 列吃欄位 default '{}'）
		b.Queue(`
			insert into room_candidates
				(room_id, restaurant_id, status, exclusion_reason, exclusion_kinds, exposure_counted, query_matches, batch_excluded, shortlist_excluded)
			values ($1, $2, 'excluded', $3, $4, $5, $6, $7, $8)`,
			roomID, e.Restaurant.ID, e.Reason, nonNilKinds(e.Kinds), exposureCounted[e.Restaurant.ID],
			nonNilKinds(e.Restaurant.QueryMatches), engine.HasKind(e.Kinds, "batch"), engine.HasKind(e.Kinds, "shortlist"))
	}
	return tx.SendBatch(ctx, b).Close()
}

func TransitionRoom(ctx context.Context, tx pgx.Tx, roomID, from, to string) error {
	tag, err := tx.Exec(ctx,
		`update rooms set status = $3 where id = $1 and status = $2`, roomID, from, to)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrConflict
	}
	return nil
}

// LoadRoomRestaurants 取回該房搜尋時的完整餐廳集合（含被排除者）及 search 曝光旗標— 抽選前權威重算用
func LoadRoomRestaurants(ctx context.Context, q querier, roomID string) ([]places.Restaurant, map[string]bool, error) {
	rows, err := q.Query(ctx, loadRestaurantsSQL, roomID)
	if err != nil {
		return nil, nil, err
	}
	var in engine.EngineInput
	rs, err := scanRestaurants(rows, &in)
	if err != nil {
		return nil, nil, err
	}
	return rs, in.ExposureCounted, nil
}

const loadRestaurantsSQL = `
		select r.id, r.place_id, r.name, r.cuisine_tags, r.price_level,
		       r.lat, r.lng, r.address, r.opening_hours, coalesce(r.rating, 0), rc.exposure_counted, rc.query_matches,
		       coalesce(r.time_zone, ''), r.wheelchair_entrance, rc.batch_excluded, rc.shortlist_excluded
		from room_candidates rc join restaurants r on r.id = rc.restaurant_id
		where rc.room_id = $1 order by rc.restaurant_id`

func scanRestaurants(rows pgx.Rows, in *engine.EngineInput) ([]places.Restaurant, error) {
	in.ExposureCounted = map[string]bool{}
	in.BatchExcluded = map[string]bool{}
	in.ShortlistExcluded = map[string]bool{}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (places.Restaurant, error) {
		var r places.Restaurant
		var tags, hours []byte
		var counted, batch, shortlist bool
		if err := row.Scan(&r.ID, &r.PlaceID, &r.Name, &tags, &r.PriceLevel,
			&r.Lat, &r.Lng, &r.Address, &hours, &r.Rating, &counted, &r.QueryMatches, &r.TimeZone, &r.WheelchairEntrance, &batch, &shortlist); err != nil {
			return r, err
		}
		if err := unmarshalRestaurantJSON(&r, tags, hours); err != nil {
			return r, err
		}
		in.ExposureCounted[r.ID] = counted
		if batch {
			in.BatchExcluded[r.ID] = true
		}
		if shortlist {
			in.ShortlistExcluded[r.ID] = true
		}
		return r, nil
	})
}

func unmarshalRestaurantJSON(r *places.Restaurant, tags, hours []byte) error {
	if err := json.Unmarshal(tags, &r.CuisineTags); err != nil {
		return fmt.Errorf("restaurant %s tags: %w", r.PlaceID, err)
	}
	if err := json.Unmarshal(hours, &r.Hours); err != nil {
		return fmt.Errorf("restaurant %s hours: %w", r.PlaceID, err)
	}
	return nil
}
