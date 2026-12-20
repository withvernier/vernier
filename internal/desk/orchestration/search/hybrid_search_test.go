package search_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"vernier/internal/desk/knowledge"
	"vernier/internal/rag"
)

func writeAndCommit(t *testing.T, repoDir string, files map[string]string, message string) {
	t.Helper()
	for rel, content := range files {
		full := filepath.Join(repoDir, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = repoDir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Tester",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Tester",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, out)
		}
	}
	runGit("add", ".")
	runGit("commit", "-m", message)
}

func TestHybridSearchChunkingPriorityMorphologyAndTrgm(t *testing.T) {
	requireDeskPostgres(t)
	t.Setenv("VRN_OV_URL", "")
	t.Setenv("VRN_OV_HUB_REPO", "")
	t.Setenv("VRN_EMBED_URL", "")

	repoDir := initTestGitRepo(t)
	writeAndCommit(t, repoDir, map[string]string{
		"openspec/specs/worktree-git/spec.md": strings.Join([]string{
			"# worktree-git Specification",
			"",
			"## Requirements",
			"",
			"### Requirement: Локальное слияние ветки",
			"Система выполняет бесконтактное слияние целевой ветки после проверки.",
			"",
			"#### Scenario: Бесконтактное слияние",
			"- **WHEN** ветки разошлись без конфликтов",
			"- **THEN** выполняется автоматическое слияние",
		}, "\n"),
		"openspec/changes/old-merge/specs/worktree-git/spec.md": strings.Join([]string{
			"# Активное изменение слияния",
			"",
			"## Requirements",
			"",
			"### Requirement: Черновое слияние ветки",
			"Черновое описание слияния целевой ветки в активном изменении.",
		}, "\n"),
		"openspec/changes/archive/archived-merge/specs/worktree-git/spec.md": strings.Join([]string{
			"# Архивное изменение слияния",
			"",
			"## Requirements",
			"",
			"### Requirement: Старое слияние ветки",
			"Старое описание слияния целевой ветки в архиве archivedonlytoken991.",
		}, "\n"),
		"docs/adr/ADR-0010-memory.md": "# ADR-0010: Би-темпоральная память\n\n## Решение\n\nПровенанс и изоляция приватных заметок.\n",
	}, "add specs, active change, and archive")

	dataDir := newTempDeskDir(t, "ctx-hybrid-lex-")
	app, err := OpenProject(t.Context(), dataDir, repoDir, "main")
	if err != nil {
		t.Fatalf("OpenProject failed: %v", err)
	}
	defer app.Close()

	repo, ok := app.search().Repo()
	if !ok {
		t.Fatal("expected search repo")
	}
	scope := app.search().FallbackScope()

	// 1. Russian morphology ("слияния" matches "слияние") + active spec ranks above active change,
	// while openspec/changes/archive/ is excluded from active search.
	res, _, err := app.search().SearchHybrid(t.Context(), repo, scope, "слияния ветки")
	if err != nil {
		t.Fatalf("searchHybridLocal failed: %v", err)
	}
	if res.Mode != rag.ModeLexical || res.Backend != rag.BackendLocalHybrid || res.Status != rag.StatusOK {
		t.Fatalf("unexpected lexical search result metadata: %+v", res)
	}
	if len(res.Hits) < 2 {
		t.Fatalf("expected at least 2 hits, got %d: %+v", len(res.Hits), res.Hits)
	}
	if !strings.HasSuffix(res.Hits[0].URI, "openspec/specs/worktree-git/spec.md") {
		t.Fatalf("expected active spec to rank first over active change, got %+v", res.Hits)
	}
	for _, h := range res.Hits {
		if strings.Contains(h.URI, "openspec/changes/archive/") {
			t.Fatalf("archived change leaked into active hybrid search: %+v", h)
		}
	}
	archRes, _, err := app.search().SearchHybrid(t.Context(), repo, scope, "archivedonlytoken991")
	if err != nil {
		t.Fatalf("archive exclusion query failed: %v", err)
	}
	if len(archRes.Hits) != 0 {
		t.Fatalf("expected archived change document to be excluded, got %+v", archRes.Hits)
	}

	// 2. Typo resilience via pg_trgm ("бсконтактное сляние" -> "бесконтактное слияние") when extension is active.
	if app.hasTrgm {
		typoRes, _, err := app.search().SearchHybrid(t.Context(), repo, scope, "бесконтакное")
		if err != nil {
			t.Fatalf("trgm typo query failed: %v", err)
		}
		if len(typoRes.Hits) == 0 || !strings.HasSuffix(typoRes.Hits[0].URI, "openspec/specs/worktree-git/spec.md") {
			t.Fatalf("expected pg_trgm typo search to match active spec, got %+v", typoRes)
		}
	}
}

func TestHybridSearchIncrementalEmbeddingCacheAndRRF(t *testing.T) {
	requireDeskPostgres(t)
	t.Setenv("VRN_OV_URL", "")
	t.Setenv("VRN_OV_HUB_REPO", "")
	t.Setenv("VRN_EMBED_URL", "")

	repoDir := initTestGitRepo(t)
	writeAndCommit(t, repoDir, map[string]string{
		"openspec/specs/mail/spec.md": "# mail Specification\n\n## Layout\n\nBrowser visual regression check for inbox columns.\n",
		"docs/adr/ADR-0004-inbox.md":  "# ADR-0004: Inbox Recovery\n\n## Decision\n\nReliable cursor acknowledgments.\n",
	}, "initial specs")

	var embedTextCount atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model string   `json:"model"`
			Input []string `json:"input"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		embedTextCount.Add(int64(len(req.Input)))
		vecs := make([][]float32, len(req.Input))
		for i, txt := range req.Input {
			lower := strings.ToLower(txt)
			switch {
			case strings.Contains(lower, "layout") || strings.Contains(lower, "вёрстк"):
				vecs[i] = []float32{0.98, 0.10, 0.05}
			case strings.Contains(lower, "cursor") || strings.Contains(lower, "курсор"):
				vecs[i] = []float32{0.05, 0.98, 0.10}
			default:
				vecs[i] = []float32{0.05, 0.05, 0.99}
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"embeddings": vecs})
	}))
	defer srv.Close()

	emb, err := rag.NewHTTPEmbedder(rag.HTTPEmbedderConfig{
		BaseURL:  srv.URL,
		Model:    "bge-m3",
		Provider: rag.EmbedProviderOllama,
	})
	if err != nil {
		t.Fatalf("NewEmbedder failed: %v", err)
	}

	dataDir := newTempDeskDir(t, "ctx-hybrid-vec-")
	app, err := OpenProject(t.Context(), dataDir, repoDir, "main")
	if err != nil {
		t.Fatalf("OpenProject failed: %v", err)
	}
	defer app.Close()
	app.SetEmbedder(emb)

	repo, _ := app.search().Repo()
	scope := app.search().FallbackScope()

	// Cross-lingual RU query ("проверка вёрстки") matches EN spec ("Browser visual regression check") via vector RRF!
	res, _, err := app.search().SearchHybrid(t.Context(), repo, scope, "проверка вёрстки")
	if err != nil {
		t.Fatalf("hybrid search failed: %v", err)
	}
	if res.Mode != rag.ModeHybrid || res.Degraded || len(res.Hits) == 0 {
		t.Fatalf("expected hybrid mode with hits, got %+v", res)
	}
	if !strings.HasSuffix(res.Hits[0].URI, "openspec/specs/mail/spec.md") {
		t.Fatalf("expected EN layout spec via RU semantic query, got %+v", res.Hits)
	}
	firstCount := embedTextCount.Load()
	if firstCount < 3 {
		t.Fatalf("expected initial chunks + query to be embedded, got %d", firstCount)
	}

	// Second query on the SAME commit: 0 chunks re-embedded, only 1 query text embedded!
	embedTextCount.Store(0)
	if _, _, err := app.search().SearchHybrid(t.Context(), repo, scope, "проверка вёрстки"); err != nil {
		t.Fatalf("second hybrid search failed: %v", err)
	}
	if got := embedTextCount.Load(); got != 1 {
		t.Fatalf("expected cached chunks (only 1 query embed), got %d embedded texts", got)
	}

	// Modify ONLY ONE file in a new commit: only its changed chunk + 1 query should be embedded!
	embedTextCount.Store(0)
	writeAndCommit(t, repoDir, map[string]string{
		"docs/adr/ADR-0004-inbox.md": "# ADR-0004: Inbox Recovery\n\n## Decision\n\nUpdated durable cursor acknowledgments and retry policy.\n",
	}, "update one ADR")

	if _, _, err := app.search().SearchHybrid(t.Context(), repo, scope, "курсор доставки"); err != nil {
		t.Fatalf("incremental hybrid search failed: %v", err)
	}
	// Only the 1 modified section chunk in ADR-0004 + 1 query = 2 texts (unchanged mail spec & README reused!).
	if got := embedTextCount.Load(); got != 2 {
		t.Fatalf("expected incremental embedding of only 1 modified chunk + 1 query (2 total), got %d", got)
	}
}

func TestHybridSearchEmbedderFailureFallsBackToLexicalAndExcludesPrivateData(t *testing.T) {
	requireDeskPostgres(t)
	t.Setenv("VRN_OV_URL", "")
	t.Setenv("VRN_OV_HUB_REPO", "")
	t.Setenv("VRN_EMBED_URL", "")

	repoDir := initTestGitRepo(t)
	writeAndCommit(t, repoDir, map[string]string{
		"openspec/specs/context-sources/spec.md": "# context-sources\n\n## Search\n\nПубличный подтверждённый документ о поиске.\n",
	}, "add confirmed spec")

	failingSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "upstream down", http.StatusServiceUnavailable)
	}))
	defer failingSrv.Close()

	emb, err := rag.NewHTTPEmbedder(rag.HTTPEmbedderConfig{
		BaseURL:  failingSrv.URL,
		Model:    "bge-m3",
		Provider: rag.EmbedProviderOllama,
	})
	if err != nil {
		t.Fatal(err)
	}

	dataDir := newTempDeskDir(t, "ctx-hybrid-priv-")
	app, err := OpenProject(t.Context(), dataDir, repoDir, "main")
	if err != nil {
		t.Fatalf("OpenProject failed: %v", err)
	}
	defer app.Close()
	app.SetEmbedder(emb)

	// Insert sensitive private zone record in PostgreSQL.
	const privateMarker = "личная-заметка-автора-9911"
	if _, err := app.db.Exec(t.Context(), `INSERT INTO context_zones(zone, entity_type, entity_key, title, body)
		VALUES('private', 'note', 'priv-1', 'Личная заметка', $1)`, "Запись "+privateMarker); err != nil {
		t.Fatalf("insert private zone failed: %v", err)
	}

	repo, _ := app.search().Repo()
	scope := app.search().FallbackScope()

	// 1. Failing embedder degrades cleanly to lexical mode without error.
	res, issues, err := app.search().SearchHybrid(t.Context(), repo, scope, "подтверждённый документ")
	if err != nil {
		t.Fatalf("expected lexical fallback on embedder error, got err: %v", err)
	}
	if res.Mode != rag.ModeLexical || !res.Degraded || len(res.Hits) == 0 {
		t.Fatalf("expected degraded lexical fallback with hits, got %+v", res)
	}
	foundIssue := false
	for _, iss := range issues {
		if iss.Code == "embedder_unavailable" {
			foundIssue = true
		}
	}
	if !foundIssue {
		t.Fatalf("expected embedder_unavailable issue, got %+v", issues)
	}

	// 2. Private zone data MUST NOT appear in search results.
	privRes, _, err := app.search().SearchHybrid(t.Context(), repo, scope, privateMarker)
	if err != nil {
		t.Fatalf("private canary query failed: %v", err)
	}
	if len(privRes.Hits) != 0 {
		t.Fatalf("private zone data leaked into hybrid search: %+v", privRes.Hits)
	}
}

func TestHybridSearchPersistsCompletedBatchesOnPartialFailure(t *testing.T) {
	requireDeskPostgres(t)
	t.Setenv("VRN_OV_URL", "")
	t.Setenv("VRN_OV_HUB_REPO", "")
	t.Setenv("VRN_EMBED_URL", "")

	repoDir := initTestGitRepo(t)
	docs := map[string]string{}
	for i := range 20 {
		docs[filepath.Join("docs", "guide-"+string(rune('a'+i))+".md")] = "# Guide\n\nContent about retrieval batch " + string(rune('a'+i)) + ".\n"
	}
	writeAndCommit(t, repoDir, docs, "add 20 docs for batching")

	var batchCalls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Input []string `json:"input"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		call := batchCalls.Add(1)
		// Succeed on first batch (16 chunks), fail on second batch, then succeed on retry.
		if call == 2 {
			http.Error(w, "temporary failure", http.StatusServiceUnavailable)
			return
		}
		vecs := make([][]float32, len(req.Input))
		for i := range req.Input {
			vecs[i] = []float32{0.8, 0.2}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"embeddings": vecs})
	}))
	defer srv.Close()

	emb, err := rag.NewHTTPEmbedder(rag.HTTPEmbedderConfig{BaseURL: srv.URL, Model: "bge-m3", Provider: rag.EmbedProviderOllama})
	if err != nil {
		t.Fatal(err)
	}
	dataDir := newTempDeskDir(t, "ctx-hybrid-batch-")
	app, err := OpenProject(t.Context(), dataDir, repoDir, "main")
	if err != nil {
		t.Fatalf("OpenProject failed: %v", err)
	}
	defer app.Close()

	repo, _ := app.search().Repo()
	sha, err := repo.Head(t.Context(), repo.Branch)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := app.search().Hybrid.Sync(t.Context(), repo, sha, app.search().FallbackScope()); err != nil {
		t.Fatal(err)
	}

	index := app.search().Hybrid
	index.Embedder = emb

	// First run: batch 1 persists 16 vectors, batch 2 fails.
	vecs, rem, err := index.EnsureEmbeddings(t.Context(), repo.Key, "", sha)
	if err == nil || rem == 0 || len(vecs) != knowledge.HybridEmbedBatchSize {
		t.Fatalf("expected partial persistence of %d vectors with error, got len=%d rem=%d err=%v", knowledge.HybridEmbedBatchSize, len(vecs), rem, err)
	}

	// Second run: only the remaining chunks are embedded (1 call, not 2!).
	batchCalls.Store(0)
	vecs2, rem2, err := index.EnsureEmbeddings(t.Context(), repo.Key, "", sha)
	if err != nil || rem2 != 0 || len(vecs2) < 20 {
		t.Fatalf("expected second run to finish cleanly, got len=%d rem=%d err=%v", len(vecs2), rem2, err)
	}
	if got := batchCalls.Load(); got != 1 {
		t.Fatalf("expected only 1 remaining batch call after cached batch 1, got %d", got)
	}
}

func TestHybridSearchBoundedBudgetTriggersBackgroundWarmup(t *testing.T) {
	requireDeskPostgres(t)
	t.Setenv("VRN_OV_URL", "")
	t.Setenv("VRN_OV_HUB_REPO", "")
	t.Setenv("VRN_EMBED_URL", "")

	repoDir := initTestGitRepo(t)
	writeAndCommit(t, repoDir, map[string]string{
		"openspec/specs/mail/spec.md": "# mail Specification\n\n## Layout\n\nBrowser visual regression check for inbox columns.\n",
	}, "add spec for slow warmup")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Input []string `json:"input"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if len(req.Input) > 1 {
			select {
			case <-time.After(150 * time.Millisecond):
			case <-r.Context().Done():
				return
			}
		}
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
	defer srv.Close()

	emb, err := rag.NewHTTPEmbedder(rag.HTTPEmbedderConfig{BaseURL: srv.URL, Model: "bge-m3", Provider: rag.EmbedProviderOllama})
	if err != nil {
		t.Fatal(err)
	}
	dataDir := newTempDeskDir(t, "ctx-hybrid-warm-")
	app, err := OpenProject(t.Context(), dataDir, repoDir, "main")
	if err != nil {
		t.Fatalf("OpenProject failed: %v", err)
	}
	defer app.Close()
	app.SetEmbedder(emb)
	app.SetHybridEmbedBudget(40 * time.Millisecond)

	repo, _ := app.search().Repo()
	scope := app.search().FallbackScope()

	// 1. Cold query returns quickly within inline budget with indexing_in_progress instead of blocking HTTP.
	res, issues, err := app.search().SearchHybrid(t.Context(), repo, scope, "visual regression")
	if err != nil {
		t.Fatalf("cold query failed: %v", err)
	}
	if res.Mode != rag.ModeLexical || !knowledge.IndexingInProgress(issues) || len(res.Hits) == 0 {
		t.Fatalf("expected fast lexical result with indexing_in_progress, got res=%+v issues=%+v", res, issues)
	}

	// 2. Wait for background warmup to complete; next query immediately runs full hybrid RRF!
	app.WaitHybridWarmup()
	app.SetHybridEmbedBudget(2 * time.Second)
	res2, issues2, err := app.search().SearchHybrid(t.Context(), repo, scope, "проверка вёрстки")
	if err != nil {
		t.Fatalf("warm query failed: %v", err)
	}
	if res2.Mode != rag.ModeHybrid || res2.Degraded || knowledge.IndexingInProgress(issues2) || len(res2.Hits) == 0 {
		t.Fatalf("expected full hybrid mode after warmup, got res=%+v issues=%+v", res2, issues2)
	}
}

func TestHybridSearchOver512FilesBulkCopyAndArchiveExclusion(t *testing.T) {
	requireDeskPostgres(t)
	t.Setenv("VRN_OV_URL", "")
	t.Setenv("VRN_OV_HUB_REPO", "")
	t.Setenv("VRN_EMBED_URL", "")

	repoDir := initTestGitRepo(t)
	files := map[string]string{
		"openspec/changes/archive/old-1/proposal.md": "# Archived\narchivedbulktoken512\n",
	}
	for i := range 530 {
		files[fmt.Sprintf("docs/bulk-%04d.md", i)] = fmt.Sprintf("# Bulk %04d\nUnique marker bulkfilemarker%04d.\n", i, i)
	}
	writeAndCommit(t, repoDir, files, "seed 530 active docs and archive")

	dataDir := newTempDeskDir(t, "ctx-hybrid-530-")
	app, err := OpenProject(t.Context(), dataDir, repoDir, "main")
	if err != nil {
		t.Fatalf("OpenProject failed: %v", err)
	}
	defer app.Close()

	repo, ok := app.search().Repo()
	if !ok {
		t.Fatal("expected search repo")
	}
	scope := app.search().FallbackScope()

	// Cold sync uses CopyFrom and must NOT degrade to local_index_partial.
	res, issues, err := app.search().SearchHybrid(t.Context(), repo, scope, "bulkfilemarker0529")
	if err != nil {
		t.Fatalf("searchHybridLocal failed: %v", err)
	}
	for _, iss := range issues {
		if iss.Code == "local_index_partial" {
			t.Fatalf("unexpected local_index_partial degradation for >512 files: %+v", issues)
		}
	}
	if len(res.Hits) == 0 || !strings.HasSuffix(res.Hits[0].URI, "docs/bulk-0529.md") {
		t.Fatalf("expected hit for docs/bulk-0529.md, got %+v", res.Hits)
	}

	// Second call reuses existing chunks via lightweight SELECT EXISTS check and still excludes archive.
	archRes, _, err := app.search().SearchHybrid(t.Context(), repo, scope, "archivedbulktoken512")
	if err != nil {
		t.Fatalf("archive query failed: %v", err)
	}
	if len(archRes.Hits) != 0 {
		t.Fatalf("archived doc must not be indexed, got %+v", archRes.Hits)
	}
}

func TestHybridSearchDeduplicationAndInformativeSnippets(t *testing.T) {
	requireDeskPostgres(t)
	t.Setenv("VRN_OV_URL", "")
	t.Setenv("VRN_OV_HUB_REPO", "")
	t.Setenv("VRN_EMBED_URL", "")

	repoDir := initTestGitRepo(t)
	var bigSpec strings.Builder
	bigSpec.WriteString("# worktree-git Specification\n\n## Requirements\n")
	for i := 1; i <= 5; i++ {
		fmt.Fprintf(&bigSpec, "\n### Requirement: Worktree policy %d\nWorktree isolation rule %d for safe edits.\n\n#### Scenario: Worktree guard %d\n- **WHEN** агент меняет файлы в worktree %d\n- **THEN** проверка границ worktree %d подтверждает путь\n- Test: `internal/desk/wt_test.go#TestWorktreeUniqueGuard%d`\n", i, i, i, i, i, i)
	}
	writeAndCommit(t, repoDir, map[string]string{
		"docs/dev/long-context.md":            strings.Repeat("ф", 315) + "\n- Test: ЯкорьСниппета\n",
		"openspec/specs/worktree-git/spec.md": bigSpec.String(),
		"docs/adr/ADR-0003-worktree.md":       "# ADR-0003: Worktree Isolation\n\n## Decision\n\nEach run uses an isolated worktree directory.\n",
		"docs/dev/worktree-guide.md":          "# Worktree Guide\n\n## Workflow\n\nUse worktree branches for every task part.\n",
		"openspec/specs/mail/spec.md":         "# mail Specification\n\n## Requirements\n\n### Requirement: Worktree link\nMail shows active worktree branch status.\n",
	}, "seed multi-chunk spec and diverse docs")

	dataDir := newTempDeskDir(t, "ctx-hybrid-dedup-")
	app, err := OpenProject(t.Context(), dataDir, repoDir, "main")
	if err != nil {
		t.Fatalf("OpenProject failed: %v", err)
	}
	defer app.Close()

	repo, _ := app.search().Repo()
	scope := app.search().FallbackScope()

	// 1. Deduplication caps hits per unique document URI at knowledge.HybridMaxHitsPerURI (2), preserving diversity.
	res, _, err := app.search().SearchHybrid(t.Context(), repo, scope, "worktree")
	if err != nil {
		t.Fatalf("searchHybridLocal failed: %v", err)
	}
	uriCounts := map[string]int{}
	for _, h := range res.Hits {
		uriCounts[h.URI]++
		if uriCounts[h.URI] > knowledge.HybridMaxHitsPerURI {
			t.Fatalf("URI %s exceeded per-URI cap %d: got %d hits in %+v", h.URI, knowledge.HybridMaxHitsPerURI, uriCounts[h.URI], res.Hits)
		}
	}
	if len(uriCounts) < 3 {
		t.Fatalf("expected diverse documents in top hits, got %d unique URIs: %+v", len(uriCounts), uriCounts)
	}

	// 2. Matching a `- Test:` symbol returns surrounding WHEN/THEN scenario context, not a bare `- Test:` line.
	snipRes, _, err := app.search().SearchHybrid(t.Context(), repo, scope, "TestWorktreeUniqueGuard3")
	if err != nil {
		t.Fatalf("snippet query failed: %v", err)
	}
	if len(snipRes.Hits) == 0 {
		t.Fatal("expected hit for TestWorktreeUniqueGuard3")
	}
	abs := snipRes.Hits[0].Abstract
	if strings.HasPrefix(strings.TrimSpace(abs), "- Test:") || !strings.Contains(abs, "WHEN") || !strings.Contains(abs, "THEN") {
		t.Fatalf("expected informative scenario context around test match, got Abstract=%q", abs)
	}

	// Long context must leave room for the line that matched the query.
	long, _, err := app.search().SearchHybrid(t.Context(), repo, scope, "ЯкорьСниппета")
	if err != nil || len(long.Hits) == 0 {
		t.Fatalf("missing long-context result: %v, %v", long.Hits, err)
	}
	var snippet string
	for _, hit := range long.Hits {
		if strings.HasSuffix(hit.URI, "/docs/dev/long-context.md") {
			snippet = hit.Abstract
			break
		}
	}
	if !strings.Contains(snippet, "ЯкорьСниппета") || !utf8.ValidString(snippet) || utf8.RuneCountInString(snippet) > 320 {
		t.Fatalf("lost matching line or exceeded snippet limit: %q", snippet)
	}
}
