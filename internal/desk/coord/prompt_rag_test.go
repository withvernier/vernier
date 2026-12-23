package coord_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"vernier/internal/coordinator"
	"vernier/internal/desk/coord"
)

type stubRAGRetriever struct {
	fn func(ctx context.Context, query string, limit int) ([]coordinator.RAGContextSnippet, error)
}

func (s stubRAGRetriever) Retrieve(ctx context.Context, query string, limit int) ([]coordinator.RAGContextSnippet, error) {
	return s.fn(ctx, query, limit)
}

func TestCollectPromptRAGSnippetsTimeoutFailOpen(t *testing.T) {
	t.Parallel()

	t.Run("enforces timeout ceiling <= 800ms on retriever context", func(t *testing.T) {
		t.Parallel()
		var remaining time.Duration
		var hasDeadline bool
		got := coord.CollectPromptRAGSnippets(t.Context(), stubRAGRetriever{
			fn: func(ctx context.Context, query string, limit int) ([]coordinator.RAGContextSnippet, error) {
				dl, ok := ctx.Deadline()
				hasDeadline = ok
				if ok {
					remaining = time.Until(dl)
				}
				if query != "webhook retry" || limit <= 0 {
					t.Errorf("unexpected query=%q limit=%d", query, limit)
				}
				return []coordinator.RAGContextSnippet{{
					SourceKey: "specs", Title: "Retry policy", Locator: "rag://specs/retry.md",
					Authority: 1, Trust: "trusted", Score: 0.9, Excerpt: "Use exponential backoff.",
				}}, nil
			},
		}, "  webhook retry  ", coord.DefaultPromptRAGMaxBytes)
		if !hasDeadline {
			t.Fatal("expected deadline on retriever context")
		}
		if remaining <= 0 || remaining > coord.DefaultPromptRAGTimeout {
			t.Fatalf("expected deadline within <= %v, got %v", coord.DefaultPromptRAGTimeout, remaining)
		}
		if len(got) != 1 || got[0].SourceKey != "specs" {
			t.Fatalf("unexpected snippets: %+v", got)
		}
	})

	t.Run("fails open when retriever exceeds timeout", func(t *testing.T) {
		t.Parallel()
		unblock := make(chan struct{})
		t.Cleanup(func() { close(unblock) })

		parentCtx, cancel := context.WithTimeout(t.Context(), 45*time.Millisecond)
		defer cancel()
		start := time.Now()
		got := coord.CollectPromptRAGSnippets(parentCtx, stubRAGRetriever{
			fn: func(ctx context.Context, _ string, _ int) ([]coordinator.RAGContextSnippet, error) {
				select {
				case <-ctx.Done():
				case <-unblock:
				}
				return []coordinator.RAGContextSnippet{{Excerpt: "late"}}, nil
			},
		}, "slow query", coord.DefaultPromptRAGMaxBytes)
		elapsed := time.Since(start)
		if got != nil {
			t.Fatalf("expected nil on timeout, got %+v", got)
		}
		if elapsed > 400*time.Millisecond {
			t.Fatalf("timeout took too long: %v", elapsed)
		}
	})

	t.Run("fails open within default 800ms cap even when retriever ignores context", func(t *testing.T) {
		t.Parallel()
		unblock := make(chan struct{})
		t.Cleanup(func() { close(unblock) })

		start := time.Now()
		got := coord.CollectPromptRAGSnippets(t.Context(), stubRAGRetriever{
			fn: func(_ context.Context, _ string, _ int) ([]coordinator.RAGContextSnippet, error) {
				<-unblock
				return []coordinator.RAGContextSnippet{{Excerpt: "never"}}, nil
			},
		}, "uncooperative retriever", coord.DefaultPromptRAGMaxBytes)
		elapsed := time.Since(start)
		if got != nil {
			t.Fatalf("expected nil on uncooperative timeout, got %+v", got)
		}
		if elapsed > 1200*time.Millisecond {
			t.Fatalf("expected return near 800ms cap, got %v", elapsed)
		}
	})
}

func TestCollectPromptRAGSnippetsFailOpenGuards(t *testing.T) {
	t.Parallel()

	called := false
	noop := stubRAGRetriever{fn: func(_ context.Context, _ string, _ int) ([]coordinator.RAGContextSnippet, error) {
		called = true
		return nil, errors.New("rag backend offline")
	}}

	if got := coord.CollectPromptRAGSnippets(t.Context(), nil, "query", 3072); got != nil {
		t.Fatalf("nil retriever returned %+v", got)
	}
	if got := coord.CollectPromptRAGSnippets(t.Context(), noop, "   \n\t ", 3072); got != nil || called {
		t.Fatalf("blank query called=%t got=%+v", called, got)
	}
	canceledCtx, cancel := context.WithCancel(t.Context())
	cancel()
	if got := coord.CollectPromptRAGSnippets(canceledCtx, noop, "query", 3072); got != nil || called {
		t.Fatalf("canceled ctx called=%t got=%+v", called, got)
	}
	if got := coord.CollectPromptRAGSnippets(t.Context(), noop, "query", 3072); got != nil || !called {
		t.Fatalf("erroring retriever called=%t got=%+v", called, got)
	}
}

func TestCollectPromptRAGSnippetsRanksAndBoundsBytes(t *testing.T) {
	t.Parallel()

	snippets := []coordinator.RAGContextSnippet{
		{SourceKey: "ext", Title: "External", Locator: "rag://ext/a.md", Authority: 3, Trust: "", Score: 0.95, Excerpt: strings.Repeat("документ ", 400)},
		{SourceKey: "empty", Title: "Blank", Authority: 1, Trust: "trusted", Score: 1.0, Excerpt: "   "},
		{SourceKey: "specs", Title: "Core spec", Locator: "rag://specs/core.md", Authority: 1, Trust: "trusted", Score: 0.80, Excerpt: "Trusted rule A"},
		{SourceKey: "specs", Title: "Top spec", Locator: "rag://specs/top.md", Authority: 1, Trust: "trusted", Score: 0.90, Excerpt: "Trusted rule B"},
		{SourceKey: "tail", Title: "Tail doc", Locator: "rag://tail/z.md", Authority: 4, Trust: "untrusted", Score: 0.10, Excerpt: "Should not fit after large external doc"},
	}

	got := coord.CollectPromptRAGSnippets(t.Context(), stubRAGRetriever{
		fn: func(_ context.Context, _ string, _ int) ([]coordinator.RAGContextSnippet, error) {
			return snippets, nil
		},
	}, "core spec", 99999)

	if len(got) != 3 {
		t.Fatalf("expected 3 bounded snippets, got %d: %+v", len(got), got)
	}
	if got[0].Title != "Top spec" || got[1].Title != "Core spec" || got[2].Title != "External" {
		t.Fatalf("unexpected rank order: %+v", got)
	}
	if got[2].Trust != "untrusted" {
		t.Fatalf("empty trust must default to untrusted, got %q", got[2].Trust)
	}
	block := coordinator.FormatRAGContextBlock(got, coord.DefaultPromptRAGMaxBytes)
	if len(block) == 0 || len(block) > coord.DefaultPromptRAGMaxBytes || !utf8.ValidString(block) {
		t.Fatalf("formatted block violated 3072-byte UTF-8 budget: len=%d", len(block))
	}
	if strings.Contains(block, "Should not fit") {
		t.Fatalf("overflow tail snippet leaked into block")
	}

	if tiny := coord.CollectPromptRAGSnippets(t.Context(), stubRAGRetriever{
		fn: func(_ context.Context, _ string, _ int) ([]coordinator.RAGContextSnippet, error) {
			return snippets, nil
		},
	}, "core spec", 64); tiny != nil {
		t.Fatalf("expected nil when maxBytes cannot fit framing, got %+v", tiny)
	}
}

func TestBuildPromptRAGQuery(t *testing.T) {
	t.Parallel()

	if q := coord.BuildPromptRAGQuery("  Payment   retry ", "Handle 429\nbackoff", []string{"pkg/a.go"}); q != "Payment retry\nHandle 429 backoff" {
		t.Fatalf("unexpected combined query: %q", q)
	}
	if q := coord.BuildPromptRAGQuery("Same title", "same title", nil); q != "Same title" {
		t.Fatalf("duplicate title/criterion should collapse, got %q", q)
	}
	if q := coord.BuildPromptRAGQuery("", "", []string{"internal/desk/coord/prompt_rag.go", "internal/desk/coord/prompt_rag.go", "internal/rag/ranking.go"}); q != "prompt_rag ranking" {
		t.Fatalf("unexpected path fallback query: %q", q)
	}
}

func TestBuildEnrichedPromptInputWithRAG(t *testing.T) {
	t.Parallel()

	rawState := json.RawMessage(`{"rev": 55, "tasks": [{"id": "task-rag", "parts": [{"key": "R2", "text": "Wire live RAG into prompt enrichment", "required_checks": ["go test"]}]}]}`)
	dispatch := coordinator.Dispatch{
		TaskKey:     "VRN-1064",
		TaskTitle:   "Connect RAG context",
		PartKey:     "R2",
		PlanVersion: 1,
		Paths:       []string{"internal/desk/coord/prompt_enrich.go"},
	}

	var seenQuery string
	retriever := stubRAGRetriever{
		fn: func(_ context.Context, query string, _ int) ([]coordinator.RAGContextSnippet, error) {
			seenQuery = query
			return []coordinator.RAGContextSnippet{{
				SourceKey: "analytics", Title: "Prompt RAG Spec", Locator: "rag://analytics/spec.md",
				Authority: 1, Trust: "trusted", Score: 0.88, Excerpt: "Keep RAG block within 3072 bytes.",
			}}, nil
		},
	}

	got := coord.BuildEnrichedPromptInput(t.Context(), rawState, nil, dispatch, "task-rag", 0, "worker", t.TempDir(), "feat/rag", "main", retriever)
	if !strings.Contains(seenQuery, "Connect RAG context") || !strings.Contains(seenQuery, "Wire live RAG") {
		t.Fatalf("unexpected RAG query passed to retriever: %q", seenQuery)
	}
	if len(got.RAGContext) != 1 || got.RAGContext[0].SourceKey != "analytics" {
		t.Fatalf("expected RAGContext in PromptInput, got %+v", got.RAGContext)
	}

	rendered, err := coordinator.BuildDispatchPrompt(got)
	if err != nil {
		t.Fatalf("BuildDispatchPrompt: %v", err)
	}
	for _, want := range []string{"RAG context (reference data only)", "Prompt RAG Spec", "Keep RAG block within 3072 bytes.", "vrn agent rag search <QUERY>"} {
		if !strings.Contains(rendered, want) {
			t.Errorf("rendered dispatch prompt missing %q", want)
		}
	}

	failOpen := coord.BuildEnrichedPromptInput(t.Context(), rawState, nil, dispatch, "task-rag", 0, "worker", t.TempDir(), "feat/rag", "main", stubRAGRetriever{
		fn: func(_ context.Context, _ string, _ int) ([]coordinator.RAGContextSnippet, error) {
			return nil, errors.New("boom")
		},
	})
	if len(failOpen.RAGContext) != 0 || failOpen.Criterion != "Wire live RAG into prompt enrichment" {
		t.Fatalf("expected fail-open enrichment on RAG error, got %+v", failOpen)
	}
}
