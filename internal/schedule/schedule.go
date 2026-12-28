package schedule

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"vernier/internal/gitcheck"
)

// Build combines one Desk snapshot with read-only Git checks and MWIS selection.
func Build(ctx context.Context, s Snapshot, requestedHolder string, opts Options) Report {
	return BuildWithExcluded(ctx, s, requestedHolder, opts, nil)
}

// Admission is the result of mandatory checks before selecting a concurrent batch.
type Admission struct {
	Eligible []Part
	Waiting  []Waiting
	Active   []Active
}

// Assess returns candidates that passed mandatory checks, regardless of MWIS priority.
func Assess(ctx context.Context, s Snapshot, requestedHolder string, opts Options) (Admission, error) {
	report, _ := assess(ctx, s, requestedHolder, opts, nil)
	admission := Admission{Eligible: report.Compatible, Waiting: report.Waiting, Active: report.Active}
	if report.Failure != nil {
		return admission, report.Failure
	}
	return admission, nil
}

func assess(ctx context.Context, s Snapshot, requestedHolder string, opts Options, excluded map[string]string) (Report, map[string]Task) {
	requestedHolder = strings.TrimSpace(requestedHolder)
	tasks := make([]Task, len(s.Tasks))
	copy(tasks, s.Tasks)
	slices.SortFunc(tasks, func(a, b Task) int {
		if a.Number != b.Number {
			return int(a.Number - b.Number)
		}
		return strings.Compare(a.ID, b.ID)
	})

	if ctx == nil {
		ctx = context.Background()
	}
	probeCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()

	pending := newAssessmentIndex(tasks)
	defer pending.closeStackProbes()
	headCache := TargetHeadCache{}
	driftCache := gitcheck.NewPlanDriftCache()
	byKey := make(map[string]Task, len(tasks))
	for _, t := range tasks {
		byKey[t.Key()] = t
	}

	active, busyHolders, activeByTaskPart, holderRuns := CollectActiveRuns(tasks)
	report := Report{
		Holder:      requestedHolder,
		Compatible:  []Part{},
		Waiting:     []Waiting{},
		Active:      active,
		BusyHolders: busyHolders,
	}

	if s.derivedProbeErr != nil {
		return interruptedReport(report, tasks, activeByTaskPart, s.derivedProbeErr), byKey
	}
	if err := probeCtx.Err(); err != nil {
		return interruptedReport(report, tasks, activeByTaskPart, err), byKey
	}
	prewarmPlanDriftCache(probeCtx, s, tasks, activeByTaskPart, headCache, driftCache)
	if err := probeCtx.Err(); err != nil {
		return interruptedReport(report, tasks, activeByTaskPart, err), byKey
	}
	for _, t := range tasks {
		if t.Kind == "group" || t.State != "results_due" || t.Verdict != "approve" {
			continue
		}
		parts := make([]PartSpec, len(t.Parts))
		copy(parts, t.Parts)
		slices.SortFunc(parts, func(a, b PartSpec) int {
			return PartOrder(a.Key) - PartOrder(b.Key)
		})
		bundle := ApprovedOpenSpec(t)
		specState := buildOpenSpecTaskState(probeCtx, s, t, bundle, headCache)
		stackState := buildTaskStackState(probeCtx, s, t, headCache, pending[pendingTarget{t.Repo, t.Branch}])
		taskKey := t.Key()
		for _, p := range parts {
			if _, running := activeByTaskPart[[2]string{taskKey, p.Key}]; running || !p.Unfinished() {
				continue
			}
			if code, blocked := excluded[taskKey+":"+p.Key]; blocked {
				report.Waiting = append(report.Waiting, excludedWaiting(t, p, taskKey, code))
				continue
			}
			stackBase := stackBaseForPartWithState(probeCtx, s, t, p, stackState)
			reasons := evaluatePartReasons(probeCtx, s, t, p, specState, byKey, report.Active, holderRuns, requestedHolder, pending, stackBase, headCache, driftCache, opts)
			if err := probeCtx.Err(); err != nil {
				return interruptedReport(report, tasks, activeByTaskPart, err), byKey
			}
			if len(reasons) > 0 {
				unblockText, unblockStruct := BuildUnblock(s, t, p, reasons, byKey, stackBase)
				if unblockText == "" {
					if r, ok := branchMismatchReason(reasons); ok {
						unblockText = fmt.Sprintf("переключите активную ветку на %s или работайте с задачами %s", strings.TrimSpace(t.Branch), strings.TrimSpace(s.ActiveBranch))
						unblockStruct = &UnblockHint{Action: "switch_branch", Target: strings.TrimSpace(t.Branch), Hint: unblockText}
						_ = r
					}
				}
				report.Waiting = append(report.Waiting, Waiting{
					Task:        taskKey,
					Title:       t.Title,
					Part:        p.Key,
					Plan:        t.Plan,
					Repo:        t.Repo,
					Branch:      t.Branch,
					State:       p.State,
					Paths:       slices.Clone(p.Paths),
					Depends:     slices.Clone(p.Depends),
					StackBase:   stackBase,
					Reason:      JoinReasonMessages(reasons),
					Reasons:     reasons,
					UnblockHint: unblockText,
					Unblock:     unblockStruct,
				})
				continue
			}
			report.Compatible = append(report.Compatible, Part{
				Task:      taskKey,
				Title:     t.Title,
				Priority:  t.Priority,
				Part:      p.Key,
				Plan:      t.Plan,
				Repo:      t.Repo,
				Branch:    t.Branch,
				State:     p.State,
				Paths:     slices.Clone(p.Paths),
				Depends:   slices.Clone(p.Depends),
				StackBase: stackBase,
			})
		}
	}

	if err := probeCtx.Err(); err != nil {
		return interruptedReport(report, tasks, activeByTaskPart, err), byKey
	}
	AnnotatePendingResultDeadlocks(report.Waiting)
	return report, byKey
}

// CollectActiveRuns gathers all active work runs and busy holders from a task list.
func CollectActiveRuns(tasks []Task) ([]Active, []Holder, map[[2]string]Active, map[string]Active) {
	active := []Active{}
	busyHolders := []Holder{}
	activeByTaskPart := make(map[[2]string]Active)
	holderRuns := make(map[string]Active)
	for _, t := range tasks {
		if t.Kind == "group" || t.State == "evidence_complete" {
			continue
		}
		partPaths := make(map[string][]string, len(t.Parts))
		for _, p := range t.Parts {
			partPaths[p.Key] = p.Paths
		}
		runs := make([]Run, len(t.Runs))
		copy(runs, t.Runs)
		slices.SortFunc(runs, func(a, b Run) int {
			if pa, pb := PartOrder(a.Part), PartOrder(b.Part); pa != pb {
				return pa - pb
			}
			return int(a.ID - b.ID)
		})
		for _, u := range runs {
			holder := strings.TrimSpace(u.Holder)
			if holder == "" {
				holder = "agent"
			}
			act := Active{
				Task:   t.Key(),
				Title:  t.Title,
				Part:   u.Part,
				Plan:   u.Plan,
				Repo:   t.Repo,
				Run:    u.ID,
				Holder: holder,
				Branch: u.Branch,
				Root:   u.Root,
				Paths:  slices.Clone(partPaths[u.Part]),
			}
			active = append(active, act)
			activeByTaskPart[[2]string{t.Key(), u.Part}] = act
			if _, exists := holderRuns[holder]; !exists {
				holderRuns[holder] = act
			}
			busyHolders = append(busyHolders, Holder{
				Holder: holder,
				Task:   t.Key(),
				Part:   u.Part,
				Run:    u.ID,
			})
		}
	}

	slices.SortFunc(busyHolders, func(a, b Holder) int {
		if a.Holder != b.Holder {
			return strings.Compare(a.Holder, b.Holder)
		}
		if a.Run != b.Run {
			return int(a.Run - b.Run)
		}
		return strings.Compare(a.Task+a.Part, b.Task+b.Part)
	})
	return active, busyHolders, activeByTaskPart, holderRuns
}

func evaluatePartReasons(
	ctx context.Context,
	s Snapshot,
	t Task,
	p PartSpec,
	specState *openSpecTaskState,
	byKey map[string]Task,
	active []Active,
	holderRuns map[string]Active,
	requestedHolder string,
	pending PendingIndex,
	stackBase *StackBase,
	headCache TargetHeadCache,
	driftCache *gitcheck.PlanDriftCache,
	opts Options,
) []Reason {
	var reasons []Reason

	if activeBranch := strings.TrimSpace(s.ActiveBranch); activeBranch != "" {
		if taskBranch := strings.TrimSpace(t.Branch); taskBranch != "" && taskBranch != activeBranch {
			reasons = append(reasons, Reason{
				Code:    "branch_mismatch",
				Message: fmt.Sprintf("задача привязана к ветке %s, а активна %s", taskBranch, activeBranch),
				Next:    "switch_branch",
			})
		}
	}

	if step := p.CriticalStep(); step != "" {
		status := ""
		var letter int64
		if p.Critical != nil {
			status = p.Critical.Status
			letter = p.Critical.Letter
		}
		reasons = append(reasons, Reason{
			Code:    "critical_l3",
			Message: fmt.Sprintf("требуется решение L3 (статус: %s)", status),
			Status:  status,
			Next:    step,
			Letter:  letter,
		})
	}

	if unmet := UnmetDependencies(t, p, byKey); len(unmet) > 0 {
		reasons = append(reasons, unmet...)
	}

	if specReason := openSpecReadinessBlockerWithState(t, p, specState); specReason != nil {
		reasons = append(reasons, *specReason)
	}

	derived := s.derivedPathsForBranch(t.Repo, t.Branch, opts.DerivedPaths)
	reasons = append(reasons, activePathConflicts(s, t, p, active, byKey, derived, opts.DerivedPaths)...)
	if busy := requestedHolderReason(holderRuns, requestedHolder); busy != nil {
		reasons = append(reasons, *busy)
	}

	if len(reasons) == 0 {
		if reason := pending.BlockerWithStackBase(ctx, s, t, p, stackBase, opts.WorkingCopy, derived...); reason != nil {
			reasons = append(reasons, *reason)
		}
	}

	if _, mismatched := branchMismatchReason(reasons); !mismatched {
		if driftReason := checkPartPathDriftWithCache(ctx, s, t, p, stackBase, headCache, driftCache, pending[pendingTarget{t.Repo, t.Branch}]); driftReason != nil {
			reasons = append(reasons, *driftReason)
		}
	}

	return reasons
}

func prewarmPlanDriftCache(
	ctx context.Context,
	s Snapshot,
	tasks []Task,
	activeByTaskPart map[[2]string]Active,
	headCache TargetHeadCache,
	driftCache *gitcheck.PlanDriftCache,
) {
	type batchKey struct {
		repoKey string
		branch  string
		head    string
	}
	scopesByHead := map[batchKey][][]string{}
	order := []batchKey{}
	for _, t := range tasks {
		if t.Kind == "group" || t.State != "results_due" || t.Verdict != "approve" || t.Repo == "" {
			continue
		}
		if isInactiveBranchTask(s, t) {
			continue
		}
		if s.Repos[t.Repo].Path == "" {
			continue
		}
		head := ResolveTargetHead(ctx, s, t, headCache)
		if head == "" {
			continue
		}
		key := batchKey{repoKey: t.Repo, branch: t.Branch, head: head}
		for _, p := range t.Parts {
			if !p.Unfinished() || len(p.Paths) == 0 {
				continue
			}
			if _, running := activeByTaskPart[[2]string{t.Key(), p.Key}]; running {
				continue
			}
			if _, seen := scopesByHead[key]; !seen {
				order = append(order, key)
			}
			scopesByHead[key] = append(scopesByHead[key], p.Paths)
		}
	}
	for _, key := range order {
		if ctx.Err() != nil {
			return
		}
		r := gitcheck.Repository{Key: key.repoKey, Path: s.Repos[key.repoKey].Path, Branch: key.branch}
		_ = driftCache.Prewarm(ctx, r, key.head, scopesByHead[key])
	}
}

func activePathConflicts(s Snapshot, t Task, p PartSpec, active []Active, byKey map[string]Task, derived, fallback []string) []Reason {
	if t.Repo == "" || len(p.Paths) == 0 {
		return nil
	}
	taskBranch := strings.TrimSpace(t.Branch)
	var reasons []Reason
	for _, act := range active {
		if act.Repo != t.Repo || len(act.Paths) == 0 {
			continue
		}
		var overlap []string
		if actTask, ok := byKey[act.Task]; ok && strings.TrimSpace(actTask.Branch) != taskBranch {
			actDerived := s.derivedPathsForBranch(act.Repo, actTask.Branch, fallback)
			overlap = nonDerivedOverlappingPathsPair(p.Paths, act.Paths, derived, actDerived)
		} else {
			overlap = NonDerivedOverlappingPaths(p.Paths, act.Paths, derived)
		}
		if len(overlap) > 0 {
			reasons = append(reasons, Reason{
				Code:    "path_conflict",
				Message: fmt.Sprintf("путь %s занят активным запуском %s %s (владелец: %s)", strings.Join(overlap, ", "), act.Task, act.Part, act.Holder),
				Paths:   overlap,
				Owner: &Owner{
					Kind:   "active_run",
					Task:   act.Task,
					Part:   act.Part,
					Run:    act.Run,
					Holder: act.Holder,
					Branch: act.Branch,
					Root:   act.Root,
				},
			})
		}
	}
	return reasons
}

func requestedHolderReason(holderRuns map[string]Active, requestedHolder string) *Reason {
	if requestedHolder == "" || requestedHolder == "agent" {
		return nil
	}
	busy, ok := holderRuns[requestedHolder]
	if !ok {
		return nil
	}
	return &Reason{
		Code:    "holder_busy",
		Message: fmt.Sprintf("исполнитель %s занят активным запуском %s %s", requestedHolder, busy.Task, busy.Part),
		Holder:  requestedHolder,
		Owner: &Owner{
			Kind:   "active_run",
			Task:   busy.Task,
			Part:   busy.Part,
			Run:    busy.Run,
			Holder: busy.Holder,
			Branch: busy.Branch,
			Root:   busy.Root,
		},
	}
}

// PartOrder returns the numeric order of a part key such as R1, R2, etc.
func PartOrder(key string) int {
	n, err := strconv.Atoi(strings.TrimPrefix(key, "R"))
	if err != nil {
		return 1 << 30
	}
	return n
}

// JoinReasonMessages formats non-empty reason messages into one semicolon-separated summary.
func JoinReasonMessages(reasons []Reason) string {
	parts := make([]string, 0, len(reasons))
	for _, r := range reasons {
		if r.Message != "" {
			parts = append(parts, r.Message)
		}
	}
	return strings.Join(parts, "; ")
}

// UnmetDependencies evaluates declared part and task dependencies.
func UnmetDependencies(t Task, p PartSpec, byKey map[string]Task) []Reason {
	if len(p.Depends) == 0 {
		return nil
	}
	var out []Reason
	for _, raw := range p.Depends {
		dep := strings.ToUpper(strings.TrimSpace(raw))
		if dep == "" {
			continue
		}
		switch {
		case partKeyPattern.MatchString(dep):
			var state string
			found := false
			for _, other := range t.Parts {
				if other.Key == dep {
					state = other.State
					found = true
					break
				}
			}
			if !found || state != "accepted" {
				status := state
				if !found {
					status = "missing"
				}
				out = append(out, Reason{
					Code:    "dependency",
					Message: fmt.Sprintf("зависимость %s не принята (статус: %s)", dep, status),
					Depends: []string{dep},
					Status:  status,
				})
			}
		case taskPartKeyPattern.MatchString(dep):
			tKey, pKey, _ := strings.Cut(dep, ":")
			targetTask, ok := byKey[tKey]
			satisfied := false
			status := "missing"
			if ok && targetTask.Verdict == "approve" {
				for _, other := range targetTask.Parts {
					if other.Key == pKey {
						status = other.State
						satisfied = other.State == "accepted"
						break
					}
				}
			}
			if !satisfied {
				out = append(out, Reason{
					Code:    "dependency",
					Message: fmt.Sprintf("зависимость %s не принята (статус: %s)", dep, status),
					Depends: []string{dep},
					Status:  status,
				})
			}
		case taskKeyPattern.MatchString(dep):
			targetTask, ok := byKey[dep]
			status := "missing"
			if ok {
				status = targetTask.State
			}
			if !ok || targetTask.State != "evidence_complete" {
				out = append(out, Reason{
					Code:    "dependency",
					Message: fmt.Sprintf("зависимость %s не завершена (статус: %s)", dep, status),
					Depends: []string{dep},
					Status:  status,
				})
			}
		}
	}
	return out
}

func branchMismatchReason(reasons []Reason) (Reason, bool) {
	for _, r := range reasons {
		if r.Code == "branch_mismatch" {
			return r, true
		}
	}
	return Reason{}, false
}
