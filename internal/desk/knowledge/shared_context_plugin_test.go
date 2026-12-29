package knowledge

import (
	"context"
	"encoding/json"
	"errors"
	"go/parser"
	"go/token"
	"io"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"vernier/internal/desk/deskkit"
	"vernier/internal/plugins"
	"vernier/internal/rag"
	"vernier/pkg/pluginapi"
)

type memoryPluginRPCHandlers struct {
	rank       func(ctx context.Context, p pluginapi.MemoryRankParams) (pluginapi.MemoryRankResult, error)
	retain     func(ctx context.Context, p pluginapi.MemoryRetainParams) (pluginapi.MemoryRetainResult, error)
	invalidate func(ctx context.Context, p pluginapi.MemoryInvalidateParams) (pluginapi.MemoryInvalidateResult, error)
}

func startMemoryPluginRPCPipe(t *testing.T, handlers memoryPluginRPCHandlers) *plugins.Client {
	t.Helper()
	manifest := pluginapi.Manifest{
		ManifestVersion: pluginapi.ManifestVersionV1,
		ID:              "vrn-plugin-hindsight",
		Name:            "Vernier Hindsight Memory Index",
		Version:         "1.0.0",
		Capabilities:    []pluginapi.Capability{pluginapi.CapabilityMemoryIndex},
	}
	srv, err := pluginapi.NewServer(manifest, pluginapi.ServerOptions{
		OnInitialize: func(context.Context, pluginapi.InitContext) error { return nil },
		OnHealth: func(context.Context) (pluginapi.HealthResult, error) {
			return pluginapi.HealthResult{Status: pluginapi.HealthStatusOK}, nil
		},
	})
	if err != nil {
		t.Fatalf("pluginapi.NewServer: %v", err)
	}
	if err := srv.Handle(pluginapi.MethodMemoryRank, func(ctx context.Context, raw json.RawMessage) (any, error) {
		p, err := pluginapi.ParseMemoryRankParams(raw)
		if err != nil {
			return nil, pluginapi.NewRPCError(pluginapi.ErrCodeInvalidParams, err.Error())
		}
		if handlers.rank == nil {
			return pluginapi.MemoryRankResult{DocumentIDs: []string{}}, nil
		}
		return handlers.rank(ctx, p)
	}); err != nil {
		t.Fatalf("Handle(memory/rank): %v", err)
	}
	if err := srv.Handle(pluginapi.MethodMemoryRetain, func(ctx context.Context, raw json.RawMessage) (any, error) {
		p, err := pluginapi.ParseMemoryRetainParams(raw)
		if err != nil {
			return nil, pluginapi.NewRPCError(pluginapi.ErrCodeInvalidParams, err.Error())
		}
		if handlers.retain == nil {
			return pluginapi.MemoryRetainResult{Retained: true}, nil
		}
		return handlers.retain(ctx, p)
	}); err != nil {
		t.Fatalf("Handle(memory/retain): %v", err)
	}
	if err := srv.Handle(pluginapi.MethodMemoryInvalidate, func(ctx context.Context, raw json.RawMessage) (any, error) {
		p, err := pluginapi.ParseMemoryInvalidateParams(raw)
		if err != nil {
			return nil, pluginapi.NewRPCError(pluginapi.ErrCodeInvalidParams, err.Error())
		}
		if handlers.invalidate == nil {
			return pluginapi.MemoryInvalidateResult{Invalidated: 0}, nil
		}
		return handlers.invalidate(ctx, p)
	}); err != nil {
		t.Fatalf("Handle(memory/invalidate): %v", err)
	}

	srvIn, clientOut := io.Pipe()
	clientIn, srvOut := io.Pipe()
	serveCtx, cancelServe := context.WithCancel(context.Background())
	serveDone := make(chan struct{})
	go func() {
		defer close(serveDone)
		_ = srv.Serve(serveCtx, srvIn, srvOut)
		_ = srvOut.Close()
	}()
	client := plugins.NewClient(clientIn, clientOut, plugins.ClientOptions{
		Closer: func() error {
			cancelServe()
			_ = clientOut.Close()
			_ = srvIn.Close()
			_ = srvOut.Close()
			_ = clientIn.Close()
			return nil
		},
	})
	t.Cleanup(func() {
		_ = client.Close()
		select {
		case <-serveDone:
		case <-time.After(2 * time.Second):
			t.Error("memory plugin RPC server did not shut down cleanly")
		}
	})
	if _, err := client.Initialize(context.Background(), pluginapi.InitializeParams{
		ProtocolVersion: pluginapi.ProtocolVersion,
		PluginID:        manifest.ID,
	}); err != nil {
		t.Fatalf("client.Initialize: %v", err)
	}
	return client
}

func TestPluginMemoryProviderConstructorValidation(t *testing.T) {
	local := &hindsightTestLocal{}
	noop := MemoryPluginCallerFunc(func(context.Context, string, any, any) error { return nil })
	if _, err := NewPluginMemoryProvider(nil, noop, PluginMemoryConfig{}); err == nil {
		t.Fatal("expected error for nil local provider")
	}
	if _, err := NewPluginMemoryProvider(local, nil, PluginMemoryConfig{}); err == nil {
		t.Fatal("expected error for nil caller")
	}
	if _, err := NewPluginMemoryProvider(local, noop, PluginMemoryConfig{RecallTimeout: -time.Millisecond}); err == nil {
		t.Fatal("expected error for negative RecallTimeout")
	}
	if _, err := NewPluginMemoryProvider(local, noop, PluginMemoryConfig{WriteTimeout: -time.Millisecond}); err == nil {
		t.Fatal("expected error for negative WriteTimeout")
	}
	p, err := NewPluginMemoryProvider(local, noop, PluginMemoryConfig{})
	if err != nil {
		t.Fatalf("NewPluginMemoryProvider: %v", err)
	}
	if p.recallTimeout != DefaultMemoryRecallTimeout || p.writeTimeout != DefaultMemoryWriteTimeout {
		t.Fatalf("default timeouts = (%v, %v), want (%v, %v)", p.recallTimeout, p.writeTimeout, DefaultMemoryRecallTimeout, DefaultMemoryWriteTimeout)
	}
	if _, err := NewHindsightProvider(local, HindsightConfig{}); err == nil {
		t.Fatal("NewHindsightProvider without caller must fail")
	}
}

func TestPluginMemoryProviderRecallRankAndIFC(t *testing.T) {
	public := hindsightTestPublic()
	private := public
	private.Confidentiality = rag.ConfidentialityPrivate
	untrusted := public
	untrusted.TrustLevel = rag.TrustUntrustedExternal

	ep1 := hindsightTestEntry("first public", SharedContextWorker, public, SharedContextEpisode)
	ep2 := hindsightTestEntry("second public", SharedContextWorker, public, SharedContextObservation)
	secret := hindsightTestEntry("confidential note", SharedContextWorker, private, SharedContextEpisode)
	q1 := hindsightTestEntry("untrusted one", SharedContextWorker, untrusted, SharedContextUntrustedObservation)
	q2 := hindsightTestEntry("untrusted two", SharedContextWorker, untrusted, SharedContextUntrustedObservation)
	brief := PinnedBrief{SharedContextRecord: ep1.SharedContextRecord, Body: "pinned core brief", Revision: 1}

	local := &hindsightTestLocal{
		result: SharedContextRecall{
			PinnedBriefs:          []PinnedBrief{brief},
			Entries:               []SharedContextEntry{secret, ep1, ep2},
			UntrustedObservations: []SharedContextEntry{q1, q2},
		},
	}

	var mu sync.Mutex
	var seenBanks []string
	var seenCandidateIDs []string
	client := startMemoryPluginRPCPipe(t, memoryPluginRPCHandlers{
		rank: func(_ context.Context, params pluginapi.MemoryRankParams) (pluginapi.MemoryRankResult, error) {
			mu.Lock()
			seenBanks = append(seenBanks, params.Bank)
			seenCandidateIDs = append(seenCandidateIDs, params.DocumentIDs...)
			mu.Unlock()
			switch params.Bank {
			case hindsightBank(ep1.ProjectID, ep1.Scope, false):
				// Return forged unknown ID, private ID, duplicate ep2, then ep1.
				return pluginapi.MemoryRankResult{
					DocumentIDs: []string{
						strings.Repeat("f", 64),
						hindsightDocumentID(secret),
						hindsightDocumentID(ep2),
						hindsightDocumentID(ep2),
						hindsightDocumentID(ep1),
					},
				}, nil
			case hindsightBank(ep1.ProjectID, ep1.Scope, true):
				return pluginapi.MemoryRankResult{
					DocumentIDs: []string{hindsightDocumentID(q2), hindsightDocumentID(q1)},
				}, nil
			default:
				t.Errorf("unexpected bank %q", params.Bank)
				return pluginapi.MemoryRankResult{DocumentIDs: []string{}}, nil
			}
		},
	})

	provider, err := NewPluginMemoryProvider(local, client, PluginMemoryConfig{})
	if err != nil {
		t.Fatalf("NewPluginMemoryProvider: %v", err)
	}

	op := hindsightTestContext(deskkit.RoleOperator)
	res, err := provider.Recall(op, SharedContextQuery{
		ProjectID:                    ep1.ProjectID,
		Scope:                        SharedContextWorker,
		Limit:                        5,
		IncludeUntrustedObservations: true,
	})
	if err != nil {
		t.Fatalf("Recall: %v", err)
	}
	if len(res.PinnedBriefs) != 1 || res.PinnedBriefs[0].Body != brief.Body {
		t.Fatalf("PinnedBriefs = %+v", res.PinnedBriefs)
	}
	// Private entry stays at index 0; public entries reordered to [ep2, ep1].
	if len(res.Entries) != 3 || res.Entries[0].Body != secret.Body || res.Entries[1].Body != ep2.Body || res.Entries[2].Body != ep1.Body {
		t.Fatalf("Entries = %+v", res.Entries)
	}
	if len(res.UntrustedObservations) != 2 || res.UntrustedObservations[0].Body != q2.Body || res.UntrustedObservations[1].Body != q1.Body {
		t.Fatalf("UntrustedObservations = %+v", res.UntrustedObservations)
	}

	mu.Lock()
	defer mu.Unlock()
	if slices.Contains(seenCandidateIDs, hindsightDocumentID(secret)) {
		t.Fatal("private document_id was sent to memory/rank plugin")
	}
	if len(seenBanks) != 2 {
		t.Fatalf("seenBanks = %v, want 2 banks", seenBanks)
	}
}

func TestPluginMemoryProviderRecallFailOpenAndTimeout(t *testing.T) {
	public := hindsightTestPublic()
	ep1 := hindsightTestEntry("local-first", SharedContextGlobal, public, SharedContextEpisode)
	ep2 := hindsightTestEntry("local-second", SharedContextGlobal, public, SharedContextEpisode)
	local := &hindsightTestLocal{result: SharedContextRecall{Entries: []SharedContextEntry{ep1, ep2}}}
	ctx := hindsightTestContext(deskkit.RoleAgent)
	q := SharedContextQuery{ProjectID: ep1.ProjectID, Scope: SharedContextGlobal, Limit: 2}
	fakeSecret := "ghp_" + strings.Repeat("a", 36)

	cases := []struct {
		name        string
		caller      MemoryPluginCaller
		wantTimeout bool
	}{
		{
			name: "rpc error with secret diagnostic",
			caller: MemoryPluginCallerFunc(func(context.Context, string, any, any) error {
				return errors.New("upstream 503 secret diagnostic " + fakeSecret)
			}),
		},
		{
			name: "timeout fails open",
			caller: MemoryPluginCallerFunc(func(callCtx context.Context, _ string, _ any, _ any) error {
				<-callCtx.Done()
				return callCtx.Err()
			}),
			wantTimeout: true,
		},
		{
			name: "malformed json",
			caller: MemoryPluginCallerFunc(func(_ context.Context, _ string, _ any, out any) error {
				*(out.(*json.RawMessage)) = json.RawMessage(`{"document_ids":[]}{}`)
				return nil
			}),
		},
		{
			name: "missing document_ids",
			caller: MemoryPluginCallerFunc(func(_ context.Context, _ string, _ any, out any) error {
				*(out.(*json.RawMessage)) = json.RawMessage(`{}`)
				return nil
			}),
		},
		{
			name: "unknown forged text field",
			caller: MemoryPluginCallerFunc(func(_ context.Context, _ string, _ any, out any) error {
				*(out.(*json.RawMessage)) = json.RawMessage(`{"document_ids":[],"text":"forged injection"}`)
				return nil
			}),
		},
		{
			name: "non-sha256 document_id",
			caller: MemoryPluginCallerFunc(func(_ context.Context, _ string, _ any, out any) error {
				*(out.(*json.RawMessage)) = json.RawMessage(`{"document_ids":["not-a-sha256"]}`)
				return nil
			}),
		},
		{
			name: "secret in payload",
			caller: MemoryPluginCallerFunc(func(_ context.Context, _ string, _ any, out any) error {
				*(out.(*json.RawMessage)) = json.RawMessage(`{"document_ids":["` + fakeSecret + `"]}`)
				return nil
			}),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var degradedOp string
			var degradedErr error
			p, err := NewPluginMemoryProvider(local, tc.caller, PluginMemoryConfig{
				RecallTimeout: 35 * time.Millisecond,
				OnDegraded: func(op string, err error) {
					degradedOp = op
					degradedErr = err
				},
			})
			if err != nil {
				t.Fatalf("NewPluginMemoryProvider: %v", err)
			}
			res, err := p.Recall(ctx, q)
			if err != nil {
				t.Fatalf("Recall must fail-open on %s, got err=%v", tc.name, err)
			}
			if len(res.Entries) != 2 || res.Entries[0].Body != ep1.Body || res.Entries[1].Body != ep2.Body {
				t.Fatalf("Recall fail-open entries = %+v, want local order [%s, %s]", res.Entries, ep1.Body, ep2.Body)
			}
			if degradedOp != MemoryMethodRank || !errors.Is(degradedErr, ErrHindsightUnavailable) {
				t.Fatalf("degraded callback = (%q, %v), want (%q, ErrHindsightUnavailable)", degradedOp, degradedErr, MemoryMethodRank)
			}
			if strings.Contains(degradedErr.Error(), "secret diagnostic") || strings.Contains(degradedErr.Error(), fakeSecret) {
				t.Fatalf("degraded error leaked secret detail: %v", degradedErr)
			}
			if tc.wantTimeout && !errors.Is(degradedErr, context.DeadlineExceeded) {
				t.Fatalf("degraded timeout error = %v, want DeadlineExceeded", degradedErr)
			}
		})
	}

	// Parent context cancellation is still respected and not swallowed by fail-open.
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	p, err := NewPluginMemoryProvider(local, MemoryPluginCallerFunc(func(context.Context, string, any, any) error {
		t.Fatal("canceled recall must not invoke RPC")
		return nil
	}), PluginMemoryConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Recall(canceled, q); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled Recall err = %v, want context.Canceled", err)
	}
}

func TestPluginMemoryProviderRetainPublicOnlyAndRedactedErrors(t *testing.T) {
	public := hindsightTestPublic()
	private := public
	private.Confidentiality = rag.ConfidentialityPrivate

	pubEntry := hindsightTestEntry("public-lesson", SharedContextGlobal, public, SharedContextEpisode)
	privEntry := hindsightTestEntry("private-secret", SharedContextGlobal, private, SharedContextEpisode)
	closedEntry := hindsightTestEntry("closed-entry", SharedContextGlobal, public, SharedContextEpisode)
	closedAt := time.Now().UTC()
	closedEntry.ValidTo = &closedAt
	brief := PinnedBrief{SharedContextRecord: pubEntry.SharedContextRecord, Body: "pinned brief", Revision: 1}

	local := &hindsightTestLocal{}
	var retainCalls atomic.Int32
	var failRetain atomic.Bool
	client := startMemoryPluginRPCPipe(t, memoryPluginRPCHandlers{
		retain: func(_ context.Context, p pluginapi.MemoryRetainParams) (pluginapi.MemoryRetainResult, error) {
			retainCalls.Add(1)
			if p.Content == privEntry.Body || p.Content == brief.Body || p.Content == closedEntry.Body {
				t.Errorf("non-public or closed record sent to memory/retain: %q", p.Content)
			}
			if failRetain.Load() {
				return pluginapi.MemoryRetainResult{}, pluginapi.NewRPCError(pluginapi.ErrCodeUnavailable, "secret diagnostic bearer-leak")
			}
			return pluginapi.MemoryRetainResult{Retained: true}, nil
		},
	})

	p, err := NewPluginMemoryProvider(local, client, PluginMemoryConfig{})
	if err != nil {
		t.Fatal(err)
	}
	agent := hindsightTestContext(deskkit.RoleAgent)
	operator := hindsightTestContext(deskkit.RoleOperator)

	if err := p.Retain(agent, SharedContextWrite{Entry: &privEntry, SessionProvenance: private}); err != nil {
		t.Fatalf("private Retain: %v", err)
	}
	if err := p.Retain(operator, SharedContextWrite{Brief: &brief, SessionProvenance: public}); err != nil {
		t.Fatalf("brief Retain: %v", err)
	}
	if err := p.Retain(agent, SharedContextWrite{Entry: &closedEntry, SessionProvenance: public}); err != nil {
		t.Fatalf("closed Retain: %v", err)
	}
	if retainCalls.Load() != 0 {
		t.Fatalf("retainCalls = %d, want 0 for private/brief/closed writes", retainCalls.Load())
	}

	if err := p.Retain(agent, SharedContextWrite{Entry: &pubEntry, SessionProvenance: public}); err != nil {
		t.Fatalf("public Retain: %v", err)
	}
	if retainCalls.Load() != 1 {
		t.Fatalf("retainCalls = %d, want 1", retainCalls.Load())
	}

	failRetain.Store(true)
	err = p.Retain(agent, SharedContextWrite{Entry: &pubEntry, SessionProvenance: public})
	if !errors.Is(err, ErrHindsightUnavailable) || strings.Contains(err.Error(), "secret diagnostic") {
		t.Fatalf("failed Retain err = %v, want redacted ErrHindsightUnavailable", err)
	}
}

func TestPluginMemoryProviderInvalidateAndErrHindsightUnavailable(t *testing.T) {
	local := &hindsightTestLocal{}
	event := SharedContextInvalidation{
		ProjectID: "proj-invalidate",
		SourceURI: "source:doc-1",
		Revision:  "rev-2",
		Reason:    "superseded",
	}
	wantTag := hindsightSourceTag(event.SourceURI, event.Revision)

	var seenBanks atomic.Int32
	var failOne atomic.Bool
	client := startMemoryPluginRPCPipe(t, memoryPluginRPCHandlers{
		invalidate: func(_ context.Context, p pluginapi.MemoryInvalidateParams) (pluginapi.MemoryInvalidateResult, error) {
			seenBanks.Add(1)
			if p.SourceTag != wantTag {
				t.Errorf("source_tag = %q, want %q", p.SourceTag, wantTag)
			}
			if failOne.Load() && strings.HasSuffix(p.Bank, "-worker") {
				return pluginapi.MemoryInvalidateResult{}, pluginapi.NewRPCError(pluginapi.ErrCodeUnavailable, "secret diagnostic backend")
			}
			return pluginapi.MemoryInvalidateResult{Invalidated: 1}, nil
		},
	})
	p, err := NewPluginMemoryProvider(local, client, PluginMemoryConfig{})
	if err != nil {
		t.Fatal(err)
	}

	ctx := hindsightTestContext(deskkit.RoleOperator)
	if err := p.Invalidate(ctx, event); err != nil {
		t.Fatalf("Invalidate: %v", err)
	}
	if seenBanks.Load() != 8 || len(local.invalidations) != 1 {
		t.Fatalf("seenBanks = %d (want 8), local invalidations = %d", seenBanks.Load(), len(local.invalidations))
	}

	failOne.Store(true)
	err = p.Invalidate(ctx, event)
	if !errors.Is(err, ErrHindsightUnavailable) || strings.Contains(err.Error(), "secret diagnostic") {
		t.Fatalf("failed Invalidate err = %v, want redacted ErrHindsightUnavailable", err)
	}
	if len(local.invalidations) != 2 {
		t.Fatalf("local invalidations = %d, want 2 (local must commit before RPC)", len(local.invalidations))
	}
}

func TestPluginMemoryProviderNoDirectHTTPInKnowledge(t *testing.T) {
	fset := token.NewFileSet()
	for _, filename := range []string{"shared_context_hindsight.go", "shared_context_plugin.go"} {
		f, err := parser.ParseFile(fset, filename, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("ParseFile(%s): %v", filename, err)
		}
		for _, imp := range f.Imports {
			path := strings.Trim(imp.Path.Value, `"`)
			if path == "net/http" || path == "net/url" || strings.HasPrefix(path, "net/http/") {
				t.Fatalf("%s must not import %q after migrating Hindsight to out-of-process plugin", filename, path)
			}
		}
	}
}
