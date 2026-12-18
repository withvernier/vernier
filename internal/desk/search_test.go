package desk

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"vernier/internal/gitcheck"
	"vernier/internal/viking"
)

func TestSearchDiagnosticsMatrixAndGitRefs(t *testing.T) {
	repo, head := seedSearchGitRepo(t)
	a := &App{
		project: repo.Key,
		repos:   map[string]gitcheck.Repository{repo.Key: repo},
	}
	h := a.Handler(testHost)

	t.Run("unconfigured without local catalog is distinct from bad_query", func(t *testing.T) {
		unconfigured := (&App{}).Handler(testHost)
		code, raw := postSearchAPI(t, unconfigured, "/api/search", `{"query":"inbox recovery"}`)
		if code != http.StatusNotImplemented {
			t.Fatalf("got HTTP %d, want 501: %s", code, raw)
		}
		var resp SearchResponse
		if err := json.Unmarshal([]byte(raw), &resp); err != nil {
			t.Fatal(err)
		}
		if resp.Available || resp.Status != viking.StatusUnconfigured || resp.Reason == "" || resp.Limitation == "" {
			t.Fatalf("unexpected unconfigured response: %+v", resp)
		}

		// Legacy /api/find must also not mask unconfigured as HTTP 400.
		findCode, _ := postSearchAPI(t, unconfigured, "/api/find", `{"query":"inbox recovery"}`)
		if findCode != http.StatusNotImplemented {
			t.Fatalf("/api/find unconfigured got HTTP %d, want 501", findCode)
		}
	})

	t.Run("DB-less local repo uses degraded BM25 fallback with verified Git ADR ref", func(t *testing.T) {
		code, raw := postSearchAPI(t, h, "/api/search", `{"query":"ADR-0004"}`)
		if code != http.StatusOK {
			t.Fatalf("got HTTP %d, want 200: %s", code, raw)
		}
		var resp SearchResponse
		if err := json.Unmarshal([]byte(raw), &resp); err != nil {
			t.Fatal(err)
		}
		if !resp.Available || !resp.Degraded || resp.Status != viking.StatusOK || resp.Mode != viking.ModeBM25Fallback || resp.Backend != viking.BackendLocalBM25 || len(resp.Hits) == 0 {
			t.Fatalf("expected degraded BM25 fallback response: %+v", resp)
		}
		if resp.GitRef == nil || resp.GitRef.SHA != head || len(resp.GitRef.Refs) == 0 || !resp.GitRef.Refs[0].Verified || resp.GitRef.Refs[0].ADR != "ADR-0004" {
			t.Fatalf("expected verified ADR ref from BM25 fallback: %+v", resp.GitRef)
		}
	})

	t.Run("no matches returns 200 no_matches", func(t *testing.T) {
		code, raw := postSearchAPI(t, h, "/api/search", `{"query":"zzxunmatchedtoken999"}`)
		if code != http.StatusOK {
			t.Fatalf("got HTTP %d: %s", code, raw)
		}
		var resp SearchResponse
		if err := json.Unmarshal([]byte(raw), &resp); err != nil {
			t.Fatal(err)
		}
		if !resp.Available || resp.Status != viking.StatusNoMatches || len(resp.Hits) != 0 {
			t.Fatalf("unexpected no_matches response: %+v", resp)
		}
	})

	t.Run("bad query returns 400 bad_query", func(t *testing.T) {
		for _, body := range []string{`{"query":""}`, `{"query":"   "}`, `{"query":"` + strings.Repeat("x", 1001) + `"}`, `not-json`} {
			code, raw := postSearchAPI(t, h, "/api/search", body)
			if code != http.StatusBadRequest {
				t.Fatalf("body %q: got HTTP %d, want 400: %s", body, code, raw)
			}
			var resp SearchResponse
			if err := json.Unmarshal([]byte(raw), &resp); err != nil {
				t.Fatal(err)
			}
			if resp.Available || resp.Status != viking.StatusBadQuery {
				t.Fatalf("unexpected bad_query response: %+v", resp)
			}
		}
	})

	// Confirm Git remained completely read-only.
	afterHead, err := repo.Head(t.Context(), "main")
	if err != nil || afterHead != head {
		t.Fatalf("target branch changed: %s != %s (err=%v)", afterHead, head, err)
	}
}

func TestSearchNeverLeaksMailOrMutatesApprovedPlan(t *testing.T) {
	a := featureProject(t, "")
	c := client{handler: a.Handler(testHost)}
	c.read(t)
	c.post(t, Command{Action: "note", Title: "Contract", Body: "Pinned source contract"}, 200)
	id := c.post(t, Command{Action: "create", Title: "Report"}, 200)
	c.post(t, Command{Action: "plan", Task: id, Rows: []Criteria{{Text: "Deliver report", Source: c.Sources[0].ID}}}, 200)
	c.post(t, Command{Action: "approve", ID: c.Tasks[0].Request}, 200)
	c.post(t, Command{Action: "receive", Title: "Private Mail", Body: "TOP_SECRET_PRIVATE_MAIL_BODY", Private: true}, 200)
	c.post(t, Command{Action: "receive", Title: "Public Mail", Body: "PUBLIC_DISCUSSION_MAIL_BODY", Private: false}, 200)

	getState := func() string {
		req := httptest.NewRequest("GET", origin+"/api/state", nil)
		req.Header.Set("X-VRN-Desk", "1")
		attachOperatorSession(req, c.handler, testHost)
		rec := httptest.NewRecorder()
		c.handler.ServeHTTP(rec, req)
		if rec.Code != 200 {
			t.Fatalf("state HTTP %d", rec.Code)
		}
		return rec.Body.String()
	}

	before := getState()
	_, raw1 := postSearchAPI(t, c.handler, "/api/search", `{"query":"TOP_SECRET_PRIVATE_MAIL_BODY"}`)
	_, raw2 := postSearchAPI(t, c.handler, "/api/search", `{"query":""}`)
	_, raw3 := postSearchAPI(t, c.handler, "/api/search", `{"query":"PUBLIC_DISCUSSION_MAIL_BODY"}`)
	after := getState()

	if before != after {
		t.Fatal("search calls altered approved plan, pinned sources, or mail state")
	}
	for _, body := range []string{raw1, raw2, raw3} {
		if strings.Contains(body, "TOP_SECRET_PRIVATE_MAIL_BODY") || strings.Contains(body, "PUBLIC_DISCUSSION_MAIL_BODY") || strings.Contains(body, "Pinned source contract") {
			t.Fatalf("search response leaked mail or source text: %s", body)
		}
	}
}

func TestSearchAPIEndToEndHybridAndLexical(t *testing.T) {
	t.Setenv("VRN_EMBED_URL", "")

	repoDir := initTestGitRepo(t)
	writeAndCommit(t, repoDir, map[string]string{
		"openspec/specs/mail/spec.md":                        "# mail Specification\n\n## Layout\n\nBrowser visual regression check for inbox columns.\n",
		"openspec/specs/worktree-git/spec.md":                "# worktree-git\n\n## Merge\n\nБесконтактное слияние ветки после проверки.\n",
		"openspec/changes/archive/old-merge/specs/m/spec.md": "# Архив слияния\n\nСтарое слияние ветки в архиве.\n",
	}, "seed hybrid api repo")

	dataDir := newTempDeskDir(t, "ctx-api-hybrid-")
	app, err := OpenProject(t.Context(), dataDir, repoDir, "main")
	if err != nil {
		t.Fatalf("OpenProject failed: %v", err)
	}
	defer app.Close()

	h := app.Handler(testHost)

	// 1. Without embedder: /api/search runs PG lexical search with Russian morphology.
	code, raw := postSearchAPI(t, h, "/api/search", `{"query":"слияния ветки"}`)
	if code != http.StatusOK {
		t.Fatalf("lexical /api/search got HTTP %d: %s", code, raw)
	}
	var lexResp SearchResponse
	if err := json.Unmarshal([]byte(raw), &lexResp); err != nil {
		t.Fatal(err)
	}
	if lexResp.Backend != viking.BackendLocalHybrid || lexResp.Mode != viking.ModeLexical || lexResp.Degraded || len(lexResp.Hits) == 0 {
		t.Fatalf("expected non-degraded local_hybrid lexical response, got %+v", lexResp)
	}
	if !strings.HasSuffix(lexResp.Hits[0].URI, "openspec/specs/worktree-git/spec.md") {
		t.Fatalf("expected active spec first over archive, got %+v", lexResp.Hits)
	}
	if lexResp.Hits[0].Verification != gitcheck.RefStatusVerified || lexResp.Hits[0].Digest == "" {
		t.Fatalf("expected verified local lexical hit with digest, got %+v", lexResp.Hits[0])
	}
	if lexResp.GitRef == nil || lexResp.GitRef.Branch != "main" || lexResp.GitRef.SHA == "" || lexResp.GitRef.Status != gitcheck.RefStatusVerified || len(lexResp.GitRef.Refs) == 0 || !lexResp.GitRef.Refs[0].Verified || lexResp.GitRef.Refs[0].Branch != "main" {
		t.Fatalf("expected verified main git_ref for local lexical search, got %+v", lexResp.GitRef)
	}

	// 2. With Ollama embedder configured: /api/search runs RRF hybrid mode and matches RU query to EN spec.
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

	emb, err := viking.NewEmbedder(viking.EmbedderConfig{BaseURL: embedSrv.URL, Model: "bge-m3", Provider: viking.EmbedProviderOllama})
	if err != nil {
		t.Fatal(err)
	}
	app.SetEmbedder(emb)

	code, raw = postSearchAPI(t, h, "/api/search", `{"query":"проверка вёрстки"}`)
	if code != http.StatusOK {
		t.Fatalf("hybrid /api/search got HTTP %d: %s", code, raw)
	}
	var hybResp SearchResponse
	if err := json.Unmarshal([]byte(raw), &hybResp); err != nil {
		t.Fatal(err)
	}
	if hybResp.Backend != viking.BackendLocalHybrid || hybResp.Mode != viking.ModeHybrid || hybResp.Degraded || len(hybResp.Hits) == 0 {
		t.Fatalf("expected local_hybrid hybrid response, got %+v", hybResp)
	}
	if !strings.HasSuffix(hybResp.Hits[0].URI, "openspec/specs/mail/spec.md") {
		t.Fatalf("expected EN layout spec via RU query, got %+v", hybResp.Hits)
	}
	if hybResp.Hits[0].Verification != gitcheck.RefStatusVerified || hybResp.GitRef == nil || hybResp.GitRef.Branch != "main" || hybResp.GitRef.Status != gitcheck.RefStatusVerified {
		t.Fatalf("expected verified main git_ref for local hybrid search, got hit=%+v git_ref=%+v", hybResp.Hits[0], hybResp.GitRef)
	}
}

func TestSearchLocalBM25Over512FilesAndArchiveExclusion(t *testing.T) {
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
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	git("init", "-b", "main", "--template=")
	for i := range 530 {
		write(fmt.Sprintf("docs/note-%04d.md", i), fmt.Sprintf("# Note %04d\nMarker bm25bulkmarker%04d.\n", i, i))
	}
	write("openspec/changes/archive/old-change/proposal.md", "# Old Change\narchivedbm25onlymarker\n")
	git("add", "--", ".")
	git("commit", "-m", "seed 530 docs and archive")

	repo, err := gitcheck.Open(t.Context(), dir, "main")
	if err != nil {
		t.Fatal(err)
	}
	a := &App{
		project: repo.Key,
		repos:   map[string]gitcheck.Repository{repo.Key: repo},
	}
	h := a.Handler(testHost)

	code, raw := postSearchAPI(t, h, "/api/search", `{"query":"bm25bulkmarker0529"}`)
	if code != http.StatusOK {
		t.Fatalf("got HTTP %d: %s", code, raw)
	}
	var resp SearchResponse
	if err := json.Unmarshal([]byte(raw), &resp); err != nil {
		t.Fatal(err)
	}
	for _, iss := range resp.Issues {
		if iss.Code == "local_index_partial" {
			t.Fatalf("unexpected local_index_partial degradation for >512 files: %+v", resp.Issues)
		}
	}
	if len(resp.Hits) == 0 || !strings.HasSuffix(resp.Hits[0].URI, "docs/note-0529.md") {
		t.Fatalf("expected hit for docs/note-0529.md, got %+v", resp.Hits)
	}

	code, raw = postSearchAPI(t, h, "/api/search", `{"query":"archivedbm25onlymarker"}`)
	if code != http.StatusOK {
		t.Fatalf("archive query got HTTP %d: %s", code, raw)
	}
	var archResp SearchResponse
	if err := json.Unmarshal([]byte(raw), &archResp); err != nil {
		t.Fatal(err)
	}
	if len(archResp.Hits) != 0 {
		t.Fatalf("expected openspec/changes/archive to be excluded from BM25 search, got %+v", archResp.Hits)
	}
}

func TestVerifyHybridSearchOriginsBoundaries(t *testing.T) {
	repo, head := seedSearchGitRepo(t)
	a := &App{project: repo.Key, repos: map[string]gitcheck.Repository{repo.Key: repo}}
	scope := a.defaultFallbackScope()
	adrPath := "docs/adr/ADR-0004-inbox-recovery.md"

	okOut := a.finalizeSearchResponse(t.Context(), viking.SearchResult{
		Scope: scope, Backend: viking.BackendLocalHybrid, Mode: viking.ModeLexical, Status: viking.StatusOK,
		Hits: []viking.Hit{{URI: scope + adrPath, Title: "ADR-0004", Abstract: "Inbox recovery.", Version: head, Score: 0.9}},
	})
	if okOut.Hits[0].Verification != gitcheck.RefStatusVerified || okOut.Hits[0].Digest == "" ||
		okOut.GitRef == nil || okOut.GitRef.Branch != "main" || okOut.GitRef.SHA != head || okOut.GitRef.Status != gitcheck.RefStatusVerified ||
		len(okOut.GitRef.Refs) != 1 || !okOut.GitRef.Refs[0].Verified || okOut.GitRef.Refs[0].Branch != "main" || okOut.GitRef.Refs[0].ADR != "ADR-0004" {
		t.Fatalf("expected verified main hit with ADR and digest: hit=%+v git_ref=%+v", okOut.Hits[0], okOut.GitRef)
	}

	other, _ := seedSearchGitRepo(t)
	foreignApp := &App{project: other.Key, repos: map[string]gitcheck.Repository{other.Key: other}}
	unverifiedCases := []struct {
		name string
		app  *App
		hit  viking.Hit
	}{
		{name: "missing file", app: a, hit: viking.Hit{URI: scope + "docs/adr/ADR-9999-missing.md", Version: head, Score: 0.5}},
		{name: "bad digest", app: a, hit: viking.Hit{URI: scope + adrPath, Version: head, Digest: "0000000000000000", Score: 0.8}},
		{name: "unknown sha", app: a, hit: viking.Hit{URI: scope + adrPath, Version: strings.Repeat("a", 40), Score: 0.8}},
		{name: "foreign repo", app: foreignApp, hit: viking.Hit{URI: scope + adrPath, Version: head, Score: 0.8}},
	}
	for _, tc := range unverifiedCases {
		got := tc.app.finalizeSearchResponse(t.Context(), viking.SearchResult{
			Scope: scope, Backend: viking.BackendLocalHybrid, Mode: viking.ModeLexical, Status: viking.StatusOK,
			Hits: []viking.Hit{tc.hit},
		})
		if got.Hits[0].Verification != gitcheck.RefStatusUnverified || got.GitRef.Status != gitcheck.RefStatusUnverified || got.GitRef.Branch != "" {
			t.Fatalf("%s must stay unverified: hit=%+v git_ref=%+v", tc.name, got.Hits[0], got.GitRef)
		}
	}
}
