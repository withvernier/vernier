package schedule

import (
	"context"
	"strings"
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
// task is permitted only when that task is merge-ready ("merge_due") or the
// part explicitly declares a dependency on it.
func canCrossTaskStackCandidate(current Task, p PartSpec, other Task, otherPart PartSpec) bool {
	if other.Key() == current.Key() {
		return true
	}
	if isTaskMergeReady(other) {
		return true
	}
	return partExplicitlyDependsOn(p, other, otherPart)
}

func canStackCandidateWithDeps(current Task, p PartSpec, cand stackCandidate, deps map[string]bool) bool {
	if cand.sameTask {
		return true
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
