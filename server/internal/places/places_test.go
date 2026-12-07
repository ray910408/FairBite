package places

import (
	"context"
	"testing"
	"time"
)

func at(weekday time.Weekday, hh, mm int) time.Time {
	// 2026-08-02 是週日；加 weekday 天得到該星期各日
	base := time.Date(2026, 8, 2, 0, 0, 0, 0, time.Local)
	return base.AddDate(0, 0, int(weekday)).Add(time.Duration(hh)*time.Hour + time.Duration(mm)*time.Minute)
}

func TestOpeningHours(t *testing.T) {
	day := OpeningHours{"mon": {{660, 1350}}}
	night := OpeningHours{"fri": {{1020, 120}}}
	unordered := OpeningHours{"fri": {{1020, 1440}}, "sat": {{0, 1440}}, "sun": {{600, 1200}, {0, 120}}}
	for _, tc := range []struct {
		name  string
		hours OpeningHours
		now   time.Time
		want  bool
	}{
		{"一般時段營業", day, at(time.Monday, 12, 0), true},
		{"一般時段打烊", day, at(time.Monday, 23, 0), false},
		{"未定義星期", day, at(time.Tuesday, 12, 0), false},
		{"跨夜當天", night, at(time.Friday, 23, 0), true},
		{"跨夜翌日", night, at(time.Saturday, 1, 0), true},
		{"跨夜打烊", night, at(time.Saturday, 3, 0), false},
		{"未排序午夜延續", unordered, at(time.Sunday, 1, 0), true},
		{"未排序時段間歇", unordered, at(time.Sunday, 3, 0), false},
		{"未排序白天時段", unordered, at(time.Sunday, 11, 0), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.hours.IsOpenAt(tc.now); got != tc.want {
				t.Fatalf("IsOpenAt = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestMinutesUntilClose(t *testing.T) {
	split := OpeningHours{"fri": {{600, 1440}}, "sat": {{0, 720}}}
	unordered := OpeningHours{"fri": {{1020, 1440}}, "sat": {{0, 1440}}, "sun": {{600, 1200}, {0, 120}}}
	for _, tc := range []struct {
		name  string
		hours OpeningHours
		now   time.Time
		want  int
	}{
		{"一般打烊前", OpeningHours{"mon": {{660, 1350}}}, at(time.Monday, 22, 0), 30},
		{"跨夜翌日", OpeningHours{"fri": {{1020, 120}}}, at(time.Saturday, 1, 0), 60},
		{"跨夜當天累計", OpeningHours{"fri": {{1020, 120}}}, at(time.Friday, 23, 0), 180},
		{"拆分日期延續", split, at(time.Friday, 23, 0), 780},
		{"拆分日期即將打烊", split, at(time.Saturday, 11, 30), 30},
		{"未排序午夜延續", unordered, at(time.Saturday, 23, 30), 150},
		{"未排序白天時段", unordered, at(time.Sunday, 11, 0), 540},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.hours.MinutesUntilClose(tc.now); got != tc.want {
				t.Fatalf("MinutesUntilClose = %d, want %d", got, tc.want)
			}
		})
	}
	t.Run("24/7 無近期打烊", func(t *testing.T) {
		if got := Daily([2]int{0, 1440}).MinutesUntilClose(at(time.Monday, 12, 0)); got < 7*1440 {
			t.Fatalf("24/7 remaining minutes = %d", got)
		}
	})
}

func TestMockProviderRadius(t *testing.T) {
	p := NewMockProvider()
	all, err := p.SearchNearby(context.Background(), 25.0478, 121.5170, 2000, nil)
	if err != nil || len(all.Restaurants) < 10 {
		t.Fatalf("2km 內應有至少 10 家，got %d err %v", len(all.Restaurants), err)
	}
	for _, r := range all.Restaurants {
		if !IsMealPrimaryType(r.PrimaryType) {
			t.Errorf("mock 餐廳 %s 缺少合格 primaryType：%q", r.PlaceID, r.PrimaryType)
		}
	}
	near, _ := p.SearchNearby(context.Background(), 25.0478, 121.5170, 300, nil)
	if len(near.Restaurants) == 0 || len(near.Restaurants) >= len(all.Restaurants) {
		t.Fatalf("300m 應為非空真子集，got %d / %d", len(near.Restaurants), len(all.Restaurants))
	}
	for _, r := range near.Restaurants {
		if Haversine(25.0478, 121.5170, r.Lat, r.Lng) > 300 {
			t.Errorf("%s 超出半徑", r.Name)
		}
	}
}

func TestMockProviderSynthesizesCuisineQueryMatches(t *testing.T) {
	result, err := NewMockProvider().SearchNearby(context.Background(), 25.0478, 121.5170, 3000, []string{"ramen", "indian", "custom:咖哩"})
	if err != nil {
		t.Fatal(err)
	}
	byID := make(map[string]Restaurant, len(result.Restaurants))
	for _, restaurant := range result.Restaurants {
		byID[restaurant.PlaceID] = restaurant
	}
	for _, tc := range []struct {
		placeID string
		want    []string
	}{
		{"mock-002", []string{"ramen"}},
		{"mock-009", []string{"indian", "custom:咖哩"}}, // 沙巴印度咖哩：自訂詞以店名比對
		{"mock-003", nil},
	} {
		t.Run(tc.placeID, func(t *testing.T) {
			got := byID[tc.placeID]
			if len(got.QueryMatches) != len(tc.want) {
				t.Errorf("%s QueryMatches = %v，want %v", tc.placeID, got.QueryMatches, tc.want)
				return
			}
			for i := range tc.want {
				if got.QueryMatches[i] != tc.want[i] {
					t.Errorf("%s QueryMatches = %v，want %v", tc.placeID, got.QueryMatches, tc.want)
					break
				}
			}
		})
	}
}
