package places

import (
	"strings"

	"server/internal/weights"
)

// Google type → 本專案 cuisine tags（詞彙見 CONTEXT.md）。
// 未列入者不產 tag，而沒有 tag 不是無害的：cuisine_filter 開啟時會被 engine.go 的
// kind "cuisine" 硬排除，素食成員面前會被 kind "dietary" 硬排除。所以「不對映」必須是
// 寫下理由的決定（googleTypesDeliberatelyUnmapped），不能是漏網。
// hamburger_restaurant 維持 western，不一律推定為速食；麥當勞另有 fast_food_restaurant，會同時取得兩個 tag。
var googleTypeTags = map[string][]string{
	"japanese_restaurant":   {"japanese"},
	"ramen_restaurant":      {"japanese", "ramen"},
	"sushi_restaurant":      {"japanese"}, // 不產 sushi：無消費端，見 tags_test.go 的 knownTagVocabulary
	"korean_restaurant":     {"korean"},
	"cantonese_restaurant":  {"cantonese"},
	"dim_sum_restaurant":    {"cantonese"},
	"hot_pot_restaurant":    {"hotpot"},
	"indian_restaurant":     {"indian"}, // 不產 curry：無消費端，見 tags_test.go 的 knownTagVocabulary
	"seafood_restaurant":    {"seafood"},
	"steak_house":           {"western"},
	"american_restaurant":   {"western"},
	"italian_restaurant":    {"western"},
	"french_restaurant":     {"western"},
	"hamburger_restaurant":  {"western"},
	"fast_food_restaurant":  {"fast_food"},
	"pizza_restaurant":      {"western"},
	"dessert_restaurant":    {"dessert"},
	"ice_cream_shop":        {"dessert"},
	"dessert_shop":          {"dessert"},
	"sandwich_shop":         {"light_meal"},
	"salad_shop":            {"light_meal"},
	"deli":                  {"light_meal"},
	"cafe":                  {"light_meal"},
	"coffee_shop":           {"light_meal"},
	"breakfast_restaurant":  {"breakfast"},
	"brunch_restaurant":     {"breakfast"},
	"vegetarian_restaurant": {"vegetarian_friendly"},
	"vegan_restaurant":      {"vegetarian_friendly"},

	// 2026-08-16 普查補齊：以下 type 的菜系歸屬單一明確，不需要 query match 補救。
	"taiwanese_restaurant":        {"taiwanese"},
	"western_restaurant":          {"western"},
	"european_restaurant":         {"western"},
	"japanese_izakaya_restaurant": {"japanese"},
	"yakiniku_restaurant":         {"japanese"},
	"japanese_curry_restaurant":   {"japanese"}, // 同 indian_restaurant：curry 無消費端，由 knownTagVocabulary 把關
}

// googleTypesDeliberatelyUnmapped：觀測到但刻意不產 canonical tag 的 Google type。
// 兩類理由：(1) 該 type 涵蓋多個互斥菜系，產窄義 tag 就是猜——交由 ADR-0006 的房間層
// query match 承接；(2) CUISINE_OPTIONS 沒有對應選項，要新增屬產品決策不是對映疏漏。
var googleTypesDeliberatelyUnmapped = map[string]string{
	"noodle_shop":               "台式麵店與拉麵店共用此 type（ADR-0006 明列此例）；廣義訊號不產窄義 tag",
	"chinese_noodle_restaurant": "同 noodle_shop：台/中/港麵食共用",
	"chinese_restaurant": "2026-08-16 實測 165 家：15% 台菜、14% 港式、72% 無從分辨——" +
		"精確訊號改用 taiwanese_restaurant，餘者交由 query match",
	"asian_restaurant":         "涵蓋全亞洲，無對應窄義 cuisine",
	"bistro":                   "2026-08-16 實測含韓式酒館、法式小館、台式餐酒館——無單一歸屬",
	"dumpling_restaurant":      "台式水餃與上海小籠共用",
	"cafeteria":                "自助餐，菜系不定",
	"buffet_restaurant":        "吃到飽，菜系不定",
	"chicken_restaurant":       "鹹酥雞、美式炸雞、雞湯共用，無對應 cuisine option",
	"chicken_wings_restaurant": "同 chicken_restaurant",
	"kebab_shop":               "無對應 cuisine option",
	"bar":                      "非供餐場所；meal gate 已擋，這裡只是登記已看過",
	"thai_restaurant":          "CUISINE_OPTIONS 無泰式；新增選項屬產品決策",
	"malaysian_restaurant":     "同 thai_restaurant",
	"australian_restaurant":    "同 thai_restaurant",
	"hawaiian_restaurant":      "同 thai_restaurant",
	"vietnamese_restaurant":    "同 thai_restaurant",
	"indonesian_restaurant":    "同 thai_restaurant",
	"pakistani_restaurant":     "與 indian 菜系相鄰但不同源，不擅自併入",
	"restaurant":               "Google 的通用餐飲分類，不帶菜系訊號",
	"food":                     "同 restaurant：通用分類",
	"point_of_interest":        "Google 的地點通用分類，與餐飲無關",
	"establishment":            "同 point_of_interest：通用分類",
}

// foreignCuisinePrimaryTypes：國別明確、但 CUISINE_OPTIONS 沒有對應選項的 primaryType。
// 必須同時列在 googleTypesDeliberatelyUnmapped（測試對帳）。
var foreignCuisinePrimaryTypes = map[string]bool{
	"thai_restaurant": true, "vietnamese_restaurant": true, "indonesian_restaurant": true, "malaysian_restaurant": true,
}

// cuisineTypeConflict：查詢的國別菜系與店的 primaryType 所屬國別不同（ADR-0006 的「明顯衝突」）。
func cuisineTypeConflict(cuisine, primaryType string) bool {
	if !weights.NationalCuisines[cuisine] {
		return false
	}
	if foreignCuisinePrimaryTypes[primaryType] {
		return true
	}
	national := false
	for _, tag := range googleTypeTags[primaryType] {
		if tag == cuisine {
			return false
		}
		national = national || weights.NationalCuisines[tag]
	}
	return national
}

// 正面表列：只收能構成一餐的供餐場所（正餐場域、熟食專賣、提供完整餐點的外帶、甜點／咖啡）。
var googleMealPrimaryTypes = map[string]struct{}{
	"bar_and_grill":  {},
	"bistro":         {},
	"cafe":           {},
	"cafeteria":      {},
	"coffee_shop":    {},
	"deli":           {},
	"dessert_shop":   {},
	"diner":          {},
	"food_court":     {},
	"hot_dog_stand":  {},
	"ice_cream_shop": {},
	"kebab_shop":     {},
	"meal_takeaway":  {},
	"noodle_shop":    {},
	"salad_shop":     {},
	"sandwich_shop":  {},
	"steak_house":    {},
}

// request 端 blocklist 只負責在 Google 套用 20 筆上限前提高名額效率，不是正確性判準。
var googleRequestExcludedPrimaryTypes = []string{
	"hypermarket",
	"hotel",
	"store",
	"supermarket",
	"department_store",
	"convenience_store",
	"grocery_store",
	"shopping_mall",
}

var gPriceLevels = map[string]int{
	"PRICE_LEVEL_FREE": 0, "PRICE_LEVEL_INEXPENSIVE": 1, "PRICE_LEVEL_MODERATE": 2,
	"PRICE_LEVEL_EXPENSIVE": 3, "PRICE_LEVEL_VERY_EXPENSIVE": 4,
}

// gMealEvidenceTypes：types 含任何供餐正向證據（tier2 防護用；spec 決策 #9）。
var gMealEvidenceTypes = map[string]bool{
	"noodle_shop": true, "food_court": true, "diner": true, "bistro": true,
	"cafeteria": true, "steak_house": true, "meal_takeaway": true,
}

func gHasMealEvidence(types []string) bool {
	for _, t := range types {
		if t == "restaurant" || strings.HasSuffix(t, "_restaurant") || gMealEvidenceTypes[t] {
			return true
		}
	}
	return false
}

// gRejectQueryMatch：條件式衝突防護。回 true = 拒收該筆 query match（店仍保留為一般候選）。
func gRejectQueryMatch(cuisine string, p gPlace) bool {
	if cuisine == "dessert" {
		return hasHotMealCuisine(gTags(p))
	}
	if !weights.HotMealCuisines[cuisine] {
		return false
	}
	if weights.DessertOnlyPrimaryTypes[p.PrimaryType] {
		return true // tier1：甜品專門店標熱食＝明顯荒謬
	}
	if cuisineTypeConflict(cuisine, p.PrimaryType) {
		return true // 國別衝突：「台式料理」召回的泰式店
	}
	if weights.LightDrinkPrimaryTypes[p.PrimaryType] && !gHasMealEvidence(p.Types) {
		return true // tier2：純輕飲、無任何供餐證據
	}
	return false
}

func hasHotMealCuisine(tags []string) bool {
	for _, tag := range tags {
		if weights.HotMealCuisines[tag] {
			return true
		}
	}
	return false
}

func IsMealPrimaryType(primaryType string) bool {
	if primaryType == "restaurant" || strings.HasSuffix(primaryType, "_restaurant") {
		return true
	}
	_, ok := googleMealPrimaryTypes[primaryType]
	return ok
}

func gTags(p gPlace) []string {
	seen := map[string]bool{}
	tags := []string{}
	for _, gt := range p.Types {
		for _, t := range googleTypeTags[gt] {
			if !seen[t] {
				seen[t] = true
				tags = append(tags, t)
			}
		}
	}
	return tags
}

// 未對映或未提供價位 → PriceLevelUnknown；未知價位不參與預算硬排除。
func gPrice(level string) int {
	if v, ok := gPriceLevels[level]; ok {
		return v
	}
	return weights.PriceLevelUnknown
}
