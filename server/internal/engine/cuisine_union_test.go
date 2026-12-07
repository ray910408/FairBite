package engine

import (
	"reflect"
	"testing"
)

func TestCuisineUnion(t *testing.T) {
	for _, tc := range []struct {
		name    string
		members []Member
		want    []string
	}{
		{"排序去重", []Member{{Cuisines: []string{"ramen", "hotpot"}}, {Cuisines: []string{"indian", "ramen"}}}, []string{"hotpot", "indian", "ramen"}},
		{"嚴格禁忌加入檢索詞", []Member{{UserID: "u1", Cuisines: []string{"japanese"}, Dietary: []string{"vegetarian"}}, {UserID: "u2", Cuisines: []string{"hotpot"}}}, []string{"hotpot", "japanese", "vegetarian"}},
		{"忽略不支援的舊禁忌", []Member{{UserID: "u1", Cuisines: []string{"ramen"}, Dietary: []string{"no_beef", "no_pork"}}}, []string{"ramen"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := CuisineUnion(tc.members); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("cuisineUnion = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestStrictDietaryTerms(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   []string
		want []string
	}{
		{"空輸入", nil, nil},
		{"無嚴格禁忌", []string{"hotpot", "japanese"}, nil},
		{"忽略舊 unsupported 值", []string{"no_beef", "no_pork"}, nil},
		{"混合舊值只保留 vegetarian", []string{"no_beef", "no_pork", "vegetarian"}, []string{"vegetarian"}},
		{"只有嚴格禁忌", []string{"vegetarian"}, []string{"vegetarian"}},
		{"混合輸入維持排序", []string{"hotpot", "japanese", "vegetarian"}, []string{"vegetarian"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := StrictDietaryTerms(tc.in)
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("strictDietaryTerms(%v) = %v, want %v", tc.in, got, tc.want)
			}
		})
	}
}

// 漂移閘門的方向性：只有「reload 後才要求、fetch 沒涵蓋」算 under-fetch。
// 取消嚴格禁忌回 409 會白丟一次已付費的搜尋（PR #18 codex review）。
func TestStrictDietaryUnderFetched(t *testing.T) {
	for _, tc := range []struct {
		name              string
		reloaded, fetched []string
		want              bool
	}{
		{"完全相同", []string{"ramen", "vegetarian"}, []string{"ramen", "vegetarian"}, false},
		{"新增嚴格禁忌＝under-fetch", []string{"ramen", "vegetarian"}, []string{"ramen"}, true},
		{"取消嚴格禁忌＝安全的超集", []string{"ramen"}, []string{"ramen", "vegetarian"}, false},
		{"只有菜系變動不算", []string{"korean"}, []string{"ramen"}, false},
		{"從零到有", []string{"vegetarian"}, nil, true},
		{"從有到零", nil, []string{"vegetarian"}, false},
		{"新增舊值不算 under-fetch", []string{"no_beef", "no_pork"}, nil, false},
		{"舊值混素食仍依素食判定", []string{"no_beef", "vegetarian"}, nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := StrictDietaryUnderFetched(tc.reloaded, tc.fetched); got != tc.want {
				t.Errorf("strictDietaryUnderFetched(%v, %v) = %v, want %v",
					tc.reloaded, tc.fetched, got, tc.want)
			}
		})
	}
}
