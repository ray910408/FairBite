package places

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"server/internal/weights"
)

// Places API (New) Nearby Search。快取條款：place_id 永存、其餘欄位 30 天內刷新
// （restaurants.fetched_at 把關，見 LoadCachedRestaurants）。
type googleProvider struct {
	apiKey  string
	baseURL string
	client  *http.Client
}

const googleSearchEnvelopeRadiusM = 3000

func NewGooglePlacesProvider(apiKey, baseURL string) PlacesProvider {
	if baseURL == "" {
		baseURL = "https://places.googleapis.com"
	}
	return &googleProvider{apiKey, baseURL, &http.Client{Timeout: 10 * time.Second}}
}

type gPoint struct {
	Day, Hour, Minute int
}

type gPlace struct {
	ID             string `json:"id"`
	BusinessStatus string `json:"businessStatus"`
	PrimaryType    string `json:"primaryType"`
	DisplayName    struct {
		Text string `json:"text"`
	} `json:"displayName"`
	Types      []string `json:"types"`
	PriceLevel string   `json:"priceLevel"`
	Location   struct {
		Latitude  float64 `json:"latitude"`
		Longitude float64 `json:"longitude"`
	} `json:"location"`
	FormattedAddress    string  `json:"formattedAddress"`
	Rating              float64 `json:"rating"`
	RegularOpeningHours struct {
		Periods []struct {
			Open  gPoint  `json:"open"`
			Close *gPoint `json:"close"`
		} `json:"periods"`
	} `json:"regularOpeningHours"`
	TimeZone struct {
		ID string `json:"id"`
	} `json:"timeZone"`
	AccessibilityOptions struct {
		WheelchairAccessibleEntrance *bool `json:"wheelchairAccessibleEntrance"`
	} `json:"accessibilityOptions"`
}

func (*googleProvider) Source() string { return "google" }

func (g *googleProvider) call(ctx context.Context, lat, lng float64, radiusM int) (PlacesSearchResult, error) {
	body := map[string]any{
		"includedTypes":        []string{"restaurant", "ice_cream_shop", "dessert_shop", "cafe", "coffee_shop", "sandwich_shop", "salad_shop", "deli"},
		"excludedPrimaryTypes": googleRequestExcludedPrimaryTypes,
		"maxResultCount":       20, // API 上限
		"languageCode":         "zh-TW",
		"rankPreference":       "DISTANCE",
		"locationRestriction": map[string]any{
			"circle": map[string]any{
				"center": map[string]float64{"latitude": lat, "longitude": lng},
				"radius": googleSearchEnvelopeRadiusM,
			},
		},
	}
	places, rejected, _, err := g.fetchPlaces(ctx, "/v1/places:searchNearby", body)
	if err != nil {
		return PlacesSearchResult{}, err
	}
	result := PlacesSearchResult{Restaurants: make([]Restaurant, 0, len(places)), RejectedPlaceIDs: rejected}
	for _, p := range places {
		r := gRestaurant(p)
		if Haversine(lat, lng, r.Lat, r.Lng) <= float64(radiusM) {
			result.Restaurants = append(result.Restaurants, r)
		}
	}
	return result, nil
}

func (g *googleProvider) newPlacesRequest(ctx context.Context, endpoint string, body map[string]any) (*http.Request, error) {
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("marshal places request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.baseURL+endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Goog-Api-Key", g.apiKey)
	fieldMask :=
		"places.id,places.displayName,places.types,places.primaryType,places.priceLevel,places.location," +
			"places.formattedAddress,places.rating,places.businessStatus,places.regularOpeningHours,places.timeZone," +
			"places.accessibilityOptions"
	if endpoint == "/v1/places:searchText" {
		fieldMask += ",nextPageToken"
	}
	req.Header.Set("X-Goog-FieldMask", fieldMask)
	return req, nil
}

func filterAndAuditPlaces(raw []gPlace) ([]gPlace, []string) {
	kept := raw[:0]
	var rejected []string
	unknown := map[string]bool{}
	untagged := 0
	for _, p := range raw {
		if !IsMealPrimaryType(p.PrimaryType) {
			rejected = append(rejected, p.ID)
			continue
		}
		if !auditPlaceTypes(p.Types, unknown) {
			untagged++
		}
		kept = append(kept, p)
	}
	logPlaceAudit(len(kept), len(rejected), untagged, unknown)
	return kept, rejected
}

func auditPlaceTypes(types []string, unknown map[string]bool) bool {
	tagged := false
	for _, gt := range types {
		if mapped, ok := googleTypeTags[gt]; ok {
			tagged = tagged || len(mapped) > 0
			continue
		}
		if _, waived := googleTypesDeliberatelyUnmapped[gt]; !waived {
			unknown[gt] = true
		}
	}
	return tagged
}

func logPlaceAudit(keptCount, rejectedCount, untagged int, unknown map[string]bool) {
	if rejectedCount > 0 {
		log.Printf("primaryType 過濾掉 %d 筆非餐廳", rejectedCount)
	}
	if untagged > 0 {
		log.Printf("零 cuisine tag %d/%d 筆（含刻意不對映；勾任何菜系都選不到，cuisine_filter 開啟時被硬排除）", untagged, keptCount)
	}
	if len(unknown) > 0 {
		keys := make([]string, 0, len(unknown))
		for gt := range unknown {
			keys = append(keys, gt)
		}
		sort.Strings(keys)
		log.Printf("未分類的 Google type %v——補進 googleTypeTags 或 googleTypesDeliberatelyUnmapped，並更新 tags_test.go 的 observedGoogleTypes", keys)
	}
}

// fetchPlaces：對指定 endpoint 發請求並 parse＋meal gate。nearby 與 textSearch 共用。
func (g *googleProvider) fetchPlaces(ctx context.Context, endpoint string, body map[string]any) ([]gPlace, []string, string, error) {
	req, err := g.newPlacesRequest(ctx, endpoint, body)
	if err != nil {
		return nil, nil, "", err
	}
	resp, err := g.client.Do(req)
	if err != nil {
		return nil, nil, "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		snippet, readErr := io.ReadAll(io.LimitReader(resp.Body, 512))
		if readErr != nil {
			return nil, nil, "", fmt.Errorf("places api status %d (read body failed: %w)", resp.StatusCode, readErr)
		}
		return nil, nil, "", fmt.Errorf("places api status %d: %s", resp.StatusCode, strings.TrimSpace(string(snippet)))
	}
	var out struct {
		Places        []gPlace `json:"places"`
		NextPageToken string   `json:"nextPageToken"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, nil, "", err
	}
	kept, rejected := filterAndAuditPlaces(out.Places)
	return kept, rejected, out.NextPageToken, nil
}

// gRestaurant：gPlace → Restaurant 的唯一轉換點。
func gRestaurant(p gPlace) Restaurant {
	closed := p.BusinessStatus == "CLOSED_TEMPORARILY" || p.BusinessStatus == "CLOSED_PERMANENTLY"
	return Restaurant{
		PlaceID: p.ID, Closed: closed, Name: p.DisplayName.Text, PrimaryType: p.PrimaryType,
		CuisineTags: gTags(p), PriceLevel: gPrice(p.PriceLevel),
		Lat: p.Location.Latitude, Lng: p.Location.Longitude,
		Address: p.FormattedAddress, Hours: gHours(p), TimeZone: p.TimeZone.ID, Rating: p.Rating,
		WheelchairEntrance: p.AccessibilityOptions.WheelchairAccessibleEntrance,
	}
}

type textSearchQuery struct {
	cuisine   string
	query     string
	pageToken string
	lat, lng  float64
	radiusM   int
}

// textSearch：單一菜系的定向檢索，radiusM 外的結果以 haversine 硬過濾。
func (g *googleProvider) textSearch(ctx context.Context, q textSearchQuery) ([]Restaurant, []string, string, error) {
	body := map[string]any{
		"textQuery": q.query, "languageCode": "zh-TW", "pageSize": 15, "rankPreference": "DISTANCE",
		"locationBias": map[string]any{
			"circle": map[string]any{
				"center": map[string]float64{"latitude": q.lat, "longitude": q.lng},
				"radius": googleSearchEnvelopeRadiusM,
			},
		},
	}
	if q.pageToken != "" {
		body["pageToken"] = q.pageToken
	}
	places, rejected, nextPageToken, err := g.fetchPlaces(ctx, "/v1/places:searchText", body)
	if err != nil {
		return nil, nil, "", err
	}
	var kept []Restaurant
	for _, p := range places {
		r := gRestaurant(p)
		if Haversine(q.lat, q.lng, r.Lat, r.Lng) > float64(q.radiusM) {
			continue
		}
		if !gRejectQueryMatch(q.cuisine, p) {
			r.QueryMatches = []string{q.cuisine}
		}
		kept = append(kept, r)
	}
	return kept, rejected, nextPageToken, nil
}

type textOut struct {
	rs         []Restaurant
	rejected   []string
	failedTerm string
}

type searchStats struct {
	nearbyCalls         atomic.Int32
	textCalls           atomic.Int32
	partialTextFailures atomic.Int32
}

// taiwaneseTextSearch：每個查詢詞一支 goroutine 並行；頁 1→頁 2 循序。Wait 後依原順序串接維持決定性。
func (g *googleProvider) taiwaneseTextSearch(ctx context.Context, lat, lng float64, radiusM int, stats *searchStats) textOut {
	queries := weights.CuisineSearchQueries["taiwanese"]
	slots := make([]textOut, len(queries))
	decoded := make([]bool, len(queries))
	var wg sync.WaitGroup
	for i, query := range queries {
		wg.Add(1)
		go func(i int, query string) {
			defer wg.Done()
			slots[i], decoded[i] = g.fetchTaiwanesePages(ctx, query, lat, lng, radiusM, stats)
		}(i, query)
	}
	wg.Wait()
	var out textOut
	decodedPage := false
	for i := range slots {
		decodedPage = decodedPage || decoded[i]
		out.rs = append(out.rs, slots[i].rs...)
		out.rejected = append(out.rejected, slots[i].rejected...)
	}
	if !decodedPage && ctx.Err() == nil {
		out.failedTerm = "taiwanese"
	}
	return out
}

func (g *googleProvider) fetchTaiwanesePages(ctx context.Context, query string, lat, lng float64, radiusM int, stats *searchStats) (textOut, bool) {
	var slot textOut
	decoded := false
	pageToken := ""
	for page := 1; page <= 2; page++ {
		if ctx.Err() != nil {
			return slot, decoded
		}
		stats.textCalls.Add(1)
		rs, rejected, nextPageToken, err := g.textSearch(ctx, textSearchQuery{
			cuisine: "taiwanese", query: query, pageToken: pageToken, lat: lat, lng: lng, radiusM: radiusM,
		})
		if err != nil {
			if ctx.Err() == nil {
				stats.partialTextFailures.Add(1)
				log.Printf("Taiwanese text search %q page %d failed: %v", query, page, err)
			}
			return slot, decoded
		}
		decoded = true
		slot.rs = append(slot.rs, rs...)
		slot.rejected = append(slot.rejected, rejected...)
		if nextPageToken == "" {
			return slot, decoded
		}
		pageToken = nextPageToken
	}
	return slot, decoded
}

func (g *googleProvider) singleCuisineTextSearch(ctx context.Context, q textSearchQuery, stats *searchStats) textOut {
	for attempt := 0; attempt < 2; attempt++ {
		if ctx.Err() != nil {
			return textOut{}
		}
		stats.textCalls.Add(1)
		rs, rejected, _, err := g.textSearch(ctx, q)
		if err == nil {
			return textOut{rs: rs, rejected: rejected}
		}
		if ctx.Err() != nil {
			return textOut{}
		}
		if attempt == 1 {
			stats.partialTextFailures.Add(1)
			if !errors.Is(err, context.Canceled) {
				log.Printf("text search %q failed after retry: %v", q.cuisine, err)
			}
			return textOut{failedTerm: q.cuisine}
		}
	}
	return textOut{}
}

func appendUniqueTags(dst *[]string, tags []string) {
	for _, tag := range tags {
		if !hasTag(*dst, tag) {
			*dst = append(*dst, tag)
		}
	}
}

func mergeSearchOutputs(base PlacesSearchResult, outs []textOut, lat, lng float64) PlacesSearchResult {
	byPlaceID := make(map[string]int, len(base.Restaurants))
	for i := range base.Restaurants {
		byPlaceID[base.Restaurants[i].PlaceID] = i
	}
	rejectedSeen := make(map[string]bool, len(base.RejectedPlaceIDs))
	for _, id := range base.RejectedPlaceIDs {
		rejectedSeen[id] = true
	}
	for _, o := range outs {
		if o.failedTerm != "" {
			base.UnfulfilledTerms = append(base.UnfulfilledTerms, o.failedTerm)
		}
		for _, r := range o.rs {
			if idx, ok := byPlaceID[r.PlaceID]; ok {
				appendUniqueTags(&base.Restaurants[idx].QueryMatches, r.QueryMatches)
				continue
			}
			byPlaceID[r.PlaceID] = len(base.Restaurants)
			base.Restaurants = append(base.Restaurants, r)
		}
		for _, id := range o.rejected {
			if !rejectedSeen[id] {
				rejectedSeen[id] = true
				base.RejectedPlaceIDs = append(base.RejectedPlaceIDs, id)
			}
		}
	}
	base.Restaurants, base.DiscardedClosedPlaceIDs = dedupeChains(base.Restaurants, lat, lng)
	for i := range base.Restaurants {
		sort.Strings(base.Restaurants[i].QueryMatches)
	}
	sort.Strings(base.UnfulfilledTerms)
	return base
}

func (g *googleProvider) SearchNearby(ctx context.Context, lat, lng float64, radiusM int, cuisines []string) (PlacesSearchResult, error) {
	textCtx, cancelText := context.WithCancel(ctx)
	defer cancelText()
	var (
		base    PlacesSearchResult
		baseErr error
		outs    = make([]textOut, len(cuisines))
		wg      sync.WaitGroup
		stats   searchStats
	)
	defer func() {
		log.Printf("Google Places 搜尋呼叫 nearby=%d text=%d，部分失敗=%d",
			stats.nearbyCalls.Load(), stats.textCalls.Load(), stats.partialTextFailures.Load())
	}()
	wg.Add(1)
	go func() {
		defer wg.Done()
		for attempt := 0; attempt < 2; attempt++ {
			stats.nearbyCalls.Add(1)
			rs, err := g.call(ctx, lat, lng, radiusM)
			if err == nil {
				base, baseErr = rs, nil
				return
			}
			baseErr = err
		}
		cancelText()
	}()
	for i, c := range cuisines {
		queries := weights.SearchQueriesFor(c)
		if len(queries) == 0 {
			continue
		}
		wg.Add(1)
		go func(i int, cuisine string, queries []string) {
			defer wg.Done()
			if cuisine == "taiwanese" {
				outs[i] = g.taiwaneseTextSearch(textCtx, lat, lng, radiusM, &stats)
				return
			}
			outs[i] = g.singleCuisineTextSearch(textCtx, textSearchQuery{
				cuisine: cuisine, query: queries[0], lat: lat, lng: lng, radiusM: radiusM,
			}, &stats)
		}(i, c, queries)
	}
	wg.Wait()
	if baseErr != nil {
		return PlacesSearchResult{}, baseErr
	}
	return mergeSearchOutputs(base, outs, lat, lng), nil
}

func gHours(p gPlace) OpeningHours {
	oh := OpeningHours{}
	for _, period := range p.RegularOpeningHours.Periods {
		if period.Close == nil { // 24/7：Google 以單一 open{day:0,hour:0} 無 close 表示
			for _, k := range weekdayKeys {
				oh[k] = [][2]int{{0, 1440}}
			}
			return oh
		}
		appendOpeningPeriod(oh, period.Open, *period.Close)
	}
	return oh
}

func appendOpeningPeriod(oh OpeningHours, open, closePoint gPoint) {
	openMin := open.Hour*60 + open.Minute
	closeMin := closePoint.Hour*60 + closePoint.Minute
	delta := (closePoint.Day - open.Day + len(weekdayKeys)) % len(weekdayKeys)
	if delta == 0 || (delta == 1 && closeMin <= openMin) {
		oh[weekdayKeys[open.Day]] = append(oh[weekdayKeys[open.Day]], [2]int{openMin, closeMin})
		return
	}
	oh[weekdayKeys[open.Day]] = append(oh[weekdayKeys[open.Day]], [2]int{openMin, 1440})
	for offset := 1; offset < delta; offset++ {
		day := (open.Day + offset) % len(weekdayKeys)
		oh[weekdayKeys[day]] = append(oh[weekdayKeys[day]], [2]int{0, 1440})
	}
	if closeMin != 0 {
		oh[weekdayKeys[closePoint.Day]] = append(oh[weekdayKeys[closePoint.Day]], [2]int{0, closeMin})
	}
}
