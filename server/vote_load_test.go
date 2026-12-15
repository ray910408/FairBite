package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// FAIRBITE_COMPACT_VOTE=1 exercises the versioned Web command and its empty 204 response.
// FAIRBITE_VOTE_P95_MS sets an optional exclusive limit per scenario on a controlled host.
// Opt-in only. Use a dedicated, idle Supabase database. WAL includes all cluster activity.
func TestVoteLoad(t *testing.T) {
	if os.Getenv("FAIRBITE_LOAD_TEST") != "1" {
		t.Skip("set FAIRBITE_LOAD_TEST=1 on an isolated test DB")
	}
	var limit int
	if value := os.Getenv("FAIRBITE_VOTE_P95_MS"); value != "" {
		var err error
		if limit, err = strconv.Atoi(value); err != nil || limit <= 0 {
			t.Fatal("FAIRBITE_VOTE_P95_MS must be a positive integer")
		}
	}
	for _, tc := range []struct{ rooms, users int }{{1, 1}, {1, 8}, {1, 20}, {8, 1}} {
		t.Run(fmt.Sprintf("%dx%d", tc.rooms, tc.users), func(t *testing.T) {
			ctx := context.Background()
			pool := newTestPool(t, ctx)
			h := newTestApp(t, pool)
			var clients []loadClient
			for i := 0; i < tc.rooms; i++ {
				clients = append(clients, seedLoadRoom(t, pool, tc.users)...)
			}
			runVotes(t, h, clients, 2)
			var pos string
			if err := pool.QueryRow(ctx, "select pg_current_wal_insert_lsn()::text").Scan(&pos); err != nil {
				t.Fatal(err)
			}
			start := time.Now()
			samples, bytes := runVotes(t, h, clients, 20)
			elapsed := time.Since(start)
			var wal float64
			if err := pool.QueryRow(ctx, "select pg_wal_lsn_diff(pg_current_wal_insert_lsn(),$1::pg_lsn)::float8", pos).Scan(&wal); err != nil {
				t.Fatal(err)
			}
			slices.Sort(samples)
			n := len(samples)
			p95 := samples[(95*n+99)/100-1]
			t.Logf("rooms=%d users=%d n=%d rps=%.2f p50_ms=%.3f p95_ms=%.3f p99_ms=%.3f max_ms=%.3f wal_bytes_per_vote=%.0f response_bytes_per_vote=%.0f",
				tc.rooms, tc.users, n, float64(n)/elapsed.Seconds(), samples[n/2], p95, samples[(99*n+99)/100-1], samples[n-1], wal/float64(n), float64(bytes)/float64(n))
			if limit > 0 && p95 >= float64(limit) {
				t.Errorf("vote p95 %.3f ms must be below %d ms", p95, limit)
			}
		})
	}
}

type loadClient struct{ path, token, restaurant string }

func seedLoadRoom(t *testing.T, pool *pgxpool.Pool, n int) []loadClient {
	t.Helper()
	ctx := context.Background()
	var room string
	if err := pool.QueryRow(ctx, "select gen_random_uuid()::text").Scan(&room); err != nil {
		t.Fatal(err)
	}
	exec := func(sql string, args ...any) {
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		for _, sql := range []string{"delete from rooms where id=$1", "delete from auth.users where email like $1::text||'-load-%'", "delete from restaurants where place_id like $1::text||'-load-%'"} {
			if _, err := pool.Exec(ctx, sql, room); err != nil {
				t.Error(err)
			}
		}
	})
	exec(`insert into auth.users(id,email) select md5($1::text||'u'||i)::uuid,$1||'-load-'||i||'@example.test' from generate_series(1,$2::int) i`, room, n)
	exec(`insert into rooms(id,host_id,status,center_lat,center_lng) values ($1::text::uuid,md5($1||'u1')::uuid,'voting',25.0478,121.517)`, room)
	exec(`insert into room_members(room_id,user_id,budget_max,cuisines,max_distance_m,transport)
 select $1::text::uuid,md5($1||'u'||i)::uuid,500,'["japanese"]',2000,'walking' from generate_series(1,$2::int)i`, room, n)
	exec(`insert into restaurants(id,place_id,name,cuisine_tags,price_level,lat,lng,opening_hours,source)
 select md5($1::text||'r'||i)::uuid,$1||'-load-'||i,'test '||i,'["japanese"]',1,25.0478,121.517+i*0.00001,
 '{"sun":[[0,1440]],"mon":[[0,1440]],"tue":[[0,1440]],"wed":[[0,1440]],"thu":[[0,1440]],"fri":[[0,1440]],"sat":[[0,1440]]}','google' from generate_series(1,60)i`, room)
	exec(`insert into room_candidates(room_id,restaurant_id,status,probability,exposure_counted)
 select $1::text::uuid,md5($1||'r'||i)::uuid,'kept',1.0/60,false from generate_series(1,60)i`, room)
	clients := make([]loadClient, n)
	for i := range clients {
		var user, rid string
		if err := pool.QueryRow(ctx, `select md5($1::text||'u'||$2::int)::uuid,md5($1||'r'||$2::int)::uuid`, room, i+1).Scan(&user, &rid); err != nil {
			t.Fatal(err)
		}
		clients[i] = loadClient{"/api/rooms/" + room + "/vote", signHS256(t, os.Getenv("SUPABASE_JWT_SECRET"), user), rid}
	}
	return clients
}
func runVotes(t *testing.T, h http.Handler, clients []loadClient, rounds int) ([]float64, int) {
	t.Helper()
	times := make([]float64, len(clients)*rounds)
	bytes := make([]int, len(clients))
	bodyFormat := `{"restaurant_id":"%s","kind":"up","op":"%s"}`
	want := http.StatusOK
	if os.Getenv("FAIRBITE_COMPACT_VOTE") == "1" {
		bodyFormat = `{"restaurant_id":"%s","kind":"up","op":"%s","version":0,"compact":true}`
		want = http.StatusNoContent
	}
	var wg sync.WaitGroup
	for index, c := range clients {
		wg.Go(func() {
			for i := range rounds {
				op := []string{"cast", "retract"}[i%2]
				body := fmt.Sprintf(bodyFormat, c.restaurant, op)
				start := time.Now()
				w := postTestRequest(h, c.token, c.path, body)
				times[index*rounds+i] = float64(time.Since(start)) / float64(time.Millisecond)
				bytes[index] += w.Body.Len()
				if w.Code != want {
					t.Errorf("vote failed: %d %s", w.Code, w.Body.String())
					return
				}
			}
		})
	}
	wg.Wait()
	if t.Failed() {
		t.FailNow()
	}
	total := 0
	for _, n := range bytes {
		total += n
	}
	return times, total
}
