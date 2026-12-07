package engine

import (
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"server/internal/places"
	"server/internal/weights"
)

type Member struct {
	UserID       string
	DisplayName  string
	BudgetMax    int
	Cuisines     []string
	Dietary      []string
	MaxDistanceM int
	Transport    string
	RatingPref   float64 // 期望的 Google 評分 0.0–5.0；0 = 不在意（見 ratingFactor）
	Ready        bool
}

func AllGuestsReady(members []Member, hostID string) bool {
	for _, member := range members {
		if member.UserID != hostID && !member.Ready {
			return false
		}
	}
	return true
}

type VoteInfo struct {
	Ups     int
	Vetoers []string
}

type RecencyCount struct {
	Fresh  int
	Fading int
}

type ExposureCount struct {
	Recommended int // 房內成員 recommended_count 總和
	Chosen      int // 房內成員 chosen_count 總和
}

type TraceEntry struct {
	Factor string  `json:"factor"`
	Mult   float64 `json:"mult"`
	Reason string  `json:"reason"`
}

type Candidate struct {
	places.Restaurant
	Score       float64
	Probability float64
	Trace       []TraceEntry
}

type Excluded struct {
	places.Restaurant
	Kinds  []string // 全部命中的排除類別（dietary/budget/closed/veto），供統計不受檢查順序污染
	Reason string   // 全部原因以「；」串接，含成員歸因
}

func HasKind(ks []string, want string) bool {
	return slices.Contains(ks, want)
}

type EngineInput struct {
	Restaurants          []places.Restaurant
	Members              []Member
	Now                  time.Time
	DepartNow            bool // 馬上出發：Now 是出發時刻，營業／快打烊改看 arrivalAt；false = Now 已是抵達時刻
	CenterLat, CenterLng float64
	Weather              *Weather                 // nil = 無資料（provider 失敗或未接），中性
	Votes                map[string]VoteInfo      // key = rkey(r)；nil = 無投票資料（P1 相容）
	Recency              map[string]RecencyCount  // key = rkey(r)；nil = 無紀錄
	Exposure             map[string]ExposureCount // key = rkey(r)；nil = 無統計
	ExposureCounted      map[string]bool          // search 時 kept（收到本房曝光 +1）的候選；nil/false = 不扣
	Satisfaction         map[string]float64       // key = UserID；無樣本的成員不在 map；nil = 無資料
	Exploration          string                   // familiar/balanced/explore；"" 視為 balanced
	CuisineFilter        bool                     // 房主菜系過濾開關（Round 3 spec §6）：開啟時菜系成為房間層硬性條件
	AccessibilityMode    bool                     // 房主無障礙模式開關：開啟時排除 Google 明確標示入口不無障礙的店
	BatchExcluded        map[string]bool          // 本批重轉排除；重算與退房不得讓它復活
	ShortlistExcluded    map[string]bool          // 初選落選（ADR-0010）；同上，開始投票時定案
}

type EngineResult struct {
	Kept     []Candidate
	Excluded []Excluded
}

func hasTag(tags []string, want string) bool {
	return slices.Contains(tags, want)
}

// rkey：真實流程一律有 DB uuid；引擎測試無 DB 用 PlaceID
func rkey(r places.Restaurant) string {
	if r.ID != "" {
		return r.ID
	}
	return r.PlaceID
}

// hardExclude 收集「全部」違反的硬性條件（不是只記第一個）：
// 統計才不受檢查順序污染，且理由帶成員名，UI 能建議「誰」放寬什麼（spec §8）
func hardExclude(r places.Restaurant, ms []Member, now time.Time, cuisineFilter, accessibilityMode bool) (kinds, reasons []string) {
	seenKind := map[string]bool{}
	addKind := func(k string) {
		if !seenKind[k] {
			seenKind[k] = true
			kinds = append(kinds, k)
		}
	}
	for _, m := range ms {
		for _, d := range m.Dietary {
			if req, strict := weights.DietaryRequires[d]; strict {
				if !hasTag(r.CuisineTags, req) {
					addKind("dietary")
					reasons = append(reasons, fmt.Sprintf("無 %s 認證標籤，%s（%s）無法用餐",
						req, m.DisplayName, weights.DietaryLabels[d]))
				}
				continue
			}
			// 不在 DietaryRequires 的舊值沒有正向 Places 證據；相容期安全忽略。
		}
	}
	// 最嚴的那位只在「有設定」的成員裡找：未設定（PriceLevelUnknown）的數值最小，
	// 若一起比，一位未設定就會關掉全房其他人的預算條件。
	maxPriceLevel, minName := weights.PriceLevelUnknown, ""
	for _, m := range ms {
		level := weights.BudgetMaxGooglePriceLevel(m.BudgetMax)
		if level != weights.PriceLevelUnknown && (maxPriceLevel == weights.PriceLevelUnknown || level < maxPriceLevel) {
			maxPriceLevel, minName = level, m.DisplayName
		}
	}
	// 全員未設定時 maxPriceLevel 仍為 PriceLevelUnknown，依常數契約不參與硬排除；
	// 少了這道守衛，-1 會排掉所有已知價位（含免費的 0）。
	if r.PriceLevel >= 0 && maxPriceLevel != weights.PriceLevelUnknown && r.PriceLevel > maxPriceLevel {
		addKind("budget")
		reasons = append(reasons, fmt.Sprintf("Google 價位層級「%s」高於 %s 的「%s」偏好",
			weights.GooglePriceLevelLabels[r.PriceLevel], minName, weights.GooglePriceLevelLabels[maxPriceLevel]))
	}
	// 比照未知價位先例：未知不排除，不能把缺少時段當成用餐時間未營業。
	if len(r.Hours) > 0 && !r.Hours.IsOpenAt(now) {
		addKind("closed")
		reasons = append(reasons, "用餐時間未營業")
	}
	// Round 3（spec §6／CONTEXT.md 菜系過濾）：房主開啟時，全員偏好聯集成為入池門檻。
	// 全員皆無偏好＝聯集空＝不作用；命中定義沿用 MemberLikes（tags ∪ query_matches）。
	if cuisineFilter {
		anyPref, matched := false, false
		for _, m := range ms {
			if len(m.Cuisines) > 0 {
				anyPref = true
				if MemberLikes(m, r) {
					matched = true
					break
				}
			}
		}
		if anyPref && !matched {
			addKind("cuisine")
			reasons = append(reasons, "不符成員菜系偏好")
		}
	}
	// 比照未知價位先例：Google 沒給（nil）的店保留，只排除明確標示 false 的。
	if accessibilityMode && r.WheelchairEntrance != nil && !*r.WheelchairEntrance {
		addKind("accessibility")
		reasons = append(reasons, "Google 標示入口沒有無障礙通道")
	}
	return kinds, reasons
}

type factorFn func(r places.Restaurant, in EngineInput) TraceEntry

// SatisfactionEMA：樣本由舊到新折入；第一筆為初始值。
// samples 非空（呼叫端保證；空輸入是程式錯誤，panic-fast 優於回傳假中性值，eng review D13）
func SatisfactionEMA(samples []float64) float64 {
	ema := samples[0]
	for _, s := range samples[1:] {
		ema = weights.EMAAlpha*s + (1-weights.EMAAlpha)*ema
	}
	return ema
}

// lowestSatisfactionMember：至少兩位成員有 EMA 且差距達 FairnessMinGap 才校正；
// 冷啟動（無資料）或大家一樣滿意時不動（比照 D14 的誠實原則）。
// 迭代 in.Members（SQL 已按 user_id 排序）而非 map，平手時結果決定性。
func lowestSatisfactionMember(in EngineInput) string {
	if len(in.Satisfaction) < 2 {
		return ""
	}
	var lowID string
	low, high := 2.0, -1.0
	for _, m := range in.Members {
		s, ok := in.Satisfaction[m.UserID]
		if !ok {
			continue
		}
		if s > high {
			high = s
		}
		if len(m.Cuisines) == 0 {
			// 無偏好可加重：不參與選拔（D22/OV#8——選了也是 no-op 還宣告假校正），
			// 但其滿足度仍計入比較域 high（PR #5 Codex P2，2026-08-11 裁定：
			// 混合房的真實不平等必須能觸發校正，否則 2 人房 gap 恆 0）
			continue
		}
		if s < low {
			low, lowID = s, m.UserID
		}
	}
	if lowID == "" || high-low < weights.FairnessMinGap {
		return ""
	}
	return lowID
}

// CuisineUnion：本次搜尋要送出的定向檢索詞集合。除了成員勾選的菜系，還包含由嚴格飲食
// 禁忌（DietaryRequires）推導的檢索詞——素食店在 nearby 的 20 筆熱門裡抽不到
// （2026-08-16 實測台北車站 1.5km 為 0 家），沒有專屬支線就永遠進不了池。
// 回傳值同時是 freeze.go under-fetch 不變式的比對基準（freeze.go:46）與
// memberCuisinesDrifted 的 409 判準（search.go）——三個呼叫端必須共用這一個函式。
func CuisineUnion(ms []Member) []string {
	seen := map[string]bool{}
	var out []string
	add := func(c string) {
		if !seen[c] {
			seen[c] = true
			out = append(out, c)
		}
	}
	for _, m := range ms {
		for _, c := range m.Cuisines {
			add(c)
		}
		for _, d := range m.Dietary {
			if _, strict := weights.DietaryRequires[d]; strict {
				add(d)
			}
		}
	}
	sort.Strings(out)
	return out
}

// StrictDietaryTerms：從檢索詞集合濾出嚴格禁忌（DietaryRequires）的 key。
// 存在的理由是 freeze 與 drift 判斷的閘門不對等：菜系只有在 cuisine_filter 開啟時
// 才是入池門檻（freeze.go 的註解寫下了這個理由），但 DietaryRequires 在 engine.go
// hardExclude 裡是無條件硬性條件。少跑一支素食檢索＝該成員零候選，與過濾開關無關。
// 輸入須為 CuisineUnion 的輸出（已排序去重），輸出因此也是排序的，可直接 slices.Equal。
func StrictDietaryTerms(terms []string) []string {
	var out []string
	for _, t := range terms {
		if _, strict := weights.DietaryRequires[t]; strict {
			out = append(out, t)
		}
	}
	return out
}

// StrictDietaryUnderFetched：reload 後才要求、而本次 fetch envelope 沒涵蓋的嚴格禁忌詞。
// 單向是刻意的（PR #18 codex review）：取消一個嚴格禁忌只讓 envelope 變成安全的超集
// ——多跑了一支定向檢索而已，沒有任何成員的硬性條件漏檢索。這種情況回 409 換不到正確性，
// 只是把一次已付費的搜尋丟掉再叫 host 重來。反向（新增）才是真的 under-fetch。
func StrictDietaryUnderFetched(reloaded, fetched []string) bool {
	for _, t := range StrictDietaryTerms(reloaded) {
		if !hasTag(fetched, t) {
			return true
		}
	}
	return false
}

// MemberLikes：成員任一 cuisine 命中餐廳 tags 或本房查詢命中（query match）。偏好因素與
// 滿足度樣本（prefHit）共用的唯一命中定義——兩者語意必須同步，改這裡即兩處同時生效
// （eng review D11；Round 3 起含 query_matches，spec §5.4／ADR-0006）。
func MemberLikes(m Member, r places.Restaurant) bool {
	for _, c := range m.Cuisines {
		if hasTag(r.CuisineTags, c) || hasTag(r.QueryMatches, c) {
			return true
		}
	}
	return false
}

func prefFactor(r places.Restaurant, in EngineInput) TraceEntry {
	lowest := lowestSatisfactionMember(in)
	var wsum, hitsum float64
	hits := 0
	for _, m := range in.Members {
		w := 1.0
		if m.UserID == lowest {
			w = weights.FairnessBoostWeight
		}
		wsum += w
		if MemberLikes(m, r) {
			hitsum += w
			hits++
		}
	}
	ratio := hitsum / wsum
	mult := weights.PrefMultMin + (weights.PrefMultMax-weights.PrefMultMin)*ratio
	reason := fmt.Sprintf("%d/%d 位成員偏好命中", hits, len(in.Members))
	if lowest != "" {
		reason += "（已套用成員公平校正）"
	}
	return TraceEntry{"preference", mult, reason}
}

// travelMinutes：單一成員到某距離的通勤分鐘數（overhead + 距離/速度）。
// distFactor 與 rainFactor 共用——兩個因素對「通勤時間」的定義不許分岔（OV#23）。
func travelMinutes(m Member, distM float64) float64 {
	return weights.TransportOverheadMin[m.Transport] + distM/weights.TransportMetersPerMin[m.Transport]
}

// snapCenter：把圓心座標對齊到固定網格點。所有依賴圓心的計分因素（distFactor、
// rainFactor、arrivalAt）都先經由這裡取得同一組圓心座標再算距離，之後不再對距離做額外捨入
// （詳見 weights.go 的 CenterGridM）。經度格寬以對齊後的緯度計算。
func snapCenter(lat, lng float64) (float64, float64) {
	const mPerDegLat = 111320.0 // WGS84 平均值；網格用途不需要更精確
	latGrid := weights.CenterGridM / mPerDegLat
	snappedLat := math.Round(lat/latGrid) * latGrid
	lngGrid := weights.CenterGridM / (mPerDegLat * math.Cos(snappedLat*math.Pi/180))
	return snappedLat, math.Round(lng/lngGrid) * lngGrid
}

// distFactor：從對齊後的圓心計算距離與通勤時間，計分與 reason 使用同一組數值。
func distFactor(r places.Restaurant, in EngineInput) TraceEntry {
	centerLat, centerLng := snapCenter(in.CenterLat, in.CenterLng)
	dist := places.Haversine(centerLat, centerLng, r.Lat, r.Lng)
	var sumMult, sumMin, worstMin float64
	worstTransport := in.Members[0].Transport
	for _, m := range in.Members {
		minutes := travelMinutes(m, dist)
		frac := (minutes - weights.DistBestMin) / (weights.DistWorstMin - weights.DistBestMin)
		if frac < 0 {
			frac = 0
		}
		if frac > 1 {
			frac = 1
		}
		sumMult += weights.DistMultBest + (weights.DistMultWorst-weights.DistMultBest)*frac
		sumMin += minutes
		if minutes > worstMin {
			worstMin, worstTransport = minutes, m.Transport
		}
	}
	n := float64(len(in.Members))
	return TraceEntry{"distance", sumMult / n,
		fmt.Sprintf("平均交通約 %.0f 分鐘（最慢 %.0f 分鐘，%s）",
			sumMin/n, worstMin, weights.TransportLabels[worstTransport])}
}

// rainFactor：雨天步行懲罰與 distFactor 共用同一組對齊後的圓心（見 snapCenter）。
func rainFactor(r places.Restaurant, in EngineInput) TraceEntry {
	if in.Weather == nil || in.Weather.RainMM < weights.RainThresholdMM {
		return TraceEntry{Mult: 1.0}
	}
	centerLat, centerLng := snapCenter(in.CenterLat, in.CenterLng)
	dist := places.Haversine(centerLat, centerLng, r.Lat, r.Lng)
	var sum float64
	walkers := 0
	for _, m := range in.Members {
		if m.Transport != "walking" {
			sum += 1.0
			continue
		}
		walkers++
		minutes := travelMinutes(m, dist)
		frac := (minutes - weights.RainWalkFreeMin) / (weights.RainWalkWorstMin - weights.RainWalkFreeMin)
		if frac < 0 {
			frac = 0
		}
		if frac > 1 {
			frac = 1
		}
		sum += 1 - (1-weights.RainWalkPenaltyMult)*frac
	}
	if walkers == 0 {
		return TraceEntry{Mult: 1.0}
	}
	mult := sum / float64(len(in.Members))
	if mult > 0.999 {
		return TraceEntry{"weather", 1.0, "雨天，但步行距離近"}
	}
	return TraceEntry{"weather", mult, fmt.Sprintf("雨天，%d 位步行成員路程較遠", walkers)}
}

func timeSlotOf(t time.Time) string {
	for slot, hr := range weights.TimeSlotHours { // slot 區間不重疊，map 迭代順序無關
		if h := t.Hour(); h >= hr[0] && h < hr[1] {
			return slot
		}
	}
	return ""
}

func timeSlotFactor(r places.Restaurant, in EngineInput) TraceEntry {
	slot := timeSlotOf(in.Now)
	if slot == "" {
		return TraceEntry{Mult: 1.0}
	}
	for _, tag := range weights.TimeSlotBoosts[slot] {
		if hasTag(r.CuisineTags, tag) {
			return TraceEntry{"timeslot", weights.TimeSlotBoostMult, weights.TimeSlotLabels[slot] + "加成"}
		}
	}
	return TraceEntry{Mult: 1.0}
}

// arrivalAt：營業與快打烊的判定時刻。有用餐時間時 Now 就是抵達時刻；馬上出發則加上最慢成員的
// 交通時間（全員到齊才開吃），距離計算與 distFactor 共用 snapCenter。
func arrivalAt(r places.Restaurant, in EngineInput) time.Time {
	if !in.DepartNow {
		return in.Now
	}
	centerLat, centerLng := snapCenter(in.CenterLat, in.CenterLng)
	dist := places.Haversine(centerLat, centerLng, r.Lat, r.Lng)
	var worst float64
	for _, m := range in.Members {
		worst = max(worst, travelMinutes(m, dist))
	}
	return in.Now.Add(time.Duration(worst * float64(time.Minute)))
}

func closingFactor(r places.Restaurant, in EngineInput) TraceEntry {
	// 比照未知價位先例：未知不排除，也不臆測即將打烊。
	if len(r.Hours) == 0 {
		return TraceEntry{Mult: 1.0}
	}
	at := arrivalAt(r, in)
	left := r.Hours.MinutesUntilClose(at)
	if left >= 0 && left < weights.ClosingSoonMinutes {
		closeAt := at.Add(time.Duration(left) * time.Minute)
		return TraceEntry{"closing_soon", weights.ClosingSoonMult,
			fmt.Sprintf("%s 打烊", closeAt.Format("15:04"))}
	}
	return TraceEntry{"closing_soon", 1.0, "營業時間充裕"}
}

func voteFactor(r places.Restaurant, in EngineInput) TraceEntry {
	ups := in.Votes[rkey(r)].Ups
	if ups == 0 {
		return TraceEntry{"votes", 1.0, "尚無贊成票"}
	}
	return TraceEntry{"votes", 1 + weights.VoteBoostPerUp*float64(ups),
		fmt.Sprintf("%d 張贊成票", ups)}
}

// ratingFactor：成員各自選期望的 Google 評分（0 = 不在意），取有選者的平均（捨入到一位小數，
// 與 reason 顯示的值一致）當基準；店的評分高於基準加權、低於降權，每差一顆星 RatingMultPerStar，
// 夾在 RatingMultMin～RatingMultMax。沒人選、或 Google 沒給評分的店都中性且不出 chip（未知不臆測）。
func ratingFactor(r places.Restaurant, in EngineInput) TraceEntry {
	var sum float64
	n := 0
	for _, m := range in.Members {
		if m.RatingPref > 0 {
			sum += m.RatingPref
			n++
		}
	}
	if n == 0 || r.Rating <= 0 {
		return TraceEntry{Mult: 1.0}
	}
	want := math.Round(sum/float64(n)*10) / 10
	mult := math.Min(weights.RatingMultMax, math.Max(weights.RatingMultMin, 1+weights.RatingMultPerStar*(r.Rating-want)))
	switch {
	case r.Rating > want:
		return TraceEntry{"rating", mult, fmt.Sprintf("Google 評分 %.1f，高於成員期望 %.1f", r.Rating, want)}
	case r.Rating < want:
		return TraceEntry{"rating", mult, fmt.Sprintf("Google 評分 %.1f，低於成員期望 %.1f", r.Rating, want)}
	}
	return TraceEntry{"rating", 1.0, fmt.Sprintf("Google 評分 %.1f，符合成員期望", r.Rating)}
}

func gearScale(scales map[string]float64, exploration string) float64 {
	if s, ok := scales[exploration]; ok {
		return s
	}
	return scales["balanced"]
}

// effectiveRecommended：扣掉該候選在本房 search 收到的自房 +1（每位成員一次）後推薦次數（clamp 0）。
// state machine 保證每房只 search 一次，0006 又在 search 後凍結成員；故本房 +1 精確為 len(Members)。
func effectiveRecommended(r places.Restaurant, c ExposureCount, in EngineInput) int {
	n := c.Recommended
	if in.ExposureCounted[rkey(r)] {
		n -= len(in.Members)
	}
	if n < 0 {
		n = 0
	}
	return n
}

// allCandidatesNew：全場存活候選皆未被推薦過（區域首搜的常態）。
// ponytail: O(n²)（每家候選掃一次全場），n ≤ 數十，夠用
func allCandidatesNew(in EngineInput) bool {
	for _, r := range in.Restaurants {
		if effectiveRecommended(r, in.Exposure[rkey(r)], in) != 0 {
			return false
		}
	}
	return true
}

func exposureFactor(r places.Restaurant, in EngineInput) TraceEntry {
	c := in.Exposure[rkey(r)]
	if effectiveRecommended(r, c, in) == 0 {
		scale := gearScale(weights.NewStoreBonusScale, in.Exploration)
		if scale == 0 {
			return TraceEntry{Mult: 1.0} // 熟悉檔：新店加成關閉，不出 chip
		}
		// 全場皆新（區域首搜常態）：一致加成會在正規化後抵銷 → 中性且不出 chip，
		// 不產生虛構 trace（eng review D21/OV#7）。只有「舊場景中新出現的店」有相對加成。
		if allCandidatesNew(in) {
			return TraceEntry{Mult: 1.0}
		}
		return TraceEntry{"exposure", 1 + (weights.NewStoreBonusMult-1)*scale, "新出現的店家"}
	}
	if c.Chosen == 0 {
		return TraceEntry{"exposure", 1.0, "推薦過但尚未中選"}
	}
	penaltyScale := gearScale(weights.ChosenPenaltyScale, in.Exploration)
	if penaltyScale == 0 {
		return TraceEntry{Mult: 1.0} // 熟悉檔：熟店降權關閉（eng review D8），不出誤導性 chip
	}
	// 人均中選次數（D21/OV#5）：Chosen 是跨成員總和，不除人數會隨房間人數暴衝
	frac := float64(c.Chosen) / (float64(weights.ChosenPenaltyAtCount) * float64(len(in.Members)))
	if frac > 1 {
		frac = 1
	}
	frac = math.Round(frac*2) / 2 // coarse group statistic, never publish exact counts
	mult := 1 - (1-weights.ChosenPenaltyMult)*frac*penaltyScale
	return TraceEntry{"exposure", mult, "依群體曝光概況調整"}
}

func recencyFactor(r places.Restaurant, in EngineInput) TraceEntry {
	c := in.Recency[rkey(r)]
	eff := (float64(c.Fresh) + weights.RecencyFadingWeight*float64(c.Fading)) / float64(len(in.Members))
	eff = math.Round(eff*2) / 2
	scale := gearScale(weights.RecencyPenaltyScale, in.Exploration)
	mult := 1 - (1-weights.RecencyFloorMult)*eff*scale
	return TraceEntry{"recency", mult, "依群體近期用餐概況調整"}
}

var factors = []factorFn{prefFactor, distFactor, closingFactor, voteFactor, recencyFactor, exposureFactor, rainFactor, timeSlotFactor, ratingFactor}

func Evaluate(in EngineInput) EngineResult {
	var res EngineResult
	survivors := make([]places.Restaurant, 0, len(in.Restaurants))
	for _, r := range in.Restaurants {
		if in.BatchExcluded[rkey(r)] {
			res.Excluded = append(res.Excluded, Excluded{Restaurant: r,
				Kinds: []string{"batch"}, Reason: "本批已排除"})
			continue
		}
		if in.ShortlistExcluded[rkey(r)] {
			// 同時命中的硬性條件照列在後，UI 才不會吃掉原本理由；shortlist 固定排第一（落選旗標靠它持久化）
			kinds, reasons := hardExclude(r, in.Members, restaurantLocalTime(r, arrivalAt(r, in)), in.CuisineFilter, in.AccessibilityMode)
			res.Excluded = append(res.Excluded, Excluded{r, append([]string{"shortlist"}, kinds...),
				strings.Join(append([]string{"初選無人圈選"}, reasons...), "；")})
			continue
		}
		if kinds, reasons := hardExclude(r, in.Members, restaurantLocalTime(r, arrivalAt(r, in)), in.CuisineFilter, in.AccessibilityMode); len(kinds) > 0 {
			res.Excluded = append(res.Excluded, Excluded{r, kinds, strings.Join(reasons, "；")})
			continue
		}
		if v := in.Votes[rkey(r)]; len(v.Vetoers) > 0 {
			res.Excluded = append(res.Excluded, Excluded{r, []string{"veto"},
				fmt.Sprintf("遭 %s 否決（可收回）", strings.Join(v.Vetoers, "、"))})
			continue
		}
		survivors = append(survivors, r)
	}
	in.Restaurants = survivors
	for _, r := range survivors {
		c := Candidate{Restaurant: r, Score: 1.0}
		rin := in // 時間因素一律看餐廳當地時鐘；只換 Now，其餘共用
		rin.Now = restaurantLocalTime(r, in.Now)
		for _, f := range factors {
			e := f(r, rin)
			if e.Factor == "" { // 未知資料可保持 neutral，且不產生虛構 trace。
				continue
			}
			// 計分與 trace 共用同一個 e，確保呈現出來的倍率與最終機率一致。
			c.Score *= e.Mult
			c.Trace = append(c.Trace, e)
		}
		res.Kept = append(res.Kept, c)
	}
	normalize(res.Kept)
	for i := range res.Excluded {
		reason := res.Excluded[i].Reason
		if len(reason) > 2048 {
			end := 2048 - len("…")
			for !utf8.RuneStart(reason[end]) {
				end--
			}
			res.Excluded[i].Reason = reason[:end] + "…"
		}
	}
	return res
}

func normalize(kept []Candidate) {
	var sum float64
	for i := range kept {
		sum += kept[i].Score
	}
	for i := range kept {
		kept[i].Probability = kept[i].Score / sum
	}
}

type Weather struct {
	RainMM float64 // 目前降水量（mm）
}
