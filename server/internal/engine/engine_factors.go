package engine

import (
	"fmt"
	"math"
	"time"

	"server/internal/places"
	"server/internal/weights"
)

type factorFn func(r places.Restaurant, in EngineInput) TraceEntry

var factors = []factorFn{
	prefFactor, distFactor, closingFactor, voteFactor,
	recencyFactor, exposureFactor, rainFactor, timeSlotFactor, ratingFactor,
}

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
// rainFactor、arrivalAt）都先經由這裡取得同一組圓心座標再算距離，之後不再對距離做額外捨入。
func snapCenter(lat, lng float64) (float64, float64) {
	const mPerDegLat = 111320.0 // WGS84 平均值；網格用途不需要更精確
	latGrid := weights.CenterGridM / mPerDegLat
	snappedLat := math.Round(lat/latGrid) * latGrid
	lngGrid := weights.CenterGridM / (mPerDegLat * math.Cos(snappedLat*math.Pi/180))
	return snappedLat, math.Round(lng/lngGrid) * lngGrid
}

func clampUnit(value, low, high float64) float64 {
	frac := (value - low) / (high - low)
	return min(1, max(0, frac))
}

// distFactor：從對齊後的圓心計算距離與通勤時間，計分與 reason 使用同一組數值。
func distFactor(r places.Restaurant, in EngineInput) TraceEntry {
	centerLat, centerLng := snapCenter(in.CenterLat, in.CenterLng)
	dist := places.Haversine(centerLat, centerLng, r.Lat, r.Lng)
	var sumMult, sumMin, worstMin float64
	worstTransport := in.Members[0].Transport
	for _, m := range in.Members {
		minutes := travelMinutes(m, dist)
		frac := clampUnit(minutes, weights.DistBestMin, weights.DistWorstMin)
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
		frac := clampUnit(travelMinutes(m, dist), weights.RainWalkFreeMin, weights.RainWalkWorstMin)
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
// 與 reason 顯示的值一致）當基準；店的評分高於基準加權、低於降權，夾在 RatingMultMin～RatingMultMax。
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
		if scale == 0 || allCandidatesNew(in) {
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
	frac := min(1.0, float64(c.Chosen)/(float64(weights.ChosenPenaltyAtCount)*float64(len(in.Members))))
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
