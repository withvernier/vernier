package knowledge

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"vernier/internal/desk/deskkit"
	"vernier/internal/rag"
	"vernier/pkg/pluginapi"
)

type hindsightTestLocal struct {
	result        SharedContextRecall
	writes        []SharedContextWrite
	writeErr      error
	invalidations []SharedContextInvalidation
}

func (l *hindsightTestLocal) Recall(context.Context, SharedContextQuery) (SharedContextRecall, error) {
	return l.result, nil
}

func (l *hindsightTestLocal) Retain(_ context.Context, w SharedContextWrite) error {
	if l.writeErr != nil {
		return l.writeErr
	}
	l.writes = append(l.writes, w)
	return nil
}

func (l *hindsightTestLocal) Invalidate(_ context.Context, event SharedContextInvalidation) error {
	l.invalidations = append(l.invalidations, event)
	for i := range l.result.Entries {
		entry := &l.result.Entries[i]
		if entry.ProjectID == event.ProjectID && entry.Anchor.SourceURI == event.SourceURI && entry.Anchor.Revision == event.Revision {
			entry.Status = SharedContextStaleInput
		}
	}
	return nil
}

func hindsightTestContext(role deskkit.PrincipalRole) context.Context {
	return deskkit.WithPrincipal(context.Background(), deskkit.Principal{Role: role, ID: "test-agent"})
}

func hindsightTestEntry(body string, scope SharedContextScope, provenance rag.Provenance, kind SharedContextEntryKind) SharedContextEntry {
	return SharedContextEntry{
		SharedContextRecord: SharedContextRecord{
			ProjectID:  "project/a?b",
			Scope:      scope,
			Anchor:     SharedContextAnchor{SourceURI: "source:" + body, Revision: "r1", ContentSHA256: "hash"},
			Provenance: provenance,
			Status:     SharedContextActive,
			ActorID:    "test-agent",
			RunID:      42,
		},
		Kind: kind,
		Body: body,
	}
}

func hindsightTestPublic() rag.Provenance {
	return rag.Provenance{TrustLevel: rag.TrustTrustedLocal, Confidentiality: rag.ConfidentialityPublic}
}

func hindsightTestProvider(t *testing.T, local SharedContextProvider, config HindsightConfig, handlers memoryPluginRPCHandlers) *HindsightProvider {
	t.Helper()
	config.Caller = startMemoryPluginRPCPipe(t, handlers)
	provider, err := NewHindsightProvider(local, config)
	if err != nil {
		t.Fatal(err)
	}
	return provider
}

func TestHindsightSharedContextRecallIFC(t *testing.T) {
	public := hindsightTestPublic()
	private := public
	private.Confidentiality = rag.ConfidentialityPrivate
	untrusted := public
	untrusted.TrustLevel = rag.TrustUntrustedExternal
	untrusted.Endorsed = true // The legacy endorsement flag does not lift quarantine.
	first := hindsightTestEntry("first", SharedContextWorker, public, SharedContextEpisode)
	second := hindsightTestEntry("second", SharedContextWorker, public, SharedContextObservation)
	secret := hindsightTestEntry("private", SharedContextWorker, private, SharedContextEpisode)
	foreign := hindsightTestEntry("foreign", SharedContextWorker, public, SharedContextEpisode)
	foreign.ProjectID = "other"
	wrongRole := hindsightTestEntry("wrong role", SharedContextChief, public, SharedContextEpisode)
	stale := hindsightTestEntry("stale", SharedContextWorker, public, SharedContextEpisode)
	stale.Status = SharedContextStaleInput
	laundered := hindsightTestEntry("laundered", SharedContextWorker, public, SharedContextEpisode)
	laundered.DerivedFrom = []SharedContextInput{{SharedContextAnchor: secret.Anchor, Provenance: private}}
	noise := hindsightTestEntry("untrusted", SharedContextWorker, untrusted, SharedContextUntrustedObservation)
	otherNoise := hindsightTestEntry("other untrusted", SharedContextWorker, untrusted, SharedContextUntrustedObservation)
	brief := PinnedBrief{SharedContextRecord: secret.SharedContextRecord, Body: "private brief", Revision: 1}
	local := &hindsightTestLocal{result: SharedContextRecall{
		Entries:               []SharedContextEntry{secret, first, foreign, wrongRole, stale, laundered, second},
		UntrustedObservations: []SharedContextEntry{noise, otherNoise},
		PinnedBriefs:          []PinnedBrief{brief},
	}}
	var publicRequests, quarantineRequests atomic.Int32
	provider := hindsightTestProvider(t, local, HindsightConfig{}, memoryPluginRPCHandlers{
		rank: func(_ context.Context, req pluginapi.MemoryRankParams) (pluginapi.MemoryRankResult, error) {
			if req.Query == "" || len(req.Tags) != 1 || req.Tags[0] != hindsightActiveTag || req.TagsMatch != "all_strict" {
				t.Errorf("invalid rank params: %+v", req)
			}
			if slices.Contains(req.DocumentIDs, hindsightDocumentID(secret)) ||
				slices.Contains(req.DocumentIDs, hindsightDocumentID(foreign)) ||
				slices.Contains(req.DocumentIDs, hindsightDocumentID(stale)) ||
				slices.Contains(req.DocumentIDs, hindsightDocumentID(laundered)) {
				t.Errorf("filtered or private candidate leaked into memory/rank: %+v", req.DocumentIDs)
			}
			var candidates []SharedContextEntry
			switch req.Bank {
			case hindsightBank(first.ProjectID, first.Scope, false):
				publicRequests.Add(1)
				candidates = []SharedContextEntry{secret, foreign, wrongRole, stale, laundered, noise, second, second, first}
			case hindsightBank(first.ProjectID, first.Scope, true):
				quarantineRequests.Add(1)
				candidates = []SharedContextEntry{first, otherNoise, noise}
			default:
				t.Errorf("unexpected rank bank %q", req.Bank)
			}
			ids := make([]string, 0, len(candidates))
			for _, entry := range candidates {
				ids = append(ids, hindsightDocumentID(entry))
			}
			return pluginapi.MemoryRankResult{DocumentIDs: ids}, nil
		},
	})

	agent := hindsightTestContext(deskkit.RoleAgent)
	q := SharedContextQuery{ProjectID: first.ProjectID, Scope: SharedContextWorker, Limit: 1}
	result, err := provider.Recall(agent, q)
	if err != nil || len(result.PinnedBriefs) != 0 || len(result.Entries) != 1 || result.Entries[0].Body != second.Body || len(result.UntrustedObservations) != 0 {
		t.Fatalf("agent recall = %+v, %v", result, err)
	}
	if publicRequests.Load() != 1 || quarantineRequests.Load() != 0 {
		t.Fatal("ordinary recall should only access the public bank")
	}
	q.Limit, q.IncludeUntrustedObservations = 3, true
	result, err = provider.Recall(agent, q)
	if err != nil || len(result.Entries) != 2 || result.Entries[1].Body != first.Body ||
		len(result.UntrustedObservations) != 1 || result.UntrustedObservations[0].Body != otherNoise.Body {
		t.Fatalf("opt-in recall = %+v, %v", result, err)
	}
	q.Limit, q.IncludeUntrustedObservations = 4, false
	result, err = provider.Recall(hindsightTestContext(deskkit.RoleOperator), q)
	if err != nil || len(result.PinnedBriefs) != 1 || len(result.Entries) != 3 ||
		result.Entries[0].Body != secret.Body || result.Entries[1].Body != second.Body {
		t.Fatalf("operator recall = %+v, %v", result, err)
	}
	q.Limit = 0
	result, err = provider.Recall(hindsightTestContext(deskkit.RoleOperator), q)
	if err != nil || len(result.PinnedBriefs) != 1 || len(result.Entries) != 0 || publicRequests.Load() != 3 || quarantineRequests.Load() != 1 {
		t.Fatalf("pinned-only recall = %+v, %v", result, err)
	}
	if _, err := provider.Recall(context.Background(), q); !errors.Is(err, ErrSharedContextAccess) {
		t.Fatalf("unauthenticated recall error = %v", err)
	}
}

func TestHindsightSharedContextRetainGate(t *testing.T) {
	public := hindsightTestPublic()
	private := public
	private.Confidentiality = rag.ConfidentialityPrivate
	untrusted := public
	untrusted.TrustLevel = rag.TrustUntrustedExternal
	local := &hindsightTestLocal{}
	trustedEntry := hindsightTestEntry("episode", SharedContextGlobal, public, SharedContextEpisode)
	privateEntry := hindsightTestEntry("secret", SharedContextGlobal, private, SharedContextEpisode)
	quarantined := hindsightTestEntry("observation", SharedContextWorker, untrusted, SharedContextUntrustedObservation)
	quarantined.DerivedFrom = []SharedContextInput{{SharedContextAnchor: trustedEntry.Anchor, Provenance: public}}
	var requests atomic.Int32
	provider := hindsightTestProvider(t, local, HindsightConfig{}, memoryPluginRPCHandlers{
		retain: func(_ context.Context, req pluginapi.MemoryRetainParams) (pluginapi.MemoryRetainResult, error) {
			requests.Add(1)
			if req.Async == nil || !*req.Async || req.ObservationScopes != "combined" {
				t.Errorf("unexpected retain options: %+v", req)
			}
			entry := trustedEntry
			if req.Content == quarantined.Body {
				entry = quarantined
			}
			expectedBank := hindsightBank(entry.ProjectID, entry.Scope, entry.Kind == SharedContextUntrustedObservation)
			if req.Bank != expectedBank || req.Content != entry.Body || req.DocumentID != hindsightDocumentID(entry) || len(req.Tags) != 2+len(entry.DerivedFrom) {
				t.Errorf("wrong retain request to %s: %+v", req.Bank, req)
			}
			if !slices.Contains(req.Tags, hindsightActiveTag) {
				t.Errorf("retain request missing %s tag: %v", hindsightActiveTag, req.Tags)
			}
			return pluginapi.MemoryRetainResult{Retained: true}, nil
		},
	})
	agent := hindsightTestContext(deskkit.RoleAgent)
	operator := hindsightTestContext(deskkit.RoleOperator)
	brief := PinnedBrief{SharedContextRecord: trustedEntry.SharedContextRecord, Body: "operator brief", Revision: 1}
	for _, test := range []struct {
		name string
		ctx  context.Context
		w    SharedContextWrite
		want error
	}{
		{"session integrity", agent, SharedContextWrite{Entry: &trustedEntry, SessionProvenance: untrusted}, rag.ErrProvenanceDenied},
		{"session confidentiality", agent, SharedContextWrite{Entry: &trustedEntry, SessionProvenance: private}, rag.ErrProvenanceDenied},
		{"brief provenance", operator, SharedContextWrite{Brief: &brief, SessionProvenance: untrusted}, rag.ErrProvenanceDenied},
		{"agent brief", agent, SharedContextWrite{Brief: &brief, SessionProvenance: public}, ErrSharedContextAccess},
		{"connector", hindsightTestContext(deskkit.RoleConnector), SharedContextWrite{Entry: &trustedEntry, SessionProvenance: public}, ErrSharedContextAccess},
	} {
		t.Run(test.name, func(t *testing.T) {
			if err := provider.Retain(test.ctx, test.w); !errors.Is(err, test.want) {
				t.Fatalf("retain error = %v, want %v", err, test.want)
			}
		})
	}
	if len(local.writes) != 0 || requests.Load() != 0 {
		t.Fatal("denied writes reached storage")
	}
	local.writeErr = ErrSharedContextStaleInput
	if err := provider.Retain(agent, SharedContextWrite{Entry: &trustedEntry, SessionProvenance: public}); !errors.Is(err, ErrSharedContextStaleInput) || requests.Load() != 0 {
		t.Fatalf("closed source reached Hindsight: %v", err)
	}
	local.writeErr = nil
	for _, write := range []SharedContextWrite{
		{Entry: &trustedEntry, SessionProvenance: public},
		{Entry: &privateEntry, SessionProvenance: private},
		{Entry: &quarantined, SessionProvenance: untrusted},
		{Brief: &brief, SessionProvenance: public},
	} {
		ctx := agent
		if write.Brief != nil {
			ctx = operator
		}
		if err := provider.Retain(ctx, write); err != nil {
			t.Fatal(err)
		}
	}
	if len(local.writes) != 4 || requests.Load() != 2 {
		t.Fatalf("local writes = %d, RPC writes = %d", len(local.writes), requests.Load())
	}
}

func TestHindsightSharedContextInvalidation(t *testing.T) {
	public := hindsightTestPublic()
	first := hindsightTestEntry("withdrawn", SharedContextGlobal, public, SharedContextEpisode)
	second := hindsightTestEntry("current", SharedContextGlobal, public, SharedContextEpisode)
	third := hindsightTestEntry("another current", SharedContextGlobal, public, SharedContextEpisode)
	local := &hindsightTestLocal{result: SharedContextRecall{Entries: []SharedContextEntry{first, second, third}}}
	event := SharedContextInvalidation{ProjectID: first.ProjectID, SourceURI: first.Anchor.SourceURI, Revision: first.Anchor.Revision, Reason: "withdrawn"}
	bank := hindsightBank(first.ProjectID, first.Scope, false)
	tag := hindsightSourceTag(event.SourceURI, event.Revision)
	id := hindsightDocumentID(first)
	var invalidatedDocs atomic.Int32
	provider := hindsightTestProvider(t, local, HindsightConfig{}, memoryPluginRPCHandlers{
		invalidate: func(_ context.Context, req pluginapi.MemoryInvalidateParams) (pluginapi.MemoryInvalidateResult, error) {
			if req.SourceTag != tag {
				t.Errorf("invalidation source_tag = %q, want %q", req.SourceTag, tag)
			}
			if !strings.HasPrefix(req.Bank, "/v1/default/banks/vrn-") {
				t.Errorf("unexpected invalidation bank %q", req.Bank)
			}
			if req.Bank == bank && invalidatedDocs.Load() == 0 {
				invalidatedDocs.Add(1)
				return pluginapi.MemoryInvalidateResult{Invalidated: 1}, nil
			}
			return pluginapi.MemoryInvalidateResult{Invalidated: 0}, nil
		},
		rank: func(_ context.Context, req pluginapi.MemoryRankParams) (pluginapi.MemoryRankResult, error) {
			if req.Bank != bank {
				t.Errorf("unexpected rank bank %q", req.Bank)
			}
			// Simulate a lagging Hindsight replica that still returns the withdrawn document.
			return pluginapi.MemoryRankResult{DocumentIDs: []string{id}}, nil
		},
	})
	ctx := hindsightTestContext(deskkit.RoleOperator)
	for range 2 {
		if err := provider.Invalidate(ctx, event); err != nil {
			t.Fatal(err)
		}
	}
	if len(local.invalidations) != 2 || local.invalidations[0] != event || invalidatedDocs.Load() != 1 {
		t.Fatalf("invalidations = %+v, remote invalidated = %d", local.invalidations, invalidatedDocs.Load())
	}
	result, err := provider.Recall(ctx, SharedContextQuery{ProjectID: first.ProjectID, Scope: first.Scope, Limit: 2})
	if err != nil || len(result.Entries) != 2 || result.Entries[0].Body != second.Body || result.Entries[1].Body != third.Body {
		t.Fatalf("recall after invalidation = %+v, %v", result, err)
	}
}

func TestHindsightSharedContextFailClosed(t *testing.T) {
	public := hindsightTestPublic()
	first := hindsightTestEntry("first", SharedContextGlobal, public, SharedContextEpisode)
	second := hindsightTestEntry("second", SharedContextGlobal, public, SharedContextEpisode)
	ctx := hindsightTestContext(deskkit.RoleAgent)
	q := SharedContextQuery{ProjectID: first.ProjectID, Scope: first.Scope, Limit: 2}
	for _, test := range []struct {
		name   string
		caller MemoryPluginCaller
	}{
		{"rpc unavailable", MemoryPluginCallerFunc(func(context.Context, string, any, any) error {
			return errors.New("503 secret diagnostic")
		})},
		{"malformed", MemoryPluginCallerFunc(func(_ context.Context, _ string, _ any, out any) error {
			*(out.(*json.RawMessage)) = json.RawMessage(`{"document_ids":[]}{}`)
			return nil
		})},
		{"missing results", MemoryPluginCallerFunc(func(_ context.Context, _ string, _ any, out any) error {
			*(out.(*json.RawMessage)) = json.RawMessage(`{}`)
			return nil
		})},
		{"oversized", MemoryPluginCallerFunc(func(_ context.Context, _ string, _ any, out any) error {
			*(out.(*json.RawMessage)) = json.RawMessage(`{"document_ids":[]}` + strings.Repeat(" ", maxMemoryResponseBytes))
			return nil
		})},
		{"unknown field", MemoryPluginCallerFunc(func(_ context.Context, _ string, _ any, out any) error {
			*(out.(*json.RawMessage)) = json.RawMessage(`{"document_ids":[],"text":"forged"}`)
			return nil
		})},
	} {
		t.Run(test.name, func(t *testing.T) {
			local := &hindsightTestLocal{result: SharedContextRecall{Entries: []SharedContextEntry{first, second}}}
			var degradedErr error
			provider, err := NewHindsightProvider(local, HindsightConfig{
				Caller: test.caller,
				OnDegraded: func(_ string, err error) {
					degradedErr = err
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			// Recall degrades fail-open to local PG17 order without leaking upstream diagnostics.
			result, err := provider.Recall(ctx, q)
			if err != nil || len(result.Entries) != 2 || result.Entries[0].Body != first.Body || result.Entries[1].Body != second.Body {
				t.Fatalf("fail-open recall = %+v, %v", result, err)
			}
			if !errors.Is(degradedErr, ErrHindsightUnavailable) || strings.Contains(degradedErr.Error(), "secret diagnostic") {
				t.Fatalf("degraded recall err = %v, want redacted ErrHindsightUnavailable", degradedErr)
			}
			// Retain and Invalidate fail closed with redacted ErrHindsightUnavailable.
			if err := provider.Retain(ctx, SharedContextWrite{Entry: &first, SessionProvenance: public}); !errors.Is(err, ErrHindsightUnavailable) || strings.Contains(err.Error(), "secret diagnostic") {
				t.Fatalf("failed retain err = %v", err)
			}
			if err := provider.Invalidate(ctx, SharedContextInvalidation{ProjectID: first.ProjectID, SourceURI: first.Anchor.SourceURI, Revision: first.Anchor.Revision}); !errors.Is(err, ErrHindsightUnavailable) || strings.Contains(err.Error(), "secret diagnostic") {
				t.Fatalf("failed invalidate err = %v", err)
			}
		})
	}
}

func TestHindsightSharedContextDeadlines(t *testing.T) {
	public := hindsightTestPublic()
	first := hindsightTestEntry("first", SharedContextGlobal, public, SharedContextEpisode)
	second := hindsightTestEntry("second", SharedContextGlobal, public, SharedContextEpisode)
	local := &hindsightTestLocal{result: SharedContextRecall{Entries: []SharedContextEntry{first, second}}}
	release := make(chan struct{})
	blockHandler := func(ctx context.Context) error {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-release:
			return nil
		}
	}
	var degradedErr error
	provider := hindsightTestProvider(t, local, HindsightConfig{
		RecallTimeout: 40 * time.Millisecond,
		WriteTimeout:  40 * time.Millisecond,
		OnDegraded: func(_ string, err error) {
			degradedErr = err
		},
	}, memoryPluginRPCHandlers{
		rank: func(ctx context.Context, _ pluginapi.MemoryRankParams) (pluginapi.MemoryRankResult, error) {
			return pluginapi.MemoryRankResult{}, blockHandler(ctx)
		},
		retain: func(ctx context.Context, _ pluginapi.MemoryRetainParams) (pluginapi.MemoryRetainResult, error) {
			return pluginapi.MemoryRetainResult{}, blockHandler(ctx)
		},
		invalidate: func(ctx context.Context, _ pluginapi.MemoryInvalidateParams) (pluginapi.MemoryInvalidateResult, error) {
			return pluginapi.MemoryInvalidateResult{}, blockHandler(ctx)
		},
	})
	defer close(release)
	ctx := hindsightTestContext(deskkit.RoleAgent)
	q := SharedContextQuery{ProjectID: first.ProjectID, Scope: first.Scope, Limit: 2}
	result, err := provider.Recall(ctx, q)
	if err != nil || len(result.Entries) != 2 || result.Entries[0].Body != first.Body || result.Entries[1].Body != second.Body {
		t.Fatalf("timed-out fail-open recall = %+v, %v", result, err)
	}
	if !errors.Is(degradedErr, context.DeadlineExceeded) || !errors.Is(degradedErr, ErrHindsightUnavailable) {
		t.Fatalf("timed-out recall degraded err = %v", degradedErr)
	}
	if err := provider.Retain(ctx, SharedContextWrite{Entry: &first, SessionProvenance: public}); !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, ErrHindsightUnavailable) || len(local.writes) != 1 {
		t.Fatalf("timed-out retain = %v, local writes = %d", err, len(local.writes))
	}
	if err := provider.Invalidate(ctx, SharedContextInvalidation{ProjectID: first.ProjectID, SourceURI: first.Anchor.SourceURI, Revision: first.Anchor.Revision}); !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, ErrHindsightUnavailable) || len(local.invalidations) != 1 {
		t.Fatalf("timed-out invalidation = %v, local events = %d", err, len(local.invalidations))
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := provider.Recall(cancelled, q); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled recall = %v", err)
	}
}

type pg17PluginChainState struct {
	mu             sync.Mutex
	retainedDocs   map[string]string
	invalidatedTag string
	failPlugin     atomic.Bool
	degradedCount  atomic.Int32
}

func setupPG17PluginChain(t *testing.T) (*HindsightProvider, *pg17PluginChainState) {
	t.Helper()
	db := openSharedContextPG17(t)
	pg := NewLocalPG17Provider(db)
	st := &pg17PluginChainState{retainedDocs: make(map[string]string)}
	rpcClient := startMemoryPluginRPCPipe(t, memoryPluginRPCHandlers{
		retain: func(_ context.Context, p pluginapi.MemoryRetainParams) (pluginapi.MemoryRetainResult, error) {
			st.mu.Lock()
			st.retainedDocs[p.DocumentID] = p.Content
			st.mu.Unlock()
			return pluginapi.MemoryRetainResult{Retained: true}, nil
		},
		rank: func(_ context.Context, p pluginapi.MemoryRankParams) (pluginapi.MemoryRankResult, error) {
			if st.failPlugin.Load() {
				return pluginapi.MemoryRankResult{}, pluginapi.NewRPCError(pluginapi.ErrCodeUnavailable, "secret plugin outage")
			}
			reversed := slices.Clone(p.DocumentIDs)
			slices.Reverse(reversed)
			return pluginapi.MemoryRankResult{DocumentIDs: reversed}, nil
		},
		invalidate: func(_ context.Context, p pluginapi.MemoryInvalidateParams) (pluginapi.MemoryInvalidateResult, error) {
			st.mu.Lock()
			st.invalidatedTag = p.SourceTag
			st.mu.Unlock()
			return pluginapi.MemoryInvalidateResult{Invalidated: 1}, nil
		},
	})
	provider, err := NewHindsightProvider(pg, HindsightConfig{
		Caller: rpcClient,
		OnDegraded: func(_ string, err error) {
			if errors.Is(err, ErrHindsightUnavailable) && !strings.Contains(err.Error(), "secret plugin outage") {
				st.degradedCount.Add(1)
			}
		},
	})
	if err != nil {
		t.Fatalf("NewHindsightProvider: %v", err)
	}
	return provider, st
}

func TestHindsightSharedContextLocalPG17PluginChain(t *testing.T) {
	provider, st := setupPG17PluginChain(t)
	operator, agent := pgSharedContextPrincipals(t)
	project := "project-pg17-plugin-chain"

	briefRec := pgSharedRecord(project, "pinned-brief")
	if err := provider.Retain(operator, pgBriefWrite(briefRec, 1)); err != nil {
		t.Fatalf("Retain brief: %v", err)
	}
	privRec := pgSharedRecord(project, "private-ep")
	privRec.Provenance.Confidentiality = rag.ConfidentialityPrivate
	if err := provider.Retain(operator, pgEntryWrite(privRec, SharedContextEpisode)); err != nil {
		t.Fatalf("Retain private: %v", err)
	}
	ep1Rec := pgSharedRecord(project, "public-ep-1")
	if err := provider.Retain(agent, pgEntryWrite(ep1Rec, SharedContextEpisode)); err != nil {
		t.Fatalf("Retain ep1: %v", err)
	}
	ep2Rec := pgSharedRecord(project, "public-ep-2")
	if err := provider.Retain(agent, pgEntryWrite(ep2Rec, SharedContextEpisode)); err != nil {
		t.Fatalf("Retain ep2: %v", err)
	}

	// Private episode and pinned brief must never leave PG17 to the plugin.
	st.mu.Lock()
	retainedSnapshot := make(map[string]string, len(st.retainedDocs))
	for k, v := range st.retainedDocs {
		retainedSnapshot[k] = v
	}
	st.mu.Unlock()
	if len(retainedSnapshot) != 2 {
		t.Fatalf("retainedDocs count = %d, want 2 public entries only", len(retainedSnapshot))
	}
	for _, content := range retainedSnapshot {
		if content == privRec.Anchor.SourceURI || content == briefRec.Anchor.SourceURI {
			t.Fatalf("private or brief record leaked to plugin: %q", content)
		}
	}

	// Agent recall gets pinned brief + plugin-ranked public entries (without private episode).
	q := SharedContextQuery{ProjectID: project, Scope: SharedContextGlobal, Limit: 5}
	agentRes, err := provider.Recall(agent, q)
	if err != nil || len(agentRes.PinnedBriefs) != 1 || len(agentRes.Entries) != 2 {
		t.Fatalf("agent Recall = %+v, %v", agentRes, err)
	}
	if agentRes.Entries[0].Body != ep1Rec.Anchor.SourceURI || agentRes.Entries[1].Body != ep2Rec.Anchor.SourceURI {
		t.Fatalf("plugin ranking did not reorder PG17 entries: got [%s, %s]", agentRes.Entries[0].Body, agentRes.Entries[1].Body)
	}
	if opRes, err := provider.Recall(operator, q); err != nil || len(opRes.Entries) != 3 {
		t.Fatalf("operator Recall = %+v, %v", opRes, err)
	}

	// Invalidate ep1: PG17 cascades stale_input, plugin receives memory/invalidate, and closed source cannot be retained.
	if err := provider.Invalidate(operator, SharedContextInvalidation{
		ProjectID: project, SourceURI: ep1Rec.Anchor.SourceURI, Revision: ep1Rec.Anchor.Revision, Reason: "closed",
	}); err != nil {
		t.Fatalf("Invalidate: %v", err)
	}
	st.mu.Lock()
	gotTag, retainedBefore := st.invalidatedTag, len(st.retainedDocs)
	st.mu.Unlock()
	if gotTag != hindsightSourceTag(ep1Rec.Anchor.SourceURI, ep1Rec.Anchor.Revision) {
		t.Fatalf("invalidatedTag = %q", gotTag)
	}
	if err := provider.Retain(agent, pgEntryWrite(ep1Rec, SharedContextObservation)); !errors.Is(err, ErrSharedContextStaleInput) {
		t.Fatalf("Retain closed source err = %v, want ErrSharedContextStaleInput", err)
	}
	st.mu.Lock()
	retainedAfter := len(st.retainedDocs)
	st.mu.Unlock()
	if retainedAfter != retainedBefore {
		t.Fatal("closed source reached plugin after PG17 rejection")
	}

	// Plugin outage degrades Recall fail-open to LocalPG17Provider cleanly.
	ep3Rec := pgSharedRecord(project, "public-ep-3")
	if err := provider.Retain(agent, pgEntryWrite(ep3Rec, SharedContextEpisode)); err != nil {
		t.Fatalf("Retain ep3: %v", err)
	}
	st.failPlugin.Store(true)
	fallbackRes, err := provider.Recall(agent, q)
	if err != nil || len(fallbackRes.Entries) != 2 || fallbackRes.Entries[0].Body != ep3Rec.Anchor.SourceURI || fallbackRes.Entries[1].Body != ep2Rec.Anchor.SourceURI {
		t.Fatalf("fail-open PG17 entries = %+v, %v", fallbackRes.Entries, err)
	}
	if st.degradedCount.Load() != 1 {
		t.Fatalf("degradedCount = %d, want 1", st.degradedCount.Load())
	}
}
