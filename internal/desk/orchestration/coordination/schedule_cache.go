package coordination

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"vernier/internal/desk/dbgen"
	"vernier/internal/schedule"
)

const (
	scheduleCacheBuildTimeout = 30 * time.Second
	scheduleTargetHeadTimeout = 2 * time.Second
)

type scheduleCacheKey struct {
	rev          int64
	activeBranch string
	targetHead   string
	prioritySig  string
}

type scheduleFlight struct {
	done   chan struct{}
	report schedule.Report
	raw    json.RawMessage
	err    error
}

type scheduleCache struct {
	mu        sync.Mutex
	hasCached bool
	cachedKey scheduleCacheKey
	cachedRep schedule.Report
	cachedRaw json.RawMessage
	inFlight  map[scheduleCacheKey]*scheduleFlight
}

// CachedScheduleReport returns a (rev, targetHead)-cached, singleflight-coalesced schedule report.
func (a *Services) CachedScheduleReport(ctx context.Context) (schedule.Report, error) {
	rep, _, err := a.CachedScheduleReportWithState(ctx)
	return rep, err
}

// CachedScheduleReportWithState returns the cached, singleflight-coalesced schedule.Report and
// open-state JSON snapshot keyed by desk revision, active branch, repo target heads and priorities.
func (a *Services) CachedScheduleReportWithState(ctx context.Context) (schedule.Report, json.RawMessage, error) {
	if a == nil || a.DB == nil {
		return schedule.Report{}, nil, errors.New("база данных не инициализирована")
	}
	rev, err := dbgen.New(a.DB).GetDeskRev(ctx)
	if err != nil {
		return schedule.Report{}, nil, err
	}
	a.observeRev(rev)

	key, cacheable := a.resolveScheduleCacheKey(ctx, rev)
	if !cacheable {
		return a.buildScheduleReportWithState(ctx)
	}
	return a.scheduleCache.getOrBuild(ctx, key, a.buildScheduleReportWithState)
}

// InvalidateScheduleCache clears the cached schedule report so the next lookup recomputes it.
func (a *Services) InvalidateScheduleCache() {
	if a == nil {
		return
	}
	a.scheduleCache.invalidate()
}

func (c *scheduleCache) invalidate() {
	c.mu.Lock()
	c.hasCached = false
	c.cachedKey = scheduleCacheKey{}
	c.cachedRep = schedule.Report{}
	c.cachedRaw = nil
	c.mu.Unlock()
}

func (c *scheduleCache) getOrBuild(
	ctx context.Context,
	key scheduleCacheKey,
	build func(context.Context) (schedule.Report, json.RawMessage, error),
) (schedule.Report, json.RawMessage, error) {
	c.mu.Lock()
	if c.hasCached && c.cachedKey == key {
		rep := deepCloneScheduleReport(c.cachedRep)
		raw := bytes.Clone(c.cachedRaw)
		c.mu.Unlock()
		return rep, raw, nil
	}
	if err := ctx.Err(); err != nil {
		c.mu.Unlock()
		return schedule.Report{}, nil, err
	}
	flight, exists := c.inFlight[key]
	if !exists {
		if c.inFlight == nil {
			c.inFlight = make(map[scheduleCacheKey]*scheduleFlight)
		}
		flight = &scheduleFlight{done: make(chan struct{})}
		c.inFlight[key] = flight
		go func() {
			runCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), scheduleCacheBuildTimeout)
			defer cancel()
			rep, raw, bErr := build(runCtx)
			c.finishFlight(key, flight, rep, raw, bErr)
		}()
	}
	c.mu.Unlock()

	select {
	case <-ctx.Done():
		return schedule.Report{}, nil, ctx.Err()
	case <-flight.done:
		if flight.err != nil {
			return deepCloneScheduleReport(flight.report), bytes.Clone(flight.raw), flight.err
		}
		return deepCloneScheduleReport(flight.report), bytes.Clone(flight.raw), nil
	}
}

func (c *scheduleCache) finishFlight(
	key scheduleCacheKey,
	flight *scheduleFlight,
	rep schedule.Report,
	raw json.RawMessage,
	err error,
) {
	flight.report = rep
	flight.raw = raw
	flight.err = err
	c.mu.Lock()
	if err == nil && rep.Failure == nil && (!c.hasCached || key.rev >= c.cachedKey.rev) {
		c.hasCached = true
		c.cachedKey = key
		c.cachedRep = deepCloneScheduleReport(rep)
		c.cachedRaw = bytes.Clone(raw)
	}
	delete(c.inFlight, key)
	c.mu.Unlock()
	close(flight.done)
}

func (a *Services) resolveScheduleCacheKey(ctx context.Context, rev int64) (scheduleCacheKey, bool) {
	var activeBranch string
	if a.BranchResolver != nil {
		activeBranch = strings.TrimSpace(a.ActiveBranch())
	}
	targetHead, ok := a.resolveScheduleTargetHead(ctx, activeBranch)
	if !ok {
		return scheduleCacheKey{}, false
	}
	var prioritySig string
	if eng := a.CoordinatorEngine(); eng != nil {
		prioritySig = formatTaskPrioritySignature(eng.ExecutionConfig().TaskPriorities)
	}
	return scheduleCacheKey{
		rev:          rev,
		activeBranch: activeBranch,
		targetHead:   targetHead,
		prioritySig:  prioritySig,
	}, true
}

func (a *Services) resolveScheduleTargetHead(ctx context.Context, activeBranch string) (string, bool) {
	if len(a.Repos) == 0 {
		return "", true
	}
	headCtx, cancel := context.WithTimeout(ctx, scheduleTargetHeadTimeout)
	defer cancel()

	keys := slices.Sorted(maps.Keys(a.Repos))
	var b strings.Builder
	for _, k := range keys {
		r := a.Repos[k]
		if strings.TrimSpace(r.Path) == "" {
			continue
		}
		branches := make([]string, 0, 2)
		if rb := strings.TrimSpace(r.Branch); rb != "" {
			branches = append(branches, rb)
		}
		if activeBranch != "" && !slices.Contains(branches, activeBranch) {
			branches = append(branches, activeBranch)
		}
		for _, br := range branches {
			sha, err := r.Head(headCtx, br)
			if err != nil {
				return "", false
			}
			b.WriteString(k)
			b.WriteByte('=')
			b.WriteString(br)
			b.WriteByte(':')
			b.WriteString(sha)
			b.WriteByte(';')
		}
	}
	return b.String(), true
}

func (a *Services) buildScheduleReportWithState(ctx context.Context) (schedule.Report, json.RawMessage, error) {
	rawState, err := a.ReadOpenState(ctx)
	if err != nil {
		return schedule.Report{}, nil, err
	}
	repos := make(map[string]schedule.Repo, len(a.Repos))
	for k, r := range a.Repos {
		repos[k] = schedule.Repo{Path: r.Path, Branch: r.Branch}
	}
	snap, err := schedule.DecodeSnapshotWithPrefix(rawState, repos, effectiveTaskPrefix(a))
	if err != nil {
		return schedule.Report{}, rawState, err
	}
	if a.BranchResolver != nil {
		if ab := a.ActiveBranch(); ab != "" {
			snap.ActiveBranch = ab
		}
	}
	a.CoordinatorEngine().applyTaskPriorities(&snap)
	snap.LoadRepoDerivedPaths(ctx)
	report := schedule.Build(ctx, snap, "", schedule.Options{})
	if report.Failure != nil {
		return report, rawState, report.Failure
	}
	return report, rawState, nil
}

func formatTaskPrioritySignature(priorities map[string]string) string {
	if len(priorities) == 0 {
		return ""
	}
	keys := slices.Sorted(maps.Keys(priorities))
	var b strings.Builder
	for _, k := range keys {
		b.WriteString(k)
		b.WriteByte('=')
		b.WriteString(priorities[k])
		b.WriteByte(';')
	}
	return b.String()
}

func deepCloneScheduleReport(rep schedule.Report) schedule.Report {
	out := rep
	if rep.Compatible != nil {
		out.Compatible = make([]schedule.Part, len(rep.Compatible))
		for i, p := range rep.Compatible {
			out.Compatible[i] = cloneSchedulePart(p)
		}
	}
	if rep.Waiting != nil {
		out.Waiting = make([]schedule.Waiting, len(rep.Waiting))
		for i, w := range rep.Waiting {
			out.Waiting[i] = cloneScheduleWaiting(w)
		}
	}
	if rep.Active != nil {
		out.Active = make([]schedule.Active, len(rep.Active))
		for i, a := range rep.Active {
			a.Paths = slices.Clone(a.Paths)
			out.Active[i] = a
		}
	}
	out.BusyHolders = slices.Clone(rep.BusyHolders)
	return out
}

func cloneSchedulePart(p schedule.Part) schedule.Part {
	p.Paths = slices.Clone(p.Paths)
	p.Depends = slices.Clone(p.Depends)
	p.StackBase = cloneScheduleStackBase(p.StackBase)
	return p
}

func cloneScheduleWaiting(w schedule.Waiting) schedule.Waiting {
	w.Paths = slices.Clone(w.Paths)
	w.Depends = slices.Clone(w.Depends)
	w.StackBase = cloneScheduleStackBase(w.StackBase)
	if w.Unblock != nil {
		u := *w.Unblock
		w.Unblock = &u
	}
	if w.Reasons != nil {
		reasons := make([]schedule.Reason, len(w.Reasons))
		for i, r := range w.Reasons {
			r.Paths = slices.Clone(r.Paths)
			r.Drifts = slices.Clone(r.Drifts)
			r.Depends = slices.Clone(r.Depends)
			r.Files = slices.Clone(r.Files)
			r.Providers = slices.Clone(r.Providers)
			if r.Owner != nil {
				owner := *r.Owner
				r.Owner = &owner
			}
			reasons[i] = r
		}
		w.Reasons = reasons
	}
	return w
}

func cloneScheduleStackBase(sb *schedule.StackBase) *schedule.StackBase {
	if sb == nil {
		return nil
	}
	cp := *sb
	cp.ExtraParents = slices.Clone(sb.ExtraParents)
	return &cp
}
