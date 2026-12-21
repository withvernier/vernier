package intake_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"vernier/internal/gitcheck"
	"vernier/internal/rag"
)

func TestMCPProtocolAndReadOnlyTools(t *testing.T) {
	repo, _ := seedOpenSpecCatalogRepo(t)
	head := writeAndCommit(t, repo.Path, map[string]string{
		"docs/adr/ADR-9999-proposed-fixture.md": "---\nstatus: proposed\naffects_c4: [desk]\ncapabilities: [context-sources]\n---\n# ADR-9999: Proposed Fixture\n\nSynthetic proposed ADR for status filter coverage.\n",
	}, "test: add synthetic proposed ADR fixture")

	app := &App{
		project: repo.Key,
		repos:   map[string]gitcheck.Repository{repo.Key: repo},
	}
	h := app.Handler(testHost)

	assertMCPInitializeAndPing(t, h)

	assertMCPToolListSchemas(t, h)

	t.Run("sdd_get_spec, sdd_get_adr, sdd_list_adrs, sdd_get_context_pack", func(t *testing.T) {
		// sdd_get_spec by name and capability alias
		assertMCPSpecLookup(t, h, head)

		// sdd_get_adr
		assertMCPADRLookupAndListing(t, h, head)

		// sdd_get_context_pack filtered by capability
		assertMCPCapabilityContextPack(t, h, head)
	})

	assertMCPFallbackAndInvalidRequests(t, h)

	// Concurrent sdd_search_context + POST /api/search under -race.
	t.Run("concurrent MCP search and HTTP search are race-free", func(t *testing.T) {
		var wg sync.WaitGroup
		for range 6 {
			wg.Add(2)
			go func() {
				defer wg.Done()
				rec := postMCP(t, h, map[string]any{
					"jsonrpc": "2.0",
					"id":      99,
					"method":  "tools/call",
					"params": map[string]any{
						"name":      "sdd_search_context",
						"arguments": map[string]any{"query": "OpenSpec"},
					},
				})
				if rec.Code != http.StatusOK {
					t.Errorf("concurrent MCP search HTTP %d", rec.Code)
				}
			}()
			go func() {
				defer wg.Done()
				code, _ := postSearchAPI(t, h, "/api/search", `{"query":"OpenSpec"}`)
				if code != http.StatusOK {
					t.Errorf("concurrent /api/search HTTP %d", code)
				}
			}()
		}
		wg.Wait()
	})

	// Confirm Git remained completely untouched.
	afterHead, err := repo.Head(t.Context(), "main")
	if err != nil || afterHead != head {
		t.Fatalf("target branch changed: %s != %s (err=%v)", afterHead, head, err)
	}
}

func assertMCPSpecLookup(t *testing.T, h http.Handler, head string) {
	t.Helper()
	for _, args := range []map[string]any{
		{"name": "context-sources"},
		{"capability": "context-sources"},
	} {
		rec := postMCP(t, h, map[string]any{
			"jsonrpc": "2.0",
			"id":      3,
			"method":  "tools/call",
			"params": map[string]any{
				"name":      "sdd_get_spec",
				"arguments": args,
			},
		})
		var specResp struct {
			Result struct {
				IsError           bool `json:"isError"`
				StructuredContent struct {
					Name   string `json:"name"`
					Path   string `json:"path"`
					Branch string `json:"branch"`
					SHA    string `json:"sha"`
					Body   string `json:"body"`
				} `json:"structuredContent"`
			} `json:"result"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &specResp); err != nil {
			t.Fatal(err)
		}
		sc := specResp.Result.StructuredContent
		if specResp.Result.IsError || sc.Name != "context-sources" || sc.SHA != head || sc.Branch != "main" || !strings.Contains(sc.Body, "OpenViking") {
			t.Fatalf("unexpected sdd_get_spec(%v) result: %+v", args, specResp)
		}
	}

	// Path traversal slug rejected as tool error with invalid_argument code.
	badSpec := postMCP(t, h, map[string]any{
		"jsonrpc": "2.0",
		"id":      31,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "sdd_get_spec",
			"arguments": map[string]any{"name": "../secret"},
		},
	})
	if !strings.Contains(badSpec.Body.String(), `"isError":true`) || !strings.Contains(badSpec.Body.String(), `"invalid_argument"`) {
		t.Fatalf("expected isError/invalid_argument for traversal spec slug: %s", badSpec.Body.String())
	}
}

func assertMCPADRLookupAndListing(t *testing.T, h http.Handler, head string) {
	t.Helper()
	adrRec := postMCP(t, h, map[string]any{
		"jsonrpc": "2.0",
		"id":      4,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "sdd_get_adr",
			"arguments": map[string]any{"id": "ADR-0004"},
		},
	})
	var adrResp struct {
		Result struct {
			IsError           bool `json:"isError"`
			StructuredContent struct {
				ID     string   `json:"id"`
				Status string   `json:"status"`
				SHA    string   `json:"sha"`
				Body   string   `json:"body"`
				Caps   []string `json:"capabilities"`
			} `json:"structuredContent"`
		} `json:"result"`
	}
	if err := json.Unmarshal(adrRec.Body.Bytes(), &adrResp); err != nil {
		t.Fatal(err)
	}
	if adrResp.Result.IsError || adrResp.Result.StructuredContent.ID != "ADR-0004" || adrResp.Result.StructuredContent.SHA != head || adrResp.Result.StructuredContent.Body == "" {
		t.Fatalf("unexpected sdd_get_adr result: %+v", adrResp)
	}

	// Missing ADR returns tool error with not_found code.
	missingADR := postMCP(t, h, map[string]any{
		"jsonrpc": "2.0",
		"id":      41,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "sdd_get_adr",
			"arguments": map[string]any{"id": "ADR-9998"},
		},
	})
	if !strings.Contains(missingADR.Body.String(), `"isError":true`) || !strings.Contains(missingADR.Body.String(), `"not_found"`) {
		t.Fatalf("expected not_found tool error for ADR-9998: %s", missingADR.Body.String())
	}

	// sdd_list_adrs (all and filtered by status)
	listRec := postMCP(t, h, map[string]any{
		"jsonrpc": "2.0",
		"id":      5,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "sdd_list_adrs",
			"arguments": map[string]any{},
		},
	})
	var listResp struct {
		Result struct {
			IsError           bool `json:"isError"`
			StructuredContent struct {
				SHA  string `json:"sha"`
				ADRs []struct {
					ID           string   `json:"id"`
					Status       string   `json:"status"`
					Affects      []string `json:"affects_c4"`
					Capabilities []string `json:"capabilities"`
				} `json:"adrs"`
			} `json:"structuredContent"`
		} `json:"result"`
	}
	if err := json.Unmarshal(listRec.Body.Bytes(), &listResp); err != nil {
		t.Fatal(err)
	}
	if listResp.Result.IsError || listResp.Result.StructuredContent.SHA != head || len(listResp.Result.StructuredContent.ADRs) < 5 {
		t.Fatalf("unexpected sdd_list_adrs result: %+v", listResp)
	}

	filteredRec := postMCP(t, h, map[string]any{
		"jsonrpc": "2.0",
		"id":      51,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "sdd_list_adrs",
			"arguments": map[string]any{"status": "proposed"},
		},
	})
	var filteredResp struct {
		Result struct {
			IsError           bool `json:"isError"`
			StructuredContent struct {
				ADRs []struct {
					Status string `json:"status"`
				} `json:"adrs"`
			} `json:"structuredContent"`
		} `json:"result"`
	}
	if err := json.Unmarshal(filteredRec.Body.Bytes(), &filteredResp); err != nil {
		t.Fatal(err)
	}
	if filteredResp.Result.IsError || len(filteredResp.Result.StructuredContent.ADRs) == 0 {
		t.Fatalf("expected proposed ADRs: %s", filteredRec.Body.String())
	}
	for _, a := range filteredResp.Result.StructuredContent.ADRs {
		if !strings.EqualFold(a.Status, "proposed") {
			t.Fatalf("unexpected non-proposed ADR in filtered list: %+v", a)
		}
	}
}

func assertMCPCapabilityContextPack(t *testing.T, h http.Handler, head string) {
	t.Helper()
	packRec := postMCP(t, h, map[string]any{
		"jsonrpc": "2.0",
		"id":      6,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "sdd_get_context_pack",
			"arguments": map[string]any{"capability": "context-sources"},
		},
	})
	var packResp struct {
		Result struct {
			IsError           bool `json:"isError"`
			StructuredContent struct {
				SHA          string `json:"sha"`
				Architecture struct {
					Components []struct {
						ID string `json:"id"`
					} `json:"components"`
				} `json:"architecture"`
				Specs []mcpSpecSummary `json:"specs"`
				ADRs  []struct {
					ID string `json:"id"`
				} `json:"adrs"`
			} `json:"structuredContent"`
		} `json:"result"`
	}
	if err := json.Unmarshal(packRec.Body.Bytes(), &packResp); err != nil {
		t.Fatal(err)
	}
	pc := packResp.Result.StructuredContent
	if packResp.Result.IsError || pc.SHA != head || len(pc.Specs) != 1 || pc.Specs[0].Name != "context-sources" || len(pc.Architecture.Components) == 0 {
		t.Fatalf("unexpected sdd_get_context_pack result: %+v", packResp)
	}
}

func TestMCPOfficialSDKStreamableClientIntegration(t *testing.T) {
	repo, head := seedOpenSpecCatalogRepo(t)

	app := &App{
		project: repo.Key,
		repos:   map[string]gitcheck.Repository{repo.Key: repo},
	}

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		app.Handler(srv.Listener.Addr().String()).ServeHTTP(w, r)
	}))
	defer srv.Close()

	mcpClient := mcp.NewClient(&mcp.Implementation{
		Name:    "sdk-integration-test",
		Version: "1.0.0",
	}, nil)
	transport := &mcp.StreamableClientTransport{
		Endpoint:             srv.URL + "/mcp",
		HTTPClient:           srv.Client(),
		DisableStandaloneSSE: true,
	}
	session, err := mcpClient.Connect(t.Context(), transport, nil)
	if err != nil {
		t.Fatalf("official MCP client connect failed: %v", err)
	}
	defer session.Close()

	if initRes := session.InitializeResult(); initRes == nil || initRes.ServerInfo == nil || initRes.ServerInfo.Name != "vrn-desk" {
		t.Fatalf("unexpected initialize result: %+v", initRes)
	}

	listRes, err := session.ListTools(t.Context(), &mcp.ListToolsParams{})
	if err != nil {
		t.Fatalf("ListTools failed: %v", err)
	}
	names := make([]string, 0, len(listRes.Tools))
	for _, tool := range listRes.Tools {
		names = append(names, tool.Name)
	}
	slices.Sort(names)
	want := []string{
		"sdd_get_adr",
		"sdd_get_context_pack",
		"sdd_get_spec",
		"sdd_list_adrs",
		"sdd_propose_note",
		"sdd_search_context",
	}
	if !slices.Equal(names, want) {
		t.Fatalf("SDK ListTools = %v, want %v", names, want)
	}

	// 1. sdd_get_spec
	assertMCPStreamableTools(t, session, head)
}

func assertMCPStreamableTools(t *testing.T, session *mcp.ClientSession, head string) {
	t.Helper()
	specRes, err := session.CallTool(t.Context(), &mcp.CallToolParams{
		Name:      "sdd_get_spec",
		Arguments: map[string]any{"capability": "context-sources"},
	})
	if err != nil || specRes.IsError {
		t.Fatalf("sdd_get_spec failed: res=%+v err=%v", specRes, err)
	}
	rawSpec, _ := json.Marshal(specRes.StructuredContent)
	if !strings.Contains(string(rawSpec), head) || !strings.Contains(string(rawSpec), "OpenViking") {
		t.Fatalf("unexpected sdd_get_spec structuredContent: %s", rawSpec)
	}

	// 2. sdd_get_adr
	adrRes, err := session.CallTool(t.Context(), &mcp.CallToolParams{
		Name:      "sdd_get_adr",
		Arguments: map[string]any{"id": "ADR-0004"},
	})
	if err != nil || adrRes.IsError {
		t.Fatalf("sdd_get_adr failed: res=%+v err=%v", adrRes, err)
	}

	// 3. sdd_list_adrs
	adrsRes, err := session.CallTool(t.Context(), &mcp.CallToolParams{
		Name:      "sdd_list_adrs",
		Arguments: map[string]any{"status": "proposed"},
	})
	if err != nil || adrsRes.IsError {
		t.Fatalf("sdd_list_adrs failed: res=%+v err=%v", adrsRes, err)
	}

	// 4. sdd_get_context_pack
	packRes, err := session.CallTool(t.Context(), &mcp.CallToolParams{
		Name:      "sdd_get_context_pack",
		Arguments: map[string]any{"capability": "spec-governance"},
	})
	if err != nil || packRes.IsError {
		t.Fatalf("sdd_get_context_pack failed: res=%+v err=%v", packRes, err)
	}

	// 5. sdd_search_context
	searchRes, err := session.CallTool(t.Context(), &mcp.CallToolParams{
		Name:      "sdd_search_context",
		Arguments: map[string]any{"query": "OpenViking"},
	})
	if err != nil || searchRes.IsError {
		t.Fatalf("sdd_search_context failed: res=%+v err=%v", searchRes, err)
	}
	rawSearch, _ := json.Marshal(searchRes.StructuredContent)
	if !strings.Contains(string(rawSearch), `"degraded":true`) || !strings.Contains(string(rawSearch), rag.ModeBM25Fallback) {
		t.Fatalf("expected degraded BM25 search via SDK client: %s", rawSearch)
	}

	// 6. sdd_propose_note ignores client provenance/endorsed (no provenance_denied); with nil DB it fails cleanly with storage_unavailable.
	proposeRes, err := session.CallTool(t.Context(), &mcp.CallToolParams{
		Name: "sdd_propose_note",
		Arguments: map[string]any{
			"title":      "Untrusted External Note",
			"body":       "Should always enter quarantine as pending",
			"provenance": "untrusted_external",
			"endorsed":   false,
		},
	})
	if err != nil || !proposeRes.IsError {
		t.Fatalf("expected storage_unavailable tool error on DB-less app: res=%+v err=%v", proposeRes, err)
	}
	rawPropose, _ := json.Marshal(proposeRes.Content)
	if !strings.Contains(string(rawPropose), "storage_unavailable") {
		t.Fatalf("expected storage_unavailable (not provenance_denied) in tool error content: %s", rawPropose)
	}
}

func assertMCPInitializeAndPing(t *testing.T, h http.Handler) {
	t.Helper()
	t.Run("initialize, notification, ping, GET/DELETE", func(t *testing.T) {
		rec := postMCP(t, h, map[string]any{
			"jsonrpc": "2.0",
			"id":      1,
			"method":  "initialize",
			"params": map[string]any{
				"protocolVersion": "2025-03-26",
				"clientInfo":      map[string]any{"name": "codex", "version": "1.0"},
			},
		})
		if rec.Code != http.StatusOK || rec.Header().Get("MCP-Protocol-Version") != mcpProtocolVersion {
			t.Fatalf("initialize HTTP %d header=%q body=%s", rec.Code, rec.Header().Get("MCP-Protocol-Version"), rec.Body.String())
		}
		var resp struct {
			JSONRPC string `json:"jsonrpc"`
			ID      int    `json:"id"`
			Result  struct {
				ProtocolVersion string `json:"protocolVersion"`
				ServerInfo      struct {
					Name string `json:"name"`
				} `json:"serverInfo"`
			} `json:"result"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		if resp.JSONRPC != "2.0" || resp.ID != 1 || resp.Result.ProtocolVersion != mcpProtocolVersion || resp.Result.ServerInfo.Name != "vrn-desk" {
			t.Fatalf("unexpected initialize response: %+v", resp)
		}

		// Notification returns 202 Accepted with empty body.
		notif := postMCP(t, h, map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"})
		if notif.Code != http.StatusAccepted {
			t.Fatalf("notifications/initialized HTTP %d, want 202: %s", notif.Code, notif.Body.String())
		}

		// Ping returns empty object.
		ping := postMCP(t, h, map[string]any{"jsonrpc": "2.0", "id": "p1", "method": "ping"})
		if ping.Code != http.StatusOK || !strings.Contains(ping.Body.String(), `"result":{}`) {
			t.Fatalf("ping HTTP %d: %s", ping.Code, ping.Body.String())
		}

		// GET returns 405, DELETE returns 204.
		getReq := httptest.NewRequest(http.MethodGet, origin+"/mcp", nil)
		getRec := httptest.NewRecorder()
		h.ServeHTTP(getRec, getReq)
		if getRec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("GET /mcp HTTP %d, want 405", getRec.Code)
		}
		delReq := httptest.NewRequest(http.MethodDelete, origin+"/mcp", nil)
		delRec := httptest.NewRecorder()
		h.ServeHTTP(delRec, delReq)
		if delRec.Code != http.StatusNoContent {
			t.Fatalf("DELETE /mcp HTTP %d, want 204", delRec.Code)
		}
	})
}

func assertMCPToolListSchemas(t *testing.T, h http.Handler) {
	t.Helper()
	t.Run("tools/list exposes strictly the 6 least-privilege tools with typed schemas and annotations", func(t *testing.T) {
		rec := postMCP(t, h, map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/list"})
		if rec.Code != http.StatusOK {
			t.Fatalf("tools/list HTTP %d: %s", rec.Code, rec.Body.String())
		}
		var resp struct {
			Result struct {
				Tools []struct {
					Name        string               `json:"name"`
					InputSchema map[string]any       `json:"inputSchema"`
					Annotations *mcp.ToolAnnotations `json:"annotations"`
				} `json:"tools"`
			} `json:"result"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		names := make([]string, 0, len(resp.Result.Tools))
		for _, tool := range resp.Result.Tools {
			names = append(names, tool.Name)
			if tool.InputSchema["type"] != "object" {
				t.Fatalf("tool %s missing object inputSchema: %#v", tool.Name, tool.InputSchema)
			}
			if tool.Annotations == nil {
				t.Fatalf("tool %s missing annotations", tool.Name)
			}
			if tool.Name == "sdd_propose_note" {
				if tool.Annotations.ReadOnlyHint || tool.Annotations.IdempotentHint {
					t.Fatalf("sdd_propose_note annotations mismatch: %+v", tool.Annotations)
				}
			} else {
				if !tool.Annotations.ReadOnlyHint || !tool.Annotations.IdempotentHint {
					t.Fatalf("read-only tool %s annotations mismatch: %+v", tool.Name, tool.Annotations)
				}
			}
			if tool.Annotations.DestructiveHint == nil || *tool.Annotations.DestructiveHint {
				t.Fatalf("tool %s must have destructiveHint=false", tool.Name)
			}
			if tool.Annotations.OpenWorldHint == nil || *tool.Annotations.OpenWorldHint {
				t.Fatalf("tool %s must have openWorldHint=false", tool.Name)
			}
		}
		slices.Sort(names)
		want := []string{
			"sdd_get_adr",
			"sdd_get_context_pack",
			"sdd_get_spec",
			"sdd_list_adrs",
			"sdd_propose_note",
			"sdd_search_context",
		}
		if !slices.Equal(names, want) {
			t.Fatalf("tools = %v, want %v", names, want)
		}
	})
}
