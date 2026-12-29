package knowledge

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"vernier/internal/rag"
	"vernier/internal/security"
)

const (
	// MemoryMethodRank is the JSON-RPC 2.0 method for capability "memory.index" ranking.
	MemoryMethodRank = "memory/rank"
	// MemoryMethodRetain is the JSON-RPC 2.0 method for capability "memory.index" retention.
	MemoryMethodRetain = "memory/retain"
	// MemoryMethodInvalidate is the JSON-RPC 2.0 method for capability "memory.index" invalidation.
	MemoryMethodInvalidate = "memory/invalidate"

	// MemoryActiveTag marks active public documents eligible for external recall ranking.
	MemoryActiveTag = "vrn-active"
	// MemoryStaleTag marks invalidated documents preserved for audit.
	MemoryStaleTag = "vrn-stale-input"

	// DefaultMemoryRecallTimeout bounds external memory/rank calls on the hot path (ADR-0054).
	DefaultMemoryRecallTimeout = 750 * time.Millisecond
	// DefaultMemoryWriteTimeout bounds external memory/retain and memory/invalidate calls.
	DefaultMemoryWriteTimeout = 5 * time.Second

	defaultMemoryRecallQuery     = "project decisions, work in progress, and lessons from prior runs"
	defaultMemoryRecallBudget    = "low"
	defaultMemoryRecallMaxTokens = 1024
	defaultMemoryTagsMatch       = "all_strict"
	defaultMemoryObsScopes       = "combined"
	maxMemoryRankCandidates      = 1024
	maxMemoryContentBytes        = 256 << 10
	maxMemoryResponseBytes       = 2 << 20
)

// MemoryPluginCaller invokes JSON-RPC 2.0 methods on an out-of-process memory.index
// plugin worker (satisfied directly by *plugins.Client and *plugins.Daemon).
type MemoryPluginCaller interface {
	Call(ctx context.Context, method string, params any, out any) error
}

// MemoryPluginCallerFunc adapts a function to MemoryPluginCaller.
type MemoryPluginCallerFunc func(ctx context.Context, method string, params any, out any) error

// Call invokes f.
func (f MemoryPluginCallerFunc) Call(ctx context.Context, method string, params any, out any) error {
	return f(ctx, method, params, out)
}

// PluginMemoryConfig configures timeouts and degradation reporting for PluginMemoryProvider.
// Zero timeouts default to 750ms for Recall and 5s for Retain/Invalidate.
type PluginMemoryConfig struct {
	RecallTimeout time.Duration
	WriteTimeout  time.Duration
	// OnDegraded is optionally invoked when Recall degrades fail-open to local
	// ordering after a plugin error or timeout. The error is always redacted and
	// wraps ErrHindsightUnavailable.
	OnDegraded func(op string, err error)
}

// PluginMemoryProvider layers an out-of-process memory.index plugin over a local
// SharedContextProvider (such as LocalPG17Provider). The local provider remains
// authoritative for provenance, IFC access control, lifecycle, and the pinned
// core. Only public active entries are sent to the plugin; Recall ranks strictly
// by canonical SHA-256 document ID and degrades fail-open to local ordering on
// timeout or plugin failure.
type PluginMemoryProvider struct {
	local         SharedContextProvider
	caller        MemoryPluginCaller
	recallTimeout time.Duration
	writeTimeout  time.Duration
	onDegraded    func(op string, err error)
}

var _ SharedContextProvider = (*PluginMemoryProvider)(nil)

type memoryRankParams struct {
	Bank        string   `json:"bank"`
	Query       string   `json:"query,omitempty"`
	DocumentIDs []string `json:"document_ids,omitempty"`
	Tags        []string `json:"tags,omitempty"`
	TagsMatch   string   `json:"tags_match,omitempty"`
	Budget      string   `json:"budget,omitempty"`
	MaxTokens   int      `json:"max_tokens,omitempty"`
}

type memoryRankResult struct {
	DocumentIDs []string `json:"document_ids"`
}

type memoryRetainParams struct {
	Bank              string   `json:"bank"`
	DocumentID        string   `json:"document_id"`
	Content           string   `json:"content"`
	Tags              []string `json:"tags"`
	ObservationScopes string   `json:"observation_scopes,omitempty"`
	Async             *bool    `json:"async,omitempty"`
}

type memoryRetainResult struct {
	Retained bool `json:"retained"`
}

type memoryInvalidateParams struct {
	Bank      string `json:"bank"`
	SourceTag string `json:"source_tag"`
}

type memoryInvalidateResult struct {
	Invalidated *int `json:"invalidated"`
}

// NewPluginMemoryProvider constructs a PluginMemoryProvider backed by local and caller.
func NewPluginMemoryProvider(local SharedContextProvider, caller MemoryPluginCaller, cfg PluginMemoryConfig) (*PluginMemoryProvider, error) {
	if local == nil || caller == nil || cfg.RecallTimeout < 0 || cfg.WriteTimeout < 0 {
		return nil, errors.New("memory plugin provider requires a local provider, RPC caller, and non-negative timeouts")
	}
	recallTimeout := cfg.RecallTimeout
	if recallTimeout == 0 {
		recallTimeout = DefaultMemoryRecallTimeout
	}
	writeTimeout := cfg.WriteTimeout
	if writeTimeout == 0 {
		writeTimeout = DefaultMemoryWriteTimeout
	}
	return &PluginMemoryProvider{
		local:         local,
		caller:        caller,
		recallTimeout: recallTimeout,
		writeTimeout:  writeTimeout,
		onDegraded:    cfg.OnDegraded,
	}, nil
}

// Recall reads from local storage, enforces IFC visibility and pinned-core rules
// locally, ranks public active candidates via memory/rank within RecallTimeout,
// and degrades fail-open to local ordering if the plugin fails or times out.
func (p *PluginMemoryProvider) Recall(ctx context.Context, q SharedContextQuery) (SharedContextRecall, error) {
	if err := q.Validate(ctx); err != nil {
		return SharedContextRecall{}, err
	}
	if err := ctx.Err(); err != nil {
		return SharedContextRecall{}, err
	}
	window := q
	if q.Limit > 0 {
		window.Limit = max(q.Limit, 64)
	}
	local, err := p.local.Recall(ctx, window)
	if err != nil {
		return SharedContextRecall{}, err
	}
	var result SharedContextRecall
	for _, brief := range local.PinnedBriefs {
		if q.CanReadBrief(ctx, brief) {
			result.PinnedBriefs = append(result.PinnedBriefs, brief)
		}
	}
	if q.Limit == 0 {
		return result, nil
	}

	var entries, quarantined []SharedContextEntry
	for _, group := range [][]SharedContextEntry{local.Entries, local.UntrustedObservations} {
		for _, entry := range group {
			if !q.CanReadEntry(ctx, entry) {
				continue
			}
			if entry.Kind == SharedContextUntrustedObservation {
				quarantined = append(quarantined, entry)
			} else {
				entries = append(entries, entry)
			}
		}
	}

	rankCtx, cancel := context.WithTimeout(ctx, p.recallTimeout)
	defer cancel()
	if err := p.rankGroupFailOpen(ctx, rankCtx, entries); err != nil {
		return SharedContextRecall{}, err
	}
	if rankCtx.Err() == nil {
		if err := p.rankGroupFailOpen(ctx, rankCtx, quarantined); err != nil {
			return SharedContextRecall{}, err
		}
	}
	result.Entries = entries[:min(len(entries), q.Limit)]
	result.UntrustedObservations = quarantined[:min(len(quarantined), q.Limit-len(result.Entries))]
	return result, nil
}

func (p *PluginMemoryProvider) rankGroupFailOpen(parentCtx, rankCtx context.Context, entries []SharedContextEntry) error {
	if err := p.rank(rankCtx, entries); err != nil {
		if parentCtx.Err() != nil {
			return parentCtx.Err()
		}
		p.notifyDegraded(MemoryMethodRank, err)
	}
	return nil
}

func (p *PluginMemoryProvider) rank(ctx context.Context, entries []SharedContextEntry) error {
	byBank := make(map[string]map[string]int)
	var banks []string
	for i, entry := range entries {
		if entry.Provenance.Confidentiality != rag.ConfidentialityPublic {
			continue
		}
		bank := hindsightBank(entry.ProjectID, entry.Scope, entry.Kind == SharedContextUntrustedObservation)
		if byBank[bank] == nil {
			byBank[bank] = make(map[string]int)
			banks = append(banks, bank)
		}
		id := hindsightDocumentID(entry)
		if _, present := byBank[bank][id]; !present {
			byBank[bank][id] = i
		}
	}
	for _, bank := range banks {
		if err := p.rankBank(ctx, bank, byBank[bank], entries); err != nil {
			return err
		}
	}
	return nil
}

func (p *PluginMemoryProvider) rankBank(ctx context.Context, bank string, positions map[string]int, entries []SharedContextEntry) error {
	if len(positions) < 2 {
		return nil
	}
	orderedPositions := make([]int, 0, len(positions))
	posToID := make(map[int]string, len(positions))
	for id, pos := range positions {
		orderedPositions = append(orderedPositions, pos)
		posToID[pos] = id
	}
	slices.Sort(orderedPositions)
	candidateIDs := make([]string, 0, min(len(orderedPositions), maxMemoryRankCandidates))
	for _, pos := range orderedPositions {
		if len(candidateIDs) >= maxMemoryRankCandidates {
			break
		}
		candidateIDs = append(candidateIDs, posToID[pos])
	}

	params := memoryRankParams{
		Bank:        bank,
		Query:       defaultMemoryRecallQuery,
		DocumentIDs: candidateIDs,
		Tags:        []string{MemoryActiveTag},
		TagsMatch:   defaultMemoryTagsMatch,
		Budget:      defaultMemoryRecallBudget,
		MaxTokens:   defaultMemoryRecallMaxTokens,
	}
	raw, err := p.callRPC(ctx, MemoryMethodRank, params)
	if err != nil {
		return err
	}
	reply, err := decodeMemoryRankResult(raw)
	if err != nil {
		return err
	}

	ranked := make([]SharedContextEntry, 0, len(orderedPositions))
	seen := make(map[int]bool, len(orderedPositions))
	for _, id := range reply.DocumentIDs {
		if pos, ok := positions[id]; ok && !seen[pos] {
			ranked = append(ranked, entries[pos])
			seen[pos] = true
		}
	}
	for _, pos := range orderedPositions {
		if !seen[pos] {
			ranked = append(ranked, entries[pos])
		}
	}
	for i, pos := range orderedPositions {
		entries[pos] = ranked[i]
	}
	return nil
}

// Retain commits locally first and forwards only active public entries to memory/retain.
// Pinned briefs, private records, and closed entries never leave local storage.
func (p *PluginMemoryProvider) Retain(ctx context.Context, w SharedContextWrite) error {
	if err := w.Validate(ctx); err != nil {
		return err
	}
	if err := p.local.Retain(ctx, w); err != nil {
		return err
	}
	if w.Entry == nil || w.Entry.Provenance.Confidentiality != rag.ConfidentialityPublic ||
		w.Entry.ValidTo != nil || w.Entry.SupersededAt != nil || w.Entry.InvalidatedAt != nil {
		return nil
	}
	entry := *w.Entry
	if len(entry.Body) > maxMemoryContentBytes {
		return fmt.Errorf("%w: entry body exceeds plugin memory limit", ErrHindsightUnavailable)
	}
	entry.ActorID = sharedContextActor(ctx)
	bank := hindsightBank(entry.ProjectID, entry.Scope, entry.Kind == SharedContextUntrustedObservation)
	tags := []string{MemoryActiveTag, hindsightSourceTag(entry.Anchor.SourceURI, entry.Anchor.Revision)}
	for _, input := range entry.DerivedFrom {
		tag := hindsightSourceTag(input.SourceURI, input.Revision)
		if !slices.Contains(tags, tag) {
			tags = append(tags, tag)
		}
	}
	asyncTrue := true
	params := memoryRetainParams{
		Bank:              bank,
		DocumentID:        hindsightDocumentID(entry),
		Content:           entry.Body,
		Tags:              tags,
		ObservationScopes: defaultMemoryObsScopes,
		Async:             &asyncTrue,
	}
	writeCtx, cancel := context.WithTimeout(ctx, p.writeTimeout)
	defer cancel()
	raw, err := p.callRPC(writeCtx, MemoryMethodRetain, params)
	if err != nil {
		return err
	}
	reply, err := decodeMemoryRetainResult(raw)
	if err != nil {
		return err
	}
	if !reply.Retained {
		return fmt.Errorf("%w: retain did not acknowledge the entry", ErrHindsightUnavailable)
	}
	return nil
}

// Invalidate commits the transitive local cascade first and then propagates
// memory/invalidate across all project banks. Any external failure is returned
// as a redacted ErrHindsightUnavailable error.
func (p *PluginMemoryProvider) Invalidate(ctx context.Context, event SharedContextInvalidation) error {
	if strings.TrimSpace(event.ProjectID) == "" || strings.TrimSpace(event.SourceURI) == "" || strings.TrimSpace(event.Revision) == "" {
		return errors.New("shared context invalidation requires a project, source URI, and source revision")
	}
	if err := p.local.Invalidate(ctx, event); err != nil {
		return err
	}
	writeCtx, cancel := context.WithTimeout(ctx, p.writeTimeout)
	defer cancel()
	tag := hindsightSourceTag(event.SourceURI, event.Revision)
	var failures []error
	for _, scope := range []SharedContextScope{SharedContextGlobal, SharedContextPlan, SharedContextWorker, SharedContextChief} {
		for _, quarantine := range []bool{false, true} {
			params := memoryInvalidateParams{
				Bank:      hindsightBank(event.ProjectID, scope, quarantine),
				SourceTag: tag,
			}
			if err := p.invalidateBank(writeCtx, params); err != nil {
				failures = append(failures, err)
				if writeCtx.Err() != nil {
					return errors.Join(failures...)
				}
			}
		}
	}
	return errors.Join(failures...)
}

func (p *PluginMemoryProvider) invalidateBank(ctx context.Context, params memoryInvalidateParams) error {
	raw, err := p.callRPC(ctx, MemoryMethodInvalidate, params)
	if err != nil {
		return err
	}
	reply, err := decodeMemoryInvalidateResult(raw)
	if err != nil {
		return err
	}
	if reply.Invalidated == nil || *reply.Invalidated < 0 {
		return fmt.Errorf("%w: invalid invalidation count", ErrHindsightUnavailable)
	}
	return nil
}

func (p *PluginMemoryProvider) callRPC(ctx context.Context, method string, params any) (json.RawMessage, error) {
	var raw json.RawMessage
	if err := p.caller.Call(ctx, method, params, &raw); err != nil {
		return nil, redactMemoryRPCError(ctx, method, err)
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, fmt.Errorf("%w: empty %s response", ErrHindsightUnavailable, method)
	}
	if len(raw) > maxMemoryResponseBytes {
		return nil, fmt.Errorf("%w: oversized %s response", ErrHindsightUnavailable, method)
	}
	return raw, nil
}

func (p *PluginMemoryProvider) notifyDegraded(op string, err error) {
	if p.onDegraded != nil && err != nil {
		p.onDegraded(op, err)
	}
}

func redactMemoryRPCError(ctx context.Context, method string, err error) error {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return errors.Join(fmt.Errorf("%w: %s timed out", ErrHindsightUnavailable, method), context.DeadlineExceeded)
	}
	if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
		return errors.Join(fmt.Errorf("%w: %s canceled", ErrHindsightUnavailable, method), context.Canceled)
	}
	return fmt.Errorf("%w: %s rpc failed", ErrHindsightUnavailable, method)
}

func decodeMemoryRankResult(raw []byte) (memoryRankResult, error) {
	if err := checkMemoryResponseSafe(raw); err != nil {
		return memoryRankResult{}, err
	}
	var out memoryRankResult
	if err := decodeStrictMemoryJSON(raw, &out); err != nil {
		return memoryRankResult{}, fmt.Errorf("%w: invalid rank response", ErrHindsightUnavailable)
	}
	if out.DocumentIDs == nil || len(out.DocumentIDs) > maxMemoryRankCandidates {
		return memoryRankResult{}, fmt.Errorf("%w: recall response lacks valid document_ids", ErrHindsightUnavailable)
	}
	for _, id := range out.DocumentIDs {
		if !isCanonicalSHA256Hex(id) {
			return memoryRankResult{}, fmt.Errorf("%w: invalid document_id in rank response", ErrHindsightUnavailable)
		}
	}
	return out, nil
}

func decodeMemoryRetainResult(raw []byte) (memoryRetainResult, error) {
	if err := checkMemoryResponseSafe(raw); err != nil {
		return memoryRetainResult{}, err
	}
	var out memoryRetainResult
	if err := decodeStrictMemoryJSON(raw, &out); err != nil {
		return memoryRetainResult{}, fmt.Errorf("%w: invalid retain response", ErrHindsightUnavailable)
	}
	return out, nil
}

func decodeMemoryInvalidateResult(raw []byte) (memoryInvalidateResult, error) {
	if err := checkMemoryResponseSafe(raw); err != nil {
		return memoryInvalidateResult{}, err
	}
	var out memoryInvalidateResult
	if err := decodeStrictMemoryJSON(raw, &out); err != nil {
		return memoryInvalidateResult{}, fmt.Errorf("%w: invalid invalidate response", ErrHindsightUnavailable)
	}
	if out.Invalidated == nil || *out.Invalidated < 0 {
		return memoryInvalidateResult{}, fmt.Errorf("%w: invalidate response lacks valid invalidated count", ErrHindsightUnavailable)
	}
	return out, nil
}

func checkMemoryResponseSafe(raw []byte) error {
	if !utf8.Valid(raw) {
		return fmt.Errorf("%w: response is not valid UTF-8", ErrHindsightUnavailable)
	}
	hasSecret, _, err := security.HasSecrets(context.Background(), string(raw))
	if err != nil || hasSecret {
		return fmt.Errorf("%w: response failed secret check", ErrHindsightUnavailable)
	}
	var doc any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return fmt.Errorf("%w: malformed JSON response", ErrHindsightUnavailable)
	}
	if containsForbiddenCredentialKey(doc) {
		return fmt.Errorf("%w: response contains forbidden credential field", ErrHindsightUnavailable)
	}
	return nil
}

func containsForbiddenCredentialKey(v any) bool {
	switch typed := v.(type) {
	case map[string]any:
		for k, child := range typed {
			norm := strings.ToLower(strings.TrimSpace(k))
			if strings.Contains(norm, "secret") || strings.Contains(norm, "api_key") ||
				strings.Contains(norm, "apikey") || strings.Contains(norm, "password") ||
				strings.Contains(norm, "authorization") || strings.Contains(norm, "bearer") {
				return true
			}
			if containsForbiddenCredentialKey(child) {
				return true
			}
		}
	case []any:
		for _, elem := range typed {
			if containsForbiddenCredentialKey(elem) {
				return true
			}
		}
	}
	return false
}

func decodeStrictMemoryJSON(raw []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return errors.New("unexpected trailing JSON token")
	}
	return nil
}

func isCanonicalSHA256Hex(id string) bool {
	if len(id) != sha256.Size*2 || strings.ToLower(id) != id {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}
