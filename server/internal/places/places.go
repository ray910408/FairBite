package places

import (
	"context"
	"math"
	"slices"
	"strings"
	"time"

	"server/internal/weights"
)

type OpeningHours map[string][][2]int

var weekdayKeys = [...]string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}

func minuteOfDay(t time.Time) int { return t.Hour()*60 + t.Minute() }

func (oh OpeningHours) IsOpenAt(t time.Time) bool {
	m := minuteOfDay(t)
	for _, span := range oh[weekdayKeys[t.Weekday()]] {
		open, close := span[0], span[1]
		if close > open && m >= open && m < close {
			return true
		}
		if close <= open && m >= open { // 跨夜段的當日部分
			return true
		}
	}
	prev := weekdayKeys[(int(t.Weekday())+6)%7]
	for _, span := range oh[prev] { // 前一日跨夜延伸到今天
		if span[1] <= span[0] && m < span[1] {
			return true
		}
	}
	return false
}

func findMidnightContinuation(spans [][2]int) ([2]int, bool) {
	for _, span := range spans {
		if span[0] == 0 {
			return span, true
		}
	}
	return [2]int{}, false
}

func (oh OpeningHours) continuousMinutesAfterMidnight(startDay time.Weekday, startMin int) int {
	minutes := 1440 - startMin
	for offset := 1; offset <= len(weekdayKeys); offset++ {
		nextSpans := oh[weekdayKeys[(int(startDay)+offset)%len(weekdayKeys)]]
		next, found := findMidnightContinuation(nextSpans)
		if !found {
			return minutes
		}
		minutes += next[1] - next[0]
		if next != [2]int{0, 1440} {
			return minutes
		}
	}
	// 七天都連續為 [0,1440]：視為不會打烊，回傳大值避免 closing-soon penalty。
	return minutes
}

func (oh OpeningHours) MinutesUntilClose(t time.Time) int {
	m := minuteOfDay(t)
	for _, span := range oh[weekdayKeys[t.Weekday()]] {
		open, closeMin := span[0], span[1]
		if closeMin > open && m >= open && m < closeMin {
			if closeMin == 1440 {
				return oh.continuousMinutesAfterMidnight(t.Weekday(), m)
			}
			return closeMin - m
		}
		if closeMin <= open && m >= open {
			return (1440 - m) + closeMin
		}
	}
	prev := weekdayKeys[(int(t.Weekday())+6)%7]
	for _, span := range oh[prev] {
		if span[1] <= span[0] && m < span[1] {
			return span[1] - m
		}
	}
	return -1
}

type Restaurant struct {
	ID          string
	PlaceID     string
	Name        string
	PrimaryType string
	CuisineTags []string
	PriceLevel  int
	Lat, Lng    float64
	Address     string
	Hours       OpeningHours
	TimeZone    string // IANA（Places timeZone.id）；"" = 未知，營業判定沿用 APP_TZ
	Rating      float64
	// WheelchairEntrance：Google accessibilityOptions；nil = 未知（台灣約一半沒給），不是「否」。
	WheelchairEntrance *bool
	// Closed 是 transient provider 訊號；UpsertRestaurants 不會持久化。
	Closed bool
	// QueryMatches 是 transient 檢索訊號（查詢命中，CONTEXT.md）：本次搜尋哪些菜系查詢
	// 命中了這家店；隨 room_candidates 落盤（round-trip 迴歸測試釘住），不進 restaurants 快取。
	// canonical tags 只來自 types 映射（ADR-0006）。
	QueryMatches []string
}

type PlacesSearchResult struct {
	Restaurants             []Restaurant
	RejectedPlaceIDs        []string // provider 已辨識但拒絕的列；handler 用既有 tombstone 路徑逐出快取
	DiscardedClosedPlaceIDs []string // 連鎖去重落選的歇業分店，供 handler 併入 closedIDs 做 tombstone；不是非餐廳逐出的 RejectedPlaceIDs
	// UnfulfilledTerms：本次要求了、但重試後仍未成功的定向檢索詞。
	// 菜系失敗只是少了補召回（spec §7 容忍不降級）；嚴格禁忌（DietaryRequires）失敗
	// 卻等於該成員零候選，而漂移閘門比對的是「要求的詞」不是「成功的詞」，攔不到。
	// handler 用它把「檢索失敗」與「真的沒有」在 422 回應裡分開：以 StrictDietaryTerms
	// 篩出嚴格禁忌子集後放進 unfulfilled_dietary_terms，菜系詞留在這裡只供 log 與測試。
	UnfulfilledTerms []string
}

type PlacesProvider interface {
	SearchNearby(ctx context.Context, lat, lng float64, radiusM int, cuisines []string) (PlacesSearchResult, error)
	// Source 是出身識別——寫入 restaurants.source 與快取 fallback 過濾都以此為準，
	// 勿再比對 place_id 前綴或 type assert。
	Source() string
}

const earthRadiusM = 6371000.0

type Bounds struct {
	South, North, West, East float64
}

// SearchBounds returns a conservative spherical envelope. West > East crosses
// the date line. A cap touching either pole covers every longitude.
func SearchBounds(lat, lng float64, radiusM int) Bounds {
	const rad = math.Pi / 180
	angle := float64(max(radiusM, 0))/earthRadiusM + 1e-12
	b := Bounds{max(-90, lat-angle/rad), min(90, lat+angle/rad), -180, 180}
	if b.South <= -90 || b.North >= 90 {
		return b
	}
	delta := math.Asin(min(1, math.Sin(angle)/math.Cos(lat*rad))) / rad
	b.West, b.East = lng-delta, lng+delta
	if b.West < -180 {
		b.West += 360
	}
	if b.East > 180 {
		b.East -= 360
	}
	return b
}

func Haversine(lat1, lng1, lat2, lng2 float64) float64 {
	const r = earthRadiusM
	toRad := func(d float64) float64 { return d * math.Pi / 180 }
	dLat, dLng := toRad(lat2-lat1), toRad(lng2-lng1)
	a := math.Sin(dLat/2)*math.Sin(dLat/2) +
		math.Cos(toRad(lat1))*math.Cos(toRad(lat2))*math.Sin(dLng/2)*math.Sin(dLng/2)
	return 2 * r * math.Asin(math.Sqrt(a))
}

// hasTag 同 engine 的 hasTag：一行 helper 兩個套件各留一份，不為它多開 export。
func hasTag(tags []string, want string) bool {
	return slices.Contains(tags, want)
}

type mockProvider struct{}

func NewMockProvider() PlacesProvider { return mockProvider{} }

func (mockProvider) Source() string { return "mock" }

func (mockProvider) SearchNearby(_ context.Context, lat, lng float64, radiusM int, cuisines []string) (PlacesSearchResult, error) {
	var out []Restaurant
	for _, r := range mockRestaurants {
		if Haversine(lat, lng, r.Lat, r.Lng) > float64(radiusM) {
			continue
		}
		// r 是值複本，設定 QueryMatches/TimeZone 不會污染共享的 mockRestaurants
		r.TimeZone = "Asia/Taipei" // mock 店全在台北，不隨 APP_TZ 漂移
		for _, c := range cuisines {
			// 自訂菜系沒有 tag 可比，以店名包含原文模擬 Google 的文字檢索
			text, custom := strings.CutPrefix(c, weights.CustomCuisinePrefix)
			if hasTag(r.CuisineTags, c) || custom && strings.Contains(r.Name, text) {
				r.QueryMatches = append(r.QueryMatches, c)
			}
		}
		out = append(out, r)
	}
	return PlacesSearchResult{Restaurants: out}, nil
}
