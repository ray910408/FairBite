package engine

import (
	"log"
	"sync"
	"time"
	_ "time/tzdata" // engine 自己帶時區資料，不靠 main 或系統 zoneinfo

	"server/internal/places"
)

var zoneCache sync.Map // IANA id → *time.Location；無效 id 存 nil，免得每次重解析

// restaurantLocalTime：營業、快打烊、時段都以餐廳當地時鐘判定。時區未知（舊快取列、
// provider 未提供）或無效 → 原樣回傳：上游 roomEvalTime 已是 APP_TZ 時刻。
func restaurantLocalTime(r places.Restaurant, t time.Time) time.Time {
	if r.TimeZone == "" {
		return t
	}
	v, ok := zoneCache.Load(r.TimeZone)
	if !ok {
		loc, err := time.LoadLocation(r.TimeZone)
		if err != nil {
			log.Printf("餐廳 %s 時區 %q 無效，沿用 APP_TZ：%v", r.PlaceID, r.TimeZone, err)
			loc = nil
		}
		v, _ = zoneCache.LoadOrStore(r.TimeZone, loc)
	}
	if loc := v.(*time.Location); loc != nil {
		return t.In(loc)
	}
	return t
}
