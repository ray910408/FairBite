package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"server/internal/engine"
	"server/internal/places"
	"server/internal/weights"
)

func newTestApp(t *testing.T, pool *pgxpool.Pool) http.Handler {
	t.Helper()
	return newTestAppWithProvider(t, pool, places.NewMockProvider())
}

func newTestAppWithProvider(t *testing.T, pool *pgxpool.Pool, places places.PlacesProvider) http.Handler {
	t.Helper()
	return newTestAppWithWeather(t, pool, places, failingWeather{})
}

func newTestAppWithWeather(t *testing.T, pool *pgxpool.Pool, places places.PlacesProvider, weather WeatherProvider) http.Handler {
	t.Helper()
	t.Setenv("SUPABASE_JWT_SECRET", "test-secret-test-secret-test-secret!")
	t.Setenv("SUPABASE_JWKS_URL", "") // 外部環境設了就會誤走 JWKS 路徑，HS256 測試必失敗
	v, err := NewVerifier()
	if err != nil {
		t.Fatal(err)
	}
	return buildRoutes(v, pool, places, weather, newLimiterStore(1000, 1000))
}

type failingProvider struct{}

// "mock" 維持既有語意：非 google 出身 → fallback 不過濾 mock 快取。
func (failingProvider) Source() string { return "mock" }

func (failingProvider) SearchNearby(context.Context, float64, float64, int, []string) (places.PlacesSearchResult, error) {
	return places.PlacesSearchResult{}, fmt.Errorf("simulated outage")
}

type failingWeather struct{}

func (failingWeather) Current(context.Context, float64, float64, time.Time) (engine.Weather, error) {
	return engine.Weather{}, errors.New("weather down")
}
func (failingWeather) CurrentCached(float64, float64, time.Time) (engine.Weather, bool) {
	return engine.Weather{}, false
}

type countingWeatherProvider struct {
	currentCalls atomic.Int32
	cachedCalls  atomic.Int32
	weather      engine.Weather
}

func (p *countingWeatherProvider) Current(context.Context, float64, float64, time.Time) (engine.Weather, error) {
	p.currentCalls.Add(1)
	return p.weather, nil
}

func (p *countingWeatherProvider) CurrentCached(float64, float64, time.Time) (engine.Weather, bool) {
	p.cachedCalls.Add(1)
	return p.weather, true
}

func seedVotingRoomCandidate(t *testing.T, ctx context.Context, pool *pgxpool.Pool,
	hostID, roomID, restaurantID, email, placeID string,
) {
	t.Helper()
	if _, err := pool.Exec(ctx, `delete from public.rooms where id = $1`, roomID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `delete from auth.users where id = $1`, hostID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `delete from public.restaurants where id = $1`, restaurantID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := pool.Exec(ctx, `delete from public.rooms where id = $1`, roomID); err != nil {
			t.Errorf("cleanup room: %v", err)
		}
		if _, err := pool.Exec(ctx, `delete from auth.users where id = $1`, hostID); err != nil {
			t.Errorf("cleanup user: %v", err)
		}
		if _, err := pool.Exec(ctx, `delete from public.restaurants where id = $1`, restaurantID); err != nil {
			t.Errorf("cleanup restaurant: %v", err)
		}
	})

	if _, err := pool.Exec(ctx, `insert into auth.users (id, email) values ($1, $2)`, hostID, email); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `insert into public.rooms
		(id, host_id, status, center_lat, center_lng)
		values ($1, $2, 'voting', 25.0478, 121.5170)`, roomID, hostID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `insert into public.room_members
		(room_id, user_id, budget_max, cuisines, max_distance_m, transport)
		values ($1, $2, 500, '["japanese"]', 2000, 'walking')`, roomID, hostID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `insert into public.restaurants
		(id, place_id, name, cuisine_tags, price_level, lat, lng, opening_hours, source)
		values ($1, $2, 'Weather test restaurant', '["japanese"]', 1, 25.0478, 121.5171,
			'{"sun":[[0,1440]],"mon":[[0,1440]],"tue":[[0,1440]],"wed":[[0,1440]],"thu":[[0,1440]],"fri":[[0,1440]],"sat":[[0,1440]]}', 'google')`, restaurantID, placeID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `insert into public.room_candidates
		(room_id, restaurant_id, status, probability, exposure_counted)
		values ($1, $2, 'kept', 1, false)`, roomID, restaurantID); err != nil {
		t.Fatal(err)
	}
}

type fixedProvider []places.Restaurant

func (fixedProvider) Source() string { return "mock" }

func (p fixedProvider) SearchNearby(context.Context, float64, float64, int, []string) (places.PlacesSearchResult, error) {
	return places.PlacesSearchResult{Restaurants: p}, nil
}

type resultProvider struct {
	result places.PlacesSearchResult
}

func (resultProvider) Source() string { return "google" }

func (p resultProvider) SearchNearby(context.Context, float64, float64, int, []string) (places.PlacesSearchResult, error) {
	return p.result, nil
}

type conditionUpdateProvider struct {
	pool        *pgxpool.Pool
	roomID      string
	userID      string
	restaurants []places.Restaurant
}

type cuisineUpdateProvider struct {
	pool          *pgxpool.Pool
	roomID        string
	userID        string
	restaurants   []places.Restaurant
	addVegetarian bool
	// removeVegetarian：檢索期間取消嚴格禁忌。envelope 變成超集，不該回 409。
	removeVegetarian bool
}

func (cuisineUpdateProvider) Source() string { return "mock" }

func (p cuisineUpdateProvider) SearchNearby(ctx context.Context, _ float64, _ float64, _ int, _ []string) (places.PlacesSearchResult, error) {
	column := "cuisines"
	value := `["korean"]`
	if p.addVegetarian {
		column = "dietary"
		value = `["vegetarian"]`
	}
	if p.removeVegetarian {
		column = "dietary"
		value = `[]`
	}
	if _, err := p.pool.Exec(ctx, `update room_members set `+column+` = $3
		where room_id = $1 and user_id = $2`, p.roomID, p.userID, value); err != nil {
		return places.PlacesSearchResult{}, err
	}
	return places.PlacesSearchResult{Restaurants: append([]places.Restaurant(nil), p.restaurants...)}, nil
}

func (conditionUpdateProvider) Source() string { return "mock" }

func (p conditionUpdateProvider) SearchNearby(ctx context.Context, _ float64, _ float64, _ int, _ []string) (places.PlacesSearchResult, error) {
	if _, err := p.pool.Exec(ctx, `update room_members set budget_max = 100, max_distance_m = 300
		where room_id = $1 and user_id = $2`, p.roomID, p.userID); err != nil {
		return places.PlacesSearchResult{}, err
	}
	return places.PlacesSearchResult{Restaurants: append([]places.Restaurant(nil), p.restaurants...)}, nil
}

type radiusGrowthProvider struct {
	pool        *pgxpool.Pool
	roomID      string
	userID      string
	restaurants []places.Restaurant
}

func (radiusGrowthProvider) Source() string { return "mock" }

func (p radiusGrowthProvider) SearchNearby(ctx context.Context, _ float64, _ float64, _ int, _ []string) (places.PlacesSearchResult, error) {
	if _, err := p.pool.Exec(ctx, `update room_members set max_distance_m = 2000
		where room_id = $1 and user_id = $2`, p.roomID, p.userID); err != nil {
		return places.PlacesSearchResult{}, err
	}
	return places.PlacesSearchResult{Restaurants: append([]places.Restaurant(nil), p.restaurants...)}, nil
}

// 重現「搜尋期間有新成員加入 → 全員平均 max_distance_m 被推大」的競態：副作用先加入一位
// 上限高於現有平均的成員，再回傳空結果（fail=true 時改回傳錯誤，走 provider 失敗 + 快取為空
// 那條 502）。兩條都在凍結之前 early return，freeze.go 的比對救不到。
type memberJoinProvider struct {
	pool      *pgxpool.Pool
	roomID    string
	userID    string
	distanceM int
	fail      bool
}

func (memberJoinProvider) Source() string { return "mock" }

func (p memberJoinProvider) SearchNearby(ctx context.Context, _ float64, _ float64, _ int, _ []string) (places.PlacesSearchResult, error) {
	if _, err := p.pool.Exec(ctx, `insert into public.room_members
		(room_id, user_id, budget_max, cuisines, dietary, max_distance_m, transport)
		values ($1, $2, 500, '[]', '[]', $3, 'walking')
		on conflict (room_id, user_id) do update set max_distance_m = $3`,
		p.roomID, p.userID, p.distanceM); err != nil {
		return places.PlacesSearchResult{}, err
	}
	if p.fail {
		return places.PlacesSearchResult{}, fmt.Errorf("simulated outage")
	}
	return places.PlacesSearchResult{}, nil
}

type blockingProvider struct {
	calls        atomic.Int32
	firstStarted chan struct{}
	releaseFirst chan struct{}
	restaurants  []places.Restaurant
}

type countingSearchProvider struct {
	calls        atomic.Int32
	restaurants  []places.Restaurant
	beforeReturn func(context.Context) error
}

func (*countingSearchProvider) Source() string { return "mock" }

func (p *countingSearchProvider) SearchNearby(ctx context.Context, _ float64, _ float64, _ int, _ []string) (places.PlacesSearchResult, error) {
	p.calls.Add(1)
	if p.beforeReturn != nil {
		if err := p.beforeReturn(ctx); err != nil {
			return places.PlacesSearchResult{}, err
		}
	}
	return places.PlacesSearchResult{Restaurants: append([]places.Restaurant(nil), p.restaurants...)}, nil
}

func (*blockingProvider) Source() string { return "mock" }

func (p *blockingProvider) SearchNearby(context.Context, float64, float64, int, []string) (places.PlacesSearchResult, error) {
	if p.calls.Add(1) == 1 {
		close(p.firstStarted)
		<-p.releaseFirst
	}
	return places.PlacesSearchResult{Restaurants: append([]places.Restaurant(nil), p.restaurants...)}, nil
}

func TestSearchReadyInvariant(t *testing.T) {
	ctx := context.Background()
	pool := newTestPool(t, ctx)

	seed := func(t *testing.T, hostID, roomID, guestID string, guestReady bool) {
		t.Helper()
		userIDs := []string{hostID}
		if guestID != "" {
			userIDs = append(userIDs, guestID)
		}
		if _, err := pool.Exec(ctx, `delete from public.rooms where id = $1`, roomID); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `delete from auth.users where id = any($1::uuid[])`, userIDs); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			pool.Exec(context.Background(), `delete from public.rooms where id = $1`, roomID)
			pool.Exec(context.Background(), `delete from auth.users where id = any($1::uuid[])`, userIDs)
		})
		if _, err := pool.Exec(ctx, `insert into auth.users (id, email) values ($1, $2)`,
			hostID, "ready-host-"+roomID+"@test.dev"); err != nil {
			t.Fatal(err)
		}
		if guestID != "" {
			if _, err := pool.Exec(ctx, `insert into auth.users (id, email) values ($1, $2)`,
				guestID, "ready-guest-"+roomID+"@test.dev"); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := pool.Exec(ctx, `insert into public.rooms
			(id, host_id, status, center_lat, center_lng) values ($1, $2, 'lobby', 25.0478, 121.5170)`,
			roomID, hostID); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `insert into public.room_members
			(room_id, user_id, budget_max, cuisines, dietary, max_distance_m, transport, ready)
			values ($1, $2, 1600, '[]', '[]', 3000, 'walking', false)`, roomID, hostID); err != nil {
			t.Fatal(err)
		}
		if guestID != "" {
			if _, err := pool.Exec(ctx, `insert into public.room_members
				(room_id, user_id, budget_max, cuisines, dietary, max_distance_m, transport, ready)
				values ($1, $2, 1600, '[]', '[]', 3000, 'walking', $3)`,
				roomID, guestID, guestReady); err != nil {
				t.Fatal(err)
			}
		}
	}

	for i, tc := range []struct {
		name                               string
		withGuest, guestReady, changeReady bool
		wantCode                           int
		wantCalls                          int32
		wantStatus                         string
	}{
		{"unready guest blocks paid providers", true, false, false, 409, 0, "lobby"},
		{"readiness changes during provider call rolls back freeze", true, true, true, 409, 1, "lobby"},
		{"solo host needs no ready action", false, false, false, 200, 1, "candidates"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hostID := fmt.Sprintf("%d000000-0000-0000-0000-000000000001", 81+i)
			roomID := fmt.Sprintf("%d000000-0000-0000-0000-000000000003", 81+i)
			guestID := ""
			if tc.withGuest {
				guestID = fmt.Sprintf("%d000000-0000-0000-0000-000000000002", 81+i)
			}
			placeID := fmt.Sprintf("ready-table-%d", i)
			seed(t, hostID, roomID, guestID, tc.guestReady)
			t.Cleanup(func() { pool.Exec(context.Background(), `delete from public.restaurants where place_id=$1`, placeID) })
			places := &countingSearchProvider{restaurants: []places.Restaurant{{PlaceID: placeID, Name: "Ready invariant restaurant", PrimaryType: "restaurant", PriceLevel: 1, Lat: 25.0478, Lng: 121.5170, Hours: places.Daily([2]int{0, 1440})}}}
			if tc.changeReady {
				places.beforeReturn = func(ctx context.Context) error {
					_, err := pool.Exec(ctx, `update public.room_members set ready=false where room_id=$1 and user_id=$2`, roomID, guestID)
					return err
				}
			}
			weather := &countingWeatherProvider{}
			h := newTestAppWithWeather(t, pool, places, weather)
			w := postTestRequest(h, signHS256(t, "test-secret-test-secret-test-secret!", hostID), "/api/rooms/"+roomID+"/search", "")
			if w.Code != tc.wantCode || (tc.wantCode == 409 && !strings.Contains(w.Body.String(), "仍有成員尚未準備")) {
				t.Fatalf("want %d, got %d %s", tc.wantCode, w.Code, w.Body.String())
			}
			if got := places.calls.Load(); got != tc.wantCalls {
				t.Fatalf("Places calls=%d, want %d", got, tc.wantCalls)
			}
			if tc.wantCalls == 0 && weather.currentCalls.Load() != 0 {
				t.Fatal("unready preflight called weather")
			}
			var status string
			if err := pool.QueryRow(ctx, `select status from public.rooms where id=$1`, roomID).Scan(&status); err != nil {
				t.Fatal(err)
			}
			if status != tc.wantStatus {
				t.Fatalf("room status=%q, want %q", status, tc.wantStatus)
			}
		})
	}
}

func TestQueryMatchesSurviveRescoreRoundTrip(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	pool := newTestPool(t, ctx)

	const (
		hostID          = "ae4ae4ae-ae4a-4e4a-8e4a-ae4ae4ae4ae4"
		roomID          = "be4be4be-be4b-4e4b-8e4b-be4be4be4be4"
		placeID         = "test-query-matches-round-trip"
		excludedPlaceID = "test-query-matches-round-trip-excluded"
	)
	pool.Exec(ctx, `delete from public.rooms where id = $1`, roomID)
	pool.Exec(ctx, `delete from auth.users where id = $1`, hostID)
	pool.Exec(ctx, `delete from public.restaurants where place_id in ($1, $2)`, placeID, excludedPlaceID)
	t.Cleanup(func() {
		pool.Exec(context.Background(), `delete from public.rooms where id = $1`, roomID)
		pool.Exec(context.Background(), `delete from auth.users where id = $1`, hostID)
		pool.Exec(context.Background(), `delete from public.restaurants where place_id in ($1, $2)`, placeID, excludedPlaceID)
	})
	if _, err := pool.Exec(ctx,
		`insert into auth.users (id, email) values ($1, 'query-matches-round-trip@test.dev')`, hostID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx,
		`insert into public.rooms (id, host_id, status) values ($1, $2, 'candidates')`, roomID, hostID); err != nil {
		t.Fatal(err)
	}

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	restaurants := []places.Restaurant{
		{
			PlaceID: placeID, Name: "查詢命中拉麵", PrimaryType: "restaurant",
			CuisineTags: []string{}, QueryMatches: []string{"ramen"}, PriceLevel: 1,
			Lat: 25.0478, Lng: 121.5170, Hours: places.Daily([2]int{0, 1440}), TimeZone: "Asia/Tokyo",
		},
		{
			PlaceID: excludedPlaceID, Name: "被排除的查詢命中火鍋", PrimaryType: "restaurant",
			CuisineTags: []string{}, QueryMatches: []string{"hotpot"}, PriceLevel: 1,
			Lat: 25.0478, Lng: 121.5171, Hours: places.Daily([2]int{0, 1440}),
		},
	}
	restaurants, err = UpsertRestaurants(ctx, tx, restaurants, "google")
	if err != nil {
		t.Fatal(err)
	}
	result := engine.EngineResult{
		Kept:     []engine.Candidate{{Restaurant: restaurants[0], Probability: 1}},
		Excluded: []engine.Excluded{{Restaurant: restaurants[1], Kinds: []string{"cuisine"}, Reason: "不符成員菜系偏好"}},
	}
	if err := ReplaceCandidates(ctx, tx, roomID, result, map[string]bool{}); err != nil {
		t.Fatal(err)
	}
	loaded, counted, err := LoadRoomRestaurants(ctx, tx, roomID)
	if err != nil {
		t.Fatal(err)
	}
	loadedByPlaceID := make(map[string]places.Restaurant, len(loaded))
	for _, restaurant := range loaded {
		loadedByPlaceID[restaurant.PlaceID] = restaurant
	}
	if got := loadedByPlaceID[placeID].QueryMatches; len(got) != 1 || got[0] != "ramen" {
		t.Fatalf("載回 kept query_matches = %v, want [ramen]", got)
	}
	if got := loadedByPlaceID[excludedPlaceID].QueryMatches; len(got) != 1 || got[0] != "hotpot" {
		t.Fatalf("載回 excluded query_matches = %v, want [hotpot]", got)
	}
	// 重算走這條路徑：時區要載回；未知（NULL）載回空字串，引擎沿用 APP_TZ。
	if got := loadedByPlaceID[placeID].TimeZone; got != "Asia/Tokyo" {
		t.Fatalf("載回 time_zone = %q, want Asia/Tokyo", got)
	}
	if got := loadedByPlaceID[excludedPlaceID].TimeZone; got != "" {
		t.Fatalf("未知時區應載回空字串，got %q", got)
	}

	// web 不訂 room_candidates（useRoom.ts），重算改寫候選靠先刪舊列觸發的 rooms 訊號推給成員。
	// 重寫同一組店（真實重算就是這樣）：只刪過期列＋upsert 的寫法在這裡會刪到 0 列、不發訊號
	var deleteVersion int64
	if err := tx.QueryRow(ctx, `select delete_version from rooms where id = $1`, roomID).Scan(&deleteVersion); err != nil {
		t.Fatal(err)
	}
	if err := ReplaceCandidates(ctx, tx, roomID, engine.EngineResult{
		Kept:     []engine.Candidate{{Restaurant: loadedByPlaceID[placeID], Probability: 1}},
		Excluded: []engine.Excluded{{Restaurant: loadedByPlaceID[excludedPlaceID], Kinds: []string{"cuisine"}, Reason: "不符成員菜系偏好"}},
	}, counted); err != nil {
		t.Fatal(err)
	}
	var signaled int64
	if err := tx.QueryRow(ctx, `select delete_version from rooms where id = $1`, roomID).Scan(&signaled); err != nil {
		t.Fatal(err)
	}
	if signaled <= deleteVersion {
		t.Fatalf("改寫既有候選後 rooms.delete_version = %d，沒有大於 %d：成員收不到候選變更", signaled, deleteVersion)
	}
	var roundTripped []string
	if err := tx.QueryRow(ctx,
		`select query_matches from room_candidates where room_id = $1 and restaurant_id = $2`,
		roomID, restaurants[0].ID).Scan(&roundTripped); err != nil {
		t.Fatal(err)
	}
	if len(roundTripped) != 1 || roundTripped[0] != "ramen" {
		t.Fatalf("二次 ReplaceCandidates 後 query_matches = %v, want [ramen]", roundTripped)
	}
}

func TestSearchTaiwaneseQueryMatchPersistsWithoutCanonicalTag(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	pool := newTestPool(t, ctx)

	const (
		hostID  = "ce4ae4ae-ae4a-4e4a-8e4a-ae4ae4ae4ae4"
		roomID  = "cf4be4be-be4b-4e4b-8e4b-be4be4be4be4"
		placeID = "test-taiwanese-query-match-search"
	)
	if _, err := pool.Exec(ctx, `delete from public.rooms where id = $1`, roomID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `delete from public.restaurants where place_id = $1`, placeID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `delete from auth.users where id = $1`, hostID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		pool.Exec(context.Background(), `delete from public.exposure_stats where user_id = $1`, hostID)
		pool.Exec(context.Background(), `delete from public.rooms where id = $1`, roomID)
		pool.Exec(context.Background(), `delete from public.restaurants where place_id = $1`, placeID)
		pool.Exec(context.Background(), `delete from auth.users where id = $1`, hostID)
	})
	if _, err := pool.Exec(ctx,
		`insert into auth.users (id, email) values ($1, 'taiwanese-query-match-search@test.dev')`, hostID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `insert into public.rooms
		(id, host_id, status, center_lat, center_lng, cuisine_filter)
		values ($1, $2, 'lobby', 25.0478, 121.5170, true)`, roomID, hostID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `insert into public.room_members
		(room_id, user_id, budget_max, cuisines, dietary, max_distance_m, transport)
		values ($1, $2, 1600, '["taiwanese"]', '[]', 1000, 'walking')`, roomID, hostID); err != nil {
		t.Fatal(err)
	}

	provider := resultProvider{result: places.PlacesSearchResult{Restaurants: []places.Restaurant{{
		PlaceID: placeID, Name: "台式麵店", PrimaryType: "noodle_shop", CuisineTags: []string{},
		QueryMatches: []string{"taiwanese"}, PriceLevel: 1, Lat: 25.0478, Lng: 121.5170,
		Hours: places.Daily([2]int{0, 1440}),
	}}}}
	r := httptest.NewRequest("POST", "/api/rooms/"+roomID+"/search", nil)
	r.Header.Set("Authorization", "Bearer "+signHS256(t, "test-secret-test-secret-test-secret!", hostID))
	w := httptest.NewRecorder()
	newTestAppWithProvider(t, pool, provider).ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("search: want 200 got %d body %s", w.Code, w.Body.String())
	}

	var tags, matches []string
	if err := pool.QueryRow(ctx, `select r.cuisine_tags, rc.query_matches
		from public.room_candidates rc
		join public.restaurants r on r.id = rc.restaurant_id
		where rc.room_id = $1 and r.place_id = $2`, roomID, placeID).Scan(&tags, &matches); err != nil {
		t.Fatal(err)
	}
	if hasTag(tags, "taiwanese") || !slices.Equal(matches, []string{"taiwanese"}) {
		t.Fatalf("query match must persist on candidate without changing canonical tags: tags=%v matches=%v", tags, matches)
	}
}

// 無障礙模式要撐過搜尋與重算兩條路徑：只排除明確 false，未知（nil）留在候選。
// 重算走 LoadRoom→LoadRoomRestaurants→rescoreRoom，任一處漏接開關、漏讀欄位或把 nil 讀成 false 都會紅。
func TestSearchAccessibilityModeExcludesOnlyExplicitFalse(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	pool := newTestPool(t, ctx)

	const (
		hostID = "a11ea11e-a11e-4a11-8a11-a11ea11ea11e"
		roomID = "a11fa11f-a11f-4a11-8a11-a11fa11fa11f"
	)
	placeIDs := []string{"test-a11y-mode-yes", "test-a11y-mode-no", "test-a11y-mode-unknown"}
	cleanup := func() {
		pool.Exec(context.Background(), `delete from public.exposure_stats where user_id = $1`, hostID)
		pool.Exec(context.Background(), `delete from public.rooms where id = $1`, roomID)
		pool.Exec(context.Background(), `delete from public.restaurants where place_id = any($1)`, placeIDs)
		pool.Exec(context.Background(), `delete from auth.users where id = $1`, hostID)
	}
	cleanup()
	t.Cleanup(cleanup)
	if _, err := pool.Exec(ctx,
		`insert into auth.users (id, email) values ($1, 'accessibility-mode-search@test.dev')`, hostID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `insert into public.rooms
		(id, host_id, status, center_lat, center_lng, accessibility_mode)
		values ($1, $2, 'lobby', 25.0478, 121.5170, true)`, roomID, hostID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `insert into public.room_members
		(room_id, user_id, budget_max, cuisines, dietary, max_distance_m, transport)
		values ($1, $2, 1600, '[]', '[]', 1000, 'walking')`, roomID, hostID); err != nil {
		t.Fatal(err)
	}

	entrances := []*bool{new(true), new(false), nil}
	var rs []places.Restaurant
	for i, placeID := range placeIDs {
		rs = append(rs, places.Restaurant{
			PlaceID: placeID, Name: placeID, PrimaryType: "restaurant", CuisineTags: []string{},
			PriceLevel: 1, Lat: 25.0478, Lng: 121.5170 + float64(i)*0.0001,
			Hours: places.Daily([2]int{0, 1440}), WheelchairEntrance: entrances[i],
		})
	}
	r := httptest.NewRequest("POST", "/api/rooms/"+roomID+"/search", nil)
	r.Header.Set("Authorization", "Bearer "+signHS256(t, "test-secret-test-secret-test-secret!", hostID))
	w := httptest.NewRecorder()
	newTestAppWithProvider(t, pool, resultProvider{result: places.PlacesSearchResult{Restaurants: rs}}).ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("search: want 200 got %d body %s", w.Code, w.Body.String())
	}

	classify := func(q querier) string {
		t.Helper()
		rows, err := q.Query(ctx, `select r.place_id, rc.status, rc.exclusion_kinds
			from public.room_candidates rc join public.restaurants r on r.id = rc.restaurant_id
			where rc.room_id = $1`, roomID)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		got := map[string]string{}
		for rows.Next() {
			var placeID, status string
			var kinds []string
			if err := rows.Scan(&placeID, &status, &kinds); err != nil {
				t.Fatal(err)
			}
			got[placeID] = status + ":" + strings.Join(kinds, ",")
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return fmt.Sprint(got) // fmt 依 key 排序印 map，可直接比字串
	}
	want := fmt.Sprint(map[string]string{
		"test-a11y-mode-yes": "kept:", "test-a11y-mode-no": "excluded:accessibility", "test-a11y-mode-unknown": "kept:",
	})
	if got := classify(pool); got != want {
		t.Fatalf("搜尋後 = %s, want %s", got, want)
	}

	// 投票／抽選前的重算整表重分割（excluded 不是凍結態），分類必須不變
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	room, err := LoadRoom(ctx, tx, roomID)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := rescoreRoom(ctx, tx, room, nil); err != nil {
		t.Fatal(err)
	}
	if got := classify(tx); got != want {
		t.Fatalf("重算後 = %s, want %s", got, want)
	}
}

func TestSearchRequiresAuth(t *testing.T) {
	h := newTestApp(t, nil)
	r := httptest.NewRequest("POST", "/api/rooms/00000000-0000-0000-0000-000000000001/search", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("want 401 got %d", w.Code)
	}
}

// 搜尋半徑取全員 max_distance_m 的平均，不是最小值：取最小值等於讓設得最緊的那一位
// 獨自決定全房的搜尋圈，其他人的設定完全不算數。整數除法的截斷是刻意行為，用 .33/.67
// 兩種餘數釘住——哪天有人改成四捨五入，.67 那條就會紅。
func TestAverageMemberRadius(t *testing.T) {
	membersWithRadii := func(radii []int) []engine.Member {
		members := make([]engine.Member, len(radii))
		for i, r := range radii {
			members[i] = engine.Member{MaxDistanceM: r}
		}
		return members
	}
	for _, tc := range []struct {
		name  string
		radii []int
		want  int
	}{
		{"單人：平均就是他自己", []int{1500}, 1500},
		{"三人整除", []int{300, 800, 1000}, 700},
		{"取平均而非最小值（最小值會是 300）", []int{300, 2000}, 1150},
		{"餘數 .33 截斷", []int{1000, 1000, 1001}, 1000},
		{"餘數 .67 也截斷，不進位", []int{1000, 1000, 1002}, 1000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := averageMemberRadius(membersWithRadii(tc.radii)); got != tc.want {
				t.Errorf("%s：averageMemberRadius(%v) = %d，want %d", tc.name, tc.radii, got, tc.want)
			}
		})
	}
}

func TestSearchReloadsMemberConditionsAfterProviderCall(t *testing.T) {
	ctx := context.Background()
	pool := newTestPool(t, ctx)

	const (
		hostID     = "51515151-5151-5151-5151-515151515151"
		roomID     = "52525252-5252-5252-5252-525252525252"
		placeID    = "member-condition-race"
		farPlaceID = "member-distance-race-far"
	)
	insertTestUser(t, ctx, pool, hostID, "member-race@test.dev")
	if _, err := pool.Exec(ctx, `insert into public.rooms
		(id, host_id, status, center_lat, center_lng)
		values ($1, $2, 'lobby', 25.0478, 121.5170)
		on conflict (id) do update set status = 'lobby'`, roomID, hostID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `insert into public.room_members
		(room_id, user_id, budget_max, cuisines, dietary, max_distance_m, transport)
		values ($1, $2, 500, '[]', '[]', 2000, 'walking')
		on conflict (room_id, user_id) do update
		set budget_max = 500, dietary = '[]', max_distance_m = 2000`, roomID, hostID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		pool.Exec(ctx, `delete from public.exposure_stats where user_id = $1`, hostID)
		pool.Exec(ctx, `delete from public.rooms where id = $1`, roomID)
		pool.Exec(ctx, `delete from public.restaurants where place_id in ($1, $2)`, placeID, farPlaceID)
	})

	const farName = "超出更新後距離"
	farLat, farLng := 25.0568, 121.5170
	if distance := places.Haversine(25.0478, 121.5170, farLat, farLng); distance <= 300 || distance > 2000 {
		t.Fatalf("far restaurant distance %.1fm must be inside old 2000m and outside new 300m radius", distance)
	}
	provider := conditionUpdateProvider{pool: pool, roomID: roomID, userID: hostID, restaurants: []places.Restaurant{
		{
			PlaceID: placeID, Name: "超出更新後預算", PriceLevel: 2,
			Lat: 25.0478, Lng: 121.5170, Hours: places.Daily([2]int{0, 1440}),
		},
		{
			PlaceID: farPlaceID, Name: farName, PriceLevel: 2,
			Lat: farLat, Lng: farLng, Hours: places.Daily([2]int{0, 1440}),
		},
	}}
	h := newTestAppWithProvider(t, pool, provider)
	w := postTestRequest(h, signHS256(t, "test-secret-test-secret-test-secret!", hostID), "/api/rooms/"+roomID+"/search", "")

	var body struct {
		Error      string         `json:"error"`
		ExcludedBy map[string]int `json:"excluded_by"`
		Kept       []struct {
			Name string `json:"name"`
		} `json:"kept"`
		Excluded []struct {
			Name string `json:"name"`
		} `json:"excluded"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil ||
		w.Code != http.StatusUnprocessableEntity || body.Error != "no_candidates" || body.ExcludedBy["budget"] != 1 {
		t.Fatalf("搜尋必須套用 provider call 期間更新的預算與距離：status %d body %s", w.Code, w.Body.String())
	}
	for _, candidate := range append(body.Kept, body.Excluded...) {
		if candidate.Name == farName {
			t.Fatalf("超出更新後 frozen radius 的餐廳不可出現在 kept/excluded：%s", w.Body.String())
		}
	}
}

func TestSearchCuisineUnionDriftOnlyBouncesWithFilterEnabled(t *testing.T) {
	ctx := context.Background()
	pool := newTestPool(t, ctx)

	const hostID = "c1414141-4141-4141-8141-414141414141"
	const roomID = "c2424242-4242-4242-8242-424242424242"
	const placeID = "cuisine-union-drift"
	insertTestUser(t, ctx, pool, hostID, "cuisine-union-drift@test.dev")
	if _, err := pool.Exec(ctx, `insert into public.rooms
		(id, host_id, status, center_lat, center_lng)
		values ($1, $2, 'lobby', 25.0478, 121.5170)
		on conflict (id) do update set status = 'lobby'`, roomID, hostID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `insert into public.room_members
		(room_id, user_id, budget_max, cuisines, dietary, max_distance_m, transport)
		values ($1, $2, 1600, '["ramen"]', '[]', 2000, 'walking')
		on conflict (room_id, user_id) do update set cuisines = '["ramen"]'`, roomID, hostID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		pool.Exec(ctx, `delete from public.exposure_stats where user_id = $1`, hostID)
		pool.Exec(ctx, `delete from public.rooms where id = $1`, roomID)
		pool.Exec(ctx, `delete from public.restaurants where place_id = $1`, placeID)
	})

	restaurants := []places.Restaurant{{
		PlaceID: placeID, Name: "韓式測試餐廳", PrimaryType: "restaurant", CuisineTags: []string{"korean"},
		PriceLevel: 1, Lat: 25.0478, Lng: 121.5170, Hours: places.Daily([2]int{0, 1440}),
	}}
	token := signHS256(t, "test-secret-test-secret-test-secret!", hostID)

	for _, tc := range []struct {
		name          string
		filterEnabled bool
		addVegetarian bool
		// removeVegetarian 的兩列釘住方向性：取消嚴格禁忌讓 envelope 變成安全的超集，
		// 不是 under-fetch，回 409 只會白丟一次已付費的搜尋（PR #18 codex review）。
		// 兩條路徑各一列——有結果走 freeze.go 的閘門，零結果走 handlers 的 pre-freeze 檢查。
		removeVegetarian bool
		empty            bool
		wantStatus       int
	}{
		{name: "過濾開啟", filterEnabled: true, wantStatus: http.StatusConflict},
		{name: "過濾關閉", filterEnabled: false, wantStatus: http.StatusOK},
		{name: "過濾開啟且零結果", filterEnabled: true, empty: true, wantStatus: http.StatusConflict},
		{name: "過濾關閉且零結果", filterEnabled: false, empty: true, wantStatus: http.StatusUnprocessableEntity},
		{name: "過濾關閉且勾素食", addVegetarian: true, wantStatus: http.StatusConflict},
		{name: "過濾關閉且勾素食且零結果", addVegetarian: true, empty: true, wantStatus: http.StatusConflict},
		{name: "過濾關閉且取消素食", removeVegetarian: true, wantStatus: http.StatusOK},
		{name: "過濾關閉且取消素食且零結果", removeVegetarian: true, empty: true, wantStatus: http.StatusUnprocessableEntity},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Each condition-drift case starts independently; the production quota is
			// covered by quota_test.go rather than consumed across these eight cases.
			if _, err := pool.Exec(ctx, `delete from public.account_resource_usage where user_id = $1`, hostID); err != nil {
				t.Fatal(err)
			}
			if _, err := pool.Exec(ctx,
				`update public.rooms set status = 'lobby', cuisine_filter = $2 where id = $1`, roomID, tc.filterEnabled); err != nil {
				t.Fatal(err)
			}
			startDietary := `[]`
			if tc.removeVegetarian {
				startDietary = `["vegetarian"]`
			}
			if _, err := pool.Exec(ctx,
				`update public.room_members set cuisines = '["ramen"]', dietary = $3 where room_id = $1 and user_id = $2`,
				roomID, hostID, startDietary); err != nil {
				t.Fatal(err)
			}
			providerRestaurants := restaurants
			if tc.empty {
				providerRestaurants = nil
			}
			h := newTestAppWithProvider(t, pool, cuisineUpdateProvider{
				pool: pool, roomID: roomID, userID: hostID, restaurants: providerRestaurants,
				addVegetarian: tc.addVegetarian, removeVegetarian: tc.removeVegetarian,
			})
			w := postTestRequest(h, token, "/api/rooms/"+roomID+"/search", "")
			if w.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d: %s", w.Code, tc.wantStatus, w.Body.String())
			}
			if tc.wantStatus == http.StatusConflict && !strings.Contains(w.Body.String(), searchConditionsChangedMessage) {
				t.Fatalf("409 應回搜尋條件已變更：%s", w.Body.String())
			}
			if tc.empty && !tc.filterEnabled && !tc.addVegetarian && !strings.Contains(w.Body.String(), `"error":"no_restaurants_in_range"`) {
				t.Fatalf("過濾關閉的零結果應維持 no_restaurants_in_range：%s", w.Body.String())
			}
		})
	}
}

func TestSearchBouncesWhenRadiusGrowsDuringProviderCall(t *testing.T) {
	ctx := context.Background()
	pool := newTestPool(t, ctx)

	const (
		hostID  = "61616161-6161-6161-6161-616161616161"
		roomID  = "62626262-6262-6262-6262-626262626262"
		placeID = "radius-growth-race"
		message = "成員條件已於搜尋期間變更，請再按一次開始搜尋"
	)
	insertTestUser(t, ctx, pool, hostID, "radius-growth@test.dev")
	if _, err := pool.Exec(ctx, `insert into public.rooms
		(id, host_id, status, center_lat, center_lng)
		values ($1, $2, 'lobby', 25.0478, 121.5170)
		on conflict (id) do update set status = 'lobby'`, roomID, hostID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `insert into public.room_members
		(room_id, user_id, budget_max, cuisines, dietary, max_distance_m, transport)
		values ($1, $2, 500, '[]', '[]', 300, 'walking')
		on conflict (room_id, user_id) do update set max_distance_m = 300`, roomID, hostID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		pool.Exec(ctx, `delete from public.exposure_stats where user_id = $1`, hostID)
		pool.Exec(ctx, `delete from public.rooms where id = $1`, roomID)
		pool.Exec(ctx, `delete from public.restaurants where place_id = $1`, placeID)
	})

	provider := radiusGrowthProvider{pool: pool, roomID: roomID, userID: hostID, restaurants: []places.Restaurant{{
		PlaceID: placeID, Name: "搜尋半徑擴大測試餐廳", PriceLevel: 1,
		Lat: 25.0478, Lng: 121.5170, Hours: places.Daily([2]int{0, 1440}),
	}}}
	h := newTestAppWithProvider(t, pool, provider)
	w := postTestRequest(h, signHS256(t, "test-secret-test-secret-test-secret!", hostID), "/api/rooms/"+roomID+"/search", "")

	var body struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	var status string
	if err := pool.QueryRow(ctx, `select status from public.rooms where id = $1`, roomID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if w.Code != http.StatusConflict || body.Error != message || status != "lobby" {
		t.Fatalf("搜尋半徑變大時應回 409 並 rollback 回 lobby：status %d body %s room.status %q", w.Code, w.Body.String(), status)
	}
}

func TestSearchBouncesWhenMemberJoins(t *testing.T) {
	for _, tc := range []struct {
		name, hostID, roomID, joinerID, email string
		lat, lng                              float64
		fail                                  bool
	}{
		{"zero results", "63636363-6363-6363-6363-636363636363", "64646464-6464-6464-6464-646464646464", "65656565-6565-6565-6565-656565656565", "join-422", 25.0478, 121.5170, false},
		{"provider failure and cache miss", "66666666-6666-6666-6666-666666666666", "67676767-6767-6767-6767-676767676767", "68686868-6868-6868-6868-686868686868", "join-502", 22.6273, 120.3014, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			pool := newTestPool(t, ctx)

			hostID, roomID, joinerID := tc.hostID, tc.roomID, tc.joinerID
			for id, email := range map[string]string{hostID: tc.email + "-host@test.dev", joinerID: tc.email + "-guest@test.dev"} {
				insertTestUser(t, ctx, pool, id, email)
			}
			if _, err := pool.Exec(ctx, `insert into public.rooms
		(id, host_id, status, center_lat, center_lng)
		values ($1, $2, 'lobby', $3, $4)
		on conflict (id) do update set status = 'lobby', center_lat = excluded.center_lat, center_lng = excluded.center_lng`, roomID, hostID, tc.lat, tc.lng); err != nil {
				t.Fatal(err)
			}
			if _, err := pool.Exec(ctx, `insert into public.room_members
		(room_id, user_id, budget_max, cuisines, dietary, max_distance_m, transport)
		values ($1, $2, 500, '[]', '[]', 300, 'walking')
		on conflict (room_id, user_id) do update set max_distance_m = 300`, roomID, hostID); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				pool.Exec(ctx, `delete from public.exposure_stats where user_id in ($1, $2)`, hostID, joinerID)
				pool.Exec(ctx, `delete from public.rooms where id = $1`, roomID)
			})

			// 300 獨自搜尋 → 新成員 3000 加入後平均 1650，舊 envelope 不再是超集。
			provider := memberJoinProvider{pool: pool, roomID: roomID, userID: joinerID, distanceM: 3000, fail: tc.fail}
			h := newTestAppWithProvider(t, pool, provider)
			w := postTestRequest(h, signHS256(t, "test-secret-test-secret-test-secret!", hostID), "/api/rooms/"+roomID+"/search", "")

			var body struct {
				Error string `json:"error"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if w.Code != http.StatusConflict || body.Error != "成員條件已於搜尋期間變更，請再按一次開始搜尋" {
				t.Fatalf("新成員把平均半徑推大時應優先回 409：status %d body %s", w.Code, w.Body.String())
			}
			var status string
			if err := pool.QueryRow(ctx, `select status from public.rooms where id = $1`, roomID).Scan(&status); err != nil {
				t.Fatal(err)
			}
			if status != "lobby" {
				t.Fatalf("這條 409 走在凍結之前，房間必須還在 lobby：got %q", status)
			}
		})
	}
}

func TestSearchSingleFlightPerRoom(t *testing.T) {
	ctx := context.Background()
	pool := newTestPool(t, ctx)

	const (
		hostID  = "53535353-5353-5353-5353-535353535353"
		roomID  = "54545454-5454-5454-5454-545454545454"
		placeID = "single-flight-search"
	)
	insertTestUser(t, ctx, pool, hostID, "single-flight@test.dev")
	if _, err := pool.Exec(ctx, `insert into public.rooms
		(id, host_id, status, center_lat, center_lng)
		values ($1, $2, 'lobby', 25.0478, 121.5170)
		on conflict (id) do update set status = 'lobby'`, roomID, hostID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `insert into public.room_members
		(room_id, user_id, budget_max, cuisines, dietary, max_distance_m, transport)
		values ($1, $2, 500, '[]', '[]', 2000, 'walking')
		on conflict (room_id, user_id) do update set budget_max = 500, dietary = '[]'`, roomID, hostID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		pool.Exec(ctx, `delete from public.exposure_stats where user_id = $1`, hostID)
		pool.Exec(ctx, `delete from public.rooms where id = $1`, roomID)
		pool.Exec(ctx, `delete from public.restaurants where place_id = $1`, placeID)
	})

	provider := &blockingProvider{
		firstStarted: make(chan struct{}),
		releaseFirst: make(chan struct{}),
		restaurants: []places.Restaurant{{
			PlaceID: placeID, Name: "單航班餐廳", PriceLevel: 1,
			Lat: 25.0478, Lng: 121.5170, Hours: places.Daily([2]int{0, 1440}),
		}},
	}
	releaseFirst := func() {
		select {
		case <-provider.releaseFirst:
		default:
			close(provider.releaseFirst)
		}
	}
	defer releaseFirst()
	h := newTestAppWithProvider(t, pool, provider)
	token := signHS256(t, "test-secret-test-secret-test-secret!", hostID)
	responses := make(chan *httptest.ResponseRecorder, 2)
	do := func() {
		w := postTestRequest(h, token, "/api/rooms/"+roomID+"/search", "")
		responses <- w
	}

	go do()
	select {
	case <-provider.firstStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("第一個搜尋未進入 provider")
	}
	go do()
	var firstResponse *httptest.ResponseRecorder
	select {
	case firstResponse = <-responses:
	case <-time.After(5 * time.Second):
		t.Fatal("第二個搜尋未在第一個 provider call 阻塞期間回應")
	}
	releaseFirst()
	var secondResponse *httptest.ResponseRecorder
	select {
	case secondResponse = <-responses:
	case <-time.After(5 * time.Second):
		t.Fatal("第一個搜尋未在 provider 釋放後完成")
	}

	codes := []int{firstResponse.Code, secondResponse.Code}
	sort.Ints(codes)
	if codes[0] != http.StatusOK || codes[1] != http.StatusConflict {
		t.Fatalf("同房並發搜尋應一個 200、一個 409，got %v; bodies: %s | %s",
			codes, firstResponse.Body.String(), secondResponse.Body.String())
	}
	for _, response := range []*httptest.ResponseRecorder{firstResponse, secondResponse} {
		if response.Code == http.StatusConflict && !strings.Contains(response.Body.String(), "聚餐狀態已變更") {
			t.Fatalf("並發衝突應沿用房間狀態訊息，body %s", response.Body.String())
		}
	}
	if calls := provider.calls.Load(); calls != 1 {
		t.Fatalf("同房並發搜尋只能呼叫 provider 一次，got %d", calls)
	}
}

func TestSearchAndDrawHappyPathExposureBaseline(t *testing.T) {
	ctx := context.Background()
	pool := newTestPool(t, ctx)

	hostID := "11111111-1111-1111-1111-111111111111"
	roomID := "25252525-2525-2525-2525-252525252525"
	insertTestUser(t, ctx, pool, hostID, "host@test.dev")
	if _, err := pool.Exec(ctx, `delete from public.exposure_stats where user_id = $1`, hostID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx,
		`insert into public.rooms (id, host_id, status, center_lat, center_lng)
		 values ($1, $2, 'lobby', 25.0478, 121.5170)
		 on conflict (id) do update set status = 'lobby'`, roomID, hostID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx,
		`insert into public.room_members (room_id, user_id, budget_max, cuisines, max_distance_m, transport)
		 values ($1, $2, 500, '["japanese"]', 2000, 'walking') on conflict do nothing`,
		roomID, hostID); err != nil {
		t.Fatal(err)
	}
	// Reused host fixture: keep quota state independent of earlier test runs.
	if _, err := pool.Exec(ctx, `delete from account_resource_usage where user_id = $1`, hostID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		pool.Exec(ctx, `delete from public.dining_history where room_id = $1`, roomID)
		pool.Exec(ctx, `delete from public.dining_history where user_id = $1 and room_id is null`, hostID)
		pool.Exec(ctx, `delete from public.exposure_stats where user_id = $1`, hostID)
		pool.Exec(ctx, `delete from public.rooms where id = $1`, roomID)
	})

	h := newTestApp(t, pool)
	token := signHS256(t, "test-secret-test-secret-test-secret!", hostID)
	do := func(path string) *httptest.ResponseRecorder {
		w := postTestRequest(h, token, path, "")
		return w
	}

	w1 := do(fmt.Sprintf("/api/rooms/%s/search", roomID))
	if w1.Code != http.StatusOK {
		t.Fatalf("search: want 200 got %d body %s", w1.Code, w1.Body.String())
	}
	var sr struct {
		Kept []struct {
			RestaurantID string              `json:"restaurant_id"`
			Probability  float64             `json:"probability"`
			Trace        []engine.TraceEntry `json:"trace"`
		} `json:"kept"`
	}
	if err := json.Unmarshal(w1.Body.Bytes(), &sr); err != nil || len(sr.Kept) < 2 {
		t.Fatalf("baseline 行為測試至少需要 2 家 kept：%v %s", err, w1.Body.String())
	}
	oldID, newID := sr.Kept[0].RestaurantID, sr.Kept[1].RestaurantID
	// 在本房 search 寫入的 +1 之外，替 oldID 再加一次既有曝光；其餘候選仍只有本房的 +1。
	if _, err := pool.Exec(ctx, `update public.exposure_stats
		set recommended_count = recommended_count + 1
		where user_id = $1 and restaurant_id = $2`, hostID, oldID); err != nil {
		t.Fatal(err)
	}

	if w := do(fmt.Sprintf("/api/rooms/%s/search", roomID)); w.Code != http.StatusConflict {
		t.Fatalf("重複 search: want 409 got %d", w.Code)
	}
	if w := do("/api/rooms/" + roomID + "/start-voting"); w.Code != http.StatusOK {
		t.Fatalf("start-voting: want 200 got %d body %s", w.Code, w.Body.String())
	}
	vote := func(kind, op, restaurantID string) *httptest.ResponseRecorder {
		body := fmt.Sprintf(`{"restaurant_id":%q,"kind":%q,"op":%q}`, restaurantID, kind, op)
		req := httptest.NewRequest("POST", "/api/rooms/"+roomID+"/vote", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	// 第一次 rescore 將 search-kept 的新店暫時排除，迫使 room_candidates.status 改寫為 excluded。
	if w := vote("veto", "cast", newID); w.Code != http.StatusOK {
		t.Fatalf("first vote: want 200 got %d body %s", w.Code, w.Body.String())
	}
	// 第二次 rescore 收回否決、重新保留新店；baseline 必須仍記得它在 search 時確實計入曝光。
	voteW := vote("veto", "retract", newID)
	if voteW.Code != http.StatusOK {
		t.Fatalf("second vote: want 200 got %d body %s", voteW.Code, voteW.Body.String())
	}
	var vr struct {
		Kept []struct {
			RestaurantID string              `json:"restaurant_id"`
			Trace        []engine.TraceEntry `json:"trace"`
		} `json:"kept"`
	}
	if err := json.Unmarshal(voteW.Body.Bytes(), &vr); err != nil {
		t.Fatalf("vote 回應無法解析：%v %s", err, voteW.Body.String())
	}
	var newStoreTrace engine.TraceEntry
	foundNewStoreTrace := false
	for _, candidate := range vr.Kept {
		if candidate.RestaurantID != newID {
			continue
		}
		for _, entry := range candidate.Trace {
			if entry.Factor == "exposure" {
				newStoreTrace, foundNewStoreTrace = entry, true
			}
		}
	}
	if !foundNewStoreTrace || newStoreTrace.Mult != 1.1 || !strings.Contains(newStoreTrace.Reason, "新出現") {
		t.Fatalf("vote 應扣除本房 search +1 並保留新店加成，got %+v found=%v", newStoreTrace, foundNewStoreTrace)
	}

	w2 := do(fmt.Sprintf("/api/rooms/%s/draw", roomID))
	if w2.Code != http.StatusOK {
		t.Fatalf("draw: want 200 got %d body %s", w2.Code, w2.Body.String())
	}
	var dr struct {
		Winner string `json:"winner_restaurant_id"`
		Seed   string `json:"seed"`
	}
	if err := json.Unmarshal(w2.Body.Bytes(), &dr); err != nil || dr.Winner == "" || dr.Seed == "" {
		t.Fatalf("draw 回應不完整：%s", w2.Body.String())
	}
	if w := do(fmt.Sprintf("/api/rooms/%s/draw", roomID)); w.Code != http.StatusConflict {
		t.Fatalf("重複 draw: want 409 got %d", w.Code)
	}
}

func TestVotePreservesExcludedAtSearchExposureBaseline(t *testing.T) {
	ctx := context.Background()
	pool := newTestPool(t, ctx)

	const (
		hostID   = "14141414-1414-4141-8141-141414141414"
		roomID   = "15151515-1515-4151-8151-151515151515"
		targetID = "16161616-1616-4161-8161-161616161616"
		anchorID = "17171717-1717-4171-8171-171717171717"
	)
	if _, err := pool.Exec(ctx, `delete from public.rooms where id = $1`, roomID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `delete from auth.users where id = $1`, hostID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `delete from public.restaurants where id in ($1, $2)`, targetID, anchorID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `insert into auth.users (id, email)
		values ($1, 'baseline-r2@test.dev')`, hostID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `insert into public.rooms
		(id, host_id, status, center_lat, center_lng)
		values ($1, $2, 'voting', 25.0478, 121.5170)`, roomID, hostID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `insert into public.room_members
		(room_id, user_id, budget_max, cuisines, max_distance_m, transport)
		values ($1, $2, 500, '["japanese"]', 2000, 'walking')`, roomID, hostID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `insert into public.restaurants
		(id, place_id, name, cuisine_tags, price_level, lat, lng, opening_hours, source)
		values
			($1, 'baseline-r2-target', '搜尋時排除餐廳', '["japanese"]', 1, 25.0478, 121.5171,
			 '{"sun":[[0,1440]],"mon":[[0,1440]],"tue":[[0,1440]],"wed":[[0,1440]],"thu":[[0,1440]],"fri":[[0,1440]],"sat":[[0,1440]]}', 'google'),
			($2, 'baseline-r2-anchor', '歷史餐廳', '["japanese"]', 1, 25.0478, 121.5172,
			 '{"sun":[[0,1440]],"mon":[[0,1440]],"tue":[[0,1440]],"wed":[[0,1440]],"thu":[[0,1440]],"fri":[[0,1440]],"sat":[[0,1440]]}', 'google')`, targetID, anchorID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `insert into public.room_candidates
		(room_id, restaurant_id, status, probability, exclusion_reason, exposure_counted)
		values
			($1, $2, 'excluded', null, '搜尋時尚未符合條件', false),
			($1, $3, 'kept', 1, null, true)`, roomID, targetID, anchorID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `insert into public.exposure_stats
		(user_id, restaurant_id, recommended_count)
		values ($1, $2, 1), ($1, $3, 6)`, hostID, targetID, anchorID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		pool.Exec(ctx, `delete from public.rooms where id = $1`, roomID)
		pool.Exec(ctx, `delete from auth.users where id = $1`, hostID)
		pool.Exec(ctx, `delete from public.restaurants where id in ($1, $2)`, targetID, anchorID)
	})

	h := newTestApp(t, pool)
	token := signHS256(t, "test-secret-test-secret-test-secret!", hostID)
	vote := func(op string) *httptest.ResponseRecorder {
		body := fmt.Sprintf(`{"restaurant_id":%q,"kind":"up","op":%q}`, targetID, op)
		req := httptest.NewRequest("POST", "/api/rooms/"+roomID+"/vote", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	// 第一次 rescore 讓原本 excluded 的候選變 kept；第二次必須仍保留 exposure_counted=false。
	if w := vote("cast"); w.Code != http.StatusOK {
		t.Fatalf("first vote: want 200 got %d body %s", w.Code, w.Body.String())
	}
	second := vote("retract")
	if second.Code != http.StatusOK {
		t.Fatalf("second vote: want 200 got %d body %s", second.Code, second.Body.String())
	}
	var response struct {
		Kept []struct {
			RestaurantID string              `json:"restaurant_id"`
			Trace        []engine.TraceEntry `json:"trace"`
		} `json:"kept"`
	}
	if err := json.Unmarshal(second.Body.Bytes(), &response); err != nil {
		t.Fatalf("second vote 回應無法解析：%v %s", err, second.Body.String())
	}
	found := false
	for _, candidate := range response.Kept {
		if candidate.RestaurantID != targetID {
			continue
		}
		for _, entry := range candidate.Trace {
			if entry.Factor == "exposure" {
				found = true
				if entry.Mult != 1.0 || strings.Contains(entry.Reason, "新出現") {
					t.Fatalf("未在 search 計入曝光的候選不可扣 baseline：got %+v", entry)
				}
			}
		}
	}
	if !found {
		t.Fatal("target candidate 缺少 exposure trace")
	}
	var counted bool
	if err := pool.QueryRow(ctx, `select exposure_counted from public.room_candidates
		where room_id = $1 and restaurant_id = $2`, roomID, targetID).Scan(&counted); err != nil {
		t.Fatal(err)
	}
	if counted {
		t.Fatal("兩次 rescore 後 exposure_counted 不可由 false 變 true")
	}
}

func TestRateLimit429(t *testing.T) {
	h := rateLimit(newLimiterStore(weights.RateLimitPerSec, weights.RateLimitBurst),
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) }))
	last := 0
	for i := 0; i < weights.RateLimitBurst+1; i++ {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("POST", "/x", nil))
		last = w.Code
	}
	if last != http.StatusTooManyRequests {
		t.Fatalf("第 %d 個連發請求應 429，got %d", weights.RateLimitBurst+1, last)
	}
}

func TestSearchEdgeCases(t *testing.T) {
	for _, tc := range []struct {
		name, pathID             string
		stranger, cuisine, empty bool
		wantCode                 int
		wantKind, wantExcluded   string
		wantCache                bool
	}{
		{"non-host forbidden", "", true, false, false, 403, "", "", false},
		{"missing room", "66666666-6666-6666-6666-666666666666", true, false, false, 404, "", "", false},
		{"malformed room ID", "not-a-uuid", false, false, false, 404, "", "", false},
		{"budget exclusion deduplicates provider rows", "", false, false, false, 422, "no_candidates", "budget", true},
		{"cuisine exclusion", "", false, true, false, 422, "no_candidates", "cuisine", true},
		{"empty results", "", false, false, true, 422, "no_restaurants_in_range", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			pool := newTestPool(t, ctx)

			hostID := "33333333-3333-3333-3333-333333333333"
			strangerID := "44444444-4444-4444-4444-444444444444"
			roomID := "55555555-5555-5555-5555-555555555555"
			insertTestUser(t, ctx, pool, hostID, "host2@test.dev")
			if _, err := pool.Exec(ctx,
				`insert into public.rooms (id, host_id, status, center_lat, center_lng)
		 values ($1, $2, 'lobby', 25.0478, 121.5170)
		 on conflict (id) do update set status = 'lobby', cuisine_filter = false`, roomID, hostID); err != nil {
				t.Fatal(err)
			}
			// budget_max=100（最低合法偏好＝Google level 1）對上 level 4 餐廳 → 全數排除 → 422
			if _, err := pool.Exec(ctx,
				`insert into public.room_members (room_id, user_id, budget_max, cuisines, max_distance_m, transport)
		 values ($1, $2, 100, '["japanese"]', 2000, 'walking')
		 on conflict (room_id, user_id) do update set budget_max = 100`, roomID, hostID); err != nil {
				t.Fatal(err)
			}
			// Each test run owns a fresh account budget; production quotas remain durable.
			if _, err := pool.Exec(ctx, `delete from public.account_resource_usage where user_id=$1`, hostID); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				pool.Exec(context.Background(), `delete from public.rooms where id = $1`, roomID)
				pool.Exec(context.Background(), `delete from public.restaurants where place_id = 'mock-cache-persistence-422'`)
			})

			persistedPlaceID := "mock-cache-persistence-422"
			strictRestaurant := places.Restaurant{
				PlaceID: persistedPlaceID, Name: "零候選快取測試", PrimaryType: "restaurant", PriceLevel: 4,
				Lat: 25.0478, Lng: 121.5170, Hours: places.Daily([2]int{0, 1440}),
			}
			if _, err := pool.Exec(ctx, `delete from public.exposure_stats
		where restaurant_id in (select id from public.restaurants where place_id = $1)`, persistedPlaceID); err != nil {
				t.Fatal(err)
			}
			if _, err := pool.Exec(ctx, `delete from restaurants where place_id = $1`, persistedPlaceID); err != nil {
				t.Fatal(err)
			}

			provider := fixedProvider{strictRestaurant, strictRestaurant}
			if tc.cuisine {
				if _, err := pool.Exec(ctx, `update public.rooms set cuisine_filter=true where id=$1`, roomID); err != nil {
					t.Fatal(err)
				}
				if _, err := pool.Exec(ctx, `update public.room_members set budget_max=1600,cuisines='["ramen"]' where room_id=$1 and user_id=$2`, roomID, hostID); err != nil {
					t.Fatal(err)
				}
				strictRestaurant.Name = "台菜測試餐廳"
				strictRestaurant.CuisineTags = []string{"taiwanese"}
				provider = fixedProvider{strictRestaurant}
			}
			if tc.empty {
				provider = fixedProvider{}
			}
			h := newTestAppWithProvider(t, pool, provider)
			uid := hostID
			if tc.stranger {
				uid = strangerID
			}
			pathID := tc.pathID
			if pathID == "" {
				pathID = roomID
			}
			w := postTestRequest(h, signHS256(t, "test-secret-test-secret-test-secret!", uid), "/api/rooms/"+pathID+"/search", "")
			if w.Code != tc.wantCode {
				t.Fatalf("want %d got %d %s", tc.wantCode, w.Code, w.Body.String())
			}
			if tc.wantCode == 422 {
				var body struct {
					Error      string         `json:"error"`
					ExcludedBy map[string]int `json:"excluded_by"`
					Degraded   *bool          `json:"degraded"`
				}
				if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
					t.Fatal(err)
				}
				if body.Error != tc.wantKind || body.Degraded == nil || *body.Degraded {
					t.Fatalf("unexpected 422 contract: %s", w.Body.String())
				}
				if tc.wantExcluded != "" && body.ExcludedBy[tc.wantExcluded] != 1 {
					t.Fatalf("expected one %s exclusion: %s", tc.wantExcluded, w.Body.String())
				}
			}
			if tc.wantCache {
				var cached int
				if err := pool.QueryRow(ctx, `select count(*) from restaurants where place_id like 'mock-%'`).Scan(&cached); err != nil || cached == 0 {
					t.Fatalf("cache count=%d err=%v", cached, err)
				}
				var persisted bool
				if err := pool.QueryRow(ctx, `select exists(select 1 from restaurants where place_id=$1)`, persistedPlaceID).Scan(&persisted); err != nil || !persisted {
					t.Fatalf("provider row must survive rollback: %v err=%v", persisted, err)
				}
			}
			var status string
			if err := pool.QueryRow(ctx, `select status from public.rooms where id=$1`, roomID).Scan(&status); err != nil || status != "lobby" {
				t.Fatalf("room status=%q, want lobby: %v", status, err)
			}
		})
	}
}

func TestSearchFallsBackToCache(t *testing.T) {
	ctx := context.Background()
	pool := newTestPool(t, ctx)

	hostID := "21212121-2121-2121-2121-212121212121"
	roomID := "22222222-2222-2222-2222-222222222222"
	insertTestUser(t, ctx, pool, hostID, "fb@test.dev")
	if _, err := pool.Exec(ctx,
		`insert into public.rooms (id, host_id, status, center_lat, center_lng)
		 values ($1, $2, 'lobby', 25.0478, 121.5170)
		 on conflict (id) do update set status = 'lobby'`, roomID, hostID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx,
		`insert into public.room_members (room_id, user_id, budget_max, cuisines, max_distance_m, transport)
		 values ($1, $2, 500, '["japanese"]', 2000, 'walking') on conflict do nothing`,
		roomID, hostID); err != nil {
		t.Fatal(err)
	}
	// 先種一筆 30 天內的快取（mock 資料座標圈內）
	if _, err := pool.Exec(ctx, `
		insert into public.restaurants (place_id, name, primary_type, cuisine_tags, price_level, lat, lng, opening_hours, source, fetched_at)
		values ('cached-1', '快取餐廳', 'restaurant', '["japanese"]', 1, 25.0478, 121.5172,
		        '{"sun":[[0,1440]],"mon":[[0,1440]],"tue":[[0,1440]],"wed":[[0,1440]],"thu":[[0,1440]],"fri":[[0,1440]],"sat":[[0,1440]]}',
		        'google', now())
		on conflict (place_id) do update set primary_type = excluded.primary_type, fetched_at = now()`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		pool.Exec(ctx, `delete from public.exposure_stats where user_id = $1`, hostID)
		pool.Exec(ctx, `delete from public.rooms where id = $1`, roomID)
	})

	t.Setenv("SUPABASE_JWT_SECRET", "test-secret-test-secret-test-secret!")
	t.Setenv("SUPABASE_JWKS_URL", "")
	v, err := NewVerifier()
	if err != nil {
		t.Fatal(err)
	}
	h := buildRoutes(v, pool, failingProvider{}, failingWeather{}, newLimiterStore(1000, 1000))
	token := signHS256(t, "test-secret-test-secret-test-secret!", hostID)
	w := postTestRequest(h, token, "/api/rooms/"+roomID+"/search", "")
	if w.Code != http.StatusOK {
		t.Fatalf("有快取時應降級成功：want 200 got %d body %s", w.Code, w.Body.String())
	}
	var body struct {
		Degraded bool `json:"degraded"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || !body.Degraded {
		t.Fatalf("降級回應應含 degraded=true：%s", w.Body.String())
	}
}

func TestSearchRejectedAndClosedPlacesTombstoneCache(t *testing.T) {
	ctx := context.Background()
	pool := newTestPool(t, ctx)

	const (
		hostID          = "71717171-7171-7171-7171-717171717171"
		freshRoomID     = "72727272-7272-7272-7272-727272727272"
		fallbackRoomID  = "73737373-7373-7373-7373-737373737373"
		closedPlaceID   = "round12-closed-place"
		rejectedPlaceID = "round7-rejected-place"
		openPlaceID     = "round12-open-place"
	)
	insertTestUser(t, ctx, pool, hostID, "closed-cache@test.dev")
	if _, err := pool.Exec(ctx, `insert into public.rooms (id, host_id, status, center_lat, center_lng)
		values ($1, $3, 'lobby', 24.1988, 121.6543), ($2, $3, 'lobby', 24.1988, 121.6543)
		on conflict (id) do update set status = 'lobby', center_lat = excluded.center_lat,
			center_lng = excluded.center_lng`, freshRoomID, fallbackRoomID, hostID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `insert into public.room_members
		(room_id, user_id, budget_max, cuisines, max_distance_m, transport)
		values ($1, $3, 500, '[]', 2000, 'walking'), ($2, $3, 500, '[]', 2000, 'walking')
		on conflict (room_id, user_id) do update set budget_max = excluded.budget_max,
			cuisines = excluded.cuisines, max_distance_m = excluded.max_distance_m,
			transport = excluded.transport`, freshRoomID, fallbackRoomID, hostID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `insert into public.restaurants
		(place_id, name, primary_type, cuisine_tags, price_level, lat, lng, opening_hours, source, fetched_at)
		values ($1, '已歇業快取餐廳', 'restaurant', '[]', 1, 24.1988, 121.6543,
		'{"sun":[[0,1440]],"mon":[[0,1440]],"tue":[[0,1440]],"wed":[[0,1440]],"thu":[[0,1440]],"fri":[[0,1440]],"sat":[[0,1440]]}', 'google', now())
		on conflict (place_id) do update set primary_type = excluded.primary_type, fetched_at = now()`, closedPlaceID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `insert into public.restaurants
		(place_id, name, primary_type, cuisine_tags, price_level, lat, lng, opening_hours, source, fetched_at)
		values ($1, '主類型被拒絕的快取列', 'restaurant', '[]', 1, 24.1988, 121.6543,
		'{"sun":[[0,1440]],"mon":[[0,1440]],"tue":[[0,1440]],"wed":[[0,1440]],"thu":[[0,1440]],"fri":[[0,1440]],"sat":[[0,1440]]}', 'google', now())
		on conflict (place_id) do update set primary_type = excluded.primary_type, fetched_at = now()`, rejectedPlaceID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		pool.Exec(ctx, `delete from public.exposure_stats where user_id = $1`, hostID)
		pool.Exec(ctx, `delete from public.rooms where id in ($1, $2)`, freshRoomID, fallbackRoomID)
		pool.Exec(ctx, `delete from public.restaurants where place_id in ($1, $2, $3)`, closedPlaceID, rejectedPlaceID, openPlaceID)
	})

	var closedRestaurantID, rejectedRestaurantID string
	if err := pool.QueryRow(ctx, `select id from public.restaurants where place_id = $1`, closedPlaceID).
		Scan(&closedRestaurantID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `select id from public.restaurants where place_id = $1`, rejectedPlaceID).
		Scan(&rejectedRestaurantID); err != nil {
		t.Fatal(err)
	}
	open := places.Restaurant{
		PlaceID: openPlaceID, Name: "仍營業餐廳", PrimaryType: "restaurant", PriceLevel: 1,
		Lat: 24.1988, Lng: 121.6543, Hours: places.Daily([2]int{0, 1440}),
	}
	closed := places.Restaurant{
		PlaceID: closedPlaceID, Name: "已歇業快取餐廳", PrimaryType: "restaurant", PriceLevel: 1,
		Lat: 24.1988, Lng: 121.6543, Hours: places.Daily([2]int{0, 1440}), Closed: true,
	}
	token := signHS256(t, "test-secret-test-secret-test-secret!", hostID)
	doSearch := func(h http.Handler, roomID string) *httptest.ResponseRecorder {
		w := postTestRequest(h, token, "/api/rooms/"+roomID+"/search", "")
		return w
	}
	assertStaleAbsent := func(w *httptest.ResponseRecorder, degraded bool) {
		t.Helper()
		if w.Code != http.StatusOK {
			t.Fatalf("search: want 200 got %d body %s", w.Code, w.Body.String())
		}
		var body struct {
			Kept []struct {
				RestaurantID string `json:"restaurant_id"`
			} `json:"kept"`
			Degraded bool `json:"degraded"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode search response: %v body %s", err, w.Body.String())
		}
		if body.Degraded != degraded {
			t.Fatalf("degraded = %v, want %v body %s", body.Degraded, degraded, w.Body.String())
		}
		staleRestaurantIDs := map[string]bool{closedRestaurantID: true, rejectedRestaurantID: true}
		for _, kept := range body.Kept {
			if staleRestaurantIDs[kept.RestaurantID] {
				t.Fatalf("stale restaurant %s must be absent: %s", kept.RestaurantID, w.Body.String())
			}
		}
	}

	provider := resultProvider{result: places.PlacesSearchResult{
		Restaurants:      []places.Restaurant{closed, open},
		RejectedPlaceIDs: []string{rejectedPlaceID},
	}}
	assertStaleAbsent(doSearch(newTestAppWithProvider(t, pool, provider), freshRoomID), false)
	for _, placeID := range []string{closedPlaceID, rejectedPlaceID} {
		var fetchedAt time.Time
		if err := pool.QueryRow(ctx, `select fetched_at from public.restaurants where place_id = $1`, placeID).
			Scan(&fetchedAt); err != nil {
			t.Fatal(err)
		}
		if !fetchedAt.Before(time.Now().Add(-30 * 24 * time.Hour)) {
			t.Fatalf("stale restaurant %s fetched_at must be older than 30 days, got %s", placeID, fetchedAt)
		}
	}

	assertStaleAbsent(doSearch(newTestAppWithProvider(t, pool, failingProvider{}), fallbackRoomID), true)
}

func TestSearchDiscardedClosedPlaceTombstonesCache(t *testing.T) {
	ctx := context.Background()
	pool := newTestPool(t, ctx)

	const (
		hostID           = "d1414141-4141-4141-8141-414141414141"
		roomID           = "d2424242-4242-4242-8242-424242424242"
		discardedPlaceID = "round14-handler-discarded-closed"
		openPlaceID      = "round14-handler-open"
	)
	insertTestUser(t, ctx, pool, hostID, "discarded-closed-handler@test.dev")
	if _, err := pool.Exec(ctx, `insert into public.rooms (id, host_id, status, center_lat, center_lng)
		values ($1, $2, 'lobby', 24.1988, 121.6543)
		on conflict (id) do update set status = 'lobby', center_lat = excluded.center_lat, center_lng = excluded.center_lng`, roomID, hostID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `insert into public.room_members
		(room_id, user_id, budget_max, cuisines, max_distance_m, transport)
		values ($1, $2, 500, '[]', 2000, 'walking')
		on conflict (room_id, user_id) do update set budget_max = excluded.budget_max,
			cuisines = excluded.cuisines, max_distance_m = excluded.max_distance_m, transport = excluded.transport`, roomID, hostID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		pool.Exec(ctx, `delete from public.exposure_stats where user_id = $1`, hostID)
		pool.Exec(ctx, `delete from public.rooms where id = $1`, roomID)
		pool.Exec(ctx, `delete from public.restaurants where place_id in ($1, $2)`, discardedPlaceID, openPlaceID)
		pool.Exec(ctx, `delete from auth.users where id = $1`, hostID)
	})

	discarded := []places.Restaurant{{
		PlaceID: discardedPlaceID, Name: "連鎖去重落選歇業分店", PrimaryType: "restaurant", PriceLevel: 1,
		Lat: 24.1988, Lng: 121.6543, Hours: places.Daily([2]int{0, 1440}),
	}}
	txCache, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := UpsertRestaurants(ctx, txCache, discarded, "google"); err != nil {
		_ = txCache.Rollback(ctx)
		t.Fatal(err)
	}
	if err := txCache.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	provider := resultProvider{result: places.PlacesSearchResult{
		Restaurants: []places.Restaurant{{
			PlaceID: openPlaceID, Name: "仍營業餐廳", PrimaryType: "restaurant", PriceLevel: 1,
			Lat: 24.1988, Lng: 121.6543, Hours: places.Daily([2]int{0, 1440}),
		}},
		DiscardedClosedPlaceIDs: []string{discardedPlaceID},
	}}
	r := httptest.NewRequest("POST", "/api/rooms/"+roomID+"/search", nil)
	r.Header.Set("Authorization", "Bearer "+signHS256(t, "test-secret-test-secret-test-secret!", hostID))
	w := httptest.NewRecorder()
	newTestAppWithProvider(t, pool, provider).ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("search: want 200 got %d body %s", w.Code, w.Body.String())
	}
	var fetchedAt time.Time
	if err := pool.QueryRow(ctx, `select fetched_at from public.restaurants where place_id = $1`, discardedPlaceID).Scan(&fetchedAt); err != nil {
		t.Fatal(err)
	}
	if !fetchedAt.Before(time.Now().Add(-30 * 24 * time.Hour)) {
		t.Fatalf("discarded closed restaurant fetched_at must be older than 30 days, got %s", fetchedAt)
	}
}

func TestSearchFallbackAllExcludedIncludesDegraded(t *testing.T) {
	ctx := context.Background()
	pool := newTestPool(t, ctx)

	const (
		hostID  = "31313131-3131-3131-3131-313131313131"
		roomID  = "32323232-3232-3232-3232-323232323232"
		placeID = "cached-degraded-excluded"
	)
	insertTestUser(t, ctx, pool, hostID, "degraded-422@test.dev")
	if _, err := pool.Exec(ctx, `insert into public.rooms (id, host_id, status, center_lat, center_lng)
		values ($1, $2, 'lobby', 23.9911, 121.6112)
		on conflict (id) do update set status = 'lobby'`, roomID, hostID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `insert into public.room_members
		(room_id, user_id, budget_max, cuisines, max_distance_m, transport)
		values ($1, $2, 100, '[]', 2000, 'walking') on conflict do nothing`, roomID, hostID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `insert into public.restaurants
		(place_id, name, primary_type, cuisine_tags, price_level, lat, lng, opening_hours, source, fetched_at)
		values ($1, '降級全排除快取', 'restaurant', '[]', 4, 23.9911, 121.6112,
		'{"sun":[[0,1440]],"mon":[[0,1440]],"tue":[[0,1440]],"wed":[[0,1440]],"thu":[[0,1440]],"fri":[[0,1440]],"sat":[[0,1440]]}', 'google', now())
		on conflict (place_id) do update set primary_type = excluded.primary_type, fetched_at = now()`, placeID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		pool.Exec(ctx, `delete from public.restaurants where place_id = $1`, placeID)
		pool.Exec(ctx, `delete from public.rooms where id = $1`, roomID)
	})

	h := newTestAppWithProvider(t, pool, failingProvider{})
	w := postTestRequest(h, signHS256(t, "test-secret-test-secret-test-secret!", hostID), "/api/rooms/"+roomID+"/search", "")
	var body struct {
		Error    string `json:"error"`
		Degraded bool   `json:"degraded"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil ||
		w.Code != http.StatusUnprocessableEntity || body.Error != "no_candidates" || !body.Degraded {
		t.Fatalf("降級全排除應回 422 degraded=true：status %d body %s", w.Code, w.Body.String())
	}
}

// PR #18 codex review：422 帶回的檢索失敗只能是嚴格禁忌詞。菜系支線失敗照 spec §7 容忍
// 不降級，混進來會讓前端為一個可容忍的失敗改口叫人重試。兩條 422 都要帶——檢索掛掉時
// 「附近沒餐廳」同樣可能只是結果不完整，而不是這區真的沒有。
func TestSearchUnfulfilledDietaryTermsInBoth422Paths(t *testing.T) {
	for _, tc := range []struct {
		name      string
		result    places.PlacesSearchResult
		wantKind  string
		wantTerms []string
	}{
		{"all excluded", places.PlacesSearchResult{Restaurants: []places.Restaurant{{
			PlaceID: "unfulfilled-dietary-excluded", Name: "全被預算排除", PrimaryType: "restaurant",
			CuisineTags: []string{}, PriceLevel: 4, Lat: 23.9911, Lng: 121.6112, Hours: places.Daily([2]int{0, 1440}), Rating: 4,
		}}, UnfulfilledTerms: []string{"dessert", "vegetarian"}}, "no_candidates", []string{"vegetarian"}},
		{"no restaurants", places.PlacesSearchResult{UnfulfilledTerms: []string{"dessert", "vegetarian"}}, "no_restaurants_in_range", []string{"vegetarian"}},
		{"no failed branches serializes empty array", places.PlacesSearchResult{}, "no_restaurants_in_range", []string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			pool := newTestPool(t, ctx)

			const (
				hostID  = "3a3a3a3a-3a3a-3a3a-3a3a-3a3a3a3a3a3a"
				roomID  = "3b3b3b3b-3b3b-3b3b-3b3b-3b3b3b3b3b3b"
				placeID = "unfulfilled-dietary-excluded"
			)
			insertTestUser(t, ctx, pool, hostID, "unfulfilled@test.dev")
			if _, err := pool.Exec(ctx, `insert into public.rooms (id, host_id, status, center_lat, center_lng)
		values ($1, $2, 'lobby', 23.9911, 121.6112)
		on conflict (id) do update set status = 'lobby'`, roomID, hostID); err != nil {
				t.Fatal(err)
			}
			// budget_max=100（Google level 1）對上 level 4 的餐廳，必被 kind "budget" 排除 → 走 no_candidates 那條 422。
			if _, err := pool.Exec(ctx, `insert into public.room_members
		(room_id, user_id, budget_max, cuisines, max_distance_m, transport)
		values ($1, $2, 100, '[]', 2000, 'walking')
		on conflict (room_id, user_id) do update set budget_max = excluded.budget_max,
			cuisines = excluded.cuisines, max_distance_m = excluded.max_distance_m`,
				roomID, hostID); err != nil {
				t.Fatal(err)
			}
			// Each test run owns a fresh account budget; production quotas remain durable.
			if _, err := pool.Exec(ctx, `delete from public.account_resource_usage where user_id=$1`, hostID); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				pool.Exec(ctx, `delete from public.restaurants where place_id = $1`, placeID)
				pool.Exec(ctx, `delete from public.rooms where id = $1`, roomID)
			})

			h := newTestAppWithProvider(t, pool, resultProvider{result: tc.result})
			w := postTestRequest(h, signHS256(t, "test-secret-test-secret-test-secret!", hostID), "/api/rooms/"+roomID+"/search", "")
			var body struct {
				Error       string   `json:"error"`
				Unfulfilled []string `json:"unfulfilled_dietary_terms"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
				t.Fatalf("response is not JSON: %d %s", w.Code, w.Body.String())
			}
			if w.Code != http.StatusUnprocessableEntity || body.Error != tc.wantKind || body.Unfulfilled == nil || !slices.Equal(body.Unfulfilled, tc.wantTerms) {
				t.Fatalf("status=%d error=%q terms=%v, want 422 %q %v", w.Code, body.Error, body.Unfulfilled, tc.wantKind, tc.wantTerms)
			}
		})
	}
}

func TestSearchNoCacheReturns502(t *testing.T) {
	ctx := context.Background()
	pool := newTestPool(t, ctx)

	hostID := "23232323-2323-2323-2323-232323232323"
	roomID := "24242424-2424-2424-2424-242424242424"
	insertTestUser(t, ctx, pool, hostID, "nc@test.dev")
	// 快取圈外的座標（高雄）→ 30 天內快取為空
	if _, err := pool.Exec(ctx, `insert into public.rooms (id, host_id, status, center_lat, center_lng)
		values ($1, $2, 'lobby', 22.6273, 120.3014)
		on conflict (id) do update set status = 'lobby'`, roomID, hostID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx,
		`insert into public.room_members (room_id, user_id) values ($1, $2) on conflict do nothing`,
		roomID, hostID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pool.Exec(ctx, `delete from public.rooms where id = $1`, roomID) })

	t.Setenv("SUPABASE_JWT_SECRET", "test-secret-test-secret-test-secret!")
	t.Setenv("SUPABASE_JWKS_URL", "")
	v, err := NewVerifier()
	if err != nil {
		t.Fatal(err)
	}
	h := buildRoutes(v, pool, failingProvider{}, failingWeather{}, newLimiterStore(1000, 1000))
	w := postTestRequest(h, signHS256(t, "test-secret-test-secret-test-secret!", hostID), "/api/rooms/"+roomID+"/search", "")
	if w.Code != http.StatusBadGateway {
		t.Fatalf("無快取時 want 502 got %d body %s", w.Code, w.Body.String())
	}
}

// 發起時沒帶出發點（20261105000100）：搜尋要在預留額度、打 provider 之前擋下。
// failingProvider 若被呼叫會走 502，所以 409 才代表守衛生效；額度列沒被建出來代表沒預留額度。
func TestSearchRequiresDeparturePoint(t *testing.T) {
	ctx := context.Background()
	pool := newTestPool(t, ctx)

	hostID := "c1050000-0000-4000-8000-0000000000b1"
	roomID := "c1050000-0000-4000-8000-0000000000b2"
	insertTestUser(t, ctx, pool, hostID, "no-departure-b1@test.dev")
	if _, err := pool.Exec(ctx, `delete from public.account_resource_usage where user_id = $1`, hostID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `insert into public.rooms (id, host_id, status) values ($1, $2, 'lobby')
		on conflict (id) do update set status = 'lobby', center_lat = null, center_lng = null`, roomID, hostID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx,
		`insert into public.room_members (room_id, user_id) values ($1, $2) on conflict do nothing`,
		roomID, hostID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pool.Exec(ctx, `delete from public.rooms where id = $1`, roomID) })

	t.Setenv("SUPABASE_JWT_SECRET", "test-secret-test-secret-test-secret!")
	t.Setenv("SUPABASE_JWKS_URL", "")
	v, err := NewVerifier()
	if err != nil {
		t.Fatal(err)
	}
	h := buildRoutes(v, pool, failingProvider{}, failingWeather{}, newLimiterStore(1000, 1000))
	w := postTestRequest(h, signHS256(t, "test-secret-test-secret-test-secret!", hostID), "/api/rooms/"+roomID+"/search", "")
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "請先選擇用餐地點") {
		t.Fatalf("沒有出發點時 want 409 請先選擇用餐地點 got %d body %s", w.Code, w.Body.String())
	}
	var reserved bool
	if err := pool.QueryRow(ctx, `select exists(select 1 from public.account_resource_usage where user_id = $1)`, hostID).
		Scan(&reserved); err != nil {
		t.Fatal(err)
	}
	if reserved {
		t.Fatal("沒有出發點的搜尋不該預留搜尋額度")
	}
}

func TestGoogleSearchDoesNotFallbackToMockCache(t *testing.T) {
	ctx := context.Background()
	pool := newTestPool(t, ctx)

	const (
		hostID  = "41414141-4141-4141-4141-414141414141"
		roomID  = "42424242-4242-4242-4242-424242424242"
		placeID = "mock-google-fallback-only"
		// 交叉案例：place_id 不帶 mock- 前綴，出身只寫在 source 欄。
		crossPlaceID = "sourced-mock-no-prefix"
	)
	insertTestUser(t, ctx, pool, hostID, "google-cache@test.dev")
	if _, err := pool.Exec(ctx, `insert into public.rooms (id, host_id, status, center_lat, center_lng)
		values ($1, $2, 'lobby', 23.5685, 119.5660)
		on conflict (id) do update set status = 'lobby'`, roomID, hostID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `insert into public.room_members
		(room_id, user_id, budget_max, cuisines, max_distance_m, transport)
		values ($1, $2, 500, '[]', 2000, 'walking') on conflict do nothing`, roomID, hostID); err != nil {
		t.Fatal(err)
	}
	// source='mock' 需顯式指定：0013 後過濾依 source 欄而非 place_id 前綴，
	// 本列模擬的正是 mock provider 寫入的快取。
	if _, err := pool.Exec(ctx, `insert into public.restaurants
		(place_id, name, primary_type, cuisine_tags, price_level, lat, lng, opening_hours, source, fetched_at)
		values ($1, '不可供 Google 使用的 mock 快取', 'restaurant', '[]', 1, 23.5685, 119.5660,
		'{"sun":[[0,1440]],"mon":[[0,1440]],"tue":[[0,1440]],"wed":[[0,1440]],"thu":[[0,1440]],"fri":[[0,1440]],"sat":[[0,1440]]}', 'mock', now())
		on conflict (place_id) do update set primary_type = excluded.primary_type, source = excluded.source, fetched_at = now()`, placeID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `insert into public.restaurants
		(place_id, name, primary_type, cuisine_tags, price_level, lat, lng, opening_hours, source, fetched_at)
		values ($1, '前綴不像 mock 的 mock 快取', 'restaurant', '[]', 1, 23.5685, 119.5660,
		'{"sun":[[0,1440]],"mon":[[0,1440]],"tue":[[0,1440]],"wed":[[0,1440]],"thu":[[0,1440]],"fri":[[0,1440]],"sat":[[0,1440]]}', 'mock', now())
		on conflict (place_id) do update set primary_type = excluded.primary_type, source = excluded.source, fetched_at = now()`, crossPlaceID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		pool.Exec(ctx, `delete from public.restaurants where place_id = any($1)`,
			[]string{placeID, crossPlaceID})
		pool.Exec(ctx, `delete from public.rooms where id = $1`, roomID)
	})
	nearbyCache, err := LoadCachedRestaurants(ctx, pool, 23.5685, 119.5660, 2000, false)
	seeded := map[string]bool{}
	for _, r := range nearbyCache {
		seeded[r.PlaceID] = true
	}
	if err != nil || len(nearbyCache) != 2 || !seeded[placeID] || !seeded[crossPlaceID] {
		t.Fatalf("test precondition requires only the two fresh mock cache rows nearby: got %+v err %v", nearbyCache, err)
	}
	// 出身只認 source 欄：前綴看不出是 mock 的那列同樣要被擋掉，
	// 否則 place_id 前綴 sniff 復辟時這條回歸線會失效。
	googleOnly, err := LoadCachedRestaurants(ctx, pool, 23.5685, 119.5660, 2000, true)
	if err != nil || len(googleOnly) != 0 {
		t.Fatalf("excludeMock 必須排除所有 source='mock' 的列（含非 mock- 前綴者）：got %+v err %v", googleOnly, err)
	}

	var attempts atomic.Int32
	deadGoogle := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		attempts.Add(1)
		http.Error(w, "simulated Google outage", http.StatusInternalServerError)
	}))
	t.Cleanup(deadGoogle.Close)
	h := newTestAppWithProvider(t, pool, places.NewGooglePlacesProvider("k", deadGoogle.URL))
	w := postTestRequest(h, signHS256(t, "test-secret-test-secret-test-secret!", hostID), "/api/rooms/"+roomID+"/search", "")
	if w.Code != http.StatusBadGateway {
		t.Fatalf("Google fallback must refuse mock cache: want 502 got %d body %s", w.Code, w.Body.String())
	}
	if got := attempts.Load(); got != 2 {
		t.Fatalf("Google provider must retry once before fallback: want 2 attempts got %d", got)
	}
}

func TestSearchDrawRecordsHistory(t *testing.T) {
	ctx := context.Background()
	pool := newTestPool(t, ctx)

	hostID := "77777777-7777-7777-7777-777777777777"
	roomID := "88888888-8888-8888-8888-888888888888"
	insertTestUser(t, ctx, pool, hostID, "hist@test.dev")
	if _, err := pool.Exec(ctx,
		`insert into public.rooms (id, host_id, status, center_lat, center_lng)
		 values ($1, $2, 'lobby', 25.0478, 121.5170)
		 on conflict (id) do update set status = 'lobby'`, roomID, hostID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx,
		`insert into public.room_members (room_id, user_id, budget_max, cuisines, max_distance_m, transport)
		 values ($1, $2, 500, '["japanese"]', 2000, 'walking') on conflict do nothing`,
		roomID, hostID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		pool.Exec(ctx, `delete from public.dining_history where room_id = $1`, roomID)
		pool.Exec(ctx, `delete from public.exposure_stats where user_id = $1`, hostID)
		pool.Exec(ctx, `delete from public.rooms where id = $1`, roomID)
	})

	h := newTestApp(t, pool)
	token := signHS256(t, "test-secret-test-secret-test-secret!", hostID)
	do := func(path string) *httptest.ResponseRecorder {
		w := postTestRequest(h, token, path, "")
		return w
	}

	if w := do("/api/rooms/" + roomID + "/search"); w.Code != http.StatusOK {
		t.Fatalf("search: want 200 got %d body %s", w.Code, w.Body.String())
	}
	var recommended int
	if err := pool.QueryRow(ctx,
		`select count(*) from public.exposure_stats
		 where user_id = $1 and recommended_count > 0`, hostID).Scan(&recommended); err != nil {
		t.Fatal(err)
	}
	if recommended == 0 {
		t.Fatal("search 後 exposure_stats.recommended_count 應有紀錄")
	}
	if w := do("/api/rooms/" + roomID + "/start-voting"); w.Code != http.StatusOK {
		t.Fatalf("start-voting: want 200 got %d body %s", w.Code, w.Body.String())
	}

	drawResponse := do("/api/rooms/" + roomID + "/draw")
	if drawResponse.Code != http.StatusOK {
		t.Fatalf("draw: want 200 got %d body %s", drawResponse.Code, drawResponse.Body.String())
	}
	var histCount, prefHitCount, chosenCount int
	if err := pool.QueryRow(ctx, `select count(*) from public.dining_history where room_id=$1`, roomID).Scan(&histCount); err != nil {
		t.Fatal(err)
	}
	if histCount != 0 {
		t.Fatalf("待確認抽選不得寫同席紀錄，got %d", histCount)
	}
	version := responseVersion(t, drawResponse)
	confirm := pendingPost(t, h, hostID, "/api/rooms/"+roomID+"/confirm", fmt.Sprintf(`{"version":%d}`, version))
	if confirm.Code != http.StatusOK {
		t.Fatalf("confirm: want 200 got %d body %s", confirm.Code, confirm.Body.String())
	}
	if err := pool.QueryRow(ctx,
		`select count(*), count(pref_hit) from public.dining_history where room_id = $1 and user_id = $2`,
		roomID, hostID).Scan(&histCount, &prefHitCount); err != nil {
		t.Fatal(err)
	}
	if histCount != 1 {
		t.Fatalf("confirm 後每位成員應有 1 筆同席紀錄，got %d", histCount)
	}
	if prefHitCount != 1 {
		t.Fatalf("有偏好成員的同席紀錄應寫入 pref_hit，got %d", prefHitCount)
	}
	if err := pool.QueryRow(ctx,
		`select count(*) from public.exposure_stats
		 where user_id = $1 and chosen_count > 0 and last_chosen_at is not null`,
		hostID).Scan(&chosenCount); err != nil {
		t.Fatal(err)
	}
	if chosenCount != 1 {
		t.Fatalf("confirm 後 winner 的 chosen_count 應 +1，got %d", chosenCount)
	}
}

func TestLoadRecencyBuckets(t *testing.T) {
	ctx := context.Background()
	pool := newTestPool(t, ctx)

	u1 := "99999999-9999-9999-9999-999999999999"
	u2 := "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	u3 := "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"
	r1 := "cccccccc-cccc-cccc-cccc-cccccccccccc"
	roomIDs := []string{
		"dddddddd-dddd-dddd-dddd-dddddddddddd",
		"eeeeeeee-eeee-eeee-eeee-eeeeeeeeeeee",
		"ffffffff-ffff-ffff-ffff-ffffffffffff",
		"12121212-1212-1212-1212-121212121212",
	}

	if _, err := pool.Exec(ctx, `
		insert into auth.users (id, email) values
		  ($1, 'recency-u1@test.dev'),
		  ($2, 'recency-u2@test.dev'),
		  ($3, 'recency-u3@test.dev')
		on conflict do nothing`, u1, u2, u3); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		insert into public.restaurants (id, place_id, name, lat, lng, source)
		values ($1, 'recency-r1', 'Recency R1', 25.0478, 121.5170, 'google')
		on conflict (id) do nothing`, r1); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		insert into public.rooms (id, host_id, status) values
		  ($1, $5, 'decided'),
		  ($2, $5, 'decided'),
		  ($3, $5, 'decided'),
		  ($4, $5, 'decided')
		on conflict (id) do nothing`, roomIDs[0], roomIDs[1], roomIDs[2], roomIDs[3], u1); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		pool.Exec(ctx, `delete from public.dining_history where room_id = any($1::uuid[])`, roomIDs)
		pool.Exec(ctx, `delete from public.rooms where id = any($1::uuid[])`, roomIDs)
		pool.Exec(ctx, `delete from public.restaurants where id = $1`, r1)
		pool.Exec(ctx, `delete from auth.users where id = any($1::uuid[])`, []string{u1, u2, u3})
	})

	if _, err := pool.Exec(ctx, `
		insert into public.dining_history (user_id, restaurant_id, room_id, decided_at) values
		  ($1, $4, $5, now() - interval '10 days'),
		  ($2, $4, $6, now() - interval '20 days'),
		  ($3, $4, $7, now() - interval '40 days'),
		  ($1, $4, $8, now() - interval '25 days')`,
		u1, u2, u3, r1, roomIDs[0], roomIDs[1], roomIDs[2], roomIDs[3]); err != nil {
		t.Fatal(err)
	}

	got, err := LoadRecency(ctx, pool, []string{u1, u2, u3}, []string{r1})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[r1].Fresh != 1 || got[r1].Fading != 1 {
		t.Fatalf("LoadRecency = %#v, want map[%s:{Fresh:1 Fading:1}]", got, r1)
	}
}

func TestVotingFlow(t *testing.T) {
	ctx := context.Background()
	pool := newTestPool(t, ctx)

	hostID := "71717171-7171-7171-7171-717171717171"
	memberID := "72727272-7272-7272-7272-727272727272"
	strangerID := "73737373-7373-7373-7373-737373737373"
	roomID := "74747474-7474-7474-7474-747474747474"
	if _, err := pool.Exec(ctx, `
		insert into auth.users (id, email) values
		  ($1, 'vhost@test.dev'), ($2, 'vmember@test.dev'), ($3, 'vstranger@test.dev')
		on conflict do nothing`, hostID, memberID, strangerID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx,
		`insert into public.rooms (id, host_id, status, center_lat, center_lng)
		 values ($1, $2, 'lobby', 25.0478, 121.5170)
		 on conflict (id) do update set status = 'lobby'`, roomID, hostID); err != nil {
		t.Fatal(err)
	}
	for _, uid := range []string{hostID, memberID} {
		ready := uid == memberID
		if _, err := pool.Exec(ctx,
			`insert into public.room_members (room_id, user_id, budget_max, cuisines, max_distance_m, transport, ready)
			 values ($1, $2, 500, '["japanese"]', 2000, 'walking', $3)
			 on conflict (room_id, user_id) do update set ready = excluded.ready`,
			roomID, uid, ready); err != nil {
			t.Fatal(err)
		}
	}
	// Each test run owns a fresh account budget; production quotas remain durable.
	if _, err := pool.Exec(ctx, `delete from public.account_resource_usage where user_id=$1`, hostID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		pool.Exec(ctx, `delete from public.dining_history where room_id = $1`, roomID)
		pool.Exec(ctx, `delete from public.exposure_stats where user_id in ($1, $2)`, hostID, memberID)
		pool.Exec(ctx, `delete from public.rooms where id = $1`, roomID)
	})

	h := newTestApp(t, pool)
	do := func(uid, path, body string) *httptest.ResponseRecorder {
		var rd io.Reader
		if body != "" {
			rd = strings.NewReader(body)
		}
		r := httptest.NewRequest("POST", path, rd)
		r.Header.Set("Authorization", "Bearer "+signHS256(t, "test-secret-test-secret-test-secret!", uid))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	vote := func(uid, rid, kind, op string) *httptest.ResponseRecorder {
		return do(uid, "/api/rooms/"+roomID+"/vote",
			fmt.Sprintf(`{"restaurant_id":%q,"kind":%q,"op":%q}`, rid, kind, op))
	}
	myVotes := func(kind string) int {
		var n int
		if err := pool.QueryRow(ctx, `select count(*) from public.votes
			where room_id = $1 and user_id = $2 and kind = $3`,
			roomID, memberID, kind).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	// vote 在 voting 前不可用；start-voting 僅房主
	if w := do(hostID, "/api/rooms/"+roomID+"/search", ""); w.Code != http.StatusOK {
		t.Fatalf("search: %d %s", w.Code, w.Body.String())
	}
	// 只取 kept：excluded 列無 weight_breakdown，且 uuid 排序在每次 reset 間隨機
	var cands []string
	rows, err := pool.Query(ctx, `select restaurant_id from public.room_candidates
		where room_id = $1 and status = 'kept' order by restaurant_id`, roomID)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		cands = append(cands, id)
	}
	rows.Close()
	if len(cands) < 3 {
		t.Fatalf("測試需要至少 3 家候選，got %d", len(cands))
	}
	if w := vote(memberID, cands[0], "up", "cast"); w.Code != http.StatusConflict {
		t.Fatalf("candidates 階段 vote: want 409 got %d", w.Code)
	}
	if w := do(memberID, "/api/rooms/"+roomID+"/start-voting", ""); w.Code != http.StatusForbidden {
		t.Fatalf("非房主 start-voting: want 403 got %d", w.Code)
	}
	if w := do(hostID, "/api/rooms/"+roomID+"/start-voting", ""); w.Code != http.StatusOK {
		t.Fatalf("start-voting: %d %s", w.Code, w.Body.String())
	}
	if w := do(hostID, "/api/rooms/"+roomID+"/start-voting", ""); w.Code != http.StatusConflict {
		t.Fatalf("重複 start-voting: want 409 got %d", w.Code)
	}
	if w := do(memberID, "/api/rooms/"+roomID+"/vote", fmt.Sprintf(
		`{"restaurant_id":%q,"kind":"up","op":"cast","padding":%q}`,
		cands[0], strings.Repeat("x", 1<<10))); w.Code < 400 || w.Code >= 500 {
		t.Fatalf("超過 1KB 的 vote body: want 4xx got %d", w.Code)
	}

	// cast up：成功 + 冪等（重複 cast 不變）；trace 出現投票因素
	if w := vote(memberID, cands[0], "up", "cast"); w.Code != http.StatusOK {
		t.Fatalf("vote up: %d %s", w.Code, w.Body.String())
	}
	if w := vote(memberID, cands[0], "up", "cast"); w.Code != http.StatusOK || myVotes("up") != 1 {
		t.Fatalf("重複 cast 應冪等：%d，up=%d", w.Code, myVotes("up"))
	}
	var trace string
	if err := pool.QueryRow(ctx,
		`select weight_breakdown::text from public.room_candidates
		 where room_id = $1 and restaurant_id = $2`, roomID, cands[0]).Scan(&trace); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(trace, `"votes"`) || !strings.Contains(trace, "1 張贊成票") {
		t.Fatalf("vote 後 trace 應含投票因素：%s", trace)
	}

	// 同店可同時保留 up 與 veto；回應含剩餘否決額度。
	wv := vote(memberID, cands[0], "veto", "cast")
	if wv.Code != http.StatusOK {
		t.Fatalf("veto: %d %s", wv.Code, wv.Body.String())
	}
	var vetoResp struct {
		VetoesRemaining int `json:"vetoes_remaining"`
		Excluded        []struct {
			Kinds []string `json:"kinds"`
		} `json:"excluded"`
	}
	if err := json.Unmarshal(wv.Body.Bytes(), &vetoResp); err != nil || vetoResp.VetoesRemaining != weights.VetoQuota-1 {
		t.Fatalf("第 1 個否決後 vetoes_remaining 應為 %d：%v %s", weights.VetoQuota-1, err, wv.Body.String())
	}
	// arch c3：否決產生的 excluded 要帶結構化 kinds（client 死路判定的 contract）
	vetoKind := false
	for _, e := range vetoResp.Excluded {
		vetoKind = vetoKind || engine.HasKind(e.Kinds, "veto")
	}
	if !vetoKind {
		t.Fatalf("veto 後 excluded 應含 kinds=[veto]：%s", wv.Body.String())
	}
	if myVotes("up") != 1 || myVotes("veto") != 1 {
		t.Fatalf("同店兩種票應各保留一筆：up=%d veto=%d", myVotes("up"), myVotes("veto"))
	}
	if votes, err := LoadVotes(ctx, pool, roomID); err != nil || votes[cands[0]].Ups != 1 || len(votes[cands[0]].Vetoers) != 1 {
		t.Fatalf("權威 tally 應同時含同店 up/veto：votes=%#v err=%v", votes[cands[0]], err)
	}

	// 限額：第 2 個否決 OK、第 3 個（他店）409；收回後釋放
	if w := vote(memberID, cands[1], "veto", "cast"); w.Code != http.StatusOK {
		t.Fatalf("第 2 個否決: %d %s", w.Code, w.Body.String())
	}
	w3 := vote(memberID, cands[2], "veto", "cast")
	if w3.Code != http.StatusConflict || !strings.Contains(w3.Body.String(), "否決額度已用完") {
		t.Fatalf("第 3 個否決應 409 含額度訊息：%d %s", w3.Code, w3.Body.String())
	}
	if w := vote(memberID, cands[0], "veto", "retract"); w.Code != http.StatusOK {
		t.Fatalf("收回: %d %s", w.Code, w.Body.String())
	}
	if myVotes("up") != 1 || myVotes("veto") != 1 {
		t.Fatalf("收回同店 veto 不得刪 up，另一店 veto 仍存在：up=%d veto=%d", myVotes("up"), myVotes("veto"))
	}
	if w := vote(memberID, cands[0], "veto", "retract"); w.Code != http.StatusOK {
		t.Fatalf("重複收回應冪等: %d", w.Code)
	}
	if w := vote(memberID, cands[2], "veto", "cast"); w.Code != http.StatusOK {
		t.Fatalf("收回後額度應釋放: %d %s", w.Code, w.Body.String())
	}

	// 非成員 403；不在候選名單的餐廳 422
	if w := vote(strangerID, cands[0], "up", "cast"); w.Code != http.StatusForbidden {
		t.Fatalf("非成員 vote: want 403 got %d", w.Code)
	}
	for _, rid := range []string{"", "not-a-uuid"} {
		if w := vote(memberID, rid, "up", "cast"); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "餐廳 ID 格式不正確") {
			t.Fatalf("非法 restaurant_id vote: want 422 with message got %d %s", w.Code, w.Body.String())
		}
	}
	if w := vote(memberID, "00000000-0000-0000-0000-00000000dead", "up", "cast"); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "不在這場聚餐的候選名單中") {
		t.Fatalf("非候選餐廳 vote: want 422 with message got %d %s", w.Code, w.Body.String())
	}

	// 全否決前先清掉 member 的否決（host 無票）→ draw 從 voting 出發
	if _, err := pool.Exec(ctx,
		`delete from public.votes where room_id = $1`, roomID); err != nil {
		t.Fatal(err)
	}
	if w := do(hostID, "/api/rooms/"+roomID+"/draw", ""); w.Code != http.StatusOK {
		t.Fatalf("draw: %d %s", w.Code, w.Body.String())
	}

	// D7：decided 後 vote 應 409（條件鎖擋晚到的投票）
	if w := vote(memberID, cands[0], "up", "cast"); w.Code != http.StatusConflict {
		t.Fatalf("decided 後 vote: want 409 got %d", w.Code)
	}
}

type editConditionsFixture struct {
	hostID, guestID, roomID, restaurantID, code string
}

func seedEditConditionsFixture(t *testing.T, ctx context.Context, pool *pgxpool.Pool,
	n int, status string, withCandidate bool,
) editConditionsFixture {
	t.Helper()
	f := editConditionsFixture{
		hostID:       fmt.Sprintf("95000000-0000-4000-8000-%012x", n*4+1),
		guestID:      fmt.Sprintf("95000000-0000-4000-8000-%012x", n*4+2),
		roomID:       fmt.Sprintf("95000000-0000-4000-8000-%012x", n*4+3),
		restaurantID: fmt.Sprintf("95000000-0000-4000-8000-%012x", n*4+4),
		code:         fmt.Sprintf("ED%010X", n),
	}
	if _, err := pool.Exec(ctx, `delete from public.rooms where id = $1`, f.roomID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `delete from auth.users where id in ($1, $2)`, f.hostID, f.guestID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `delete from public.restaurants where id = $1`, f.restaurantID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		pool.Exec(context.Background(), `delete from public.rooms where id = $1`, f.roomID)
		pool.Exec(context.Background(), `delete from auth.users where id in ($1, $2)`, f.hostID, f.guestID)
		pool.Exec(context.Background(), `delete from public.restaurants where id = $1`, f.restaurantID)
	})
	if _, err := pool.Exec(ctx, `insert into auth.users (id, email) values
		($1, $3), ($2, $4)`, f.hostID, f.guestID,
		fmt.Sprintf("edit-host-%d@test.dev", n), fmt.Sprintf("edit-guest-%d@test.dev", n)); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `insert into public.rooms
		(id, code, host_id, status, center_lat, center_lng, exploration, cuisine_filter)
		values ($1, $2, $3, $4, 25.0478, 121.5170, 'explore', true)`,
		f.roomID, f.code, f.hostID, status); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `insert into public.room_members
		(room_id, user_id, budget_max, cuisines, max_distance_m, transport, ready) values
		($1, $2, 700, '["japanese"]', 1200, 'walking', true),
		($1, $3, 900, '["taiwanese"]', 1600, 'transit', true)`,
		f.roomID, f.hostID, f.guestID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `insert into public.restaurants
		(id, place_id, name, cuisine_tags, price_level, lat, lng, opening_hours, source)
		values ($1, $2, 'Task 5 candidate', '["japanese"]', 2, 25.0478, 121.5171,
			'{"mon":[[0,1440]]}', 'mock')`, f.restaurantID, fmt.Sprintf("task5-place-%d", n)); err != nil {
		t.Fatal(err)
	}
	if withCandidate {
		if _, err := pool.Exec(ctx, `insert into public.room_candidates
			(room_id, restaurant_id, status, probability, exposure_counted)
			values ($1, $2, 'kept', 1, true)`, f.roomID, f.restaurantID); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pool.Exec(ctx, `insert into public.exposure_stats
		(user_id, restaurant_id, recommended_count, chosen_count)
		values ($1, $2, 7, 2)`, f.hostID, f.restaurantID); err != nil {
		t.Fatal(err)
	}
	return f
}

func editConditionsRequest(t *testing.T, h http.Handler, uid, roomID string) *httptest.ResponseRecorder {
	t.Helper()
	w := postTestRequest(h, signHS256(t, "test-secret-test-secret-test-secret!", uid), "/api/rooms/"+roomID+"/edit-conditions", "")
	return w
}

func TestEditConditions(t *testing.T) {
	for i, tc := range []struct {
		name, status                     string
		withCandidate, guest, failDelete bool
		wantCode                         int
		wantStatus                       string
		wantReady, wantCandidates        int
	}{
		{"host resets candidates and readiness but retains membership invite and exposure", "candidates", true, false, false, 204, "lobby", 0, 0},
		{"non-host forbidden without mutation", "candidates", true, true, false, 403, "candidates", 2, 1},
		{"wrong phase conflict", "lobby", true, false, false, 409, "lobby", 2, 1},
		{"zero candidates still resets readiness", "candidates", false, false, false, 204, "lobby", 0, 0},
		{"database failure rolls back every mutation", "candidates", true, false, true, 500, "candidates", 2, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			pool := newTestPool(t, ctx)
			h := newTestApp(t, pool)
			f := seedEditConditionsFixture(t, ctx, pool, i+1, tc.status, tc.withCandidate)
			if tc.failDelete {
				pool.Exec(ctx, `drop trigger if exists task5_fail_candidate_delete on public.room_candidates`)
				pool.Exec(ctx, `drop function if exists public.task5_fail_candidate_delete()`)
				ddl := fmt.Sprintf(`create function public.task5_fail_candidate_delete() returns trigger
			language plpgsql as $$ begin
				if old.room_id = '%s'::uuid then raise exception 'task5 forced delete failure'; end if;
				return old;
			end $$;
			create trigger task5_fail_candidate_delete before delete on public.room_candidates
			for each row execute function public.task5_fail_candidate_delete()`, f.roomID)
				if _, err := pool.Exec(ctx, ddl); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() {
					pool.Exec(context.Background(), `drop trigger if exists task5_fail_candidate_delete on public.room_candidates`)
					pool.Exec(context.Background(), `drop function if exists public.task5_fail_candidate_delete()`)
				})
			}
			uid := f.hostID
			if tc.guest {
				uid = f.guestID
			}
			w := editConditionsRequest(t, h, uid, f.roomID)
			if w.Code != tc.wantCode || (tc.wantCode == http.StatusNoContent && w.Body.Len() != 0) {
				t.Fatalf("want %d (204 body empty), got %d %q", tc.wantCode, w.Code, w.Body.String())
			}
			var code, hostID, status, exploration string
			var cuisineFilter bool
			if err := pool.QueryRow(ctx, `select code, host_id, status, exploration, cuisine_filter
			from public.rooms where id = $1`, f.roomID).
				Scan(&code, &hostID, &status, &exploration, &cuisineFilter); err != nil {
				t.Fatal(err)
			}
			if code != f.code || hostID != f.hostID || status != tc.wantStatus || exploration != "explore" || !cuisineFilter {
				t.Fatalf("room fields changed unexpectedly: code=%s host=%s status=%s exploration=%s filter=%v",
					code, hostID, status, exploration, cuisineFilter)
			}
			var members, ready, candidates, recommended, chosen int
			if err := pool.QueryRow(ctx, `select count(*), count(*) filter (where ready)
			from public.room_members where room_id = $1`, f.roomID).Scan(&members, &ready); err != nil {
				t.Fatal(err)
			}
			if err := pool.QueryRow(ctx, `select count(*) from public.room_candidates where room_id = $1`, f.roomID).
				Scan(&candidates); err != nil {
				t.Fatal(err)
			}
			if err := pool.QueryRow(ctx, `select recommended_count, chosen_count from public.exposure_stats
			where user_id = $1 and restaurant_id = $2`, f.hostID, f.restaurantID).
				Scan(&recommended, &chosen); err != nil {
				t.Fatal(err)
			}
			if members != 2 || ready != tc.wantReady || candidates != tc.wantCandidates || recommended != 7 || chosen != 2 {
				t.Fatalf("reset/retention mismatch: members=%d ready=%d candidates=%d recommended=%d chosen=%d",
					members, ready, candidates, recommended, chosen)
			}
		})
	}
}

func TestEditConditionsFormerHostRejectedAfterLockedSuccession(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	pool := newTestPool(t, ctx)
	f := seedEditConditionsFixture(t, ctx, pool, 7, "candidates", true)
	h := newTestApp(t, pool)

	// Keep rooms -> room_members lock order while the old host still passes loadHostRoom's plain read.
	succession, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer succession.Rollback(ctx)
	if _, err := succession.Exec(ctx, `select id from public.rooms where id = $1 for update`, f.roomID); err != nil {
		t.Fatal(err)
	}
	if _, err := succession.Exec(ctx, `delete from public.room_members where room_id = $1 and user_id = $2`, f.roomID, f.hostID); err != nil {
		t.Fatal(err)
	}
	if _, err := succession.Exec(ctx, `update public.rooms set host_id = $2 where id = $1`, f.roomID, f.guestID); err != nil {
		t.Fatal(err)
	}

	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		w := postTestRequest(h, signHS256(t, "test-secret-test-secret-test-secret!", f.hostID), "/api/rooms/"+f.roomID+"/edit-conditions", "")
		done <- w
	}()

	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		var waiting bool
		if err := pool.QueryRow(ctx, `select exists (
			select 1 from pg_stat_activity
			where datname = current_database() and pid <> pg_backend_pid()
			  and wait_event_type = 'Lock'
			  and query like 'update rooms set status = $3 where id = $1 and status = $2%'
		)`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("edit conditions did not block on the room row lock")
		case <-ticker.C:
		}
	}
	if err := succession.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	var w *httptest.ResponseRecorder
	select {
	case w = <-done:
	case <-ctx.Done():
		t.Fatal("edit conditions did not complete after host succession")
	}
	if w.Code != http.StatusForbidden {
		t.Fatalf("former host: want 403 got %d body %s", w.Code, w.Body.String())
	}
	var status, hostID string
	var candidates, ready int
	if err := pool.QueryRow(ctx, `select status, host_id from public.rooms where id = $1`, f.roomID).Scan(&status, &hostID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `select count(*) from public.room_candidates where room_id = $1`, f.roomID).Scan(&candidates); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `select count(*) filter (where ready) from public.room_members where room_id = $1`, f.roomID).Scan(&ready); err != nil {
		t.Fatal(err)
	}
	if status != "candidates" || hostID != f.guestID || candidates != 1 || ready != 1 {
		t.Fatalf("former host mutated state: status=%s host=%s candidates=%d ready=%d", status, hostID, candidates, ready)
	}
}

func TestEditConditionsRacesStartVoting(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	pool := newTestPool(t, ctx)
	f := seedEditConditionsFixture(t, ctx, pool, 6, "candidates", true)
	h := newTestApp(t, pool)

	gate, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer gate.Rollback(ctx)
	if _, err := gate.Exec(ctx, `select id from public.rooms where id = $1 for update`, f.roomID); err != nil {
		t.Fatal(err)
	}

	type result struct {
		name string
		code int
		body string
	}
	done := make(chan result, 2)
	request := func(name, path string) {
		w := postTestRequest(h, signHS256(t, "test-secret-test-secret-test-secret!", f.hostID), path, "")
		done <- result{name: name, code: w.Code, body: w.Body.String()}
	}
	go request("edit", "/api/rooms/"+f.roomID+"/edit-conditions")
	go request("start-voting", "/api/rooms/"+f.roomID+"/start-voting")

	for {
		var waiting int
		if err := pool.QueryRow(ctx, `select count(*) from pg_stat_activity
			where datname = current_database() and wait_event_type = 'Lock'
			  and query like 'update rooms set status = $3 where id = $1 and status = $2%'`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting >= 2 {
			break
		}
		select {
		case r := <-done:
			t.Fatalf("%s completed before deterministic race release: %d %s", r.name, r.code, r.body)
		case <-ctx.Done():
			t.Fatal("both transitions did not block on the room row lock")
		case <-time.After(10 * time.Millisecond):
		}
	}
	if err := gate.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	receive := func() result {
		select {
		case r := <-done:
			return r
		case <-ctx.Done():
			t.Fatal("transition did not complete after room row lock release")
			return result{}
		}
	}
	r1, r2 := receive(), receive()
	results := []result{r1, r2}
	successes, conflicts := 0, 0
	for _, r := range results {
		if r.code >= 200 && r.code < 300 {
			successes++
		} else if r.code == http.StatusConflict {
			conflicts++
		} else {
			t.Fatalf("race %s returned %d body %s", r.name, r.code, r.body)
		}
	}
	if successes != 1 || conflicts != 1 {
		t.Fatalf("exactly one transition must succeed: %+v", results)
	}

	var status string
	var candidates, ready, recommended int
	if err := pool.QueryRow(ctx, `select status from public.rooms where id = $1`, f.roomID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `select count(*) from public.room_candidates where room_id = $1`, f.roomID).Scan(&candidates); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `select count(*) filter (where ready) from public.room_members where room_id = $1`, f.roomID).Scan(&ready); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `select recommended_count from public.exposure_stats
		where user_id = $1 and restaurant_id = $2`, f.hostID, f.restaurantID).Scan(&recommended); err != nil {
		t.Fatal(err)
	}
	if status == "lobby" {
		if candidates != 0 || ready != 0 {
			t.Fatalf("edit won but mixed state committed: candidates=%d ready=%d", candidates, ready)
		}
	} else if status == "voting" {
		if candidates != 1 || ready != 2 {
			t.Fatalf("start-voting won but mixed state committed: candidates=%d ready=%d", candidates, ready)
		}
	} else {
		t.Fatalf("race ended in unexpected status %q", status)
	}
	if recommended != 7 {
		t.Fatalf("race changed retained exposure count to %d", recommended)
	}
}

func TestDrawAllVetoed(t *testing.T) {
	ctx := context.Background()
	pool := newTestPool(t, ctx)

	hostID := "13131313-1313-1313-1313-131313131313"
	memberID := "14141414-1414-1414-1414-141414141414"
	roomID := "15151515-1515-1515-1515-151515151515"
	if _, err := pool.Exec(ctx, `
		insert into auth.users (id, email) values
		  ($1, 'veto-host@test.dev'), ($2, 'veto-member@test.dev')
		on conflict do nothing`, hostID, memberID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx,
		`insert into public.rooms (id, host_id, status, center_lat, center_lng)
		 values ($1, $2, 'lobby', 25.0478, 121.5170)
		 on conflict (id) do update set status = 'lobby'`, roomID, hostID); err != nil {
		t.Fatal(err)
	}
	for _, uid := range []string{hostID, memberID} {
		ready := uid == memberID
		if _, err := pool.Exec(ctx,
			`insert into public.room_members (room_id, user_id, budget_max, cuisines, max_distance_m, transport, ready)
			 values ($1, $2, 500, '["japanese"]', 2000, 'walking', $3)
			 on conflict (room_id, user_id) do update set ready = excluded.ready`,
			roomID, uid, ready); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		pool.Exec(ctx, `delete from public.dining_history where room_id = $1`, roomID)
		pool.Exec(ctx, `delete from public.exposure_stats where user_id in ($1, $2)`, hostID, memberID)
		pool.Exec(ctx, `delete from public.rooms where id = $1`, roomID)
	})

	h := newTestApp(t, pool)
	token := signHS256(t, "test-secret-test-secret-test-secret!", hostID)
	do := func(path string) *httptest.ResponseRecorder {
		w := postTestRequest(h, token, path, "")
		return w
	}
	if w := do("/api/rooms/" + roomID + "/search"); w.Code != http.StatusOK {
		t.Fatalf("search: want 200 got %d body %s", w.Code, w.Body.String())
	}
	if w := do("/api/rooms/" + roomID + "/start-voting"); w.Code != http.StatusOK {
		t.Fatalf("start-voting: want 200 got %d body %s", w.Code, w.Body.String())
	}

	rows, err := pool.Query(ctx, `select restaurant_id from public.room_candidates
		where room_id = $1 and status = 'kept' order by restaurant_id`, roomID)
	if err != nil {
		t.Fatal(err)
	}
	var kept []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		kept = append(kept, id)
	}
	rows.Close()
	if len(kept) == 0 {
		t.Fatal("測試需要至少 1 家 kept 候選")
	}
	for i, rid := range kept {
		uid := hostID
		if i%2 == 1 {
			uid = memberID
		}
		if _, err := pool.Exec(ctx, `insert into public.votes (room_id, user_id, restaurant_id, kind)
			values ($1, $2, $3, 'veto')`, roomID, uid, rid); err != nil {
			t.Fatal(err)
		}
	}

	w := do("/api/rooms/" + roomID + "/draw")
	if w.Code != http.StatusConflict ||
		!strings.Contains(w.Body.String(), "候選已全數被否決，請成員收回否決後再抽選") {
		t.Fatalf("全否決 draw 應 409 且有專用訊息：%d %s", w.Code, w.Body.String())
	}
	var status string
	if err := pool.QueryRow(ctx, `select status from public.rooms where id = $1`, roomID).Scan(&status); err != nil || status != "voting" {
		t.Fatalf("全否決後房間應停留在 voting，got %q err %v", status, err)
	}
}

func TestSearchExposureOrderingNewStoreBonus(t *testing.T) {
	ctx := context.Background()
	pool := newTestPool(t, ctx)

	hostID := "31313131-3131-3131-3131-313131313131"
	roomA := "32323232-3232-3232-3232-323232323232"
	roomB := "34343434-3434-3434-3434-343434343434"
	insertTestUser(t, ctx, pool, hostID, "exposure@test.dev")
	for _, rid := range []string{roomA, roomB} {
		if _, err := pool.Exec(ctx,
			`insert into public.rooms (id, host_id, status, center_lat, center_lng)
			 values ($1, $2, 'lobby', 25.0478, 121.5170)
			 on conflict (id) do update set status = 'lobby'`, rid, hostID); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx,
			`insert into public.room_members (room_id, user_id, budget_max, cuisines, max_distance_m, transport)
			 values ($1, $2, 1600, '["japanese"]', 2000, 'walking') on conflict do nothing`,
			rid, hostID); err != nil {
			t.Fatal(err)
		}
	}
	// Reused host fixture: keep quota state independent of earlier test runs.
	if _, err := pool.Exec(ctx, `delete from account_resource_usage where user_id = $1`, hostID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		pool.Exec(ctx, `delete from public.rooms where id = any($1::uuid[])`, []string{roomA, roomB})
		pool.Exec(ctx, `delete from public.exposure_stats where user_id = $1`, hostID)
	})

	h := newTestApp(t, pool)
	token := signHS256(t, "test-secret-test-secret-test-secret!", hostID)
	exposureTrace := func(roomID string) (engine.TraceEntry, bool) {
		w := postTestRequest(h, token, fmt.Sprintf("/api/rooms/%s/search", roomID), "")
		if w.Code != http.StatusOK {
			t.Fatalf("search %s: want 200 got %d body %s", roomID, w.Code, w.Body.String())
		}
		var sr struct {
			Kept []struct {
				Trace []engine.TraceEntry `json:"trace"`
			} `json:"kept"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &sr); err != nil || len(sr.Kept) == 0 {
			t.Fatalf("kept 不可為空：%v %s", err, w.Body.String())
		}
		for _, e := range sr.Kept[0].Trace {
			if e.Factor == "exposure" {
				return e, true
			}
		}
		return engine.TraceEntry{}, false
	}

	// 房 A 首搜：全場皆新 → 中性、無 exposure chip（D21）。
	// 順序證明：若 RecordExposure 誤移到 Evaluate 之前，房 A 就會看到「推薦過」trace。
	if e, ok := exposureTrace(roomA); ok {
		t.Fatalf("房 A 首搜全場皆新，不應有 exposure trace（若出現「推薦過」= 順序被打破），got %+v", e)
	}
	// 房 B：同批餐廳已在房 A 被推薦 → 「推薦過但尚未中選」具名中性 trace
	if e, ok := exposureTrace(roomB); !ok || e.Mult != 1.0 || !strings.Contains(e.Reason, "推薦過") {
		t.Fatalf("房 B 應為「推薦過但尚未中選」中性，got %+v ok=%v", e, ok)
	}
}

func TestSearchSurvivesWeatherOutage(t *testing.T) {
	ctx := context.Background()
	pool := newTestPool(t, ctx)

	hostID := "35353535-3535-3535-3535-353535353535"
	roomID := "36363636-3636-3636-3636-363636363636"
	insertTestUser(t, ctx, pool, hostID, "weather@test.dev")
	if _, err := pool.Exec(ctx,
		`insert into public.rooms (id, host_id, status, center_lat, center_lng)
		 values ($1, $2, 'lobby', 25.0478, 121.5170)
		 on conflict (id) do update set status = 'lobby'`, roomID, hostID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx,
		`insert into public.room_members (room_id, user_id, budget_max, cuisines, max_distance_m, transport)
		 values ($1, $2, 1600, '["japanese"]', 2000, 'walking') on conflict do nothing`,
		roomID, hostID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		pool.Exec(ctx, `delete from public.rooms where id = $1`, roomID)
		pool.Exec(ctx, `delete from public.exposure_stats where user_id = $1`, hostID)
	})

	h := newTestAppWithWeather(t, pool, places.NewMockProvider(), failingWeather{})
	token := signHS256(t, "test-secret-test-secret-test-secret!", hostID)
	w := postTestRequest(h, token, fmt.Sprintf("/api/rooms/%s/search", roomID), "")
	if w.Code != http.StatusOK {
		t.Fatalf("天氣故障不得阻斷 search：want 200 got %d body %s", w.Code, w.Body.String())
	}
	var sr struct {
		Kept []struct {
			Trace []engine.TraceEntry `json:"trace"`
		} `json:"kept"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &sr); err != nil || len(sr.Kept) == 0 {
		t.Fatalf("kept 不可為空：%v %s", err, w.Body.String())
	}
	for _, e := range sr.Kept[0].Trace {
		if e.Factor == "weather" {
			t.Fatalf("天氣失敗時不得產生 weather trace：%+v", e)
		}
	}
}

// overlapWeather 擋在 Current 裡，直到 Places 已被呼叫才放行；循序實作（天氣跑完才打 Places）
// 會一路等到逾時、回錯誤。
type overlapWeather struct {
	placesStarted <-chan struct{}
	overlapped    atomic.Bool
}

func (p *overlapWeather) Current(ctx context.Context, _, _ float64, _ time.Time) (engine.Weather, error) {
	select {
	case <-p.placesStarted:
		p.overlapped.Store(true)
		return engine.Weather{RainMM: 5}, nil
	case <-time.After(3 * time.Second):
		return engine.Weather{}, errors.New("天氣請求在途期間 Places 一直沒有發出")
	case <-ctx.Done():
		return engine.Weather{}, ctx.Err()
	}
}

func (*overlapWeather) CurrentCached(float64, float64, time.Time) (engine.Weather, bool) {
	return engine.Weather{}, false
}

type startSignalProvider struct {
	places.PlacesProvider
	started chan struct{}
}

func (p startSignalProvider) SearchNearby(ctx context.Context, lat, lng float64, radiusM int, cuisines []string) (places.PlacesSearchResult, error) {
	close(p.started)
	return p.PlacesProvider.SearchNearby(ctx, lat, lng, radiusM, cuisines)
}

func TestSearchFetchesWeatherAlongsidePlaces(t *testing.T) {
	ctx := context.Background()
	pool := newTestPool(t, ctx)

	hostID := "a5a5a5a5-a5a5-4a5a-8a5a-a5a5a5a5a5a5"
	roomID := "a6a6a6a6-a6a6-4a6a-8a6a-a6a6a6a6a6a6"
	insertTestUser(t, ctx, pool, hostID, "weather-overlap@test.dev")
	if _, err := pool.Exec(ctx,
		`insert into public.rooms (id, host_id, status, center_lat, center_lng)
		 values ($1, $2, 'lobby', 25.0478, 121.5170)
		 on conflict (id) do update set status = 'lobby'`, roomID, hostID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx,
		`insert into public.room_members (room_id, user_id, budget_max, cuisines, max_distance_m, transport)
		 values ($1, $2, 1600, '["japanese"]', 2000, 'walking') on conflict do nothing`,
		roomID, hostID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		pool.Exec(ctx, `delete from public.rooms where id = $1`, roomID)
		pool.Exec(ctx, `delete from public.exposure_stats where user_id = $1`, hostID)
	})

	started := make(chan struct{})
	weather := &overlapWeather{placesStarted: started}
	h := newTestAppWithWeather(t, pool, startSignalProvider{places.NewMockProvider(), started}, weather)
	token := signHS256(t, "test-secret-test-secret-test-secret!", hostID)
	w := postTestRequest(h, token, fmt.Sprintf("/api/rooms/%s/search", roomID), "")
	if w.Code != http.StatusOK {
		t.Fatalf("want 200 got %d body %s", w.Code, w.Body.String())
	}
	if !weather.overlapped.Load() {
		t.Fatal("天氣與 Places 必須並行：天氣請求在途時 Places 就該已發出")
	}
	// 並行取回的 wx 要真的送進凍結評分：步行成員遇雨會留下 weather trace。
	var sr struct {
		Kept []struct {
			Trace []engine.TraceEntry `json:"trace"`
		} `json:"kept"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &sr); err != nil || len(sr.Kept) == 0 {
		t.Fatalf("kept 不可為空：%v %s", err, w.Body.String())
	}
	if !slices.ContainsFunc(sr.Kept[0].Trace, func(e engine.TraceEntry) bool { return e.Factor == "weather" }) {
		t.Fatalf("並行取回的天氣沒有進入評分：%+v", sr.Kept[0].Trace)
	}
}

func TestVoteUsesCachedWeatherWithoutNetwork(t *testing.T) {
	ctx := context.Background()
	pool := newTestPool(t, ctx)

	const (
		hostID       = "37373737-3737-4373-8373-373737373737"
		roomID       = "38383838-3838-4383-8383-383838383838"
		restaurantID = "39393939-3939-4393-8393-393939393939"
	)
	seedVotingRoomCandidate(t, ctx, pool, hostID, roomID, restaurantID,
		"vote-weather@test.dev", "vote-weather-place")

	weather := &countingWeatherProvider{weather: engine.Weather{RainMM: 2}}
	h := newTestAppWithWeather(t, pool, places.NewMockProvider(), weather)
	token := signHS256(t, "test-secret-test-secret-test-secret!", hostID)
	body := fmt.Sprintf(`{"restaurant_id":%q,"kind":"up","op":"cast"}`, restaurantID)
	r := httptest.NewRequest("POST", "/api/rooms/"+roomID+"/vote", strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)

	if w.Code != http.StatusOK {
		t.Fatalf("vote: want 200 got %d body %s", w.Code, w.Body.String())
	}
	if got := weather.currentCalls.Load(); got != 0 {
		t.Fatalf("vote 不得呼叫 blocking Current：got %d calls", got)
	}
	if got := weather.cachedCalls.Load(); got < 1 {
		t.Fatalf("vote 必須呼叫 CurrentCached，證明 weather wiring 有啟用：got %d calls", got)
	}
}

func TestDrawSurvivesWeatherOutage(t *testing.T) {
	ctx := context.Background()
	pool := newTestPool(t, ctx)

	const (
		hostID       = "40404040-4040-4040-8040-404040404040"
		roomID       = "41414141-4141-4141-8141-414141414141"
		restaurantID = "42424242-4242-4242-8242-424242424242"
	)
	seedVotingRoomCandidate(t, ctx, pool, hostID, roomID, restaurantID,
		"draw-weather@test.dev", "draw-weather-place")

	h := newTestAppWithWeather(t, pool, places.NewMockProvider(), failingWeather{})
	token := signHS256(t, "test-secret-test-secret-test-secret!", hostID)
	w := postTestRequest(h, token, "/api/rooms/"+roomID+"/draw", "")
	if w.Code != http.StatusOK {
		t.Fatalf("天氣故障不得阻斷 draw：want 200 got %d body %s", w.Code, w.Body.String())
	}

	rows, err := pool.Query(ctx, `select weight_breakdown::text from public.room_candidates
		where room_id = $1 and status = 'kept' order by restaurant_id`, roomID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	kept := 0
	for rows.Next() {
		kept++
		var rawTrace string
		if err := rows.Scan(&rawTrace); err != nil {
			t.Fatal(err)
		}
		var trace []engine.TraceEntry
		if err := json.Unmarshal([]byte(rawTrace), &trace); err != nil {
			t.Fatalf("kept candidate trace 無法解析：%v %s", err, rawTrace)
		}
		for _, entry := range trace {
			if entry.Factor == "weather" {
				t.Fatalf("天氣失敗時 kept candidate 不得產生 weather trace：%+v", entry)
			}
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if kept == 0 {
		t.Fatal("draw 後至少必須保留一個 candidate")
	}
}

// meal_time 管線：search 的營業判定必須以用餐時刻評估，而非請求當下（spec §4）。
// fixture 兩家店都在射程內、預算內：對照組全天營業（確保 kept 非空 → 200），
// 目標店的營業時段只涵蓋「現在前後」的窗，房間 meal_time 設在 6 小時後 →
// 請求當下營業、用餐時刻已打烊，必須以 closed 被排除。
// 窗用 nowInAppTZ() 動態算當天 weekday 的 [now-60min, now+120min) 而非寫死牆鐘。
func TestSearchEvaluatesOpeningHoursAtMealTime(t *testing.T) {
	ctx := context.Background()
	pool := newTestPool(t, ctx)

	const (
		hostID       = "4a4a4a4a-4a4a-4a4a-8a4a-4a4a4a4a4a4a"
		roomID       = "4b4b4b4b-4b4b-4b4b-8b4b-4b4b4b4b4b4b"
		closingPlace = "meal-time-closing-place"
		openPlace    = "meal-time-open-place"
	)
	insertTestUser(t, ctx, pool, hostID, "meal-time@test.dev")
	if _, err := pool.Exec(ctx,
		`insert into public.rooms (id, host_id, status, center_lat, center_lng, meal_time)
		 values ($1, $2, 'lobby', 25.0478, 121.5170, now() + interval '6 hours')
		 on conflict (id) do update set status = 'lobby', meal_time = excluded.meal_time`,
		roomID, hostID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx,
		`insert into public.room_members (room_id, user_id, budget_max, cuisines, max_distance_m, transport)
		 values ($1, $2, 1600, '["japanese"]', 2000, 'walking') on conflict do nothing`,
		roomID, hostID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		pool.Exec(ctx, `delete from public.rooms where id = $1`, roomID)
		pool.Exec(ctx, `delete from public.exposure_stats where user_id = $1`, hostID)
		pool.Exec(ctx, `delete from public.restaurants where place_id = any($1)`,
			[]string{closingPlace, openPlace})
	})

	now := nowInAppTZ()
	// 夾在 [0,1440] 內避免跨日窗；窗最寬 3 小時，6 小時後的用餐時刻必定落在窗外
	// （或已翻到隔天的 weekday，該日無時段亦視為未營業）。
	window := [2]int{max(0, minuteOfDay(now)-60), min(1440, minuteOfDay(now)+120)}
	closingBeforeMeal := places.Restaurant{
		PlaceID: closingPlace, Name: "用餐時刻已打烊", PrimaryType: "restaurant", PriceLevel: 1,
		Lat: 25.0478, Lng: 121.5171, Hours: places.OpeningHours{weekdayKeys[now.Weekday()]: {window}},
	}
	alwaysOpen := places.Restaurant{
		PlaceID: openPlace, Name: "全天營業對照組", PrimaryType: "restaurant", PriceLevel: 1,
		Lat: 25.0478, Lng: 121.5172, Hours: places.Daily([2]int{0, 1440}),
	}
	if !closingBeforeMeal.Hours.IsOpenAt(now) {
		t.Fatalf("fixture 前提失效：目標店在請求當下必須營業，窗 %v", window)
	}

	h := newTestAppWithProvider(t, pool, fixedProvider{closingBeforeMeal, alwaysOpen})
	token := signHS256(t, "test-secret-test-secret-test-secret!", hostID)
	w := postTestRequest(h, token, "/api/rooms/"+roomID+"/search", "")
	if w.Code != http.StatusOK {
		t.Fatalf("search: want 200 got %d body %s", w.Code, w.Body.String())
	}

	var body struct {
		Kept     []keptJSON     `json:"kept"`
		Excluded []excludedJSON `json:"excluded"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("回應無法解析：%v %s", err, w.Body.String())
	}
	for _, c := range body.Kept {
		if c.Name == closingBeforeMeal.Name {
			t.Fatalf("用餐時刻已打烊的店不得留在 kept：%s", w.Body.String())
		}
	}
	var kinds []string
	for _, e := range body.Excluded {
		if e.Name == closingBeforeMeal.Name {
			kinds = e.Kinds
		}
	}
	if !engine.HasKind(kinds, "closed") {
		t.Fatalf("目標店必須以 closed 被排除（現在營業、meal_time 已打烊），got kinds %v body %s",
			kinds, w.Body.String())
	}
}

// deploy-pages.yml 的 deploy-api 輪詢 /healthz 的 commit 欄位確認 Render 已上線新版：
// 欄位改名或拿掉，部署會卡到逾時、前端永遠不會上線。
func TestHealthzReportsDeployedCommit(t *testing.T) {
	t.Setenv("RENDER_GIT_COMMIT", "abc1234def5678")
	h := buildRoutes(nil, nil, nil, nil, newLimiterStore(1000, 1000))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	var body struct {
		OK     bool   `json:"ok"`
		Commit string `json:"commit"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || w.Code != http.StatusOK {
		t.Fatalf("GET /healthz = %d %s, err %v", w.Code, w.Body.String(), err)
	}
	if !body.OK || body.Commit != "abc1234def5678" {
		t.Fatalf("healthz body = %+v, want ok=true commit=abc1234def5678", body)
	}
}
