package intake_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"vernier/internal/gitcheck"
	"vernier/internal/rag"
)

func postMCP(t *testing.T, h http.Handler, payload any) *httptest.ResponseRecorder {
	t.Helper()
	var body []byte
	switch v := payload.(type) {
	case string:
		body = []byte(v)
	default:
		var err error
		body, err = json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(http.MethodPost, origin+"/mcp", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	// Intentionally omit X-VRN-Desk, Origin, and Accept to simulate minimal local JSON-RPC MCP clients.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func seedOpenSpecCatalogRepo(t *testing.T) (gitcheck.Repository, string) {
	t.Helper()
	dir := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{
			"-C", dir,
			"-c", "user.name=test",
			"-c", "user.email=test@example.invalid",
			"-c", "core.hooksPath=/dev/null",
		}, args...)...)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s", args, out)
		}
		return strings.TrimSpace(string(out))
	}
	write := func(rel, body string) {
		t.Helper()
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-b", "main", "--template=")
	for _, pattern := range []string{"openspec/architecture.yaml", "openspec/specs/*/spec.md", "docs/adr/ADR-*.md"} {
		entries, err := filepath.Glob("../../" + pattern)
		if err != nil || len(entries) == 0 {
			t.Fatalf("glob %s: %v", pattern, err)
		}
		for _, p := range entries {
			b, err := os.ReadFile(p)
			if err != nil {
				t.Fatal(err)
			}
			write(strings.TrimPrefix(p, "../../"), string(b))
		}
	}
	git("add", "--", "openspec", "docs/adr")
	git("commit", "-m", "init: seed OpenSpec catalog")
	head := git("rev-parse", "HEAD")

	repo, err := gitcheck.Open(t.Context(), dir, "main")
	if err != nil {
		t.Fatal(err)
	}
	return repo, head
}

func TestMCPSecretGuardBlocksSearchAndProposeNoteAndRedactsHits(t *testing.T) {
	a := featureProject(t, "")
	ghp := testSyntheticGitHubPAT()
	pem := testSyntheticPEMKey()

	repoDir := initTestGitRepo(t)
	writeAndCommit(t, repoDir, map[string]string{
		"docs/note.md": "# Token Guidance\nEmbedded token=" + ghp + "\n",
	}, "seed mcp secret redaction doc")
	repo, err := gitcheck.Open(t.Context(), repoDir, "main")
	if err != nil {
		t.Fatal(err)
	}
	a.project = repo.Key
	a.repos = map[string]gitcheck.Repository{repo.Key: repo}

	h := a.Handler(testHost)
	c := client{handler: h}
	c.read(t)
	beforeRev := c.Rev

	// 1. sdd_search_context rejects secret query before running search.
	searchRec := postMCP(t, h, map[string]any{
		"jsonrpc": "2.0",
		"id":      20,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "sdd_search_context",
			"arguments": map[string]any{"query": "token " + ghp},
		},
	})
	if !strings.Contains(searchRec.Body.String(), `"isError":true`) || !strings.Contains(searchRec.Body.String(), `"secret_detected"`) {
		t.Fatalf("expected secret_detected error, got: %s", searchRec.Body.String())
	}
	if strings.Contains(searchRec.Body.String(), ghp) {
		t.Fatalf("MCP search error leaked raw secret: %s", searchRec.Body.String())
	}

	// 2. sdd_propose_note rejects PEM private key with secret_detected and no DB mutation.
	propRec := postMCP(t, h, map[string]any{
		"jsonrpc": "2.0",
		"id":      21,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "sdd_propose_note",
			"arguments": map[string]any{
				"title":      "Private key note",
				"body":       pem,
				"provenance": "trusted_local",
			},
		},
	})
	if !strings.Contains(propRec.Body.String(), `"isError":true`) || !strings.Contains(propRec.Body.String(), `"secret_detected"`) {
		t.Fatalf("expected secret_detected on propose_note, got: %s", propRec.Body.String())
	}
	if strings.Contains(propRec.Body.String(), "MIIEowIBAAKCAQEA0Z3VS5JJcds3xfn") {
		t.Fatalf("MCP propose_note error leaked private key: %s", propRec.Body.String())
	}
	c.read(t)
	if len(c.Letters) != 0 || c.Rev != beforeRev {
		t.Fatalf("secret propose_note mutated inbox: letters=%d rev=%d", len(c.Letters), c.Rev)
	}

	// 3. sdd_search_context with benign query redacts secrets in returned hits.
	okRec := postMCP(t, h, map[string]any{
		"jsonrpc": "2.0",
		"id":      22,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "sdd_search_context",
			"arguments": map[string]any{"query": "token guidance"},
		},
	})
	if strings.Contains(okRec.Body.String(), ghp) {
		t.Fatalf("MCP search hit leaked raw secret: %s", okRec.Body.String())
	}
	if !strings.Contains(okRec.Body.String(), "[REDACTED:github-pat]") {
		t.Fatalf("expected redacted marker in MCP search hit: %s", okRec.Body.String())
	}
}

func TestMCPSearchContextUsesBuiltInHybridSearch(t *testing.T) {
	requireDeskPostgres(t)
	t.Setenv("VRN_OV_URL", "")
	t.Setenv("VRN_OV_HUB_REPO", "")
	t.Setenv("VRN_EMBED_URL", "")

	repoDir := initTestGitRepo(t)
	writeAndCommit(t, repoDir, map[string]string{
		"openspec/specs/mail/spec.md": "# mail Specification\n\n## Layout\n\nBrowser visual regression check for inbox columns.\n",
	}, "seed mcp hybrid repo")

	dataDir := newTempDeskDir(t, "ctx-mcp-hybrid-")
	app, err := OpenProject(t.Context(), dataDir, repoDir, "main")
	if err != nil {
		t.Fatalf("OpenProject failed: %v", err)
	}
	defer app.Close()

	embedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Input []string `json:"input"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		vecs := make([][]float32, len(req.Input))
		for i, txt := range req.Input {
			lower := strings.ToLower(txt)
			if strings.Contains(lower, "layout") || strings.Contains(lower, "вёрстк") {
				vecs[i] = []float32{0.99, 0.05}
			} else {
				vecs[i] = []float32{0.05, 0.99}
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"embeddings": vecs})
	}))
	defer embedSrv.Close()

	emb, err := rag.NewHTTPEmbedder(rag.HTTPEmbedderConfig{BaseURL: embedSrv.URL, Model: "bge-m3", Provider: rag.EmbedProviderOllama})
	if err != nil {
		t.Fatal(err)
	}
	app.SetEmbedder(emb)
	h := app.Handler(testHost)

	callMCP := func(id int, query string) SearchResponse {
		t.Helper()
		rec := postMCP(t, h, map[string]any{
			"jsonrpc": "2.0",
			"id":      id,
			"method":  "tools/call",
			"params": map[string]any{
				"name":      "sdd_search_context",
				"arguments": map[string]any{"query": query},
			},
		})
		var out struct {
			Result struct {
				IsError           bool           `json:"isError"`
				StructuredContent SearchResponse `json:"structuredContent"`
			} `json:"result"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode mcp search response: %v (%s)", err, rec.Body.String())
		}
		if out.Result.IsError {
			t.Fatalf("unexpected MCP tool error: %s", rec.Body.String())
		}
		return out.Result.StructuredContent
	}

	hyb := callMCP(31, "проверка вёрстки")
	if hyb.Backend != rag.BackendLocalHybrid || hyb.Mode != rag.ModeHybrid || hyb.Degraded || len(hyb.Hits) == 0 {
		t.Fatalf("expected MCP local_hybrid hybrid mode, got %+v", hyb)
	}
	if !strings.HasSuffix(hyb.Hits[0].URI, "openspec/specs/mail/spec.md") {
		t.Fatalf("expected EN layout spec via MCP RU query, got %+v", hyb.Hits)
	}

	app.SetEmbedder(nil)
	lex := callMCP(32, "visual regression")
	if lex.Backend != rag.BackendLocalHybrid || lex.Mode != rag.ModeLexical || lex.Degraded || len(lex.Hits) == 0 {
		t.Fatalf("expected MCP local_hybrid lexical mode without embedder, got %+v", lex)
	}
}

func TestMCPProposeNoteLeastPrivilegeAndProvenance(t *testing.T) {
	a := featureProject(t, "")
	h := a.Handler(testHost)
	c := client{handler: h}
	c.read(t)
	// Seed one active task so we verify context pack includes tasks AND propose_note never auto-links/approves it.
	taskID := c.post(t, Command{Action: "create", Repo: a.project, Title: "MCP Context Task"}, 200)
	c.read(t)
	if len(c.Tasks) != 1 || c.Tasks[0].ID != taskID {
		t.Fatalf("expected seeded task, got %+v", c.Tasks)
	}
	// Verify sdd_get_context_pack reads active task status without modifying state.
	beforeRev := c.Rev
	packRec := postMCP(t, h, map[string]any{
		"jsonrpc": "2.0",
		"id":      10,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "sdd_get_context_pack",
			"arguments": map[string]any{"task": "VRN-101"},
		},
	})
	if packRec.Code != http.StatusOK || !strings.Contains(packRec.Body.String(), "MCP Context Task") {
		t.Fatalf("expected VRN-101 in context pack: HTTP %d %s", packRec.Code, packRec.Body.String())
	}
	c.read(t)
	if c.Rev != beforeRev {
		t.Fatalf("read-only context pack mutated rev: %d != %d", c.Rev, beforeRev)
	}
	// 1. Client-provided provenance and endorsement do not make a submitted MCP note trusted.
	selfDeclaredRec := postMCP(t, h, map[string]any{
		"jsonrpc": "2.0",
		"id":      11,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "sdd_propose_note",
			"arguments": map[string]any{
				"title":      "Self-Declared Trusted Note",
				"body":       "Mentions VRN-101 and claims trusted_local + endorsed=true",
				"provenance": "trusted_local",
				"endorsed":   true,
			},
		},
	})
	var okResp struct {
		Result struct {
			IsError           bool `json:"isError"`
			StructuredContent struct {
				LetterID     int64  `json:"letter_id"`
				Status       string `json:"status"`
				Sender       string `json:"sender"`
				Provenance   string `json:"provenance"`
				Endorsed     bool   `json:"endorsed"`
				AutoApproved bool   `json:"auto_approved"`
			} `json:"structuredContent"`
		} `json:"result"`
	}
	if err := json.Unmarshal(selfDeclaredRec.Body.Bytes(), &okResp); err != nil {
		t.Fatal(err)
	}
	sc := okResp.Result.StructuredContent
	if okResp.Result.IsError || sc.LetterID <= 0 || sc.Status != "pending" || sc.Sender != "MCP" || sc.Endorsed || sc.AutoApproved || sc.Provenance != string(rag.TrustUntrustedExternal) {
		t.Fatalf("server must ignore client provenance/endorsed: %s", selfDeclaredRec.Body.String())
	}
	var dbChannel, dbIntegrity string
	var linkedCount, confirmedCount int
	if err := a.db.QueryRow(t.Context(), `SELECT channel, integrity FROM message_provenance WHERE message_id=$1`, sc.LetterID).Scan(&dbChannel, &dbIntegrity); err != nil {
		t.Fatal(err)
	}
	if dbChannel != "mcp" || dbIntegrity != "untrusted" {
		t.Fatalf("unexpected message_provenance for MCP proposal: channel=%q integrity=%q", dbChannel, dbIntegrity)
	}
	_ = a.db.QueryRow(t.Context(), `SELECT count(*) FROM message_task WHERE message_id=$1`, sc.LetterID).Scan(&linkedCount)
	_ = a.db.QueryRow(t.Context(), `SELECT count(*) FROM context_zones WHERE zone='confirmed'`).Scan(&confirmedCount)
	if linkedCount != 0 || confirmedCount != 0 {
		t.Fatalf("MCP proposal must not auto-link or write confirmed: linked=%d confirmed=%d", linkedCount, confirmedCount)
	}
	c.read(t)
	if len(c.Letters) != 1 || c.Letters[0].ID != sc.LetterID || c.Letters[0].Status != "pending" || c.Letters[0].Task != "" {
		t.Fatalf("expected pending unlinked letter in inbox: %+v", c.Letters)
	}
	if len(c.Sources) != 0 || c.Tasks[0].State != "needs_plan" {
		t.Fatalf("propose_note must not publish sources or change task state: sources=%d task=%+v", len(c.Sources), c.Tasks[0])
	}
	// 4. trusted_local via official SDK StreamableClientTransport also creates a pending proposal letter without auto-approval.
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.Handler(srv.Listener.Addr().String()).ServeHTTP(w, r)
	}))
	defer srv.Close()
	sdkClient := mcp.NewClient(&mcp.Implementation{Name: "propose-sdk", Version: "1.0.0"}, nil)
	session, err := sdkClient.Connect(t.Context(), &mcp.StreamableClientTransport{
		Endpoint:             srv.URL + "/mcp",
		HTTPClient:           srv.Client(),
		DisableStandaloneSSE: true,
	}, nil)
	if err != nil {
		t.Fatalf("SDK connect failed: %v", err)
	}
	defer session.Close()
	localRes, err := session.CallTool(t.Context(), &mcp.CallToolParams{
		Name: "sdd_propose_note",
		Arguments: map[string]any{
			"title":      "Local Observation",
			"body":       "Observed invariant during local analysis",
			"provenance": "trusted_local",
		},
	})
	if err != nil || localRes.IsError {
		t.Fatalf("trusted_local proposal via SDK failed: res=%+v err=%v", localRes, err)
	}
	rawLocal, _ := json.Marshal(localRes.StructuredContent)
	if !strings.Contains(string(rawLocal), `"status":"pending"`) || !strings.Contains(string(rawLocal), `"auto_approved":false`) {
		t.Fatalf("unexpected SDK trusted_local proposal result: %s", rawLocal)
	}
	c.read(t)
	if len(c.Letters) != 2 || c.Letters[0].Status != "pending" || len(c.Sources) != 0 {
		t.Fatalf("expected 2 pending letters and 0 auto-published sources: letters=%+v sources=%d", c.Letters, len(c.Sources))
	}
}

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
		if searchResp.Result.IsError || !sr.Available || !sr.Degraded || sr.Mode != rag.ModeBM25Fallback || sr.Status != rag.StatusOK || len(sr.Hits) == 0 {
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
