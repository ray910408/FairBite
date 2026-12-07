package main

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

// Execute the actual migration against seeded old snapshots in a rollback-only
// transaction. Rename only its archive schema to coexist with the applied schema.
func TestLegacyScoringMigrationPreservesPrivateAudit(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	pool := newTestPool(t, ctx)
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	_, err = tx.Exec(ctx, `
		insert into auth.users(id,email) values ('27100000-0000-0000-0000-000000000001','privacy-migration@test.dev');
		insert into rooms(id,host_id,status) values
		 ('27100000-0000-0000-0000-000000000010','27100000-0000-0000-0000-000000000001','decided'),
		 ('27100000-0000-0000-0000-000000000011','27100000-0000-0000-0000-000000000001','voting');
		insert into restaurants(id,place_id,name,lat,lng,source) values
		 ('27100000-0000-0000-0000-000000000020','privacy-migration','test',25,121,'mock');
		insert into room_candidates(room_id,restaurant_id,status,probability,weight_breakdown) values
		 ('27100000-0000-0000-0000-000000000010','27100000-0000-0000-0000-000000000020','kept',0.37,'[{"factor":"recency","mult":0.3,"reason":"1 private visit"}]'),
		 ('27100000-0000-0000-0000-000000000011','27100000-0000-0000-0000-000000000020','kept',0.42,'[{"factor":"preference","mult":1.2,"reason":"fairness"}]');
		insert into draws(id,room_id,version,seed,winner_restaurant_id,probabilities) values
		 ('27100000-0000-0000-0000-000000000030','27100000-0000-0000-0000-000000000010',1,'original-seed','27100000-0000-0000-0000-000000000020','{"27100000-0000-0000-0000-000000000020":0.37}');
		create temporary table original_candidates as select * from room_candidates;
		create temporary table original_draws as select * from draws;`)
	if err != nil {
		t.Fatal(err)
	}
	migration, err := os.ReadFile("../supabase/migrations/20260905000300_private_scoring_snapshots.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec(ctx, strings.ReplaceAll(string(migration), "private_scoring", "privacy_migration_test")); err != nil {
		t.Fatal(err)
	}
	var valid bool
	if err = tx.QueryRow(ctx, `select
		 not exists (select 1 from original_candidates c full join privacy_migration_test.legacy_room_candidates a using (room_id,restaurant_id) where to_jsonb(c) is distinct from to_jsonb(a))
		 and not exists (select 1 from original_draws d full join privacy_migration_test.legacy_draws a using (id) where to_jsonb(d) is distinct from to_jsonb(a))
		 and not exists (select 1 from room_candidates where probability is not null or weight_breakdown <> '[]')
		 and not exists (select 1 from draws d join original_draws o using(id) where d.probabilities <> '{}' or d.seed <> o.seed or d.winner_restaurant_id <> o.winner_restaurant_id)
		 and not has_schema_privilege('authenticated','privacy_migration_test','usage')
		 and not has_table_privilege('authenticated','privacy_migration_test.legacy_draws','select')`).Scan(&valid); err != nil {
		t.Fatal(err)
	}
	if !valid {
		t.Fatal("legacy archive/redaction did not preserve the original audit or protect shared snapshots")
	}
}
