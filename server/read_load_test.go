package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// Copy this same fixture to both revisions. Temp tables shadow application
// tables only on this transaction's connection. Neither branch reads real rows.
func TestReadLoad(t *testing.T) {
	if os.Getenv("FAIRBITE_LOAD_TEST") != "1" {
		t.Skip("requires isolated test DB")
	}
	ctx := context.Background()
	pool := newTestPool(t, ctx)
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	_, err = tx.Exec(ctx, `
 create temp table restaurants (like public.restaurants including defaults) on commit drop;
 create unique index on pg_temp.restaurants(id);
 create unique index on pg_temp.restaurants(place_id);
 select setseed(0.33);
 insert into pg_temp.restaurants(id,place_id,name,primary_type,lat,lng,source,rating,opening_hours)
 select md5('store'||g)::uuid,md5(g::text),'restaurant '||g,'restaurant',
  25.04+(random()-0.5)*0.8,121.55+(random()-0.5)*0.8,'google',4.2,'{}'
 from generate_series(1,100000) g;
 create temp table dining_history (like public.dining_history including defaults including indexes) on commit drop;
 insert into pg_temp.dining_history(id,user_id,restaurant_id,decided_at,rating,pref_hit)
 select md5(g||'/'||u)::uuid,md5(u::text)::uuid,md5((g%1100)::text)::uuid,now()-(g/2)*interval '1 day',
 case when g%3=0 then 1+g%5 end,case when g%5<>0 then g%2 end
 from generate_series(1,5000) g cross join generate_series(1,32) u;
 analyze pg_temp.dining_history;
 `)
	if err != nil {
		t.Fatal(err)
	}
	if os.Getenv("FAIRBITE_COORD_INDEX") == "1" {
		if _, err := tx.Exec(ctx, "create index on pg_temp.restaurants(lat,lng) where source='google'"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := tx.Exec(ctx, "analyze pg_temp.restaurants"); err != nil {
		t.Fatal(err)
	}
	users, err := tx.Query(ctx, "select md5(i::text)::uuid from generate_series(1,8)i")
	if err != nil {
		t.Fatal(err)
	}
	ids, err := pgx.CollectRows(users, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	measureRead(t, "cache", func() ([]string, error) {
		rs, err := LoadCachedRestaurants(ctx, tx, 25.04, 121.55, 1000, true)
		if err != nil {
			return nil, err
		}
		if len(rs) != 56 {
			return nil, fmt.Errorf("unexpected cache length: %d", len(rs))
		}
		return restaurantIDs(rs), nil
	})
	measureRead(t, "satisfaction", func() (map[string]float64, error) {
		return LoadSatisfaction(ctx, tx, ids)
	})
}

func measureRead[T any](t *testing.T, label string, fn func() (T, error)) {
	t.Helper()
	var times []float64
	var digest string
	for i := range 10 {
		start := time.Now()
		result, err := fn()
		elapsed := float64(time.Since(start)) / float64(time.Millisecond)
		if err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(result)
		if err != nil {
			t.Fatal(err)
		}
		current := fmt.Sprintf("%x", sha256.Sum256(data))
		if i > 0 {
			if current != digest {
				t.Fatal("unstable read")
			}
			times = append(times, elapsed)
		}
		digest = current
	}
	slices.Sort(times)
	t.Logf("read=%s n=9 p50_ms=%.3f min_ms=%.3f max_ms=%.3f sha256=%s", label, times[4], times[0], times[8], digest)
}
