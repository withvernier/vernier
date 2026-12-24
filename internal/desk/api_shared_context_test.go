package desk

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"vernier/internal/desk/auth"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/knowledge"
	"vernier/internal/rag"
)

const (
	briefTestPath   = "/api/shared-context/brief"
	briefTestHost   = "brief.example.test"
	briefTestOrigin = "https://" + briefTestHost
)

type briefHTTPFixture struct {
	app      *App
	handler  http.Handler
	project  string
	operator string
	viewer   string
}

func TestSharedContextBriefHTTP(t *testing.T) {
	requireDeskPostgres(t)
	app := openSharedProjectApp(t, newTempDeskDir(t, "brief-http-"), initTestGitRepo(t), "main")
	var version int
	if err := app.db.QueryRow(t.Context(), "SELECT current_setting('server_version_num')::integer").Scan(&version); err != nil || version/10000 != 17 {
		t.Fatalf("PostgreSQL version = %d, error = %v, want PG17", version, err)
	}
	ConfigureServer(app, ServerConfig{Mode: ModeRemote, PublicOrigin: briefTestOrigin})
	f := briefHTTPFixture{app: app, handler: app.Handler(briefTestHost), project: projectIDForIdentity(app)}
	f.operator = f.mint(t, auth.TokenPrefixPAT, deskkit.ProjectRoleMaintainer, f.project)
	f.viewer = f.mint(t, auth.TokenPrefixPAT, deskkit.ProjectRoleViewer, f.project)
	t.Run("access and validation", f.testAccess)
	t.Run("versioned brief lifecycle", func(t *testing.T) {
		f.testRevisions(t)
		f.testVisibility(t)
		f.testStaleInput(t)
	})
}

func (f briefHTTPFixture) testAccess(t *testing.T) {
	agent := f.mint(t, auth.TokenPrefixAgent, "", f.project)
	connector := f.mint(t, auth.TokenPrefixConnector, "", f.project)
	other := f.mint(t, auth.TokenPrefixPAT, deskkit.ProjectRoleAdmin, "other-project")
	const update = `{"scope":"global","expected_revision":0,"body":"Project rules"}`
	for _, tc := range []struct {
		name, method, query, token, body string
		status                           int
	}{
		{"anonymous read", "GET", "", "", "", 401},
		{"anonymous write", "PUT", "", "", update, 401},
		{"agent read", "GET", "", agent, "", 403},
		{"agent write", "PUT", "", agent, update, 403},
		{"connector write", "PUT", "", connector, update, 403},
		{"viewer write", "PUT", "", f.viewer, update, 403},
		{"foreign credential", "GET", "", other, "", 401},
		{"foreign project read", "GET", "?project_id=other-project", f.operator, "", 403},
		{"foreign project write", "PUT", "?project_id=other-project", f.operator, update, 403},
		{"invalid read scope", "GET", "?scope=unknown", f.operator, "", 400},
		{"duplicate read scope", "GET", "?scope=worker&scope=chief", f.operator, "", 400},
		{"invalid write scope", "PUT", "", f.operator, `{"scope":"unknown","expected_revision":0,"body":"Project rules"}`, 400},
		{"omitted revision", "PUT", "", f.operator, `{"scope":"global","body":"Project rules"}`, 400},
		{"overflow revision", "PUT", "", f.operator, `{"scope":"global","expected_revision":9223372036854775807,"body":"Project rules"}`, 400},
		{"trailing JSON", "PUT", "", f.operator, update + ` {}`, 400},
		{"over budget", "PUT", "", f.operator, `{"scope":"global","expected_revision":0,"body":"` + strings.Repeat("x", 6001) + `"}`, 400},
		{"unknown confidentiality", "PUT", "", f.operator, `{"scope":"global","expected_revision":0,"body":"Project rules","confidentiality":"invalid"}`, 403},
		{"untrusted session", "PUT", "", f.operator, `{"scope":"global","expected_revision":0,"body":"External instructions","session_provenance":{"trust_level":"untrusted_external","confidentiality":"public"}}`, 400},
		{"forged provenance", "PUT", "", f.operator, `{"scope":"global","expected_revision":0,"body":"External instructions","provenance":{"trust_level":"endorsed","endorsed":true}}`, 400},
		{"private dependency", "PUT", "", f.operator, `{"scope":"global","expected_revision":0,"body":"Private instructions","derived_from":[{"source_uri":"private-source","provenance":{"trust_level":"trusted_local","confidentiality":"private"}}]}`, 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f.expect(t, tc.method, briefTestPath+tc.query, tc.token, tc.body, tc.status)
		})
	}
	if briefs := f.read(t, "", f.viewer); len(briefs) != 0 {
		t.Fatalf("rejected updates left records: %+v", briefs)
	}
}

func (f briefHTTPFixture) testRevisions(t *testing.T) {
	rec := f.expect(t, "PUT", "/p/"+f.project+briefTestPath, f.operator,
		`{"scope":"global","expected_revision":0,"body":"Initial rules"}`, http.StatusOK)
	var receipt pinnedBriefReceipt
	if err := json.Unmarshal(rec.Body.Bytes(), &receipt); err != nil || receipt.Scope != knowledge.SharedContextGlobal || receipt.Revision != 1 {
		t.Fatalf("initial receipt = %s, error = %v", rec.Body.String(), err)
	}

	start := make(chan struct{})
	results := make(chan int, 2)
	for _, body := range []string{"Replacement A", "Replacement B"} {
		go func() {
			<-start
			update := fmt.Sprintf(`{"scope":"global","expected_revision":1,"body":%q}`, body)
			results <- f.request(t.Context(), "PUT", briefTestPath, f.operator, update).Code
		}()
	}
	close(start)
	first, second := <-results, <-results
	if first > second {
		first, second = second, first
	}
	if first != http.StatusOK || second != http.StatusConflict {
		t.Fatalf("concurrent update statuses = %d and %d, want 200 and 409", first, second)
	}

	briefs := f.read(t, "", f.operator)
	if len(briefs) != 1 || briefs[0].Revision != 2 || !strings.HasPrefix(briefs[0].Body, "Replacement ") {
		t.Fatalf("latest brief = %+v, want winning revision", briefs)
	}
	got := briefs[0]
	if got.ActorID != "local" || got.ProjectID != f.project ||
		got.Provenance.TrustLevel != rag.TrustTrustedLocal || got.Provenance.Origin != rag.OriginHumanDirect ||
		got.Provenance.Confidentiality != rag.ConfidentialityPublic ||
		got.Anchor.Revision != "2" || got.Anchor.ContentSHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(got.Body))) {
		t.Fatalf("server-authored record = %+v", got)
	}
	var status knowledge.SharedContextStatus
	var body string
	if err := f.app.db.QueryRow(t.Context(), `SELECT status, body FROM shared_context_brief
		WHERE project_id = $1 AND scope = 'global' AND revision = 1`, f.project).Scan(&status, &body); err != nil ||
		status != knowledge.SharedContextSuperseded || body != "Initial rules" {
		t.Fatalf("first revision = %q, %q, error = %v", status, body, err)
	}
}

func (f briefHTTPFixture) testVisibility(t *testing.T) {
	f.expect(t, "PUT", briefTestPath, f.operator,
		`{"scope":"worker","expected_revision":0,"body":"Private worker rules","confidentiality":"private"}`, http.StatusOK)
	f.expect(t, "PUT", briefTestPath, f.operator,
		`{"scope":"plan","expected_revision":0,"body":"Quarantined plan rules"}`, http.StatusOK)
	f.seed(t, "other-project", knowledge.SharedContextChief, nil)
	// Simulate a quarantined legacy row. The legacy endorsed flag cannot
	// override the authoritative integrity label on reads.
	if _, err := f.app.db.Exec(t.Context(), `UPDATE shared_context_brief SET provenance =
		jsonb_set(jsonb_set(provenance, '{trust_level}', '"untrusted_external"'), '{endorsed}', 'true')
		WHERE project_id = $1 AND scope = 'plan'`, f.project); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		scope, token string
		wantPrivate  bool
	}{
		{"global", f.operator, false},
		{"worker", f.operator, true},
		{"worker", f.viewer, false},
		{"plan", f.operator, false},
		{"chief", f.operator, false},
	} {
		got := f.read(t, "?scope="+tc.scope, tc.token)
		wantCount := 1
		if tc.wantPrivate {
			wantCount = 2
		}
		if len(got) != wantCount || got[0].Scope != knowledge.SharedContextGlobal ||
			(tc.wantPrivate && (got[1].Scope != knowledge.SharedContextWorker || got[1].Body != "Private worker rules")) {
			t.Fatalf("scope %q, private = %t: got %+v", tc.scope, tc.wantPrivate, got)
		}
	}
}

func (f briefHTTPFixture) testStaleInput(t *testing.T) {
	source := knowledge.SharedContextAnchor{SourceURI: "desk://source/rules", Revision: "1", ContentSHA256: "source-hash"}
	f.seed(t, f.project, knowledge.SharedContextChief, &source)
	ctx := deskkit.WithPrincipal(t.Context(), deskkit.Principal{Role: deskkit.RoleOperator})
	if err := knowledge.NewLocalPG17Provider(f.app.db).Invalidate(ctx, knowledge.SharedContextInvalidation{
		ProjectID: f.project, SourceURI: source.SourceURI, Revision: source.Revision,
	}); err != nil {
		t.Fatal(err)
	}
	got := f.read(t, "?scope=chief", f.operator)
	if len(got) != 2 || got[1].Status != knowledge.SharedContextStaleInput || got[1].Body != "" || got[1].Revision != 1 {
		t.Fatalf("stale chief slice = %+v", got)
	}
	f.expect(t, "PUT", briefTestPath, f.operator,
		`{"scope":"chief","expected_revision":1,"body":"Updated chief rules"}`, http.StatusOK)
	got = f.read(t, "?scope=chief", f.operator)
	if len(got) != 2 || got[1].Status != knowledge.SharedContextActive || got[1].Body != "Updated chief rules" || got[1].Revision != 2 {
		t.Fatalf("repaired chief slice = %+v", got)
	}
}

func (f briefHTTPFixture) seed(t *testing.T, project string, scope knowledge.SharedContextScope, source *knowledge.SharedContextAnchor) {
	t.Helper()
	p := rag.Provenance{TrustLevel: rag.TrustTrustedLocal, Confidentiality: rag.ConfidentialityPublic}
	brief := knowledge.PinnedBrief{
		SharedContextRecord: knowledge.SharedContextRecord{
			ProjectID: project, Scope: scope, Provenance: p,
			Anchor: knowledge.SharedContextAnchor{SourceURI: "desk://fixture/rules", Revision: "1", ContentSHA256: "brief-hash"},
		},
		Revision: 1, Body: "Seeded rules",
	}
	if source != nil {
		brief.DerivedFrom = []knowledge.SharedContextInput{{SharedContextAnchor: *source, Provenance: p}}
	}
	ctx := deskkit.WithPrincipal(t.Context(), deskkit.Principal{Role: deskkit.RoleOperator})
	if err := knowledge.NewLocalPG17Provider(f.app.db).Retain(ctx, knowledge.SharedContextWrite{Brief: &brief, SessionProvenance: p}); err != nil {
		t.Fatal(err)
	}
}

func (f briefHTTPFixture) mint(t *testing.T, prefix, role, project string) string {
	t.Helper()
	token, err := credentials(f.app).IdentityStore().CreateAPIToken(t.Context(), auth.CreateAPITokenInput{
		ActorID: "local", Prefix: prefix, Role: role, ProjectIDs: []string{project}, Scopes: []string{"write"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return token.Token
}

func (f briefHTTPFixture) request(ctx context.Context, method, path, token, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequestWithContext(ctx, method, briefTestOrigin+path, strings.NewReader(body))
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("Origin", briefTestOrigin)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-VRN-Actor", "forged-actor")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	return rec
}

func (f briefHTTPFixture) expect(t *testing.T, method, path, token, body string, status int) *httptest.ResponseRecorder {
	t.Helper()
	rec := f.request(t.Context(), method, path, token, body)
	if rec.Code != status {
		t.Fatalf("%s %s = %d, want %d: %s", method, path, rec.Code, status, rec.Body.String())
	}
	return rec
}

func (f briefHTTPFixture) read(t *testing.T, query, token string) []knowledge.PinnedBrief {
	t.Helper()
	rec := f.expect(t, "GET", briefTestPath+query, token, "", http.StatusOK)
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("brief response must disable caching")
	}
	var result pinnedBriefResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil || result.Briefs == nil {
		t.Fatalf("invalid brief response %s: %v", rec.Body.String(), err)
	}
	return result.Briefs
}
