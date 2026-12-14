package main

import (
	"context"
	"testing"

	"server/internal/engine"
	"server/internal/places"
)

func TestCacheEnvelopeKeepsExactCircle(t *testing.T) {
	ctx := context.Background()
	pool := newTestPool(t, ctx)
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// Both directions across the date line, the pole, and a rectangle corner
	// that the exact distance check must remove.
	for _, tc := range []struct {
		label                          string
		lat, lng, targetLat, targetLng float64
		want                           bool
	}{
		{"east", 0, 179.999, 0, -179.999, true},
		{"west", 0, -179.999, 0, 179.999, true},
		{"north", 89.999, 20, 89.999, -160, true},
		{"south", -89.999, 20, -89.999, -160, true},
		{"corner", 25, 121, 25.008, 121.008, false},
	} {
		id := "bounds-" + tc.label
		if _, err := tx.Exec(ctx, `insert into restaurants(place_id,name,primary_type,source,lat,lng)
 values($1,'bounds','restaurant','google',$2,$3)`, id, tc.targetLat, tc.targetLng); err != nil {
			t.Fatal(err)
		}
		rs, err := LoadCachedRestaurants(ctx, tx, tc.lat, tc.lng, 1000, true)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, r := range rs {
			if r.PlaceID == id {
				found = true
			}
		}
		if found != tc.want {
			t.Errorf("%s: got %v, want %v", id, found, tc.want)
		}
	}
}

func TestRescoreChangesOnlyDirtyRowsAndSignals(t *testing.T) {
	ctx := context.Background()
	pool := newTestPool(t, ctx)
	const uid = "bea00000-0000-0000-0000-000000000001"
	const room = "bea00000-0000-0000-0000-000000000002"
	const id = "bea00000-0000-0000-0000-000000000003"
	seedVotingRoomCandidate(t, ctx, pool, uid, room, id, "delta@test.dev", "delta-test")
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `update room_candidates set exposure_counted=true,query_matches='{japanese}' where room_id=$1`, room); err != nil {
		t.Fatal(err)
	}
	restaurant := places.Restaurant{ID: id}
	check := func(result engine.EngineResult, wantStatus string, wantVersion int) string {
		t.Helper()
		if err := updateScores(ctx, tx, room, result); err != nil {
			t.Fatal(err)
		}
		var status, ctid string
		var version int
		var valid bool
		if err := tx.QueryRow(ctx, `select c.status,c.ctid::text,r.delete_version,
 c.exposure_counted and c.query_matches='{japanese}' and
 case when c.status='excluded' then c.probability is null and c.weight_breakdown='[]' and c.exclusion_kinds='{veto}' and c.exclusion_reason='veto'
 else c.probability=1 and c.exclusion_reason is null and c.exclusion_kinds='{}' end
 from room_candidates c join rooms r on r.id=c.room_id where c.room_id=$1`, room).Scan(&status, &ctid, &version, &valid); err != nil {
			t.Fatal(err)
		}
		if !valid || status != wantStatus || version != wantVersion {
			t.Fatalf("status=%s, version=%d, valid=%t", status, version, valid)
		}
		return ctid
	}
	excluded := engine.EngineResult{Excluded: []engine.Excluded{{Restaurant: restaurant, Reason: "veto", Kinds: []string{"veto"}}}}
	before := check(excluded, "excluded", 1)
	if after := check(excluded, "excluded", 1); before != after {
		t.Fatal("identical score rewrote the tuple")
	}
	check(engine.EngineResult{Kept: []engine.Candidate{{Restaurant: restaurant, Probability: 1}}}, "kept", 2)
}
