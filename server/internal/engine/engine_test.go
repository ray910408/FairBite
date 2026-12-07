package engine

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"server/internal/places"
	"server/internal/weights"
)

var lunchMonday = at(time.Monday, 12, 0)

// at 與 appLocation 是跨套件引用不到的複本：at 同 internal/places/places_test.go 的 at()，
// appLocation 同 main 的預設 APP_TZ（引擎測試不經過 main 的 dotenv 載入）。
func at(weekday time.Weekday, hh, mm int) time.Time {
	// 2026-08-02 是週日；加 weekday 天得到該星期各日
	base := time.Date(2026, 8, 2, 0, 0, 0, 0, time.Local)
	return base.AddDate(0, 0, int(weekday)).Add(time.Duration(hh)*time.Hour + time.Duration(mm)*time.Minute)
}

var appLocation = func() *time.Location {
	loc, err := time.LoadLocation("Asia/Taipei")
	if err != nil {
		panic(err)
	}
	return loc
}()

func member(over func(*Member)) Member {
	m := Member{UserID: "u1", DisplayName: "小明", BudgetMax: 500,
		Cuisines: []string{"japanese"}, MaxDistanceM: 2000, Transport: "walking"}
	if over != nil {
		over(&m)
	}
	return m
}

func rest(over func(*places.Restaurant)) places.Restaurant {
	r := places.Restaurant{PlaceID: "p1", Name: "測試餐廳", CuisineTags: []string{"japanese"},
		PriceLevel: 1, Lat: 25.0480, Lng: 121.5172, Hours: places.Daily([2]int{0, 1440})}
	if over != nil {
		over(&r)
	}
	return r
}

// ADR-0010：落選是持久排除，跟本批排除一樣優先於硬性條件（shortlist 排第一），且不參與機率正規化；
// 同時命中的硬性條件照列在後，UI 才不會吃掉原本的排除理由
func TestShortlistExcludedStaysOffTheWheel(t *testing.T) {
	picked := rest(nil)
	dropped := rest(func(r *places.Restaurant) { r.PlaceID = "p2"; r.PriceLevel = 4 })
	clean := rest(func(r *places.Restaurant) { r.PlaceID = "p3" })
	res := Evaluate(EngineInput{Restaurants: []places.Restaurant{picked, dropped, clean}, Members: []Member{member(nil)},
		Now: lunchMonday, CenterLat: 25.0478, CenterLng: 121.5170,
		ShortlistExcluded: map[string]bool{"p2": true, "p3": true}})
	if len(res.Kept) != 1 || res.Kept[0].PlaceID != "p1" || res.Kept[0].Probability != 1 {
		t.Fatalf("kept = %+v", res.Kept)
	}
	if len(res.Excluded) != 2 {
		t.Fatalf("excluded = %+v", res.Excluded)
	}
	if e := res.Excluded[0]; strings.Join(e.Kinds, ",") != "shortlist,budget" ||
		!strings.HasPrefix(e.Reason, "初選無人圈選；") || !strings.Contains(e.Reason, "高於 小明") {
		t.Errorf("落選＋超預算 = %v %q", e.Kinds, e.Reason)
	}
	if e := res.Excluded[1]; strings.Join(e.Kinds, ",") != "shortlist" || e.Reason != "初選無人圈選" {
		t.Errorf("單純落選 = %v %q", e.Kinds, e.Reason)
	}
}

func TestHardFilters(t *testing.T) {
	cases := []struct {
		name       string
		r          places.Restaurant
		ms         []Member
		wantKind   string // "" = 應保留
		wantReason string
	}{
		{"全部通過", rest(nil), []Member{member(nil)}, "", ""},
		{"素食成員排除火鍋", rest(func(r *places.Restaurant) { r.CuisineTags = []string{"hotpot"} }),
			[]Member{member(func(m *Member) { m.Dietary = []string{"vegetarian"} })},
			"dietary", "vegetarian"},
		{"價位超過最低偏好", rest(func(r *places.Restaurant) { r.PriceLevel = 4 }),
			[]Member{member(nil), member(func(m *Member) { m.UserID = "u2"; m.BudgetMax = 200 })},
			"budget", "高價"},
		{"未設定預算的成員不放寬其他人的預算", rest(func(r *places.Restaurant) { r.PriceLevel = 4 }),
			[]Member{member(func(m *Member) { m.BudgetMax = 50 }),
				member(func(m *Member) { m.UserID = "u2"; m.DisplayName = "阿華"; m.BudgetMax = 200 })},
			"budget", "阿華 的「平價」"},
		{"未營業", rest(func(r *places.Restaurant) { r.Hours = places.Daily([2]int{330, 660}) }),
			[]Member{member(nil)}, "closed", "未營業"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			res := Evaluate(EngineInput{Restaurants: []places.Restaurant{c.r}, Members: c.ms,
				Now: lunchMonday, CenterLat: 25.0478, CenterLng: 121.5170})
			if c.wantKind == "" {
				if len(res.Kept) != 1 {
					t.Fatalf("應保留，got excluded %+v", res.Excluded)
				}
				return
			}
			if len(res.Excluded) != 1 {
				t.Fatalf("應排除，got kept %+v", res.Kept)
			}
			e := res.Excluded[0]
			if !HasKind(e.Kinds, c.wantKind) || !strings.Contains(e.Reason, c.wantReason) {
				t.Errorf("want kind=%s reason 含 %q，got %v %q", c.wantKind, c.wantReason, e.Kinds, e.Reason)
			}
		})
	}
}

func TestBudgetMaxGooglePriceLevel(t *testing.T) {
	for _, tc := range []struct {
		budget, want int
	}{
		{50, weights.PriceLevelUnknown},
		{100, 1}, {200, 1}, {300, 2}, {400, 2},
		{500, 3}, {800, 3}, {900, 4}, {1600, 4},
	} {
		t.Run(fmt.Sprintf("%d", tc.budget), func(t *testing.T) {
			if got := weights.BudgetMaxGooglePriceLevel(tc.budget); got != tc.want {
				t.Errorf("BudgetMaxGooglePriceLevel(%d) = %d, want %d", tc.budget, got, tc.want)
			}
		})
	}
}

func TestBudgetGooglePriceLevelFilter(t *testing.T) {
	type testCase struct {
		name               string
		budget, priceLevel int
		wantExcluded       bool
	}
	cases := []testCase{
		{"same price level kept", 200, 1, false},
		{"higher than preference excluded", 200, 2, true},
	}
	// 免費餐廳只需驗證偏好上下界；價位分級邊界由 TestBudgetMaxGooglePriceLevel 覆蓋。
	for _, budget := range []int{100, 1600} {
		cases = append(cases, testCase{fmt.Sprintf("free at budget %d", budget), budget, 0, false})
	}
	for level := 0; level <= 4; level++ {
		cases = append(cases, testCase{fmt.Sprintf("unset preference at level %d", level), 50, level, false})
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := Evaluate(EngineInput{Restaurants: []places.Restaurant{rest(func(r *places.Restaurant) { r.PriceLevel = tc.priceLevel })}, Members: []Member{member(func(m *Member) { m.BudgetMax = tc.budget })}, Now: lunchMonday, CenterLat: 25.0478, CenterLng: 121.5170})
			if tc.wantExcluded {
				if len(res.Excluded) != 1 || len(res.Kept) != 0 || !HasKind(res.Excluded[0].Kinds, "budget") {
					t.Fatalf("expected budget exclusion: %+v", res)
				}
				reason := res.Excluded[0].Reason
				if strings.Contains(reason, "NT$") || !strings.Contains(reason, "偏好") {
					t.Errorf("expected qualitative price label, got %q", reason)
				}
			} else if len(res.Kept) != 1 || len(res.Excluded) != 0 {
				t.Fatalf("expected candidate kept: %+v", res)
			}
		})
	}
}

func TestHardFilterCollectsAllReasons(t *testing.T) {
	r := rest(func(r *places.Restaurant) {
		r.CuisineTags = []string{"steak"}
		r.PriceLevel = 4
		r.Hours = places.Daily([2]int{330, 660}) // 午餐時間未營業
	})
	ms := []Member{member(func(m *Member) { m.Dietary = []string{"vegetarian"}; m.BudgetMax = 200 })}
	res := Evaluate(EngineInput{Restaurants: []places.Restaurant{r}, Members: ms,
		Now: lunchMonday, CenterLat: 25.0478, CenterLng: 121.5170})
	e := res.Excluded[0]
	if len(e.Kinds) != 3 {
		t.Fatalf("應收集全部 3 種排除類別，got %v", e.Kinds)
	}
	if !strings.Contains(e.Reason, "；") || !strings.Contains(e.Reason, "小明") {
		t.Errorf("多重原因應以；串接且含成員名，got %q", e.Reason)
	}
}

func TestUnknownPriceDoesNotBudgetExclude(t *testing.T) {
	unknown := rest(func(r *places.Restaurant) {
		r.PlaceID = "unknown-price"
		r.PriceLevel = weights.PriceLevelUnknown
	})
	expensive := rest(func(r *places.Restaurant) {
		r.PlaceID = "expensive-control"
		r.PriceLevel = 4
	})
	res := Evaluate(EngineInput{
		Restaurants: []places.Restaurant{unknown, expensive},
		Members: []Member{member(func(m *Member) {
			m.BudgetMax = 100
		})},
		Now: lunchMonday, CenterLat: 25.0478, CenterLng: 121.5170,
	})
	if len(res.Kept) != 1 || res.Kept[0].PlaceID != unknown.PlaceID {
		t.Fatalf("未知價位應保留，got kept=%+v excluded=%+v", res.Kept, res.Excluded)
	}
	for _, entry := range res.Kept[0].Trace {
		if strings.Contains(entry.Reason, "預算") || strings.Contains(entry.Reason, "NT$") {
			t.Errorf("未知價位 trace 不應包含預算理由：%+v", entry)
		}
	}
	if len(res.Excluded) != 1 || res.Excluded[0].PlaceID != expensive.PlaceID ||
		!HasKind(res.Excluded[0].Kinds, "budget") {
		t.Fatalf("price level 4 控制組應因預算排除，got %+v", res.Excluded)
	}
}

func TestUnknownHoursNeverExcludeOrApplyClosingFactor(t *testing.T) {
	unknown := rest(func(r *places.Restaurant) {
		r.PlaceID = "unknown-hours"
		r.Hours = places.OpeningHours{}
	})
	closed := rest(func(r *places.Restaurant) {
		r.PlaceID = "closed-control"
		r.Hours = places.Daily([2]int{330, 660})
	})
	// 未知營業時間走同一個空值分支；保留週界午夜與平日中午，不展開 7×3 組合。
	for _, now := range []time.Time{at(time.Sunday, 0, 0), lunchMonday, at(time.Saturday, 23, 59)} {
		t.Run(now.Format("Mon-15:04"), func(t *testing.T) {
			res := Evaluate(EngineInput{
				Restaurants: []places.Restaurant{unknown, closed},
				Members:     []Member{member(nil)},
				Now:         now, CenterLat: 25.0478, CenterLng: 121.5170,
			})
			if len(res.Kept) != 1 || res.Kept[0].PlaceID != unknown.PlaceID {
				t.Fatalf("未知營業時間應保留，got kept=%+v excluded=%+v", res.Kept, res.Excluded)
			}
			for _, entry := range res.Kept[0].Trace {
				if entry.Factor == "closing_soon" || strings.Contains(entry.Reason, "打烊") {
					t.Errorf("未知營業時間不應有 closing-soon factor：%+v", entry)
				}
			}
			if len(res.Excluded) != 1 || res.Excluded[0].PlaceID != closed.PlaceID ||
				!HasKind(res.Excluded[0].Kinds, "closed") ||
				!strings.Contains(res.Excluded[0].Reason, "用餐時間未營業") {
				t.Fatalf("已知未營業控制組應排除，got %+v", res.Excluded)
			}
		})
	}
}

func TestScoringFactors(t *testing.T) {
	rJP := rest(func(r *places.Restaurant) { r.PlaceID = "jp"; r.CuisineTags = []string{"japanese"} })
	rKR := rest(func(r *places.Restaurant) { r.PlaceID = "kr"; r.CuisineTags = []string{"korean"} })
	ms := []Member{
		member(nil), // 偏好 japanese
		member(func(m *Member) { m.UserID = "u2"; m.Cuisines = []string{"japanese", "korean"} }),
	}
	res := Evaluate(EngineInput{Restaurants: []places.Restaurant{rJP, rKR}, Members: ms,
		Now: lunchMonday, CenterLat: 25.0478, CenterLng: 121.5170})
	if len(res.Kept) != 2 {
		t.Fatalf("應保留 2 家，got %d", len(res.Kept))
	}
	byID := map[string]Candidate{}
	for _, c := range res.Kept {
		byID[c.PlaceID] = c
	}
	if !(byID["jp"].Score > byID["kr"].Score) {
		t.Errorf("2/2 命中的日式應高於 1/2 命中的韓式：%f vs %f", byID["jp"].Score, byID["kr"].Score)
	}
	var sum float64
	for _, c := range res.Kept {
		sum += c.Probability
		if len(c.Trace) != 5 { // 含無紀錄時倍率 1 的 recency
			t.Errorf("%s trace 應有 5 個公開因素，got %d", c.PlaceID, len(c.Trace))
		}
		for _, e := range c.Trace {
			if e.Reason == "" || e.Mult <= 0 {
				t.Errorf("trace 不完整: %+v", e)
			}
		}
	}
	if sum < 0.9999 || sum > 1.0001 {
		t.Errorf("機率總和應為 1，got %f", sum)
	}
}

func TestDistFactor(t *testing.T) {
	for _, tc := range []struct {
		name          string
		lng           float64
		members       []Member
		wantMult      float64
		wantReasons   []string
		checkOverhead bool
	}{
		{"near clamp", 121.5170, []Member{member(nil)}, weights.DistMultBest, nil, false},
		{"far clamp", 121.5430, []Member{member(nil)}, weights.DistMultWorst, nil, false},
		{"slowest member", 121.5319, []Member{member(nil), member(func(m *Member) { m.UserID = "u2"; m.Transport = "transit" })}, 0, []string{"最慢", "步行"}, false},
		{"transit overhead", 121.5319, []Member{member(func(m *Member) { m.Transport = "transit" })}, 0, nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := rest(func(r *places.Restaurant) { r.Lat = 25.0478; r.Lng = tc.lng })
			entry := distFactor(r, EngineInput{Members: tc.members, CenterLat: 25.0478, CenterLng: 121.5170})
			if tc.wantMult != 0 && entry.Mult != tc.wantMult {
				t.Fatalf("mult = %v, want %v", entry.Mult, tc.wantMult)
			}
			for _, reason := range tc.wantReasons {
				if !strings.Contains(entry.Reason, reason) {
					t.Errorf("reason %q missing %q", entry.Reason, reason)
				}
			}
			if tc.checkOverhead && !strings.Contains(entry.Reason, "16 分鐘") && !strings.Contains(entry.Reason, "15 分鐘") {
				t.Fatalf("overhead missing: %q", entry.Reason)
			}
		})
	}
}

// 確認所有依賴圓心的計分、機率與 trace 輸出，都統一使用 snapCenter 對齊後的網格點，
// 不會各自混用原始座標與網格點。
func TestCenterDerivedPublicValuesShareSnappedCenter(t *testing.T) {
	a := rest(func(r *places.Restaurant) { r.PlaceID = "a"; r.Lat = 25.0568 })
	b := rest(func(r *places.Restaurant) { r.PlaceID = "b"; r.Lat = 25.0595 })
	// 兩家除了位置以外完全相同（同 tags/價位/營業時間、無投票與曝光/近期資料）。
	// 下雨讓 weather 那條通道也上場。
	in := EngineInput{Restaurants: []places.Restaurant{a, b}, Members: []Member{member(nil)},
		Now: lunchMonday, CenterLat: 25.0478, CenterLng: 121.5170,
		Weather: &Weather{RainMM: 2.0}}
	res := Evaluate(in)
	if len(res.Kept) != 2 {
		t.Fatalf("兩家都應保留，got excluded %+v", res.Excluded)
	}
	prob, score := map[string]float64{}, map[string]float64{}
	traceProduct := map[string]float64{}
	trace := map[string]map[string]TraceEntry{}
	for _, c := range res.Kept {
		prob[c.PlaceID], score[c.PlaceID], traceProduct[c.PlaceID] = c.Probability, c.Score, 1
		trace[c.PlaceID] = map[string]TraceEntry{}
		for _, e := range c.Trace {
			trace[c.PlaceID][e.Factor] = e
			traceProduct[c.PlaceID] *= e.Mult
		}
	}

	// 手算對照（刻意不呼叫 snapCenter/distFactor/rainFactor，否則對照會跟著實作一起漂）：
	// 圓心網格：緯度格寬 300/111320 = 0.00269493 度，25.0478/0.00269493 = 9294.40 → 格點 9294
	//   → 9294*300/111320 = 25.0467122 度。
	// 經度格寬 300/(111320*cos 25.0467122°) = 0.00297466 度，121.5170/0.00297466 = 40850.66
	//   → 格點 40851 → 121.5179180 度。量化圓心距真實圓心 152 公尺。
	// a 到量化圓心的大圓距離 1124.04 公尺（到真實圓心是 1000.96），單一步行成員
	// （75 公尺/分、overhead 0）→ 14.987 分鐘。
	//   distance：1.2 + (0.7-1.2)*(14.987-5)/20 = 0.95032
	//   weather ：1 - (1-0.7)*(14.987-5)/15     = 0.80026
	// 若改用真實圓心會是 13.35 分鐘 → 0.99135 / 0.83308，且 reason 會寫「13 分鐘」——
	// 差距是容許誤差的 400 倍，這條對照分辨得出來。
	for _, c := range []struct {
		factor string
		mult   float64
		reason string
	}{
		{"distance", 0.95032, "平均交通約 15 分鐘（最慢 15 分鐘，步行）"},
		{"weather", 0.80026, ""},
	} {
		got := trace["a"][c.factor]
		// 1e-4 對應約 0.3 公尺的距離解析度：手算距離只寫到小數點後兩位，容許誤差取到這裡。
		if math.Abs(got.Mult-c.mult) > 1e-4 {
			t.Errorf("a 的 %s 倍率 = %v，從量化圓心（1124.04m）算應為 %v", c.factor, got.Mult, c.mult)
		}
		// reason 的「平均交通約 N 分鐘」須與倍率共用同一組對齊後的距離。
		if c.reason != "" && got.Reason != c.reason {
			t.Errorf("a 的 %s reason = %q，應為 %q", c.factor, got.Reason, c.reason)
		}
	}

	// Score（進而 Probability）必須剛好等於 trace 各因素倍率的乘積，計分與顯示同源。
	for _, id := range []string{"a", "b"} {
		if math.Abs(score[id]-traceProduct[id]) > 1e-12 {
			t.Errorf("%s 的 Score %v ≠ trace 倍率乘積 %v：計分與 trace 不一致",
				id, score[id], traceProduct[id])
		}
	}
	if got, want := prob["a"]/prob["b"], traceProduct["a"]/traceProduct["b"]; math.Abs(got-want) > 1e-12 {
		t.Errorf("機率比值 %v 應等於 trace 倍率比值 %v", got, want)
	}
	// 幾何有效性：兩家距離不同，距離因素確實還有分辨力（否則上面全是零假設）。
	if trace["a"]["distance"] == trace["b"]["distance"] {
		t.Fatalf("測試幾何無效：兩家的 distance entry 應不同")
	}
}

// 確認落在同一個圓心網格內的兩個輸入座標，對同一組候選會產出完全一致的 trace、分數與機率。
func TestSameCenterGridInputsIdentical(t *testing.T) {
	// 兩個圓心都落在格點 (9294, 40851) = (25.0467122, 121.5179180) 這一格內：
	//   緯度：25.0457122/0.00269493 = 9293.63 → 9294 ✓、25.0477122/0.00269493 = 9294.37 → 9294 ✓
	//   經度：121.5169180/0.00297466 = 40850.66 → 40851 ✓、121.5189180/0.00297466 = 40851.34 ✓
	// 兩者相距 300 公尺（幾乎是一整格寬）。
	centerA := [2]float64{25.0457122, 121.5169180}
	centerB := [2]float64{25.0477122, 121.5189180}
	if d := places.Haversine(centerA[0], centerA[1], centerB[0], centerB[1]); d < 200 {
		t.Fatalf("測試幾何無效：兩圓心只差 %.0f 公尺，量化與否分辨不出來", d)
	}
	// n1/n2 刻意選在到 A 與到 B 距離跨過 300 公尺邊界的位置，確認對齊的是圓心而非個別距離。
	cands := []places.Restaurant{
		rest(func(r *places.Restaurant) { r.PlaceID = "p1" }),
		rest(func(r *places.Restaurant) { r.PlaceID = "n1"; r.Lat = 25.0530; r.Lng = 121.5200 }),
		rest(func(r *places.Restaurant) { r.PlaceID = "n2"; r.Lat = 25.0560; r.Lng = 121.5150 }),
	}
	run := func(center [2]float64) map[string]Candidate {
		res := Evaluate(EngineInput{Restaurants: cands, Members: []Member{member(nil)},
			Now: lunchMonday, CenterLat: center[0], CenterLng: center[1],
			Weather: &Weather{RainMM: 2.0}})
		if len(res.Kept) != len(cands) {
			t.Fatalf("三家都應保留，got excluded %+v", res.Excluded)
		}
		byID := map[string]Candidate{}
		for _, c := range res.Kept {
			byID[c.PlaceID] = c
		}
		return byID
	}
	gotA, gotB := run(centerA), run(centerB)

	for _, id := range []string{"p1", "n1", "n2"} {
		a, b := gotA[id], gotB[id]
		if a.Probability != b.Probability || a.Score != b.Score {
			t.Errorf("%s 的機率/分數隨同格內的圓心位移改變：%v/%v vs %v/%v", id, a.Probability, a.Score, b.Probability, b.Score)
		}
		if len(a.Trace) != len(b.Trace) {
			t.Fatalf("%s 的 trace 長度不同：%d vs %d", id, len(a.Trace), len(b.Trace))
		}
		for i := range a.Trace {
			if a.Trace[i] != b.Trace[i] { // TraceEntry 是可比較的值型別，Reason 字串一併比對
				t.Errorf("%s 的 trace[%d] 隨同格內的圓心位移改變：%+v vs %+v",
					id, i, a.Trace[i], b.Trace[i])
			}
		}
	}
	// 幾何有效性：三家的 distance 必須互不相同，否則上面比的是三個常數。
	seen := map[float64]string{}
	for _, id := range []string{"p1", "n1", "n2"} {
		for _, e := range gotA[id].Trace {
			if e.Factor != "distance" {
				continue
			}
			if prev, dup := seen[e.Mult]; dup {
				t.Fatalf("測試幾何無效：%s 與 %s 的 distance 倍率相同（%v）", prev, id, e.Mult)
			}
			seen[e.Mult] = id
		}
	}
}

func TestClosingSoonDemoted(t *testing.T) {
	soon := rest(func(r *places.Restaurant) { r.PlaceID = "soon"; r.Hours = places.Daily([2]int{0, 750}) }) // 12:30 打烊
	late := rest(func(r *places.Restaurant) { r.PlaceID = "late"; r.Hours = places.Daily([2]int{0, 1440}) })
	res := Evaluate(EngineInput{Restaurants: []places.Restaurant{soon, late},
		Members: []Member{member(nil)}, Now: lunchMonday, CenterLat: 25.0478, CenterLng: 121.5170})
	byID := map[string]Candidate{}
	for _, c := range res.Kept {
		byID[c.PlaceID] = c
	}
	want := byID["late"].Score * weights.ClosingSoonMult
	got := byID["soon"].Score
	if got < want-0.0001 || got > want+0.0001 {
		t.Errorf("即將打烊應 ×%.1f：got %f want %f", weights.ClosingSoonMult, got, want)
	}
	if entry := closingFactor(soon, EngineInput{Now: lunchMonday}); entry.Reason != "12:30 打烊" {
		t.Errorf("打烊理由應顯示絕對時刻，got %q", entry.Reason)
	}
}

// 馬上出發：營業與快打烊看「現在 + 最慢成員交通時間」；有用餐時間時 Now 已是抵達時刻，不再加。
func TestDepartNowJudgesAtArrival(t *testing.T) {
	cLat, cLng := snapCenter(25.0478, 121.5170)
	at20 := func(id string, hours places.OpeningHours) places.Restaurant { // 量化圓心正北 1500 m：步行 20 分鐘
		return rest(func(r *places.Restaurant) {
			r.PlaceID, r.Hours, r.Lat, r.Lng = id, hours, cLat+1500/111194.93, cLng
		})
	}
	rs := []places.Restaurant{
		at20("gone", places.Daily([2]int{0, 735})), // 12:15 打烊：現在營業、抵達已打烊；同時初選落選，守 shortlist 路徑
		// 13:03 打烊：現在剩 63 分、抵達剩 43 分；若改從真實圓心算（約 1382 m）會剩 45 分 → 守 snapCenter
		at20("tight", places.Daily([2]int{0, 783})),
		at20("opens", places.Daily([2]int{725, 1440})), // 12:05 開門：現在未營業、抵達已營業
		// 12:19 打烊：最慢（步行 20 分）抵達已打烊；取平均（17.75 分）會誤留 → 守「最慢成員」
		at20("slowest", places.Daily([2]int{0, 739})),
	}
	members := []Member{member(nil), member(func(m *Member) { m.UserID, m.Transport = "u2", "transit" })} // 大眾運輸 15.5 分
	for _, tc := range []struct {
		departNow             bool
		excluded, tightReason string // excluded：依輸入順序的「id:kinds」，| 分隔
		tightMult             float64
	}{
		{true, "gone:shortlist,closed|slowest:closed", "13:03 打烊", weights.ClosingSoonMult},
		{false, "gone:shortlist|opens:closed", "營業時間充裕", 1.0},
	} {
		res := Evaluate(EngineInput{Restaurants: rs, Members: members, ShortlistExcluded: map[string]bool{"gone": true},
			Now: lunchMonday, DepartNow: tc.departNow, CenterLat: 25.0478, CenterLng: 121.5170})
		var excluded []string
		for _, e := range res.Excluded {
			excluded = append(excluded, e.PlaceID+":"+strings.Join(e.Kinds, ","))
		}
		if got := strings.Join(excluded, "|"); got != tc.excluded {
			t.Fatalf("departNow=%v 排除應為 %s，got %s", tc.departNow, tc.excluded, got)
		}
		var got *TraceEntry
		for _, c := range res.Kept {
			for _, e := range c.Trace {
				if c.PlaceID == "tight" && e.Factor == "closing_soon" {
					got = &e
				}
			}
		}
		if got == nil || got.Mult != tc.tightMult || got.Reason != tc.tightReason {
			t.Errorf("departNow=%v tight 應 ×%v「%s」，got %+v", tc.departNow, tc.tightMult, tc.tightReason, got)
		}
	}
}

// 營業時段是餐廳當地時鐘：roomEvalTime 給的是 APP_TZ 時刻，引擎須換到餐廳時區再判定。
func TestTimeJudgmentsUseRestaurantLocalTime(t *testing.T) {
	load := func(name string) *time.Location {
		loc, err := time.LoadLocation(name)
		if err != nil {
			t.Fatal(err)
		}
		return loc
	}
	tokyo, newYork := load("Asia/Tokyo"), load("America/New_York")
	monday := func(loc *time.Location, hh, mm int) time.Time { // 2026-08-03 是週一
		return time.Date(2026, 8, 3, hh, mm, 0, 0, loc)
	}
	for _, tc := range []struct {
		name       string
		tz         string
		hours      places.OpeningHours
		tags       []string
		local      time.Time
		factor     string // 應出現的 trace 因素；"" = 只驗證保留
		wantReason string
	}{
		{"東京 22:30 快打烊", "Asia/Tokyo", places.Daily([2]int{660, 1380}), nil,
			monday(tokyo, 22, 30), "closing_soon", "23:00 打烊"},
		{"東京 17:30 已開門", "Asia/Tokyo", places.Daily([2]int{1020, 1380}), nil,
			monday(tokyo, 17, 30), "", ""},
		{"紐約 08:00 早餐時段", "America/New_York", places.Daily([2]int{0, 1440}), []string{"breakfast"},
			monday(newYork, 8, 0), "timeslot", "早餐時段加成"},
		// 紐約週日 20:00 = 台北週一 08:00：星期也要跟著換，不能只換時鐘
		{"紐約週日晚上跨日", "America/New_York", places.OpeningHours{"sun": {{1080, 1380}}}, nil,
			time.Date(2026, 8, 2, 20, 0, 0, 0, newYork), "", ""},
		{"時區未知沿用 APP_TZ", "", places.Daily([2]int{0, 750}), nil,
			monday(appLocation, 12, 0), "closing_soon", "12:30 打烊"},
		{"時區無效沿用 APP_TZ", "Mars/Base", places.Daily([2]int{0, 750}), nil,
			monday(appLocation, 12, 0), "closing_soon", "12:30 打烊"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := rest(func(r *places.Restaurant) {
				r.TimeZone, r.Hours = tc.tz, tc.hours
				if tc.tags != nil {
					r.CuisineTags = tc.tags
				}
			})
			// 比照正式路徑：roomEvalTime 一律回 APP_TZ 時刻
			res := Evaluate(EngineInput{Restaurants: []places.Restaurant{r}, Members: []Member{member(nil)},
				Now: tc.local.In(appLocation), CenterLat: r.Lat, CenterLng: r.Lng})
			if len(res.Kept) != 1 {
				t.Fatalf("當地營業中應保留，got excluded %+v", res.Excluded)
			}
			if tc.factor == "" {
				return
			}
			for _, e := range res.Kept[0].Trace {
				if e.Factor == tc.factor {
					if e.Mult == 1.0 || e.Reason != tc.wantReason {
						t.Fatalf("%s = ×%v %q, want 非中性 %q", tc.factor, e.Mult, e.Reason, tc.wantReason)
					}
					return
				}
			}
			t.Fatalf("缺 %s trace：%+v", tc.factor, res.Kept[0].Trace)
		})
	}
}

func TestEvaluateVotes(t *testing.T) {
	for _, tc := range []struct {
		name  string
		votes map[string]VoteInfo
		veto  bool
		boost float64
		solo  bool
	}{
		{"two up votes boost score", map[string]VoteInfo{"a": {Ups: 2}}, false, 1 + 2*weights.VoteBoostPerUp, false},
		{"veto removes candidate", map[string]VoteInfo{"a": {Vetoers: []string{"小明", "小華"}}}, true, 0, false},
		{"nil votes keep candidates neutral", nil, false, 1, false},
		{"solo nil votes", nil, false, 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := rest(func(r *places.Restaurant) { r.PlaceID = "a" })
			b := rest(func(r *places.Restaurant) { r.PlaceID = "b" })
			restaurants := []places.Restaurant{a, b}
			if tc.solo {
				restaurants = restaurants[:1]
			}
			res := Evaluate(EngineInput{Restaurants: restaurants, Members: []Member{member(nil)}, Now: lunchMonday, CenterLat: 25.0478, CenterLng: 121.5170, Votes: tc.votes})
			if tc.solo {
				if len(res.Kept) != 1 {
					t.Fatalf("nil votes excluded solo candidate: %+v", res.Excluded)
				}
				return
			}
			if tc.veto {
				if len(res.Kept) != 1 || res.Kept[0].PlaceID != "b" || len(res.Excluded) != 1 {
					t.Fatalf("veto kept=%+v excluded=%+v", res.Kept, res.Excluded)
				}
				e := res.Excluded[0]
				if !HasKind(e.Kinds, "veto") || e.Reason != "遭 小明、小華 否決（可收回）" {
					t.Errorf("veto exclusion=%+v", e)
				}
				if p := res.Kept[0].Probability; p < 0.9999 || p > 1.0001 {
					t.Errorf("only candidate probability=%f, want 1", p)
				}
				return
			}
			if len(res.Kept) != 2 {
				t.Fatalf("expected both candidates: %+v", res)
			}
			byID := map[string]Candidate{}
			for _, c := range res.Kept {
				byID[c.PlaceID] = c
				if len(c.Trace) != 5 { // 含無紀錄時倍率 1 的 recency
					t.Errorf("%s public trace length=%d, want 5", c.PlaceID, len(c.Trace))
				}
			}
			want := byID["b"].Score * tc.boost
			if got := byID["a"].Score; math.Abs(got-want) > 0.0001 {
				t.Errorf("score=%f, want %f", got, want)
			}
		})
	}
}

func recencyIn(rc RecencyCount, exploration string, nMembers int) EngineInput {
	ms := make([]Member, nMembers)
	for i := range ms {
		ms[i] = member(func(m *Member) { m.UserID = fmt.Sprintf("u%d", i) })
	}
	return EngineInput{Restaurants: []places.Restaurant{rest(nil)}, Members: ms,
		Now: lunchMonday, CenterLat: 25.0478, CenterLng: 121.5170,
		Recency:     map[string]RecencyCount{"p1": rc},
		Exploration: exploration}
}

func recencyMult(t *testing.T, in EngineInput) float64 {
	t.Helper()
	res := Evaluate(in)
	if len(res.Kept) != 1 {
		t.Fatalf("應保留，got %+v", res.Excluded)
	}
	for _, e := range res.Kept[0].Trace {
		if e.Factor == "recency" {
			return e.Mult
		}
	}
	t.Fatal("trace 缺 recency 因素")
	return 0
}

func TestRecencyFactor(t *testing.T) {
	// spec §5：全員 14 天內 → ×0.3；比例線性；15–30 天減半計
	cases := []struct {
		name string
		rc   RecencyCount
		expl string
		n    int
		want float64
	}{
		{"全員 14 天內", RecencyCount{Fresh: 4}, "balanced", 4, 0.3},
		{"半數 14 天內（線性內插）", RecencyCount{Fresh: 2}, "balanced", 4, 0.65},
		{"15-30 天減半計", RecencyCount{Fading: 4}, "balanced", 4, 0.65},
		{"無紀錄中性", RecencyCount{}, "balanced", 4, 1.0},
		{"熟悉檔懲罰減半", RecencyCount{Fresh: 4}, "familiar", 4, 0.65},
		{"explore 的 recency 與 balanced 等價（探索語意改由 exposure 因素承擔）", RecencyCount{Fresh: 4}, "explore", 4, 0.3},
		{"空字串視為 balanced", RecencyCount{Fresh: 4}, "", 4, 0.3},
		{"mixed fresh and fading private reason", RecencyCount{Fresh: 1, Fading: 2}, "balanced", 4, 0.65},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in := recencyIn(c.rc, c.expl, c.n)
			got := recencyMult(t, in)
			for _, entry := range Evaluate(in).Kept[0].Trace {
				if entry.Factor == "recency" && entry.Reason != "依群體近期用餐概況調整" {
					t.Errorf("recency reason=%q", entry.Reason)
				}
			}
			if got < c.want-0.0001 || got > c.want+0.0001 {
				t.Errorf("want %f got %f", c.want, got)
			}
		})
	}
}

// 場上固定放一家「舊店」（Recommended>0）：新店加成只在混合場景有相對意義，
// 全場皆新時會被正規化抵銷、應為中性（D21）——單獨測 p1 時需要這個對照組。
func exposureIn(c ExposureCount, exploration string) EngineInput {
	old := rest(func(r *places.Restaurant) { r.PlaceID = "p-old" })
	return EngineInput{Restaurants: []places.Restaurant{rest(nil), old}, Members: []Member{member(nil), member(nil), member(nil), member(nil)},
		Now: lunchMonday, CenterLat: 25.0478, CenterLng: 121.5170,
		Exposure:    map[string]ExposureCount{"p1": c, "p-old": {Recommended: 3}},
		Exploration: exploration}
}

func exposureMult(t *testing.T, in EngineInput) (float64, bool) {
	t.Helper()
	res := Evaluate(in)
	if len(res.Kept) == 0 {
		t.Fatalf("應保留，got %+v", res.Excluded)
	}
	for _, e := range res.Kept[0].Trace { // Kept[0] = p1（輸入順序）
		if e.Factor == "exposure" {
			return e.Mult, true
		}
	}
	return 1.0, false
}

func TestExposureFactor(t *testing.T) {
	cases := []struct {
		name        string
		c           ExposureCount
		exploration string
		want        float64
		wantTrace   bool
	}{
		{"新店_balanced", ExposureCount{}, "balanced", 1.1, true},
		{"新店_explore加倍", ExposureCount{}, "explore", 1.2, true},
		{"新店_familiar關閉", ExposureCount{}, "familiar", 1.0, false},
		{"推薦過未中選_中性", ExposureCount{Recommended: 3}, "balanced", 1.0, true},
		{"熟店_粗分組", ExposureCount{Recommended: 30, Chosen: 8}, "balanced", 0.95, true}, // 4 人房 8/20 -> 0.5 bucket
		{"熟店_達門檻", ExposureCount{Recommended: 30, Chosen: 20}, "balanced", 0.9, true},
		{"熟店_explore加重", ExposureCount{Recommended: 30, Chosen: 20}, "explore", 0.85, true},
		{"熟店_familiar關閉", ExposureCount{Recommended: 30, Chosen: 20}, "familiar", 1.0, false},
		{"未知檔位當balanced", ExposureCount{}, "", 1.1, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, hasTrace := exposureMult(t, exposureIn(c.c, c.exploration))
			if hasTrace != c.wantTrace {
				t.Fatalf("trace presence = %v, want %v", hasTrace, c.wantTrace)
			}
			if diff := got - c.want; diff > 1e-9 || diff < -1e-9 {
				t.Errorf("mult = %v, want %v", got, c.want)
			}
		})
	}
}

func TestExposureContext(t *testing.T) {
	for _, tc := range []struct {
		name      string
		count     ExposureCount
		setup     func(*EngineInput)
		want      float64
		wantTrace bool
	}{
		{"nil history", ExposureCount{}, func(in *EngineInput) { in.Exposure = nil }, 1, false},
		{"all new", ExposureCount{}, func(in *EngineInput) { in.Exposure["p-old"] = ExposureCount{} }, 1, false},
		{"excluded old candidate cannot enable bonus", ExposureCount{}, func(in *EngineInput) { in.Restaurants[1].PriceLevel = 4 }, 1, false},
		{"own search baseline remains new", ExposureCount{Recommended: 4}, func(in *EngineInput) { in.ExposureCounted = map[string]bool{"p1": true} }, 1.1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := exposureIn(tc.count, "balanced")
			tc.setup(&in)
			got, hasTrace := exposureMult(t, in)
			if got != tc.want || hasTrace != tc.wantTrace {
				t.Fatalf("mult=%v trace=%v, want %v/%v", got, hasTrace, tc.want, tc.wantTrace)
			}
		})
	}
}

func TestExposureBaselineDoesNotSubtractCandidateExcludedAtSearch(t *testing.T) {
	in := exposureIn(ExposureCount{Recommended: 2}, "balanced")
	in.Members = append(in.Members, member(func(m *Member) { m.UserID = "u2" }))
	// p1 搜尋時遭排除，沒有收到本房曝光 +1，因此不在 counted 集合。
	in.ExposureCounted = map[string]bool{"p-old": true}

	entry := exposureFactor(in.Restaurants[0], in)
	if entry.Mult != 1.0 || strings.Contains(entry.Reason, "新出現") {
		t.Fatalf("搜尋時被排除的候選不可扣 baseline 或取得新店加成：got %+v", entry)
	}
}

// 五人房吃過一次 ≠ 吃滿懲罰（D21/OV#5：人均門檻）
func TestChosenPenaltyIsPerCapita(t *testing.T) {
	in := exposureIn(ExposureCount{Recommended: 9, Chosen: 1}, "balanced")
	in.Members = append(in.Members, member(func(m *Member) { m.UserID = "u5" }))
	got, hasTrace := exposureMult(t, in)
	want := 1.0 // 1/(5*5) = 0.04 -> neutral coarse bucket
	if !hasTrace || got < want-1e-9 || got > want+1e-9 {
		t.Fatalf("五人房 Chosen=1 應僅極輕降權：got %v want %v", got, want)
	}
	if entry := exposureFactor(in.Restaurants[0], in); entry.Reason != "依群體曝光概況調整" {
		t.Fatalf("中選 trace 不應公開精確人次：got %q", entry.Reason)
	}
}

func rainIn(w *Weather, transport string, lat float64) EngineInput {
	return EngineInput{
		Restaurants: []places.Restaurant{rest(func(r *places.Restaurant) { r.Lat = lat })},
		Members:     []Member{member(func(m *Member) { m.Transport = transport })},
		Now:         lunchMonday, CenterLat: 25.0478, CenterLng: 121.5170,
		Weather: w,
	}
}

func weatherMult(t *testing.T, in EngineInput) (float64, bool) {
	t.Helper()
	res := Evaluate(in)
	if len(res.Kept) != 1 {
		t.Fatalf("應保留，got %+v", res.Excluded)
	}
	for _, e := range res.Kept[0].Trace {
		if e.Factor == "weather" {
			return e.Mult, true
		}
	}
	return 1.0, false
}

func TestRainFactor(t *testing.T) {
	rain := &Weather{RainMM: 2.0}
	cases := []struct {
		name      string
		in        EngineInput
		want      float64
		wantTrace bool
	}{
		{"無資料中性", rainIn(nil, "walking", 25.0586), 1.0, false},
		{"沒下雨中性", rainIn(&Weather{RainMM: 0}, "walking", 25.0586), 1.0, false},
		// 距離從量化圓心（25.0467122, 121.5179180）起算 = 1323.8 公尺（真實圓心是 1201.1），
		// 步行 75 公尺/分 → 17.65 分鐘 → 1 - 0.3*(17.65-5)/15 = 0.747。
		{"雨天步行遠_降權", rainIn(rain, "walking", 25.0586), 0.747, true},
		{"雨天開車_中性無trace", rainIn(rain, "driving", 25.0586), 1.0, false},
		// 160.4 公尺 → 2.14 分鐘，未達 RainWalkFreeMin，但仍出 trace（「雨天，但步行距離近」）
		{"雨天步行近_中性有trace", rainIn(rain, "walking", 25.0480), 1.0, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, hasTrace := weatherMult(t, c.in)
			if hasTrace != c.wantTrace {
				t.Fatalf("trace presence = %v, want %v", hasTrace, c.wantTrace)
			}
			if diff := got - c.want; diff > 0.01 || diff < -0.01 {
				t.Errorf("mult = %v, want %v", got, c.want)
			}
		})
	}

	t.Run("混合交通取平均", func(t *testing.T) {
		rain := &Weather{RainMM: 2.0}
		in := rainIn(rain, "walking", 25.0586)
		in.Members = append(in.Members, member(func(m *Member) { m.UserID = "u2"; m.Transport = "driving" }))
		got, hasTrace := weatherMult(t, in)
		if !hasTrace || got < 0.868 || got > 0.878 { // (0.747 + 1.0) / 2 ≈ 0.873
			t.Fatalf("got %v trace=%v, want ≈0.873", got, hasTrace)
		}
	})
}

func TestTimeSlotFactor(t *testing.T) {
	for _, tc := range []struct {
		name      string
		now       time.Time
		tags      []string
		wantTrace bool
	}{
		{"早餐命中", at(time.Monday, 8, 0), []string{"breakfast", "taiwanese"}, true},
		{"午餐不加成", lunchMonday, []string{"breakfast"}, false},
		{"早餐未命中", at(time.Monday, 8, 0), []string{"japanese"}, false},
		{"晚餐時段已移除", at(time.Monday, 19, 0), []string{"hotpot"}, false},
		{"05:59 尚未開始", at(time.Monday, 5, 59), []string{"breakfast"}, false},
		{"06:00 開始", at(time.Monday, 6, 0), []string{"breakfast"}, true},
		{"10:59 尚未結束", at(time.Monday, 10, 59), []string{"breakfast"}, true},
		{"11:00 結束", at(time.Monday, 11, 0), []string{"breakfast"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := Evaluate(EngineInput{Restaurants: []places.Restaurant{rest(func(r *places.Restaurant) { r.CuisineTags = tc.tags })}, Members: []Member{member(nil)}, Now: tc.now, CenterLat: 25.0478, CenterLng: 121.5170})
			if len(res.Kept) != 1 {
				t.Fatalf("expected kept candidate: %+v", res.Excluded)
			}
			found := false
			for _, e := range res.Kept[0].Trace {
				if e.Factor == "timeslot" {
					found = true
					if e.Mult != weights.TimeSlotBoostMult {
						t.Errorf("mult = %v, want %v", e.Mult, weights.TimeSlotBoostMult)
					}
				}
			}
			if found != tc.wantTrace {
				t.Fatalf("trace presence = %v, want %v", found, tc.wantTrace)
			}
		})
	}
}

func TestSatisfactionEMA(t *testing.T) {
	for _, tc := range []struct {
		name            string
		samples         []float64
		want, tolerance float64
	}{
		{"single sample initializes EMA", []float64{1}, 1, 0},
		{"fold oldest to newest", []float64{1, 0}, 0.7, 0.001},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := SatisfactionEMA(tc.samples); math.Abs(got-tc.want) > tc.tolerance {
				t.Fatalf("EMA = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestPrefFairnessBoost(t *testing.T) {
	for _, tc := range []struct {
		name                    string
		satisfaction            map[string]float64
		emptyFirst, emptySecond bool
		want                    float64
		wantFairness            bool
	}{
		{"無資料", nil, false, false, 1.05, false},
		{"最低者加重且匿名", map[string]float64{"u1": 0.2, "u2": 0.8}, false, false, 1.2, true},
		{"差距不足", map[string]float64{"u1": 0.50, "u2": 0.55}, false, false, 1.05, false},
		{"只有單人資料", map[string]float64{"u1": 0.2}, false, false, 1.05, false},
		{"最低者空偏好不宣告校正", map[string]float64{"u1": 0.1, "u2": 0.9}, true, false, 0, false},
		{"空偏好者仍納入比較", map[string]float64{"u1": 0.2, "u2": 0.8}, false, true, 1.2, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ms := []Member{member(nil), member(func(m *Member) { m.UserID = "u2"; m.DisplayName = "小華"; m.Cuisines = []string{"taiwanese"} })}
			if tc.emptyFirst {
				ms[0].Cuisines = nil
			}
			if tc.emptySecond {
				ms[1].Cuisines = nil
			}
			result := Evaluate(EngineInput{Restaurants: []places.Restaurant{rest(nil)}, Members: ms, Now: lunchMonday, CenterLat: 25.0478, CenterLng: 121.5170, Satisfaction: tc.satisfaction})
			if len(result.Kept) != 1 {
				t.Fatalf("expected kept candidate: %+v", result)
			}
			for _, e := range result.Kept[0].Trace {
				if e.Factor != "preference" {
					continue
				}
				if tc.want != 0 && math.Abs(e.Mult-tc.want) > 0.001 {
					t.Errorf("mult = %v, want %v", e.Mult, tc.want)
				}
				if strings.Contains(e.Reason, "公平") != tc.wantFairness || (tc.wantFairness && (!strings.Contains(e.Reason, "公平校正") || strings.Contains(e.Reason, "小明"))) {
					t.Errorf("unexpected fairness reason: %q", e.Reason)
				}
				return
			}
			t.Fatal("trace 缺 preference 因素")
		})
	}
}

func TestNewFactorsChangeOutcome(t *testing.T) {
	probOf := func(t *testing.T, in EngineInput, key string) float64 {
		t.Helper()
		for _, c := range Evaluate(in).Kept {
			if c.PlaceID == key {
				return c.Probability
			}
		}
		t.Fatalf("%s 不在 kept", key)
		return 0
	}
	near := rest(func(r *places.Restaurant) { r.PlaceID = "near" })
	far := rest(func(r *places.Restaurant) { r.PlaceID = "far"; r.Lat = 25.0586 }) // ~1.2km
	base := func() EngineInput {
		return EngineInput{Restaurants: []places.Restaurant{near, far}, Members: []Member{member(nil), member(nil), member(nil), member(nil)},
			Now: lunchMonday, CenterLat: 25.0478, CenterLng: 121.5170}
	}

	for _, tc := range []struct {
		name, key string
		minimum   float64
		decrease  bool
		inputs    func() (EngineInput, EngineInput)
	}{
		{"heavy rain demotes distant walking option", "far", 0.05, true, func() (EngineInput, EngineInput) {
			off, on := base(), base()
			on.Weather = &Weather{RainMM: 5}
			return off, on
		}},
		{"explore boosts new restaurant", "near", 0.03, false, func() (EngineInput, EngineInput) {
			off, on := base(), base()
			on.Exploration = "explore"
			on.Exposure = map[string]ExposureCount{"near": {}, "far": {Recommended: 5}}
			return off, on
		}},
		{"per-capita chosen penalty", "near", 0.02, true, func() (EngineInput, EngineInput) {
			off, on := base(), base()
			on.Exposure = map[string]ExposureCount{"near": {Recommended: 30, Chosen: 20}, "far": {Recommended: 30}}
			return off, on
		}},
		{"breakfast time boost", "bf", 0.03, false, func() (EngineInput, EngineInput) {
			bf := rest(func(r *places.Restaurant) { r.PlaceID = "bf"; r.CuisineTags = []string{"breakfast", "japanese"} })
			off, on := base(), base()
			off.Restaurants = []places.Restaurant{near, bf}
			on.Restaurants = []places.Restaurant{near, bf}
			on.Now = at(time.Monday, 8, 0)
			return off, on
		}},
		{"four-person fairness boosts least satisfied preference", "jp", 0.04, false, func() (EngineInput, EngineInput) {
			mk := func() EngineInput {
				return EngineInput{
					Restaurants: []places.Restaurant{rest(func(r *places.Restaurant) { r.PlaceID = "jp" }), rest(func(r *places.Restaurant) { r.PlaceID = "tw"; r.CuisineTags = []string{"taiwanese"} })},
					Members:     []Member{member(nil), member(func(m *Member) { m.UserID = "u3" }), member(func(m *Member) { m.UserID = "u4"; m.Cuisines = []string{"taiwanese"} }), member(func(m *Member) { m.UserID = "u2"; m.Cuisines = []string{"taiwanese"} })},
					Now:         lunchMonday, CenterLat: 25.0478, CenterLng: 121.5170,
				}
			}
			off, on := mk(), mk()
			on.Satisfaction = map[string]float64{"u1": 0.2, "u2": 0.8}
			return off, on
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			off, on := tc.inputs()
			diff := probOf(t, on, tc.key) - probOf(t, off, tc.key)
			if tc.decrease {
				diff = -diff
			}
			if diff < tc.minimum {
				t.Fatalf("probability shift=%v, want at least %v", diff, tc.minimum)
			}
		})
	}
}

func TestCuisineFilterAndQueryMatches(t *testing.T) {
	ramenFan := Member{UserID: "u1", DisplayName: "小明", BudgetMax: 1600, Cuisines: []string{"ramen"}, MaxDistanceM: 3000, Transport: "walking"}
	noPref := Member{UserID: "u2", DisplayName: "無偏好", BudgetMax: 1600, MaxDistanceM: 3000, Transport: "walking"}
	taiwaneseFan := Member{UserID: "u-tw", DisplayName: "台菜", BudgetMax: 1600, Cuisines: []string{"taiwanese"}, MaxDistanceM: 3000, Transport: "walking"}
	veg := Member{UserID: "u4", DisplayName: "吃素", BudgetMax: 1600, Dietary: []string{"vegetarian"}, MaxDistanceM: 3000, Transport: "walking"}
	tagged := places.Restaurant{PlaceID: "p-tag", Name: "正牌拉麵", CuisineTags: []string{"japanese", "ramen"}, PriceLevel: 1, Hours: places.Daily([2]int{0, 1440})}
	matched := places.Restaurant{PlaceID: "p-qm", Name: "麵框框", QueryMatches: []string{"ramen"}, PriceLevel: 1, Hours: places.Daily([2]int{0, 1440})}
	other := places.Restaurant{PlaceID: "p-other", Name: "無關店", CuisineTags: []string{"korean"}, PriceLevel: 1, Hours: places.Daily([2]int{0, 1440})}
	noodle := places.Restaurant{PlaceID: "p-tw-qm", Name: "台式麵店", CuisineTags: []string{}, QueryMatches: []string{"taiwanese"}, PriceLevel: 1, Hours: places.Daily([2]int{0, 1440})}
	queryOnly := places.Restaurant{ID: "veg-query-only", Name: "素坊燒肉", CuisineTags: []string{"korean"}, QueryMatches: []string{"vegetarian"}, PriceLevel: 1, Lat: 25.0478, Lng: 121.5170, Hours: places.Daily([2]int{0, 1440})}
	canonical := places.Restaurant{ID: "veg-real", Name: "春天素食", CuisineTags: []string{"vegetarian_friendly", "taiwanese"}, PriceLevel: 1, Lat: 25.0478, Lng: 121.5170, Hours: places.Daily([2]int{0, 1440})}
	// 自訂菜系沒有 canonical tag，只能靠同 key 的查詢命中入池
	customFan := Member{UserID: "u-custom", DisplayName: "想吃泰式", BudgetMax: 1600, Cuisines: []string{"custom:泰式"}, MaxDistanceM: 3000, Transport: "walking"}
	thai := places.Restaurant{PlaceID: "p-thai", Name: "泰式小館", QueryMatches: []string{"custom:泰式"}, PriceLevel: 1, Hours: places.Daily([2]int{0, 1440})}
	for _, tc := range []struct {
		name                 string
		restaurants          []places.Restaurant
		member               Member
		filter               bool
		wantKept             int
		wantKind, wantReason string
	}{
		{"filter accepts tags and query matches", []places.Restaurant{tagged, matched, other}, ramenFan, true, 2, "cuisine", "不符成員菜系偏好"},
		{"empty preference disables filter", []places.Restaurant{other}, noPref, true, 1, "", ""},
		{"filter off keeps unrelated cuisine", []places.Restaurant{other}, ramenFan, false, 1, "", ""},
		{"Taiwanese query evidence does not change canonical tags", []places.Restaurant{noodle}, taiwaneseFan, true, 1, "", ""},
		{"strict dietary rejects query-only evidence", []places.Restaurant{queryOnly}, veg, false, 0, "dietary", ""},
		{"strict dietary accepts canonical evidence", []places.Restaurant{canonical}, veg, false, 1, "", ""},
		{"filter accepts custom cuisine query matches", []places.Restaurant{thai, other}, customFan, true, 1, "cuisine", "不符成員菜系偏好"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := Evaluate(EngineInput{Restaurants: tc.restaurants, Members: []Member{tc.member}, Now: lunchMonday, CuisineFilter: tc.filter})
			if len(res.Kept) != tc.wantKept {
				t.Fatalf("kept=%+v excluded=%+v, want %d kept", res.Kept, res.Excluded, tc.wantKept)
			}
			if tc.wantKind != "" {
				if len(res.Excluded) != 1 || !HasKind(res.Excluded[0].Kinds, tc.wantKind) || !strings.Contains(res.Excluded[0].Reason, tc.wantReason) {
					t.Fatalf("exclusions=%+v, want kind=%s reason containing %q", res.Excluded, tc.wantKind, tc.wantReason)
				}
			}
			for _, r := range res.Kept {
				if r.PlaceID == noodle.PlaceID && hasTag(r.CuisineTags, "taiwanese") {
					t.Fatal("room query evidence must not become canonical tag")
				}
			}
		})
	}
}

// 未知（nil）必須保留：Google 在台灣約一半沒給，把未知當「否」會讓無障礙模式刷掉一半候選。
func TestAccessibilityMode(t *testing.T) {
	m := Member{UserID: "u1", DisplayName: "小明", BudgetMax: 1600, MaxDistanceM: 3000, Transport: "walking"}
	open := places.Daily([2]int{0, 1440})
	rs := []places.Restaurant{
		{PlaceID: "p-yes", Name: "有坡道", Hours: open, WheelchairEntrance: new(true)},
		{PlaceID: "p-no", Name: "有台階", Hours: open, WheelchairEntrance: new(false)},
		{PlaceID: "p-unknown", Name: "沒資料", Hours: open},
	}
	for _, tc := range []struct {
		name     string
		filter   bool
		wantKept []string
	}{
		{"filter on excludes only explicit false", true, []string{"p-yes", "p-unknown"}},
		{"filter off keeps everything", false, []string{"p-yes", "p-no", "p-unknown"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := Evaluate(EngineInput{Restaurants: rs, Members: []Member{m}, Now: lunchMonday, AccessibilityMode: tc.filter})
			var kept []string
			for _, c := range res.Kept {
				kept = append(kept, c.Restaurant.PlaceID)
			}
			slices.Sort(kept)
			want := slices.Sorted(slices.Values(tc.wantKept))
			if !slices.Equal(kept, want) {
				t.Fatalf("kept=%v, want %v (excluded=%+v)", kept, want, res.Excluded)
			}
			if tc.filter && (len(res.Excluded) != 1 || res.Excluded[0].Restaurant.PlaceID != "p-no" ||
				!HasKind(res.Excluded[0].Kinds, "accessibility") || !strings.Contains(res.Excluded[0].Reason, "無障礙")) {
				t.Fatalf("excluded=%+v, want p-no with kind accessibility", res.Excluded)
			}
		})
	}
}

func TestMemberLikesQueryMatches(t *testing.T) {
	m := member(func(m *Member) { m.Cuisines = []string{"ramen"} })
	for _, tc := range []struct {
		name    string
		matches []string
		want    bool
	}{
		{"matching room query", []string{"ramen"}, true},
		{"unrelated room query", []string{"korean"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := MemberLikes(m, places.Restaurant{QueryMatches: tc.matches}); got != tc.want {
				t.Fatalf("memberLikes=%v, want %v", got, tc.want)
			}
		})
	}
}

// 評分偏好：基準是「有選的成員」的平均——沒選（0）的人不拉低基準。fixture 放在兩種算法翻面的切點：
// 4.0 與 0 若一起平均是 2.0，3.5 分的店會變成加權；只算有選的人是 4.0，3.5 分的店要降權
func TestRatingFactor(t *testing.T) {
	prefs := func(ps ...float64) []Member {
		ms := make([]Member, len(ps))
		for i, p := range ps {
			ms[i] = member(func(m *Member) { m.UserID = fmt.Sprintf("u%d", i); m.RatingPref = p })
		}
		return ms
	}
	cases := []struct {
		name       string
		rating     float64
		members    []Member
		wantFactor string
		wantMult   float64
		wantReason string
	}{
		{"高於期望加權", 4.5, prefs(4.0), "rating", 1.2, "Google 評分 4.5，高於成員期望 4.0"},
		{"低於期望降權", 3.5, prefs(4.0), "rating", 0.8, "Google 評分 3.5，低於成員期望 4.0"},
		{"等於期望中性但留紀錄", 4.0, prefs(3.5, 4.5), "rating", 1.0, "Google 評分 4.0，符合成員期望"},
		{"沒選的成員不拉低基準", 3.5, prefs(4.0, 0), "rating", 0.8, "Google 評分 3.5，低於成員期望 4.0"},
		// 平均 4.25 先捨入成顯示的 4.3 再比：不捨入就會說 4.3「高於」畫面上寫的 4.3
		{"平均捨入到一位小數再比", 4.3, prefs(4.0, 4.5), "rating", 1.0, "Google 評分 4.3，符合成員期望"},
		{"加權有上限", 5.0, prefs(3.0), "rating", weights.RatingMultMax, "Google 評分 5.0，高於成員期望 3.0"},
		{"降權有下限", 1.0, prefs(5.0), "rating", weights.RatingMultMin, "Google 評分 1.0，低於成員期望 5.0"},
		{"沒人選評分不作用", 4.5, prefs(0, 0), "", 1.0, ""},
		{"Google 沒給評分不臆測", 0, prefs(4.0), "", 1.0, ""},
	}
	for _, c := range cases {
		e := ratingFactor(rest(func(r *places.Restaurant) { r.Rating = c.rating }), EngineInput{Members: c.members})
		if e.Factor != c.wantFactor || math.Abs(e.Mult-c.wantMult) > 1e-9 || e.Reason != c.wantReason {
			t.Errorf("%s: got %+v, want {%s %v %s}", c.name, e, c.wantFactor, c.wantMult, c.wantReason)
		}
	}
}

// 接進 Evaluate：同條件的兩家店，評分高於期望的那家機率較高，trace 也帶著評分理由
func TestRatingFactorChangesOutcome(t *testing.T) {
	high := rest(func(r *places.Restaurant) { r.Rating = 4.6 })
	low := rest(func(r *places.Restaurant) { r.PlaceID = "p2"; r.Rating = 3.6 })
	in := EngineInput{Restaurants: []places.Restaurant{high, low}, Now: lunchMonday, CenterLat: 25.0478, CenterLng: 121.5170,
		Members: []Member{member(func(m *Member) { m.RatingPref = 4.1 })}}
	res := Evaluate(in)
	if len(res.Kept) != 2 || !(res.Kept[0].Probability > res.Kept[1].Probability) {
		t.Fatalf("kept = %+v", res.Kept)
	}
	last := res.Kept[1].Trace[len(res.Kept[1].Trace)-1]
	if last.Factor != "rating" || last.Reason != "Google 評分 3.6，低於成員期望 4.1" {
		t.Errorf("低分店 trace = %+v", last)
	}

	in.Members[0].RatingPref = 0 // 沒人選：兩家回到同機率
	res = Evaluate(in)
	if math.Abs(res.Kept[0].Probability-res.Kept[1].Probability) > 1e-12 {
		t.Errorf("沒人選評分時機率應相同：%v vs %v", res.Kept[0].Probability, res.Kept[1].Probability)
	}
}

func TestClosingFactorAcrossDays(t *testing.T) {
	split := places.OpeningHours{"fri": {{600, 1440}}, "sat": {{0, 720}}}
	for _, tc := range []struct {
		name  string
		hours places.OpeningHours
		now   time.Time
		want  float64
	}{
		{"午夜後仍營業", split, at(time.Friday, 23, 0), 1},
		{"隔天即將打烊", split, at(time.Saturday, 11, 30), weights.ClosingSoonMult},
		{"24/7", places.Daily([2]int{0, 1440}), at(time.Monday, 12, 0), 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := closingFactor(places.Restaurant{Hours: tc.hours}, EngineInput{Now: tc.now}); got.Mult != tc.want {
				t.Fatalf("closingFactor = %+v, want %v", got, tc.want)
			}
		})
	}
}
