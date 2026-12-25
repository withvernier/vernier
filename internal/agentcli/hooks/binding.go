package hooks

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
	"strings"
	"time"

	"vernier/internal/agentcli/deskclient"
	"vernier/internal/agentcli/workflow"
	"vernier/internal/hook"
	"vernier/internal/security"
)

var errHookBindingEndpointNotFound = errors.New("hook binding endpoint not found")

// The binding and legacy state endpoints use the same taint fields.
type TaintWire struct {
	Tainted         bool       `json:"tainted"`
	TaintSource     string     `json:"taint_source"`
	TaintedAt       *time.Time `json:"tainted_at"`
	TaintEndorsedAt *time.Time `json:"taint_endorsed_at"`
	TaintEndorsedBy string     `json:"taint_endorsed_by"`
}

func (w TaintWire) State() security.TaintState {
	return security.TaintState{
		Tainted:    w.Tainted,
		Source:     w.TaintSource,
		TaintedAt:  w.TaintedAt,
		EndorsedAt: w.TaintEndorsedAt,
		EndorsedBy: w.TaintEndorsedBy,
	}
}

type hookBindingItemWire struct {
	RunID            int64    `json:"run_id"`
	TaskID           string   `json:"task_id"`
	TaskKey          string   `json:"task_key"`
	TaskNumber       int64    `json:"task_number"`
	Part             string   `json:"part"`
	Plan             int64    `json:"plan"`
	Phase            string   `json:"phase"`
	Verdict          string   `json:"verdict"`
	PartState        string   `json:"part_state"`
	CriticalStatus   string   `json:"critical_status,omitempty"`
	HoldActive       bool     `json:"hold_active,omitempty"`
	LeaseFingerprint string   `json:"lease_fingerprint,omitempty"`
	AllowedPaths     []string `json:"allowed_paths"`
	TaintWire
	WorktreePath     string                  `json:"worktree_path"`
	Branch           string                  `json:"branch"`
	BaseSHA          string                  `json:"base_sha"`
	Holder           string                  `json:"holder"`
	PendingAttention []hook.PendingAttention `json:"pending_attention,omitempty"`
}

type hookBindingResponseWire struct {
	Rev              int64                 `json:"rev"`
	Project          string                `json:"project"`
	RepoRoot         string                `json:"repo_root"`
	Binding          *hookBindingItemWire  `json:"binding"`
	Bindings         []hookBindingItemWire `json:"bindings"`
	LeaseFingerprint string                `json:"lease_fingerprint,omitempty"`
	LeaseUnchanged   bool                  `json:"lease_unchanged,omitempty"`
	PolicyLease      *hook.PolicyLease     `json:"policy_lease,omitempty"`
	PolicyLeaseSig   string                `json:"policy_lease_sig,omitempty"`
	LeaseKeyID       string                `json:"lease_key_id,omitempty"`
}

type hookRunQuery struct {
	workDir, task, part, holder, leaseFingerprint string
	run                                           int64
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

func readHookBinding(ctx context.Context, c deskclient.Client, query hookRunQuery) (hookBindingResponseWire, error) {
	if c.ConfigErr != nil {
		return hookBindingResponseWire{}, c.ConfigErr
	}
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
	if fp := strings.TrimSpace(query.leaseFingerprint); fp != "" {
		q.Set("lease_fingerprint", fp)
	}
	path := "/api/hook/binding"
	if encoded := q.Encode(); encoded != "" {
		path += "?" + encoded
	}
	res, err := c.DoDesk(ctx, http.MethodGet, path, nil, "")
	if err != nil {
		return hookBindingResponseWire{}, deskclient.UnwrapProjectIsolationError(err)
	}
	defer res.Body.Close()
	if _, authErr := deskclient.InspectAuthStatus(res, http.MethodGet, "/api/hook/binding", c.IsRemote()); authErr != nil {
		return hookBindingResponseWire{}, authErr
	}
	if res.StatusCode == http.StatusNotFound {
		return hookBindingResponseWire{}, errHookBindingEndpointNotFound
	}
	if res.StatusCode >= 500 {
		return hookBindingResponseWire{}, fmt.Errorf("%w: HTTP %d", deskclient.ErrTemporary, res.StatusCode)
	}
	if res.StatusCode != http.StatusOK {
		return hookBindingResponseWire{}, fmt.Errorf("GET /api/hook/binding: HTTP %d", res.StatusCode)
	}
	const limit = 4 << 20
	raw, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return hookBindingResponseWire{}, fmt.Errorf("%w: %w", deskclient.ErrTemporary, err)
	}
	var out hookBindingResponseWire
	if len(raw) > limit || json.Unmarshal(raw, &out) != nil {
		return hookBindingResponseWire{}, errors.New("не удалось прочитать ответ Vernier")
	}
	if out.Rev < 1 {
		return hookBindingResponseWire{}, errors.New("нет версии снимка Vernier")
	}
	if strings.TrimSpace(out.LeaseFingerprint) == "" {
		out.LeaseFingerprint = strings.TrimSpace(res.Header.Get("X-VRN-Lease-Fingerprint"))
	}
	return out, nil
}

func readHookStateWithTaint(ctx context.Context, c deskclient.Client) (deskclient.State, map[int64]security.TaintState, error) {
	var raw json.RawMessage
	if err := c.Request(ctx, http.MethodGet, deskclient.SummaryStateOptions(0, false).QueryPath(), nil, &raw); err != nil {
		return deskclient.State{}, nil, err
	}
	var s deskclient.State
	if err := json.Unmarshal(raw, &s); err != nil {
		return deskclient.State{}, nil, errors.New("не удалось прочитать ответ Vernier")
	}
	if s.Data.Rev < 1 {
		return deskclient.State{}, nil, errors.New("нет версии снимка Vernier")
	}
	s.FilterCriticalLinks()

	var taintDoc struct {
		Data struct {
			Tasks []struct {
				Runs []struct {
					ID int64 `json:"id"`
					TaintWire
				} `json:"runs"`
			} `json:"tasks"`
		} `json:"data"`
	}
	taintByRun := make(map[int64]security.TaintState)
	if err := json.Unmarshal(raw, &taintDoc); err == nil {
		for _, t := range taintDoc.Data.Tasks {
			for _, u := range t.Runs {
				taintByRun[u.ID] = u.TaintWire.State()
			}
		}
	}
	return s, taintByRun, nil
}

func ResolveRunWithTaint(ctx context.Context, c deskclient.Client, workDir, taskFlag, partFlag, holderFlag string, runFlag int64) (*RunBinding, deskclient.State, map[int64]security.TaintState, error, error) {
	bound, s, taintByRun, _, stateErr, runErr := resolveRunWithTaintAndAttention(ctx, c, workDir, taskFlag, partFlag, holderFlag, runFlag)
	return bound, s, taintByRun, stateErr, runErr
}

func resolveRunWithTaintAndAttention(ctx context.Context, c deskclient.Client, workDir, taskFlag, partFlag, holderFlag string, runFlag int64) (*RunBinding, deskclient.State, map[int64]security.TaintState, []hook.PendingAttention, error, error) {
	remote := c.IsRemote()
	query := hookRunQuery{workDir: workDir, task: taskFlag, part: partFlag, holder: holderFlag, run: runFlag}
	if remote {
		query.leaseFingerprint = CachedPolicyLeaseFingerprint(c, workDir)
	}
	resp, err := readHookBinding(ctx, c, query)
	if errors.Is(err, errHookBindingEndpointNotFound) {
		s, taints, err := readHookStateWithTaint(ctx, c)
		if err != nil {
			return nil, deskclient.State{}, nil, nil, err, nil
		}
		if remote {
			InvalidatePolicyLeaseOnRev(c.EffectiveBaseURL(), workDir, s.Data.Rev)
		}
		matched, runErr := query.fromState(ctx, s, remote)
		return matched, s, taints, nil, nil, runErr
	}
	if err != nil {
		return nil, deskclient.State{}, nil, nil, err, nil
	}

	var s deskclient.State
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
		taintByRun[item.RunID] = item.TaintWire.State()
		if matched != nil || taskFlag != "" && item.TaskKey != taskFlag && item.TaskID != taskFlag {
			continue
		}
		if query.matches(item.RunID, item.Part, item.WorktreePath) {
			matched = item
		}
	}
	if matched == nil {
		if remote {
			InvalidatePolicyLeaseCache(c.EffectiveBaseURL(), workDir)
		}
		return nil, s, taintByRun, nil, nil, query.missing()
	}

	fp := cmp.Or(strings.TrimSpace(matched.LeaseFingerprint), strings.TrimSpace(resp.LeaseFingerprint))
	if fp == "" && resp.PolicyLease != nil {
		fp = strings.TrimSpace(resp.PolicyLease.LeaseFingerprint)
	}
	if remote {
		if fp != "" {
			InvalidatePolicyLeaseOnFingerprint(c.EffectiveBaseURL(), workDir, matched.RunID, fp)
		} else {
			InvalidatePolicyLeaseOnRev(c.EffectiveBaseURL(), workDir, resp.Rev)
		}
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
	if verdict == "approve" && security.IsCriticalGateBlocked(matched.CriticalStatus) {
		partState = "review"
	}
	s.Data.Tasks = []deskclient.Task{{
		ID:      matched.TaskID,
		Number:  matched.TaskNumber,
		Verdict: verdict,
		Plan:    matched.Plan,
		Parts: []deskclient.Part{{
			Key:   matched.Part,
			State: partState,
			Paths: matched.AllowedPaths,
		}},
	}}

	key := matched.TaskKey
	if key == "" && matched.TaskNumber > 0 {
		key = fmt.Sprintf("VRN-%d", matched.TaskNumber)
	}
	bound := query.resolveCheckout(ctx, resp.RepoRoot, RunBinding{
		Rev: resp.Rev, Repo: resp.Project, TaskID: matched.TaskID, TaskKey: key,
		Plan: int(matched.Plan), Part: matched.Part, RunID: matched.RunID,
		CriticalStatus: matched.CriticalStatus, HoldActive: matched.HoldActive, LeaseFingerprint: fp,
		Root: matched.WorktreePath, Branch: matched.Branch, HeadSHA: matched.BaseSHA, Holder: matched.Holder,
	}, remote)
	if remote {
		if matched.HoldActive {
			InvalidatePolicyLeaseCache(c.EffectiveBaseURL(), workDir)
			if bound.Root != "" && bound.Root != workDir {
				InvalidatePolicyLeaseCache(c.EffectiveBaseURL(), bound.Root)
			}
		} else {
			phase, _ := ResolveRunPhaseAndPaths(s, bound)
			StoreCachedPolicyLease(ctx, c, workDir, bound, string(phase), resp.PolicyLease, resp.PolicyLeaseSig, resp.LeaseKeyID)
		}
	}
	return bound, s, taintByRun, hook.FilterOpenPendingAttention(matched.PendingAttention), nil, nil
}

func (q hookRunQuery) fromState(ctx context.Context, s deskclient.State, remote bool) (*RunBinding, error) {
	tasks := s.Data.Tasks
	if q.task != "" {
		t, err := s.Lookup(q.task)
		if err != nil {
			return nil, err
		}
		tasks = []deskclient.Task{t}
	}
	for i := range tasks {
		t := &tasks[i]
		for _, run := range t.Runs {
			if !q.matches(run.ID, run.Part, run.Root) {
				continue
			}
			return q.resolveCheckout(ctx, s.Repos[s.Project].Path, RunBinding{
				Rev: s.Data.Rev, Repo: s.Project, TaskID: t.ID, TaskKey: t.Key(),
				Plan: int(run.Plan), Part: run.Part, RunID: run.ID,
				Root: run.Root, Branch: run.Branch, HeadSHA: run.Base, Holder: run.Holder,
			}, remote), nil
		}
	}
	return nil, q.missing()
}

// Keep the recorded checkout when the local Git inspection fails.
func (q hookRunQuery) resolveCheckout(ctx context.Context, repoRoot string, bound RunBinding, remote bool) *RunBinding {
	dir := q.workDir
	if dir == "" {
		dir = bound.Root
	} else if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		dir = bound.Root
	}
	bound.Holder = cmp.Or(q.holder, bound.Holder)
	var (
		info deskclient.Object
		err  error
	)
	if remote {
		info, err = workflow.InspectLocalCheckout(ctx, dir)
	} else {
		info, err = workflow.InspectCheckout(ctx, cmp.Or(repoRoot, bound.Root), dir)
	}
	if err == nil {
		root, _ := info["root"].(string)
		branch, _ := info["branch"].(string)
		head, _ := info["head"].(string)
		bound.Root = cmp.Or(root, bound.Root)
		bound.Branch = cmp.Or(branch, bound.Branch)
		bound.HeadSHA = cmp.Or(head, bound.HeadSHA)
	}
	return &bound
}

func ResolveRunPhaseAndPaths(s deskclient.State, bound *RunBinding) (hook.Phase, []string) {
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
