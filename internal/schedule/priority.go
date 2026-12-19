package schedule

import (
	"cmp"
	"math/bits"
	"slices"
	"strings"
)

const mwisExactLimit = 24

// Priority extracts the P0..P3 tier from a task title (defaulting to P1).
func Priority(title string) int {
	for first := range strings.FieldsSeq(title) {
		token := strings.ToUpper(strings.Trim(first, "[]:·-"))
		switch token {
		case "P0":
			return 0
		case "P1":
			return 1
		case "P2":
			return 2
		case "P3":
			return 3
		}
		break
	}
	return 1
}

// PriorityTier uses an explicit valid priority before interpreting the title.
func (p Part) PriorityTier() int {
	if len(p.Priority) == 2 && p.Priority[0] == 'P' && p.Priority[1] >= '0' && p.Priority[1] <= '3' {
		return int(p.Priority[1] - '0')
	}
	return Priority(p.Title)
}

// TierWeight maps a P0..P3 priority tier to its MWIS base weight.
func TierWeight(priority int) int {
	switch priority {
	case 0:
		return 1000
	case 1:
		return 100
	case 2:
		return 10
	case 3:
		return 1
	default:
		return 100
	}
}

func finalPartsByTask(byKey map[string]Task) map[string]string {
	last := make(map[string]string)
	for key, t := range byKey {
		if t.State != "results_due" {
			continue
		}
		var remaining string
		for _, p := range t.Parts {
			if p.State == "accepted" {
				continue
			}
			if remaining != "" {
				remaining = ""
				break
			}
			remaining = p.Key
		}
		if remaining != "" {
			last[key] = key + ":" + remaining
		}
	}
	return last
}

// Demand counts direct waiters depending on each ready provider part.
func Demand(waiting []Waiting, byKey map[string]Task) map[string]int {
	demand := make(map[string]int)
	last := finalPartsByTask(byKey)
	for _, w := range waiting {
		if len(w.Reasons) != 1 {
			continue
		}
		r := w.Reasons[0]
		var provider string
		switch r.Code {
		case "dependency":
			if len(r.Depends) != 1 {
				continue
			}
			dep := r.Depends[0]
			switch {
			case taskPartKeyPattern.MatchString(dep):
				provider = dep
			case taskKeyPattern.MatchString(dep):
				provider = last[dep]
			default:
				provider = w.Task + ":" + dep
			}
		case "pending_result":
			if r.Status == "accepted" && r.Owner != nil {
				provider = last[r.Owner.Task]
			}
		}
		if provider != "" {
			demand[provider]++
		}
	}
	return demand
}

// SelectParts selects an optimal non-overlapping batch using Maximum-Weight Independent Set
// (exact branch-and-bound on connected components <= 24 nodes, greedy fallback above).
func SelectParts(s Snapshot, report *Report, byKey map[string]Task) {
	selectParts(s, report, byKey, nil)
}

func selectParts(s Snapshot, report *Report, byKey map[string]Task, derived []string) {
	if len(report.Compatible) < 2 {
		return
	}
	demand := Demand(report.Waiting, byKey)
	last := finalPartsByTask(byKey)
	ready := report.Compatible

	slices.SortStableFunc(ready, func(a, b Part) int {
		if p := cmp.Compare(a.PriorityTier(), b.PriorityTier()); p != 0 {
			return p
		}
		if d := cmp.Compare(demand[b.Task+":"+b.Part], demand[a.Task+":"+a.Part]); d != 0 {
			return d
		}
		if n := cmp.Compare(byKey[a.Task].Number, byKey[b.Task].Number); n != 0 {
			return n
		}
		if po := cmp.Compare(PartOrder(a.Part), PartOrder(b.Part)); po != 0 {
			return po
		}
		return strings.Compare(a.Part, b.Part)
	})

	weights := make([]int, len(ready))
	for i, p := range ready {
		key := p.Task + ":" + p.Part
		finalBonus := 0
		if last[p.Task] == key {
			finalBonus = 5
		}
		weights[i] = TierWeight(p.PriorityTier()) + 20*demand[key] + finalBonus
	}

	adj := buildConflictGraph(ready, func(repo string) []string { return s.derivedPaths(repo, derived) })
	selected := SolveMWIS(weights, adj)

	chosen := make([]Part, 0, len(ready))
	for i, p := range ready {
		if selected[i] {
			chosen = append(chosen, p)
		}
	}
	report.Compatible = chosen

	for i, p := range ready {
		if selected[i] {
			continue
		}
		reasons := candidateConflicts(p, report.Compatible, s.derivedPaths(p.Repo, derived))
		t := byKey[p.Task]
		partObj := lookupPart(t, p.Part)
		unblockText, unblockStruct := BuildUnblock(s, t, partObj, reasons, byKey, p.StackBase)
		report.Waiting = append(report.Waiting, Waiting{
			Task:        p.Task,
			Title:       p.Title,
			Part:        p.Part,
			Plan:        p.Plan,
			Repo:        p.Repo,
			State:       p.State,
			Paths:       p.Paths,
			Depends:     p.Depends,
			StackBase:   p.StackBase,
			Reason:      JoinReasonMessages(reasons),
			Reasons:     reasons,
			UnblockHint: unblockText,
			Unblock:     unblockStruct,
		})
	}
}

// BuildConflictGraph connects candidate parts that share overlapping declared paths in the same repo.
func BuildConflictGraph(ready []Part) [][]int {
	return buildConflictGraph(ready, func(string) []string { return nil })
}

func buildConflictGraph(ready []Part, derived func(string) []string) [][]int {
	n := len(ready)
	adj := make([][]int, n)
	for i := range n {
		if ready[i].Repo == "" || len(ready[i].Paths) == 0 {
			continue
		}
		for j := i + 1; j < n; j++ {
			if ready[j].Repo != ready[i].Repo || len(ready[j].Paths) == 0 {
				continue
			}
			if len(NonDerivedOverlappingPaths(ready[i].Paths, ready[j].Paths, derived(ready[i].Repo))) > 0 {
				adj[i] = append(adj[i], j)
				adj[j] = append(adj[j], i)
			}
		}
	}
	return adj
}

// SolveMWIS computes a maximum-weight independent set across all connected components.
func SolveMWIS(weights []int, adj [][]int) []bool {
	n := len(weights)
	selected := make([]bool, n)
	visited := make([]bool, n)
	queue := make([]int, 0, n)

	for start := range n {
		if visited[start] {
			continue
		}
		if len(adj[start]) == 0 {
			visited[start] = true
			selected[start] = true
			continue
		}
		comp := collectComponent(start, adj, visited, queue[:0])
		slices.Sort(comp)
		var picked []bool
		if len(comp) <= mwisExactLimit {
			picked = mwisExact(comp, weights, adj)
		} else {
			picked = mwisGreedy(comp, weights, adj)
		}
		for idx, u := range comp {
			if picked[idx] {
				selected[u] = true
			}
		}
	}
	return selected
}

func collectComponent(start int, adj [][]int, visited []bool, queue []int) []int {
	visited[start] = true
	queue = append(queue, start)
	for head := 0; head < len(queue); head++ {
		u := queue[head]
		for _, v := range adj[u] {
			if !visited[v] {
				visited[v] = true
				queue = append(queue, v)
			}
		}
	}
	comp := make([]int, len(queue))
	copy(comp, queue)
	return comp
}

func mwisExact(comp []int, weights []int, adj [][]int) []bool {
	k := len(comp)
	localIdx := make(map[int]int, k)
	for i, u := range comp {
		localIdx[u] = i
	}
	localWeights := make([]int, k)
	localAdj := make([]uint32, k)
	for i, u := range comp {
		localWeights[i] = weights[u]
		for _, v := range adj[u] {
			if j, ok := localIdx[v]; ok {
				localAdj[i] |= uint32(1) << j
			}
		}
	}
	fullMask := (uint32(1) << k) - 1
	bestWeight := -1
	var bestMask uint32

	var dfs func(rem, chosen uint32, curWeight int)
	dfs = func(rem, chosen uint32, curWeight int) {
		for rem != 0 {
			progressed := false
			for m := rem; m != 0; m &= m - 1 {
				v := bits.TrailingZeros32(m)
				bit := uint32(1) << v
				if localAdj[v]&rem == 0 {
					rem &^= bit
					chosen |= bit
					curWeight += localWeights[v]
					progressed = true
				}
			}
			if !progressed {
				break
			}
		}
		if rem == 0 {
			if curWeight > bestWeight || (curWeight == bestWeight && maskLexBetter(chosen, bestMask)) {
				bestWeight = curWeight
				bestMask = chosen
			}
			return
		}
		remWeight := 0
		for m := rem; m != 0; m &= m - 1 {
			remWeight += localWeights[bits.TrailingZeros32(m)]
		}
		if curWeight+remWeight < bestWeight {
			return
		}
		if curWeight+remWeight == bestWeight && !maskLexBetter(chosen|rem, bestMask) {
			return
		}
		v := bits.TrailingZeros32(rem)
		bit := uint32(1) << v
		dfs(rem&^bit&^localAdj[v], chosen|bit, curWeight+localWeights[v])
		dfs(rem&^bit, chosen, curWeight)
	}
	dfs(fullMask, 0, 0)

	picked := make([]bool, k)
	for i := range k {
		picked[i] = (bestMask & (uint32(1) << i)) != 0
	}
	return picked
}

func maskLexBetter(a, b uint32) bool {
	diff := a ^ b
	if diff == 0 {
		return false
	}
	lsb := diff & -diff
	return (a & lsb) != 0
}

func mwisGreedy(comp []int, weights []int, adj [][]int) []bool {
	k := len(comp)
	localIdx := make(map[int]int, k)
	for i, u := range comp {
		localIdx[u] = i
	}
	localAdj := make([][]int, k)
	remDeg := make([]int, k)
	alive := make([]bool, k)
	for i, u := range comp {
		alive[i] = true
		for _, v := range adj[u] {
			if j, ok := localIdx[v]; ok {
				localAdj[i] = append(localAdj[i], j)
			}
		}
		remDeg[i] = len(localAdj[i])
	}
	picked := make([]bool, k)
	for {
		best := -1
		for i := range k {
			if !alive[i] {
				continue
			}
			if best == -1 {
				best = i
				continue
			}
			lhs := int64(weights[comp[i]]) * int64(1+remDeg[best])
			rhs := int64(weights[comp[best]]) * int64(1+remDeg[i])
			if lhs > rhs {
				best = i
			}
		}
		if best == -1 {
			break
		}
		picked[best] = true
		eliminate := append([]int{best}, localAdj[best]...)
		for _, u := range eliminate {
			if !alive[u] {
				continue
			}
			alive[u] = false
			for _, v := range localAdj[u] {
				if alive[v] {
					remDeg[v]--
				}
			}
		}
	}
	return picked
}
