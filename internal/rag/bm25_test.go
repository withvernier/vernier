package rag_test

import (
	"fmt"
	"strings"
	"sync"
	"testing"

	"vernier/internal/rag"
)

func TestBM25RankingLatinAndCyrillic(t *testing.T) {
	files := map[string]string{
		"openspec/specs/context-sources/spec.md": `# context-sources Specification

### Requirement: Отказоустойчивый поиск с circuit breaker и локальным Okapi BM25 fallback
При недоступности OpenViking поиск переключается на локальный Okapi BM25 с пометкой degraded: true.
`,
		"docs/adr/ADR-0004-inbox-recovery.md": `---
status: accepted
---
# ADR-0004: Восстановление входящих писем и inbox recovery

Документ описывает восстановление почтового ящика и сохранность закреплённых источников.
`,
		"docs/adr/ADR-0005-versioned-contracts.md": `---
status: accepted
---
# ADR-0005: Версионированные контракты OpenSpec

Спецификации и ADR образуют единый версионируемый каталог знаний.
`,
		"openspec/architecture.yaml": `system:
  id: vernier
  name: Vernier
components:
  - id: viking
    name: OpenViking search client
`,
	}

	scope := "viking://resources/git/demo/"
	idx := rag.NewBM25IndexFromFiles(files, scope, "abc1234")
	if idx.Len() != 4 {
		t.Fatalf("Len() = %d, want 4", idx.Len())
	}

	// Cyrillic + Latin query should rank context-sources first.
	hits := idx.Search("отказоустойчивый поиск Okapi BM25 degraded", 8)
	if len(hits) == 0 {
		t.Fatal("expected BM25 matches")
	}
	if hits[0].URI != scope+"openspec/specs/context-sources/spec.md" {
		t.Fatalf("top hit = %+v, want context-sources spec", hits[0])
	}
	if hits[0].Version != "abc1234" || hits[0].Score <= 0 || hits[0].Abstract == "" {
		t.Fatalf("incomplete hit metadata: %+v", hits[0])
	}

	// ADR query with Cyrillic 'е'/'ё' normalization.
	adrHits := idx.Search("восстановление закрепленных источников ADR-0004", 8)
	if len(adrHits) == 0 || adrHits[0].URI != scope+"docs/adr/ADR-0004-inbox-recovery.md" {
		t.Fatalf("expected ADR-0004 as top hit, got %+v", adrHits)
	}

	// Non-matching query returns empty hits without error.
	none := idx.Search("квантовая телепортация несуществующий термин", 8)
	if len(none) != 0 {
		t.Fatalf("expected no hits, got %+v", none)
	}
}

func TestSearchBM25DiagnosticsAndTruncation(t *testing.T) {
	files := map[string]string{}
	for i := range 12 {
		files[fmt.Sprintf("openspec/specs/cap-%02d/spec.md", i)] = fmt.Sprintf("# Cap %02d\n\nОбщее ключевое слово governance и деталь %d.\n", i, i)
	}
	idx := rag.NewBM25IndexFromFiles(files, "viking://resources/git/demo/", "sha1")

	res, err := rag.SearchBM25(idx, "viking://resources/git/demo/", rag.BackendOpenViking, "governance", "OpenViking недоступен.")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.Degraded || res.Mode != rag.ModeBM25Fallback || res.Status != rag.StatusOK {
		t.Fatalf("unexpected diagnostics: %+v", res)
	}
	if len(res.Hits) != 8 || res.Truncated != 4 {
		t.Fatalf("expected 8 hits and 4 truncated, got len=%d truncated=%d", len(res.Hits), res.Truncated)
	}
	if !strings.Contains(res.Limitation, "degraded") || !strings.Contains(res.Reason, "OpenViking недоступен") {
		t.Fatalf("missing degradation diagnostics: reason=%q limitation=%q", res.Reason, res.Limitation)
	}

	// Empty index returns StatusIndexUnavailable + Degraded=true.
	emptyIdx := rag.NewBM25Index(nil)
	emptyRes, emptyErr := rag.SearchBM25(emptyIdx, "viking://resources/git/demo/", rag.BackendLocalBM25, "governance", "")
	if emptyErr == nil || !emptyRes.Degraded || emptyRes.Status != rag.StatusIndexUnavailable {
		t.Fatalf("unexpected empty index result: res=%+v err=%v", emptyRes, emptyErr)
	}
}

func TestBM25RussianStemMatchesInflection(t *testing.T) {
	idx := rag.NewBM25IndexFromFiles(map[string]string{
		"docs/adr/ADR-0007.md": "# ADR-0007\n\nБесконтактное слияние веток через merge-tree.\n",
	}, "viking://resources/git/demo/", "v1")
	hits := idx.Search("слияния", 8)
	if len(hits) == 0 || !strings.Contains(hits[0].URI, "ADR-0007") {
		t.Fatalf("expected stemmed match for слияния, got %+v", hits)
	}
}

func TestBM25ConcurrentReadsAndUpdates(t *testing.T) {
	idx := rag.NewBM25IndexFromFiles(map[string]string{
		"openspec/specs/a/spec.md": "# Spec A\n\nCircuit breaker protection.\n",
	}, "viking://resources/git/demo/", "v1")

	var wg sync.WaitGroup
	for i := range 12 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := range 40 {
				if id%4 == 0 && j%5 == 0 {
					idx.UpdateFromFiles(map[string]string{
						"openspec/specs/a/spec.md": fmt.Sprintf("# Spec A %d\n\nCircuit breaker and BM25 fallback.\n", j),
						"docs/adr/ADR-0004.md":     "# ADR-0004\n\nInbox recovery.\n",
					}, "viking://resources/git/demo/", fmt.Sprintf("v-%d-%d", id, j))
				} else {
					_ = idx.Search("circuit breaker fallback", 8)
					_ = idx.Len()
				}
			}
		}(i)
	}
	wg.Wait()
	if idx.Len() != 2 {
		t.Fatalf("expected 2 indexed docs after concurrent updates, got %d", idx.Len())
	}
	if hits := idx.Search("circuit breaker fallback", 8); len(hits) == 0 {
		t.Fatal("expected at least one BM25 hit after concurrent updates")
	}
}

func TestBM25SnippetPrefersSubstantiveContentOverBareHeading(t *testing.T) {
	t.Run("prefers matching non-heading line over heading with equal or more term hits", func(t *testing.T) {
		idx := rag.NewBM25IndexFromFiles(map[string]string{
			"docs/smart-context.md": `---
status: accepted
---
# Умный контекст

Контекст подбирает релевантные спецификации и ADR для активной части задачи без лишнего шума.
`,
		}, "viking://resources/git/demo/", "v1")

		hits := idx.Search("умный контекст", 8)
		if len(hits) != 1 {
			t.Fatalf("expected 1 hit, got %+v", hits)
		}
		if strings.HasPrefix(hits[0].Abstract, "#") {
			t.Fatalf("snippet must not be a bare Markdown heading, got %q", hits[0].Abstract)
		}
		if !strings.Contains(hits[0].Abstract, "подбирает релевантные спецификации") {
			t.Fatalf("expected substantive content line in snippet, got %q", hits[0].Abstract)
		}
	})

	t.Run("heading-only match pulls following substantive content line", func(t *testing.T) {
		idx := rag.NewBM25IndexFromFiles(map[string]string{
			"docs/smart-context.md": `# Умный контекст

Модуль собирает спецификации и архитектурные решения для текущей стадии работы.
`,
		}, "viking://resources/git/demo/", "v1")

		hits := idx.Search("умный контекст", 8)
		if len(hits) != 1 {
			t.Fatalf("expected 1 hit, got %+v", hits)
		}
		if strings.TrimSpace(hits[0].Abstract) == "# Умный контекст" || strings.HasPrefix(hits[0].Abstract, "#") {
			t.Fatalf("snippet must include substantive context instead of bare heading, got %q", hits[0].Abstract)
		}
		if !strings.Contains(hits[0].Abstract, "Умный контекст") || !strings.Contains(hits[0].Abstract, "Модуль собирает спецификации") {
			t.Fatalf("expected heading plus adjacent content line, got %q", hits[0].Abstract)
		}
	})

	t.Run("path-only match skips YAML frontmatter and bare headings", func(t *testing.T) {
		idx := rag.NewBM25IndexFromFiles(map[string]string{
			"docs/adr/ADR-0099-telemetry-budget.md": `---
status: accepted
---
# ADR-0099

Ограничивает размер телеметрии до 64 КиБ на вызов.
`,
		}, "viking://resources/git/demo/", "v1")

		hits := idx.Search("telemetry budget", 8)
		if len(hits) != 1 {
			t.Fatalf("expected 1 hit, got %+v", hits)
		}
		if !strings.Contains(hits[0].Abstract, "Ограничивает размер телеметрии") {
			t.Fatalf("expected first substantive content line, got %q", hits[0].Abstract)
		}
	})

	t.Run("heading-only document falls back cleanly without empty snippet", func(t *testing.T) {
		idx := rag.NewBM25IndexFromFiles(map[string]string{
			"docs/stub.md": "# Только заголовок\n",
		}, "viking://resources/git/demo/", "v1")

		hits := idx.Search("заголовок", 8)
		if len(hits) != 1 || hits[0].Abstract == "" {
			t.Fatalf("expected non-empty fallback snippet, got %+v", hits)
		}
	})
}

func TestBM25DeterministicL0L1StorageAndExplicitOverride(t *testing.T) {
	body := `---
status: accepted
---
# ADR-0019: OpenViking Browse

` + "```go\nfunc secretCodeBlock() {}\n```" + `

Первое содержательное предложение описывает безопасную навигацию по viking://.

## Детали реализации

Ограничивает обход дерева и фильтрует 1-hop связи по scope.
Вторая строка раздела с подробностями.
Третья строка должна быть отброшена из компактного L1.
`
	uri := "viking://resources/git/demo/docs/adr/ADR-0019.md"
	idx := rag.NewBM25IndexFromFiles(map[string]string{
		"docs/adr/ADR-0019.md": body,
	}, "viking://resources/git/demo/", "v1")

	doc, ok := idx.Get(uri)
	if !ok {
		t.Fatalf("expected stored document for %s", uri)
	}
	if doc.Abstract == "" || !strings.Contains(doc.Abstract, "безопасную навигацию") || strings.Contains(doc.Abstract, "secretCodeBlock") || strings.Contains(doc.Abstract, "status: accepted") {
		t.Fatalf("unexpected deterministic L0 Abstract: %q", doc.Abstract)
	}
	if doc.Overview == "" || !strings.Contains(doc.Overview, "# ADR-0019") || !strings.Contains(doc.Overview, "## Детали реализации") || strings.Contains(doc.Overview, "secretCodeBlock") || strings.Contains(doc.Overview, "Третья строка") {
		t.Fatalf("unexpected deterministic L1 Overview: %q", doc.Overview)
	}

	// Deterministic across repeated builds.
	idx2 := rag.NewBM25IndexFromFiles(map[string]string{
		"docs/adr/ADR-0019.md": body,
	}, "viking://resources/git/demo/", "v1")
	doc2, ok2 := idx2.Get("docs/adr/ADR-0019.md")
	if !ok2 || doc2.Abstract != doc.Abstract || doc2.Overview != doc.Overview {
		t.Fatalf("expected deterministic L0/L1 across builds: %+v vs %+v", doc, doc2)
	}

	// Explicit L0/L1 without raw L2 Body is preserved and searchable.
	explicitIdx := rag.NewBM25Index([]rag.BM25Document{
		{
			Path:     "openspec/specs/browse/spec.md",
			URI:      "viking://resources/git/demo/openspec/specs/browse/spec.md",
			Title:    "browse spec",
			Abstract: "Явный L0 абстракт для локального индекса.",
			Overview: "Явный L1 обзор со связями и деревом.",
			Version:  "v2",
		},
	})
	explicitDoc, ok := explicitIdx.Get("viking://resources/git/demo/openspec/specs/browse/spec.md")
	if !ok || explicitDoc.Abstract != "Явный L0 абстракт для локального индекса." || explicitDoc.Overview != "Явный L1 обзор со связями и деревом." {
		t.Fatalf("explicit L0/L1 not preserved: %+v", explicitDoc)
	}
	hits := explicitIdx.Search("связями деревом", 8)
	if len(hits) != 1 || hits[0].Abstract != explicitDoc.Abstract || hits[0].Digest == "" {
		t.Fatalf("expected L0/L1-only document to be searchable with Abstract fallback, got %+v", hits)
	}
}
