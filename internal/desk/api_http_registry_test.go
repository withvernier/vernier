package desk

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"vernier/internal/gitcheck"
	"vernier/internal/openspec"
)

func TestHTTPRegistryEndpoint(t *testing.T) {
	for _, role := range []PrincipalRole{RoleAgent, RoleOperator} {
		allowed, matched := defaultRouteRegistry.Authorize(role, http.MethodGet, httpRegistryPath)
		if !matched || allowed != (role == RoleOperator) {
			t.Fatalf("role %v: matched %t allowed %t", role, matched, allowed)
		}
	}
	root := t.TempDir()
	if err := os.WriteFile(root+"/api.ts", []byte("const app = Fastify(); app.get('/ready', ready)"), 0600); err != nil {
		t.Fatal(err)
	}
	a := &App{project: "demo", repos: map[string]gitcheck.Repository{"demo": {Path: root}}}
	request := httptest.NewRequest(http.MethodGet, httpRegistryPath+"?dir=other", nil)
	w := httptest.NewRecorder()
	a.handleHTTPRegistry(w, request)
	var reg openspec.HTTPRegistry
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &reg) != nil || len(reg.Routes) != 1 || reg.Routes[0].Path != "/ready" {
		t.Fatal(w.Code, w.Body.String())
	}
	a.project = "missing"
	w = httptest.NewRecorder()
	a.handleHTTPRegistry(w, request)
	if w.Code != 404 {
		t.Fatal(w.Code)
	}
}
