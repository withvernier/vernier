// Package mail composes the authorized Desk snapshot and workflow HTTP endpoints.
package mail

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"

	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/project"
	"vernier/internal/desk/reviewpolicy"
	"vernier/internal/desk/riskpath"
	"vernier/internal/gitcheck"
)

const (
	StateModeFull    = "full"
	StateModeSummary = "summary"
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
	policy := s.Source.RiskPolicy()
	taskPrefix := policy.EffectiveTaskPrefix()

	loaded, err := s.loadCoalescedDBState(ctx, normOpts, canSeePrivate, policy, taskPrefix)
	if err != nil {
		return StateSnapshot{}, err
	}
	snapshot := s.Source.Metadata(ctx)
	snapshot.TaskPrefix = taskPrefix
	raw, err := s.Enricher.AnnotateMergeWarnings(loaded.raw, snapshot.Repos)
	if err != nil {
		return StateSnapshot{}, err
	}
	snapshot.Merges = s.Source.Integrations(ctx, raw)
	snapshot.Unblocks = loaded.unblocks
	snapshot.Risks = loaded.risks
	snapshot.Data = raw
	return snapshot, nil
}

func (s State) readAndFilterState(
	ctx context.Context,
	opts StateOptions,
	canSeePrivate bool,
	policy reviewpolicy.RiskPolicy,
	taskPrefix string,
) (cachedStatePayload, error) {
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
	unblocks := ComputeUnblocks(raw)
	risks := reviewpolicy.ComputeRisksWithPolicy(raw, policy)
	raw, err = projectLoadedStateData(raw, opts, fromSummarySQL)
	if err != nil {
		return cachedStatePayload{}, err
	}
	raw, err = s.Enricher.AnnotatePriorities(raw)
	if err != nil {
		return cachedStatePayload{}, err
	}
	raw, err = applyTaskPrefixToStateData(raw, taskPrefix)
	if err != nil {
		return cachedStatePayload{}, err
	}
	return cachedStatePayload{
		raw:      raw,
		unblocks: unblocks,
		risks:    risks,
	}, nil
}

func projectLoadedStateData(raw json.RawMessage, opts StateOptions, fromSummarySQL bool) (json.RawMessage, error) {
	if fromSummarySQL {
		if opts.OmitLetterBodies {
			return omitLetterBodiesFromStateData(raw)
		}
		return raw, nil
	}
	if opts.Mode != StateModeSummary && opts.ClosedLimit < 0 && opts.IncludeSources {
		if opts.OmitLetterBodies {
			return omitLetterBodiesFromStateData(raw)
		}
		return raw, nil
	}
	return projectStateData(raw, opts)
}

func hasNonNullJSON(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null"))
}

var (
	jsonKeySupersededByNum = []byte(`"superseded_by_number"`)
	jsonKeyTaskNum         = []byte(`"task_number"`)
	jsonKeySupersededBy    = []byte(`"superseded_by"`)
	jsonKeyTask            = []byte(`"task"`)
)

func applyTaskPrefixToStateData(raw json.RawMessage, prefix string) (json.RawMessage, error) {
	if len(raw) == 0 {
		return raw, nil
	}
	normPrefix := riskpath.DefaultTaskPrefix
	if prefix != "" && prefix != riskpath.DefaultTaskPrefix {
		normPrefix = riskpath.NormalizeTaskPrefix(prefix)
	}
	if normPrefix == riskpath.DefaultTaskPrefix && !mayNeedDefaultPrefixRewrite(raw) {
		return raw, nil
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil {
		return raw, nil
	}
	rawTasks, ok := doc["tasks"]
	if !ok || !hasNonNullJSON(rawTasks) {
		return raw, nil
	}
	var tasks []json.RawMessage
	if err := json.Unmarshal(rawTasks, &tasks); err != nil || len(tasks) == 0 {
		return raw, nil
	}
	changed := false
	for i, rawTask := range tasks {
		if normPrefix == riskpath.DefaultTaskPrefix && !mayNeedDefaultPrefixRewrite(rawTask) {
			continue
		}
		var task map[string]json.RawMessage
		if err := json.Unmarshal(rawTask, &task); err != nil {
			continue
		}
		if !rewriteTaskPrefixLinks(task, normPrefix) {
			continue
		}
		encodedTask, err := json.Marshal(task)
		if err != nil {
			return nil, err
		}
		tasks[i] = encodedTask
		changed = true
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

func mayNeedDefaultPrefixRewrite(raw []byte) bool {
	return hasPositiveJSONIntField(raw, jsonKeySupersededByNum) ||
		hasPositiveJSONIntField(raw, jsonKeyTaskNum) ||
		hasNonCanonicalDefaultTaskKeyField(raw, jsonKeySupersededBy) ||
		hasNonCanonicalDefaultTaskKeyField(raw, jsonKeyTask)
}

func skipJSONSpace(b []byte, i int) int {
	for i < len(b) {
		switch b[i] {
		case ' ', '\t', '\r', '\n':
			i++
		default:
			return i
		}
	}
	return i
}

func afterJSONFieldColon(b []byte, afterKey int) (int, bool) {
	i := skipJSONSpace(b, afterKey)
	if i >= len(b) || b[i] != ':' {
		return 0, false
	}
	i = skipJSONSpace(b, i+1)
	if i >= len(b) {
		return 0, false
	}
	return i, true
}

func hasPositiveJSONIntField(b, key []byte) bool {
	offset := 0
	for offset < len(b) {
		idx := bytes.Index(b[offset:], key)
		if idx < 0 {
			return false
		}
		after := offset + idx + len(key)
		if valIdx, ok := afterJSONFieldColon(b, after); ok && b[valIdx] >= '1' && b[valIdx] <= '9' {
			return true
		}
		offset = after
	}
	return false
}

func hasNonCanonicalDefaultTaskKeyField(b, key []byte) bool {
	offset := 0
	for offset < len(b) {
		idx := bytes.Index(b[offset:], key)
		if idx < 0 {
			return false
		}
		after := offset + idx + len(key)
		valIdx, ok := afterJSONFieldColon(b, after)
		if ok && b[valIdx] == '"' && jsonStringMayNeedDefaultPrefixRewrite(b[valIdx+1:]) {
			return true
		}
		offset = after
	}
	return false
}

func jsonStringMayNeedDefaultPrefixRewrite(rest []byte) bool {
	for i := 0; i < len(rest); i++ {
		if rest[i] == '\\' {
			return true
		}
		if rest[i] == '"' {
			return isNonCanonicalDefaultPrefixToken(rest[:i])
		}
	}
	return false
}

func isNonCanonicalDefaultPrefixToken(val []byte) bool {
	val = bytes.TrimSpace(val)
	const prefixLen = len(riskpath.DefaultTaskPrefix)
	if len(val) <= prefixLen+1 || val[prefixLen] != '-' {
		return false
	}
	exact := true
	for i := range prefixLen {
		c := val[i]
		if c == riskpath.DefaultTaskPrefix[i] {
			continue
		}
		if c >= 'a' && c <= 'z' && c-('a'-'A') == riskpath.DefaultTaskPrefix[i] {
			exact = false
			continue
		}
		return false
	}
	return !exact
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
