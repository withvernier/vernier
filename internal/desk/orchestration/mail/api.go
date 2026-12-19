package mail

import (
	"context"
	"net/http"
	"slices"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"vernier/internal/desk/core/action"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/transaction"
	"vernier/internal/openspec"
)

// API leaves command execution and idempotency in the host transaction layer.
type API[Record any] struct {
	State             State
	Revision          func(context.Context) (int64, error)
	AgentActions      map[string]bool
	Execute           func(context.Context, string, string, action.Command, action.Command) (transaction.Result, error)
	Warnings          func() PlanWarnings
	HasRequiredChecks func(action.Criteria) bool
	Lookup            func(context.Context, string) (Record, string, error)
}

type revisionOutput struct {
	Body int64
}

type stateOutput struct {
	Body StateSnapshot
}

type actionInput struct {
	Actor string `header:"X-VRN-Actor"`
	Body  action.Command
}

type actionOutput[Result any] struct {
	Body Result
}

type commandStatusInput struct {
	ID string `path:"id"`
}

type commandStatusOutput[Record any] struct {
	Body Record
}

func (a API[Record]) Register(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "get-revision",
		Method:      http.MethodGet,
		Path:        "/api/revision",
		Summary:     "Read current desk revision",
		Errors:      []int{http.StatusForbidden, http.StatusInternalServerError},
	}, func(ctx context.Context, _ *struct{}) (*revisionOutput, error) {
		rev, err := a.Revision(ctx)
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		return &revisionOutput{Body: rev}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-state",
		Method:      http.MethodGet,
		Path:        "/api/state",
		Summary:     "Read current desk state snapshot",
		Errors:      []int{http.StatusForbidden, http.StatusInternalServerError},
	}, func(ctx context.Context, _ *struct{}) (*stateOutput, error) {
		snapshot, err := a.State.Snapshot(ctx)
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		return &stateOutput{Body: snapshot}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:      "post-action",
		Method:           http.MethodPost,
		Path:             "/api/action",
		Summary:          "Execute a desk workflow command",
		MaxBodyBytes:     deskkit.MaxAPIBodyBytes,
		SkipValidateBody: true,
		Errors: []int{
			http.StatusBadRequest,
			http.StatusForbidden,
			http.StatusConflict,
			http.StatusUnprocessableEntity,
			http.StatusInternalServerError,
		},
	}, func(ctx context.Context, in *actionInput) (*actionOutput[transaction.Result], error) {
		p := deskkit.PrincipalFromContext(ctx)
		if !p.IsOperator() && (!p.IsAgent() || !a.AgentActions[strings.TrimSpace(in.Body.Action)]) {
			return nil, huma.Error403Forbidden("Действие доступно только разработчику в Почте.")
		}
		result, err := a.apply(ctx, p, in.Body)
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		return &actionOutput[transaction.Result]{Body: result}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-command-status",
		Method:      http.MethodGet,
		Path:        "/api/commands/{id}",
		Summary:     "Inspect status and saved outcome of an idempotent command",
		Errors: []int{
			http.StatusBadRequest,
			http.StatusForbidden,
			http.StatusNotFound,
			http.StatusInternalServerError,
		},
	}, func(ctx context.Context, in *commandStatusInput) (*commandStatusOutput[Record], error) {
		p := deskkit.PrincipalFromContext(ctx)
		rec, actor, err := a.Lookup(ctx, in.ID)
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		if !p.IsOperator() && actor != string(p.Role) {
			return nil, huma.Error403Forbidden("Доступ к чужой команде запрещён.")
		}
		return &commandStatusOutput[Record]{Body: rec}, nil
	})
}

type PlanWarnings interface {
	ProposalPlanMergeWarnings(action.Command) []openspec.PlanPreflightWarning
	ApprovedPlanMergeWarnings(context.Context, string, int64) []openspec.PlanPreflightWarning
	CurrentPlanMergeWarnings(context.Context, string, int64) []openspec.PlanPreflightWarning
}

func (a API[Record]) apply(ctx context.Context, p deskkit.Principal, body action.Command) (transaction.Result, error) {
	op := strings.TrimSpace(body.Action)
	payload := body
	payload.CommandID = ""
	result, err := a.Execute(ctx, p.CommandActor(), body.CommandID, payload, body)
	if err != nil {
		return transaction.Result{}, err
	}
	switch {
	case p.IsAgent() && op == "plan" && slices.ContainsFunc(body.Rows, a.HasRequiredChecks):
		result.Warnings = append(result.Warnings, a.Warnings().CurrentPlanMergeWarnings(ctx, result.Task, result.Request)...)
	case op == "receive":
		result.Warnings = append(result.Warnings, a.Warnings().ProposalPlanMergeWarnings(body)...)
	case p.IsOperator() && op == "approve":
		result.Warnings = append(result.Warnings, a.Warnings().ApprovedPlanMergeWarnings(ctx, result.Task, body.ID)...)
	case p.IsOperator() && op == "take" && result.Request > 0:
		result.Warnings = append(result.Warnings, a.Warnings().CurrentPlanMergeWarnings(ctx, result.Task, result.Request)...)
	}
	return result, nil
}
