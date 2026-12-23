package merge

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"vernier/internal/gitcheck/gitcmd"
)

// VerifiedStack checks a deterministic, content-free join of reviewed tips.
// The caller still checks every incoming ancestor. A false entry in accepted
// is an explicit refusal, including when a second review is outstanding.
func (r Engine) VerifiedStack(ctx context.Context, id, target string, accepted map[string]bool) bool {
	if _, listed := accepted[id]; listed || !gitcmd.SHAPattern.MatchString(id) {
		return false
	}
	line, err := r.Run(ctx, "rev-list", "--parents", "-1", id, "--")
	fields := strings.Fields(line)
	if err != nil || len(fields) < 3 || fields[0] != id {
		return false
	}
	parents := fields[1:]
	if !slices.IsSorted(parents[1:]) {
		return false
	}
	hasAccepted := false
	seen := make(map[string]bool, len(parents))
	for _, parent := range parents {
		if !gitcmd.SHAPattern.MatchString(parent) || seen[parent] {
			return false
		}
		seen[parent] = true
		if ok, listed := accepted[parent]; listed {
			if !ok {
				return false
			}
			hasAccepted = true
		} else if !gitcmd.SHAPattern.MatchString(target) || !r.Contains(ctx, parent, target) {
			return false
		}
	}
	if !hasAccepted {
		return false
	}
	return r.matchesStack(ctx, id, parents)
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
