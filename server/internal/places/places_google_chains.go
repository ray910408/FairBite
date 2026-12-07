package places

import (
	"strings"
	"unicode"

	"server/internal/weights"
)

// chainKey：連鎖分店分組鍵（eng review 6 裁定；heuristic）。
// 規則：砍第一個 -／－／(／（ 之後；再者若首段為 ≥2 個 CJK 字元且後接空格，砍空格後
// （「麥當勞-台北民生餐廳」→「麥當勞」、「丸龜製麵 台北車站店」→「丸龜製麵」）。
// 英文名不做空格裁切（「Burger King」不可變「Burger」）。分不到組的連鎖保留原樣。
func chainKey(name string) string {
	if i := strings.IndexAny(name, "-－(（"); i >= 0 {
		cut := strings.TrimSpace(name[:i])
		// 防英文名誤併（Mo-Mo-Paradise ≠「Mo」）：裁切結果須含 CJK 才採用
		if strings.ContainsFunc(cut, func(r rune) bool { return unicode.Is(unicode.Han, r) }) {
			name = cut
		}
	}
	name = strings.TrimSpace(name)
	if i := strings.IndexByte(name, ' '); i >= 2 && isPureCJKAtLeastTwo(name[:i]) {
		return name[:i]
	}
	return name
}

func isPureCJKAtLeastTwo(head string) bool {
	cjk := 0
	for _, r := range head {
		if !unicode.Is(unicode.Han, r) {
			return false
		}
		cjk++
	}
	return cjk >= 2
}

func entranceExplicitlyUnavailable(r Restaurant) bool {
	return r.WheelchairEntrance != nil && !*r.WheelchairEntrance
}

func isBetterBranch(candidate, current Restaurant, lat, lng float64) bool {
	if current.Closed != candidate.Closed {
		return current.Closed && !candidate.Closed
	}
	currentNo, candidateNo := entranceExplicitlyUnavailable(current), entranceExplicitlyUnavailable(candidate)
	if currentNo != candidateNo {
		return currentNo && !candidateNo
	}
	return Haversine(lat, lng, candidate.Lat, candidate.Lng) < Haversine(lat, lng, current.Lat, current.Lng)
}

// dedupeChains：同 chainKey 只留一家分店；query_matches 取聯集。
// 無名店（chainKey == ""）跳過合併，避免不同無名店誤併為同一連鎖。
func dedupeChains(rs []Restaurant, lat, lng float64) ([]Restaurant, []string) {
	nearest := map[string]int{} // chainKey → out 內留存者 index
	out := rs[:0]
	var discardedClosed []string
	for _, r := range rs {
		key := chainKey(r.Name)
		if key == "" {
			out = append(out, r)
			continue
		}
		idx, seen := nearest[key]
		if !seen {
			nearest[key] = len(out)
			out = append(out, r)
			continue
		}
		keep := &out[idx]
		if isBetterBranch(r, *keep, lat, lng) {
			r.QueryMatches = append(r.QueryMatches, keep.QueryMatches...)
			if keep.Closed {
				discardedClosed = append(discardedClosed, keep.PlaceID)
			}
			*keep = r
		} else {
			keep.QueryMatches = append(keep.QueryMatches, r.QueryMatches...)
			if r.Closed {
				discardedClosed = append(discardedClosed, r.PlaceID)
			}
		}
	}
	for i := range out {
		out[i].QueryMatches = filterInheritedMatches(out[i], dedupeStrings(out[i].QueryMatches))
	}
	return out, discardedClosed
}

// filterInheritedMatches：連鎖合併後依留存分店重跑可用的衝突閘門。
// 會破壞性原地改寫 matches 的底層陣列；呼叫端不得再持有原 slice。
func filterInheritedMatches(restaurant Restaurant, matches []string) []string {
	out := matches[:0]
	for _, c := range matches {
		if (c == "dessert" && hasHotMealCuisine(restaurant.CuisineTags)) ||
			(weights.HotMealCuisines[c] && weights.DessertOnlyPrimaryTypes[restaurant.PrimaryType]) ||
			cuisineTypeConflict(c, restaurant.PrimaryType) {
			continue
		}
		out = append(out, c)
	}
	return out
}

// dedupeStrings 會破壞性原地改寫 ss 的底層陣列；呼叫端不得再持有原 slice。
func dedupeStrings(ss []string) []string {
	seen := map[string]bool{}
	out := ss[:0]
	for _, s := range ss {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}
