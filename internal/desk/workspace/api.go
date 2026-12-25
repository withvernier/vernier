package workspace

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"vernier/internal/desk/deskkit"
)

// Keep the schema names used by existing Huma clients.
type Action = workspaceAction
type Response = workspaceResponse
type workspaceAction struct {
	Task   int32  `json:"task" minimum:"1"`
	Action string `json:"action" enum:"list,editor,start,restart,stop,mac"`
	Run    int64  `json:"run,omitempty"`
	Head   string `json:"head,omitempty"`
	Editor string `json:"editor,omitempty"`
	File   string `json:"file,omitempty"`
	Line   int    `json:"line,omitempty" minimum:"0"`
	Base   bool   `json:"base,omitempty"`
}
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
	HoldActive bool         `json:"holdActive,omitempty"`
}
type previewState struct {
	Status string `json:"status"`
	Port   int    `json:"port,omitempty"`
	Head   string `json:"head,omitempty"`
}

type workspaceInput struct{ Body Action }
type workspaceOutput struct{ Body Response }

func RegisterAPI(api huma.API, exec func(context.Context, Action) (Response, error)) {
	huma.Register(api, huma.Operation{
		OperationID: "post-workspace", Method: http.MethodPost, Path: "/api/workspace",
		Summary: "Inspect task worktrees, launch an editor or manage local previews (operator only)",
		Errors:  []int{403, 409, 422, 503},
	}, func(ctx context.Context, in *workspaceInput) (*workspaceOutput, error) {
		out, err := exec(ctx, in.Body)
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		return &workspaceOutput{Body: out}, nil
	})
}
