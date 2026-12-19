package reviewpolicy

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/openspec"
)

type PlanDiffResponse = planDiffResponse

type planDiffResponse struct {
	From  int                     `json:"from"`
	To    int                     `json:"to"`
	Files []openspec.DocumentDiff `json:"files"`
}

// Resolve both plans from one request in the same project and task.
func ReadPlanDiff(ctx context.Context, q *dbgen.Queries, project, rawID string) (planDiffResponse, error) {
	id, err := strconv.ParseInt(rawID, 10, 64)
	if err != nil || id < 1 {
		return planDiffResponse{}, huma.Error404NotFound("Сравнение плана не найдено.")
	}
	var old, next openspec.Bundle
	var from, to int
	row, err := q.PlanDiffGetConsecutiveBundles(ctx, dbgen.PlanDiffGetConsecutiveBundlesParams{
		ID:   id,
		Repo: project,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return planDiffResponse{}, huma.Error404NotFound("Сравнение плана не найдено.")
	}
	if err != nil {
		return planDiffResponse{}, err
	}
	from, to = int(row.FromRev), int(row.ToRev)
	if err := json.Unmarshal(row.BaseBundle, &old); err != nil {
		return planDiffResponse{}, err
	}
	if err := json.Unmarshal(row.UpdatedBundle, &next); err != nil {
		return planDiffResponse{}, err
	}
	files, err := openspec.CompareBundles(old, next)
	if err != nil {
		return planDiffResponse{}, err
	}
	if files == nil {
		files = []openspec.DocumentDiff{}
	}
	return planDiffResponse{From: from, To: to, Files: files}, nil
}
