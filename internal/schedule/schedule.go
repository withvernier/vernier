package schedule

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"vernier/internal/gitcheck"
	"vernier/internal/openspec"
)

// Build combines one Desk snapshot with read-only Git checks and MWIS selection.
func Build(ctx context.Context, s Snapshot, requestedHolder string, opts Options) Report {
	report, byKey := assess(ctx, s, requestedHolder, opts)
	if report.Failure != nil {
		return report
	}
	selectParts(s, &report, byKey, opts.DerivedPaths)
	return report
}

// Admission is the result of mandatory checks before selecting a concurrent batch.
type Admission struct {
	Eligible []Part
	Waiting  []Waiting
	Active   []Active
}

// Assess returns candidates that passed mandatory checks, regardless of MWIS priority.
func Assess(ctx context.Context, s Snapshot, requestedHolder string, opts Options) (Admission, error) {
	report, _ := assess(ctx, s, requestedHolder, opts)
	admission := Admission{Eligible: report.Compatible, Waiting: report.Waiting, Active: report.Active}
	if report.Failure != nil {
		return admission, report.Failure
	}
	return admission, nil
}

func assess(ctx context.Context, s Snapshot, requestedHolder string, opts Options) (Report, map[string]Task) {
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
	probeCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()

	pending := NewPendingIndex(tasks)
	headCache := TargetHeadCache{}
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

		for _, p := range parts {
			if !p.Unfinished() {
				continue
			}
			if _, running := activeByTaskPart[[2]string{t.Key(), p.Key}]; running {
				continue
			}
			stackBase := StackBaseForPart(probeCtx, s, t, p)
			reasons := evaluatePartReasons(probeCtx, s, t, p, specState, byKey, report.Active, holderRuns, requestedHolder, pending, stackBase, headCache, opts)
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
					Task:        t.Key(),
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
				Task:      t.Key(),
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
	reasons = append(reasons, activePathConflicts(t, p, active, derived)...)
	if busy := requestedHolderReason(holderRuns, requestedHolder); busy != nil {
		reasons = append(reasons, *busy)
	}

	if len(reasons) == 0 {
		if reason := pending.BlockerWithStackBase(ctx, s, t, p, stackBase, opts.WorkingCopy, derived...); reason != nil {
			reasons = append(reasons, *reason)
		}
	}

	if driftReason := CheckPartPathDrift(ctx, s, t, p, stackBase, headCache); driftReason != nil {
		reasons = append(reasons, *driftReason)
	}

	return reasons
}

func activePathConflicts(t Task, p PartSpec, active []Active, derived []string) []Reason {
	if t.Repo == "" || len(p.Paths) == 0 {
		return nil
	}
	var reasons []Reason
	for _, act := range active {
		if act.Repo != t.Repo || len(act.Paths) == 0 {
			continue
		}
		if overlap := NonDerivedOverlappingPaths(p.Paths, act.Paths, derived); len(overlap) > 0 {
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

// ApprovedOpenSpec returns the approved OpenSpec bundle for the active plan of task t.
func ApprovedOpenSpec(t Task) *openspec.Bundle {
	for _, r := range t.History {
		if r.Key == "" && r.OpenSpec != nil && r.Plan == t.Plan && (t.Request == 0 || r.ID == t.Request) {
			return r.OpenSpec
		}
	}
	return nil
}

// ScopeCoversPath reports whether any declared scope entry covers target.
func ScopeCoversPath(scope []string, target string) bool {
	for _, entry := range scope {
		if entry == target {
			return true
		}
		if strings.HasSuffix(entry, "/") && strings.HasPrefix(target, entry) {
			return true
		}
	}
	return false
}

func buildOpenSpecTaskState(ctx context.Context, s Snapshot, t Task, bundle *openspec.Bundle, headCache TargetHeadCache) *openSpecTaskState {
	if bundle == nil || len(bundle.Files) == 0 || t.Repo == "" {
		return nil
	}
	baseMatched, baseVerified := matchPinnedFilesOnBase(ctx, s, t, bundle, headCache)
	return buildOpenSpecTaskStateWithBase(t, bundle, baseMatched, baseVerified)
}

func missingOpenSpecOwners(t Task, unaccepted []openspec.File) []string {
	var missing []string
	for _, f := range unaccepted {
		if !slices.ContainsFunc(t.Parts, func(part PartSpec) bool { return ScopeCoversPath(part.Paths, f.Path) }) {
			missing = append(missing, f.Path)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	slices.Sort(missing)
	return slices.Compact(missing)
}

func matchPinnedFilesOnBase(ctx context.Context, s Snapshot, t Task, bundle *openspec.Bundle, headCache TargetHeadCache) (map[string]bool, bool) {
	repo, ok := s.Repos[t.Repo]
	if !ok || strings.TrimSpace(repo.Path) == "" {
		return nil, false
	}
	branch := strings.TrimSpace(t.Branch)
	if branch == "" {
		branch = strings.TrimSpace(repo.Branch)
	}
	if branch == "" {
		return nil, false
	}
	tForHead := t
	tForHead.Branch = branch
	head := ResolveTargetHead(ctx, s, tForHead, headCache)
	if head == "" {
		return nil, false
	}
	paths := make([]string, len(bundle.Files))
	for i, f := range bundle.Files {
		paths[i] = f.Path
	}
	r := gitcheck.Repository{Key: t.Repo, Path: repo.Path, Branch: branch}
	docs, err := r.Documents(ctx, head, func(p string) bool { return slices.Contains(paths, p) }, paths...)
	if err != nil {
		return nil, false
	}
	matched := make(map[string]bool, len(bundle.Files))
	for _, f := range bundle.Files {
		if body, exists := docs[f.Path]; exists && body == f.Body {
			matched[f.Path] = true
		}
	}
	return matched, true
}

// OpenSpecReadinessBlocker reports if pinned OpenSpec files can only be authored by an unaccepted sibling part.
func OpenSpecReadinessBlocker(t Task, p PartSpec, bundle *openspec.Bundle) *Reason {
	return openSpecReadinessBlockerWithState(t, p, buildOpenSpecTaskStateWithBase(t, bundle, nil, false))
}

func openSpecReadinessBlockerWithState(t Task, p PartSpec, state *openSpecTaskState) *Reason {
	if state == nil || len(state.unaccepted) == 0 {
		return nil
	}
	if len(state.missingOwner) > 0 {
		files := slices.Clone(state.missingOwner)
		return &Reason{
			Code:    "openspec_missing_owner",
			Message: fmt.Sprintf("закреплённые файлы OpenSpec (%s) отсутствуют на целевой ветке и не покрыты ни одной частью плана", strings.Join(files, ", ")),
			Files:   files,
			Next:    "replan",
		}
	}
	allowed := state.allowed[p.Key]
	if len(allowed) == 0 {
		return nil
	}
	var blockedFiles []string
	providerSet := map[string]bool{}
	for _, f := range state.unaccepted {
		if ScopeCoversPath(p.Paths, f.Path) {
			continue
		}
		var providers []string
		for _, other := range t.Parts {
			if other.Key != p.Key && allowed[other.Key] && ScopeCoversPath(other.Paths, f.Path) {
				providers = append(providers, other.Key)
			}
		}
		if len(providers) == 0 {
			continue
		}
		blockedFiles = append(blockedFiles, f.Path)
		for _, key := range providers {
			providerSet[key] = true
		}
	}
	if len(blockedFiles) == 0 {
		return nil
	}
	slices.Sort(blockedFiles)
	blockedFiles = slices.Compact(blockedFiles)
	providers := make([]string, 0, len(providerSet))
	for key := range providerSet {
		providers = append(providers, key)
	}
	slices.SortFunc(providers, func(a, b string) int {
		return PartOrder(a) - PartOrder(b)
	})
	verb := "ещё не принята"
	if len(providers) > 1 {
		verb = "ещё не приняты"
	}
	return &Reason{
		Code:      "openspec_not_ready",
		Message:   fmt.Sprintf("закреплённые файлы OpenSpec (%s) могут быть внесены только в %s (%s)", strings.Join(blockedFiles, ", "), strings.Join(providers, ", "), verb),
		Files:     blockedFiles,
		Providers: providers,
	}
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
