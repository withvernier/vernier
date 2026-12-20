package integration_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
)

func doMergeChecksReq(t *testing.T, f *projectFixture, method, path, actor, bearer string) *httptest.ResponseRecorder {
	t.Helper()
	var body *bytes.Reader
	if method == http.MethodPost || method == http.MethodPut {
		body = bytes.NewReader([]byte(`{"name":"evil","command":"true"}`))
	} else {
		body = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, origin+path, body)
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("Origin", origin)
	if actor != "" {
		req.Header.Set("X-VRN-Actor", actor)
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	if method == http.MethodPost || method == http.MethodPut {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	return rec
}

func TestAgentMergeChecksListReadOnlyAndNoCommandLeak(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]
	const (
		secretUnit     = "echo SECRET_UNIT_SHELL_CMD_123 && go test ./internal/desk"
		secretWeb      = "echo SECRET_WEB_SHELL_CMD_456 && bun --cwd web test"
		secretWildcard = "echo SECRET_WILDCARD_CMD_789 && make test"
	)

	t.Run("exact names without wildcard never leak commands", func(t *testing.T) {
		t.Setenv("VRN_MERGE_CHECKS", `{"web-test":"`+secretWeb+`","unit":"`+secretUnit+`"}`)
		rec := doMergeChecksReq(t, f, http.MethodGet, "/api/agent/merge-checks", "agent", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /api/agent/merge-checks = %d: %s", rec.Code, rec.Body.String())
		}
		raw := rec.Body.String()
		for _, forbidden := range []string{secretUnit, secretWeb, "SECRET_UNIT", "SECRET_WEB", "go test", "bun --cwd", "command"} {
			if strings.Contains(raw, forbidden) {
				t.Fatalf("response leaked %q: %s", forbidden, raw)
			}
		}
		var resp AgentMergeChecksResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		if resp.Repo != repo.Key || !slices.Equal(resp.Names, []string{"unit", "web-test"}) || resp.HasWildcard || resp.AcceptVerifiedScenarios || resp.ConfigError != "" {
			t.Fatalf("unexpected response: %+v", resp)
		}
	})

	t.Run("plain wildcard sets has_wildcard without accept_verified_scenarios", func(t *testing.T) {
		t.Setenv("VRN_MERGE_CHECKS", `{"*":"`+secretWildcard+`"}`)
		rec := doMergeChecksReq(t, f, http.MethodGet, "/api/agent/merge-checks", "agent", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /api/agent/merge-checks = %d: %s", rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), "SECRET_WILDCARD") {
			t.Fatalf("response leaked wildcard command: %s", rec.Body.String())
		}
		var resp AgentMergeChecksResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		if len(resp.Names) != 0 || !resp.HasWildcard || resp.AcceptVerifiedScenarios {
			t.Fatalf("unexpected plain wildcard response: %+v", resp)
		}
	})

	t.Run("verified wildcard sets both flags and excludes star from names", func(t *testing.T) {
		t.Setenv("VRN_MERGE_CHECKS", `{"*":{"command":"`+secretWildcard+`","accept_verified_scenarios":true},"unit":"`+secretUnit+`"}`)
		rec := doMergeChecksReq(t, f, http.MethodGet, "/api/agent/merge-checks", "agent", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /api/agent/merge-checks = %d: %s", rec.Code, rec.Body.String())
		}
		raw := rec.Body.String()
		if strings.Contains(raw, "SECRET_WILDCARD") || strings.Contains(raw, "SECRET_UNIT") {
			t.Fatalf("response leaked command text: %s", raw)
		}
		var resp AgentMergeChecksResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		if !slices.Equal(resp.Names, []string{"unit"}) || !resp.HasWildcard || !resp.AcceptVerifiedScenarios {
			t.Fatalf("unexpected verified wildcard response: %+v", resp)
		}
	})

	t.Run("unconfigured project returns empty slice and false wildcard", func(t *testing.T) {
		t.Setenv("HOME", t.TempDir())
		t.Setenv("VRN_MERGE_CHECKS", "")
		if err := os.Unsetenv("VRN_MERGE_CHECKS"); err != nil {
			t.Fatal(err)
		}
		rec := doMergeChecksReq(t, f, http.MethodGet, "/api/agent/merge-checks", "agent", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /api/agent/merge-checks = %d: %s", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), `"names":[]`) {
			t.Fatalf("expected non-null empty names array: %s", rec.Body.String())
		}
		var resp AgentMergeChecksResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		if len(resp.Names) != 0 || resp.HasWildcard || resp.ConfigError != "" {
			t.Fatalf("unexpected empty response: %+v", resp)
		}
	})

	t.Run("invalid config reports safe config_error without leaking raw payload", func(t *testing.T) {
		t.Setenv("VRN_MERGE_CHECKS", `{"unit":"SECRET_BROKEN_CMD","bad":"   "}`)
		rec := doMergeChecksReq(t, f, http.MethodGet, "/api/agent/merge-checks", "agent", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /api/agent/merge-checks = %d: %s", rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), "SECRET_BROKEN_CMD") {
			t.Fatalf("config error leaked command: %s", rec.Body.String())
		}
		var resp AgentMergeChecksResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		if len(resp.Names) != 0 || resp.HasWildcard || resp.ConfigError == "" {
			t.Fatalf("expected safe config_error, got %+v", resp)
		}
	})

	t.Run("explicit repo query parameter and 404 on unknown repo", func(t *testing.T) {
		t.Setenv("VRN_MERGE_CHECKS", `{"unit":"true"}`)
		okRec := doMergeChecksReq(t, f, http.MethodGet, "/api/agent/merge-checks?repo="+repo.Key, "agent", "")
		if okRec.Code != http.StatusOK {
			t.Fatalf("explicit repo GET = %d: %s", okRec.Code, okRec.Body.String())
		}
		missRec := doMergeChecksReq(t, f, http.MethodGet, "/api/agent/merge-checks?repo=unknown-repo", "agent", "")
		if missRec.Code != http.StatusNotFound {
			t.Fatalf("unknown repo GET = %d, want 404: %s", missRec.Code, missRec.Body.String())
		}
	})
}

func TestAgentMergeChecksAuthorizationMatrix(t *testing.T) {
	f := newProjectFixture(t)
	t.Setenv("VRN_MERGE_CHECKS", `{"unit":"true"}`)

	if rec := doMergeChecksReq(t, f, http.MethodGet, "/api/agent/merge-checks", "agent", ""); rec.Code != http.StatusOK {
		t.Fatalf("agent GET = %d, want 200", rec.Code)
	}
	if rec := doMergeChecksReq(t, f, http.MethodGet, "/api/agent/merge-checks", "", f.app.OperatorToken()); rec.Code != http.StatusOK {
		t.Fatalf("operator GET = %d, want 200", rec.Code)
	}
	if rec := doMergeChecksReq(t, f, http.MethodGet, "/api/agent/merge-checks", "", f.app.ConnectorToken()); rec.Code != http.StatusForbidden {
		t.Fatalf("connector GET = %d, want 403", rec.Code)
	}
	if rec := doMergeChecksReq(t, f, http.MethodGet, "/api/agent/merge-checks", "", ""); rec.Code != http.StatusForbidden {
		t.Fatalf("unknown GET = %d, want 403", rec.Code)
	}
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
		if rec := doMergeChecksReq(t, f, method, "/api/agent/merge-checks", "agent", ""); rec.Code != http.StatusForbidden {
			t.Fatalf("agent %s /api/agent/merge-checks = %d, want 403", method, rec.Code)
		}
	}
}
