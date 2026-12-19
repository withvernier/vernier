package runtime

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
)

type HookBindingFilter struct {
	Task     string
	Part     string
	Worktree string
	RunID    int64
}

type HookBindingItem struct {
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

type HookBindingResponse struct {
	Rev      int64             `json:"rev"`
	Project  string            `json:"project"`
	RepoRoot string            `json:"repo_root,omitempty"`
	Binding  *HookBindingItem  `json:"binding,omitempty"`
	Bindings []HookBindingItem `json:"bindings"`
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

// ReadHookBindings queries only desk_meta.rev, active work_run rows, and task/part allowed_paths
// directly from Postgres without loading letters, OpenSpec JSONB blobs, or invoking Git subprocesses.
func ReadHookBindings(ctx context.Context, q *dbgen.Queries, project, repoRoot string, filter HookBindingFilter) (HookBindingResponse, error) {
	qCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	rev, err := q.GetDeskRev(qCtx)
	if err != nil {
		return HookBindingResponse{}, err
	}

	rows, err := q.HookListActiveBindings(qCtx, dbgen.HookListActiveBindingsParams{
		RunID:      filter.RunID,
		Part:       filter.Part,
		TaskFilter: filter.Task,
	})
	if err != nil {
		return HookBindingResponse{}, err
	}

	bindings := make([]HookBindingItem, 0, len(rows))
	for _, row := range rows {
		paths, err := deskkit.DecodeRunPaths(row.AllowedPaths)
		if err != nil {
			return HookBindingResponse{}, err
		}
		if filter.Worktree != "" && !sameOrChildWorktreePath(row.Root, filter.Worktree) {
			continue
		}
		taskNum := int64(deskkit.RunTaskNumber(row.Number))
		if paths == nil {
			paths = []string{}
		}
		bindings = append(bindings, HookBindingItem{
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

	resp := HookBindingResponse{
		Rev:      rev,
		Project:  project,
		RepoRoot: repoRoot,
		Bindings: bindings,
	}
	if len(bindings) > 0 {
		first := bindings[0]
		resp.Binding = &first
	}
	return resp, nil
}
