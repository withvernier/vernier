package desk

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"vernier/internal/viking"
)

func assertMCPFallbackAndInvalidRequests(t *testing.T, h http.Handler) {
	t.Helper()
	t.Run("sdd_search_context falls back to local BM25 when DB is absent", func(t *testing.T) {
		rec := postMCP(t, h, map[string]any{
			"jsonrpc": "2.0",
			"id":      7,
			"method":  "tools/call",
			"params": map[string]any{
				"name":      "sdd_search_context",
				"arguments": map[string]any{"query": "OpenViking Jira"},
			},
		})
		var searchResp struct {
			Result struct {
				IsError           bool           `json:"isError"`
				StructuredContent SearchResponse `json:"structuredContent"`
			} `json:"result"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &searchResp); err != nil {
			t.Fatal(err)
		}
		sr := searchResp.Result.StructuredContent
		if searchResp.Result.IsError || !sr.Available || !sr.Degraded || sr.Mode != viking.ModeBM25Fallback || sr.Status != viking.StatusOK || len(sr.Hits) == 0 {
			t.Fatalf("expected degraded BM25 search via MCP: %+v", sr)
		}
		if sr.Reason == "" || sr.Limitation == "" {
			t.Fatalf("missing degradation diagnostics: %+v", sr)
		}
	})

	t.Run("unknown methods, forbidden tools, malformed JSON, oversized body", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			body     any
			wantCode int
			wantRPC  int
		}{
			{"parse error", "{bad-json", http.StatusBadRequest, 0},
			{"invalid jsonrpc", map[string]any{"jsonrpc": "1.0", "id": 1, "method": "ping"}, http.StatusBadRequest, 0},
			{"unknown method", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "resources/write"}, http.StatusBadRequest, 0},
			{"forbidden approve tool", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": "approve", "arguments": map[string]any{}}}, http.StatusOK, -32602},
			{"forbidden merge tool", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": "merge", "arguments": map[string]any{}}}, http.StatusOK, -32602},
		} {
			t.Run(tc.name, func(t *testing.T) {
				rec := postMCP(t, h, tc.body)
				if rec.Code != tc.wantCode {
					t.Fatalf("HTTP %d, want %d: %s", rec.Code, tc.wantCode, rec.Body.String())
				}
				if tc.wantRPC != 0 {
					var errResp struct {
						Error *struct {
							Code    int    `json:"code"`
							Message string `json:"message"`
						} `json:"error"`
					}
					if err := json.Unmarshal(rec.Body.Bytes(), &errResp); err != nil || errResp.Error == nil || errResp.Error.Code != tc.wantRPC {
						t.Fatalf("got %s, want RPC error %d", rec.Body.String(), tc.wantRPC)
					}
				}
			})
		}

		// Body > 128 KiB rejected with 413 (both with Content-Length and chunked/unknown length).
		oversized := `{"jsonrpc":"2.0","id":1,"method":"ping","params":{"pad":"` + strings.Repeat("a", 130<<10) + `"}}`
		rec := postMCP(t, h, oversized)
		if rec.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("oversized body HTTP %d, want 413", rec.Code)
		}

		chunkedReq := httptest.NewRequest(http.MethodPost, origin+"/mcp", strings.NewReader(oversized))
		chunkedReq.ContentLength = -1
		chunkedReq.Header.Set("Content-Type", "application/json")
		chunkedRec := httptest.NewRecorder()
		h.ServeHTTP(chunkedRec, chunkedReq)
		if chunkedRec.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("chunked oversized body HTTP %d, want 413: %s", chunkedRec.Code, chunkedRec.Body.String())
		}
	})
}
