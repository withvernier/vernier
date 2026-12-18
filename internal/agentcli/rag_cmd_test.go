package agentcli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestRAGAgentCLISourcesSearchReadAndHelp(t *testing.T) {
	var mu sync.Mutex
	var recorded []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		recorded = append(recorded, r.Method+" "+r.URL.RequestURI())
		mu.Unlock()
		if r.Header.Get("X-VRN-Actor") != "agent" || r.Header.Get("X-VRN-Desk") != "1" {
			http.Error(w, "missing agent headers", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/rag/sources":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"sources":  []map[string]any{{"source_key": "docs", "title": "Docs", "authority": 1}},
				"embedder": map[string]any{"provider": "ollama", "model": "qwen3-embedding:0.6b", "available": false, "mode": "lexical_only"},
			})
		case "/api/rag/search":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"mode": "lexical_only",
				"hits": []map[string]any{{"uri": "rag://docs/a.md", "title": "A", "score": 0.42}},
			})
		case "/api/rag/read":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"uri":     r.URL.Query().Get("uri"),
				"title":   "A",
				"toc":     []map[string]any{{"level": 1, "heading": "Intro", "section_path": "Intro"}},
				"content": "## Intro\nHello",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	t.Setenv("VRN_PORT", strings.TrimPrefix(srv.URL, "http://127.0.0.1:"))

	var out bytes.Buffer
	if err := RunAgent(t.Context(), "vrn", []string{"agent", "rag", "sources"}, strings.NewReader(""), &out); err != nil {
		t.Fatalf("rag sources: %v", err)
	}
	if !strings.Contains(out.String(), `"source_key":"docs"`) {
		t.Fatalf("unexpected rag sources output: %s", out.String())
	}

	out.Reset()
	if err := RunAgent(t.Context(), "vrn", []string{"agent", "rag", "search", "kafka", "retry", "-source", "docs", "-authority", "1", "-limit", "5"}, strings.NewReader(""), &out); err != nil {
		t.Fatalf("rag search: %v", err)
	}
	if !strings.Contains(out.String(), `"uri":"rag://docs/a.md"`) {
		t.Fatalf("unexpected rag search output: %s", out.String())
	}

	out.Reset()
	if err := RunAgent(t.Context(), "vrn", []string{"agent", "rag", "read", "rag://docs/a.md", "-toc", "-section", "Intro", "-max-bytes", "4000"}, strings.NewReader(""), &out); err != nil {
		t.Fatalf("rag read: %v", err)
	}
	if !strings.Contains(out.String(), `"section_path":"Intro"`) {
		t.Fatalf("unexpected rag read output: %s", out.String())
	}

	out.Reset()
	if err := RunAgent(t.Context(), "vrn", []string{"agent", "rag", "--help"}, strings.NewReader(""), &out); err != nil {
		t.Fatalf("rag --help: %v", err)
	}
	if !strings.Contains(out.String(), "vrn agent rag search") {
		t.Fatalf("unexpected rag help:\n%s", out.String())
	}

	// Reject mutating/unknown subcommands and bad flags.
	if err := RunAgent(t.Context(), "vrn", []string{"agent", "rag", "mount"}, strings.NewReader(""), &out); err == nil {
		t.Fatal("expected error for agent rag mount")
	}
	if err := RunAgent(t.Context(), "vrn", []string{"agent", "rag", "search", "q", "-authority", "9"}, strings.NewReader(""), &out); err == nil {
		t.Fatal("expected error for authority=9")
	}

	mu.Lock()
	defer mu.Unlock()
	if len(recorded) != 3 {
		t.Fatalf("expected 3 HTTP calls, got %v", recorded)
	}
	if recorded[0] != "GET /api/rag/sources" {
		t.Fatalf("call[0] = %q", recorded[0])
	}
	if !strings.Contains(recorded[1], "authority=1") || !strings.Contains(recorded[1], "limit=5") || !strings.Contains(recorded[1], "source=docs") {
		t.Fatalf("call[1] missing params: %q", recorded[1])
	}
	if !strings.Contains(recorded[2], "toc=1") || !strings.Contains(recorded[2], "section=Intro") || !strings.Contains(recorded[2], "max_bytes=4000") {
		t.Fatalf("call[2] missing params: %q", recorded[2])
	}
}
