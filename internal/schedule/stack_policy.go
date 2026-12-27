package schedule

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"

	"vernier/internal/gitcheck"
	"vernier/internal/gitcheck/gitcmd"
)

func allTaskPartsAccepted(task Task) bool {
	if len(task.Parts) == 0 {
		return false
	}
	for _, pt := range task.Parts {
		if pt.State != "accepted" {
			return false
		}
	}
	return true
}

// isTaskMergeReady reports whether another task is ready to merge as a whole
// and is therefore safe as an implicit cross-task stack base.
//
// In Desk snapshots, a task enters "merge_due" once every part is accepted and
// all required checks have passed, whereas an incomplete epic in "results_due"
// has at least one part with State != "accepted". Synthetic snapshots in unit
// tests may leave State empty or "results_due" when all parts are already
// "accepted"; those require every part to be accepted, while incomplete epics
// and non-ready states (such as "checks_due") return false.
func isTaskMergeReady(task Task) bool {
	switch task.State {
	case "merge_due":
		return len(task.Parts) == 0 || allTaskPartsAccepted(task)
	case "", "results_due":
		return allTaskPartsAccepted(task)
	default:
		return false
	}
}

func isPartReturned(t Task, p PartSpec) bool {
	if strings.EqualFold(strings.TrimSpace(p.State), "returned") {
		return true
	}
	if strings.EqualFold(strings.TrimSpace(p.State), "accepted") {
		return false
	}
	var latest *Review
	for i := range t.History {
		r := &t.History[i]
		if !strings.EqualFold(strings.TrimSpace(r.Key), strings.TrimSpace(p.Key)) {
			continue
		}
		if t.Plan > 0 && r.Plan > 0 && r.Plan != t.Plan {
			continue
		}
		if latest == nil || r.ID > latest.ID {
			latest = r
		}
	}
	return latest != nil && strings.EqualFold(strings.TrimSpace(latest.Decision), "return")
}

func partExplicitlyDependsOn(p PartSpec, other Task, otherPart PartSpec) bool {
	if len(p.Depends) == 0 {
		return false
	}
	wantTask := strings.ToUpper(other.Key())
	wantTaskPart := strings.ToUpper(other.Key() + ":" + otherPart.Key)
	for _, raw := range p.Depends {
		dep := strings.ToUpper(strings.TrimSpace(raw))
		if dep == wantTask || dep == wantTaskPart {
			return true
		}
	}
	return false
}

// canCrossTaskStackCandidate enforces the safe cross-task stacking policy:
// same-task parts may always stack on each other, while stacking on another
// task is permitted only when that task is merge-ready ("merge_due") or an
// unreturned part explicitly declares a dependency on it. A returned part must
// not keep re-stacking on an incomplete cross-task dependency until that task
// becomes merge-ready or merges into the target branch.
func canCrossTaskStackCandidate(current Task, p PartSpec, other Task, otherPart PartSpec) bool {
	if other.Key() == current.Key() {
		return true
	}
	if isTaskMergeReady(other) {
		return true
	}
	if isPartReturned(current, p) {
		return false
	}
	return partExplicitlyDependsOn(p, other, otherPart)
}

func canStackCandidateWithDeps(current Task, p PartSpec, cand stackCandidate, deps map[string]bool) bool {
	if cand.sameTask {
		return true
	}
	if isTaskMergeReady(cand.task) {
		return true
	}
	if isPartReturned(current, p) {
		return false
	}
	if deps[strings.ToUpper(cand.id())] {
		return true
	}
	return canCrossTaskStackCandidate(current, p, cand.task, cand.part)
}

func filterAllowedStackCandidates(current Task, p PartSpec, siblings []stackCandidate, deps map[string]bool) []stackCandidate {
	allowed := make([]stackCandidate, 0, len(siblings))
	for _, cand := range siblings {
		if canStackCandidateWithDeps(current, p, cand, deps) {
			allowed = append(allowed, cand)
		}
	}
	return allowed
}

func buildAllowedStackBaseDiamond(ctx context.Context, st *taskStackState, t Task, p PartSpec, required []stackCandidate, deps map[string]bool) *StackBase {
	for _, req := range required {
		if !canStackCandidateWithDeps(t, p, req, deps) {
			return nil
		}
	}
	return buildStackBaseDiamond(ctx, st, t, p, required)
}

// ensureFreshStackBaseAgainstTarget prevents submission deadlocks (VRN-1288 R3)
// when the target branch advanced in files overlapping p.Paths after the
// accepted stack parent(s) branched off. In that case the target HEAD is joined
// into the deterministic VerifiedStack parents if clean; conflicting joins fail
// closed (nil) so the part waits instead of dispatching onto a stale base.
func ensureFreshStackBaseAgainstTarget(ctx context.Context, st *taskStackState, s Snapshot, t Task, p PartSpec, sb *StackBase) *StackBase {
	if sb == nil || st == nil || st.targetHead == "" || len(p.Paths) == 0 {
		return sb
	}
	parents := slices.Concat([]string{sb.SHA}, sb.ExtraParents)
	for _, parent := range parents {
		if st.containsCommit(ctx, st.targetHead, parent) {
			return sb
		}
	}
	changedOnTarget, ok := targetChangedPathsAfterParents(ctx, st, parents)
	if !ok {
		return nil
	}
	if len(changedOnTarget) == 0 {
		return sb
	}
	derived := s.derivedPathsForBranch(t.Repo, t.Branch, nil)
	if len(NonDerivedOverlappingPaths(p.Paths, changedOnTarget, derived)) == 0 {
		return sb
	}
	updated := *sb
	updated.Branch = ""
	extra := slices.Clone(sb.ExtraParents)
	if !slices.Contains(extra, st.targetHead) {
		extra = append(extra, st.targetHead)
	}
	slices.Sort(extra)
	updated.ExtraParents = extra
	if !st.probes.diamondStackClean(ctx, st.repo, st.targetHead, &updated) {
		return nil
	}
	formatMultiParentStackBase(&updated, t, p)
	return &updated
}

func targetChangedPathsAfterParents(ctx context.Context, st *taskStackState, parents []string) ([]string, bool) {
	gitRepo := gitcmd.Repo{Path: st.repo.Path}
	var common []string
	for i, parent := range parents {
		mb, err := gitRepo.MergeBase(ctx, st.targetHead, parent)
		if err != nil || mb == "" {
			return nil, false
		}
		if mb == st.targetHead {
			return nil, true
		}
		changed, err := st.repo.CommitChangedPaths(ctx, mb, st.targetHead)
		if err != nil {
			return nil, false
		}
		if i == 0 {
			common = changed
		} else {
			common = intersectSortedStrings(common, changed)
		}
		if len(common) == 0 {
			return nil, true
		}
	}
	return common, true
}

func intersectSortedStrings(a, b []string) []string {
	var out []string
	i, j := 0, 0
	for i < len(a) && j < len(b) {
		switch strings.Compare(a[i], b[j]) {
		case 0:
			out = append(out, a[i])
			i++
			j++
		case -1:
			i++
		default:
			j++
		}
	}
	return out
}

func formatMultiParentStackBase(sb *StackBase, t Task, p PartSpec) {
	slug := strings.ToLower(t.Key() + "-" + p.Key)
	cmd := fmt.Sprintf("git worktree add -b feat/%s .worktrees/%s %s", slug, slug, sb.SHA)
	for _, sha := range sb.ExtraParents {
		cmd += fmt.Sprintf(" && git -C .worktrees/%s merge --no-ff --no-edit %s", slug, sha)
	}
	sb.Command = cmd
	sb.Hint = fmt.Sprintf("Создайте стекированный worktree для %s от принятой части %s и объедините актуальных родителей (%s): %s",
		p.Key, sb.Part, strings.Join(shortStackSHAs(sb.ExtraParents), ", "), cmd)
}

func shortStackSHAs(shas []string) []string {
	out := make([]string, 0, len(shas))
	for _, sha := range shas {
		if len(sha) > 7 {
			out = append(out, sha[:7])
		} else {
			out = append(out, sha)
		}
	}
	return out
}

const maxStackProbeConcurrency = 4

func prewarmMergedCache(ctx context.Context, r gitcheck.Repository, targetHead string, s Snapshot, t Task, mergedCache map[string]bool) {
	if ctx.Err() != nil {
		return
	}
	var todo []string
	seen := make(map[string]bool)
	forEachApprovedBranchTask(s, t, func(task Task) {
		for i := range task.Parts {
			other := task.Parts[i]
			sha := other.Commits[t.Repo]
			if other.State != "accepted" || sha == "" || !slices.Contains(other.Due, t.Repo) || seen[sha] {
				continue
			}
			seen[sha] = true
			if _, ok := mergedCache[sha]; !ok {
				todo = append(todo, sha)
			}
		}
	})
	if len(todo) < 2 {
		return
	}
	results := make([]bool, len(todo))
	runBoundedProbes(len(todo), func(i int) {
		sha := todo[i]
		if targetHead != "" {
			results[i] = r.Contains(ctx, sha, targetHead)
		} else if _, err := r.Verify(ctx, sha); err == nil {
			results[i] = true
		}
	})
	if ctx.Err() != nil {
		return
	}
	for i, sha := range todo {
		mergedCache[sha] = results[i]
	}
}

func (g *pendingGroup) prewarmLineageCache(ctx context.Context, r gitcheck.Repository, targetHead string, siblings []stackCandidate) {
	if ctx.Err() != nil || targetHead == "" || len(siblings) < 2 {
		return
	}
	var todo []string
	seen := make(map[string]bool, len(siblings))
	for _, cand := range siblings {
		if cand.sha == "" || seen[cand.sha] {
			continue
		}
		seen[cand.sha] = true
		key := [2]string{targetHead, cand.sha}
		if _, ok := g.lineageCache[key]; !ok && (g.probes == nil || !g.probes.verified[key]) {
			todo = append(todo, cand.sha)
		}
	}
	if len(todo) < 2 {
		return
	}
	results := make([]bool, len(todo))
	runBoundedProbes(len(todo), func(i int) {
		results[i] = r.VerifyAcceptedLineage(ctx, targetHead, todo[i], g.accepted) == nil
	})
	if ctx.Err() != nil {
		return
	}
	if g.lineageCache == nil {
		g.lineageCache = make(map[[2]string]bool, len(todo))
	}
	for i, sha := range todo {
		key := [2]string{targetHead, sha}
		g.lineageCache[key] = results[i]
		if results[i] && g.probes != nil {
			g.probes.verified[key] = true
		}
	}
}

func prewarmSiblingDiffCache(ctx context.Context, st *taskStackState, p PartSpec, siblings []stackCandidate, deps map[string]bool) {
	if ctx.Err() != nil || len(p.Paths) == 0 || st == nil || st.repo.Path == "" || st.group == nil || len(siblings) < 2 {
		return
	}
	var todo []diffCacheKey
	seen := make(map[diffCacheKey]bool, len(siblings))
	for _, cand := range siblings {
		candKey := strings.ToUpper(cand.id())
		if deps[candKey] {
			continue
		}
		if _, ok := st.effPaths[candKey+":"+cand.sha]; ok {
			continue
		}
		_, base := PartReviewCheckout(cand.task, cand.part, cand.sha)
		key := diffCacheKey{base: base, sha: cand.sha}
		if seen[key] {
			continue
		}
		seen[key] = true
		if _, cached := st.group.diffCache[key]; !cached {
			todo = append(todo, key)
		}
	}
	if len(todo) < 2 {
		return
	}
	entries := make([]diffCacheEntry, len(todo))
	runBoundedProbes(len(todo), func(i int) {
		paths, err := st.repo.CommitChangedPaths(ctx, todo[i].base, todo[i].sha)
		entries[i] = diffCacheEntry{paths: paths, ok: err == nil && len(paths) > 0}
	})
	if ctx.Err() != nil {
		return
	}
	if st.group.diffCache == nil {
		st.group.diffCache = make(map[diffCacheKey]diffCacheEntry, len(todo))
	}
	for i, key := range todo {
		st.group.diffCache[key] = entries[i]
	}
}

func runBoundedProbes(n int, fn func(int)) {
	workers := min(n, maxStackProbeConcurrency)
	jobs := make(chan int, n)
	for i := range n {
		jobs <- i
	}
	close(jobs)
	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			for idx := range jobs {
				fn(idx)
			}
		}()
	}
	wg.Wait()
}
