package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"

	"vernier/internal/desk/merge"
	"vernier/internal/gitcheck"
)

const atomicTaskPeerBlockedPrefix = "Задача "

// AtomicTaskMergeUnit represents a single task (VRN-N) as an indivisible merge
// unit combining all ready parts R1..Rk into one final task tree and one A4 run.
type AtomicTaskMergeUnit struct {
	TaskKey         string                 `json:"taskKey"`
	TaskKeys        []string               `json:"taskKeys,omitempty"`
	Target          string                 `json:"target"`
	TargetHead      string                 `json:"targetHead,omitempty"`
	Plans           []gitcheck.Integration `json:"plans"`
	PartKeys        []string               `json:"partKeys,omitempty"`
	Commits         []string               `json:"commits,omitempty"`
	Sources         []string               `json:"sources,omitempty"`
	CombinedTreeOID string                 `json:"combinedTreeOid,omitempty"`
	CombinedCommit  string                 `json:"combinedCommit,omitempty"`
	CanMerge        bool                   `json:"canMerge"`
	MergeBlocked    string                 `json:"mergeBlocked,omitempty"`
	Conflicts       []string               `json:"conflicts,omitempty"`
}

// AtomicTaskMergeRequest triggers an operator-confirmed atomic merge of all
// ready parts R1..Rk belonging to one task as a single merge unit.
type AtomicTaskMergeRequest struct {
	CommandID       string `json:"command_id,omitempty"`
	Rev             int64  `json:"rev"`
	Repo            string `json:"repo"`
	Target          string `json:"target"`
	TargetHead      string `json:"targetHead,omitempty"`
	TaskKey         string `json:"taskKey"`
	UpdateCheckout  bool   `json:"updateCheckout"`
	Confirm         bool   `json:"confirm_l4"`
	CleanupWorktree bool   `json:"cleanup_worktree,omitempty"`
}

type taskPartSnapshot struct {
	state           string
	partKeyBySHA    map[string]string
	duePartBySHA    map[string]string
	unacceptedParts []string
}

type taskSnapshotIndex map[string]taskPartSnapshot

func buildTaskSnapshotIndex(data json.RawMessage) taskSnapshotIndex {
	if len(data) == 0 {
		return nil
	}
	var view integrationStateView
	if json.Unmarshal(data, &view) != nil {
		return nil
	}
	idx := make(taskSnapshotIndex, len(view.Tasks))
	for _, t := range view.Tasks {
		code := fmt.Sprintf("VRN-%d", t.Number)
		key := strings.TrimSpace(t.Branch) + "\x00" + code
		entry := taskPartSnapshot{
			state:        strings.TrimSpace(t.State),
			partKeyBySHA: make(map[string]string, len(t.Parts)),
			duePartBySHA: make(map[string]string, len(t.Parts)),
		}
		for _, p := range t.Parts {
			partKey := firstNonEmptyTrimmed(p.Key, "R1")
			sha := strings.TrimSpace(p.Commits[t.Repo])
			if sha != "" {
				entry.partKeyBySHA[sha] = partKey
			}
			if t.State == "merge_due" && p.State != "accepted" {
				entry.unacceptedParts = append(entry.unacceptedParts, partKey)
				continue
			}
			if t.State == "merge_due" && p.State == "accepted" && sha != "" && slices.Contains(p.Due, t.Repo) {
				entry.duePartBySHA[sha] = partKey
			}
		}
		sortPartKeys(entry.unacceptedParts)
		idx[key] = entry
	}
	return idx
}

func partKeyOrder(key string) int {
	trimmed := strings.TrimSpace(strings.ToUpper(key))
	if len(trimmed) >= 2 && trimmed[0] == 'R' {
		if n, err := strconv.Atoi(trimmed[1:]); err == nil && n > 0 {
			return n
		}
	}
	return math.MaxInt
}

func sortPartKeys(keys []string) {
	sort.Slice(keys, func(i, j int) bool {
		oi, oj := partKeyOrder(keys[i]), partKeyOrder(keys[j])
		if oi != oj {
			return oi < oj
		}
		return keys[i] < keys[j]
	})
}

func normalizePlanTasks(tasks []string) []string {
	out := make([]string, 0, len(tasks))
	for _, raw := range tasks {
		t := strings.TrimSpace(raw)
		if t != "" && !slices.Contains(out, t) {
			out = append(out, t)
		}
	}
	slices.Sort(out)
	return out
}

// GroupAtomicTaskMergeUnits groups live integration plans into indivisible
// per-task merge units (Task = 1 Merge Unit) ordered deterministically by R1..Rk.
func GroupAtomicTaskMergeUnits(plans []gitcheck.Integration, data json.RawMessage) []AtomicTaskMergeUnit {
	if len(plans) == 0 {
		return nil
	}
	snapIdx := buildTaskSnapshotIndex(data)
	components := groupPlanIndicesByTaskComponent(plans)
	units := make([]AtomicTaskMergeUnit, 0, len(components))
	for _, comp := range components {
		units = append(units, buildAtomicTaskMergeUnit(plans, comp, snapIdx))
	}
	sort.Slice(units, func(i, j int) bool {
		if units[i].Target != units[j].Target {
			return units[i].Target < units[j].Target
		}
		return units[i].TaskKey < units[j].TaskKey
	})
	return units
}

type taskPlanComponent struct {
	target   string
	taskKeys []string
	planIdxs []int
}

func groupPlanIndicesByTaskComponent(plans []gitcheck.Integration) []taskPlanComponent {
	parent := make([]int, len(plans))
	for i := range parent {
		parent[i] = i
	}
	var find func(int) int
	find = func(x int) int {
		for parent[x] != x {
			parent[x] = parent[parent[x]]
			x = parent[x]
		}
		return x
	}
	union := func(a, b int) {
		ra, rb := find(a), find(b)
		if ra != rb {
			if ra < rb {
				parent[rb] = ra
			} else {
				parent[ra] = rb
			}
		}
	}

	firstByTargetTask := make(map[string]int, len(plans))
	for i, p := range plans {
		target := strings.TrimSpace(p.Target)
		for _, taskKey := range normalizePlanTasks(p.Tasks) {
			k := target + "\x00" + taskKey
			if prev, ok := firstByTargetTask[k]; ok {
				union(prev, i)
			} else {
				firstByTargetTask[k] = i
			}
		}
	}

	byRoot := make(map[int]*taskPlanComponent)
	roots := make([]int, 0, len(plans))
	for i, p := range plans {
		r := find(i)
		comp, ok := byRoot[r]
		if !ok {
			comp = &taskPlanComponent{target: strings.TrimSpace(p.Target)}
			byRoot[r] = comp
			roots = append(roots, r)
		}
		comp.planIdxs = append(comp.planIdxs, i)
		for _, taskKey := range normalizePlanTasks(p.Tasks) {
			if !slices.Contains(comp.taskKeys, taskKey) {
				comp.taskKeys = append(comp.taskKeys, taskKey)
			}
		}
	}

	out := make([]taskPlanComponent, 0, len(roots))
	for _, r := range roots {
		comp := byRoot[r]
		slices.Sort(comp.taskKeys)
		out = append(out, *comp)
	}
	return out
}

func buildAtomicTaskMergeUnit(plans []gitcheck.Integration, comp taskPlanComponent, snapIdx taskSnapshotIndex) AtomicTaskMergeUnit {
	taskKey := strings.Join(comp.taskKeys, "+")
	if taskKey == "" && len(comp.planIdxs) > 0 {
		taskKey = firstNonEmptyTrimmed(plans[comp.planIdxs[0]].Source, plans[comp.planIdxs[0]].SHA)
	}
	unitPlans := make([]gitcheck.Integration, 0, len(comp.planIdxs))
	for _, idx := range comp.planIdxs {
		unitPlans = append(unitPlans, plans[idx])
	}

	partOrderForPlan := func(p gitcheck.Integration) (int, string) {
		bestOrder := math.MaxInt
		bestKey := ""
		for _, tk := range comp.taskKeys {
			ts, ok := snapIdx[comp.target+"\x00"+tk]
			if !ok {
				continue
			}
			for _, sha := range append([]string{p.SHA}, p.Commits...) {
				if pk, found := ts.partKeyBySHA[sha]; found {
					if o := partKeyOrder(pk); o < bestOrder || (o == bestOrder && pk < bestKey) {
						bestOrder, bestKey = o, pk
					}
				}
			}
		}
		return bestOrder, bestKey
	}

	sort.Slice(unitPlans, func(i, j int) bool {
		oi, ki := partOrderForPlan(unitPlans[i])
		oj, kj := partOrderForPlan(unitPlans[j])
		if oi != oj {
			return oi < oj
		}
		if ki != kj {
			return ki < kj
		}
		if unitPlans[i].SHA != unitPlans[j].SHA {
			return unitPlans[i].SHA < unitPlans[j].SHA
		}
		return unitPlans[i].Source < unitPlans[j].Source
	})

	unit := AtomicTaskMergeUnit{
		TaskKey:  taskKey,
		TaskKeys: slices.Clone(comp.taskKeys),
		Target:   comp.target,
		Plans:    unitPlans,
		CanMerge: true,
	}
	coveredCommits := make(map[string]struct{}, len(unitPlans)*2)
	for _, p := range unitPlans {
		if unit.TargetHead == "" && p.TargetHead != "" {
			unit.TargetHead = p.TargetHead
		}
		if p.Source != "" && !slices.Contains(unit.Sources, p.Source) {
			unit.Sources = append(unit.Sources, p.Source)
		}
		for _, sha := range append([]string{p.SHA}, p.Commits...) {
			sha = strings.TrimSpace(sha)
			if sha == "" {
				continue
			}
			coveredCommits[sha] = struct{}{}
			if !slices.Contains(unit.Commits, sha) {
				unit.Commits = append(unit.Commits, sha)
			}
		}
		if reason := planBlockingReason(p); reason != "" {
			unit.CanMerge = false
			if unit.MergeBlocked == "" {
				unit.MergeBlocked = fmt.Sprintf("%s%s сливается атомарно: часть %s не готова (%s)",
					atomicTaskPeerBlockedPrefix, taskKey, firstNonEmptyTrimmed(p.Source, p.SHA), reason)
			}
		}
		for _, c := range p.Conflicts {
			if c != "" && !slices.Contains(unit.Conflicts, c) {
				unit.Conflicts = append(unit.Conflicts, c)
			}
		}
	}
	collectUnitPartCoverage(&unit, comp.taskKeys, snapIdx, coveredCommits)
	if len(unit.Plans) == 1 && unit.CanMerge {
		unit.CombinedCommit = unit.Plans[0].SHA
	}
	return unit
}

func collectUnitPartCoverage(unit *AtomicTaskMergeUnit, taskKeys []string, snapIdx taskSnapshotIndex, covered map[string]struct{}) {
	if snapIdx == nil {
		return
	}
	var missingParts []string
	var unaccepted []string
	for _, tk := range taskKeys {
		ts, ok := snapIdx[unit.Target+"\x00"+tk]
		if !ok {
			continue
		}
		for sha, pk := range ts.partKeyBySHA {
			if _, ok := covered[sha]; ok && !slices.Contains(unit.PartKeys, pk) {
				unit.PartKeys = append(unit.PartKeys, pk)
			}
		}
		for _, pk := range ts.unacceptedParts {
			if !slices.Contains(unaccepted, pk) {
				unaccepted = append(unaccepted, pk)
			}
		}
		for sha, pk := range ts.duePartBySHA {
			if _, ok := covered[sha]; !ok && !slices.Contains(missingParts, pk) {
				missingParts = append(missingParts, pk)
			}
		}
	}
	sortPartKeys(unit.PartKeys)
	sortPartKeys(unaccepted)
	sortPartKeys(missingParts)
	if len(unaccepted) > 0 {
		unit.CanMerge = false
		if unit.MergeBlocked == "" {
			unit.MergeBlocked = fmt.Sprintf("%s%s сливается атомарно: не приняты части %s.",
				atomicTaskPeerBlockedPrefix, unit.TaskKey, strings.Join(unaccepted, ", "))
		}
	}
	if len(missingParts) > 0 {
		unit.CanMerge = false
		if unit.MergeBlocked == "" {
			unit.MergeBlocked = fmt.Sprintf("%s%s сливается атомарно: отсутствуют готовые планы для частей %s.",
				atomicTaskPeerBlockedPrefix, unit.TaskKey, strings.Join(missingParts, ", "))
		}
	}
}

func planBlockingReason(p gitcheck.Integration) string {
	if strings.TrimSpace(p.MergeBlocked) != "" {
		return strings.TrimSpace(p.MergeBlocked)
	}
	if len(p.Conflicts) > 0 {
		return "конфликт: " + strings.Join(p.Conflicts, ", ")
	}
	if len(p.Warnings) > 0 {
		return strings.TrimSpace(p.Warnings[0])
	}
	if !p.CanMerge {
		return "ветка не готова к слиянию"
	}
	return ""
}

func atomicPlanIdentity(p gitcheck.Integration) string {
	return strings.TrimSpace(p.Target) + "\x00" + strings.TrimSpace(p.Source) + "\x00" + strings.TrimSpace(p.SHA)
}

func formatAtomicTaskCompatError(taskKey string, compat gitcheck.BatchCompatibility) string {
	if len(compat.Conflicts) > 0 {
		c := compat.Conflicts[0]
		if len(c.Conflicts) > 0 {
			return fmt.Sprintf("%s%s сливается атомарно: конфликт при объединении части %s (%s).",
				atomicTaskPeerBlockedPrefix, taskKey, firstNonEmptyTrimmed(c.Plan.Source, c.Plan.SHA), strings.Join(c.Conflicts, ", "))
		}
		if c.Reason != "" {
			return fmt.Sprintf("%s%s сливается атомарно: часть %s несовместима (%s).",
				atomicTaskPeerBlockedPrefix, taskKey, firstNonEmptyTrimmed(c.Plan.Source, c.Plan.SHA), c.Reason)
		}
	}
	return fmt.Sprintf("%s%s сливается атомарно: части задачи несовместимы при объединении дерева.", atomicTaskPeerBlockedPrefix, taskKey)
}

// enforceAtomicTaskUnits enforces Task = 1 Merge Unit on live integration plans:
// if any part of a multi-part task is blocked, missing, or conflicts with sibling
// parts of the same task, every plan of that task is marked non-mergeable fail-closed.
func enforceAtomicTaskUnits(ctx context.Context, repo gitcheck.Repository, plans []gitcheck.Integration, data json.RawMessage) {
	if len(plans) == 0 {
		return
	}
	units := GroupAtomicTaskMergeUnits(plans, data)
	idxByID := make(map[string][]int, len(plans))
	for i, p := range plans {
		id := atomicPlanIdentity(p)
		idxByID[id] = append(idxByID[id], i)
	}

	for _, unit := range units {
		if len(unit.Plans) == 1 && unit.CanMerge {
			continue
		}
		blockMsg := ""
		if !unit.CanMerge {
			blockMsg = unit.MergeBlocked
		} else if len(unit.Plans) > 1 && unit.TargetHead != "" {
			compatCtx, cancel := context.WithTimeout(ctx, mergeBatchCompatTimeout)
			compat := repo.CheckBatchCompatibility(compatCtx, unit.TargetHead, unit.Plans)
			cancel()
			if len(compat.Conflicts) > 0 || len(compat.Compatible) != len(unit.Plans) {
				blockMsg = formatAtomicTaskCompatError(unit.TaskKey, compat)
			}
		}
		if blockMsg != "" {
			for _, up := range unit.Plans {
				for _, idx := range idxByID[atomicPlanIdentity(up)] {
					plans[idx].CanMerge = false
					plans[idx].BatchCompatible = false
					if strings.TrimSpace(plans[idx].MergeBlocked) == "" {
						plans[idx].MergeBlocked = blockMsg
					}
				}
			}
			continue
		}
		if len(unit.Plans) > 1 {
			for _, up := range unit.Plans {
				for _, idx := range idxByID[atomicPlanIdentity(up)] {
					plans[idx].BatchCompatible = true
					if plans[idx].BatchSize < len(unit.Plans) {
						plans[idx].BatchSize = len(unit.Plans)
					}
				}
			}
		}
	}
}

// AtomicTaskMergeUnits builds task-level atomic merge units from the live
// integration projection, computing the combined tree OID for multi-part tasks.
func (a *Service) AtomicTaskMergeUnits(ctx context.Context, data json.RawMessage) []AtomicTaskMergeUnit {
	plans := a.Integrations(ctx, data)
	units := GroupAtomicTaskMergeUnits(plans, data)
	for i := range units {
		if !units[i].CanMerge || len(units[i].Plans) <= 1 || units[i].TargetHead == "" {
			continue
		}
		repo, err := a.ResolveMergeTargetRepo(ctx, a.Project, units[i].Target)
		if err != nil {
			continue
		}
		compatCtx, cancel := context.WithTimeout(ctx, mergeBatchCompatTimeout)
		compat := repo.CheckBatchCompatibility(compatCtx, units[i].TargetHead, units[i].Plans)
		cancel()
		if len(compat.Conflicts) > 0 || len(compat.Compatible) != len(units[i].Plans) {
			units[i].CanMerge = false
			units[i].MergeBlocked = formatAtomicTaskCompatError(units[i].TaskKey, compat)
			for _, c := range compat.Conflicts {
				for _, path := range c.Conflicts {
					if path != "" && !slices.Contains(units[i].Conflicts, path) {
						units[i].Conflicts = append(units[i].Conflicts, path)
					}
				}
			}
			continue
		}
		units[i].CombinedTreeOID = compat.CombinedTreeOID
		units[i].CombinedCommit = compat.CombinedCommit
	}
	return units
}

// validateAtomicTaskSelection verifies that a batch merge selection never splits
// a multi-part task: if any part of a task is selected, all live pending parts
// of that task must be included and merge-ready.
func validateAtomicTaskSelection(livePlans, selected []gitcheck.Integration, data json.RawMessage) error {
	if len(selected) == 0 {
		return nil
	}
	selectedIDs := make(map[string]struct{}, len(selected))
	selectedTargets := make(map[string]struct{}, len(selected))
	touchedTasks := make(map[string]struct{}, len(selected))
	for _, p := range selected {
		selectedIDs[atomicPlanIdentity(p)] = struct{}{}
		target := strings.TrimSpace(p.Target)
		selectedTargets[target] = struct{}{}
		for _, tk := range normalizePlanTasks(p.Tasks) {
			touchedTasks[target+"\x00"+tk] = struct{}{}
		}
	}
	if len(touchedTasks) == 0 {
		return nil
	}

	units := GroupAtomicTaskMergeUnits(livePlans, data)
	for _, unit := range units {
		if _, ok := selectedTargets[unit.Target]; !ok {
			continue
		}
		touchesUnit := false
		for _, tk := range unit.TaskKeys {
			if _, hit := touchedTasks[unit.Target+"\x00"+tk]; hit {
				touchesUnit = true
				break
			}
		}
		if !touchesUnit {
			continue
		}
		if !unit.CanMerge {
			return problem(firstNonEmptyTrimmed(unit.MergeBlocked,
				fmt.Sprintf("Задача %s не готова к атомарному слиянию. Целевая ветка не изменена.", unit.TaskKey)))
		}
		var missing []string
		for _, up := range unit.Plans {
			if _, ok := selectedIDs[atomicPlanIdentity(up)]; !ok {
				missing = append(missing, firstNonEmptyTrimmed(up.Source, up.SHA))
			}
		}
		if len(missing) > 0 {
			return problem(fmt.Sprintf("Задача %s должна сливаться атомарно целиком: не включены части %s. Целевая ветка не изменена.",
				unit.TaskKey, strings.Join(missing, ", ")))
		}
	}
	return nil
}

// MergeTaskAtomic merges all ready parts R1..Rk of a single task as one atomic
// merge unit: combines their trees, runs A4 checks once on the final combined
// task tree, and applies one atomic ref update preserving all A0/A4 invariants.
func (a *Service) MergeTaskAtomic(ctx context.Context, input AtomicTaskMergeRequest) (MergeBatchResponse, error) {
	taskKey := strings.ToUpper(strings.TrimSpace(input.TaskKey))
	if !input.Confirm || input.Rev <= 0 || strings.TrimSpace(input.Repo) == "" ||
		strings.TrimSpace(input.Target) == "" || taskKey == "" {
		return MergeBatchResponse{}, problem("Подтвердите задачу, проект, версию и целевую ветку для атомарного слияния.")
	}
	if _, err := a.ResolveMergeTargetRepo(ctx, input.Repo, input.Target); err != nil {
		return MergeBatchResponse{}, err
	}
	var data json.RawMessage
	if err := a.DB.QueryRow(ctx, a.StateQuery).Scan(&data); err != nil {
		return MergeBatchResponse{}, err
	}
	snap, err := merge.ParseSnapshot(data)
	if err != nil {
		return MergeBatchResponse{}, err
	}
	if err := ValidateMergeRevFloor(input.Rev, snap.Rev); err != nil {
		return MergeBatchResponse{}, err
	}

	units := a.AtomicTaskMergeUnits(ctx, data)
	var matched *AtomicTaskMergeUnit
	for i := range units {
		if units[i].Target != strings.TrimSpace(input.Target) {
			continue
		}
		if units[i].TaskKey == taskKey || slices.Contains(units[i].TaskKeys, taskKey) {
			matched = &units[i]
			break
		}
	}
	if matched == nil || len(matched.Plans) == 0 {
		return MergeBatchResponse{}, problem("Для задачи " + taskKey + " нет готовых частей для слияния.")
	}
	if !matched.CanMerge {
		return MergeBatchResponse{}, problem(firstNonEmptyTrimmed(matched.MergeBlocked,
			"Задача "+taskKey+" не готова к атомарному слиянию. Целевая ветка не изменена."))
	}
	targetHead := firstNonEmptyTrimmed(input.TargetHead, matched.TargetHead)
	items := make([]mergeBatchItem, 0, len(matched.Plans))
	for _, p := range matched.Plans {
		items = append(items, mergeBatchItem{
			Source:   p.Source,
			SHA:      p.SHA,
			SyncHead: p.SyncHead,
		})
	}
	return a.MergeBatchFromMail(ctx, MergeBatchRequest{
		CommandID:       input.CommandID,
		Rev:             input.Rev,
		Repo:            input.Repo,
		Target:          input.Target,
		TargetHead:      targetHead,
		Items:           items,
		UpdateCheckout:  input.UpdateCheckout,
		Confirm:         input.Confirm,
		CleanupWorktree: input.CleanupWorktree,
		SelfHeal:        false,
	})
}
