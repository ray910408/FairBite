package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"server/internal/engine"
	"server/internal/weights"
)

func TestOpenMeteoParsesAndCaches(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		fmt.Fprint(w, `{"current":{"precipitation":1.5}}`)
	}))
	defer srv.Close()
	p := NewOpenMeteoProvider(srv.URL)
	w1, err := p.Current(context.Background(), 25.0478, 121.5170, clockNow())
	if err != nil || w1.RainMM != 1.5 {
		t.Fatalf("got %v err %v", w1, err)
	}
	// 同 0.01 度格 → 必須命中快取，不再打 API
	w2, err := p.Current(context.Background(), 25.0481, 121.5168, clockNow())
	if err != nil || w2.RainMM != 1.5 || calls != 1 {
		t.Fatalf("cache miss: w=%v err=%v calls=%d", w2, err, calls)
	}
}

func TestCurrentCached(t *testing.T) {
	base := time.Date(2026, 8, 13, 14, 0, 0, 0, appLocation)
	for _, tc := range []struct {
		name                   string
		warm                   bool
		nowOffset, queryOffset time.Duration
		wantHit                bool
	}{
		{"cold cache never fetches", false, 0, 0, false},
		{"warm cache never refetches", true, 0, 0, true},
		{"expired entry serves stale", true, weights.WeatherCacheTTL + time.Hour, 0, true},
		{"future hour cannot borrow previous bucket", true, 0, time.Hour, false},
		{"current hour falls back to previous bucket", true, time.Hour, time.Hour, true},
		{"two hours away misses", true, time.Hour, 2 * time.Hour, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				fmt.Fprint(w, `{"current":{"precipitation":0.8}}`)
			}))
			t.Cleanup(srv.Close)
			now := base
			setTestClock(t, func() time.Time { return now })
			p := NewOpenMeteoProvider(srv.URL)
			wantCalls := int32(0)
			if tc.warm {
				if _, err := p.Current(context.Background(), 25.0478, 121.5170, base); err != nil {
					t.Fatal(err)
				}
				wantCalls = 1
			}
			now = base.Add(tc.nowOffset)
			got, ok := p.CurrentCached(25.0478, 121.5170, base.Add(tc.queryOffset))
			if ok != tc.wantHit || (ok && got.RainMM != 0.8) || calls.Load() != wantCalls {
				t.Fatalf("cached=%v hit=%v calls=%d, want hit=%v calls=%d", got, ok, calls.Load(), tc.wantHit, wantCalls)
			}
		})
	}
}

func TestWeatherCacheEvictsOldEntriesOnSuccessfulCurrent(t *testing.T) {
	base := time.Date(2026, 8, 13, 14, 0, 0, 0, appLocation)
	setTestClock(t, func() time.Time { return base })

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"current":{"precipitation":0.8}}`)
	}))
	defer srv.Close()
	p := NewOpenMeteoProvider(srv.URL).(*openMeteoProvider)
	p.cache["old-cache"] = weatherEntry{w: engine.Weather{RainMM: 9}, at: base.Add(-24*time.Hour - time.Second)}
	p.failAt["old-failure"] = base.Add(-time.Hour - time.Second)

	if _, err := p.Current(context.Background(), 25, 121, base); err != nil {
		t.Fatal(err)
	}
	if _, ok := p.cache["old-cache"]; ok {
		t.Fatal("成功寫入後應淘汰超過 24 小時的 weather cache")
	}
	if _, ok := p.failAt["old-failure"]; ok {
		t.Fatal("成功寫入後應淘汰超過 1 小時的 negative cache")
	}
	if _, ok := p.cache[weatherKey(25, 121, base)]; !ok {
		t.Fatal("成功抓取的新 weather cache 必須保留")
	}
}

func TestMarkFailEvictsExpiredFailures(t *testing.T) {
	base := time.Date(2026, 8, 13, 14, 0, 0, 0, appLocation)
	now := base.Add(-time.Hour - time.Second)
	setTestClock(t, func() time.Time { return now })

	p := NewOpenMeteoProvider("").(*openMeteoProvider)
	p.markFail("old-bucket", fmt.Errorf("old failure"))
	now = base
	p.markFail("new-bucket", fmt.Errorf("new failure"))

	if _, ok := p.failAt["old-bucket"]; ok {
		t.Fatal("markFail 寫入新 bucket 時應淘汰超過一小時的舊 failure")
	}
	if _, ok := p.failAt["new-bucket"]; !ok {
		t.Fatal("markFail 必須保留剛寫入的新 failure")
	}
}

// D24/OV#21：negative cache——故障後 1 分鐘內不重複打 API（不重複硬等 timeout）
func TestWeatherNegativeCache(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	base := time.Date(2026, 8, 13, 14, 0, 0, 0, appLocation)
	setTestClock(t, func() time.Time { return base })
	p := NewOpenMeteoProvider(srv.URL)
	if _, err := p.Current(context.Background(), 25, 121, base); err == nil || calls != 1 {
		t.Fatalf("首抓應失敗：err=%v calls=%d", nil, calls)
	}
	if _, err := p.Current(context.Background(), 25, 121, base); err == nil || calls != 1 {
		t.Fatalf("1 分鐘內不應重打 API：calls=%d", calls)
	}
	clockNow = func() time.Time { return base.Add(weights.WeatherFailRetryTTL + time.Second) }
	if _, err := p.Current(context.Background(), 25, 121, base); err == nil || calls != 2 {
		t.Fatalf("退避期滿應重試：calls=%d", calls)
	}
}

func TestCanceledCurrentDoesNotPopulateNegativeCache(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		fmt.Fprint(w, `{"current":{"precipitation":0.6}}`)
	}))
	defer srv.Close()
	p := NewOpenMeteoProvider(srv.URL)

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := p.Current(canceled, 25, 121, clockNow()); err == nil || calls != 0 {
		t.Fatalf("已取消請求應在送出前失敗：err=%v calls=%d", err, calls)
	}

	w, err := p.Current(context.Background(), 25, 121, clockNow())
	if err != nil || w.RainMM != 0.6 || calls != 1 {
		t.Fatalf("取消不應進 negative cache；fresh request 應打 API：w=%v err=%v calls=%d", w, err, calls)
	}
}

func TestOpenMeteoCacheExpires(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		fmt.Fprint(w, `{"current":{"precipitation":1.5}}`)
	}))
	defer srv.Close()
	base := time.Date(2026, 8, 13, 14, 0, 0, 0, appLocation)
	setTestClock(t, func() time.Time { return base })
	p := NewOpenMeteoProvider(srv.URL)
	if _, err := p.Current(context.Background(), 25, 121, base); err != nil || calls != 1 {
		t.Fatalf("first fetch: err=%v calls=%d", err, calls)
	}
	clockNow = func() time.Time { return base.Add(weights.WeatherCacheTTL + time.Minute) }
	if _, err := p.Current(context.Background(), 25, 121, base); err != nil || calls != 2 {
		t.Fatalf("TTL 過期後應重抓：err=%v calls=%d", err, calls)
	}
}

// meal_time 在未來 → 改打 hourly forecast，取目標小時的降雨量
func TestFutureHourUsesHourlyForecast(t *testing.T) {
	base := time.Date(2026, 8, 13, 14, 0, 0, 0, appLocation)
	setTestClock(t, func() time.Time { return base })

	var gotQuery url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.Query()
		fmt.Fprint(w, `{"hourly":{"time":["2026-08-13T18:00","2026-08-13T19:00"],"precipitation":[0.0,1.2]}}`)
	}))
	defer srv.Close()
	p := NewOpenMeteoProvider(srv.URL)

	w, err := p.Current(context.Background(), 25.0478, 121.5170, base.Add(5*time.Hour)) // 19:00
	if err != nil || w.RainMM != 1.2 {
		t.Fatalf("應取 19:00 那一小時的降雨：w=%v err=%v", w, err)
	}
	if gotQuery.Get("hourly") != "precipitation" || gotQuery.Get("timezone") != appLocation.String() {
		t.Fatalf("未來小時應帶 hourly+timezone 參數：%v", gotQuery)
	}
}

// 出發點在海外也要取到同一絕對時刻：Open-Meteo 以請求的 timezone 標 hourly，
// 伺服器以同一時區組 key，兩邊抵銷，所以 timezone 不必改成出發點當地。
func TestFutureHourForecastMatchesInstantOutsideAppTZ(t *testing.T) {
	tokyo, err := time.LoadLocation("Asia/Tokyo")
	if err != nil {
		t.Fatal(err)
	}
	setTestClock(t, func() time.Time { return time.Date(2026, 8, 13, 14, 0, 0, 0, tokyo) })
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		loc, err := time.LoadLocation(r.URL.Query().Get("timezone"))
		if err != nil {
			t.Errorf("timezone 參數無效：%v", err)
			return
		}
		// 模擬 Open-Meteo：UTC 整點各一筆、標籤用請求時區；降雨量 = 距 00:00Z 的小時數，方便辨識
		start := time.Date(2026, 8, 13, 0, 0, 0, 0, time.UTC)
		var times []string
		var rain []float64
		for h := 0; h < 48; h++ {
			times = append(times, start.Add(time.Duration(h)*time.Hour).In(loc).Format("2006-01-02T15:04"))
			rain = append(rain, float64(h))
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"hourly": map[string]any{"time": times, "precipitation": rain}})
	}))
	defer srv.Close()

	w, err := NewOpenMeteoProvider(srv.URL).Current(context.Background(), 35.6812, 139.7671,
		time.Date(2026, 8, 13, 19, 0, 0, 0, tokyo))
	if err != nil || w.RainMM != 10 {
		t.Fatalf("東京 19:00 = 10:00Z，應取第 10 小時的降雨：w=%v err=%v", w, err)
	}
}

// 同座標不同小時是不同快取條目；同小時命中快取不再打 API
func TestHourBucketsSeparateCacheEntries(t *testing.T) {
	base := time.Date(2026, 8, 13, 14, 0, 0, 0, appLocation)
	setTestClock(t, func() time.Time { return base })

	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Query().Get("hourly") == "precipitation" {
			fmt.Fprint(w, `{"hourly":{"time":["2026-08-13T19:00"],"precipitation":[0.9]}}`)
			return
		}
		fmt.Fprint(w, `{"current":{"precipitation":0.2}}`)
	}))
	defer srv.Close()
	p := NewOpenMeteoProvider(srv.URL)

	if w, _ := p.Current(context.Background(), 25, 121, base); w.RainMM != 0.2 {
		t.Fatalf("同小時應走 current 路徑")
	}
	if w, _ := p.Current(context.Background(), 25, 121, base.Add(5*time.Hour)); w.RainMM != 0.9 {
		t.Fatalf("未來小時應走 hourly 路徑")
	}
	if calls != 2 {
		t.Fatalf("兩個小時桶 = 兩次 API：calls=%d", calls)
	}
	if w, ok := p.CurrentCached(25, 121, base.Add(5*time.Hour)); !ok || w.RainMM != 0.9 {
		t.Fatalf("CurrentCached 應命中未來小時桶：w=%v ok=%v", w, ok)
	}
}
