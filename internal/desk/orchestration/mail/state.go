// Package mail composes the authorized Desk snapshot and workflow HTTP endpoints.
package mail

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/project"
	"vernier/internal/desk/reviewpolicy"
	"vernier/internal/desk/riskpath"
	"vernier/internal/gitcheck"
)

const (
	StateModeFull    = "full"
	StateModeSummary = "summary"

	defaultStateCacheMaxEntries = 16
	stateCacheLoadTimeout       = 30 * time.Second
)

// StateSnapshot is the typed response returned by GET /api/state.
type StateSnapshot struct {
	Projects          []project.ProjectEntry              `json:"projects,omitempty"`
	ProjectID         string                              `json:"projectId,omitempty"`
	RepositoryID      string                              `json:"repositoryId,omitempty"`
	BaseBranch        string                              `json:"base_branch,omitempty"`
	ActiveBranch      string                              `json:"active_branch,omitempty"`
	CheckoutBranch    string                              `json:"checkout_branch,omitempty"`
	CheckoutDirty     bool                                `json:"checkout_dirty,omitempty"`
	BinaryStale       bool                                `json:"binary_stale" required:"false" doc:"True when the running vrn-desk binary lags behind repository sources or target branch HEAD"`
	BinaryStaleReason string                              `json:"binary_stale_reason,omitempty" doc:"Optional diagnostic explaining why the vrn-desk binary is stale"`
	Merges            []gitcheck.Integration              `json:"merges"`
	Unblocks          map[string]DecisionUnblocks         `json:"unblocks"`
	Risks             map[string]reviewpolicy.RiskProfile `json:"risks,omitempty"`
	Project           string                              `json:"project"`
	TaskPrefix        string                              `json:"task_prefix,omitempty"`
	Data              json.RawMessage                     `json:"data"`
	Repos             map[string]gitcheck.Repository      `json:"repos"`
	Scope             string                              `json:"scope"`
	MergeOrigin       string                              `json:"mergeOrigin,omitempty"`
}

// StateOptions controls optional payload projection for GET /api/state.
type StateOptions struct {
	Mode             string
	ClosedLimit      int
	IncludeSources   bool
	OmitLetterBodies bool
}

// DefaultStateOptions returns the full backward-compatible snapshot options.
func DefaultStateOptions() StateOptions {
	return StateOptions{
		Mode:           StateModeFull,
		ClosedLimit:    -1,
		IncludeSources: true,
	}
}

func normalizeStateOptions(opts StateOptions) StateOptions {
	mode := strings.ToLower(strings.TrimSpace(opts.Mode))
	if mode != StateModeSummary {
		mode = StateModeFull
	}
	closedLimit := opts.ClosedLimit
	if closedLimit < 0 {
		closedLimit = -1
	}
	return StateOptions{
		Mode:             mode,
		ClosedLimit:      closedLimit,
		IncludeSources:   opts.IncludeSources,
		OmitLetterBodies: opts.OmitLetterBodies,
	}
}

// StateSource reads raw desk state, project metadata, active integrations and review policy.
type StateSource interface {
	ReadRawState(ctx context.Context) (json.RawMessage, error)
	Metadata(ctx context.Context) StateSnapshot
	Integrations(ctx context.Context, raw json.RawMessage) []gitcheck.Integration
	RiskPolicy() reviewpolicy.RiskPolicy
}

// SummaryStateSource is an optional extension of StateSource backed by a
// specialized SQL query that trims bulky fields and excess closed tasks in PostgreSQL.
type SummaryStateSource interface {
	ReadSummaryRawState(ctx context.Context, opts StateOptions) (json.RawMessage, error)
}

// RevisionedStateSource is an optional extension of StateSource that reports
// the current desk revision cheaply before reading the full state payload.
type RevisionedStateSource interface {
	Revision(ctx context.Context) (int64, error)
}

// StateEnricher filters state for non-operator principals and annotates priorities and merge warnings.
type StateEnricher interface {
	FilterAgent(raw json.RawMessage) (json.RawMessage, error)
	AnnotatePriorities(raw json.RawMessage) (json.RawMessage, error)
	AnnotateMergeWarnings(raw json.RawMessage, repos map[string]gitcheck.Repository) (json.RawMessage, error)
}

type stateCacheKey struct {
	rev              int64
	canSeePrivate    bool
	mode             string
	closedLimit      int
	includeSources   bool
	omitLetterBodies bool
}

func (k stateCacheKey) flightKey() string {
	visibility := "shared"
	if k.canSeePrivate {
		visibility = "private"
	}
	src := "nosrc"
	if k.includeSources {
		src = "src"
	}
	bodies := "bodies"
	if k.omitLetterBodies {
		bodies = "nobodies"
	}
	return fmt.Sprintf("%d:%s:%s:%d:%s:%s", k.rev, visibility, k.mode, k.closedLimit, src, bodies)
}

type cachedStatePayload struct {
	raw            json.RawMessage
	fromSummarySQL bool
	unblocks       map[string]DecisionUnblocks
	lastUsed       uint64
}

// StateCache is a bounded rev-keyed singleflight cache for DB-derived state payloads.
// Git metadata and integrations remain live so local branch switches never serve stale merges.
type StateCache struct {
	mu         sync.Mutex
	maxEntries int
	maxRev     int64
	clock      uint64
	entries    map[stateCacheKey]*cachedStatePayload
	group      singleflight.Group
}

// NewStateCache constructs a bounded state cache with default capacity.
func NewStateCache() *StateCache {
	return NewStateCacheWithLimit(defaultStateCacheMaxEntries)
}

// NewStateCacheWithLimit constructs a bounded state cache holding at most maxEntries keys.
func NewStateCacheWithLimit(maxEntries int) *StateCache {
	if maxEntries <= 0 {
		maxEntries = defaultStateCacheMaxEntries
	}
	return &StateCache{
		maxEntries: maxEntries,
		entries:    make(map[stateCacheKey]*cachedStatePayload, maxEntries),
	}
}

func (c *StateCache) get(key stateCacheKey) (cachedStatePayload, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[key]
	if !ok {
		return cachedStatePayload{}, false
	}
	c.clock++
	entry.lastUsed = c.clock
	return cloneCachedStatePayload(*entry), true
}

func (c *StateCache) put(key stateCacheKey, val cachedStatePayload) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if key.rev > c.maxRev {
		c.maxRev = key.rev
		for k := range c.entries {
			if k.rev < c.maxRev {
				delete(c.entries, k)
			}
		}
	} else if key.rev < c.maxRev {
		return
	}
	c.clock++
	stored := cloneCachedStatePayload(val)
	stored.lastUsed = c.clock
	c.entries[key] = &stored
	for len(c.entries) > c.maxEntries {
		var oldestKey stateCacheKey
		var oldestClock uint64
		first := true
		for k, v := range c.entries {
			if first || v.lastUsed < oldestClock {
				oldestKey = k
				oldestClock = v.lastUsed
				first = false
			}
		}
		delete(c.entries, oldestKey)
	}
}

func cloneCachedStatePayload(in cachedStatePayload) cachedStatePayload {
	return cachedStatePayload{
		raw:            json.RawMessage(bytes.Clone(in.raw)),
		fromSummarySQL: in.fromSummarySQL,
		unblocks:       cloneUnblocksMap(in.unblocks),
		lastUsed:       in.lastUsed,
	}
}

func cloneUnblocksMap(in map[string]DecisionUnblocks) map[string]DecisionUnblocks {
	if in == nil {
		return nil
	}
	out := make(map[string]DecisionUnblocks, len(in))
	for k, v := range in {
		cloned := DecisionUnblocks{
			Count:           v.Count,
			DependsOnOption: v.DependsOnOption,
			Tasks:           slices.Clone(v.Tasks),
		}
		if len(v.ByOption) > 0 {
			cloned.ByOption = make([]OptionUnblocks, len(v.ByOption))
			for i, opt := range v.ByOption {
				cloned.ByOption[i] = OptionUnblocks{
					Option: opt.Option,
					Count:  opt.Count,
					Tasks:  slices.Clone(opt.Tasks),
				}
			}
		}
		out[k] = cloned
	}
	return out
}

// State reads current project metadata on every request, including after a branch switch.
type State struct {
	Source   StateSource
	Enricher StateEnricher
	Cache    *StateCache
}

func (s State) Snapshot(ctx context.Context) (StateSnapshot, error) {
	return s.SnapshotWithOptions(ctx, DefaultStateOptions())
}

func (s State) SnapshotWithOptions(ctx context.Context, opts StateOptions) (StateSnapshot, error) {
	normOpts := normalizeStateOptions(opts)
	canSeePrivate := deskkit.PrincipalFromContext(ctx).CanReviewOrMerge()

	loaded, err := s.loadDBState(ctx, normOpts, canSeePrivate)
	if err != nil {
		return StateSnapshot{}, err
	}
	raw := loaded.raw
	raw, err = s.Enricher.AnnotatePriorities(raw)
	if err != nil {
		return StateSnapshot{}, err
	}
	snapshot := s.Source.Metadata(ctx)
	raw, err = s.Enricher.AnnotateMergeWarnings(raw, snapshot.Repos)
	if err != nil {
		return StateSnapshot{}, err
	}
	policy := s.Source.RiskPolicy()
	snapshot.TaskPrefix = policy.EffectiveTaskPrefix()
	raw, err = applyTaskPrefixToStateData(raw, snapshot.TaskPrefix)
	if err != nil {
		return StateSnapshot{}, err
	}
	snapshot.Merges = s.Source.Integrations(ctx, raw)
	snapshot.Unblocks = loaded.unblocks
	snapshot.Risks = reviewpolicy.ComputeRisksWithPolicy(raw, policy)
	if loaded.fromSummarySQL {
		snapshot.Data = raw
	} else {
		projected, err := projectStateData(raw, normOpts)
		if err != nil {
			return StateSnapshot{}, err
		}
		snapshot.Data = projected
	}
	return snapshot, nil
}

func (s State) loadDBState(ctx context.Context, opts StateOptions, canSeePrivate bool) (cachedStatePayload, error) {
	if s.Cache == nil {
		return s.readAndFilterState(ctx, opts, canSeePrivate)
	}
	revSource, ok := s.Source.(RevisionedStateSource)
	if !ok {
		return s.readAndFilterState(ctx, opts, canSeePrivate)
	}
	rev, err := revSource.Revision(ctx)
	if err != nil {
		return cachedStatePayload{}, err
	}
	if rev <= 0 {
		return s.readAndFilterState(ctx, opts, canSeePrivate)
	}
	key := stateCacheKey{
		rev:              rev,
		canSeePrivate:    canSeePrivate,
		mode:             opts.Mode,
		closedLimit:      opts.ClosedLimit,
		includeSources:   opts.IncludeSources,
		omitLetterBodies: opts.OmitLetterBodies,
	}
	if hit, found := s.Cache.get(key); found {
		return hit, nil
	}
	if err := ctx.Err(); err != nil {
		return cachedStatePayload{}, err
	}
	ch := s.Cache.group.DoChan(key.flightKey(), func() (any, error) {
		if hit, found := s.Cache.get(key); found {
			return hit, nil
		}
		loadCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), stateCacheLoadTimeout)
		defer cancel()
		loaded, loadErr := s.readAndFilterState(loadCtx, opts, canSeePrivate)
		if loadErr != nil {
			return nil, loadErr
		}
		s.Cache.put(key, loaded)
		return loaded, nil
	})
	select {
	case <-ctx.Done():
		return cachedStatePayload{}, ctx.Err()
	case res := <-ch:
		if res.Err != nil {
			return cachedStatePayload{}, res.Err
		}
		return cloneCachedStatePayload(res.Val.(cachedStatePayload)), nil
	}
}

func (s State) readAndFilterState(ctx context.Context, opts StateOptions, canSeePrivate bool) (cachedStatePayload, error) {
	var (
		raw            json.RawMessage
		fromSummarySQL bool
		err            error
	)
	if opts.Mode == StateModeSummary {
		if summarySource, ok := s.Source.(SummaryStateSource); ok {
			raw, err = summarySource.ReadSummaryRawState(ctx, opts)
			fromSummarySQL = true
		} else {
			raw, err = s.Source.ReadRawState(ctx)
		}
	} else {
		raw, err = s.Source.ReadRawState(ctx)
	}
	if err != nil {
		return cachedStatePayload{}, err
	}
	if !canSeePrivate {
		raw, err = s.Enricher.FilterAgent(raw)
		if err != nil {
			return cachedStatePayload{}, err
		}
	}
	if opts.OmitLetterBodies {
		raw, err = omitLetterBodiesFromStateData(raw)
		if err != nil {
			return cachedStatePayload{}, err
		}
	}
	return cachedStatePayload{
		raw:            raw,
		fromSummarySQL: fromSummarySQL,
		unblocks:       ComputeUnblocks(raw),
	}, nil
}

func hasNonNullJSON(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null"))
}

func applyTaskPrefixToStateData(raw json.RawMessage, prefix string) (json.RawMessage, error) {
	if len(raw) == 0 {
		return raw, nil
	}
	normPrefix := riskpath.NormalizeTaskPrefix(prefix)
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil {
		return raw, nil
	}
	rawTasks, ok := doc["tasks"]
	if !ok || !hasNonNullJSON(rawTasks) {
		return raw, nil
	}
	var tasks []map[string]json.RawMessage
	if err := json.Unmarshal(rawTasks, &tasks); err != nil || len(tasks) == 0 {
		return raw, nil
	}
	changed := false
	for _, task := range tasks {
		if rewriteTaskPrefixLinks(task, normPrefix) {
			changed = true
		}
	}
	if !changed {
		return raw, nil
	}
	encodedTasks, err := json.Marshal(tasks)
	if err != nil {
		return nil, err
	}
	doc["tasks"] = encodedTasks
	return json.Marshal(doc)
}

func rewriteTaskPrefixLinks(task map[string]json.RawMessage, prefix string) bool {
	changed := rewriteTaskKeyField(task, "superseded_by", "superseded_by_number", prefix)
	if rawParts, ok := task["parts"]; ok && hasNonNullJSON(rawParts) {
		if rewritten, partsChanged := rewritePartTaskLinks(rawParts, prefix); partsChanged {
			task["parts"] = rewritten
			changed = true
		}
	}
	if rawChecks, ok := task["input_checks"]; ok && hasNonNullJSON(rawChecks) {
		if rewritten, checksChanged := rewriteInputCheckArrayTaskLinks(rawChecks, prefix); checksChanged {
			task["input_checks"] = rewritten
			changed = true
		}
	}
	return changed
}

func rewriteTaskKeyField(obj map[string]json.RawMessage, keyField, numField, prefix string) bool {
	num := jsonInt64Field(obj, numField)
	cur := jsonStringField(obj, keyField)
	if num <= 0 && cur != "" {
		if parsed, ok := riskpath.ParseTaskKey(riskpath.DefaultTaskPrefix, cur); ok {
			num = parsed
		}
	}
	if num <= 0 {
		return false
	}
	want := riskpath.FormatTaskKey(prefix, num)
	if cur == want {
		return false
	}
	encoded, err := json.Marshal(want)
	if err != nil {
		return false
	}
	obj[keyField] = encoded
	return true
}

func rewritePartTaskLinks(rawParts json.RawMessage, prefix string) (json.RawMessage, bool) {
	var parts []map[string]json.RawMessage
	if err := json.Unmarshal(rawParts, &parts); err != nil {
		return rawParts, false
	}
	changed := false
	for _, part := range parts {
		if rawInputs, ok := part["inputs"]; ok && hasNonNullJSON(rawInputs) {
			if rewritten, inputsChanged := rewriteInputArrayTaskLinks(rawInputs, prefix); inputsChanged {
				part["inputs"] = rewritten
				changed = true
			}
		}
		if rawCheck, ok := part["input_check"]; ok && hasNonNullJSON(rawCheck) {
			if rewritten, checkChanged := rewriteInputCheckObjectTaskLinks(rawCheck, prefix); checkChanged {
				part["input_check"] = rewritten
				changed = true
			}
		}
	}
	if !changed {
		return rawParts, false
	}
	out, err := json.Marshal(parts)
	if err != nil {
		return rawParts, false
	}
	return out, true
}

func rewriteInputCheckArrayTaskLinks(rawChecks json.RawMessage, prefix string) (json.RawMessage, bool) {
	var checks []map[string]json.RawMessage
	if err := json.Unmarshal(rawChecks, &checks); err != nil {
		return rawChecks, false
	}
	changed := false
	for _, check := range checks {
		if rawInputs, ok := check["inputs"]; ok && hasNonNullJSON(rawInputs) {
			if rewritten, inputsChanged := rewriteInputArrayTaskLinks(rawInputs, prefix); inputsChanged {
				check["inputs"] = rewritten
				changed = true
			}
		}
	}
	if !changed {
		return rawChecks, false
	}
	out, err := json.Marshal(checks)
	if err != nil {
		return rawChecks, false
	}
	return out, true
}

func rewriteInputCheckObjectTaskLinks(rawCheck json.RawMessage, prefix string) (json.RawMessage, bool) {
	var check map[string]json.RawMessage
	if err := json.Unmarshal(rawCheck, &check); err != nil {
		return rawCheck, false
	}
	rawInputs, ok := check["inputs"]
	if !ok || !hasNonNullJSON(rawInputs) {
		return rawCheck, false
	}
	rewritten, inputsChanged := rewriteInputArrayTaskLinks(rawInputs, prefix)
	if !inputsChanged {
		return rawCheck, false
	}
	check["inputs"] = rewritten
	out, err := json.Marshal(check)
	if err != nil {
		return rawCheck, false
	}
	return out, true
}

func rewriteInputArrayTaskLinks(rawInputs json.RawMessage, prefix string) (json.RawMessage, bool) {
	var inputs []map[string]json.RawMessage
	if err := json.Unmarshal(rawInputs, &inputs); err != nil {
		return rawInputs, false
	}
	changed := false
	for _, inp := range inputs {
		if rewriteTaskKeyField(inp, "task", "task_number", prefix) {
			changed = true
		}
	}
	if !changed {
		return rawInputs, false
	}
	out, err := json.Marshal(inputs)
	if err != nil {
		return rawInputs, false
	}
	return out, true
}
