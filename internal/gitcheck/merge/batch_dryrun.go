package merge

import (
	"context"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"vernier/internal/gitcheck/gitcmd"

	"golang.org/x/sync/singleflight"
)

const (
	batchDryRunCacheTTL = 30 * time.Second
	batchDryRunCacheCap = 32
	batchDryRunMaxPlans = 24
)

type cachedBatchDryRun struct {
	result BatchCompatibility
	until  time.Time
}

var batchDryRunCache struct {
	mu      sync.Mutex
	entries map[string]cachedBatchDryRun
	flight  singleflight.Group
}

func batchDryRunKey(r Engine, targetHead string, plans []Integration) string {
	parts := make([]string, 0, len(plans))
	for _, p := range plans {
		parts = append(parts, p.Source+":"+p.SHA+":"+p.SyncHead)
	}
	sort.Strings(parts)
	var b strings.Builder
	b.WriteString(r.Key)
	b.WriteByte('\x00')
	b.WriteString(r.Path)
	b.WriteByte('\x00')
	b.WriteString(r.Branch)
	b.WriteByte('\x00')
	b.WriteString(targetHead)
	for _, part := range parts {
		b.WriteByte('\x00')
		b.WriteString(part)
	}
	return b.String()
}

func cloneBatchCompatibility(in BatchCompatibility) BatchCompatibility {
	out := BatchCompatibility{
		TargetHead:      in.TargetHead,
		Compatible:      make([]Integration, len(in.Compatible)),
		CombinedTreeOID: in.CombinedTreeOID,
		CombinedCommit:  in.CombinedCommit,
	}
	for i, p := range in.Compatible {
		p.Commits = slices.Clone(p.Commits)
		p.Tasks = slices.Clone(p.Tasks)
		p.Warnings = slices.Clone(p.Warnings)
		p.Conflicts = slices.Clone(p.Conflicts)
		p.BatchConflicts = slices.Clone(p.BatchConflicts)
		out.Compatible[i] = p
	}
	if len(in.Conflicts) > 0 {
		out.Conflicts = make([]BatchConflict, len(in.Conflicts))
		for i, c := range in.Conflicts {
			c.Plan.Commits = slices.Clone(c.Plan.Commits)
			c.Plan.Tasks = slices.Clone(c.Plan.Tasks)
			c.Plan.Warnings = slices.Clone(c.Plan.Warnings)
			c.Plan.Conflicts = slices.Clone(c.Plan.Conflicts)
			c.Plan.BatchConflicts = slices.Clone(c.Plan.BatchConflicts)
			c.Conflicts = slices.Clone(c.Conflicts)
			out.Conflicts[i] = c
		}
	}
	return out
}

func lookupBatchDryRun(key string) (BatchCompatibility, bool) {
	now := time.Now()
	batchDryRunCache.mu.Lock()
	defer batchDryRunCache.mu.Unlock()
	if entry, ok := batchDryRunCache.entries[key]; ok && now.Before(entry.until) {
		return cloneBatchCompatibility(entry.result), true
	}
	return BatchCompatibility{}, false
}

func storeBatchDryRun(key string, res BatchCompatibility) {
	now := time.Now()
	batchDryRunCache.mu.Lock()
	defer batchDryRunCache.mu.Unlock()
	if batchDryRunCache.entries == nil {
		batchDryRunCache.entries = make(map[string]cachedBatchDryRun)
	}
	for k, v := range batchDryRunCache.entries {
		if !now.Before(v.until) {
			delete(batchDryRunCache.entries, k)
		}
	}
	if len(batchDryRunCache.entries) >= batchDryRunCacheCap {
		var oldestKey string
		var oldestTime time.Time
		for k, v := range batchDryRunCache.entries {
			if oldestTime.IsZero() || v.until.Before(oldestTime) {
				oldestKey, oldestTime = k, v.until
			}
		}
		delete(batchDryRunCache.entries, oldestKey)
	}
	batchDryRunCache.entries[key] = cachedBatchDryRun{
		result: cloneBatchCompatibility(res),
		until:  now.Add(batchDryRunCacheTTL),
	}
}

func clearBatchDryRunCache() {
	batchDryRunCache.mu.Lock()
	batchDryRunCache.entries = nil
	batchDryRunCache.mu.Unlock()
}

// CheckBatchCompatibilityDryRun returns a TTL-cached contactless git merge-tree compatibility result
// for a set of mergeable plans. The cache key binds repository identity, targetHead, and sorted branch tips
// so any commit or target ref change immediately invalidates previous results.
func (r Engine) CheckBatchCompatibilityDryRun(ctx context.Context, targetHead string, plans []Integration) BatchCompatibility {
	if !gitcmd.SHAPattern.MatchString(targetHead) || len(plans) == 0 {
		return BatchCompatibility{TargetHead: targetHead, Compatible: []Integration{}}
	}
	ready := make([]Integration, 0, len(plans))
	for _, p := range plans {
		if !p.CanMerge || len(p.Warnings) > 0 || p.MergeBlocked != "" || len(p.Conflicts) > 0 || !gitcmd.SHAPattern.MatchString(p.SHA) || strings.TrimSpace(p.Source) == "" {
			continue
		}
		if p.TargetHead != "" && p.TargetHead != targetHead {
			continue
		}
		ready = append(ready, p)
	}
	if len(ready) == 0 {
		return BatchCompatibility{TargetHead: targetHead, Compatible: []Integration{}}
	}
	key := batchDryRunKey(r, targetHead, ready)
	if cached, ok := lookupBatchDryRun(key); ok {
		return cached
	}
	resCh := batchDryRunCache.flight.DoChan(key, func() (any, error) {
		if cached, ok := lookupBatchDryRun(key); ok {
			return cached, nil
		}
		checkCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		compat := r.CheckBatchCompatibility(checkCtx, targetHead, ready)
		if checkCtx.Err() == nil {
			storeBatchDryRun(key, compat)
		}
		return compat, nil
	})
	select {
	case <-ctx.Done():
		return BatchCompatibility{TargetHead: targetHead, Compatible: []Integration{}}
	case res := <-resCh:
		if res.Val == nil {
			return BatchCompatibility{TargetHead: targetHead, Compatible: []Integration{}}
		}
		return cloneBatchCompatibility(res.Val.(BatchCompatibility))
	}
}

type batchPlanKey struct {
	source   string
	sha      string
	syncHead string
}

// AnnotateBatchCompatibility runs contactless dry-run merge-tree checks across ready plans
// grouped by TargetHead and populates BatchCompatible, BatchSize, BatchConflicts, and BatchReason.
// It never mutates refs, index, or the working tree, and never runs external eval commands.
func (r Engine) AnnotateBatchCompatibility(ctx context.Context, plans []Integration) {
	if len(plans) < 2 {
		return
	}
	byHead := make(map[string][]int)
	for i := range plans {
		plans[i].BatchCompatible = false
		plans[i].BatchConflicts = nil
		plans[i].BatchReason = ""
		plans[i].BatchSize = 0
		p := plans[i]
		if !p.CanMerge || len(p.Warnings) > 0 || p.MergeBlocked != "" || len(p.Conflicts) > 0 {
			continue
		}
		if !gitcmd.SHAPattern.MatchString(p.TargetHead) || !gitcmd.SHAPattern.MatchString(p.SHA) || strings.TrimSpace(p.Source) == "" {
			continue
		}
		byHead[p.TargetHead] = append(byHead[p.TargetHead], i)
	}
	for targetHead, indices := range byHead {
		if len(indices) < 2 || ctx.Err() != nil {
			continue
		}
		candidates := make([]Integration, 0, min(len(indices), batchDryRunMaxPlans))
		seenSource := make(map[string]struct{}, len(indices))
		for _, idx := range indices {
			src := plans[idx].Source
			if _, dup := seenSource[src]; dup {
				continue
			}
			seenSource[src] = struct{}{}
			candidates = append(candidates, plans[idx])
			if len(candidates) >= batchDryRunMaxPlans {
				break
			}
		}
		if len(candidates) < 2 {
			continue
		}
		compat := r.CheckBatchCompatibilityDryRun(ctx, targetHead, candidates)
		compatibleKeys := make(map[batchPlanKey]struct{}, len(compat.Compatible))
		for _, p := range compat.Compatible {
			compatibleKeys[batchPlanKey{source: p.Source, sha: p.SHA, syncHead: p.SyncHead}] = struct{}{}
		}
		conflictByKey := make(map[batchPlanKey]BatchConflict, len(compat.Conflicts))
		for _, c := range compat.Conflicts {
			conflictByKey[batchPlanKey{source: c.Plan.Source, sha: c.Plan.SHA, syncHead: c.Plan.SyncHead}] = c
		}
		batchSize := len(compat.Compatible)
		for _, idx := range indices {
			k := batchPlanKey{source: plans[idx].Source, sha: plans[idx].SHA, syncHead: plans[idx].SyncHead}
			if _, ok := compatibleKeys[k]; ok && batchSize >= 2 {
				plans[idx].BatchCompatible = true
				plans[idx].BatchSize = batchSize
				continue
			}
			if c, ok := conflictByKey[k]; ok {
				plans[idx].BatchCompatible = false
				plans[idx].BatchConflicts = slices.Clone(c.Conflicts)
				plans[idx].BatchReason = c.Reason
			}
		}
	}
}

// ClearBatchDryRunCache empties the process-local dry-run compatibility cache.
func ClearBatchDryRunCache() {
	clearBatchDryRunCache()
}

// BatchDryRunKey computes the deterministic cache key for a batch dry-run check.
func BatchDryRunKey(r Engine, targetHead string, plans []Integration) string {
	return batchDryRunKey(r, targetHead, plans)
}

// LookupBatchDryRun reads one cached dry-run compatibility result by key.
func LookupBatchDryRun(key string) (BatchCompatibility, bool) {
	return lookupBatchDryRun(key)
}
