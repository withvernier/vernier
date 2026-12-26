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

// CommandExecutor delegates revision reads, idempotent action execution and plan warning lookup to the host layer.
type CommandExecutor[Record any] interface {
	Revision(ctx context.Context) (int64, error)
	Execute(ctx context.Context, actor, commandID string, payload, body action.Command) (transaction.Result, error)
	Lookup(ctx context.Context, id string) (Record, string, error)
	PlanWarnings() PlanWarnings
	HasRequiredChecks(action.Criteria) bool
}

// API leaves command execution and idempotency in the host transaction layer.
type API[Record any] struct {
	State        State
	Detail       StateDetailSource
	AgentActions map[string]bool
	Commands     CommandExecutor[Record]
}

type revisionOutput struct {
	Body int64
}

type stateInput struct {
	Mode              string `query:"mode" enum:"full,summary" default:"full" required:"false" doc:"Payload mode: full (default) or summary"`
	ClosedLimit       int    `query:"closed_limit" default:"-1" required:"false" doc:"Limit closed tasks (-1 = all, 0 = omit closed, N > 0 = latest N closed)"`
	IncludeSources    bool   `query:"include_sources" required:"false" doc:"Include sources array (default true in full mode, false in summary mode)"`
	hasIncludeSources bool
}

func (in *stateInput) Resolve(ctx huma.Context) []error {
	in.hasIncludeSources = strings.TrimSpace(ctx.Query("include_sources")) != ""
	return nil
}

func (in *stateInput) options() StateOptions {
	mode := strings.TrimSpace(in.Mode)
	if mode == "" {
		mode = "full"
	}
	includeSources := mode != "summary"
	if in.hasIncludeSources {
		includeSources = in.IncludeSources
	}
	return StateOptions{
		Mode:           mode,
		ClosedLimit:    in.ClosedLimit,
		IncludeSources: includeSources,
	}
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
		rev, err := a.Commands.Revision(ctx)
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
	}, func(ctx context.Context, in *stateInput) (*stateOutput, error) {
		snapshot, err := a.State.SnapshotWithOptions(ctx, in.options())
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		return &stateOutput{Body: snapshot}, nil
	})

	a.registerDetailAPI(api)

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
		op := strings.TrimSpace(in.Body.Action)
		if !p.IsOperator() && (!p.IsAgent() || !a.AgentActions[op]) {
			return nil, huma.Error403Forbidden("Действие доступно только разработчику в Почте.")
		}
		if p.IsOperator() {
			if p.IsViewer() {
				return nil, huma.Error403Forbidden("Роль viewer не допускает изменение состояния.")
			}
			if isReviewOrDecisionAction(op) && !p.CanReviewOrMerge() {
				return nil, huma.Error403Forbidden("Для решений и приёмки требуется роль maintainer или admin.")
			}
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
		rec, actor, err := a.Commands.Lookup(ctx, in.ID)
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		if !p.IsOperator() && actor != p.CommandActor() && actor != string(p.Role) {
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
	result, err := a.Commands.Execute(ctx, p.CommandActor(), body.CommandID, payload, body)
	if err != nil {
		return transaction.Result{}, err
	}
	switch {
	case p.IsAgent() && op == "plan" && slices.ContainsFunc(body.Rows, a.Commands.HasRequiredChecks):
		result.Warnings = append(result.Warnings, a.Commands.PlanWarnings().CurrentPlanMergeWarnings(ctx, result.Task, result.Request)...)
	case op == "receive":
		result.Warnings = append(result.Warnings, a.Commands.PlanWarnings().ProposalPlanMergeWarnings(body)...)
	case p.IsOperator() && op == "approve":
		result.Warnings = append(result.Warnings, a.Commands.PlanWarnings().ApprovedPlanMergeWarnings(ctx, result.Task, body.ID)...)
	case p.IsOperator() && op == "take" && result.Request > 0:
		result.Warnings = append(result.Warnings, a.Commands.PlanWarnings().CurrentPlanMergeWarnings(ctx, result.Task, result.Request)...)
	}
	return result, nil
}

func isReviewOrDecisionAction(op string) bool {
	switch op {
	case "approve", "return", "return_merge", "decide", "decide_critical",
		"answer", "take", "link", "dismiss", "endorse_run", "verify",
		"request_sync", "close_task", "hold_enter", "hold_release":
		return true
	default:
		return false
	}
}
