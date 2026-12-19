package agentcli

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"time"

	"vernier/internal/agentcli/workflow"
	"vernier/internal/hook"
	"vernier/internal/security"
)

var errHookBindingEndpointNotFound = errors.New("hook binding endpoint not found")

// The binding and legacy state endpoints use the same taint fields.
type hookTaintWire struct {
	Tainted         bool       `json:"tainted"`
	TaintSource     string     `json:"taint_source"`
	TaintedAt       *time.Time `json:"tainted_at"`
	TaintEndorsedAt *time.Time `json:"taint_endorsed_at"`
	TaintEndorsedBy string     `json:"taint_endorsed_by"`
}

func (w hookTaintWire) state() security.TaintState {
	return security.TaintState{
		Tainted:    w.Tainted,
		Source:     w.TaintSource,
		TaintedAt:  w.TaintedAt,
		EndorsedAt: w.TaintEndorsedAt,
		EndorsedBy: w.TaintEndorsedBy,
	}
}

type hookBindingItemWire struct {
	RunID        int64    `json:"run_id"`
	TaskID       string   `json:"task_id"`
	TaskKey      string   `json:"task_key"`
	TaskNumber   int64    `json:"task_number"`
	Part         string   `json:"part"`
	Plan         int64    `json:"plan"`
	Phase        string   `json:"phase"`
	Verdict      string   `json:"verdict"`
	PartState    string   `json:"part_state"`
	AllowedPaths []string `json:"allowed_paths"`
	hookTaintWire
	WorktreePath string `json:"worktree_path"`
	Branch       string `json:"branch"`
	BaseSHA      string `json:"base_sha"`
	Holder       string `json:"holder"`
}

type hookBindingResponseWire struct {
	Rev      int64                 `json:"rev"`
	Project  string                `json:"project"`
	RepoRoot string                `json:"repo_root"`
	Binding  *hookBindingItemWire  `json:"binding"`
	Bindings []hookBindingItemWire `json:"bindings"`
}

type hookRunQuery struct {
	workDir, task, part, holder string
	run                         int64
}

// An explicit run replaces the checkout filter, never the part filter.
func (q hookRunQuery) matches(id int64, part, root string) bool {
	if q.run > 0 && id != q.run || q.part != "" && part != q.part {
		return false
	}
	return q.run != 0 || q.workDir == "" || workflow.SameOrChildPath(root, q.workDir)
}

func (q hookRunQuery) missing() error {
	if q.task != "" {
		return fmt.Errorf("активный запуск для %s не найден", q.task)
	}
	return errors.New("активный запуск не найден")
}

func (c client) readHookBinding(ctx context.Context, query hookRunQuery) (hookBindingResponseWire, error) {
	q := url.Values{}
	if query.task != "" {
		q.Set("task", query.task)
	}
	if query.run > 0 {
		q.Set("run", strconv.FormatInt(query.run, 10))
	}
	if query.part != "" {
		q.Set("part", query.part)
	}
	if query.run == 0 && query.workDir != "" {
		q.Set("worktree", query.workDir)
	}
	target := c.origin + "/api/hook/binding"
	if encoded := q.Encode(); encoded != "" {
		target += "?" + encoded
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return hookBindingResponseWire{}, err
	}
	c.applyHeaders(req)
	res, err := c.http.Do(req)
	if err != nil {
		return hookBindingResponseWire{}, err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotFound {
		return hookBindingResponseWire{}, errHookBindingEndpointNotFound
	}
	if res.StatusCode >= 500 {
		return hookBindingResponseWire{}, fmt.Errorf("%w: HTTP %d", errTemporary, res.StatusCode)
	}
	if res.StatusCode != http.StatusOK {
		return hookBindingResponseWire{}, fmt.Errorf("GET /api/hook/binding: HTTP %d", res.StatusCode)
	}
	const limit = 4 << 20
	raw, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return hookBindingResponseWire{}, fmt.Errorf("%w: %w", errTemporary, err)
	}
	var out hookBindingResponseWire
	if len(raw) > limit || json.Unmarshal(raw, &out) != nil {
		return hookBindingResponseWire{}, errors.New("не удалось прочитать ответ Vernier")
	}
	if out.Rev < 1 {
		return hookBindingResponseWire{}, errors.New("нет версии снимка Vernier")
	}
	return out, nil
}

func (c client) readHookStateWithTaint(ctx context.Context) (state, map[int64]security.TaintState, error) {
	var raw json.RawMessage
	if err := c.exchange(ctx, nil, &raw); err != nil {
		return state{}, nil, err
	}
	var s state
	if err := json.Unmarshal(raw, &s); err != nil {
		return state{}, nil, errors.New("не удалось прочитать ответ Vernier")
	}
	if s.Data.Rev < 1 {
		return state{}, nil, errors.New("нет версии снимка Vernier")
	}
	s.filterCriticalLinks()

	var taintDoc struct {
		Data struct {
			Tasks []struct {
				Runs []struct {
					ID int64 `json:"id"`
					hookTaintWire
				} `json:"runs"`
			} `json:"tasks"`
		} `json:"data"`
	}
	taintByRun := make(map[int64]security.TaintState)
	if err := json.Unmarshal(raw, &taintDoc); err == nil {
		for _, t := range taintDoc.Data.Tasks {
			for _, u := range t.Runs {
				taintByRun[u.ID] = u.hookTaintWire.state()
			}
		}
	}
	return s, taintByRun, nil
}

func (c client) resolveHookRunWithTaint(ctx context.Context, workDir, taskFlag, partFlag, holderFlag string, runFlag int64) (*hookRunBinding, state, map[int64]security.TaintState, error, error) {
	query := hookRunQuery{workDir: workDir, task: taskFlag, part: partFlag, holder: holderFlag, run: runFlag}
	resp, err := c.readHookBinding(ctx, query)
	if errors.Is(err, errHookBindingEndpointNotFound) {
		s, taints, err := c.readHookStateWithTaint(ctx)
		if err != nil {
			return nil, state{}, nil, err, nil
		}
		matched, runErr := query.fromState(ctx, s)
		return matched, s, taints, nil, runErr
	}
	if err != nil {
		return nil, state{}, nil, err, nil
	}

	var s state
	s.Project = resp.Project
	s.Data.Rev = resp.Rev
	if resp.Project != "" && resp.RepoRoot != "" {
		s.Repos = map[string]struct{ Path, Branch string }{
			resp.Project: {Path: resp.RepoRoot},
		}
	}

	candidates := resp.Bindings
	if len(candidates) == 0 && resp.Binding != nil {
		candidates = []hookBindingItemWire{*resp.Binding}
	}

	var matched *hookBindingItemWire
	taintByRun := make(map[int64]security.TaintState, len(candidates))
	for i := range candidates {
		item := &candidates[i]
		taintByRun[item.RunID] = item.hookTaintWire.state()
		if matched != nil || taskFlag != "" && item.TaskKey != taskFlag && item.TaskID != taskFlag {
			continue
		}
		if query.matches(item.RunID, item.Part, item.WorktreePath) {
			matched = item
		}
	}
	if matched == nil {
		return nil, s, taintByRun, nil, query.missing()
	}

	verdict := matched.Verdict
	partState := matched.PartState
	if verdict == "" && partState == "" {
		switch hook.Phase(matched.Phase) {
		case hook.PhaseSpec:
			verdict = ""
		case hook.PhaseReview:
			verdict = "approve"
			partState = "review"
		default:
			verdict = "approve"
		}
	}
	s.Data.Tasks = []task{{
		ID:      matched.TaskID,
		Number:  matched.TaskNumber,
		Verdict: verdict,
		Plan:    matched.Plan,
		Parts: []part{{
			Key:   matched.Part,
			State: partState,
			Paths: matched.AllowedPaths,
		}},
	}}

	key := matched.TaskKey
	if key == "" && matched.TaskNumber > 0 {
		key = fmt.Sprintf("VRN-%d", matched.TaskNumber)
	}
	bound := query.resolveCheckout(ctx, resp.RepoRoot, hookRunBinding{
		Rev: resp.Rev, Repo: resp.Project, TaskID: matched.TaskID, TaskKey: key,
		Plan: int(matched.Plan), Part: matched.Part, RunID: matched.RunID,
		Root: matched.WorktreePath, Branch: matched.Branch, HeadSHA: matched.BaseSHA, Holder: matched.Holder,
	})
	return bound, s, taintByRun, nil, nil
}

func (q hookRunQuery) fromState(ctx context.Context, s state) (*hookRunBinding, error) {
	tasks := s.Data.Tasks
	// Legacy state resolves task keys through the same lookup used by the CLI.
	if q.task != "" {
		t, err := s.lookup(q.task)
		if err != nil {
			return nil, err
		}
		tasks = []task{t}
	}
	for i := range tasks {
		t := &tasks[i]
		for _, run := range t.Runs {
			if !q.matches(run.ID, run.Part, run.Root) {
				continue
			}
			return q.resolveCheckout(ctx, s.Repos[s.Project].Path, hookRunBinding{
				Rev: s.Data.Rev, Repo: s.Project, TaskID: t.ID, TaskKey: t.key(),
				Plan: int(run.Plan), Part: run.Part, RunID: run.ID,
				Root: run.Root, Branch: run.Branch, HeadSHA: run.Base, Holder: run.Holder,
			}), nil
		}
	}
	return nil, q.missing()
}

// Keep the recorded checkout when the local Git inspection fails.
func (q hookRunQuery) resolveCheckout(ctx context.Context, repoRoot string, bound hookRunBinding) *hookRunBinding {
	dir := q.workDir
	if dir == "" {
		dir = bound.Root
	} else if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		dir = bound.Root
	}
	bound.Holder = cmp.Or(q.holder, bound.Holder)
	if info, err := workflow.InspectCheckout(ctx, cmp.Or(repoRoot, bound.Root), dir); err == nil {
		root, _ := info["root"].(string)
		branch, _ := info["branch"].(string)
		head, _ := info["head"].(string)
		bound.Root = cmp.Or(root, bound.Root)
		bound.Branch = cmp.Or(branch, bound.Branch)
		bound.HeadSHA = cmp.Or(head, bound.HeadSHA)
	}
	return &bound
}

func resolveRunPhaseAndPaths(s state, bound *hookRunBinding) (hook.Phase, []string) {
	phase := hook.PhaseImplement
	var allowedPaths []string
	if bound == nil {
		return phase, nil
	}
	for i := range s.Data.Tasks {
		t := &s.Data.Tasks[i]
		if t.ID != bound.TaskID {
			continue
		}
		if t.Verdict != "approve" {
			phase = hook.PhaseSpec
		}
		for _, p := range t.Parts {
			if p.Key == bound.Part {
				allowedPaths = p.Paths
				if t.Verdict == "approve" && p.State == "review" {
					phase = hook.PhaseReview
				}
				break
			}
		}
		break
	}
	return phase, allowedPaths
}
