package desk

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"slices"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"vernier/internal/desk/dbgen"
	"vernier/internal/gitcheck"
	"vernier/internal/viking"
)

// StateSnapshot is the typed response returned by GET /api/state.
type StateSnapshot struct {
	Projects       []projectEntry                 `json:"projects,omitempty"`
	ProjectID      string                         `json:"projectId,omitempty"`
	RepositoryID   string                         `json:"repositoryId,omitempty"`
	BaseBranch     string                         `json:"base_branch,omitempty"`
	ActiveBranch   string                         `json:"active_branch,omitempty"`
	CheckoutBranch string                         `json:"checkout_branch,omitempty"`
	CheckoutDirty  bool                           `json:"checkout_dirty,omitempty"`
	Merges         []gitcheck.Integration         `json:"merges"`
	Unblocks     map[string]DecisionUnblocks    `json:"unblocks"`
	Risks        map[string]RiskProfile         `json:"risks,omitempty"`
	Project      string                         `json:"project"`
	Data         json.RawMessage                `json:"data"`
	Repos        map[string]gitcheck.Repository `json:"repos"`
	Scope        string                         `json:"scope"`
	MergeOrigin  string                         `json:"mergeOrigin,omitempty"`
}

type revisionOutput struct {
	Body int64
}

type stateOutput struct {
	Body StateSnapshot
}

type actionInput struct {
	Actor string `header:"X-VRN-Actor"`
	Body  Command
}

type actionOutput struct {
	Body actionResult
}

type commandStatusInput struct {
	ID string `path:"id"`
}

type commandStatusOutput struct {
	Body commandRecord
}

type findInput struct {
	Body searchQueryRequest
}

type findOutput struct {
	Body []viking.Hit
}

type searchRawInput struct {
	RawBody []byte
}

type searchOutput struct {
	Status int
	Body   SearchResponse
}

func (a *App) registerMailAPI(api huma.API, host string) {
	a.registerMailCoreAPI(api, host)
	a.registerMailSearchAPI(api)
}

func (a *App) registerMailCoreAPI(api huma.API, host string) {
	huma.Register(api, huma.Operation{
		OperationID: "get-revision",
		Method:      http.MethodGet,
		Path:        "/api/revision",
		Summary:     "Read current desk revision",
		Errors:      []int{http.StatusForbidden, http.StatusInternalServerError},
	}, func(ctx context.Context, _ *struct{}) (*revisionOutput, error) {
		rev, err := dbgen.New(a.db).GetDeskRev(ctx)
		if err != nil {
			return nil, mapAPIError(err)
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
		p := principalFromContext(ctx)
		var state json.RawMessage
		if err := a.db.QueryRow(ctx, stateQuery).Scan(&state); err != nil {
			return nil, mapAPIError(err)
		}
		if !p.IsOperator() {
			var err error
			state, err = filterStateForAgent(state)
			if err != nil {
				return nil, mapAPIError(err)
			}
		}
		state, err := annotatePlanMergeWarnings(state, a.repos)
		if err != nil {
			return nil, mapAPIError(err)
		}
		checkoutBranch, checkoutDirty := a.checkoutStatus(ctx)
		snapshot := StateSnapshot{
			Projects:       a.projectDirectory(host),
			ProjectID:      a.identity.projectID,
			RepositoryID:   a.identity.repositoryID,
			BaseBranch:     a.baseBranch(),
			ActiveBranch:   a.activeBranch(),
			CheckoutBranch: checkoutBranch,
			CheckoutDirty:  checkoutDirty,
			Merges:         a.integrations(ctx, state),
			Unblocks:     computeUnblocks(state),
			Risks:        computeRisksWithPolicy(state, a.loadActivePolicy()),
			Project:      a.project,
			Data:         state,
			Repos:        a.repos,
		}
		if a.project != "" {
			snapshot.MergeOrigin = "http://" + host
		}
		return &stateOutput{Body: snapshot}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:      "post-action",
		Method:           http.MethodPost,
		Path:             "/api/action",
		Summary:          "Execute a desk workflow command",
		MaxBodyBytes:     maxAPIBodyBytes,
		SkipValidateBody: true,
		Errors: []int{
			http.StatusBadRequest,
			http.StatusForbidden,
			http.StatusConflict,
			http.StatusUnprocessableEntity,
			http.StatusInternalServerError,
		},
	}, a.postMailAction)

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
	}, func(ctx context.Context, in *commandStatusInput) (*commandStatusOutput, error) {
		p := principalFromContext(ctx)
		rec, err := a.getCommandRecord(ctx, in.ID)
		if err != nil {
			return nil, mapAPIError(err)
		}
		if !p.IsOperator() && rec.Actor != string(p.Role) {
			return nil, huma.Error403Forbidden("Доступ к чужой команде запрещён.")
		}
		return &commandStatusOutput{Body: rec}, nil
	})
}

func (a *App) postMailAction(ctx context.Context, in *actionInput) (*actionOutput, error) {
	p := principalFromContext(ctx)
	action := strings.TrimSpace(in.Body.Action)
	if !p.IsOperator() {
		if !p.IsAgent() || !agentAllowedActions[action] {
			return nil, huma.Error403Forbidden("Действие доступно только разработчику в Почте.")
		}
	}
	cmdActor := string(p.Role)
	if p.IsOperator() {
		cmdActor = "developer"
	}
	cmdID := in.Body.CommandID
	hashPayload := in.Body
	hashPayload.CommandID = ""
	result, err := executeIdempotent(ctx, a, cmdActor, "action", cmdID, hashPayload, func() (actionResult, bool, error) {
		res, err := a.change(ctx, in.Body)
		return res, false, err
	})
	if err != nil {
		return nil, mapAPIError(err)
	}
	switch {
	case p.IsAgent() && action == "plan" && slices.ContainsFunc(in.Body.Rows, hasRequiredPlanChecks):
		result.Warnings = append(result.Warnings, a.currentPlanMergeWarnings(ctx, result.Task, result.Request)...)
	case action == "receive":
		result.Warnings = append(result.Warnings, a.proposalPlanMergeWarnings(in.Body)...)
	case p.IsOperator() && action == "approve":
		result.Warnings = append(result.Warnings, a.approvedPlanMergeWarnings(ctx, result.Task, in.Body.ID)...)
	case p.IsOperator() && action == "take" && result.Request > 0:
		result.Warnings = append(result.Warnings, a.currentPlanMergeWarnings(ctx, result.Task, result.Request)...)
	}
	return &actionOutput{Body: result}, nil
}

func (a *App) registerMailSearchAPI(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID:  "post-find",
		Method:       http.MethodPost,
		Path:         "/api/find",
		Summary:      "Search knowledge hits (legacy compatibility endpoint)",
		MaxBodyBytes: maxAPIBodyBytes,
		Errors: []int{
			http.StatusBadRequest,
			http.StatusForbidden,
			http.StatusNotImplemented,
			http.StatusServiceUnavailable,
		},
	}, func(ctx context.Context, in *findInput) (*findOutput, error) {
		hits, err := a.findContext(ctx, in.Body.Query)
		if err != nil {
			return nil, mapAPIError(err)
		}
		return &findOutput{Body: hits}, nil
	})

	searchReqSchema := api.OpenAPI().Components.Schemas.Schema(reflect.TypeOf(searchQueryRequest{}), true, "SearchQueryRequest")
	huma.Register(api, huma.Operation{
		OperationID:      "post-search",
		Method:           http.MethodPost,
		Path:             "/api/search",
		Summary:          "Search knowledge with structured diagnostics and Git ref verification",
		MaxBodyBytes:     maxAPIBodyBytes,
		SkipValidateBody: true,
		RequestBody: &huma.RequestBody{
			Required: true,
			Content: map[string]*huma.MediaType{
				"application/json": {
					Schema: searchReqSchema,
				},
			},
		},
		Errors: []int{
			http.StatusBadRequest,
			http.StatusForbidden,
			http.StatusNotImplemented,
			http.StatusServiceUnavailable,
		},
	}, func(ctx context.Context, in *searchRawInput) (*searchOutput, error) {
		resp, code := a.searchRaw(ctx, in.RawBody)
		return &searchOutput{Status: code, Body: resp}, nil
	})
}
