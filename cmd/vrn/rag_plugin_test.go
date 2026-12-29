package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

type ragPluginMockCapture struct {
	mu      sync.Mutex
	calls   []string
	headers http.Header
	body    map[string]any
	status  int
	resp    any
}

func setupRAGPluginMockServer(t *testing.T) (*httptest.Server, string, *ragPluginMockCapture) {
	t.Helper()
	const token = "test-rag-operator-token-0123456789abcdef0123456789abcdef"
	capState := &ragPluginMockCapture{
		status: http.StatusOK,
		resp: map[string]any{
			"source": map[string]any{
				"source_key":     "plugin-vrn-plugin-confluence",
				"title":          "Confluence KB",
				"trust":          "untrusted",
				"authority":      3,
				"doc_count":      4,
				"chunk_count":    18,
				"embedded_count": 18,
			},
			"indexed_docs":      3,
			"indexed_chunks":    14,
			"embedded_chunks":   14,
			"skipped_unchanged": 1,
			"mode":              "hybrid",
		},
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token || r.Header.Get("X-VRN-Desk") != "1" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"detail":"unauthorized"}`))
			return
		}
		raw, _ := io.ReadAll(r.Body)
		capState.mu.Lock()
		capState.calls = append(capState.calls, r.Method+" "+r.URL.Path)
		capState.headers = r.Header.Clone()
		capState.body = nil
		if len(bytes.TrimSpace(raw)) > 0 {
			_ = json.Unmarshal(raw, &capState.body)
		}
		st := capState.status
		resp := capState.resp
		capState.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(st)
		switch v := resp.(type) {
		case string:
			_, _ = w.Write([]byte(v))
		default:
			_ = json.NewEncoder(w).Encode(v)
		}
	}))
	t.Cleanup(srv.Close)
	t.Setenv("VRN_OPERATOR_TOKEN", token)
	port := strings.TrimPrefix(srv.URL, "http://127.0.0.1:")
	return srv, port, capState
}

func runRAGTestCLI(t *testing.T, args []string) (string, error) {
	t.Helper()
	var out, errOut bytes.Buffer
	err := runWithProgram(t.Context(), "vrn", args, strings.NewReader(""), &out, &errOut)
	return out.String(), err
}

func TestRAGPluginHelpAndRouting(t *testing.T) {
	out, err := runRAGTestCLI(t, []string{"rag", "--help"})
	if err != nil {
		t.Fatalf("vrn rag --help failed: %v", err)
	}
	if !strings.Contains(out, "vrn rag ingest-plugin <plugin-id>") {
		t.Fatalf("rag help missing ingest-plugin usage:\n%s", out)
	}

	subHelp, err := runRAGTestCLI(t, []string{"rag", "ingest-plugin", "--help"})
	if err != nil {
		t.Fatalf("vrn rag ingest-plugin --help failed: %v", err)
	}
	if !strings.Contains(subHelp, "vrn rag ingest-plugin <plugin-id>") {
		t.Fatalf("ingest-plugin --help unexpected output:\n%s", subHelp)
	}

	_, err = runRAGTestCLI(t, []string{"-port", "8791", "rag", "unknown-sub"})
	if err == nil || !strings.Contains(err.Error(), "ingest-plugin") {
		t.Fatalf("unknown subcommand error should list ingest-plugin, got: %v", err)
	}
}

func TestRAGPluginIngestFlagsAndPayload(t *testing.T) {
	_, port, capState := setupRAGPluginMockServer(t)

	// 1. Minimal positional invocation: omits unset optional fields, prints human-readable summary.
	out, err := runRAGTestCLI(t, []string{"-port", port, "rag", "ingest-plugin", "vrn-plugin-confluence"})
	if err != nil {
		t.Fatalf("minimal ingest-plugin failed: %v", err)
	}
	capState.mu.Lock()
	gotCalls := append([]string(nil), capState.calls...)
	gotBody := capState.body
	capState.mu.Unlock()

	if len(gotCalls) != 1 || gotCalls[0] != "POST /api/rag/ingest/plugin" {
		t.Fatalf("calls = %v, want [POST /api/rag/ingest/plugin]", gotCalls)
	}
	if len(gotBody) != 1 || gotBody["plugin_id"] != "vrn-plugin-confluence" {
		t.Fatalf("minimal payload = %#v, want only plugin_id", gotBody)
	}
	for _, want := range []string{
		"vrn-plugin-confluence",
		"plugin-vrn-plugin-confluence",
		"Confluence KB",
		"trust=untrusted",
		"режим=hybrid",
		"3 док.",
		"14 чанк.",
		"14 вект.",
		"без изменений: 1",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("summary output missing %q:\n%s", want, out)
		}
	}

	// 2. Full double-dash and single-dash flags with --json output.
	outJSON, err := runRAGTestCLI(t, []string{
		"-port", port, "rag", "ingest-plugin", "vrn.plugin_github",
		"--prefix", "gh://org/repo/docs",
		"--max-items", "250",
		"--title", "GitHub Docs",
		"--json",
	})
	if err != nil {
		t.Fatalf("full ingest-plugin --json failed: %v", err)
	}
	capState.mu.Lock()
	fullBody := capState.body
	capState.mu.Unlock()

	if fullBody["plugin_id"] != "vrn.plugin_github" ||
		fullBody["prefix"] != "gh://org/repo/docs" ||
		fullBody["max_items"] != float64(250) ||
		fullBody["title"] != "GitHub Docs" {
		t.Fatalf("unexpected full payload: %#v", fullBody)
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(outJSON), &parsed); err != nil {
		t.Fatalf("invalid --json output: %v\nraw:\n%s", err, outJSON)
	}
	if parsed["indexed_docs"] != float64(3) || parsed["mode"] != "hybrid" {
		t.Fatalf("unexpected parsed JSON output: %#v", parsed)
	}

	// 3. Single-dash flag aliases (-prefix, -max-items, -title, -json) also work via normalizeRAGFlags.
	_, err = runRAGTestCLI(t, []string{
		"-port", port, "rag", "ingest-plugin", "vrn-plugin-mail",
		"-prefix=mail://inbox", "-max-items=40", "-title=Inbox", "-json",
	})
	if err != nil {
		t.Fatalf("single-dash flags failed: %v", err)
	}
	capState.mu.Lock()
	aliasBody := capState.body
	capState.mu.Unlock()
	if aliasBody["plugin_id"] != "vrn-plugin-mail" || aliasBody["prefix"] != "mail://inbox" || aliasBody["max_items"] != float64(40) || aliasBody["title"] != "Inbox" {
		t.Fatalf("unexpected single-dash payload: %#v", aliasBody)
	}
}

func TestRAGPluginValidationAndServerErrors(t *testing.T) {
	_, port, capState := setupRAGPluginMockServer(t)

	badCases := []struct {
		name string
		args []string
		want string
	}{
		{
			name: "missing plugin id",
			args: []string{"-port", port, "rag", "ingest-plugin"},
			want: "использование: vrn rag ingest-plugin",
		},
		{
			name: "extra positional arg",
			args: []string{"-port", port, "rag", "ingest-plugin", "vrn-plugin-mail", "extra"},
			want: "использование: vrn rag ingest-plugin",
		},
		{
			name: "unknown flag",
			args: []string{"-port", port, "rag", "ingest-plugin", "vrn-plugin-mail", "--bogus"},
			want: "использование: vrn rag ingest-plugin",
		},
		{
			name: "path traversal plugin id",
			args: []string{"-port", port, "rag", "ingest-plugin", "bad..id"},
			want: "некорректный идентификатор плагина",
		},
		{
			name: "uppercase plugin id",
			args: []string{"-port", port, "rag", "ingest-plugin", "BadPlugin"},
			want: "некорректный идентификатор плагина",
		},
		{
			name: "slash in plugin id",
			args: []string{"-port", port, "rag", "ingest-plugin", "a/b"},
			want: "некорректный идентификатор плагина",
		},
		{
			name: "zero max-items",
			args: []string{"-port", port, "rag", "ingest-plugin", "vrn-plugin-mail", "--max-items", "0"},
			want: "--max-items должен быть положительным числом",
		},
		{
			name: "zero max-items inline",
			args: []string{"-port", port, "rag", "ingest-plugin", "vrn-plugin-mail", "--max-items=0"},
			want: "--max-items должен быть положительным числом",
		},
		{
			name: "negative max-items",
			args: []string{"-port", port, "rag", "ingest-plugin", "vrn-plugin-mail", "--max-items=-5"},
			want: "--max-items должен быть положительным числом",
		},
		{
			name: "oversized title",
			args: []string{"-port", port, "rag", "ingest-plugin", "vrn-plugin-mail", "--title", strings.Repeat("a", 513)},
			want: "некорректный --title",
		},
	}

	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := runRAGTestCLI(t, tc.args)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("args=%v: err=%v, want substring %q", tc.args, err, tc.want)
			}
		})
	}

	// Ensure none of the invalid requests hit the HTTP server.
	capState.mu.Lock()
	calls := len(capState.calls)
	capState.status = http.StatusUnprocessableEntity
	capState.resp = `{"detail":"plugin does not support source.provide"}`
	capState.mu.Unlock()
	if calls != 0 {
		t.Fatalf("invalid CLI invocations must not call server, got %d calls", calls)
	}

	// Server non-2xx error is surfaced cleanly.
	_, err := runRAGTestCLI(t, []string{"-port", port, "rag", "ingest-plugin", "vrn-plugin-jira"})
	if err == nil || !strings.Contains(err.Error(), "HTTP 422") || !strings.Contains(err.Error(), "source.provide") {
		t.Fatalf("expected HTTP 422 error from desk, got: %v", err)
	}

	// Embedding warning line in human summary when embedding_error is returned.
	capState.mu.Lock()
	capState.status = http.StatusOK
	capState.resp = map[string]any{
		"indexed_docs":    2,
		"indexed_chunks":  5,
		"mode":            "lexical_only",
		"embedding_error": "embedder offline",
	}
	capState.mu.Unlock()

	out, err := runRAGTestCLI(t, []string{"-port", port, "rag", "ingest-plugin", "vrn-plugin-jira"})
	if err != nil {
		t.Fatalf("unexpected error on warning response: %v", err)
	}
	if !strings.Contains(out, "Предупреждение векторизации: embedder offline") {
		t.Fatalf("missing embedding warning in summary:\n%s", out)
	}
}
