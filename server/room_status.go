package main

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/jackc/pgx/v5"

	"server/internal/engine"
)

const (
	statusLobby        = "lobby"
	statusCandidates   = "candidates"
	statusShortlisting = "shortlisting"
	statusVoting       = "voting"
	statusRelocating   = "relocating"
	statusPending      = "pending"
	statusDecided      = "decided"
)

const maxSmallJSONBodyBytes = 1 << 10

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		_ = serverErrorLog.Output(2, "encode json response: "+err.Error())
	}
}

func decodeJSONBody(w http.ResponseWriter, r *http.Request, maxBytes int64, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	return json.NewDecoder(r.Body).Decode(dst)
}

// clearRoomBatch clears candidates, votes, and member readiness while holding the room lock.
func clearRoomBatch(ctx context.Context, tx pgx.Tx, roomID string) error {
	for _, query := range []string{
		`delete from room_candidates where room_id = $1`,
		`delete from votes where room_id = $1`,
		`update room_members set ready = false where room_id = $1`,
	} {
		if _, err := tx.Exec(ctx, query, roomID); err != nil {
			return err
		}
	}
	return nil
}

// insertDrawSnapshot runs weighted draw on result.Kept and inserts the draws row for version.
func insertDrawSnapshot(ctx context.Context, tx pgx.Tx, roomID string, version int64, result engine.EngineResult) (winner, seed string, err error) {
	winner, seed = engine.Draw(result.Kept)
	probs := make(map[string]float64, len(result.Kept))
	for _, c := range result.Kept {
		probs[c.Restaurant.ID] = c.Probability
	}
	_, err = tx.Exec(ctx,
		`insert into draws (room_id, version, seed, winner_restaurant_id, probabilities)
		 values ($1, $2, $3, $4, $5)`, roomID, version, seed, winner, probs)
	return winner, seed, err
}
