package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// Compare one snapshot with the previous eight parallel reads on the same DB.
// Only run against an isolated local stack with anonymous sign-in enabled.
func TestSnapshotLoad(t *testing.T) {
	if os.Getenv("FAIRBITE_LOAD_TEST") != "1" || os.Getenv("TEST_SUPABASE_URL") == "" {
		t.Skip("requires isolated Supabase HTTP and DB endpoints")
	}
	ctx := context.Background()
	pool := newTestPool(t, ctx)
	base, key := os.Getenv("TEST_SUPABASE_URL"), os.Getenv("TEST_SUPABASE_ANON_KEY")
	token, uid := anonymousSignup(t, ctx, base, key)
	t.Cleanup(func() {
		if _, err := pool.Exec(ctx, "delete from auth.users where id=$1", uid); err != nil {
			t.Error(err)
		}
	})
	h := newTestApp(t, pool)
	clients := seedLoadRoom(t, pool, 19)
	room := strings.Split(clients[0].path, "/")[3]
	if _, err := pool.Exec(ctx, "insert into room_members(room_id,user_id) values($1,$2)", room, uid); err != nil {
		t.Fatal(err)
	}
	runVotes(t, h, clients, 1)
	transport := &http.Transport{MaxIdleConnsPerHost: 64}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 15 * time.Second}
	read := func(path string) ([]byte, error) {
		method := http.MethodGet
		var body io.Reader
		if path == "rpc/room_snapshot" {
			method = http.MethodPost
			body = strings.NewReader(fmt.Sprintf(`{"p_room_id":%q}`, room))
		}
		req, err := http.NewRequestWithContext(ctx, method, base+"/rest/v1/"+path, body)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("apikey", key)
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			return nil, fmt.Errorf("status %d for %s", resp.StatusCode, path)
		}
		return io.ReadAll(resp.Body)
	}
	for _, readers := range []int{1, 8} {
		compareRoomReads(t, room, read, readers)
	}
}

func compareRoomReads(t *testing.T, room string, read func(string) ([]byte, error), readers int) {
	filter := "room_id=eq." + room
	queries := []string{
		"rooms?id=eq." + room + "&select=id,code,host_id,status,exploration,meal_time,cuisine_filter,accessibility_mode,draw_version,search_version,has_location",
		"room_members?" + filter + "&select=*,profiles(display_name)",
		"room_candidates?" + filter + "&select=*,restaurants(name,address,lat,lng,place_id,source,rating,price_level,cuisine_tags,wheelchair_entrance)&order=restaurant_id",
		"draws?" + filter + "&order=version.desc&limit=1",
		"votes?" + filter, "location_change_votes?" + filter, "shortlist_votes?" + filter, "shortlist_picks?" + filter,
	}
	rpc := []string{"rpc/room_snapshot"}
	times := [2][]float64{}
	for round := range 53 {
		for i := range 2 {
			mode := (i + round) % 2
			paths := [][]string{queries, rpc}[mode]
			data := make([][]byte, len(paths)*readers)
			var wg sync.WaitGroup
			start := time.Now()
			for j := range data {
				path := paths[j%len(paths)]
				wg.Go(func() {
					var err error
					data[j], err = read(path)
					if err != nil {
						t.Error(err)
					}
				})
			}
			wg.Wait()
			elapsed := float64(time.Since(start)) / float64(time.Millisecond)
			if t.Failed() {
				t.FailNow()
			}
			if round >= 3 {
				times[mode] = append(times[mode], elapsed)
			}
			for offset := 0; offset < len(data); offset += len(paths) {
				var old []json.RawMessage
				if mode == 0 {
					if json.Unmarshal(data[offset+2], &old) != nil || len(old) != 60 {
						t.Fatal("invalid candidates")
					}
				} else {
					var snap struct{ Members, Candidates, Votes []json.RawMessage }
					if json.Unmarshal(data[offset], &snap) != nil || len(snap.Members) != 20 || len(snap.Candidates) != 60 || len(snap.Votes) != 19 || bytes.Contains(data[offset], []byte("center_lat")) {
						t.Fatal("invalid RPC result")
					}
				}
			}
		}
	}
	for mode, samples := range times {
		slices.Sort(samples)
		t.Logf("readers=%d requests_per_reader=%d n=50 p50_ms=%.3f p95_ms=%.3f", readers, []int{8, 1}[mode], samples[25], samples[47])
	}
}
