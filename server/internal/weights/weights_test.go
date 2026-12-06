package weights

import "testing"

// 檢索支線要真的發得出去：fan-out 迴圈查不到查詢詞就 continue，會靜默失效。
func TestVegetarianHasSearchQuery(t *testing.T) {
	for key := range DietaryRequires {
		if _, ok := CuisineSearchQueries[key]; !ok {
			t.Errorf("嚴格禁忌 %q 沒有 Text Search 查詢詞——"+
				"定向檢索會對它靜默失效（SearchNearby fan-out 的 continue 分支）", key)
		}
	}
}
