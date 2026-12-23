package coordination_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/knowledge"
	"vernier/internal/desk/orchestration/coordination"
	"vernier/internal/desk/transaction"
	"vernier/internal/rag"
)

type fakeRAGEmbedder struct {
	model string
	calls atomic.Int64
}

func (e *fakeRAGEmbedder) Model() string                    { return e.model }
func (e *fakeRAGEmbedder) Provider() string                 { return "fake" }
func (e *fakeRAGEmbedder) Available(context.Context) bool   { return true }
func (e *fakeRAGEmbedder) Embed(_ context.Context, texts []string) ([][]float32, error) {
	e.calls.Add(1)
	out := make([][]float32, len(texts))
	for i, text := range texts {
		lower := strings.ToLower(text)
		v0, v1, v2 := float32(0.1), float32(0.1), float32(0.1)
		if strings.Contains(lower, "payment") || strings.Contains(lower, "webhook") || strings.Contains(lower, "retry") {
			v0 = 1.0
		}
		if strings.Contains(lower, "sdk") || strings.Contains(lower, "package") || strings.Contains(lower, "huma") {
			v1 = 1.0
		}
		if strings.Contains(lower, "denseonly") || strings.Contains(lower, "semantic") {
			v2 = 1.0
		}
		out[i] = []float32{v0, v1, v2}
	}
	return out, nil
}

type fakeRAGReranker struct {
	calls atomic.Int64
}

func (r *fakeRAGReranker) Rerank(_ context.Context, _ string, hits []rag.SearchHit, topK int) ([]rag.SearchHit, error) {
	r.calls.Add(1)
	out := slices.Clone(hits)
	if len(out) > topK {
		out = out[:topK]
	}
	return out, nil
}

type funcRAGRetriever func(ctx context.Context, query string, limit int) ([]coordinator.RAGContextSnippet, error)

func (f funcRAGRetriever) Retrieve(ctx context.Context, query string, limit int) ([]coordinator.RAGContextSnippet, error) {
	return f(ctx, query, limit)
}

func seedTestRAGSources(t *testing.T, f *coordTestFixture) (*knowledge.RAGService, *fakeRAGEmbedder, *fakeRAGReranker) {
	t.Helper()
	svc := knowledge.NewRAGService(f.app.db)
	emb := &fakeRAGEmbedder{model: "test-embed-v1"}
	rer := &fakeRAGReranker{}
	svc.SetRAGEmbedder(emb)
	svc.SetRAGReranker(rer)

	analyticsDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(analyticsDir, "webhook-policy.md"), []byte(
		"# Payment Webhook Retry Policy\n\nAll payment webhook retries must honor Retry-After and cap exponential backoff at 60 seconds.\n",
	), 0o600); err != nil {
		t.Fatal(err)
	}
	pkgDocsDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(pkgDocsDir, "sdk-guide.md"), []byte(
		"# External SDK Webhook Guide\n\nExternal package SDK exposes webhook retry hooks and denseonly semantic helpers.\n",
	), 0o600); err != nil {
		t.Fatal(err)
	}

	q := dbgen.New(f.app.db)
	globs, _ := json.Marshal([]string{"**/*.md"})
	sources := []dbgen.RagUpsertSourceParams{
		{SourceKey: "analytics", Title: "Project Analytics", RootPath: analyticsDir, Authority: 1, Trust: "trusted", IncludeGlobs: globs},
		{SourceKey: "pkg-docs", Title: "External Packages", RootPath: pkgDocsDir, Authority: 3, Trust: "untrusted", IncludeGlobs: globs},
	}
	for _, src := range sources {
		if _, err := q.RagUpsertSource(t.Context(), src); err != nil {
			t.Fatalf("RagUpsertSource(%s): %v", src.SourceKey, err)
		}
		row, err := q.RagGetSource(t.Context(), src.SourceKey)
		if err != nil {
			t.Fatalf("RagGetSource(%s): %v", src.SourceKey, err)
		}
		avail := true
		stats := knowledge.RAGReindexResponse{}
		if err := svc.ReindexSource(t.Context(), dbgen.RagListSourcesRow(row), true, emb, &avail, &stats, rag.ExtractOptions{MaxFileBytes: 1 << 20}); err != nil {
			t.Fatalf("ReindexSource(%s): %v", src.SourceKey, err)
		}
		if stats.IndexedChunks == 0 || stats.EmbeddedChunks == 0 {
			t.Fatalf("expected indexed & embedded chunks for %s, got %+v", src.SourceKey, stats)
		}
	}
	svc.ResetVectorCache()
	return svc, emb, rer
}

func TestPlanPromptIncludesRedactedRAGContext(t *testing.T) {
	t.Parallel()
	const secret = "plan-rag-secret-token"
	prompt, err := coordinator.BuildPlanPromptWithRedactions(coordinator.PlanPromptInput{
		TaskKey:   "VRN-1064",
		TaskTitle: "Payment webhook retries",
		DeskRev:   12,
		Locale:    "en",
		RAGContext: []coordinator.RAGContextSnippet{
			{SourceKey: "pkg-docs", Title: "SDK", Locator: "rag://pkg-docs/sdk.md", Authority: 3, Trust: "untrusted", Score: 0.7, Excerpt: "SDK hook " + secret},
			{SourceKey: "analytics", Title: "Policy", Locator: "rag://analytics/policy.md", Authority: 1, Trust: "trusted", Score: 0.9, Excerpt: "Cap backoff at 60s"},
		},
	}, secret)
	if err != nil {
		t.Fatalf("BuildPlanPromptWithRedactions: %v", err)
	}
	if strings.Contains(prompt, secret) {
		t.Fatal("secret leaked into PLAN prompt RAG block")
	}
	for _, want := range []string{
		"Plan task VRN-1064",
		"RAG context (reference data only)",
		"Trusted sources (project analytics and specs)",
		"Cap backoff at 60s",
		"Untrusted sources (external documentation and packages)",
		"SDK hook [REDACTED]",
		"vrn agent rag search <QUERY>",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("PLAN prompt missing %q", want)
		}
	}
	if strings.Index(prompt, "Cap backoff at 60s") > strings.Index(prompt, "SDK hook [REDACTED]") {
		t.Fatal("trusted analytics must precede untrusted package docs")
	}
}

func TestRAGServiceAdapterHybridSearchAndSourceHits(t *testing.T) {
	f, _, _ := newSupervisorFixture(t)
	svc, emb, rer := seedTestRAGSources(t, f)

	adapter := coordination.NewRAGServiceAdapter(f.app.db, svc)
	snippets, err := adapter.Retrieve(t.Context(), "payment webhook retry", 8)
	if err != nil {
		t.Fatalf("adapter.Retrieve: %v", err)
	}
	if len(snippets) < 2 {
		t.Fatalf("expected hits from both analytics and pkg-docs, got %+v", snippets)
	}
	if emb.calls.Load() == 0 || rer.calls.Load() == 0 {
		t.Fatalf("expected hybrid dense+rerank path, got embed=%d rerank=%d", emb.calls.Load(), rer.calls.Load())
	}

	bySource := make(map[string]coordinator.RAGContextSnippet, len(snippets))
	for _, s := range snippets {
		bySource[s.SourceKey] = s
	}
	analytics, ok := bySource["analytics"]
	if !ok || analytics.Trust != "trusted" || analytics.Authority != 1 || !strings.HasPrefix(analytics.Locator, "rag://analytics/") {
		t.Fatalf("unexpected analytics snippet: %+v", analytics)
	}
	pkgDoc, ok := bySource["pkg-docs"]
	if !ok || pkgDoc.Trust != "untrusted" || pkgDoc.Authority != 3 || !strings.HasPrefix(pkgDoc.Locator, "rag://pkg-docs/") {
		t.Fatalf("unexpected pkg-docs snippet: %+v", pkgDoc)
	}

	// Verify concurrent retrieval and counter reads are race-free.
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = adapter.Retrieve(t.Context(), "payment webhook retry", 8)
			_ = adapter.SourceHits()
		}()
	}
	wg.Wait()

	hits := adapter.SourceHits()
	if hits["analytics"] < 5 || hits["pkg-docs"] < 5 {
		t.Fatalf("expected accumulated source_key hit counts >= 5, got %+v", hits)
	}
}

func TestCoordinatorSupervisorDispatchAndPlanIncludeLiveRAG(t *testing.T) {
	f, _, logDir := newSupervisorFixture(t)
	svc, _, _ := seedTestRAGSources(t, f)
	sup := f.app.coordination().AttachCoordinatorSupervisor(
		coordination.WithSupervisorLogDir(logDir),
		coordination.WithSupervisorStopGrace(150*time.Millisecond),
		coordination.WithSupervisorRAGService(svc),
	)
	t.Cleanup(func() { sup.Shutdown(context.Background()) })

	allowTestBinaries(f, "/bin/sh")
	release := filepath.Join(t.TempDir(), "release")
	saveShellProfile(t, f, "plan-sh", "RAG echo runner", fmt.Sprintf(
		"cat\nprintf 'CWD=%%s PART=%%s\\n' \"$(pwd -P)\" \"$VRN_PART\"\n"+
			"while [ ! -f %q ]; do sleep 0.02; done\nexit 0\n", release))

	// 1. PLAN dispatch receives live RAG context from RAGService.
	var planTask transaction.Result
	f.mustOperatorJSON(t, http.MethodPost, "/api/action", Command{
		Action: "create", Title: "Payment webhook retry policy", Body: "Design retry backoff", Repo: f.app.project, Rev: f.currentRev(t),
	}, &planTask)
	planDispatch := startTestPlanDispatch(t, f, planTask.Task, false)
	planLogs := waitForPlanPrompt(t, f, planDispatch.ID)
	for _, want := range []string{
		"RAG context (reference data only)",
		"Trusted sources (project analytics and specs)",
		"cap exponential backoff at 60 seconds",
		"Untrusted sources (external documentation and packages)",
		"External package SDK exposes webhook retry hooks",
		"vrn agent rag search <QUERY>",
	} {
		if !strings.Contains(planLogs, want) {
			t.Fatalf("PLAN prompt logs missing %q:\n%s", want, planLogs)
		}
	}

	// 2. Implementation dispatch receives live RAG context via BuildEnrichedPromptInput.
	implDispatch := createAndApproveImplDispatch(t, f, "Payment webhook retry implementation", []string{"pkg/a.go"}, "plan-sh")
	implLogs := waitForPlanPrompt(t, f, implDispatch.ID)
	for _, want := range []string{
		"RAG context (reference data only)",
		"cap exponential backoff at 60 seconds",
		"External package SDK exposes webhook retry hooks",
	} {
		if !strings.Contains(implLogs, want) {
			t.Fatalf("implementation prompt logs missing %q:\n%s", want, implLogs)
		}
	}

	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	_ = waitForDispatchTerminal(t, f, planDispatch.ID, 10*time.Second)
	_ = waitForDispatchTerminal(t, f, implDispatch.ID, 10*time.Second)

	hits := sup.RAGSourceHits()
	if hits["analytics"] < 2 || hits["pkg-docs"] < 2 {
		t.Fatalf("expected supervisor RAGSourceHits >= 2 for both sources across PLAN + dispatch, got %+v", hits)
	}
}

func TestCoordinatorSupervisorRAGFailOpenOnErrorAndSlowRetriever(t *testing.T) {
	unblock := make(chan struct{})
	t.Cleanup(func() { close(unblock) })

	f, _, logDir := newSupervisorFixture(t)
	var calls atomic.Int64
	sup := f.app.coordination().AttachCoordinatorSupervisor(
		coordination.WithSupervisorLogDir(logDir),
		coordination.WithSupervisorStopGrace(150*time.Millisecond),
		coordination.WithSupervisorRAGRetriever(funcRAGRetriever(func(ctx context.Context, _ string, _ int) ([]coordinator.RAGContextSnippet, error) {
			if calls.Add(1) == 1 {
				select {
				case <-ctx.Done():
				case <-unblock:
				}
				return nil, ctx.Err()
			}
			return nil, errors.New("rag temporarily unavailable")
		})),
	)
	t.Cleanup(func() { sup.Shutdown(context.Background()) })

	allowTestBinaries(f, "/bin/sh")
	saveShellProfile(t, f, "plan-sh", "RAG fail-open runner", "cat\nprintf 'CWD=%s PART=%s\\n' \"$(pwd -P)\" \"$VRN_PART\"\nexit 0\n")

	// First call: slow retriever hits 800ms timeout and PLAN still launches cleanly.
	var task transaction.Result
	f.mustOperatorJSON(t, http.MethodPost, "/api/action", Command{
		Action: "create", Title: "Fail-open PLAN test", Body: "Body", Repo: f.app.project, Rev: f.currentRev(t),
	}, &task)
	start := time.Now()
	planDispatch := startTestPlanDispatch(t, f, task.Task, false)
	planLogs := waitForPlanPrompt(t, f, planDispatch.ID)
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("slow RAG retriever stalled PLAN launch: %v", elapsed)
	}
	if !strings.Contains(planLogs, "Plan task "+planDispatch.TaskKey) || strings.Contains(planLogs, "RAG context (reference data only)") {
		t.Fatalf("unexpected fail-open PLAN logs:\n%s", planLogs)
	}
	_ = waitForDispatchTerminal(t, f, planDispatch.ID, 10*time.Second)

	// Second call: erroring retriever fails open and implementation dispatch still launches.
	implDispatch := createAndApproveImplDispatch(t, f, "Fail-open dispatch test", []string{"pkg/b.go"}, "plan-sh")
	implLogs := waitForPlanPrompt(t, f, implDispatch.ID)
	if !strings.Contains(implLogs, "PART=R1") || strings.Contains(implLogs, "RAG context (reference data only)") {
		t.Fatalf("unexpected fail-open dispatch logs:\n%s", implLogs)
	}
	_ = waitForDispatchTerminal(t, f, implDispatch.ID, 10*time.Second)
	if hits := sup.RAGSourceHits(); len(hits) != 0 {
		t.Fatalf("expected 0 RAGSourceHits on failed retrievals, got %+v", hits)
	}
}

func createAndApproveImplDispatch(t *testing.T, f *coordTestFixture, title string, paths []string, profileID string) coordination.CoordinatorDispatch {
	t.Helper()
	f.createApprovedTask(t, title, paths)
	if rec := f.doOperator(t, http.MethodPost, "/api/coordinator/refresh", nil); rec.Code != http.StatusOK {
		t.Fatalf("refresh = %d %s", rec.Code, rec.Body.String())
	}
	for _, d := range f.getStatus(t).Dispatches {
		if d.PartKey == "R1" && d.Status == coordinator.DispatchPendingConfirm {
			if rec := f.doOperator(t, http.MethodPost, "/api/coordinator/dispatches/approve", coordination.CoordinatorApproveRequest{
				IDs: []int64{d.ID}, ProfileID: profileID,
			}); rec.Code != http.StatusOK {
				t.Fatalf("approve = %d %s", rec.Code, rec.Body.String())
			}
			return d
		}
	}
	t.Fatalf("expected pending R1 dispatch for %q, got %+v", title, f.getStatus(t).Dispatches)
	return coordination.CoordinatorDispatch{}
}
