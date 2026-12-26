package schedule

import (
	"fmt"
	"slices"
	"strings"
)

// ReasonPendingResultDeadlock marks a mutual pending_result cycle between two or more tasks.
const ReasonPendingResultDeadlock = "pending_result_deadlock"

// AnnotatePendingResultDeadlocks detects strongly connected components of size >= 2
// formed by cross-task pending_result blockers and annotates participating waiting entries.
func AnnotatePendingResultDeadlocks(waiting []Waiting) {
	if len(waiting) < 2 {
		return
	}

	adj, nodes := buildPendingResultTaskGraph(waiting)
	if len(nodes) < 2 {
		return
	}

	components := findDeadlockSCCs(nodes, adj)
	if len(components) == 0 {
		return
	}

	compIDByTask := make(map[string]int, len(nodes))
	for id, comp := range components {
		for _, task := range comp {
			compIDByTask[task] = id
		}
	}

	for i := range waiting {
		compID, ok := compIDByTask[waiting[i].Task]
		if !ok || hasReasonCode(waiting[i].Reasons, ReasonPendingResultDeadlock) {
			continue
		}

		owner, paths := matchingCyclePendingResult(waiting[i], compID, compIDByTask)
		if owner == nil {
			continue
		}

		cycleLabel := strings.Join(components[compID], " ↔ ")
		hint := fmt.Sprintf(
			"Циклическая блокировка ожидающих результатов (%s): вынесите или исключите конфликтующую часть из одного из планов, чтобы разблокировать слияние.",
			cycleLabel,
		)
		deadlockReason := Reason{
			Code:    ReasonPendingResultDeadlock,
			Owner:   owner,
			Paths:   paths,
			Status:  "deadlock",
			Next:    "break_cycle",
			Message: fmt.Sprintf("Циклическая блокировка ожидающих результатов: %s", cycleLabel),
		}

		waiting[i].Reasons = append([]Reason{deadlockReason}, waiting[i].Reasons...)
		waiting[i].Reason = JoinReasonMessages(waiting[i].Reasons)
		waiting[i].UnblockHint = hint
		waiting[i].Unblock = &UnblockHint{
			Action: "break_cycle",
			Target: formatOwnerTarget(owner),
			Hint:   hint,
		}
	}
}

func buildPendingResultTaskGraph(waiting []Waiting) (map[string][]string, []string) {
	edgeSet := make(map[string]map[string]struct{})
	nodeSet := make(map[string]struct{})

	for _, w := range waiting {
		if w.Task == "" {
			continue
		}
		for _, r := range w.Reasons {
			if r.Code != "pending_result" || r.Owner == nil || r.Owner.Task == "" || r.Owner.Task == w.Task {
				continue
			}
			nodeSet[w.Task] = struct{}{}
			nodeSet[r.Owner.Task] = struct{}{}
			if edgeSet[w.Task] == nil {
				edgeSet[w.Task] = make(map[string]struct{})
			}
			edgeSet[w.Task][r.Owner.Task] = struct{}{}
		}
	}

	nodes := make([]string, 0, len(nodeSet))
	for n := range nodeSet {
		nodes = append(nodes, n)
	}
	slices.Sort(nodes)

	adj := make(map[string][]string, len(edgeSet))
	for from, targets := range edgeSet {
		list := make([]string, 0, len(targets))
		for to := range targets {
			list = append(list, to)
		}
		slices.Sort(list)
		adj[from] = list
	}
	return adj, nodes
}

func findDeadlockSCCs(nodes []string, adj map[string][]string) [][]string {
	var (
		nextIndex = 1
		indices   = make(map[string]int, len(nodes))
		lowlink   = make(map[string]int, len(nodes))
		onStack   = make(map[string]bool, len(nodes))
		stack     = make([]string, 0, len(nodes))
		sccs      [][]string
	)

	var strongConnect func(v string)
	strongConnect = func(v string) {
		indices[v] = nextIndex
		lowlink[v] = nextIndex
		nextIndex++
		stack = append(stack, v)
		onStack[v] = true

		for _, w := range adj[v] {
			if indices[w] == 0 {
				strongConnect(w)
				if lowlink[w] < lowlink[v] {
					lowlink[v] = lowlink[w]
				}
			} else if onStack[w] && indices[w] < lowlink[v] {
				lowlink[v] = indices[w]
			}
		}

		if lowlink[v] != indices[v] {
			return
		}
		var comp []string
		for {
			w := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			onStack[w] = false
			comp = append(comp, w)
			if w == v {
				break
			}
		}
		if len(comp) >= 2 {
			slices.Sort(comp)
			sccs = append(sccs, comp)
		}
	}

	for _, n := range nodes {
		if indices[n] == 0 {
			strongConnect(n)
		}
	}
	return sccs
}

func matchingCyclePendingResult(w Waiting, compID int, compIDByTask map[string]int) (*Owner, []string) {
	var owner *Owner
	var paths []string
	for _, r := range w.Reasons {
		if r.Code != "pending_result" || r.Owner == nil || r.Owner.Task == "" || r.Owner.Task == w.Task {
			continue
		}
		targetComp, ok := compIDByTask[r.Owner.Task]
		if !ok || targetComp != compID {
			continue
		}
		if owner == nil {
			cloned := *r.Owner
			owner = &cloned
		}
		for _, p := range r.Paths {
			if p != "" && !slices.Contains(paths, p) {
				paths = append(paths, p)
			}
		}
	}
	return owner, paths
}

func hasReasonCode(reasons []Reason, code string) bool {
	for _, r := range reasons {
		if r.Code == code {
			return true
		}
	}
	return false
}

func formatOwnerTarget(owner *Owner) string {
	if owner == nil {
		return ""
	}
	if owner.Part != "" {
		return owner.Task + ":" + owner.Part
	}
	return owner.Task
}
