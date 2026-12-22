package runtime

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
)

type hookBindingInput struct {
	Task       string `query:"task"`
	Part       string `query:"part"`
	Worktree   string `query:"worktree"`
	Run        string `query:"run"`
	authHeader string
}

func (i *hookBindingInput) Resolve(ctx huma.Context) []error {
	i.authHeader = ctx.Header("Authorization")
	return nil
}

type hookBindingOutput struct {
	Body HookBindingResponse
}

// HookAPIOptions configures optional behavior for RegisterHookAPI.
type HookAPIOptions struct {
	Lease HookLeaseConfig
}

func RegisterHookAPI(api huma.API, q *dbgen.Queries, project string, repoRoot func() string, opts ...HookAPIOptions) {
	var apiOpts HookAPIOptions
	if len(opts) > 0 {
		apiOpts = opts[0]
	}
	huma.Register(api, huma.Operation{
		OperationID: "get-hook-binding",
		Method:      http.MethodGet,
		Path:        "/api/hook/binding",
		Summary:     "Read active work_run hook bindings, allowed_paths, and taint state",
		Errors: []int{
			http.StatusBadRequest,
			http.StatusForbidden,
			http.StatusInternalServerError,
		},
	}, func(ctx context.Context, in *hookBindingInput) (*hookBindingOutput, error) {
		filter := HookBindingFilter{
			Task:     strings.TrimSpace(in.Task),
			Part:     strings.TrimSpace(in.Part),
			Worktree: strings.TrimSpace(in.Worktree),
		}
		if runRaw := strings.TrimSpace(in.Run); runRaw != "" {
			runID, err := strconv.ParseInt(runRaw, 10, 64)
			if err != nil || runID <= 0 {
				return nil, huma.Error400BadRequest("Некорректный параметр run.")
			}
			filter.RunID = runID
		}

		resp, err := ReadHookBindings(ctx, q, project, repoRoot(), filter)
		if err != nil {
			return nil, huma.Error500InternalServerError(deskkit.InternalAPIErrorMessage)
		}
		AttachPolicyLease(&resp, resolveEffectiveHookLeaseConfig(ctx, apiOpts.Lease, extractBearerToken(in.authHeader)))
		return &hookBindingOutput{Body: resp}, nil
	})
}
