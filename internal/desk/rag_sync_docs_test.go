package desk

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"vernier/internal/desk/auth"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/rag"
)

func TestRAGSyncDocsTimeoutAndLongRunningWrite(t *testing.T) {
	app := &App{project: "project"}
	defer app.Close()

	for _, path := range []string{"/api/rag/sync/docs", "/p/demo/api/rag/sync/docs"} {
		if got := operationResponseTimeout(app, path); got != 10*time.Minute {
			t.Errorf("operationResponseTimeout(%q) = %v, want 10m", path, got)
		}
		if !isLongRunningWriteRoute(http.MethodPost, path) {
			t.Errorf("isLongRunningWriteRoute(POST, %q) = false, want true", path)
		}
		if isLongRunningWriteRoute(http.MethodGet, path) {
			t.Errorf("isLongRunningWriteRoute(GET, %q) = true, want false", path)
		}
	}
}

func TestRAGSyncDocsACLAndHTTPPG(t *testing.T) {
	ctx := t.Context()
	pool, _ := initTempPGPool(t, "ctx-rag-sync-docs-")
	dataDir := t.TempDir()
	app := &App{db: pool, project: "project", authRoot: dataDir}
	defer app.Close()
	if _, _, err := migrationsFor(app).migrateWithTrace(ctx); err != nil {
		t.Fatalf("migrateWithTrace: %v", err)
	}

	const host = "127.0.0.1:8791"
	h := app.Handler(host)
	doLocal := func(body, token string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "http://"+host+"/api/rag/sync/docs", strings.NewReader(body))
		req.Host = host
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-VRN-Desk", "1")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// Agent and connector must be denied with 403.
	if rec := doLocal(`{}`, AgentToken(app)); rec.Code != http.StatusForbidden {
		t.Fatalf("agent POST /api/rag/sync/docs = %d, want 403 body=%s", rec.Code, rec.Body.String())
	}
	if rec := doLocal(`{}`, app.ConnectorToken()); rec.Code != http.StatusForbidden {
		t.Fatalf("connector POST /api/rag/sync/docs = %d, want 403 body=%s", rec.Code, rec.Body.String())
	}

	// Operator admin passes ACL; with no docs-* sources returns 404.
	opTok := app.OperatorToken()
	for _, body := range []string{"", `{}`, `{"source_key":"docs-missing"}`} {
		if rec := doLocal(body, opTok); rec.Code != http.StatusNotFound {
			t.Fatalf("operator POST /api/rag/sync/docs body=%q = %d, want 404 body=%s", body, rec.Code, rec.Body.String())
		}
	}

	// A docs-* source without crawl manifest still returns 404.
	noManifestDir := filepath.Join(dataDir, "rag-cache", "docs-nomanifest")
	if err := os.MkdirAll(noManifestDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(noManifestDir, "index.md"), []byte("# No manifest\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := dbgen.New(pool).RagUpsertSource(ctx, dbgen.RagUpsertSourceParams{
		SourceKey: "docs-nomanifest", Title: "No Manifest", RootPath: noManifestDir,
		Authority: rag.AuthorityProduct, Trust: "untrusted", IncludeGlobs: json.RawMessage(`["*.md"]`),
	}); err != nil {
		t.Fatal(err)
	}
	if rec := doLocal(`{}`, opTok); rec.Code != http.StatusNotFound {
		t.Fatalf("operator bulk sync without manifest = %d, want 404 body=%s", rec.Code, rec.Body.String())
	}

	// Invalid source_key reaches SyncDocsBatch handler and returns 400.
	if rec := doLocal(`{"source_key":"not-docs"}`, opTok); rec.Code != http.StatusBadRequest {
		t.Fatalf("operator invalid source_key = %d, want 400 body=%s", rec.Code, rec.Body.String())
	}
}

func TestRAGSyncDocsRemoteRBACPG(t *testing.T) {
	ctx := t.Context()
	pool, _ := initTempPGPool(t, "ctx-rag-sync-rbac-")
	app := &App{db: pool, project: "proj-remote", authRoot: t.TempDir()}
	defer app.Close()
	if _, _, err := migrationsFor(app).migrateWithTrace(ctx); err != nil {
		t.Fatalf("migrateWithTrace: %v", err)
	}

	const host = "desk.example.com"
	proxies, err := ParseTrustedProxies("10.0.0.0/8")
	if err != nil {
		t.Fatal(err)
	}
	ConfigureServer(app, ServerConfig{
		Mode:           ModeRemote,
		PublicOrigin:   "https://" + host,
		TrustedProxies: proxies,
	})
	store := credentials(app).IdentityStore()
	mint := func(subID, login, role string) string {
		t.Helper()
		actor, _, _, err := store.UpsertActorFromGitIdentity(ctx, auth.GitUserProfile{
			Provider: "github", Host: "github.com", ExternalSubjectID: subID,
			Login: login, DisplayName: role, Email: login + "@example.org", EmailVerified: true,
		}, role)
		if err != nil {
			t.Fatal(err)
		}
		tok, err := store.CreateAPIToken(ctx, auth.CreateAPITokenInput{
			ActorID: actor.ID, Prefix: auth.TokenPrefixPAT, Role: role, Label: role + "-pat",
		})
		if err != nil {
			t.Fatal(err)
		}
		return tok.Token
	}

	viewerTok := mint("8101", "sync-viewer", deskkit.ProjectRoleViewer)
	memberTok := mint("8102", "sync-member", deskkit.ProjectRoleMember)
	maintTok := mint("8103", "sync-maint", deskkit.ProjectRoleMaintainer)
	adminTok := mint("8104", "sync-admin", deskkit.ProjectRoleAdmin)

	h := app.Handler(host)
	call := func(token string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8791/api/rag/sync/docs", strings.NewReader(`{}`))
		req.RemoteAddr = "10.0.0.9:1234"
		req.Header.Set("X-Forwarded-Host", host)
		req.Header.Set("X-Forwarded-Proto", "https")
		req.Header.Set("Origin", "https://"+host)
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	for name, tok := range map[string]string{
		"agent":      AgentToken(app),
		"connector":  app.ConnectorToken(),
		"viewer":     viewerTok,
		"member":     memberTok,
		"maintainer": maintTok,
	} {
		if rec := call(tok); rec.Code != http.StatusForbidden {
			t.Errorf("%s POST /api/rag/sync/docs = %d, want 403 body=%s", name, rec.Code, rec.Body.String())
		}
	}
	if rec := call(adminTok); rec.Code != http.StatusNotFound {
		t.Fatalf("admin POST /api/rag/sync/docs (no docs sources) = %d, want 404 body=%s", rec.Code, rec.Body.String())
	}
}
