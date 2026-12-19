package desk

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
)

type workspaceAction struct {
	Task   int32  `json:"task" minimum:"1"`
	Action string `json:"action" enum:"list,editor,start,restart,stop,mac"`
	Run    int64  `json:"run,omitempty"`
	Head   string `json:"head,omitempty"`
	Editor string `json:"editor,omitempty"`
	Base   bool   `json:"base,omitempty"`
}
type workspaceInput struct{ Body workspaceAction }
type workspaceOutput struct{ Body workspaceResponse }
type workspaceResponse struct {
	MacTools    []workspaceEditor `json:"macTools,omitempty"`
	Rows        []workspaceRow    `json:"rows" nullable:"false"`
	Editors     []workspaceEditor `json:"editors" nullable:"false"`
	Preview     bool              `json:"preview"`
	ConfigError bool              `json:"configError"`
}
type workspaceRow struct {
	Run        int64        `json:"run"`
	Part       string       `json:"part"`
	Branch     string       `json:"branch"`
	Head       string       `json:"head"`
	Target     string       `json:"target"`
	TargetHead string       `json:"targetHead"`
	State      previewState `json:"state"`
	Comparison previewState `json:"comparison"`
	Blocked    bool         `json:"blocked"`
}
type previewState struct {
	Status string `json:"status"`
	Port   int    `json:"port,omitempty"`
	Head   string `json:"head,omitempty"`
}

func init() {
	RegisterFeatureAPI("workspace", func(api huma.API, a *App) {
		huma.Register(api, huma.Operation{
			OperationID: "post-workspace", Method: http.MethodPost, Path: "/api/workspace",
			Summary: "Inspect task worktrees, launch an editor or manage local previews (operator only)",
			Errors:  []int{403, 409, 422, 503},
		}, func(ctx context.Context, in *workspaceInput) (*workspaceOutput, error) {
			if !principalFromContext(ctx).IsOperator() {
				return nil, huma.Error403Forbidden("Только для оператора")
			}
			out, err := a.workspace(ctx, in.Body)
			if err != nil {
				return nil, err
			}
			return &workspaceOutput{Body: out}, nil
		})
	})
	RegisterRouteACL(RouteACLRule{Method: http.MethodPost, Path: "/api/workspace", AllowedRoles: []PrincipalRole{RoleOperator}})
}
