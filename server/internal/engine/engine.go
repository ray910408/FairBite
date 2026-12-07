package engine

import (
	"fmt"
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

type Weather struct {
	RainMM float64 // 目前降水量（mm）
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

func checkDietaryExclusion(r places.Restaurant, ms []Member) []string {
	var reasons []string
	for _, m := range ms {
		for _, d := range m.Dietary {
			if req, strict := weights.DietaryRequires[d]; strict && !hasTag(r.CuisineTags, req) {
				reasons = append(reasons, fmt.Sprintf("無 %s 認證標籤，%s（%s）無法用餐",
					req, m.DisplayName, weights.DietaryLabels[d]))
			}
		}
	}
	return reasons
}

func checkBudgetExclusion(r places.Restaurant, ms []Member) (string, bool) {
	// 最嚴的那位只在「有設定」的成員裡找：未設定（PriceLevelUnknown）不參與硬排除。
	maxPriceLevel, minName := weights.PriceLevelUnknown, ""
	for _, m := range ms {
		level := weights.BudgetMaxGooglePriceLevel(m.BudgetMax)
		if level != weights.PriceLevelUnknown && (maxPriceLevel == weights.PriceLevelUnknown || level < maxPriceLevel) {
			maxPriceLevel, minName = level, m.DisplayName
		}
	}
	if r.PriceLevel >= 0 && maxPriceLevel != weights.PriceLevelUnknown && r.PriceLevel > maxPriceLevel {
		return fmt.Sprintf("Google 價位層級「%s」高於 %s 的「%s」偏好",
			weights.GooglePriceLevelLabels[r.PriceLevel], minName, weights.GooglePriceLevelLabels[maxPriceLevel]), true
	}
	return "", false
}

func checkCuisineFilterExclusion(r places.Restaurant, ms []Member) bool {
	anyPref := false
	for _, m := range ms {
		if len(m.Cuisines) == 0 {
			continue
		}
		anyPref = true
		if MemberLikes(m, r) {
			return false
		}
	}
	return anyPref
}

// hardExclude 收集「全部」違反的硬性條件（不是只記第一個）：
// 統計才不受檢查順序污染，且理由帶成員名，UI 能建議「誰」放寬什麼（spec §8）
func hardExclude(r places.Restaurant, ms []Member, now time.Time, cuisineFilter, accessibilityMode bool) (kinds, reasons []string) {
	if dietaryReasons := checkDietaryExclusion(r, ms); len(dietaryReasons) > 0 {
		kinds = append(kinds, "dietary")
		reasons = append(reasons, dietaryReasons...)
	}
	if budgetReason, excluded := checkBudgetExclusion(r, ms); excluded {
		kinds = append(kinds, "budget")
		reasons = append(reasons, budgetReason)
	}
	// 比照未知價位先例：未知不排除，不能把缺少時段當成用餐時間未營業。
	if len(r.Hours) > 0 && !r.Hours.IsOpenAt(now) {
		kinds = append(kinds, "closed")
		reasons = append(reasons, "用餐時間未營業")
	}
	if cuisineFilter && checkCuisineFilterExclusion(r, ms) {
		kinds = append(kinds, "cuisine")
		reasons = append(reasons, "不符成員菜系偏好")
	}
	// 比照未知價位先例：Google 沒給（nil）的店保留，只排除明確標示 false 的。
	if accessibilityMode && r.WheelchairEntrance != nil && !*r.WheelchairEntrance {
		kinds = append(kinds, "accessibility")
		reasons = append(reasons, "Google 標示入口沒有無障礙通道")
	}
	return kinds, reasons
}

// CuisineUnion：本次搜尋要送出的定向檢索詞集合。除了成員勾選的菜系，還包含由嚴格飲食
// 禁忌（DietaryRequires）推導的檢索詞。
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
func StrictDietaryUnderFetched(reloaded, fetched []string) bool {
	for _, t := range StrictDietaryTerms(reloaded) {
		if !hasTag(fetched, t) {
			return true
		}
	}
	return false
}

// MemberLikes：成員任一 cuisine 命中餐廳 tags 或本房查詢命中（query match）。
func MemberLikes(m Member, r places.Restaurant) bool {
	for _, c := range m.Cuisines {
		if hasTag(r.CuisineTags, c) || hasTag(r.QueryMatches, c) {
			return true
		}
	}
	return false
}

func truncateUTF8Bytes(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	end := maxBytes - len("…")
	for !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end] + "…"
}

func classifyRestaurant(r places.Restaurant, in EngineInput) (Excluded, bool) {
	if in.BatchExcluded[rkey(r)] {
		return Excluded{Restaurant: r, Kinds: []string{"batch"}, Reason: "本批已排除"}, true
	}
	localArrival := restaurantLocalTime(r, arrivalAt(r, in))
	if in.ShortlistExcluded[rkey(r)] {
		// 同時命中的硬性條件照列在後，UI 才不會吃掉原本理由；shortlist 固定排第一（落選旗標靠它持久化）
		kinds, reasons := hardExclude(r, in.Members, localArrival, in.CuisineFilter, in.AccessibilityMode)
		return Excluded{r, append([]string{"shortlist"}, kinds...),
			strings.Join(append([]string{"初選無人圈選"}, reasons...), "；")}, true
	}
	if kinds, reasons := hardExclude(r, in.Members, localArrival, in.CuisineFilter, in.AccessibilityMode); len(kinds) > 0 {
		return Excluded{r, kinds, strings.Join(reasons, "；")}, true
	}
	if v := in.Votes[rkey(r)]; len(v.Vetoers) > 0 {
		return Excluded{r, []string{"veto"},
			fmt.Sprintf("遭 %s 否決（可收回）", strings.Join(v.Vetoers, "、"))}, true
	}
	return Excluded{}, false
}

func Evaluate(in EngineInput) EngineResult {
	var res EngineResult
	survivors := make([]places.Restaurant, 0, len(in.Restaurants))
	for _, r := range in.Restaurants {
		if ex, excluded := classifyRestaurant(r, in); excluded {
			ex.Reason = truncateUTF8Bytes(ex.Reason, 2048)
			res.Excluded = append(res.Excluded, ex)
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
