package agentcli

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"vernier/internal/agentcli/deskclient"
	"vernier/internal/agentcli/deskcmd"
	"vernier/internal/plugins"
)

type recordedPluginReq struct {
	method string
	uri    string
	actor  string
	body   map[string]any
}

func startPluginBridgeTestServer(t *testing.T, withAgentList bool) (*httptest.Server, *[]recordedPluginReq) {
	t.Helper()
	var reqs []recordedPluginReq
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			http.Error(w, "unexpected bearer token", http.StatusForbidden)
			return
		}
		var bodyMap map[string]any
		if r.Body != nil {
			raw, _ := io.ReadAll(r.Body)
			if len(bytes.TrimSpace(raw)) > 0 {
				_ = json.Unmarshal(raw, &bodyMap)
			}
		}
		reqs = append(reqs, recordedPluginReq{
			method: r.Method,
			uri:    r.URL.RequestURI(),
			actor:  r.Header.Get("X-VRN-Actor"),
			body:   bodyMap,
		})
		w.Header().Set("Content-Type", "application/json")
		switch {
		case withAgentList && r.Method == http.MethodGet && r.URL.Path == "/api/agent/plugins":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"plugins": []map[string]any{
					{"id": "confluence", "version": "1.0.0", "enabled": true, "capabilities": []string{"tools", "sources"}},
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/agent/plugins/confluence/tools":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"plugin_id":          "confluence",
				"tool_schema_sha256": "abc123",
				"tools":              []map[string]any{{"name": "confluence.search", "read_only": true}},
				"integrity":          "untrusted_external",
				"prompt_surface":     "dynamic_tail_only",
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/agent/plugins/confluence/tools/call":
			if bodyMap["name"] == "confluence.write" && bodyMap["bound_approval_digest"] == nil {
				w.WriteHeader(http.StatusForbidden)
				_ = json.NewEncoder(w).Encode(map[string]any{"detail": "write tool approval required"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"plugin_id":      "confluence",
				"tool_name":      bodyMap["name"],
				"read_only":      bodyMap["name"] != "confluence.write",
				"content":        "wiki result",
				"integrity":      "untrusted_external",
				"prompt_surface": "dynamic_tail_only",
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/agent/plugins/confluence/sources":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"plugin_id":      "confluence",
				"items":          []map[string]any{{"uri": "wiki://ENG/1", "title": "Architecture"}},
				"next_cursor":    "cur-2",
				"integrity":      "untrusted_external",
				"prompt_surface": "dynamic_tail_only",
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/agent/plugins/confluence/sources/fetch":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"plugin_id":      "confluence",
				"item":           map[string]any{"uri": bodyMap["uri"], "title": "Architecture"},
				"content":        "# Page body",
				"integrity":      "untrusted_external",
				"prompt_surface": "dynamic_tail_only",
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/agent/plugins/disabled-plug/tools":
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(map[string]any{"detail": "plugin is disabled"})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &reqs
}

func TestAgentPluginCLICommands(t *testing.T) {
	srv, reqs := startPluginBridgeTestServer(t, true)
	port := strings.TrimPrefix(srv.URL, "http://127.0.0.1:")

	argsFile := filepath.Join(t.TempDir(), "args.json")
	if err := os.WriteFile(argsFile, []byte(`{"space":"ENG","limit":5}`), 0o600); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name       string
		args       []string
		stdin      string
		wantMethod string
		wantURI    string
		wantOut    string
		checkBody  func(t *testing.T, body map[string]any)
	}{
		{
			name:       "list via endpoint",
			args:       []string{"agent", "-port", port, "plugin", "list"},
			wantMethod: http.MethodGet,
			wantURI:    "/api/agent/plugins",
			wantOut:    `"id":"confluence"`,
		},
		{
			name:       "tools",
			args:       []string{"agent", "-port", port, "plugin", "tools", "confluence"},
			wantMethod: http.MethodGet,
			wantURI:    "/api/agent/plugins/confluence/tools",
			wantOut:    `"confluence.search"`,
		},
		{
			name:       "call with inline args",
			args:       []string{"agent", "-port", port, "plugin", "call", "confluence", "confluence.search", "--args", `{"query":"adr-0064"}`},
			wantMethod: http.MethodPost,
			wantURI:    "/api/agent/plugins/confluence/tools/call",
			wantOut:    `"wiki result"`,
			checkBody: func(t *testing.T, body map[string]any) {
				if body["name"] != "confluence.search" {
					t.Fatalf("body.name=%v", body["name"])
				}
				m, ok := body["arguments"].(map[string]any)
				if !ok || m["query"] != "adr-0064" {
					t.Fatalf("body.arguments=%#v", body["arguments"])
				}
			},
		},
		{
			name:       "call with stdin args",
			args:       []string{"agent", "-port", port, "plugin", "call", "confluence", "confluence.search", "-args", "-"},
			stdin:      `{"query":"from-stdin"}`,
			wantMethod: http.MethodPost,
			wantURI:    "/api/agent/plugins/confluence/tools/call",
			wantOut:    `"wiki result"`,
			checkBody: func(t *testing.T, body map[string]any) {
				m, ok := body["arguments"].(map[string]any)
				if !ok || m["query"] != "from-stdin" {
					t.Fatalf("body.arguments=%#v", body["arguments"])
				}
			},
		},
		{
			name:       "call with args-file and approval-digest",
			args:       []string{"agent", "-port", port, "plugin", "call", "confluence", "confluence.write", "--args-file", argsFile, "--approval-digest", "sha256-digest"},
			wantMethod: http.MethodPost,
			wantURI:    "/api/agent/plugins/confluence/tools/call",
			wantOut:    `"confluence.write"`,
			checkBody: func(t *testing.T, body map[string]any) {
				if body["bound_approval_digest"] != "sha256-digest" {
					t.Fatalf("body.bound_approval_digest=%v", body["bound_approval_digest"])
				}
				m, ok := body["arguments"].(map[string]any)
				if !ok || m["space"] != "ENG" {
					t.Fatalf("body.arguments=%#v", body["arguments"])
				}
			},
		},
		{
			name:       "sources with query flags",
			args:       []string{"agent", "-port", port, "plugin", "sources", "confluence", "-prefix", "wiki://ENG/", "-cursor", "c1", "-limit", "10"},
			wantMethod: http.MethodGet,
			wantURI:    "/api/agent/plugins/confluence/sources?cursor=c1&limit=10&prefix=wiki%3A%2F%2FENG%2F",
			wantOut:    `"next_cursor":"cur-2"`,
		},
		{
			name:       "fetch with max-bytes",
			args:       []string{"agent", "--port=" + port, "--pretty", "plugin", "fetch", "confluence", "wiki://ENG/1", "--max-bytes", "4096"},
			wantMethod: http.MethodPost,
			wantURI:    "/api/agent/plugins/confluence/sources/fetch",
			wantOut:    `"# Page body"`,
			checkBody: func(t *testing.T, body map[string]any) {
				if body["uri"] != "wiki://ENG/1" || body["max_bytes"] != float64(4096) {
					t.Fatalf("unexpected fetch body: %#v", body)
				}
			},
		},
	}

	for i, tc := range cases {
		var out bytes.Buffer
		if err := RunAgent(t.Context(), "vrn", tc.args, strings.NewReader(tc.stdin), &out); err != nil {
			t.Fatalf("%s failed: %v", tc.name, err)
		}
		if !strings.Contains(out.String(), tc.wantOut) {
			t.Fatalf("%s: expected %q in output:\n%s", tc.name, tc.wantOut, out.String())
		}
		got := (*reqs)[i]
		if got.method != tc.wantMethod || got.uri != tc.wantURI || got.actor != "agent" {
			t.Fatalf("%s: got %s %s actor=%q, want %s %s actor=agent", tc.name, got.method, got.uri, got.actor, tc.wantMethod, tc.wantURI)
		}
		if tc.checkBody != nil {
			tc.checkBody(t, got.body)
		}
	}
}

func TestAgentPluginListFallbackAndSanitization(t *testing.T) {
	srv, reqs := startPluginBridgeTestServer(t, false)
	port := strings.TrimPrefix(srv.URL, "http://127.0.0.1:")

	plugRoot := t.TempDir()
	plugDir := filepath.Join(plugRoot, "wiki")
	if err := os.MkdirAll(plugDir, 0o700); err != nil {
		t.Fatal(err)
	}
	binPath := filepath.Join(plugDir, "vrn-plugin-wiki")
	if err := os.WriteFile(binPath, []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	manifest := `{"manifest_version":1,"id":"wiki","name":"Wiki Plugin","version":"0.2.0","min_protocol":1,"capabilities":["tools.provide","source.provide"]}`
	if err := os.WriteFile(filepath.Join(plugDir, "manifest.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	repoRoot := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repoRoot, ".vernier"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoRoot, ".vernier", "plugins.yaml"), []byte("version: 1\nplugins:\n  - id: declared-only\n    version: \"1.0.0\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	origDiscover := deskcmd.PluginDiscoverOptionsFunc
	t.Cleanup(func() { deskcmd.PluginDiscoverOptionsFunc = origDiscover })
	deskcmd.PluginDiscoverOptionsFunc = func() plugins.DiscoverOptions {
		return plugins.DiscoverOptions{
			PluginsDir:       plugRoot,
			RepoRoot:         repoRoot,
			ExecutablePath:   filepath.Join(plugRoot, "nonexistent-exe"),
			DisableSystemDir: true,
			DisableUserDir:   true,
		}
	}

	var out bytes.Buffer
	if err := RunAgent(t.Context(), "vrn", []string{"agent", "-port", port, "plugin", "list"}, strings.NewReader(""), &out); err != nil {
		t.Fatalf("plugin list fallback failed: %v", err)
	}
	raw := out.String()
	if !strings.Contains(raw, `"id":"wiki"`) || !strings.Contains(raw, `"source":"local_discovery"`) {
		t.Fatalf("unexpected fallback output:\n%s", raw)
	}
	if strings.Contains(raw, "declared-only") {
		t.Fatalf("repo_declared plugin must be hidden without --all:\n%s", raw)
	}
	if strings.Contains(raw, "binary_path") || strings.Contains(raw, "manifest_path") || strings.Contains(raw, plugRoot) {
		t.Fatalf("fallback output leaked internal filesystem paths:\n%s", raw)
	}
	if len(*reqs) != 1 || (*reqs)[0].uri != "/api/agent/plugins" {
		t.Fatalf("expected single request to /api/agent/plugins (never /api/plugins), got %+v", *reqs)
	}

	out.Reset()
	if err := RunAgent(t.Context(), "vrn", []string{"agent", "-port", port, "plugin", "list", "--all"}, strings.NewReader(""), &out); err != nil {
		t.Fatalf("plugin list --all failed: %v", err)
	}
	if !strings.Contains(out.String(), `"id":"declared-only"`) {
		t.Fatalf("expected declared-only with --all:\n%s", out.String())
	}

	// Remote client MUST NOT fall back to local host discovery on 404.
	remoteClient := deskclient.Client{Origin: srv.URL, BaseURL: srv.URL, Actor: "agent", Remote: true, HTTP: srv.Client()}
	if _, err := deskcmd.RunPluginList(remoteClient, t.Context(), false); err == nil || !strings.Contains(err.Error(), "HTTP 404") {
		t.Fatalf("remote plugin list on 404 must fail closed, got err=%v", err)
	}
}

func TestAgentPluginCLIValidationErrorsAndHelp(t *testing.T) {
	srv, _ := startPluginBridgeTestServer(t, true)
	port := strings.TrimPrefix(srv.URL, "http://127.0.0.1:")

	var helpOut bytes.Buffer
	if err := RunAgent(t.Context(), "vrn", []string{"agent", "plugin", "--help"}, strings.NewReader(""), &helpOut); err != nil {
		t.Fatalf("vrn agent plugin --help failed: %v", err)
	}
	if !strings.Contains(helpOut.String(), "Использование:") || !strings.Contains(helpOut.String(), "plugin") {
		t.Fatalf("unexpected plugin help:\n%s", helpOut.String())
	}

	// Server 403 and 409 reasons are propagated cleanly.
	var errOut bytes.Buffer
	err := RunAgent(t.Context(), "vrn", []string{"agent", "-port", port, "plugin", "call", "confluence", "confluence.write"}, strings.NewReader(""), &errOut)
	if err == nil || !strings.Contains(err.Error(), "HTTP 403") || !strings.Contains(err.Error(), "write tool approval required") {
		t.Fatalf("expected HTTP 403 with reason, got err=%v", err)
	}
	err = RunAgent(t.Context(), "vrn", []string{"agent", "-port", port, "plugin", "tools", "disabled-plug"}, strings.NewReader(""), &errOut)
	if err == nil || !strings.Contains(err.Error(), "HTTP 409") || !strings.Contains(err.Error(), "plugin is disabled") {
		t.Fatalf("expected HTTP 409 with reason, got err=%v", err)
	}

	invalid := [][]string{
		{"agent", "plugin"},
		{"agent", "plugin", "enable", "confluence"},
		{"agent", "plugin", "disable", "confluence"},
		{"agent", "plugin", "secret", "confluence"},
		{"agent", "plugin", "config", "confluence"},
		{"agent", "plugin", "trust", "confluence"},
		{"agent", "-port", port, "plugin", "tools", "../escape"},
		{"agent", "-port", port, "plugin", "tools", "a/b"},
		{"agent", "-port", port, "plugin", "call", "confluence", "confluence.search", "--args", `["not-object"]`},
		{"agent", "-port", port, "plugin", "call", "confluence", "confluence.search", "--args", `{"a":1}{"b":2}`},
		{"agent", "-port", port, "plugin", "call", "confluence", "confluence.search", "--args", `{}`, "--args-file", "x.json"},
		{"agent", "-port", port, "plugin", "sources", "confluence", "--limit", "-1"},
		{"agent", "-port", port, "plugin", "fetch", "confluence", "wiki://ENG/1", "--max-bytes", "-5"},
	}
	for _, args := range invalid {
		var out bytes.Buffer
		if err := RunAgent(t.Context(), "vrn", args, strings.NewReader(""), &out); err == nil {
			t.Fatalf("expected error for %v, got nil", args)
		}
	}
}
