package main

import (
	"context"
	"testing"

	"server/internal/engine"
	"server/internal/places"
)

func TestDietaryLegacyHalalFromDatabaseIsIgnored(t *testing.T) {
	ctx := context.Background()
	pool := newTestPool(t, ctx)
	// Simulate pre-20260905000100 legacy storage only inside this rollback-only transaction.
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(ctx) })
	if _, err := tx.Exec(ctx, `alter table public.room_members drop constraint room_members_dietary_bounds`); err != nil {
		t.Fatal(err)
	}

	const (
		userID = "83838383-8383-4383-8383-838383838383"
		roomID = "84848484-8484-4484-8484-848484848484"
	)
	if _, err := tx.Exec(ctx, `delete from public.rooms where id = $1`, roomID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `delete from auth.users where id = $1`, userID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `insert into auth.users (id, email) values ($1, 'legacy-halal@test.dev')`, userID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `insert into public.rooms (id, host_id, status) values ($1, $2, 'lobby')`, roomID, userID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `insert into public.room_members
		(room_id, user_id, budget_max, cuisines, dietary, max_distance_m, transport)
		values ($1, $2, 500, '[]', '["halal"]', 2000, 'walking')`, roomID, userID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = tx.Exec(ctx, `delete from public.rooms where id = $1`, roomID)
		_, _ = tx.Exec(ctx, `delete from auth.users where id = $1`, userID)
	})

	members, err := LoadMembers(ctx, tx, roomID)
	if err != nil {
		t.Fatal(err)
	}
	if len(members) != 1 || len(members[0].Dietary) != 1 || members[0].Dietary[0] != "halal" {
		t.Fatalf("舊 halal 字串必須能從 DB 正常載入，got %+v", members)
	}
	result := engine.Evaluate(engine.EngineInput{
		Restaurants: []places.Restaurant{{
			PlaceID: "legacy-halal-compatible", Name: "一般餐廳", CuisineTags: []string{"taiwanese"},
			PriceLevel: 1, Lat: 25.0478, Lng: 121.5170, Hours: places.Daily([2]int{0, 1440}),
		}},
		Members: members, Now: lunchMonday, CenterLat: 25.0478, CenterLng: 121.5170,
	})
	if len(result.Kept) != 1 || len(result.Excluded) != 0 {
		t.Fatalf("已移除的舊 halal 值必須視為未知 neutral，不得錯誤排除：kept=%+v excluded=%+v",
			result.Kept, result.Excluded)
	}
}
