package places

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"server/internal/weights"
)

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type cancelOnCloseReadCloser struct {
	io.ReadCloser
	cancel context.CancelFunc
	once   sync.Once
}

func (b *cancelOnCloseReadCloser) Close() error {
	b.once.Do(b.cancel)
	return b.ReadCloser.Close()
}

func TestGoogleHoursMultiDayClosingAtMidnight(t *testing.T) {
	var place gPlace
	if err := json.Unmarshal([]byte(`{"regularOpeningHours":{"periods":[{"open":{"day":5,"hour":17,"minute":0},"close":{"day":0,"hour":0,"minute":0}}]}}`), &place); err != nil {
		t.Fatal(err)
	}
	hours := gHours(place)
	for _, tc := range []struct {
		name string
		at   time.Time
		open bool
	}{
		{"週六中午", at(time.Saturday, 12, 0), true},
		{"週六午夜前", at(time.Saturday, 23, 59), true},
		{"週日凌晨", at(time.Sunday, 0, 30), false},
		{"週日中午", at(time.Sunday, 12, 0), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := hours.IsOpenAt(tc.at); got != tc.open {
				t.Fatalf("IsOpenAt() = %v, want %v; hours=%v", got, tc.open, hours)
			}
		})
	}
}

const gSample = `{"places":[
  {"id":"gp-1","primaryType":"sushi_restaurant","displayName":{"text":"山本壽司"},
   "businessStatus":"OPERATIONAL",
   "types":["sushi_restaurant","japanese_restaurant","restaurant"],
   "priceLevel":"PRICE_LEVEL_MODERATE",
   "location":{"latitude":25.0478,"longitude":121.5170},
   "formattedAddress":"台北市中正區某路1號","rating":4.3,
   "timeZone":{"id":"Asia/Taipei"},
   "servesVegetarianFood":false,
   "regularOpeningHours":{"periods":[
     {"open":{"day":1,"hour":11,"minute":0},"close":{"day":1,"hour":22,"minute":30}}]}},
  {"id":"gp-2","primaryType":"restaurant","displayName":{"text":"深夜食堂"},
   "types":["restaurant"],
   "location":{"latitude":25.0480,"longitude":121.5175},
   "formattedAddress":"台北市中正區某路2號","rating":4.0,
   "servesVegetarianFood":true,
   "regularOpeningHours":{"periods":[
     {"open":{"day":5,"hour":17,"minute":0},"close":{"day":6,"hour":2,"minute":0}}]}},
  {"id":"gp-3","primaryType":"breakfast_restaurant","displayName":{"text":"全日早餐"},
   "types":["breakfast_restaurant"],
   "priceLevel":"PRICE_LEVEL_INEXPENSIVE",
   "location":{"latitude":25.0470,"longitude":121.5160},
   "formattedAddress":"台北市中正區某路3號","rating":3.9,
   "regularOpeningHours":{"periods":[{"open":{"day":0,"hour":0,"minute":0}}]}},
  {"id":"gp-4","primaryType":"restaurant","displayName":{"text":"週末長時段餐廳"},
   "types":["restaurant"],
   "priceLevel":"PRICE_LEVEL_INEXPENSIVE",
   "location":{"latitude":25.0472,"longitude":121.5162},
   "formattedAddress":"台北市中正區某路4號","rating":4.1,
   "regularOpeningHours":{"periods":[
     {"open":{"day":5,"hour":10,"minute":0},"close":{"day":6,"hour":12,"minute":0}}]}},
  {"id":"gp-5","primaryType":"restaurant","displayName":{"text":"跨週末餐廳"},
    "types":["restaurant"],
    "priceLevel":"PRICE_LEVEL_INEXPENSIVE",
    "location":{"latitude":25.0474,"longitude":121.5164},
    "formattedAddress":"台北市中正區某路5號","rating":4.2,
    "regularOpeningHours":{"periods":[
      {"open":{"day":5,"hour":17,"minute":0},"close":{"day":0,"hour":2,"minute":0}}]}},
  {"id":"gp-6","primaryType":"restaurant","displayName":{"text":"營業時間未知餐廳"},
    "types":["restaurant"],
    "priceLevel":"PRICE_LEVEL_INEXPENSIVE",
    "location":{"latitude":25.0476,"longitude":121.5166},
    "formattedAddress":"台北市中正區某路6號","rating":4.0},
  {"id":"gp-7","primaryType":"restaurant","displayName":{"text":"Closed Restaurant"},
    "businessStatus":"CLOSED_PERMANENTLY",
    "types":["restaurant"],
    "priceLevel":"PRICE_LEVEL_INEXPENSIVE",
    "location":{"latitude":25.0477,"longitude":121.5167},
    "formattedAddress":"Taipei","rating":4.8,
    "regularOpeningHours":{"periods":[
      {"open":{"day":1,"hour":0,"minute":0}}]}},
  {"id":"gp-hypermarket","primaryType":"hypermarket","displayName":{"text":"唐吉訶德式商場"},
    "types":["hypermarket","restaurant"],
    "location":{"latitude":25.0479,"longitude":121.5171}},
  {"id":"gp-hotel","primaryType":"hotel","displayName":{"text":"附餐旅館"},
    "types":["hotel","restaurant"],
    "location":{"latitude":25.0481,"longitude":121.5172}},
  {"id":"gp-noodle","primaryType":"noodle_shop","displayName":{"text":"麵線店"},
    "types":["noodle_shop","restaurant"],
    "location":{"latitude":25.0482,"longitude":121.5173}},
  {"id":"gp-missing-primary","displayName":{"text":"未知主類型"},
    "types":["restaurant"],
    "location":{"latitude":25.0483,"longitude":121.5174}}
]}`

func TestCuisinePrimaryTypeProductBoundaries(t *testing.T) {
	for _, tc := range []struct {
		primaryType string
		want        bool
	}{
		{"meal_delivery", false}, {"pizza_delivery", false}, {"meal_takeaway", true},
		{"dessert_restaurant", true}, {"ice_cream_shop", true}, {"dessert_shop", true},
		{"cafe", true}, {"coffee_shop", true}, {"bakery", false}, {"bar", false},
	} {
		t.Run(tc.primaryType, func(t *testing.T) {
			if got := IsMealPrimaryType(tc.primaryType); got != tc.want {
				t.Fatalf("meal primary type = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestGoogleCuisineTags(t *testing.T) {
	tests := []struct {
		name   string
		types  []string
		want   []string
		absent []string
	}{
		{
			name:  "麥當勞同時是速食與西式",
			types: []string{"fast_food_restaurant", "hamburger_restaurant", "american_restaurant"},
			want:  []string{"fast_food", "western"},
		},
		{name: "甜點餐廳", types: []string{"dessert_restaurant"}, want: []string{"dessert"}},
		{name: "冰淇淋店", types: []string{"ice_cream_shop"}, want: []string{"dessert"}},
		{name: "甜品店", types: []string{"dessert_shop"}, want: []string{"dessert"}},
		{name: "三明治店", types: []string{"sandwich_shop"}, want: []string{"light_meal"}},
		{name: "沙拉店", types: []string{"salad_shop"}, want: []string{"light_meal"}},
		{name: "熟食店", types: []string{"deli"}, want: []string{"light_meal"}},
		{name: "咖啡店", types: []string{"cafe"}, want: []string{"light_meal"}},
		{name: "咖啡吧", types: []string{"coffee_shop", "cafe"}, want: []string{"light_meal"}},
		{name: "早餐店", types: []string{"breakfast_restaurant"}, want: []string{"breakfast"}},
		{name: "早午餐店", types: []string{"brunch_restaurant"}, want: []string{"breakfast"}},
		{name: "dim sum", types: []string{"dim_sum_restaurant"}, want: []string{"cantonese"}},
		{name: "canonical Taiwanese", types: []string{"restaurant", "taiwanese_restaurant"}, want: []string{"taiwanese"}},
		{name: "western restaurant", types: []string{"restaurant", "western_restaurant"}, want: []string{"western"}},
		{name: "European restaurant", types: []string{"restaurant", "european_restaurant"}, want: []string{"western"}},
		{name: "izakaya", types: []string{"restaurant", "japanese_izakaya_restaurant"}, want: []string{"japanese"}},
		{name: "yakiniku", types: []string{"restaurant", "yakiniku_restaurant"}, want: []string{"japanese"}},
		{name: "Japanese curry", types: []string{"restaurant", "japanese_curry_restaurant"}, want: []string{"japanese"}},
		{name: "Chinese alone is ambiguous", types: []string{"restaurant", "chinese_restaurant"}, absent: []string{"taiwanese"}},
		{name: "Taiwanese plus Chinese", types: []string{"restaurant", "taiwanese_restaurant", "chinese_restaurant"}, want: []string{"taiwanese"}},
		{name: "Cantonese is not Taiwanese", types: []string{"restaurant", "chinese_restaurant", "cantonese_restaurant"}, want: []string{"cantonese"}, absent: []string{"taiwanese"}},
		{name: "vegetarian restaurant", types: []string{"restaurant", "vegetarian_restaurant"}, want: []string{"vegetarian_friendly"}},
		{name: "vegan restaurant", types: []string{"restaurant", "vegan_restaurant"}, want: []string{"vegetarian_friendly"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tags := gTags(gPlace{Types: tc.types})
			for _, want := range tc.want {
				if !hasTag(tags, want) {
					t.Errorf("types %v 應產生 %q，got %v", tc.types, want, tags)
				}
			}
			for _, absent := range tc.absent {
				if hasTag(tags, absent) {
					t.Errorf("types %v must not produce %q: %v", tc.types, absent, tags)
				}
			}
		})
	}
}

func TestGRestaurantKeepsEmptyCuisineTagsAsNonNilSlice(t *testing.T) {
	r := gRestaurant(gPlace{PrimaryType: "restaurant"})
	if r.CuisineTags == nil || len(r.CuisineTags) != 0 {
		t.Fatalf("無 type 命中時 CuisineTags 必須是非 nil 空 slice，got %#v", r.CuisineTags)
	}
}

// 缺欄位要保持 nil（未知），不能被 JSON 零值變成 false：無障礙模式只排除明確的 false。
func TestGRestaurantWheelchairEntrance(t *testing.T) {
	for _, tc := range []struct {
		body string
		want *bool
	}{
		{`{"accessibilityOptions":{"wheelchairAccessibleEntrance":true}}`, new(true)},
		{`{"accessibilityOptions":{"wheelchairAccessibleEntrance":false,"wheelchairAccessibleSeating":false}}`, new(false)},
		{`{"accessibilityOptions":{"wheelchairAccessibleParking":false}}`, nil},
		{`{}`, nil},
	} {
		var p gPlace
		if err := json.Unmarshal([]byte(tc.body), &p); err != nil {
			t.Fatal(err)
		}
		got := gRestaurant(p).WheelchairEntrance
		if (got == nil) != (tc.want == nil) || (got != nil && *got != *tc.want) {
			t.Errorf("%s: WheelchairEntrance=%v, want %v", tc.body, fmtBoolPtr(got), fmtBoolPtr(tc.want))
		}
	}
}

func fmtBoolPtr(b *bool) string {
	if b == nil {
		return "nil"
	}
	return fmt.Sprint(*b)
}

func gServer(t *testing.T, fail1st bool) *httptest.Server {
	t.Helper()
	var calls atomic.Int32
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/places:searchNearby" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		if r.Header.Get("X-Goog-Api-Key") == "" || r.Header.Get("X-Goog-FieldMask") == "" {
			t.Error("缺 API key 或 FieldMask header")
		}
		if !strings.Contains(r.Header.Get("X-Goog-FieldMask"), "places.businessStatus") {
			t.Errorf("FieldMask missing places.businessStatus: %q", r.Header.Get("X-Goog-FieldMask"))
		}
		if !strings.Contains(r.Header.Get("X-Goog-FieldMask"), "places.primaryType") {
			t.Errorf("FieldMask missing places.primaryType: %q", r.Header.Get("X-Goog-FieldMask"))
		}
		if !strings.Contains(r.Header.Get("X-Goog-FieldMask"), "places.timeZone") {
			t.Errorf("FieldMask missing places.timeZone: %q", r.Header.Get("X-Goog-FieldMask"))
		}
		var requestBody struct {
			IncludedTypes        []string `json:"includedTypes"`
			ExcludedPrimaryTypes []string `json:"excludedPrimaryTypes"`
		}
		if err := json.NewDecoder(r.Body).Decode(&requestBody); err != nil {
			t.Errorf("decode request body: %v", err)
		}
		included := make(map[string]bool, len(requestBody.IncludedTypes))
		for _, placeType := range requestBody.IncludedTypes {
			included[placeType] = true
		}
		if len(requestBody.IncludedTypes) != 8 {
			t.Errorf("request includedTypes = %v, want exactly restaurant, ice_cream_shop, dessert_shop, cafe, coffee_shop, sandwich_shop, salad_shop, deli", requestBody.IncludedTypes)
		}
		for _, placeType := range []string{
			"restaurant", "ice_cream_shop", "dessert_shop", "cafe", "coffee_shop",
			"sandwich_shop", "salad_shop", "deli",
		} {
			if !included[placeType] {
				t.Errorf("request includedTypes missing %q: %v", placeType, requestBody.IncludedTypes)
			}
		}
		excluded := make(map[string]bool, len(requestBody.ExcludedPrimaryTypes))
		for _, primaryType := range requestBody.ExcludedPrimaryTypes {
			excluded[primaryType] = true
		}
		for _, primaryType := range []string{
			"hypermarket", "hotel", "store", "supermarket", "department_store",
			"convenience_store", "grocery_store", "shopping_mall",
		} {
			if !excluded[primaryType] {
				t.Errorf("request excludedPrimaryTypes missing %q: %v", primaryType, requestBody.ExcludedPrimaryTypes)
			}
		}
		if fail1st && calls.Add(1) == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(gSample))
	}))
}

func TestGoogleProviderMapping(t *testing.T) {
	srv := gServer(t, false)
	defer srv.Close()
	p := NewGooglePlacesProvider("test-key", srv.URL)
	result, err := p.SearchNearby(context.Background(), 25.0478, 121.5170, 1000, nil)
	if err != nil || len(result.Restaurants) != 8 {
		t.Fatalf("want 8 restaurants, got %d err %v", len(result.Restaurants), err)
	}
	byPID := map[string]Restaurant{}
	for _, r := range result.Restaurants {
		byPID[r.PlaceID] = r
	}
	for _, excludedID := range []string{"gp-hypermarket", "gp-hotel", "gp-missing-primary"} {
		if _, ok := byPID[excludedID]; ok {
			t.Errorf("primaryType 不符合餐廳正面表列的 %s 必須排除", excludedID)
		}
	}
	if _, ok := byPID["gp-noodle"]; !ok {
		t.Error("primaryType=noodle_shop 必須保留")
	}
	rejected := make(map[string]bool, len(result.RejectedPlaceIDs))
	for _, rejectedID := range result.RejectedPlaceIDs {
		rejected[rejectedID] = true
	}
	for _, rejectedID := range []string{"gp-hypermarket", "gp-hotel", "gp-missing-primary"} {
		if !rejected[rejectedID] {
			t.Errorf("client 端拒絕的 %s 必須回傳供快取逐出：%v", rejectedID, result.RejectedPlaceIDs)
		}
	}
	closed, ok := byPID["gp-7"]
	if !ok || !closed.Closed {
		t.Errorf("CLOSED_PERMANENTLY place must be returned with Closed=true: %+v", closed)
	}
	sushi, ok := byPID["gp-1"]
	if !ok {
		t.Fatal("OPERATIONAL place gp-1 must be kept")
	}
	if sushi.Closed {
		t.Error("OPERATIONAL place gp-1 must have Closed=false")
	}
	if sushi.Name != "山本壽司" || sushi.PriceLevel != 2 || sushi.Rating != 4.3 {
		t.Errorf("基本欄位對映錯誤：%+v", sushi)
	}
	if sushi.PrimaryType != "sushi_restaurant" {
		t.Errorf("primaryType 必須帶入快取判斷欄位，got %q", sushi.PrimaryType)
	}
	if sushi.TimeZone != "Asia/Taipei" {
		t.Errorf("timeZone.id 必須帶入營業時段判定用的時區，got %q", sushi.TimeZone)
	}
	if !hasTag(sushi.CuisineTags, "japanese") {
		t.Errorf("types 應映到 japanese：%v", sushi.CuisineTags)
	}
	if !sushi.Hours.IsOpenAt(at(time.Monday, 12, 0)) || sushi.Hours.IsOpenAt(at(time.Monday, 23, 0)) {
		t.Error("一般營業時段轉換錯誤")
	}
	late := byPID["gp-2"]
	// gp-2 的 fixture 是 types 只有 restaurant、servesVegetarianFood 為 true 的葷店。
	// Google 那個欄位表示「菜單有素的」，不是「素食餐廳」（2026-08-16 實測 36% 命中率，
	// 含雞湯店與港式飲茶）。vegetarian 是 DietaryRequires 的嚴格禁忌（engine.go hardExclude），
	// 誤放行的代價是素食者吃到葷的。fixture 的 JSON 欄位刻意留著：Go 忽略未知欄位，
	// 所以這道斷言在 gPlace 移除該欄位之後依然有效——有人把分支加回來就立刻紅。
	if hasTag(late.CuisineTags, "vegetarian_friendly") {
		t.Errorf("servesVegetarianFood 不得產出 vegetarian_friendly：%v", late.CuisineTags)
	}
	if late.PriceLevel != weights.PriceLevelUnknown {
		t.Errorf("缺 priceLevel 應為 PriceLevelUnknown，got %d", late.PriceLevel)
	}
	if !late.Hours.IsOpenAt(at(time.Saturday, 1, 0)) || late.Hours.IsOpenAt(at(time.Saturday, 3, 0)) {
		t.Error("跨夜時段轉換錯誤")
	}
	breakfast := byPID["gp-3"]
	if !breakfast.Hours.IsOpenAt(at(time.Wednesday, 4, 0)) {
		t.Error("無 close 的單一 period 應視為 24/7")
	}
	long := byPID["gp-4"]
	for _, tc := range []struct {
		name string
		at   time.Time
		open bool
	}{
		{"週五開門前", at(time.Friday, 9, 0), false},
		{"週五上午", at(time.Friday, 11, 0), true},
		{"週五深夜", at(time.Friday, 23, 30), true},
		{"週六上午", at(time.Saturday, 11, 0), true},
		{"週六關門後", at(time.Saturday, 13, 0), false},
	} {
		t.Run("multi-day/"+tc.name, func(t *testing.T) {
			if got := long.Hours.IsOpenAt(tc.at); got != tc.open {
				t.Errorf("IsOpenAt() = %v, want %v；hours=%v", got, tc.open, long.Hours)
			}
		})
	}
	weekend := byPID["gp-5"]
	for _, tc := range []struct {
		name string
		at   time.Time
		open bool
	}{
		{"週五開門前", at(time.Friday, 16, 0), false},
		{"週六中午", at(time.Saturday, 12, 0), true},
		{"週六深夜", at(time.Saturday, 23, 30), true},
		{"週日凌晨", at(time.Sunday, 1, 0), true},
		{"週日關門後", at(time.Sunday, 3, 0), false},
	} {
		t.Run("multi-day-close-before-open/"+tc.name, func(t *testing.T) {
			if got := weekend.Hours.IsOpenAt(tc.at); got != tc.open {
				t.Errorf("IsOpenAt() = %v, want %v；hours=%v", got, tc.open, weekend.Hours)
			}
		})
	}
	unknown, ok := byPID["gp-6"]
	if !ok {
		t.Fatal("place without businessStatus gp-6 must be kept")
	}
	if unknown.Closed {
		t.Error("place without businessStatus gp-6 must have Closed=false")
	}
	if len(unknown.Hours) != 0 {
		t.Errorf("缺 regularOpeningHours 應保留為未知（empty map），got %v", unknown.Hours)
	}
}

func TestGoogleProviderRetries(t *testing.T) {
	srv := gServer(t, true)
	defer srv.Close()
	p := NewGooglePlacesProvider("test-key", srv.URL)
	result, err := p.SearchNearby(context.Background(), 25.0478, 121.5170, 1000, nil)
	if err != nil || len(result.Restaurants) == 0 {
		t.Fatalf("第一次 500 應重試成功：err %v", err)
	}
}

func TestGoogleProviderErrorIncludesBodySnippet(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":{"message":"quota exceeded for this key"}}`))
	}))
	defer srv.Close()
	p := NewGooglePlacesProvider("test-key", srv.URL)
	_, err := p.SearchNearby(context.Background(), 25.0478, 121.5170, 1000, nil)
	if err == nil || !strings.Contains(err.Error(), "quota exceeded for this key") {
		t.Fatalf("non-200 error 應含 response body snippet，got %v", err)
	}
}

func TestGoogleSearchNearbyRequestEnvelopeDistance(t *testing.T) {
	type searchRequest struct {
		RankPreference      string `json:"rankPreference"`
		LocationRestriction struct {
			Circle struct {
				Radius float64 `json:"radius"`
			} `json:"circle"`
		} `json:"locationRestriction"`
		LocationBias struct {
			Circle struct {
				Radius float64 `json:"radius"`
			} `json:"circle"`
		} `json:"locationBias"`
	}

	requests := make(map[string]searchRequest)
	fieldMasks := make(map[string]string)
	var mu sync.Mutex
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body searchRequest
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode %s request: %v", r.URL.Path, err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		mu.Lock()
		requests[r.URL.Path] = body
		fieldMasks[r.URL.Path] = r.Header.Get("X-Goog-FieldMask")
		mu.Unlock()
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"places":[]}`))
	}))
	defer srv.Close()

	p := NewGooglePlacesProvider("test-key", srv.URL)
	if _, err := p.SearchNearby(context.Background(), 25.0478, 121.5170, 300, []string{"ramen"}); err != nil {
		t.Fatalf("SearchNearby: %v", err)
	}
	if calls.Load() != 2 {
		t.Fatalf("want one Nearby and one Text request, got %d", calls.Load())
	}
	mu.Lock()
	nearby := requests["/v1/places:searchNearby"]
	if nearby.RankPreference != "DISTANCE" || nearby.LocationRestriction.Circle.Radius != 3000 {
		t.Errorf("Nearby envelope/rank = radius %.0f, rank %q; want 3000/DISTANCE", nearby.LocationRestriction.Circle.Radius, nearby.RankPreference)
	}
	text := requests["/v1/places:searchText"]
	nearbyMask := fieldMasks["/v1/places:searchNearby"]
	textMask := fieldMasks["/v1/places:searchText"]
	mu.Unlock()
	if text.RankPreference != "DISTANCE" || text.LocationBias.Circle.Radius != 3000 {
		t.Errorf("Text envelope/rank = radius %.0f, rank %q; want 3000/DISTANCE", text.LocationBias.Circle.Radius, text.RankPreference)
	}
	if !strings.Contains(textMask, "nextPageToken") {
		t.Errorf("Text FieldMask must request top-level nextPageToken for paging: %q", textMask)
	}
	if strings.Contains(nearbyMask, "nextPageToken") {
		t.Errorf("Nearby FieldMask must not request Text-only nextPageToken: %q", nearbyMask)
	}
}

func TestGoogleSearchNearbyRadiusSubset(t *testing.T) {
	const nearbyPlaces = `{"places":[
  {"id":"near-200m","primaryType":"restaurant","displayName":{"text":"near-200m"},"types":["restaurant"],"location":{"latitude":25.0496,"longitude":121.5170}},
  {"id":"near-500m","primaryType":"restaurant","displayName":{"text":"near-500m"},"types":["restaurant"],"location":{"latitude":25.0523,"longitude":121.5170}},
  {"id":"near-900m","primaryType":"restaurant","displayName":{"text":"near-900m"},"types":["restaurant"],"location":{"latitude":25.0559,"longitude":121.5170}}
]}`
	textPlaces := strings.ReplaceAll(nearbyPlaces, "near-", "text-")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/places:searchNearby":
			_, _ = w.Write([]byte(nearbyPlaces))
		case "/v1/places:searchText":
			_, _ = w.Write([]byte(textPlaces))
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	p := NewGooglePlacesProvider("test-key", srv.URL)
	search := func(radiusM int) []string {
		t.Helper()
		result, err := p.SearchNearby(context.Background(), 25.0478, 121.5170, radiusM, []string{"ramen"})
		if err != nil {
			t.Fatalf("SearchNearby(%d): %v", radiusM, err)
		}
		ids := make([]string, len(result.Restaurants))
		for i, r := range result.Restaurants {
			ids[i] = r.PlaceID
		}
		return ids
	}

	got300 := search(300)
	got800 := search(800)
	if !slices.Equal(got300, []string{"near-200m", "text-200m"}) {
		t.Errorf("300m results = %v, want [near-200m text-200m]", got300)
	}
	if !slices.Equal(got800, []string{"near-200m", "near-500m", "text-200m", "text-500m"}) {
		t.Errorf("800m results = %v, want [near-200m near-500m text-200m text-500m]", got800)
	}
	for _, id := range got300 {
		if !slices.Contains(got800, id) {
			t.Errorf("IDs(300m) must be a subset of IDs(800m): %v is missing from %v", got300, got800)
		}
	}
}

const gFanoutNearby = `{"places":[
  {"id":"near-1","primaryType":"restaurant","displayName":{"text":"附近餐廳"},
   "types":["restaurant"],"location":{"latitude":25.0478,"longitude":121.5170}},
  {"id":"tx-2","primaryType":"restaurant","displayName":{"text":"重複餐廳"},
   "types":["restaurant"],"location":{"latitude":25.0479,"longitude":121.5171}}
]}`

const gFanoutRamen = `{"places":[
  {"id":"tx-1","primaryType":"noodle_shop","displayName":{"text":"麵框框"},
   "types":["noodle_shop"],"location":{"latitude":25.0478,"longitude":121.5170}},
  {"id":"tx-2","primaryType":"restaurant","displayName":{"text":"重複餐廳"},
   "types":["restaurant"],"location":{"latitude":25.0479,"longitude":121.5171}},
  {"id":"tx-3","primaryType":"dessert_shop","displayName":{"text":"甜點專門店"},
   "types":["dessert_shop"],"location":{"latitude":25.0477,"longitude":121.5169}},
  {"id":"tx-4","primaryType":"cafe","displayName":{"text":"純咖啡吧"},
   "types":["cafe","food"],"location":{"latitude":25.0476,"longitude":121.5168}},
  {"id":"tx-5","primaryType":"cafe","displayName":{"text":"供餐咖啡館"},
   "types":["cafe","restaurant"],"location":{"latitude":25.0475,"longitude":121.5167}},
  {"id":"tx-out","primaryType":"restaurant","displayName":{"text":"圈外餐廳"},
   "types":["restaurant"],"location":{"latitude":25.2000,"longitude":121.5170}}
]}`

// fake 端點：nearby 回 2 家一般餐廳；「拉麵」text 回 3 筆——
// tx-1 noodle_shop 麵框框（無 ramen type，應靠 query match 標上）、
// tx-2 與 nearby 重複的 place_id（驗 place_id 合併＋match 併入既有列）、
// tx-3 dessert_shop（tier1 衝突，match 應被拒）；
// 「甜點」text 固定 500（驗單支失敗容忍）。
func TestGoogleSearchNearbyCuisineFanOut(t *testing.T) {
	var nearbyCalls, ramenCalls, dessertCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/places:searchNearby":
			nearbyCalls.Add(1)
			_, _ = w.Write([]byte(gFanoutNearby))
		case "/v1/places:searchText":
			var body struct {
				TextQuery string `json:"textQuery"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode text search body: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			switch body.TextQuery {
			case "拉麵":
				ramenCalls.Add(1)
				_, _ = w.Write([]byte(gFanoutRamen))
			case "甜點":
				dessertCalls.Add(1)
				w.WriteHeader(http.StatusInternalServerError)
			default:
				t.Errorf("unexpected textQuery %q", body.TextQuery)
				w.WriteHeader(http.StatusBadRequest)
			}
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	p := NewGooglePlacesProvider("test-key", srv.URL)
	result, err := p.SearchNearby(context.Background(), 25.0478, 121.5170, 1000, []string{"ramen", "dessert"})
	if err != nil {
		t.Fatalf("單支 text search 失敗不應讓整體降級：%v", err)
	}
	if nearbyCalls.Load() != 1 || ramenCalls.Load() != 1 || dessertCalls.Load() != 2 {
		t.Errorf("fan-out calls nearby=%d ramen=%d dessert=%d，want 1/1/2", nearbyCalls.Load(), ramenCalls.Load(), dessertCalls.Load())
	}

	byID := make(map[string]Restaurant, len(result.Restaurants))
	counts := map[string]int{}
	for _, restaurant := range result.Restaurants {
		byID[restaurant.PlaceID] = restaurant
		counts[restaurant.PlaceID]++
	}
	if counts["tx-2"] != 1 || !slices.Equal(byID["tx-2"].QueryMatches, []string{"ramen"}) {
		t.Errorf("重複 place_id 應合併且保留 match，count=%d restaurant=%+v", counts["tx-2"], byID["tx-2"])
	}
	if got, ok := byID["tx-1"]; !ok || !slices.Equal(got.QueryMatches, []string{"ramen"}) || hasTag(got.CuisineTags, "ramen") {
		t.Errorf("tx-1 應只靠 query match 命中 ramen，got %+v", got)
	}
	if got, ok := byID["tx-3"]; !ok || len(got.QueryMatches) != 0 {
		t.Errorf("tier1 只拒 ramen match、不移除甜點店，got %+v", got)
	}
	if got, ok := byID["tx-4"]; !ok || len(got.QueryMatches) != 0 {
		t.Errorf("純 cafe 無供餐證據應拒熱食 match，got %+v", got)
	}
	if got := byID["tx-5"]; !slices.Equal(got.QueryMatches, []string{"ramen"}) {
		t.Errorf("cafe 有 restaurant 證據應收熱食 match，got %+v", got)
	}
	if _, ok := byID["tx-out"]; ok {
		t.Error("Text Search 圈外結果必須經 haversine 硬過濾")
	}
	if _, nearbyOK := byID["near-1"]; !nearbyOK {
		t.Error("單支失敗時 nearby 結果必須保留")
	}
	if !slices.Equal(result.UnfulfilledTerms, []string{"dessert"}) {
		t.Errorf("重試後仍失敗的定向檢索詞必須回報，got %v", result.UnfulfilledTerms)
	}
}

// 自訂菜系：原文直接當 textQuery，命中標回原 key。泰式店沒有任何 canonical tag，
// 自訂詞也不在 HotMealCuisines，衝突防護不得拒收這筆 match。
func TestGoogleSearchNearbyCustomCuisineQueriesRawText(t *testing.T) {
	var mu sync.Mutex
	var queries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/places:searchNearby" {
			_, _ = w.Write([]byte(`{"places":[]}`))
			return
		}
		var body struct {
			TextQuery string `json:"textQuery"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode text search body: %v", err)
		}
		mu.Lock()
		queries = append(queries, body.TextQuery)
		mu.Unlock()
		_, _ = w.Write([]byte(`{"places":[{"id":"thai-1","primaryType":"thai_restaurant","displayName":{"text":"泰式小館"},"types":["restaurant","thai_restaurant"],"location":{"latitude":25.0479,"longitude":121.5170}}]}`))
	}))
	defer srv.Close()

	result, err := NewGooglePlacesProvider("test-key", srv.URL).SearchNearby(context.Background(), 25.0478, 121.5170, 1000, []string{"custom:泰式"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(queries, []string{"泰式"}) {
		t.Errorf("textQuery = %v，want 原文 [泰式]", queries)
	}
	if len(result.Restaurants) != 1 || !slices.Equal(result.Restaurants[0].QueryMatches, []string{"custom:泰式"}) {
		t.Errorf("自訂詞命中應標回原 key，got %+v", result.Restaurants)
	}
}

func TestGoogleSearchNearbyDessertEvidenceUsesCanonicalConflictGate(t *testing.T) {
	const nearby = `{"places":[
  {"id":"hotpot-nearby","primaryType":"hot_pot_restaurant","displayName":{"text":"附近火鍋"},"types":["restaurant","hot_pot_restaurant"],"location":{"latitude":25.0478,"longitude":121.5170}}
]}`
	const dessertText = `{"places":[
  {"id":"hotpot-nearby","primaryType":"hot_pot_restaurant","displayName":{"text":"附近火鍋"},"types":["restaurant","hot_pot_restaurant"],"location":{"latitude":25.0478,"longitude":121.5170}},
  {"id":"ramen-text","primaryType":"ramen_restaurant","displayName":{"text":"拉麵店"},"types":["restaurant","ramen_restaurant"],"location":{"latitude":25.0479,"longitude":121.5170}},
  {"id":"dessert-text","primaryType":"dessert_shop","displayName":{"text":"甜點店"},"types":["dessert_shop"],"location":{"latitude":25.0480,"longitude":121.5170}},
  {"id":"cafe-text","primaryType":"cafe","displayName":{"text":"咖啡店"},"types":["cafe"],"location":{"latitude":25.0481,"longitude":121.5170}},
  {"id":"generic-text","primaryType":"restaurant","displayName":{"text":"通用餐廳"},"types":["restaurant"],"location":{"latitude":25.0482,"longitude":121.5170}}
]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/places:searchNearby":
			_, _ = w.Write([]byte(nearby))
		case "/v1/places:searchText":
			_, _ = w.Write([]byte(dessertText))
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	result, err := NewGooglePlacesProvider("test-key", srv.URL).SearchNearby(
		context.Background(), 25.0478, 121.5170, 1000, []string{"dessert"})
	if err != nil {
		t.Fatalf("SearchNearby: %v", err)
	}
	byID := make(map[string]Restaurant, len(result.Restaurants))
	for _, restaurant := range result.Restaurants {
		byID[restaurant.PlaceID] = restaurant
	}
	for _, placeID := range []string{"hotpot-nearby", "ramen-text"} {
		if restaurant, ok := byID[placeID]; !ok || len(restaurant.QueryMatches) != 0 {
			t.Errorf("canonical hot meal %s must stay but reject dessert evidence: %+v", placeID, restaurant)
		}
	}
	for _, placeID := range []string{"dessert-text", "cafe-text", "generic-text"} {
		if restaurant, ok := byID[placeID]; !ok || !slices.Equal(restaurant.QueryMatches, []string{"dessert"}) {
			t.Errorf("non-conflicting dessert Text hit %s must retain dessert evidence: %+v", placeID, restaurant)
		}
	}
	if restaurant, ok := byID["hotpot-nearby"]; !ok || !hasTag(restaurant.CuisineTags, "hotpot") {
		t.Errorf("rejecting query evidence must not delete Nearby/general restaurant: %+v", restaurant)
	}
}

// 2026-10-01 線上實測：「台式料理」召回泰式店、「印度料理」召回印尼店，開菜系過濾仍進池。
func TestQueryMatchRejectsForeignNationalPrimaryType(t *testing.T) {
	for _, tc := range []struct {
		cuisine, primaryType string
		reject               bool
	}{
		{"taiwanese", "thai_restaurant", true},       // 頌丹樂 泰式伊善料理
		{"taiwanese", "vietnamese_restaurant", true}, // 使用者回報的越南料理
		{"indian", "indonesian_restaurant", true},    // RUMAH MAKAN NITA INDO
		{"taiwanese", "japanese_restaurant", true},
		{"indian", "japanese_curry_restaurant", true}, // 已接受的副作用：日式咖哩不算印度
		{"japanese", "ramen_restaurant", false},
		{"taiwanese", "seafood_restaurant", false}, // 台灣添虱目魚：品類不是國別
		{"taiwanese", "chinese_restaurant", false}, // 跨國別通用型交給 query match
		{"fast_food", "korean_restaurant", false},  // Bonchon：速食是品類
		{"ramen", "chinese_noodle_restaurant", false},
	} {
		p := gPlace{PrimaryType: tc.primaryType, Types: []string{"restaurant", tc.primaryType}}
		if got := gRejectQueryMatch(tc.cuisine, p); got != tc.reject {
			t.Errorf("gRejectQueryMatch(%s, %s) = %v, want %v", tc.cuisine, tc.primaryType, got, tc.reject)
		}
	}
	// 連鎖合併後的繼承 match 也要重跑同一道閘門
	got := filterInheritedMatches(Restaurant{PrimaryType: "thai_restaurant"}, []string{"fast_food", "taiwanese"})
	if !slices.Equal(got, []string{"fast_food"}) {
		t.Errorf("inherited matches = %v, want [fast_food]", got)
	}
	for gt := range foreignCuisinePrimaryTypes {
		if _, waived := googleTypesDeliberatelyUnmapped[gt]; !waived {
			t.Errorf("%s 在 foreignCuisinePrimaryTypes 卻不在 googleTypesDeliberatelyUnmapped", gt)
		}
	}
	// gRejectQueryMatch 對非熱食提早 return，filterInheritedMatches 沒有——國別必須是熱食，兩條路徑才一致
	for c := range weights.NationalCuisines {
		if !weights.HotMealCuisines[c] {
			t.Errorf("NationalCuisines 的 %s 不在 HotMealCuisines", c)
		}
	}
}

func TestGoogleSearchNearbyTaiwanesePagingDedupesAndCapsCalls(t *testing.T) {
	type textRequest struct {
		TextQuery string `json:"textQuery"`
		PageToken string `json:"pageToken"`
	}
	var (
		mu        sync.Mutex
		textCalls []textRequest
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/places:searchNearby" {
			_, _ = w.Write([]byte(`{"places":[]}`))
			return
		}
		if r.URL.Path != "/v1/places:searchText" {
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var request textRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode text request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		mu.Lock()
		textCalls = append(textCalls, request)
		callNumber := len(textCalls)
		mu.Unlock()
		if callNumber == 5 {
			t.Errorf("a fifth Taiwanese Text call escaped the four-call ceiling: %+v", request)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		switch request.TextQuery + "/" + request.PageToken {
		case "台式料理/":
			_, _ = w.Write([]byte(`{"places":[{"id":"tw-noodle","primaryType":"noodle_shop","displayName":{"text":"台式麵店"},"types":["noodle_shop"],"location":{"latitude":25.0478,"longitude":121.5170}}],"nextPageToken":"taiwanese-page-2"}`))
		case "台式料理/taiwanese-page-2":
			_, _ = w.Write([]byte(`{"places":[{"id":"tw-shared","primaryType":"restaurant","displayName":{"text":"台式小店"},"types":["restaurant"],"location":{"latitude":25.0479,"longitude":121.5170}}],"nextPageToken":"taiwanese-page-3"}`))
		case "台灣小吃/":
			_, _ = w.Write([]byte(`{"places":[{"id":"tw-shared","primaryType":"restaurant","displayName":{"text":"台式小店"},"types":["restaurant"],"location":{"latitude":25.0479,"longitude":121.5170}}],"nextPageToken":"snack-page-2"}`))
		case "台灣小吃/snack-page-2":
			_, _ = w.Write([]byte(`{"places":[{"id":"tw-dumpling","primaryType":"dumpling_restaurant","displayName":{"text":"水餃店"},"types":["dumpling_restaurant"],"location":{"latitude":25.0480,"longitude":121.5170}}],"nextPageToken":"snack-page-3"}`))
		case "台式料理/taiwanese-page-3", "台灣小吃/snack-page-3":
			_, _ = w.Write([]byte(`{"places":[],"nextPageToken":"still-more"}`))
		default:
			t.Errorf("unexpected Taiwanese text request %+v", request)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer srv.Close()

	result, err := NewGooglePlacesProvider("test-key", srv.URL).SearchNearby(
		context.Background(), 25.0478, 121.5170, 1000, []string{"taiwanese"})
	if err != nil {
		t.Fatalf("SearchNearby: %v", err)
	}
	mu.Lock()
	calls := append([]textRequest(nil), textCalls...)
	mu.Unlock()
	if len(calls) != 4 {
		t.Fatalf("Taiwanese Text calls = %d, want exactly the four-call ceiling; calls=%+v", len(calls), calls)
	}
	if len(result.Restaurants) != 3 {
		t.Fatalf("Taiwanese results must dedupe by place ID, got %+v", result.Restaurants)
	}
	for _, restaurant := range result.Restaurants {
		if !slices.Equal(restaurant.QueryMatches, []string{"taiwanese"}) || hasTag(restaurant.CuisineTags, "taiwanese") {
			t.Errorf("Taiwanese retrieval must be room-scoped evidence only: %+v", restaurant)
		}
	}
	if len(result.UnfulfilledTerms) != 0 {
		t.Errorf("successful Taiwanese pages must not be unfulfilled: %v", result.UnfulfilledTerms)
	}
}

func TestGoogleSearchNearbyTaiwanesePagingStopsOnEmptyToken(t *testing.T) {
	var textCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/places:searchNearby" {
			_, _ = w.Write([]byte(`{"places":[]}`))
			return
		}
		textCalls.Add(1)
		_, _ = w.Write([]byte(`{"places":[],"nextPageToken":""}`))
	}))
	defer srv.Close()

	result, err := NewGooglePlacesProvider("test-key", srv.URL).SearchNearby(
		context.Background(), 25.0478, 121.5170, 1000, []string{"taiwanese"})
	if err != nil {
		t.Fatalf("SearchNearby: %v", err)
	}
	// 兩支台式查詢詞各打一頁：空 token 不翻第二頁
	if got := int(textCalls.Load()); got != 2 {
		t.Fatalf("Text calls = %d, want 2", got)
	}
	if len(result.UnfulfilledTerms) != 0 {
		t.Fatalf("decoded empty-token pages must remain fulfilled: %v", result.UnfulfilledTerms)
	}
}

func TestGoogleSearchNearbyTaiwaneseStopsOnCancellation(t *testing.T) {
	var requests, pageTwoRequests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/places:searchText" {
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var request struct {
			PageToken string `json:"pageToken"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
		}
		requests.Add(1)
		if request.PageToken != "" {
			pageTwoRequests.Add(1)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"places":[{"id":"tw-cancel-page-one","primaryType":"noodle_shop","displayName":{"text":"取消前頁一"},"types":["noodle_shop"],"location":{"latitude":25.0478,"longitude":121.5170}}],"nextPageToken":"page-2"}`))
	}))
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	provider := NewGooglePlacesProvider("test-key", srv.URL).(*googleProvider)
	provider.client = &http.Client{Transport: roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		response, err := http.DefaultTransport.RoundTrip(r)
		if err != nil || r.URL.Path != "/v1/places:searchText" {
			return response, err
		}
		response.Body = &cancelOnCloseReadCloser{ReadCloser: response.Body, cancel: cancel}
		return response, nil
	})}
	var textCalls, partialFailures atomic.Int32
	out := provider.taiwaneseTextSearch(ctx, 25.0478, 121.5170, 1000, &textCalls, &partialFailures)
	// 兩個查詢詞並行發車：第 1 頁可能都已在途（各至多一支），但任何一頁解完觸發取消後都不得再翻頁。
	if len(out.rs) == 0 {
		t.Fatalf("page one must decode before cancellation: %+v", out.rs)
	}
	for _, r := range out.rs {
		if r.PlaceID != "tw-cancel-page-one" {
			t.Fatalf("only page-one results may survive cancellation: %+v", out.rs)
		}
	}
	if got := pageTwoRequests.Load(); got != 0 {
		t.Fatalf("cancellation after page-one decode must send no page two, got %d page-two requests", got)
	}
	// 守住「取消後不再發請求」的是 textCalls（數的是嘗試次數）：ctx 已取消的 client.Do 根本不上線，
	// 下面的 server 端 requests 看不到那種回歸
	if got := textCalls.Load(); got > 2 {
		t.Fatalf("each query may send at most its page one before cancellation, got %d Text calls", got)
	}
	if got := requests.Load(); got > 2 {
		t.Fatalf("each query may send at most its page one before cancellation, got %d requests", got)
	}
	if got := partialFailures.Load(); got != 0 {
		t.Fatalf("cancellation must not become a partial failure, got %d", got)
	}
	if out.failedTerm != "" {
		t.Fatalf("cancellation must not mark the term unfulfilled: %q", out.failedTerm)
	}
}

// 兩個台式查詢詞要同時在途：第 1 頁都到了才放行，循序實作會卡在第一支直到逾時。
// 第二個詞刻意先完成（第一個詞的頁 1 要等第二個詞翻到頁 2 才回應），結果仍須依查詢詞原順序串接——
// 按完成先後串接會讓 SearchNearby 的 first-wins 合併失去決定性。
func TestTaiwaneseTextSearchRunsQueriesConcurrentlyInQueryOrder(t *testing.T) {
	queries := weights.CuisineSearchQueries["taiwanese"]
	if len(queries) != 2 {
		t.Fatalf("this test pins the two-query layout, got %v", queries)
	}
	var arrived atomic.Int32
	bothInFlight := make(chan struct{})
	secondPageTwo := make(chan struct{})
	wait := func(ch <-chan struct{}, what string) bool {
		select {
		case <-ch:
			return true
		case <-time.After(3 * time.Second):
			t.Errorf("等不到%s", what)
			return false
		}
	}
	place := func(id string) string {
		return `{"id":"` + id + `","primaryType":"noodle_shop","displayName":{"text":"` + id + `"},"types":["noodle_shop"],"location":{"latitude":25.0478,"longitude":121.5170}}`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			TextQuery string `json:"textQuery"`
			PageToken string `json:"pageToken"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if request.PageToken == "" {
			if arrived.Add(1) == 2 {
				close(bothInFlight)
			}
			if !wait(bothInFlight, "兩個查詢詞的第 1 頁同時在途") {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
		}
		switch request.TextQuery + "/" + request.PageToken {
		case queries[0] + "/":
			if !wait(secondPageTwo, "第二個查詢詞翻到第 2 頁") {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			_, _ = w.Write([]byte(`{"places":[` + place("tw-first-query") + `]}`))
		case queries[1] + "/":
			_, _ = w.Write([]byte(`{"places":[` + place("tw-second-query-page-one") + `],"nextPageToken":"second-page-2"}`))
		case queries[1] + "/second-page-2":
			close(secondPageTwo)
			_, _ = w.Write([]byte(`{"places":[` + place("tw-second-query-page-two") + `]}`))
		default:
			t.Errorf("unexpected Taiwanese text request %+v", request)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer srv.Close()

	provider := NewGooglePlacesProvider("test-key", srv.URL).(*googleProvider)
	var textCalls, partialFailures atomic.Int32
	out := provider.taiwaneseTextSearch(context.Background(), 25.0478, 121.5170, 1000, &textCalls, &partialFailures)
	var ids []string
	for _, r := range out.rs {
		ids = append(ids, r.PlaceID)
	}
	if want := []string{"tw-first-query", "tw-second-query-page-one", "tw-second-query-page-two"}; !slices.Equal(ids, want) {
		t.Fatalf("results must concatenate in query order, got %v want %v", ids, want)
	}
	if textCalls.Load() != 3 || partialFailures.Load() != 0 || out.failedTerm != "" {
		t.Fatalf("textCalls=%d partialFailures=%d failedTerm=%q, want 3/0/\"\"", textCalls.Load(), partialFailures.Load(), out.failedTerm)
	}
}

func TestGoogleSearchNearbyTaiwanesePartialFailures(t *testing.T) {
	const pageOne = `{"places":[{"id":"tw-page-one","primaryType":"noodle_shop","displayName":{"text":"頁一麵店"},"types":["noodle_shop"],"location":{"latitude":25.0478,"longitude":121.5170}}],"nextPageToken":"page-2"}`
	const secondQuery = `{"places":[{"id":"tw-second-query-page-one","primaryType":"dumpling_restaurant","displayName":{"text":"第二查詢水餃"},"types":["dumpling_restaurant"],"location":{"latitude":25.0479,"longitude":121.5170}}]}`
	for _, tc := range []struct {
		name            string
		successes       map[string]string
		wantRequests    []string
		wantID          string
		wantUnfulfilled []string
	}{
		{"page two failure retains page one", map[string]string{"台式料理/": pageOne}, []string{"台式料理/", "台式料理/page-2", "台灣小吃/"}, "tw-page-one", nil},
		{"second query succeeds after first query failure", map[string]string{"台灣小吃/": secondQuery}, []string{"台式料理/", "台灣小吃/"}, "tw-second-query-page-one", nil},
		{"both first pages fail without retry", nil, []string{"台式料理/", "台灣小吃/"}, "", []string{"taiwanese"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var requests []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.URL.Path == "/v1/places:searchNearby" {
					_, _ = w.Write([]byte(`{"places":[]}`))
					return
				}
				var request struct {
					TextQuery string `json:"textQuery"`
					PageToken string `json:"pageToken"`
				}
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
					t.Error(err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				key := request.TextQuery + "/" + request.PageToken
				mu.Lock()
				requests = append(requests, key)
				mu.Unlock()
				if body, ok := tc.successes[key]; ok {
					_, _ = w.Write([]byte(body))
				} else {
					w.WriteHeader(http.StatusInternalServerError)
				}
			}))
			t.Cleanup(srv.Close)
			result, err := NewGooglePlacesProvider("test-key", srv.URL).SearchNearby(context.Background(), 25.0478, 121.5170, 1000, []string{"taiwanese"})
			if err != nil {
				t.Fatal(err)
			}
			mu.Lock()
			gotRequests := append([]string(nil), requests...)
			mu.Unlock()
			// 兩個查詢詞並行，跨詞的到達順序不固定；同詞的頁 2 本來就要等頁 1 的 token
			slices.Sort(gotRequests)
			if !slices.Equal(gotRequests, tc.wantRequests) {
				t.Fatalf("requests=%v, want %v without retries", gotRequests, tc.wantRequests)
			}
			if tc.wantID != "" {
				if len(result.Restaurants) != 1 || result.Restaurants[0].PlaceID != tc.wantID || !slices.Equal(result.Restaurants[0].QueryMatches, []string{"taiwanese"}) {
					t.Fatalf("successful page lost: %+v", result)
				}
			} else if len(result.Restaurants) != 0 {
				t.Fatalf("failed pages produced restaurants: %+v", result)
			}
			if !slices.Equal(result.UnfulfilledTerms, tc.wantUnfulfilled) {
				t.Fatalf("unfulfilled=%v, want %v", result.UnfulfilledTerms, tc.wantUnfulfilled)
			}
		})
	}
}

func TestGoogleSearchNearbyFailureFailsWholeSearch(t *testing.T) {
	var nearbyCalls, textCalls atomic.Int32
	textStarted := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/places:searchNearby" {
			if nearbyCalls.Add(1) == 1 {
				select {
				case <-textStarted:
				case <-time.After(5 * time.Second):
					t.Error("text search 未並行啟動")
				}
			}
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		if textCalls.Add(1) == 1 {
			close(textStarted)
		}
		_, _ = io.Copy(io.Discard, r.Body)
		select {
		case <-r.Context().Done():
		case <-time.After(30 * time.Second):
			t.Error("text search 未收到 request context 取消")
		}
	}))
	defer srv.Close()

	p := NewGooglePlacesProvider("test-key", srv.URL)
	started := time.Now()
	if _, err := p.SearchNearby(context.Background(), 25.0478, 121.5170, 1000, []string{"ramen"}); err == nil {
		t.Fatal("nearby 重試後仍失敗必須讓整體失敗")
	}
	if elapsed := time.Since(started); elapsed >= 5*time.Second {
		t.Fatalf("nearby 確定失敗後應取消 text fan-out，elapsed=%v", elapsed)
	}
	if nearbyCalls.Load() != 2 {
		t.Fatalf("nearby 應維持重試一次，calls=%d", nearbyCalls.Load())
	}
	if textCalls.Load() != 1 {
		t.Fatalf("取消後 text 不應重試，calls=%d", textCalls.Load())
	}
}

func TestGoogleSearchNearbyQueryMatchesAreSortedAcrossCuisines(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/places:searchNearby" {
			_, _ = w.Write([]byte(`{"places":[]}`))
			return
		}
		_, _ = w.Write([]byte(`{"places":[{"id":"tx-both","primaryType":"restaurant","displayName":{"text":"雙命中餐廳"},"types":["restaurant"],"location":{"latitude":25.0478,"longitude":121.5170}}]}`))
	}))
	defer srv.Close()

	p := NewGooglePlacesProvider("test-key", srv.URL)
	result, err := p.SearchNearby(context.Background(), 25.0478, 121.5170, 1000, []string{"ramen", "hotpot"})
	if err != nil || len(result.Restaurants) != 1 {
		t.Fatalf("雙查詢同 place_id 應合成一列，got %d err %v", len(result.Restaurants), err)
	}
	if !slices.Equal(result.Restaurants[0].QueryMatches, []string{"hotpot", "ramen"}) {
		t.Fatalf("QueryMatches 應聯集並固定排序，got %v", result.Restaurants[0].QueryMatches)
	}
}

func TestChainKey(t *testing.T) {
	for _, tc := range []struct {
		name string
		want string
	}{
		{"麥當勞-台北民生餐廳", "麥當勞"},
		{"丸龜製麵 台北車站店", "丸龜製麵"},
		{"一蘭 台北本店", "一蘭"},
		{"Mo-Mo-Paradise", "Mo-Mo-Paradise"},
		{"金峰滷肉飯", "金峰滷肉飯"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := chainKey(tc.name); got != tc.want {
				t.Fatalf("chainKey(%q) = %q，want %q", tc.name, got, tc.want)
			}
		})
	}
}

func TestGoogleSearchNearbyDedupesChainToNearestBranch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/places:searchNearby" {
			_, _ = w.Write([]byte(`{"places":[]}`))
			return
		}
		var body struct {
			TextQuery string `json:"textQuery"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode text search body: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if body.TextQuery == "拉麵" {
			_, _ = w.Write([]byte(`{"places":[{"id":"chain-far","primaryType":"noodle_shop","displayName":{"text":"丸龜製麵 台北車站店"},"types":["noodle_shop"],"location":{"latitude":25.0520,"longitude":121.5170}}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"places":[{"id":"chain-near","primaryType":"noodle_shop","displayName":{"text":"丸龜製麵 信義店"},"types":["noodle_shop"],"location":{"latitude":25.0479,"longitude":121.5170}}]}`))
	}))
	defer srv.Close()

	p := NewGooglePlacesProvider("test-key", srv.URL)
	result, err := p.SearchNearby(context.Background(), 25.0478, 121.5170, 1000, []string{"ramen", "hotpot"})
	if err != nil || len(result.Restaurants) != 1 {
		t.Fatalf("同連鎖應只留一家，got %d err %v", len(result.Restaurants), err)
	}
	if got := result.Restaurants[0]; got.PlaceID != "chain-near" || !slices.Equal(got.QueryMatches, []string{"hotpot", "ramen"}) {
		t.Fatalf("應留最近分店並聯集 matches，got %+v", got)
	}
	if slices.Contains(result.RejectedPlaceIDs, "chain-far") {
		t.Fatalf("被連鎖去重分店不可進 RejectedPlaceIDs：%v", result.RejectedPlaceIDs)
	}
	if slices.Contains(result.DiscardedClosedPlaceIDs, "chain-far") {
		t.Fatalf("營業中的連鎖去重分店不可進 DiscardedClosedPlaceIDs：%v", result.DiscardedClosedPlaceIDs)
	}
}

func TestGoogleSearchNearbyTombstonesClosedBranches(t *testing.T) {
	const closed = `{"places":[{"id":"closed-near","businessStatus":"CLOSED_PERMANENTLY","primaryType":"restaurant","displayName":{"text":"一蘭 台北本店"},"types":["restaurant"],"location":{"latitude":25.0479,"longitude":121.5170}}]}`
	const open = `{"places":[{"id":"open-far","businessStatus":"OPERATIONAL","primaryType":"restaurant","displayName":{"text":"一蘭 信義店"},"types":["restaurant"],"location":{"latitude":25.0520,"longitude":121.5170}}]}`
	for _, tc := range []struct{ name, nearby, text string }{
		{"closed branch replaced by open branch", closed, open},
		{"closed branch discarded without replacement", open, closed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				body := tc.text
				if r.URL.Path == "/v1/places:searchNearby" {
					body = tc.nearby
				}
				_, _ = w.Write([]byte(body))
			}))
			t.Cleanup(srv.Close)
			result, err := NewGooglePlacesProvider("test-key", srv.URL).SearchNearby(context.Background(), 25.0478, 121.5170, 1000, []string{"ramen"})
			if err != nil || len(result.Restaurants) != 1 || result.Restaurants[0].PlaceID != "open-far" {
				t.Fatalf("open branch must survive: %+v err=%v", result, err)
			}
			if !slices.Contains(result.DiscardedClosedPlaceIDs, "closed-near") || slices.Contains(result.RejectedPlaceIDs, "closed-near") {
				t.Fatalf("closed branch must only be tombstoned: %+v", result)
			}
		})
	}
}

// 最近分店入口被標否時改留沒標否的分店，否則開無障礙模式時整組連鎖被排除；未知（nil）不算否，照距離。
// 兩種輸入順序都跑：留誰不能取決於 Google 回傳的先後。
func TestDedupeChainsAvoidsEntranceNoBranch(t *testing.T) {
	no, yes := new(false), new(true)
	for _, tc := range []struct {
		name                      string
		nearEntrance, farEntrance *bool
		want                      string
	}{
		{"最近標否、較遠未知 → 留較遠", no, nil, "far"},
		{"最近標否、較遠可進 → 留較遠", no, yes, "far"},
		{"兩家都標否 → 照距離", no, no, "near"},
		{"最近未知、較遠可進 → 照距離", nil, yes, "near"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			near := Restaurant{PlaceID: "near", Name: "連鎖品牌 台北店", PrimaryType: "restaurant", Lat: 25.0479, Lng: 121.5170, WheelchairEntrance: tc.nearEntrance}
			far := Restaurant{PlaceID: "far", Name: "連鎖品牌 信義店", PrimaryType: "restaurant", Lat: 25.0520, Lng: 121.5170, WheelchairEntrance: tc.farEntrance}
			for _, order := range [][]Restaurant{{near, far}, {far, near}} {
				got, _ := dedupeChains(order, 25.0478, 121.5170)
				if len(got) != 1 || got[0].PlaceID != tc.want {
					t.Fatalf("留存 %+v, want %s", got, tc.want)
				}
			}
		})
	}
}

func TestDedupeChainsFiltersTier1InheritedMatches(t *testing.T) {
	for _, tc := range []struct {
		name         string
		near         Restaurant
		farID, match string
	}{
		{"dessert rejects hot meal", Restaurant{PlaceID: "dessert-near", PrimaryType: "dessert_shop"}, "meal-far", "ramen"},
		{"hot meal rejects dessert", Restaurant{PlaceID: "hotpot-near", PrimaryType: "hot_pot_restaurant", CuisineTags: []string{"hotpot"}}, "generic-far", "dessert"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			near := tc.near
			near.Name = "連鎖品牌 台北店"
			near.Lat = 25.0479
			near.Lng = 121.5170
			got, _ := dedupeChains([]Restaurant{near, {PlaceID: tc.farID, Name: "連鎖品牌 信義店", PrimaryType: "restaurant", QueryMatches: []string{tc.match}, Lat: 25.0520, Lng: 121.5170}}, 25.0478, 121.5170)
			if len(got) != 1 || got[0].PlaceID != near.PlaceID || slices.Contains(got[0].QueryMatches, tc.match) {
				t.Fatalf("incompatible inherited match: %+v", got)
			}
		})
	}
}

// 降級模式的已接受代價（eng review T4）：只帶 chinese_restaurant 的真台菜，
// 在 provider 失敗走快取時沒有 canonical taiwanese、也沒有 query match（ADR-0006：
// query_matches 不進 restaurants 快取），cuisine_filter 開啟時會被硬排除。
// 主路徑靠「台式料理」定向檢索補回；本測試釘住降級側的行為，讓它是已知狀態不是意外。
func TestChineseOnlyRestaurantHasNoTaiwaneseSignalWithoutQueryMatch(t *testing.T) {
	r := gRestaurant(gPlace{Types: []string{"restaurant", "chinese_restaurant"}})
	if hasTag(r.CuisineTags, "taiwanese") {
		t.Errorf("chinese_restaurant 不應產出 canonical taiwanese：%v", r.CuisineTags)
	}
	if len(r.QueryMatches) != 0 {
		t.Errorf("未經 textSearch 的列不得帶 query match：%v", r.QueryMatches)
	}
}

// FieldMask 決定計費 SKU，而計費取請求中最高的那一階。servesVegetarianFood 屬
// Enterprise + Atmosphere（最貴），本專案要的其他欄位最高只到 Enterprise——所以在
// 2026-08-16 移除它之前，每一次 nearby 與 text search 都被計在最貴的一階。
// outdoorSeating、takeout、reviews、任何 serves* 欄位都會把它推回去，而成本回升
// 不會出現在任何測試、log 或 review 的直覺裡，只會出現在下個月的帳單。
// 刻意比對整串字面值而不是維護一份 Atmosphere 欄位黑名單：黑名單要手抄、會過期，
// 而且 Google 新增貴欄位時不會自己長出來（那正是本輪在拆的反模式）。
// SKU 對照：https://developers.google.com/maps/billing-and-pricing/sku-details
// 2026-09-30 加 timeZone：Nearby/Text Search 屬 Pro，低於既有的 Enterprise，不移動計費階。
// 2026-12-02 加 accessibilityOptions（無障礙模式）：同屬 Pro，不移動計費階。
func TestFieldMaskIsPinned(t *testing.T) {
	const want = "places.id,places.displayName,places.types,places.primaryType,places.priceLevel,places.location," +
		"places.formattedAddress,places.rating,places.businessStatus,places.regularOpeningHours,places.timeZone," +
		"places.accessibilityOptions"
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("X-Goog-FieldMask")
		_, _ = w.Write([]byte(`{"places":[]}`))
	}))
	defer srv.Close()
	g := NewGooglePlacesProvider("k", srv.URL)
	if _, err := g.SearchNearby(context.Background(), 25.0478, 121.5170, 1000, nil); err != nil {
		t.Fatalf("SearchNearby: %v", err)
	}
	if got != want {
		t.Errorf("FieldMask 變了。改動會移動計費 SKU，請在 PR 描述交代為什麼。\ngot  %q\nwant %q", got, want)
	}
}
