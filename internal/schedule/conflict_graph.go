package schedule

import (
	"fmt"
	"slices"
	"strings"

	"vernier/internal/gitcheck"
)

type preparedDerivedRule struct {
	rule    string
	noSlash string
	isDir   bool
}

type preparedDerived struct {
	rules []preparedDerivedRule
}

func prepareDerived(derived []string) preparedDerived {
	if len(derived) == 0 {
		return preparedDerived{}
	}
	rules := make([]preparedDerivedRule, 0, len(derived))
	for _, raw := range derived {
		rule := normalizeDerivedEntry(raw)
		if rule == "" {
			continue
		}
		isDir := strings.HasSuffix(rule, "/")
		noSlash := rule
		if isDir {
			noSlash = rule[:len(rule)-1]
		}
		rules = append(rules, preparedDerivedRule{
			rule:    rule,
			noSlash: noSlash,
			isDir:   isDir,
		})
	}
	return preparedDerived{rules: rules}
}

func (d preparedDerived) matches(p string) bool {
	if len(d.rules) == 0 {
		return false
	}
	target := normalizeDerivedEntry(p)
	if target == "" {
		return false
	}
	targetNoSlash := strings.TrimSuffix(target, "/")
	for _, r := range d.rules {
		if r.isDir {
			if target == r.rule || targetNoSlash == r.noSlash || strings.HasPrefix(target, r.rule) {
				return true
			}
		} else if target == r.rule {
			return true
		}
	}
	return false
}

func nonDerivedPreparedOverlappingPaths(a, b gitcheck.PreparedScope, derived preparedDerived) []string {
	if len(derived.rules) == 0 {
		return gitcheck.OverlappingPreparedPaths(a, b)
	}
	details := gitcheck.OverlapPreparedDetails(a, b)
	if len(details) == 0 {
		return nil
	}
	var out []string
	for _, overlap := range details {
		if derived.matches(overlap.Path) &&
			literalScopeContains(overlap.Left, overlap.Path) &&
			literalScopeContains(overlap.Right, overlap.Path) {
			continue
		}
		out = append(out, overlap.Path)
	}
	return slices.Compact(out)
}

func nonDerivedPreparedOverlappingPathsPair(a, b gitcheck.PreparedScope, derivedA, derivedB preparedDerived) []string {
	if len(derivedA.rules) == 0 || len(derivedB.rules) == 0 {
		return gitcheck.OverlappingPreparedPaths(a, b)
	}
	details := gitcheck.OverlapPreparedDetails(a, b)
	if len(details) == 0 {
		return nil
	}
	var out []string
	for _, overlap := range details {
		if derivedA.matches(overlap.Path) &&
			derivedB.matches(overlap.Path) &&
			literalScopeContains(overlap.Left, overlap.Path) &&
			literalScopeContains(overlap.Right, overlap.Path) {
			continue
		}
		out = append(out, overlap.Path)
	}
	return slices.Compact(out)
}

func hasNonDerivedPreparedOverlap(a, b gitcheck.PreparedScope, derived preparedDerived) bool {
	details := gitcheck.OverlapPreparedDetails(a, b)
	if len(details) == 0 {
		return false
	}
	if len(derived.rules) == 0 {
		return true
	}
	for _, overlap := range details {
		if derived.matches(overlap.Path) &&
			literalScopeContains(overlap.Left, overlap.Path) &&
			literalScopeContains(overlap.Right, overlap.Path) {
			continue
		}
		return true
	}
	return false
}

func hasNonDerivedPreparedOverlapPair(a, b gitcheck.PreparedScope, derivedA, derivedB preparedDerived) bool {
	details := gitcheck.OverlapPreparedDetails(a, b)
	if len(details) == 0 {
		return false
	}
	if len(derivedA.rules) == 0 || len(derivedB.rules) == 0 {
		return true
	}
	for _, overlap := range details {
		if derivedA.matches(overlap.Path) &&
			derivedB.matches(overlap.Path) &&
			literalScopeContains(overlap.Left, overlap.Path) &&
			literalScopeContains(overlap.Right, overlap.Path) {
			continue
		}
		return true
	}
	return false
}

type conflictGraphState struct {
	adj     [][]int
	scopes  []gitcheck.PreparedScope
	derived map[pendingTarget]preparedDerived
}

// BuildConflictGraph connects candidate parts that share overlapping declared paths in the same repo.
func BuildConflictGraph(ready []Part) [][]int {
	return buildConflictGraph(ready, func(string) []string { return nil })
}

func buildConflictGraph(ready []Part, derived func(string) []string) [][]int {
	return buildConflictGraphState(ready, derived).adj
}

func buildConflictGraphState(ready []Part, derived func(string) []string) conflictGraphState {
	return buildConflictGraphForBranches(ready, func(repo, _ string) []string {
		return derived(repo)
	})
}

func hasBranchPairConflict(
	scopeA, scopeB gitcheck.PreparedScope,
	branchA, branchB string,
	groupDerived map[string]preparedDerived,
) bool {
	ba := strings.TrimSpace(branchA)
	bb := strings.TrimSpace(branchB)
	if ba == bb {
		return hasNonDerivedPreparedOverlap(scopeA, scopeB, groupDerived[ba])
	}
	return hasNonDerivedPreparedOverlapPair(scopeA, scopeB, groupDerived[ba], groupDerived[bb])
}

func prepareRepoGroupDerived(
	repo string,
	ready []Part,
	group []int,
	derived func(repo, branch string) []string,
	derivedByTarget *map[pendingTarget]preparedDerived,
) (map[string]preparedDerived, bool) {
	var groupDerived map[string]preparedDerived
	hasGroupDerived := false
	var seenBranch map[string]struct{}
	firstBranch := ""
	hasFirstBranch := false
	for _, idx := range group {
		branch := strings.TrimSpace(ready[idx].Branch)
		if !hasFirstBranch {
			firstBranch = branch
			hasFirstBranch = true
		} else if branch == firstBranch {
			continue
		} else {
			if seenBranch == nil {
				seenBranch = map[string]struct{}{firstBranch: {}}
			}
			if _, ok := seenBranch[branch]; ok {
				continue
			}
			seenBranch[branch] = struct{}{}
		}
		rules := prepareDerived(derived(repo, branch))
		if len(rules.rules) == 0 {
			continue
		}
		hasGroupDerived = true
		if groupDerived == nil {
			groupDerived = make(map[string]preparedDerived)
		}
		groupDerived[branch] = rules
		if *derivedByTarget == nil {
			*derivedByTarget = make(map[pendingTarget]preparedDerived)
		}
		(*derivedByTarget)[pendingTarget{repo: repo, branch: branch}] = rules
	}
	return groupDerived, hasGroupDerived
}

func buildConflictGraphForBranches(ready []Part, derived func(repo, branch string) []string) conflictGraphState {
	n := len(ready)
	adj := make([][]int, n)
	if n < 2 {
		return conflictGraphState{adj: adj}
	}

	byRepo := make(map[string][]int)
	var repoOrder []string
	for i := range n {
		repo := ready[i].Repo
		if repo == "" || len(ready[i].Paths) == 0 {
			continue
		}
		if _, ok := byRepo[repo]; !ok {
			repoOrder = append(repoOrder, repo)
		}
		byRepo[repo] = append(byRepo[repo], i)
	}

	var scopes []gitcheck.PreparedScope
	var derivedByTarget map[pendingTarget]preparedDerived
	for _, repo := range repoOrder {
		group := byRepo[repo]
		if len(group) < 2 {
			continue
		}
		if scopes == nil {
			scopes = make([]gitcheck.PreparedScope, n)
		}
		groupDerived, hasGroupDerived := prepareRepoGroupDerived(repo, ready, group, derived, &derivedByTarget)
		addRepoConflictEdges(adj, scopes, ready, group, groupDerived, hasGroupDerived)
	}
	return conflictGraphState{adj: adj, scopes: scopes, derived: derivedByTarget}
}

func addRepoConflictEdges(
	adj [][]int,
	scopes []gitcheck.PreparedScope,
	ready []Part,
	group []int,
	groupDerived map[string]preparedDerived,
	hasDerived bool,
) {
	totalPaths := 0
	hasAnyDir := false
	for _, idx := range group {
		ps := gitcheck.PrepareScope(ready[idx].Paths)
		scopes[idx] = ps
		totalPaths += len(ready[idx].Paths)
		if ps.HasDir() {
			hasAnyDir = true
		}
	}

	firstTrim := make(map[string]int, totalPaths)
	var dupTrim map[string][]int
	var byDir map[string][]int
	if hasAnyDir {
		byDir = make(map[string][]int)
	}
	for localIdx, idx := range group {
		scopes[idx].VisitNormalized(func(trim, folded string, isDir bool) {
			if first, exists := firstTrim[trim]; !exists {
				firstTrim[trim] = localIdx
			} else if first != localIdx {
				list := dupTrim[trim]
				if list == nil {
					if dupTrim == nil {
						dupTrim = make(map[string][]int)
					}
					list = []int{first, localIdx}
				} else if list[len(list)-1] != localIdx {
					list = append(list, localIdx)
				}
				dupTrim[trim] = list
			}
			if isDir {
				if list := byDir[folded]; len(list) == 0 || list[len(list)-1] != localIdx {
					byDir[folded] = append(list, localIdx)
				}
			}
		})
	}
	if len(dupTrim) == 0 && len(byDir) == 0 {
		return
	}

	seenStamp := make([]int, len(group))
	stamp := 0

	addEdge := func(a, b int) {
		if a == b || seenStamp[b] == stamp {
			return
		}
		seenStamp[b] = stamp
		ga, gb := group[a], group[b]
		if hasDerived && !hasBranchPairConflict(scopes[ga], scopes[gb], ready[ga].Branch, ready[gb].Branch, groupDerived) {
			return
		}
		adj[ga] = append(adj[ga], gb)
		adj[gb] = append(adj[gb], ga)
	}

	for a, ga := range group {
		stamp++
		seenStamp[a] = stamp
		scopes[ga].VisitNormalized(func(trim, _ string, _ bool) {
			if list := dupTrim[trim]; len(list) > 0 {
				pos, _ := slices.BinarySearch(list, a+1)
				for _, b := range list[pos:] {
					addEdge(a, b)
				}
			}
			if len(byDir) == 0 {
				return
			}
			for k := range len(trim) {
				if trim[k] != '/' {
					continue
				}
				for _, b := range byDir[trim[:k+1]] {
					addEdge(a, b)
				}
			}
		})
	}

	for _, idx := range group {
		adj[idx] = sortAndCompactInts(adj[idx])
	}
}

func sortAndCompactInts(s []int) []int {
	if len(s) < 2 {
		return s
	}
	strictlySorted := true
	for i := 1; i < len(s); i++ {
		if s[i] <= s[i-1] {
			strictlySorted = false
			break
		}
	}
	if strictlySorted {
		return s
	}
	slices.Sort(s)
	return slices.Compact(s)
}

func (g conflictGraphState) candidateConflicts(i int, ready []Part, selected []bool) []Reason {
	p := ready[i]
	if p.Repo == "" || len(p.Paths) == 0 || len(g.adj[i]) == 0 {
		return nil
	}
	targetI := pendingTarget{repo: p.Repo, branch: strings.TrimSpace(p.Branch)}
	derivedI := g.derived[targetI]
	var reasons []Reason
	for _, j := range g.adj[i] {
		if !selected[j] {
			continue
		}
		sel := ready[j]
		targetJ := pendingTarget{repo: sel.Repo, branch: strings.TrimSpace(sel.Branch)}
		var overlap []string
		if targetI == targetJ {
			overlap = nonDerivedPreparedOverlappingPaths(g.scopes[i], g.scopes[j], derivedI)
		} else {
			overlap = nonDerivedPreparedOverlappingPathsPair(g.scopes[i], g.scopes[j], derivedI, g.derived[targetJ])
		}
		if len(overlap) > 0 {
			reasons = append(reasons, Reason{
				Code:    "path_conflict",
				Message: fmt.Sprintf("общий путь %s с предложенной частью %s %s (ещё не запущена)", strings.Join(overlap, ", "), sel.Task, sel.Part),
				Paths:   overlap,
				Owner: &Owner{
					Kind: "compatible_part",
					Task: sel.Task,
					Part: sel.Part,
				},
			})
		}
	}
	return reasons
}
