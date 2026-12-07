package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sync"
	"time"

	"server/internal/engine"
	"server/internal/weights"
)

type WeatherProvider interface {
	// Current：blocking fetch（快取 miss 時打 API）。低頻路徑（search/draw）用。
	// at = 評估時刻（roomEvalTime）：與現在同一小時走 current=precipitation，
	// 未來小時走 hourly forecast 取該小時降雨（最遠到明天；forecast_days=2 涵蓋今明兩天）。
	Current(ctx context.Context, lat, lng float64, at time.Time) (engine.Weather, error)
	// CurrentCached：純快取查詢，永不發網路。vote 熱路徑用（eng review D6）。
	CurrentCached(lat, lng float64, at time.Time) (engine.Weather, bool)
}

// Open-Meteo：免費免金鑰（spec §2）。快取 15 分鐘：每次投票 rescore 都會查天氣，
// 天氣變化也用不到更細的粒度。成功與失敗快取各有硬上限，過期清理最多每分鐘一次。
// 滿載時不接納新 key，避免高基數流量驅逐投票仍在使用的 serve-stale 值。
type openMeteoProvider struct {
	baseURL string
	client  *http.Client

	mu        sync.Mutex
	cache     map[string]weatherEntry
	failAt    map[string]time.Time // negative cache：最近一次抓取失敗的時間（D24）
	nextSweep time.Time
}

const weatherCacheMaxEntries = 4096

type weatherEntry struct {
	w  engine.Weather
	at time.Time
}

func NewOpenMeteoProvider(baseURL string) WeatherProvider {
	if baseURL == "" {
		baseURL = "https://api.open-meteo.com"
	}
	return &openMeteoProvider{baseURL: baseURL,
		client: &http.Client{Timeout: 5 * time.Second},
		cache:  map[string]weatherEntry{},
		failAt: map[string]time.Time{}}
}

// key 含小時桶：不同用餐時刻是不同的天氣問題，serve-stale/negative cache 語意逐桶適用
func weatherKey(lat, lng float64, at time.Time) string {
	return fmt.Sprintf("%.2f,%.2f@%s", lat, lng, at.In(appLocation).Format("2006-01-02T15"))
}

func (p *openMeteoProvider) lookupCache(key string) (engine.Weather, bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if e, ok := p.cache[key]; ok && clockNow().Sub(e.at) < weights.WeatherCacheTTL {
		return e.w, true, nil
	}
	// negative cache（D24/OV#21）：剛失敗過就不重複硬等 HTTP timeout；
	// 舊的成功值不被失敗覆蓋（CurrentCached 仍可 serve-stale）
	if t, ok := p.failAt[key]; ok && clockNow().Sub(t) < weights.WeatherFailRetryTTL {
		return engine.Weather{}, false, fmt.Errorf("open-meteo recently failed, backing off")
	}
	return engine.Weather{}, false, nil
}

func (p *openMeteoProvider) forecastURL(lat, lng float64, sameHour bool) string {
	if sameHour {
		return fmt.Sprintf("%s/v1/forecast?latitude=%.4f&longitude=%.4f&current=precipitation",
			p.baseURL, lat, lng)
	}
	return fmt.Sprintf("%s/v1/forecast?latitude=%.4f&longitude=%.4f&hourly=precipitation&forecast_days=2&timezone=%s",
		p.baseURL, lat, lng, url.QueryEscape(appLocation.String()))
}

func decodeWeatherBody(r *http.Response, sameHour bool, hour string) (engine.Weather, error) {
	if sameHour {
		var body struct {
			Current struct {
				Precipitation float64 `json:"precipitation"`
			} `json:"current"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			return engine.Weather{}, err
		}
		return engine.Weather{RainMM: body.Current.Precipitation}, nil
	}
	var body struct {
		Hourly struct {
			Time          []string  `json:"time"`
			Precipitation []float64 `json:"precipitation"`
		} `json:"hourly"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		return engine.Weather{}, err
	}
	for i, ts := range body.Hourly.Time {
		if ts == hour+":00" && i < len(body.Hourly.Precipitation) {
			return engine.Weather{RainMM: body.Hourly.Precipitation[i]}, nil
		}
	}
	return engine.Weather{}, fmt.Errorf("open-meteo hourly 無 %s 資料", hour)
}

func (p *openMeteoProvider) storeWeather(key string, w engine.Weather) error {
	now := clockNow()
	p.mu.Lock()
	defer p.mu.Unlock()
	p.evictStaleLocked()
	if _, exists := p.cache[key]; !exists && len(p.cache) >= weatherCacheMaxEntries {
		// Keep search/draw consistent with cached-only votes: data we cannot retain
		// must be neutral everywhere, not a one-request weather multiplier.
		return fmt.Errorf("open-meteo cache capacity reached")
	}
	p.cache[key] = weatherEntry{w: w, at: now}
	delete(p.failAt, key)
	return nil
}

func (p *openMeteoProvider) Current(ctx context.Context, lat, lng float64, at time.Time) (engine.Weather, error) {
	key := weatherKey(lat, lng, at)
	if cached, hit, err := p.lookupCache(key); hit || err != nil {
		return cached, err
	}
	hour := at.In(appLocation).Format("2006-01-02T15")
	sameHour := hour == clockNow().In(appLocation).Format("2006-01-02T15")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.forecastURL(lat, lng, sameHour), nil)
	if err != nil {
		return engine.Weather{}, err
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return engine.Weather{}, p.recordRemoteErr(ctx, key, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return engine.Weather{}, p.markFail(key, fmt.Errorf("open-meteo status %d", resp.StatusCode))
	}
	w, err := decodeWeatherBody(resp, sameHour, hour)
	if err != nil {
		return engine.Weather{}, p.recordRemoteErr(ctx, key, err)
	}
	if err := p.storeWeather(key, w); err != nil {
		return engine.Weather{}, err
	}
	return w, nil
}

func (p *openMeteoProvider) recordRemoteErr(ctx context.Context, key string, err error) error {
	if ctx.Err() != nil {
		return err
	}
	return p.markFail(key, err)
}

// evictStaleLocked 清理小時桶累積的舊狀態；呼叫者必須持有 p.mu。
func (p *openMeteoProvider) evictStaleLocked() {
	now := clockNow()
	if now.Before(p.nextSweep) {
		return
	}
	p.nextSweep = now.Add(time.Minute)
	for cacheKey, e := range p.cache {
		if now.Sub(e.at) > 24*time.Hour {
			delete(p.cache, cacheKey)
		}
	}
	for failedKey, failedAt := range p.failAt {
		if now.Sub(failedAt) > time.Hour {
			delete(p.failAt, failedKey)
		}
	}
}

func (p *openMeteoProvider) markFail(key string, err error) error {
	p.mu.Lock()
	p.evictStaleLocked()
	if _, exists := p.failAt[key]; exists || len(p.failAt) < weatherCacheMaxEntries {
		p.failAt[key] = clockNow()
	}
	p.mu.Unlock()
	return err
}

// CurrentCached：serve-stale（D24/OV#11）——曾抓到就用，**不看 TTL**。
// 投票期間 weather 因素持續存在、不因 TTL 過期而「有/無跳動」；
// 新鮮度由 search/draw 的 blocking Current 維護。重啟後首 votes 無天氣（罕見、可接受）。
// 「馬上出發」的評估時刻會跟牆鐘跨整點，當下小時可退回前一桶避免投票因素跳動；
// 未來 meal_time 桶位固定，抓取失敗就維持中性，不得借用 H-1 的其他時段資料。
func (p *openMeteoProvider) CurrentCached(lat, lng float64, at time.Time) (engine.Weather, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if e, ok := p.cache[weatherKey(lat, lng, at)]; ok {
		return e.w, true
	}
	hour := at.In(appLocation).Format("2006-01-02T15")
	if hour == clockNow().In(appLocation).Format("2006-01-02T15") {
		if e, ok := p.cache[weatherKey(lat, lng, at.Add(-time.Hour))]; ok {
			return e.w, true
		}
	}
	return engine.Weather{}, false
}
