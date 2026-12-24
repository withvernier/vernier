package desk

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/projection"
	"vernier/internal/desk/reviewpolicy"
)

type actionabilityInput struct {
	Repo          string `query:"repo" doc:"Repository key. Omit to include all repositories in this Desk"`
	Group         string `query:"group" enum:"mine,other,past" doc:"Filter items by group"`
	IncludeClosed bool   `query:"include_closed" doc:"Include history when no group is selected"`
	Offset        int    `query:"offset" minimum:"0" doc:"Number of matching items to skip"`
	Limit         int    `query:"limit" minimum:"0" doc:"Page size. Omit or use zero for 50"`
}

type actionabilityResponse struct {
	Items  []projection.TaskActionability `json:"items"`
	Counts projection.ActionabilityCounts `json:"counts" doc:"Totals across all groups in the repository scope before filtering the page"`
	Rev    int64                          `json:"rev"`
}

type actionabilityOutput struct {
	Body actionabilityResponse
}

func registerActionabilityAPI(api huma.API, a *App) {
	huma.Register(api, huma.Operation{
		OperationID: "get-actionability",
		Method:      http.MethodGet,
		Path:        "/api/actionability",
		Summary:     "List task actionability and exact group totals at one Desk revision",
		Errors:      []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusInternalServerError},
	}, func(ctx context.Context, in *actionabilityInput) (*actionabilityOutput, error) {
		if a.db == nil {
			return nil, huma.Error500InternalServerError(internalAPIErrorMessage)
		}
		result, err := a.readActionability(ctx, projection.ActionabilityListOptions{
			Repo: in.Repo, Group: projection.ActionabilityGroup(in.Group),
			IncludeClosed: in.IncludeClosed, Offset: in.Offset, Limit: in.Limit,
		})
		if err != nil {
			return nil, mapAPIError(err)
		}
		return &actionabilityOutput{Body: result}, nil
	})
}

func (a *App) readActionability(ctx context.Context, opts projection.ActionabilityListOptions) (actionabilityResponse, error) {
	var result actionabilityResponse
	opts.TaskPrefixForRepo = a.actionabilityTaskPrefix
	// The revision read and loader must share the same MVCC snapshot.
	err := pgx.BeginTxFunc(ctx, a.db, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		q := dbgen.New(tx)
		rev, err := q.GetDeskRev(ctx)
		if err != nil {
			return err
		}
		opts.Viewer, err = actionabilityViewer(ctx, q)
		if err != nil {
			return err
		}
		page, err := projection.LoadTaskActionability(ctx, tx, opts)
		if err != nil {
			return err
		}
		result = actionabilityResponse{Items: page.Tasks, Counts: page.Counts, Rev: rev}
		return nil
	})
	return result, err
}

func (a *App) actionabilityTaskPrefix(repoKey string) string {
	if repoKey == "" {
		repoKey = a.project
	}
	repo, ok := a.repos[repoKey]
	if !ok || repo.Path == "" {
		return ""
	}
	return reviewpolicy.LoadRepoPolicyForBranch(repo.Path, repo.Branch).EffectiveTaskPrefix()
}

func actionabilityViewer(ctx context.Context, q *dbgen.Queries) (string, error) {
	p := principalFromContext(ctx)
	id := strings.TrimSpace(p.ActorID)
	if p.CanReviewOrMerge() {
		if id == "" {
			return "local", nil
		}
		return id, nil
	}
	if !p.IsAgent() || id == "" {
		return "", nil
	}
	// An agent token can belong to a human. It only acts as a viewer of
	// assigned work when its actor is an active agent.
	actor, err := q.IdentityGetActor(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if actor.Kind == "agent" && actor.DisabledAt == nil {
		return id, nil
	}
	return "", nil
}
