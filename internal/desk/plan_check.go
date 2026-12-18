package desk

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/gitcheck"
	"vernier/internal/openspec"
)

type planCheckInput struct {
	ID   int64  `path:"id" minimum:"1"`
	Plan int    `query:"plan" minimum:"1" required:"true"`
	Part int    `query:"part" minimum:"1" required:"true"`
	Base string `query:"base" required:"true"`
	SHA  string `query:"sha" required:"true"`
	Ref  string `query:"ref" required:"true"`
}
type planCheckOutput struct {
	Body gitcheck.PlanCheck
}

func (a *App) registerPlanCheck(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "check-prepared-commit", Method: http.MethodGet, Path: "/api/plan-check/{id}",
		Summary: "Compare an explicit commit with one part of the current plan",
	}, func(ctx context.Context, in *planCheckInput) (*planCheckOutput, error) {
		ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		report, err := a.checkPreparedCommit(ctx, in)
		if err != nil {
			return nil, mapAPIError(err)
		}
		return &planCheckOutput{Body: report}, nil
	})
}

func (a *App) checkPreparedCommit(ctx context.Context, in *planCheckInput) (gitcheck.PlanCheck, error) {
	var empty gitcheck.PlanCheck
	var body string
	var bundle openspec.Bundle
	var branch string
	repo, ok := a.repos[a.project]
	if !ok || repo.Key != a.project || a.project == "" {
		return empty, huma.Error404NotFound("Проект недоступен.")
	}
	row, err := dbgen.New(a.db).PlanCheckGetPendingSubmission(ctx, dbgen.PlanCheckGetPendingSubmissionParams{
		Repo:        a.project,
		ID:          in.ID,
		PlanRev:     int32(in.Plan),
		ArtifactRef: in.Ref,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return empty, huma.Error404NotFound("Обновите план и повторите сверку.")
	}
	if err != nil {
		return empty, err
	}
	body = row.Body
	branch = row.Branch
	if len(row.Bundle) > 0 {
		if err := json.Unmarshal(row.Bundle, &bundle); err != nil {
			return empty, err
		}
	}
	var rows []Criteria
	if json.Unmarshal([]byte(body), &rows) != nil || in.Part < 1 || in.Part > len(rows) || strings.TrimSpace(branch) == "" {
		return empty, problem("Проверьте версию плана и номер критерия.")
	}
	repo.Branch = strings.TrimSpace(branch)
	files := map[string]string{}
	dir := ""
	if bundle.Change != "" {
		dir = "openspec/changes/" + bundle.Change + "/specs"
		for _, file := range bundle.Files {
			files[file.Path] = file.Body
		}
	}
	report, err := repo.CheckPlan(ctx, in.Base, in.SHA, rows[in.Part-1].Paths, dir, files)
	if err != nil {
		return empty, problem("Проверьте полные SHA базы и коммита, их доступность и порядок в истории Git.")
	}
	return report, nil
}
