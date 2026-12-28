package merge

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"vernier/internal/gitcheck/gitcmd"
)

// StackCheckStatus classifies the verification outcome for a candidate Vernier stack v1 commit.
type StackCheckStatus int

const (
	StackCheckNotStack StackCheckStatus = iota
	StackCheckVerified
	StackCheckBlockedParent
)

// StackCheckResult reports whether a commit is a verified Vernier stack v1 or a
// canonical stack rejected because one or more parents were explicitly refused.
type StackCheckResult struct {
	Status         StackCheckStatus
	BlockedParents []string
}

// VerifiedStack checks a deterministic, content-free join of reviewed tips
// (either pending in accepted or already merged into target). The caller still
// checks every incoming ancestor. A false entry in accepted is an explicit
// refusal, including when a second review is outstanding.
func (r Engine) VerifiedStack(ctx context.Context, id, target string, accepted map[string]bool) bool {
	return r.checkStack(ctx, id, target, accepted, false).Status == StackCheckVerified
}

// CheckStack inspects a candidate Vernier stack v1 commit and distinguishes a
// canonical stack with refused parents from forged or unapproved commits.
func (r Engine) CheckStack(ctx context.Context, id, target string, accepted map[string]bool) StackCheckResult {
	return r.checkStack(ctx, id, target, accepted, true)
}

func (r Engine) checkStack(
	ctx context.Context,
	id, target string,
	accepted map[string]bool,
	diagnoseBlocked bool,
) StackCheckResult {
	if _, listed := accepted[id]; listed || !gitcmd.SHAPattern.MatchString(id) {
		return StackCheckResult{Status: StackCheckNotStack}
	}
	line, err := r.Run(ctx, "rev-list", "--parents", "-1", id, "--")
	fields := strings.Fields(line)
	if err != nil || len(fields) < 3 || fields[0] != id {
		return StackCheckResult{Status: StackCheckNotStack}
	}
	parents := fields[1:]
	if !slices.IsSorted(parents[1:]) {
		return StackCheckResult{Status: StackCheckNotStack}
	}
	seen := make(map[string]bool, len(parents))
	var blockedParents []string
	for _, parent := range parents {
		if !gitcmd.SHAPattern.MatchString(parent) || seen[parent] {
			return StackCheckResult{Status: StackCheckNotStack}
		}
		seen[parent] = true
		ok, listed := accepted[parent]
		switch {
		case listed && ok:
		case listed && !ok:
			if !diagnoseBlocked {
				return StackCheckResult{Status: StackCheckNotStack}
			}
			blockedParents = append(blockedParents, parent)
		case !gitcmd.SHAPattern.MatchString(target) || !r.Contains(ctx, parent, target):
			return StackCheckResult{Status: StackCheckNotStack}
		}
	}
	if !r.matchesStack(ctx, id, parents) {
		return StackCheckResult{Status: StackCheckNotStack}
	}
	if len(blockedParents) > 0 {
		return StackCheckResult{
			Status:         StackCheckBlockedParent,
			BlockedParents: blockedParents,
		}
	}
	return StackCheckResult{Status: StackCheckVerified}
}

// Rebuild the tree independently. Neither a message nor a matching tree
// alone is sufficient. The raw commit must have exactly the canonical headers,
// parent order and body, including a timestamp fixed by the primary parent.
func (r Engine) matchesStack(ctx context.Context, id string, parents []string) bool {
	stamp, err := r.Run(ctx, "show", "-s", "--format=%ct", parents[0], "--")
	if err != nil || stamp == "" {
		return false
	}
	plans := make([]Integration, 0, len(parents)-1)
	for _, p := range parents[1:] {
		plans = append(plans, Integration{SHA: p, CanMerge: true})
	}
	batch := r.CheckBatchCompatibility(ctx, parents[0], plans)
	if len(batch.Compatible) != len(plans) || !gitcmd.SHAPattern.MatchString(batch.CombinedTreeOID) {
		return false
	}
	identity := "Vernier Stack <stack@vernier.local> " + stamp + " +0000"
	raw := fmt.Sprintf("tree %s\nparent %s\nauthor %s\ncommitter %s\n\nVernier stack v1\n", batch.CombinedTreeOID, strings.Join(parents, "\nparent "), identity, identity)
	cmd := r.Command(ctx, "hash-object", "-t", "commit", "--stdin")
	cmd.Stdin = strings.NewReader(raw)
	got, err := cmd.Output()
	return err == nil && strings.TrimSpace(string(got)) == id
}
