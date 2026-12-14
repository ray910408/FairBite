package main

import (
	"context"
	"encoding/json"

	"github.com/jackc/pgx/v5"

	"server/internal/engine"
)

// Rescoring neither adds nor removes restaurants. Preserve the immutable search
// inputs (query_matches, exposure_counted) and both persistent exclusion flags.
type candidateScore struct {
	ID          string              `json:"id"`
	Status      string              `json:"status"`
	Probability *float64            `json:"probability"`
	Trace       []engine.TraceEntry `json:"trace"`
	Reason      *string             `json:"reason"`
	Kinds       []string            `json:"kinds"`
}

// The web client does not subscribe to room_candidates. A pending winner can
// become ineligible without any other event, so signal changed scores once
// through rooms just as the old statement-level DELETE trigger did.
const updateScoresSQL = `
 with changed as (
   update room_candidates c
   set status = s.status, probability = s.probability, weight_breakdown = s.trace,
       exclusion_reason = s.reason, exclusion_kinds = s.kinds
   from jsonb_to_recordset($2::jsonb) as s(
     id uuid, status text, probability numeric, trace jsonb, reason text, kinds text[])
   where c.room_id = $1 and c.restaurant_id = s.id
     and (c.status, c.probability, c.weight_breakdown, c.exclusion_reason, c.exclusion_kinds)
         is distinct from (s.status, s.probability, s.trace, s.reason, s.kinds)
   returning 1
 )
 update rooms set delete_version = delete_version + 1
 where id = $1 and exists (select from changed)`

func updateScores(ctx context.Context, tx pgx.Tx, roomID string, result engine.EngineResult) error {
	scores := make([]candidateScore, 0, len(result.Kept)+len(result.Excluded))
	for _, c := range result.Kept {
		trace := c.Trace
		if trace == nil {
			trace = []engine.TraceEntry{}
		}
		scores = append(scores, candidateScore{ID: c.Restaurant.ID, Status: "kept", Probability: &c.Probability, Trace: trace, Kinds: []string{}})
	}
	for _, e := range result.Excluded {
		scores = append(scores, candidateScore{ID: e.Restaurant.ID, Status: "excluded", Reason: &e.Reason, Kinds: nonNilKinds(e.Kinds), Trace: []engine.TraceEntry{}})
	}
	if len(scores) == 0 {
		return nil
	}
	payload, err := json.Marshal(scores)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, updateScoresSQL, roomID, payload)
	return err
}
