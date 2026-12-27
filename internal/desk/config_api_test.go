package desk

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/routes"
	"vernier/internal/runtimeconfig"
)

func TestConfigEffectiveEndpointRedactionProvenanceAndEnvAudit(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(dir, "runtime.yaml")
	if err := os.WriteFile(cfgPath, []byte("backup:\n  keep: 9\nlogging:\n  level: debug\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("VRN_DATABASE_URL", "postgres://admin:top-secret-db-pass@db.internal:5432/vernier?sslmode=require")
	t.Setenv("VRN_RAG_EMBED_API_KEY", "sk-api-embed-secret")
	t.Setenv("VRN_RERANK_API_KEY", "sk-api-rerank-secret")
	t.Setenv("VRN_UNKNOWN_EFFECTIVE_KEY", "1")

	snap, err := runtimeconfig.LoadSnapshot(runtimeconfig.LoadOptions{
		ConfigPath: cfgPath,
		Project:    "demo",
		Flags: map[string]runtimeconfig.FlagOverride{
			"server.mode": {Flag: "--mode", Value: "local"},
		},
	})
	if err != nil {
		t.Fatalf("LoadSnapshot: %v", err)
	}
	runtimeconfig.SetCurrentSnapshot(snap)
	t.Cleanup(runtimeconfig.ResetCurrentSnapshot)

	app := &App{project: "demo"}
	defer app.Close()
	handler := app.Handler(testHost)

	req := httptest.NewRequest(http.MethodGet, origin+"/api/config/effective", nil)
	req.Host = testHost
	req.Header.Set("Authorization", "Bearer "+app.OperatorToken())
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/config/effective = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}

	rawBody := rec.Body.String()
	for _, secret := range []string{"top-secret-db-pass", "sk-api-embed-secret", "sk-api-rerank-secret"} {
		if strings.Contains(rawBody, secret) {
			t.Fatalf("GET /api/config/effective leaked secret %q in body:\n%s", secret, rawBody)
		}
	}

	var resp EffectiveConfigResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal response: %v\nbody=%s", err, rawBody)
	}
	if resp.ConfigPath != cfgPath || resp.Project != "demo" {
		t.Fatalf("unexpected snapshot metadata: path=%q project=%q", resp.ConfigPath, resp.Project)
	}
	if resp.Config.Backup.Keep != 9 || resp.Config.Logging.Level != "debug" || resp.Config.Server.Mode != "local" {
		t.Fatalf("unexpected effective config: keep=%d level=%q mode=%q", resp.Config.Backup.Keep, resp.Config.Logging.Level, resp.Config.Server.Mode)
	}
	if !strings.Contains(resp.Config.Database.URL, "***") || !strings.Contains(resp.Config.Database.URL, "db.internal") {
		t.Fatalf("expected sanitized database.url, got %q", resp.Config.Database.URL)
	}
	if resp.Config.RAG.EmbedAPIKey != runtimeconfig.RedactedPlaceholder || resp.Config.RAG.RerankAPIKey != runtimeconfig.RedactedPlaceholder {
		t.Fatalf("expected redacted RAG keys, got embed=%q rerank=%q", resp.Config.RAG.EmbedAPIKey, resp.Config.RAG.RerankAPIKey)
	}

	provMap := make(map[string]runtimeconfig.Provenance, len(resp.Provenance))
	for _, p := range resp.Provenance {
		provMap[p.Key] = p
	}
	if p := provMap["backup.keep"]; p.Kind != runtimeconfig.SourceFile {
		t.Fatalf("backup.keep provenance = %+v, want runtime.yaml", p)
	}
	if p := provMap["server.mode"]; p.Kind != runtimeconfig.SourceFlag || p.Source != "flag:--mode" {
		t.Fatalf("server.mode provenance = %+v, want flag:--mode", p)
	}
	if p := provMap["database.url"]; p.Kind != runtimeconfig.SourceEnv || !p.Secret {
		t.Fatalf("database.url provenance = %+v, want secret env", p)
	}
	if p := provMap["rag.rerank_api_key"]; !p.Deprecated || p.Replacement != "VRN_RAG_RERANK_API_KEY" || !p.Secret {
		t.Fatalf("rag.rerank_api_key provenance = %+v, want deprecated secret env", p)
	}
	if !slices.Contains(resp.EnvAudit.Unknown, "VRN_UNKNOWN_EFFECTIVE_KEY") {
		t.Fatalf("expected VRN_UNKNOWN_EFFECTIVE_KEY in env_audit.unknown, got %+v", resp.EnvAudit.Unknown)
	}
	if len(resp.Warnings) == 0 || resp.Warnings[0].EnvVar != "VRN_RERANK_API_KEY" {
		t.Fatalf("expected compat warning for VRN_RERANK_API_KEY, got %+v", resp.Warnings)
	}
}

func TestConfigEffectiveEndpointACLAndFallback(t *testing.T) {
	// 1. Declarative ACL checks: local operator-only, remote admin-only, deny-by-default on write methods.
	reg := routes.DefaultACLRegistry()
	for _, role := range []deskkit.PrincipalRole{
		deskkit.RoleOperator, deskkit.RoleAgent, deskkit.RoleConnector, deskkit.RoleUnknown,
	} {
		allowed, matched := reg.Authorize(role, http.MethodGet, "/api/config/effective")
		want := role == deskkit.RoleOperator
		if !matched || allowed != want {
			t.Fatalf("local GET /api/config/effective role=%s: matched=%v allowed=%v, want matched=true allowed=%v",
				role, matched, allowed, want)
		}
	}

	remoteCases := []struct {
		name      string
		principal deskkit.Principal
		want      bool
	}{
		{"admin", deskkit.Principal{Role: deskkit.RoleOperator, ActorID: "usr:admin", ProjectRole: deskkit.ProjectRoleAdmin}, true},
		{"maintainer", deskkit.Principal{Role: deskkit.RoleOperator, ActorID: "usr:maint", ProjectRole: deskkit.ProjectRoleMaintainer}, false},
		{"member", deskkit.Principal{Role: deskkit.RoleOperator, ActorID: "usr:member", ProjectRole: deskkit.ProjectRoleMember}, false},
		{"viewer", deskkit.Principal{Role: deskkit.RoleOperator, ActorID: "usr:viewer", ProjectRole: deskkit.ProjectRoleViewer}, false},
		{"agent", deskkit.Principal{Role: deskkit.RoleAgent, ID: "agent:tok"}, false},
		{"connector", deskkit.Principal{Role: deskkit.RoleConnector, ID: "connector:tok"}, false},
	}
	for _, tc := range remoteCases {
		allowed, matched := reg.AuthorizePrincipal(tc.principal, http.MethodGet, "/api/config/effective", true)
		if !matched || allowed != tc.want {
			t.Fatalf("remote GET /api/config/effective principal=%s: matched=%v allowed=%v, want matched=true allowed=%v",
				tc.name, matched, allowed, tc.want)
		}
	}

	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		if reg.CanAccess(deskkit.RoleOperator, method, "/api/config/effective") {
			t.Fatalf("%s /api/config/effective must be denied", method)
		}
	}

	// 2. End-to-end HTTP ACL enforcement and fallback snapshot resolution when CurrentSnapshot is nil.
	runtimeconfig.ResetCurrentSnapshot()
	t.Cleanup(runtimeconfig.ResetCurrentSnapshot)

	app := &App{project: "demo"}
	defer app.Close()
	handler := app.Handler(testHost)

	agentReq := httptest.NewRequest(http.MethodGet, origin+"/api/config/effective", nil)
	agentReq.Host = testHost
	agentReq.Header.Set("X-VRN-Desk", "1")
	agentReq.Header.Set("X-VRN-Actor", "agent")
	agentRec := httptest.NewRecorder()
	handler.ServeHTTP(agentRec, agentReq)
	if agentRec.Code != http.StatusForbidden {
		t.Fatalf("agent GET /api/config/effective = %d, want 403", agentRec.Code)
	}

	connReq := httptest.NewRequest(http.MethodGet, origin+"/api/config/effective", nil)
	connReq.Host = testHost
	connReq.Header.Set("Authorization", "Bearer "+app.ConnectorToken())
	connRec := httptest.NewRecorder()
	handler.ServeHTTP(connRec, connReq)
	if connRec.Code != http.StatusForbidden {
		t.Fatalf("connector GET /api/config/effective = %d, want 403", connRec.Code)
	}

	opReq := httptest.NewRequest(http.MethodGet, origin+"/api/config/effective", nil)
	opReq.Host = testHost
	opReq.Header.Set("Authorization", "Bearer "+app.OperatorToken())
	opRec := httptest.NewRecorder()
	handler.ServeHTTP(opRec, opReq)
	if opRec.Code != http.StatusOK {
		t.Fatalf("fallback operator GET /api/config/effective = %d, want 200; body=%s", opRec.Code, opRec.Body.String())
	}
	var resp EffectiveConfigResponse
	if err := json.Unmarshal(opRec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal fallback response: %v", err)
	}
	if len(resp.Provenance) == 0 {
		t.Fatalf("expected non-empty default provenance in fallback response: %+v", resp)
	}
}
