package desk

import (
	"context"
	"fmt"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"vernier/internal/desk/dbgen"
)

type hookBindingFilter struct {
	Task     string
	Part     string
	Worktree string
	RunID    int64
}

type hookBindingItem struct {
	RunID           int64      `json:"run_id"`
	TaskID          string     `json:"task_id"`
	TaskKey         string     `json:"task_key"`
	TaskNumber      int64      `json:"task_number"`
	Part            string     `json:"part"`
	Plan            int64      `json:"plan"`
	Phase           string     `json:"phase"`
	Verdict         string     `json:"verdict,omitempty"`
	PartState       string     `json:"part_state,omitempty"`
	AllowedPaths    []string   `json:"allowed_paths"`
	Tainted         bool       `json:"tainted"`
	TaintSource     string     `json:"taint_source,omitempty"`
	TaintedAt       *time.Time `json:"tainted_at,omitempty"`
	TaintEndorsedAt *time.Time `json:"taint_endorsed_at,omitempty"`
	TaintEndorsedBy string     `json:"taint_endorsed_by,omitempty"`
	WorktreePath    string     `json:"worktree_path"`
	Branch          string     `json:"branch"`
	BaseSHA         string     `json:"base_sha"`
	Holder          string     `json:"holder,omitempty"`
	SessionMode     string     `json:"session_mode"`
	WaveID          string     `json:"wave_id,omitempty"`
	ParentRunID     *int64     `json:"parent_run_id,omitempty"`
}

type hookBindingResponse struct {
	Rev      int64             `json:"rev"`
	Project  string            `json:"project"`
	RepoRoot string            `json:"repo_root,omitempty"`
	Binding  *hookBindingItem  `json:"binding,omitempty"`
	Bindings []hookBindingItem `json:"bindings"`
}

func hookBindingPhase(verdict, partState string) string {
	if verdict != "approve" {
		return "spec"
	}
	if partState == "review" {
		return "review"
	}
	return "implement"
}

func sameOrChildWorktreePath(base, candidate string) bool {
	if base == "" || candidate == "" {
		return false
	}
	norm := func(p string) string {
		if abs, err := filepath.Abs(p); err == nil {
			p = abs
		}
		if resolved, err := filepath.EvalSymlinks(p); err == nil {
			p = resolved
		}
		return filepath.Clean(p)
	}
	b := norm(base)
	c := norm(candidate)
	if b == c {
		return true
	}
	return strings.HasPrefix(c, b+string(filepath.Separator))
}

type hookBindingInput struct {
	Task     string `query:"task"`
	Part     string `query:"part"`
	Worktree string `query:"worktree"`
	Run      string `query:"run"`
}

type hookBindingOutput struct {
	Body hookBindingResponse
}

func (a *App) registerHookAPI(api huma.API) {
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
		p := principalFromContext(ctx)
		if !p.IsOperator() && !p.IsAgent() {
			return nil, huma.Error403Forbidden("Доступ к привязке запуска запрещён.")
		}

		filter := hookBindingFilter{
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

		resp, err := a.readHookBindings(ctx, filter)
		if err != nil {
			return nil, huma.Error500InternalServerError(internalAPIErrorMessage)
		}
		return &hookBindingOutput{Body: resp}, nil
	})
}

// readHookBindings queries only desk_meta.rev, active work_run rows, and task/part allowed_paths
// directly from Postgres without loading letters, OpenSpec JSONB blobs, or invoking Git subprocesses.
func (a *App) readHookBindings(ctx context.Context, filter hookBindingFilter) (hookBindingResponse, error) {
	qCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	q := dbgen.New(a.db)
	rev, err := q.GetDeskRev(qCtx)
	if err != nil {
		return hookBindingResponse{}, err
	}

	rows, err := q.HookListActiveBindings(qCtx, dbgen.HookListActiveBindingsParams{
		RunID:      filter.RunID,
		Part:       filter.Part,
		TaskFilter: filter.Task,
	})
	if err != nil {
		return hookBindingResponse{}, err
	}

	bindings := make([]hookBindingItem, 0, len(rows))
	for _, row := range rows {
		paths, err := decodeRunPaths(row.AllowedPaths)
		if err != nil {
			return hookBindingResponse{}, err
		}
		if filter.Worktree != "" && !sameOrChildWorktreePath(row.Root, filter.Worktree) {
			continue
		}
		taskNum := int64(runTaskNumber(row.Number))
		if paths == nil {
			paths = []string{}
		}
		bindings = append(bindings, hookBindingItem{
			RunID:           row.ID,
			TaskID:          row.TaskID,
			TaskKey:         fmt.Sprintf("VRN-%d", taskNum),
			TaskNumber:      taskNum,
			Part:            row.Part,
			Plan:            int64(row.PlanRev),
			Phase:           hookBindingPhase(row.Verdict, row.PartState),
			Verdict:         row.Verdict,
			PartState:       row.PartState,
			AllowedPaths:    paths,
			Tainted:         row.Tainted,
			TaintSource:     row.TaintSource,
			TaintedAt:       row.TaintedAt,
			TaintEndorsedAt: row.TaintEndorsedAt,
			TaintEndorsedBy: row.TaintEndorsedBy,
			WorktreePath:    row.Root,
			Branch:          row.Branch,
			BaseSHA:         row.BaseSha,
			Holder:          row.Holder,
			SessionMode:     row.SessionMode,
			WaveID:          row.WaveID,
			ParentRunID:     row.ParentRunID,
		})
	}

	var repoRoot string
	if a.project != "" {
		if repo, ok := a.repos[a.project]; ok {
			repoRoot = repo.Path
		}
	}

	resp := hookBindingResponse{
		Rev:      rev,
		Project:  a.project,
		RepoRoot: repoRoot,
		Bindings: bindings,
	}
	if len(bindings) > 0 {
		first := bindings[0]
		resp.Binding = &first
	}
	return resp, nil
}
