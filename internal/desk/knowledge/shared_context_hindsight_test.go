package knowledge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"vernier/internal/desk/deskkit"
	"vernier/internal/rag"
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

func hindsightTestProvider(t *testing.T, local SharedContextProvider, config HindsightConfig, handle http.HandlerFunc) *HindsightProvider {
	t.Helper()
	server := httptest.NewServer(handle)
	t.Cleanup(server.Close)
	config.BaseURL = server.URL + "/"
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
	provider := hindsightTestProvider(t, local, HindsightConfig{}, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("unexpected recall method %s", r.Method)
		}
		var request struct {
			Query     string   `json:"query"`
			Tags      []string `json:"tags"`
			TagsMatch string   `json:"tags_match"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.Query == "" ||
			len(request.Tags) != 1 || request.Tags[0] != hindsightActiveTag || request.TagsMatch != "all_strict" {
			t.Errorf("invalid recall request: %+v, %v", request, err)
		}
		var candidates []SharedContextEntry
		switch r.URL.Path {
		case hindsightBank(first.ProjectID, first.Scope, false) + "/memories/recall":
			publicRequests.Add(1)
			candidates = []SharedContextEntry{secret, foreign, wrongRole, stale, laundered, noise, second, second, first}
		case hindsightBank(first.ProjectID, first.Scope, true) + "/memories/recall":
			quarantineRequests.Add(1)
			candidates = []SharedContextEntry{first, otherNoise, noise}
		default:
			t.Errorf("unexpected recall path %q", r.URL.Path)
		}
		matches := make([]map[string]string, 0, len(candidates))
		for _, entry := range candidates {
			matches = append(matches, map[string]string{"document_id": hindsightDocumentID(entry), "text": "forged content"})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"results": matches})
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
	provider := hindsightTestProvider(t, local, HindsightConfig{APIKey: "test-key"}, func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer test-key" || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("unexpected retain method or headers: %s", r.Method)
		}
		var request struct {
			Items []struct {
				Content    string   `json:"content"`
				DocumentID string   `json:"document_id"`
				Tags       []string `json:"tags"`
			} `json:"items"`
			Async bool `json:"async"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || !request.Async || len(request.Items) != 1 {
			t.Errorf("invalid retain request: %+v, %v", request, err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		entry := trustedEntry
		if request.Items[0].Content == quarantined.Body {
			entry = quarantined
		}
		expectedPath := hindsightBank(entry.ProjectID, entry.Scope, entry.Kind == SharedContextUntrustedObservation) + "/memories"
		item := request.Items[0]
		if r.URL.Path != expectedPath || item.Content != entry.Body || item.DocumentID != hindsightDocumentID(entry) || len(item.Tags) != 2+len(entry.DerivedFrom) {
			t.Errorf("wrong retain request to %s: %+v", r.URL.Path, item)
		}
		_, _ = io.WriteString(w, `{"success":true,"items_count":1,"async":true}`)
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
		t.Fatalf("local writes = %d, HTTP writes = %d", len(local.writes), requests.Load())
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
	var patches atomic.Int32
	provider := hindsightTestProvider(t, local, HindsightConfig{}, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == bank+"/documents":
			query := r.URL.Query()
			if fmt.Sprint(query["tags"]) != fmt.Sprint([]string{hindsightActiveTag, tag}) || query.Get("tags_match") != "all_strict" {
				t.Errorf("invalidation query = %s", r.URL.RawQuery)
			}
			if patches.Load() == 0 {
				_, _ = fmt.Fprintf(w, `{"items":[{"id":%q,"tags":[%q,%q]}]}`, id, tag, hindsightActiveTag)
			} else {
				_, _ = io.WriteString(w, `{"items":[]}`)
			}
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/default/banks/vrn-"):
			w.WriteHeader(http.StatusNotFound)
		case r.Method == http.MethodPatch && r.URL.Path == bank+"/documents/"+id:
			var body map[string][]string
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || fmt.Sprint(body["remove_tags"]) != "[vrn-active]" || fmt.Sprint(body["add_tags"]) != "[vrn-stale-input]" {
				t.Errorf("incorrect invalidation patch: %v, %v", body, err)
			}
			patches.Add(1)
			_, _ = io.WriteString(w, `{"success":true}`)
		case r.Method == http.MethodPost && r.URL.Path == bank+"/memories/recall":
			// Simulate a lagging Hindsight replica that still returns the withdrawn document.
			_, _ = fmt.Fprintf(w, `{"results":[{"document_id":%q}]}`, id)
		default:
			t.Errorf("unexpected method and path: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
		}
	})
	ctx := hindsightTestContext(deskkit.RoleOperator)
	for range 2 {
		if err := provider.Invalidate(ctx, event); err != nil {
			t.Fatal(err)
		}
	}
	if len(local.invalidations) != 2 || local.invalidations[0] != event || patches.Load() != 1 {
		t.Fatalf("invalidations = %+v, remote patches = %d", local.invalidations, patches.Load())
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
	local := &hindsightTestLocal{result: SharedContextRecall{Entries: []SharedContextEntry{first, second}}}
	ctx := hindsightTestContext(deskkit.RoleAgent)
	q := SharedContextQuery{ProjectID: first.ProjectID, Scope: first.Scope, Limit: 2}
	for _, test := range []struct {
		name   string
		handle http.HandlerFunc
	}{
		{"status", func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "secret diagnostic", 503) }},
		{"malformed", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{"results":[]}{}`) }},
		{"missing results", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{}`) }},
		{"oversized", func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, `{"results":[]}`+strings.Repeat(" ", hindsightBodyLimit))
		}},
		{"redirect", func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/target" {
				t.Error("redirect followed")
				return
			}
			http.Redirect(w, r, "/target", http.StatusTemporaryRedirect)
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			provider := hindsightTestProvider(t, local, HindsightConfig{}, test.handle)
			result, err := provider.Recall(ctx, q)
			if !errors.Is(err, ErrHindsightUnavailable) || len(result.Entries) != 0 || (err != nil && strings.Contains(err.Error(), "secret diagnostic")) {
				t.Fatalf("failed recall = %+v, %v", result, err)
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
	provider := hindsightTestProvider(t, local, HindsightConfig{RecallTimeout: 40 * time.Millisecond, WriteTimeout: 40 * time.Millisecond}, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush() // Delay the body after the status and headers arrive.
		select {
		case <-r.Context().Done():
		case <-release:
		}
	})
	defer close(release)
	ctx := hindsightTestContext(deskkit.RoleAgent)
	q := SharedContextQuery{ProjectID: first.ProjectID, Scope: first.Scope, Limit: 2}
	result, err := provider.Recall(ctx, q)
	if !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, ErrHindsightUnavailable) || len(result.Entries) != 0 {
		t.Fatalf("timed-out recall = %+v, %v", result, err)
	}
	if err := provider.Retain(ctx, SharedContextWrite{Entry: &first, SessionProvenance: public}); !errors.Is(err, context.DeadlineExceeded) || len(local.writes) != 1 {
		t.Fatalf("timed-out retain = %v, local writes = %d", err, len(local.writes))
	}
	if err := provider.Invalidate(ctx, SharedContextInvalidation{ProjectID: first.ProjectID, SourceURI: first.Anchor.SourceURI, Revision: first.Anchor.Revision}); !errors.Is(err, context.DeadlineExceeded) || len(local.invalidations) != 1 {
		t.Fatalf("timed-out invalidation = %v, local events = %d", err, len(local.invalidations))
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := provider.Recall(cancelled, q); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled recall = %v", err)
	}
}
