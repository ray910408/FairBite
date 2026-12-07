package places

import "testing"

func TestDedupeChainsDoesNotMergeUnnamedRestaurants(t *testing.T) {
	input := []Restaurant{
		{PlaceID: "unnamed-1", Name: "", Lat: 25.0478, Lng: 121.5170},
		{PlaceID: "unnamed-2", Name: "   ", Lat: 25.0480, Lng: 121.5172},
	}
	got, discarded := dedupeChains(input, 25.0478, 121.5170)
	if len(got) != 2 {
		t.Fatalf("nameless restaurants must not collapse into one chain: got %d, want 2", len(got))
	}
	if len(discarded) != 0 {
		t.Fatalf("unexpected discarded closed IDs: %v", discarded)
	}
}
