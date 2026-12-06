package engine

import (
	"fmt"
	"math"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	"server/internal/places"
)

// History scoring applies below and at the former four-member boundary.
func TestHistoryScoringAllRoomSizes(t *testing.T) {
	for n := 1; n <= 4; n++ {
		for _, gear := range []struct {
			name              string
			recency, exposure float64
		}{
			{"familiar", 0.65, 1.0},
			{"balanced", 0.3, 0.9},
			{"explore", 0.3, 0.85},
		} {
			t.Run(fmt.Sprintf("%d/%s", n, gear.name), func(t *testing.T) {
				in := EngineInput{Restaurants: []places.Restaurant{rest(nil), rest(func(r *places.Restaurant) {
					r.PlaceID = "other"
					r.CuisineTags = []string{"taiwanese"}
				})}, Now: lunchMonday, CenterLat: 25.0478, CenterLng: 121.5170, Exploration: gear.name}
				for i := 0; i < n; i++ {
					in.Members = append(in.Members, member(func(m *Member) {
						m.UserID = fmt.Sprint(i)
						if i > 0 {
							m.Cuisines = []string{"taiwanese"}
						}
					}))
				}
				without := Evaluate(in)
				in.Recency = map[string]RecencyCount{"p1": {Fresh: n}}
				in.Exposure = map[string]ExposureCount{"p1": {Recommended: 5 * n, Chosen: 5 * n}}
				withHistory := Evaluate(in)
				traces := map[string]TraceEntry{}
				for _, trace := range withHistory.Kept[0].Trace {
					traces[trace.Factor] = trace
				}
				if got := traces["recency"].Mult; math.Abs(got-gear.recency) > 1e-9 {
					t.Fatalf("recency = %v, want %v", got, gear.recency)
				}
				if trace, ok := traces["exposure"]; gear.name == "familiar" {
					if ok {
						t.Fatalf("familiar must keep chosen penalty disabled: %+v", trace)
					}
				} else if !ok || math.Abs(trace.Mult-gear.exposure) > 1e-9 {
					t.Fatalf("exposure = %+v, want %v", trace, gear.exposure)
				}
				if withHistory.Kept[0].Score >= without.Kept[0].Score ||
					withHistory.Kept[0].Probability >= without.Kept[0].Probability {
					t.Fatal("history penalties must lower both score and probability")
				}
				in.Satisfaction = map[string]float64{}
				for _, m := range in.Members {
					in.Satisfaction[m.UserID] = 0.9
				}
				in.Satisfaction["0"] = 0.1
				withFairness := Evaluate(in)
				if n == 1 {
					if !reflect.DeepEqual(withHistory, withFairness) {
						t.Fatal("one member has no satisfaction gap to correct")
					}
				} else if withFairness.Kept[0].Score <= withHistory.Kept[0].Score ||
					withFairness.Kept[0].Probability <= withHistory.Kept[0].Probability {
					t.Fatal("fairness must boost the least satisfied member's preference")
				}
			})
		}
	}
}

func TestExcludedReasonHasByteBound(t *testing.T) {
	for _, tc := range []struct {
		name string
		veto bool
	}{{"dietary", false}, {"veto", true}} {
		t.Run(tc.name, func(t *testing.T) {
			veto := tc.veto
			in := EngineInput{Restaurants: []places.Restaurant{rest(nil)}, Now: lunchMonday}
			for i := 0; i < 20; i++ {
				in.Members = append(in.Members, member(func(m *Member) {
					m.DisplayName = strings.Repeat("名", 80)
					if !veto {
						m.Dietary = []string{"vegetarian"}
					}
				}))
			}
			if veto {
				in.Votes = map[string]VoteInfo{"p1": {Vetoers: []string{strings.Repeat("名", 10000)}}}
			}
			result := Evaluate(in)
			if len(result.Excluded) != 1 {
				t.Fatal("expected exclusion")
			}
			reason := result.Excluded[0].Reason
			if len(reason) > 2048 || !utf8.ValidString(reason) || !strings.HasSuffix(reason, "…") {
				t.Fatalf("veto=%v: invalid bounded UTF8 reason (%d bytes)", veto, len(reason))
			}
		})
	}
}

func TestGroupHistoryTraceHasNoExactCounts(t *testing.T) {
	in := recencyIn(RecencyCount{Fresh: 1, Fading: 2}, "balanced", 4)
	in.Exposure = map[string]ExposureCount{"p1": {Recommended: 9, Chosen: 3}}
	for _, trace := range Evaluate(in).Kept[0].Trace {
		if trace.Factor != "recency" && trace.Factor != "exposure" {
			continue
		}
		if strings.ContainsAny(trace.Reason, "0123456789") {
			t.Fatalf("exact history count in shared trace: %+v", trace)
		}
	}
}

func TestGroupHistoryUsesCoarseBuckets(t *testing.T) {
	in := recencyIn(RecencyCount{Fresh: 1}, "balanced", 4)
	in.Exposure = map[string]ExposureCount{"p1": {Recommended: 30, Chosen: 5}}
	first := Evaluate(in)
	in.Recency["p1"] = RecencyCount{Fresh: 2}
	in.Exposure["p1"] = ExposureCount{Recommended: 30, Chosen: 10}
	if !reflect.DeepEqual(first, Evaluate(in)) {
		t.Fatal("exact counts leaked within the same group history bucket")
	}
}
