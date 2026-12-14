package main

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"server/internal/engine"
	"server/internal/weights"
)

// rescoreRoom：重算（Rescore）— 投票/抽選前在同一交易內以當下成員、投票與
// 歷史狀態權威重算候選機率並落盤（ADR-0003 inline rescore、spec §5.5）。
// 供投票、抽選、待確認與退房等既有批次使用；搜尋另做初次評分。
// pre-tx room 設定可信：center_* 永凍、exploration 在 lobby 外由 guard_room_columns 凍結、
// meal_time、cuisine_filter 與 accessibility_mode 同受 guard 凍結。
// 回傳本次重算採用的成員快照，draw 的 RecordDecision 需要它。
func rescoreRoom(ctx context.Context, tx pgx.Tx, room RoomRow, wx *engine.Weather) (engine.EngineResult, []engine.Member, error) {
	in := engine.EngineInput{CenterLat: room.CenterLat, CenterLng: room.CenterLng, Weather: wx,
		Exploration: room.Exploration, CuisineFilter: room.CuisineFilter, AccessibilityMode: room.AccessibilityMode}
	var batch pgx.Batch
	batch.Queue(loadMembersSQL, room.ID).Query(collectInto(&in.Members, scanMembers))
	batch.Queue(loadRestaurantsSQL, room.ID).Query(func(rows pgx.Rows) error {
		var err error
		in.Restaurants, err = scanRestaurants(rows, &in)
		return err
	})
	batch.Queue(loadVotesSQL, room.ID).Query(collectInto(&in.Votes, scanVotes))
	if err := tx.SendBatch(ctx, &batch).Close(); err != nil {
		return engine.EngineResult{}, nil, fmt.Errorf("載入房間重算資料: %w", err)
	}
	if len(in.Members) == 0 {
		return engine.EngineResult{}, nil, fmt.Errorf("載入成員: 房間無成員")
	}
	if err := loadScoringHistory(ctx, tx, &in); err != nil {
		return engine.EngineResult{}, nil, err
	}
	in.Now, in.DepartNow = roomEvalMoment(room)
	result := engine.Evaluate(in)
	if err := updateScores(ctx, tx, room.ID, result); err != nil {
		return engine.EngineResult{}, nil, fmt.Errorf("寫入候選: %w", err)
	}
	return result, in.Members, nil
}

// Each callback consumes its own result before pgx advances to the next query.
func collectInto[T any](dst *T, scan func(pgx.Rows) (T, error)) func(pgx.Rows) error {
	return func(rows pgx.Rows) error {
		value, err := scan(rows)
		if err == nil {
			*dst = value
		}
		return err
	}
}

// 同一交易內先讀曝光，再 Evaluate。搜尋完成後才可 RecordExposure。
func loadScoringHistory(ctx context.Context, tx pgx.Tx, in *engine.EngineInput) error {
	m, r := memberIDs(in.Members), restaurantIDs(in.Restaurants)
	var b pgx.Batch
	b.Queue(loadRecencySQL, m, r).Query(collectInto(&in.Recency, scanRecency))
	b.Queue(loadExposureSQL, m, r).Query(collectInto(&in.Exposure, scanExposure))
	b.Queue(loadSatisfactionSQL, m, weights.EMASampleWindow).Query(collectInto(&in.Satisfaction, scanSatisfaction))
	return tx.SendBatch(ctx, &b).Close()
}
