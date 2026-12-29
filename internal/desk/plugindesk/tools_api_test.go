package plugindesk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"go.uber.org/goleak"

	"vernier/internal/desk/deskkit"
	"vernier/internal/plugins"
	"vernier/pkg/pluginapi"
)

func testToolsAPIManifest() pluginapi.Manifest {
	return pluginapi.Manifest{
		ManifestVersion: pluginapi.ManifestVersionV1,
		ID:              "vernier.tools.github",
		Name:            "GitHub Tools Test Plugin",
		Version:         "1.0.0",
		Description:     "Helper plugin for ToolsBridge HTTP API tests",
		Capabilities: []pluginapi.Capability{
			pluginapi.CapabilityToolsProvide,
			pluginapi.CapabilitySourceProvide,
		},
	}
}

func testToolsAPISpecs() []pluginapi.PluginToolSpec {
	return []pluginapi.PluginToolSpec{
		{
			Name:        "github.list_issues",
			Description: "List GitHub issues",
			InputSchema: map[string]any{"type": "object", "properties": map[string]any{"state": map[string]any{"type": "string"}}},
			ReadOnly:    true,
		},
		{
			Name:        "github.create_issue",
			Description: "Create a GitHub issue",
			InputSchema: map[string]any{"type": "object", "properties": map[string]any{"title": map[string]any{"type": "string"}}},
			ReadOnly:    false,
		},
		{
			Name:        "github.fail_rpc",
			Description: "Simulate RPC error modes",
			InputSchema: map[string]any{"type": "object", "properties": map[string]any{"mode": map[string]any{"type": "string"}}},
			ReadOnly:    true,
		},
	}
}

func TestToolsAPIHelperProcess(t *testing.T) {
	if !slices.Contains(os.Args, "--vrn-tools-api-helper") {
		if err := testToolsAPIManifest().Validate(); err != nil {
			t.Fatalf("testToolsAPIManifest invalid: %v", err)
		}
		return
	}
	srv, err := pluginapi.NewServer(testToolsAPIManifest(), pluginapi.ServerOptions{
		OnInitialize: func(context.Context, pluginapi.InitContext) error { return nil },
		OnHealth:     func(context.Context) (pluginapi.HealthResult, error) { return pluginapi.HealthResult{Status: pluginapi.HealthStatusOK}, nil },
	})
	if err != nil {
		os.Exit(2)
	}
	srv.Handle(pluginapi.MethodToolsList, func(context.Context, json.RawMessage) (any, error) {
		return pluginapi.ToolsListResult{Tools: testToolsAPISpecs()}, nil
	})
	srv.Handle(pluginapi.MethodToolsCall, func(_ context.Context, raw json.RawMessage) (any, error) {
		var p pluginapi.ToolCallParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		switch p.Name {
		case "github.list_issues":
			syntheticPAT := "ghp_" + strings.Repeat("A1b2C3d4E5", 4)
			return pluginapi.ToolCallResult{
				Content:    "Issue #1 token=" + syntheticPAT,
				Structured: map[string]any{"count": 1, "caller_role": p.CallerRole},
			}, nil
		case "github.create_issue":
			return pluginapi.ToolCallResult{
				Content: "Created issue #42",
				Structured: map[string]any{
					"caller_role":           p.CallerRole,
					"bound_approval_digest": p.BoundApprovalDigest,
				},
			}, nil
		case "github.fail_rpc":
			mode, _ := p.Arguments["mode"].(string)
			tok := "ghp_" + strings.Repeat("Z9y8X7w6V5", 4)
			switch mode {
			case "auth":
				return nil, pluginapi.NewRPCError(pluginapi.ErrCodeCapabilityDenied, "NTLM handshake rejected token="+tok)
			case "unavailable":
				return nil, pluginapi.NewRPCError(pluginapi.ErrCodeUnavailable, "OWA upstream HTTP 503")
			case "internal":
				return nil, pluginapi.NewRPCError(pluginapi.ErrCodeInternal, "внутренняя ошибка плагина "+tok)
			default:
				return nil, pluginapi.NewRPCError(pluginapi.ErrCodeInvalidParams, "invalid filter argument")
			}
		default:
			return nil, pluginapi.NewRPCError(pluginapi.ErrCodeInvalidParams, "unknown tool")
		}
	})
	srv.Handle(pluginapi.MethodSourceList, func(_ context.Context, raw json.RawMessage) (any, error) {
		var p pluginapi.SourceListParams
		_ = json.Unmarshal(raw, &p)
		items := []pluginapi.SourceItem{
			{URI: "gh://acme/app/issues/1", Title: "Bug #1", MIMEType: "text/markdown"},
			{URI: "gh://acme/app/issues/2", Title: "Feature #2", MIMEType: "text/markdown"},
		}
		if p.Limit > 0 && p.Limit < len(items) {
			items = items[:p.Limit]
		}
		return pluginapi.SourceListResult{Items: items, NextCursor: "page-2"}, nil
	})
	srv.Handle(pluginapi.MethodSourceFetch, func(_ context.Context, raw json.RawMessage) (any, error) {
		var p pluginapi.SourceFetchParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		return pluginapi.SourceFetchResult{
			Item:    pluginapi.SourceItem{URI: p.URI, Title: "Bug #1", MIMEType: "text/markdown"},
			Content: "# Bug #1\nDetails from GitHub.",
		}, nil
	})
	if err := srv.Serve(context.Background(), os.Stdin, os.Stdout); err != nil {
		os.Exit(3)
	}
	os.Exit(0)
}

func setupToolsAPITestRuntime(t *testing.T) (*Runtime, *http.ServeMux, string) {
	t.Helper()
	manifest := testToolsAPIManifest()
	pluginsDir, binPath := setupTestPluginFixtureWithManifest(t, "tools-gh", "vrn-plugin-tools-gh", manifest)
	t.Setenv("VRN_PLUGINS_DIR", pluginsDir)
	t.Setenv("HOME", t.TempDir())

	discOpts := plugins.DiscoverOptions{PluginsDir: pluginsDir, DisableSystemDir: true, DisableUserDir: true}
	reg, err := plugins.NewRegistry(plugins.RegistryOptions{
		Discover:        discOpts,
		PinStore:        plugins.NewPinStore(filepath.Join(t.TempDir(), "pins.json")),
		ProjectID:       "proj-tools-api",
		DefaultPoolMode: plugins.PoolModePooled,
		IdleTTL:         3 * time.Second,
		ShutdownGrace:   300 * time.Millisecond,
		DisableSandbox:  true,
		ExtraArgsForPlugin: func(plugins.DiscoveredPlugin) []string {
			return []string{"-test.run=^TestToolsAPIHelperProcess$", "--", "--vrn-tools-api-helper"}
		},
	})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	binSHA, err := plugins.ComputeFileSHA256(binPath)
	if err != nil {
		t.Fatalf("ComputeFileSHA256: %v", err)
	}
	schemaSHA, err := pluginapi.CanonicalToolSpecsSHA256(testToolsAPISpecs())
	if err != nil {
		t.Fatalf("CanonicalToolSpecsSHA256: %v", err)
	}
	if err := reg.Trust(manifest.ID, plugins.TrustPin{
		PluginID:         manifest.ID,
		Version:          manifest.Version,
		BinarySHA256:     binSHA,
		ToolSchemaSHA256: schemaSHA,
	}); err != nil {
		t.Fatalf("Trust: %v", err)
	}
	if err := reg.Enable(manifest.ID); err != nil {
		t.Fatalf("Enable: %v", err)
	}
	rt, err := OpenRuntime(RuntimeOptions{
		AuthRoot:  t.TempDir(),
		ProjectID: "proj-tools-api",
		Discover:  &discOpts,
		Registry:  reg,
	})
	if err != nil {
		t.Fatalf("OpenRuntime: %v", err)
	}
	mux := http.NewServeMux()
	rt.MountMux(mux)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = rt.Close(ctx)
		_ = reg.Shutdown(ctx)
	})
	return rt, mux, manifest.ID
}

func doToolsJSONReq(t *testing.T, mux *http.ServeMux, method, target string, body any, principal *deskkit.Principal) *httptest.ResponseRecorder {
	t.Helper()
	var reader *bytes.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		reader = bytes.NewReader(raw)
	} else {
		reader = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, target, reader)
	if principal != nil {
		req = req.WithContext(deskkit.WithPrincipal(req.Context(), *principal))
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func TestToolsAPIEndToEndOperatorAndAgent(t *testing.T) {
	t.Cleanup(func() { goleak.VerifyNone(t) })
	rt, mux, pluginID := setupToolsAPITestRuntime(t)

	// 1. List tools on both operator and agent routes returns pinned schema and 2D IFC labels.
	for _, path := range []string{
		"/api/plugins/" + pluginID + "/tools",
		"/api/agent/plugins/" + pluginID + "/tools",
	} {
		rec := doToolsJSONReq(t, mux, http.MethodGet, path, nil, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s = %d: %s", path, rec.Code, rec.Body.String())
		}
		var resp PluginToolsListResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode tools list: %v", err)
		}
		if len(resp.Tools) != 3 || resp.ToolSchemaSHA256 == "" {
			t.Fatalf("GET %s unexpected tools=%d sha=%q", path, len(resp.Tools), resp.ToolSchemaSHA256)
		}
		if resp.Integrity != plugins.IntegrityUntrustedExternal || resp.PromptSurface != plugins.PromptSurfaceDynamicTailOnly {
			t.Fatalf("GET %s missing 2D IFC labels: %+v", path, resp)
		}
	}

	// 2. Agent read-only tool call succeeds with 2D IFC quarantine and secret redaction.
	rec := doToolsJSONReq(t, mux, http.MethodPost, "/api/agent/plugins/"+pluginID+"/tools/call", map[string]any{
		"name":      "github.list_issues",
		"arguments": map[string]any{"state": "open"},
	}, &deskkit.Principal{Role: deskkit.RoleAgent, ID: "agent:1"})
	if rec.Code != http.StatusOK {
		t.Fatalf("agent read tool = %d: %s", rec.Code, rec.Body.String())
	}
	var readOut plugins.ToolCallOutcome
	if err := json.Unmarshal(rec.Body.Bytes(), &readOut); err != nil {
		t.Fatalf("decode tool outcome: %v", err)
	}
	if readOut.Integrity != plugins.IntegrityUntrustedExternal || readOut.PromptSurface != plugins.PromptSurfaceDynamicTailOnly {
		t.Fatalf("read tool missing 2D IFC labels: %+v", readOut)
	}
	if strings.Contains(readOut.Content, "ghp_") {
		t.Fatalf("secret leaked in tool output: %q", readOut.Content)
	}

	// 3. Agent write tool without bound_approval_digest is denied (403), even if caller_role spoofed as operator.
	rec = doToolsJSONReq(t, mux, http.MethodPost, "/api/agent/plugins/"+pluginID+"/tools/call", map[string]any{
		"name":        "github.create_issue",
		"arguments":   map[string]any{"title": "Spoofed"},
		"caller_role": "operator",
	}, &deskkit.Principal{Role: deskkit.RoleAgent, ID: "agent:1"})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("agent write tool without digest = %d, want 403: %s", rec.Code, rec.Body.String())
	}

	// 4. Agent write tool with forged digest MUST fail closed (403); verified approval succeeds with caller_role=agent.
	assertAgentWriteApprovalEnforcement(t, rt, mux, pluginID)

	// 5. Operator route allows direct write tool for operator, denies agent in context (defense-in-depth).
	rec = doToolsJSONReq(t, mux, http.MethodPost, "/api/plugins/"+pluginID+"/tools/call", map[string]any{
		"name":      "github.create_issue",
		"arguments": map[string]any{"title": "Operator direct"},
	}, &deskkit.Principal{Role: deskkit.RoleOperator, ID: "op:1"})
	if rec.Code != http.StatusOK {
		t.Fatalf("operator write tool = %d: %s", rec.Code, rec.Body.String())
	}
	rec = doToolsJSONReq(t, mux, http.MethodPost, "/api/plugins/"+pluginID+"/tools/call", map[string]any{
		"name": "github.list_issues",
	}, &deskkit.Principal{Role: deskkit.RoleAgent, ID: "agent:1"})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("agent on operator route = %d, want 403", rec.Code)
	}
}

func TestToolsAPISourcesAndErrors(t *testing.T) {
	t.Cleanup(func() { goleak.VerifyNone(t) })
	rt, mux, pluginID := setupToolsAPITestRuntime(t)

	// Sources list & fetch return 2D IFC quarantined payloads.
	rec := doToolsJSONReq(t, mux, http.MethodGet, "/api/agent/plugins/"+pluginID+"/sources?prefix=gh://acme/app&limit=1", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET agent sources = %d: %s", rec.Code, rec.Body.String())
	}
	var listOut plugins.SourceListOutcome
	if err := json.Unmarshal(rec.Body.Bytes(), &listOut); err != nil {
		t.Fatalf("decode sources list: %v", err)
	}
	if len(listOut.Items) != 1 || listOut.Integrity != plugins.IntegrityUntrustedExternal || listOut.PromptSurface != plugins.PromptSurfaceDynamicTailOnly {
		t.Fatalf("unexpected sources list: %+v", listOut)
	}

	rec = doToolsJSONReq(t, mux, http.MethodPost, "/api/agent/plugins/"+pluginID+"/sources/fetch", map[string]any{
		"uri": "gh://acme/app/issues/1",
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST agent sources/fetch = %d: %s", rec.Code, rec.Body.String())
	}
	var fetchOut plugins.SourceFetchOutcome
	if err := json.Unmarshal(rec.Body.Bytes(), &fetchOut); err != nil {
		t.Fatalf("decode source fetch: %v", err)
	}
	if !strings.Contains(fetchOut.Content, "Bug #1") || fetchOut.Integrity != plugins.IntegrityUntrustedExternal || fetchOut.PromptSurface != plugins.PromptSurfaceDynamicTailOnly {
		t.Fatalf("unexpected source fetch: %+v", fetchOut)
	}

	// Validation & error status codes: traversal URI (400), bad limit (400), unknown tool (404), disabled plugin (409).
	if rec := doToolsJSONReq(t, mux, http.MethodPost, "/api/agent/plugins/"+pluginID+"/sources/fetch", map[string]any{"uri": "gh://acme/../secret"}, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("traversal URI = %d, want 400", rec.Code)
	}
	if rec := doToolsJSONReq(t, mux, http.MethodGet, "/api/agent/plugins/"+pluginID+"/sources?limit=abc", nil, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad limit = %d, want 400", rec.Code)
	}
	if rec := doToolsJSONReq(t, mux, http.MethodPost, "/api/agent/plugins/"+pluginID+"/tools/call", map[string]any{"name": "github.missing"}, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown tool = %d, want 404", rec.Code)
	}
	if rec := doToolsJSONReq(t, mux, http.MethodGet, "/api/agent/plugins/no.such.plugin/tools", nil, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown plugin = %d, want 404", rec.Code)
	}
	if err := rt.Registry().Disable(pluginID); err != nil {
		t.Fatalf("Disable: %v", err)
	}
	if rec := doToolsJSONReq(t, mux, http.MethodGet, "/api/agent/plugins/"+pluginID+"/tools", nil, nil); rec.Code != http.StatusConflict {
		t.Fatalf("disabled plugin tools = %d, want 409", rec.Code)
	}
}

func assertAgentWriteApprovalEnforcement(t *testing.T, rt *Runtime, mux *http.ServeMux, pluginID string) {
	t.Helper()
	agentPrincipal := &deskkit.Principal{Role: deskkit.RoleAgent, ID: "agent:1"}
	callPath := "/api/agent/plugins/" + pluginID + "/tools/call"

	forgedRec := doToolsJSONReq(t, mux, http.MethodPost, callPath, map[string]any{
		"name":                  "github.create_issue",
		"arguments":             map[string]any{"title": "Forged"},
		"caller_role":           "operator",
		"bound_approval_digest": strings.Repeat("a", 64),
	}, agentPrincipal)
	if forgedRec.Code != http.StatusForbidden {
		t.Fatalf("agent write tool with forged digest = %d, want 403: %s", forgedRec.Code, forgedRec.Body.String())
	}

	validArgs := map[string]any{"title": "Approved"}
	validArgsSHA, err := plugins.CanonicalToolArgsSHA256(validArgs)
	if err != nil {
		t.Fatalf("CanonicalToolArgsSHA256: %v", err)
	}
	schemaSHA, err := pluginapi.CanonicalToolSpecsSHA256(testToolsAPISpecs())
	if err != nil {
		t.Fatalf("CanonicalToolSpecsSHA256: %v", err)
	}
	validDigest := strings.Repeat("b", 64)
	if err := rt.SetWriteApprovalVerifier(plugins.WriteApprovalVerifierFunc(func(_ context.Context, check plugins.WriteApprovalCheck) error {
		if check.PluginID == pluginID && check.ToolName == "github.create_issue" &&
			check.ToolSchemaSHA256 == schemaSHA && check.CanonicalArgsSHA256 == validArgsSHA &&
			check.BoundApprovalDigest == validDigest && check.CallerRole == plugins.CallerRoleAgent {
			return nil
		}
		return plugins.ErrWriteToolApprovalRequired
	})); err != nil {
		t.Fatalf("SetWriteApprovalVerifier: %v", err)
	}

	tamperedRec := doToolsJSONReq(t, mux, http.MethodPost, callPath, map[string]any{
		"name":                  "github.create_issue",
		"arguments":             map[string]any{"title": "Tampered"},
		"bound_approval_digest": validDigest,
	}, agentPrincipal)
	if tamperedRec.Code != http.StatusForbidden {
		t.Fatalf("agent write tool with tampered args = %d, want 403: %s", tamperedRec.Code, tamperedRec.Body.String())
	}

	okRec := doToolsJSONReq(t, mux, http.MethodPost, callPath, map[string]any{
		"name":                  "github.create_issue",
		"arguments":             validArgs,
		"caller_role":           "operator",
		"bound_approval_digest": validDigest,
	}, agentPrincipal)
	if okRec.Code != http.StatusOK {
		t.Fatalf("agent write tool with verified approval = %d: %s", okRec.Code, okRec.Body.String())
	}
	var writeOut plugins.ToolCallOutcome
	if err := json.Unmarshal(okRec.Body.Bytes(), &writeOut); err != nil {
		t.Fatalf("decode write outcome: %v", err)
	}
	if writeOut.Structured["caller_role"] != plugins.CallerRoleAgent {
		t.Fatalf("agent route allowed caller_role spoof: %+v", writeOut.Structured)
	}
}

func capturePluginSlog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelWarn})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &buf
}

func decodeProblemDetail(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var prob struct {
		Detail string `json:"detail"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &prob); err != nil {
		t.Fatalf("decode problem+json (%d): %v body=%q", rec.Code, err, rec.Body.String())
	}
	return prob.Detail
}

type toolsBridgeErrCase struct {
	name      string
	usePlugin bool
	err       error
	wantCode  int
	wantLevel string
	wantSub   string
}

func assertToolsBridgeErrCase(t *testing.T, tc toolsBridgeErrCase, secretPAT string) {
	t.Helper()
	logBuf := capturePluginSlog(t)
	req := httptest.NewRequest(http.MethodPost, "/api/agent/plugins/vernier.mail/tools/call", nil)
	req.SetPathValue("id", "vernier.mail")
	rec := httptest.NewRecorder()
	if tc.usePlugin {
		writePluginErr(rec, req, tc.err)
	} else {
		writeToolsBridgeErr(rec, req, tc.err)
	}
	if rec.Code != tc.wantCode {
		t.Fatalf("status = %d, want %d (body=%s)", rec.Code, tc.wantCode, rec.Body.String())
	}
	detail := decodeProblemDetail(t, rec)
	if !strings.Contains(detail, tc.wantSub) {
		t.Fatalf("detail = %q, want substring %q", detail, tc.wantSub)
	}
	if strings.Contains(detail, secretPAT) || strings.Contains(rec.Body.String(), secretPAT) {
		t.Fatalf("HTTP response leaked secret: %q", rec.Body.String())
	}
	logged := logBuf.String()
	if !strings.Contains(logged, tc.wantLevel) || !strings.Contains(logged, "vernier.mail") {
		t.Fatalf("expected log with %s and plugin_id, got %q", tc.wantLevel, logged)
	}
	if strings.Contains(logged, secretPAT) {
		t.Fatalf("slog output leaked secret: %q", logged)
	}
}

func TestToolsBridgeErrMappingAndSanitizedLogging(t *testing.T) {
	secretPAT := "ghp_" + strings.Repeat("K4m5N6p7Q8", 4)
	cases := []toolsBridgeErrCase{
		{name: "rpc_invalid_params_400", err: fmt.Errorf("call tool: %w", pluginapi.NewRPCError(pluginapi.ErrCodeInvalidParams, "bad mailbox folder")), wantCode: http.StatusBadRequest, wantLevel: "level=WARN", wantSub: "bad mailbox folder"},
		{name: "rpc_method_not_found_404", err: pluginapi.NewRPCError(pluginapi.ErrCodeMethodNotFound, "tools/call not supported"), wantCode: http.StatusNotFound, wantLevel: "level=WARN", wantSub: "tools/call not supported"},
		{name: "rpc_capability_denied_403_redacts_secret", err: pluginapi.NewRPCError(pluginapi.ErrCodeCapabilityDenied, "OWA NTLM denied token="+secretPAT), wantCode: http.StatusForbidden, wantLevel: "level=WARN", wantSub: "OWA NTLM denied"},
		{name: "rpc_payload_too_large_413", err: pluginapi.NewRPCError(pluginapi.ErrCodePayloadTooLarge, "attachment exceeds limit"), wantCode: http.StatusRequestEntityTooLarge, wantLevel: "level=WARN", wantSub: "attachment exceeds limit"},
		{name: "rpc_not_initialized_503", err: pluginapi.NewRPCError(pluginapi.ErrCodeNotInitialized, "mail client not initialized"), wantCode: http.StatusServiceUnavailable, wantLevel: "level=ERROR", wantSub: "mail client not initialized"},
		{name: "rpc_unavailable_503", err: pluginapi.NewRPCError(pluginapi.ErrCodeUnavailable, "Exchange OWA HTTP 503"), wantCode: http.StatusServiceUnavailable, wantLevel: "level=ERROR", wantSub: "Exchange OWA HTTP 503"},
		{name: "rpc_internal_502_redacts_secret", err: pluginapi.NewRPCError(pluginapi.ErrCodeInternal, "plugin crash with "+secretPAT), wantCode: http.StatusBadGateway, wantLevel: "level=ERROR", wantSub: "plugin crash"},
		{name: "rpc_timeout_504", err: pluginapi.NewRPCError(pluginapi.ErrCodeTimeout, "upstream OWA timeout"), wantCode: http.StatusGatewayTimeout, wantLevel: "level=ERROR", wantSub: "upstream OWA timeout"},
		{name: "context_deadline_exceeded_504", err: fmt.Errorf("worker wait: %w", context.DeadlineExceeded), wantCode: http.StatusGatewayTimeout, wantLevel: "level=ERROR", wantSub: deskkit.GatewayTimeoutAPIErrorMessage},
		{name: "transport_closed_502", err: fmt.Errorf("read frame: %w", plugins.ErrTransportClosed), wantCode: http.StatusBadGateway, wantLevel: "level=ERROR", wantSub: "transport closed"},
		{name: "write_plugin_err_fallback_500_logs_sanitized", usePlugin: true, err: errors.New("unexpected runtime failure secret=" + secretPAT), wantCode: http.StatusInternalServerError, wantLevel: "level=ERROR", wantSub: deskkit.InternalAPIErrorMessage},
		{name: "write_plugin_err_deadline_504", usePlugin: true, err: fmt.Errorf("probe health: %w", context.DeadlineExceeded), wantCode: http.StatusGatewayTimeout, wantLevel: "level=ERROR", wantSub: deskkit.GatewayTimeoutAPIErrorMessage},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) { assertToolsBridgeErrCase(t, tc, secretPAT) })
	}
}

func TestToolsAPIEndToEndRPCErrorsAndLogs(t *testing.T) {
	t.Cleanup(func() { goleak.VerifyNone(t) })
	_, mux, pluginID := setupToolsAPITestRuntime(t)
	logBuf := capturePluginSlog(t)

	for _, tc := range []struct {
		mode     string
		wantCode int
	}{
		{mode: "invalid", wantCode: http.StatusBadRequest},
		{mode: "auth", wantCode: http.StatusForbidden},
		{mode: "unavailable", wantCode: http.StatusServiceUnavailable},
		{mode: "internal", wantCode: http.StatusBadGateway},
	} {
		rec := doToolsJSONReq(t, mux, http.MethodPost, "/api/agent/plugins/"+pluginID+"/tools/call", map[string]any{
			"name":      "github.fail_rpc",
			"arguments": map[string]any{"mode": tc.mode},
		}, &deskkit.Principal{Role: deskkit.RoleAgent, ID: "agent:1"})
		if rec.Code != tc.wantCode {
			t.Fatalf("mode=%s status=%d, want %d: %s", tc.mode, rec.Code, tc.wantCode, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), "ghp_") {
			t.Fatalf("mode=%s leaked ghp_ token in HTTP body: %s", tc.mode, rec.Body.String())
		}
	}
	if strings.Contains(logBuf.String(), "ghp_") || !strings.Contains(logBuf.String(), "rpc_code=") {
		t.Fatalf("unexpected log output (missing rpc_code or leaked token): %q", logBuf.String())
	}
}
