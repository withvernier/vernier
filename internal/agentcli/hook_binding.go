package agentcli

import (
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

	"vernier/internal/hook"
	"vernier/internal/security"
)

var errHookBindingEndpointNotFound = errors.New("hook binding endpoint not found")

type hookBindingItemWire struct {
	RunID           int64      `json:"run_id"`
	TaskID          string     `json:"task_id"`
	TaskKey         string     `json:"task_key"`
	TaskNumber      int64      `json:"task_number"`
	Part            string     `json:"part"`
	Plan            int64      `json:"plan"`
	Phase           string     `json:"phase"`
	Verdict         string     `json:"verdict"`
	PartState       string     `json:"part_state"`
	AllowedPaths    []string   `json:"allowed_paths"`
	Tainted         bool       `json:"tainted"`
	TaintSource     string     `json:"taint_source"`
	TaintedAt       *time.Time `json:"tainted_at"`
	TaintEndorsedAt *time.Time `json:"taint_endorsed_at"`
	TaintEndorsedBy string     `json:"taint_endorsed_by"`
	WorktreePath    string     `json:"worktree_path"`
	Branch          string     `json:"branch"`
	BaseSHA         string     `json:"base_sha"`
	Holder          string     `json:"holder"`
}

type hookBindingResponseWire struct {
	Rev      int64                 `json:"rev"`
	Project  string                `json:"project"`
	RepoRoot string                `json:"repo_root"`
	Binding  *hookBindingItemWire  `json:"binding"`
	Bindings []hookBindingItemWire `json:"bindings"`
}

func (c client) readHookBinding(ctx context.Context, workDir, taskFlag, partFlag string, runFlag int64) (hookBindingResponseWire, error) {
	q := url.Values{}
	if taskFlag != "" {
		q.Set("task", taskFlag)
	}
	if runFlag > 0 {
		q.Set("run", strconv.FormatInt(runFlag, 10))
	}
	if partFlag != "" {
		q.Set("part", partFlag)
	}
	if runFlag == 0 && workDir != "" {
		q.Set("worktree", workDir)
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
					ID              int64      `json:"id"`
					Tainted         bool       `json:"tainted"`
					TaintSource     string     `json:"taint_source"`
					TaintedAt       *time.Time `json:"tainted_at"`
					TaintEndorsedAt *time.Time `json:"taint_endorsed_at"`
					TaintEndorsedBy string     `json:"taint_endorsed_by"`
				} `json:"runs"`
			} `json:"tasks"`
		} `json:"data"`
	}
	taintByRun := make(map[int64]security.TaintState)
	if err := json.Unmarshal(raw, &taintDoc); err == nil {
		for _, t := range taintDoc.Data.Tasks {
			for _, u := range t.Runs {
				taintByRun[u.ID] = security.TaintState{
					Tainted:    u.Tainted,
					Source:     u.TaintSource,
					TaintedAt:  u.TaintedAt,
					EndorsedAt: u.TaintEndorsedAt,
					EndorsedBy: u.TaintEndorsedBy,
				}
			}
		}
	}
	return s, taintByRun, nil
}

func (c client) resolveHookRun(ctx context.Context, workDir, taskFlag, partFlag, holderFlag string, runFlag int64) (*hookRunBinding, state, error) {
	bound, s, _, stateErr, runErr := c.resolveHookRunWithTaint(ctx, workDir, taskFlag, partFlag, holderFlag, runFlag)
	if stateErr != nil {
		return nil, state{}, stateErr
	}
	if runErr != nil {
		return nil, s, runErr
	}
	return bound, s, nil
}

func (c client) resolveHookRunWithTaint(ctx context.Context, workDir, taskFlag, partFlag, holderFlag string, runFlag int64) (*hookRunBinding, state, map[int64]security.TaintState, error, error) {
	resp, err := c.readHookBinding(ctx, workDir, taskFlag, partFlag, runFlag)
	if errors.Is(err, errHookBindingEndpointNotFound) {
		return c.resolveHookRunWithTaintFromState(ctx, workDir, taskFlag, partFlag, holderFlag, runFlag)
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
	for i := range candidates {
		item := &candidates[i]
		if runFlag > 0 && item.RunID != runFlag {
			continue
		}
		if taskFlag != "" && item.TaskKey != taskFlag && item.TaskID != taskFlag {
			continue
		}
		if partFlag != "" && item.Part != partFlag {
			continue
		}
		if runFlag == 0 && workDir != "" && !sameOrChildPath(item.WorktreePath, workDir) {
			continue
		}
		matched = item
		break
	}

	taintByRun := make(map[int64]security.TaintState, len(candidates))
	for _, item := range candidates {
		taintByRun[item.RunID] = security.TaintState{
			Tainted:    item.Tainted,
			Source:     item.TaintSource,
			TaintedAt:  item.TaintedAt,
			EndorsedAt: item.TaintEndorsedAt,
			EndorsedBy: item.TaintEndorsedBy,
		}
	}

	if matched == nil {
		if taskFlag != "" {
			return nil, s, taintByRun, nil, fmt.Errorf("активный запуск для %s не найден", taskFlag)
		}
		return nil, s, taintByRun, nil, errors.New("активный запуск не найден")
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

	return resp.resolveCheckout(ctx, matched, workDir, holderFlag), s, taintByRun, nil, nil
}

func (resp hookBindingResponseWire) resolveCheckout(ctx context.Context, matched *hookBindingItemWire, workDir, holderFlag string) *hookRunBinding {
	expectedRoot := matched.WorktreePath
	if resp.RepoRoot != "" {
		expectedRoot = resp.RepoRoot
	}
	inspectDir := workDir
	if inspectDir == "" {
		inspectDir = matched.WorktreePath
	} else if info, err := os.Stat(inspectDir); err != nil || !info.IsDir() {
		inspectDir = matched.WorktreePath
	}
	root := matched.WorktreePath
	branch := matched.Branch
	head := matched.BaseSHA
	if info, err := inspectCheckout(ctx, expectedRoot, inspectDir); err == nil {
		if r, ok := info["root"].(string); ok && r != "" {
			root = r
		}
		if b, ok := info["branch"].(string); ok && b != "" {
			branch = b
		}
		if h, ok := info["head"].(string); ok && h != "" {
			head = h
		}
	}

	holder := holderFlag
	if holder == "" {
		holder = matched.Holder
	}
	taskKeyOut := matched.TaskKey
	if taskKeyOut == "" && matched.TaskNumber > 0 {
		taskKeyOut = fmt.Sprintf("VRN-%d", matched.TaskNumber)
	}

	return &hookRunBinding{
		Rev:     resp.Rev,
		TaskID:  matched.TaskID,
		TaskKey: taskKeyOut,
		Plan:    int(matched.Plan),
		Part:    matched.Part,
		RunID:   matched.RunID,
		Repo:    resp.Project,
		Root:    root,
		Branch:  branch,
		HeadSHA: head,
		Holder:  holder,
	}
}

func (c client) resolveHookRunWithTaintFromState(ctx context.Context, workDir, taskFlag, partFlag, holderFlag string, runFlag int64) (*hookRunBinding, state, map[int64]security.TaintState, error, error) {
	s, taintByRun, err := c.readHookStateWithTaint(ctx)
	if err != nil {
		return nil, state{}, nil, err, nil
	}

	var matchedTask *task
	var matchedRun *binding

	findRunInTask := func(t *task) *binding {
		for i := range t.Runs {
			u := &t.Runs[i]
			if runFlag > 0 && u.ID != runFlag {
				continue
			}
			if partFlag != "" && u.Part != partFlag {
				continue
			}
			if runFlag == 0 && workDir != "" && !sameOrChildPath(u.Root, workDir) {
				continue
			}
			return u
		}
		if runFlag == 0 && len(t.Runs) == 1 && (partFlag == "" || t.Runs[0].Part == partFlag) {
			if workDir == "" || sameOrChildPath(t.Runs[0].Root, workDir) {
				return &t.Runs[0]
			}
		}
		return nil
	}

	if taskFlag != "" {
		t, err := s.lookup(taskFlag)
		if err != nil {
			return nil, s, taintByRun, nil, err
		}
		u := findRunInTask(&t)
		if u == nil {
			return nil, s, taintByRun, nil, fmt.Errorf("активный запуск для %s не найден", taskFlag)
		}
		matchedTask, matchedRun = &t, u
	} else {
		for i := range s.Data.Tasks {
			t := &s.Data.Tasks[i]
			if u := findRunInTask(t); u != nil {
				matchedTask, matchedRun = t, u
				break
			}
		}
	}

	if matchedTask == nil || matchedRun == nil {
		return nil, s, taintByRun, nil, errors.New("активный запуск не найден")
	}

	expectedRoot := matchedRun.Root
	if repoInfo, ok := s.Repos[s.Project]; ok && repoInfo.Path != "" {
		expectedRoot = repoInfo.Path
	}
	inspectDir := workDir
	if inspectDir == "" {
		inspectDir = matchedRun.Root
	} else if info, err := os.Stat(inspectDir); err != nil || !info.IsDir() {
		inspectDir = matchedRun.Root
	}
	root := matchedRun.Root
	branch := matchedRun.Branch
	head := matchedRun.Base
	if info, err := inspectCheckout(ctx, expectedRoot, inspectDir); err == nil {
		if r, ok := info["root"].(string); ok && r != "" {
			root = r
		}
		if b, ok := info["branch"].(string); ok && b != "" {
			branch = b
		}
		if h, ok := info["head"].(string); ok && h != "" {
			head = h
		}
	}

	holder := holderFlag
	if holder == "" {
		holder = matchedRun.Holder
	}

	return &hookRunBinding{
		Rev:     s.Data.Rev,
		TaskID:  matchedTask.ID,
		TaskKey: matchedTask.key(),
		Plan:    int(matchedRun.Plan),
		Part:    matchedRun.Part,
		RunID:   matchedRun.ID,
		Repo:    s.Project,
		Root:    root,
		Branch:  branch,
		HeadSHA: head,
		Holder:  holder,
	}, s, taintByRun, nil, nil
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
