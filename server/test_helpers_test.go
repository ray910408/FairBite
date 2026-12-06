package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Register pool cleanup before fixture cleanup so fixtures retain a live connection.
func newTestPool(t *testing.T, ctx context.Context) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set; requires local Supabase")
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

// insertTestUser 建一筆 auth.users fixture；已存在就沿用（on conflict do nothing）。
func insertTestUser(t *testing.T, ctx context.Context, pool *pgxpool.Pool, id, email string) {
	t.Helper()
	if _, err := pool.Exec(ctx, `insert into auth.users (id, email) values ($1, $2) on conflict do nothing`, id, email); err != nil {
		t.Fatal(err)
	}
}

func setTestClock(t *testing.T, now func() time.Time) {
	t.Helper()
	original := clockNow
	clockNow = now
	t.Cleanup(func() { clockNow = original })
}

func postTestRequest(h http.Handler, token, path, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// 以下是 internal 套件裡 helper 的複本：_test.go 的 helper 與 unexported 名稱都無法跨套件引用，
// 只為測試多開 export 不值得。原件：at（internal/places/places_test.go）、lunchMonday
// （internal/engine/engine_test.go）、weekdayKeys／minuteOfDay（internal/places/places.go）、
// hasTag（internal/engine/engine.go）、fmtBoolPtr（internal/places/places_google_test.go）、
// webOptionKeys（internal/places/tags_test.go）。

func at(weekday time.Weekday, hh, mm int) time.Time {
	// 2026-08-02 是週日；加 weekday 天得到該星期各日
	base := time.Date(2026, 8, 2, 0, 0, 0, 0, time.Local)
	return base.AddDate(0, 0, int(weekday)).Add(time.Duration(hh)*time.Hour + time.Duration(mm)*time.Minute)
}

var lunchMonday = at(time.Monday, 12, 0)

var weekdayKeys = [...]string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}

func minuteOfDay(t time.Time) int { return t.Hour()*60 + t.Minute() }

func hasTag(tags []string, want string) bool {
	return slices.Contains(tags, want)
}

func fmtBoolPtr(b *bool) string {
	if b == nil {
		return "nil"
	}
	return fmt.Sprint(*b)
}

// webOptionKeys 讀 web 端 labels.ts 並以 regex 抽出指定 OPTIONS 常數的 key
// （元素形如 ['japanese', '日式']）。路徑相對 server/，依賴 repo 的 server/ ↔ web/ 佈局。
func webOptionKeys(t *testing.T, constName string) []string {
	t.Helper()
	src, err := os.ReadFile("../web/src/lib/labels.ts")
	if err != nil {
		t.Fatalf("讀 labels.ts 失敗（測試依賴 repo 佈局 server/ ↔ web/）：%v", err)
	}
	block := regexp.MustCompile(`(?s)` + constName + `[^=]*=\s*\[(.*?)\n\]`).FindSubmatch(src)
	if block == nil {
		t.Fatalf("labels.ts 找不到 %s 區塊——格式變了請同步本測試的 regex", constName)
	}
	var keys []string
	for _, m := range regexp.MustCompile(`\['([a-z_]+)'`).FindAllSubmatch(block[1], -1) {
		keys = append(keys, string(m[1]))
	}
	// fail closed：另用寬鬆 regex 數 tuple 數（接受雙引號），與抽出的 key 數比對。
	// 少了這道，用雙引號或連字號寫的新選項會被靜默跳過，覆蓋檢查照樣全綠。
	tuples := regexp.MustCompile(`\[\s*['"]`).FindAllIndex(block[1], -1)
	if len(keys) == 0 || len(keys) != len(tuples) {
		t.Fatalf("%s 抽出 %d 個 key，但區塊內有 %d 個 tuple——格式變了請同步本測試的 regex",
			constName, len(keys), len(tuples))
	}
	return keys
}
