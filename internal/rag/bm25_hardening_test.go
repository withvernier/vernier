package rag_test

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"pgregory.net/rapid"

	"vernier/internal/rag"
)

func TestBM25CyrillicYoEquivalenceDirectionsAndCase(t *testing.T) {
	t.Parallel()

	const scope = "vernier://resources/local/"

	cases := []struct {
		name     string
		docBody  string
		queries  []string
		wantWord string
	}{
		{
			name:     "document with lowercase and capitalized yo matched by queries with ye and yo",
			docBody:  "---\nstatus: deprecated\n---\n# ADR-0001: План\nОтчёт за год по расчётам.\n",
			queries:  []string{"отчет", "отчёт", "ОТЧЕТ", "ОТЧЁТ", "Отчет", "Отчёт", "отче\u0308т", "ОТЧЕ\u0308Т"},
			wantWord: "Отчёт",
		},
		{
			name:     "document with ye matched by queries with yo in both cases",
			docBody:  "# Годовой отчет\nПодробный отчет и расчеты за квартал.\n",
			queries:  []string{"отчёт", "отчет", "ОТЧЁТ", "ОТЧЕТ", "отче\u0308т"},
			wantWord: "отчет",
		},
		{
			name:     "plural inflection with ye matched identically by yo query",
			docBody:  "# Годовой отчет\nПодробный отчет и расчеты за квартал.\n",
			queries:  []string{"расчёты", "расчеты", "РАСЧЁТЫ", "РАСЧЕТЫ", "расче\u0308ты"},
			wantWord: "расчеты",
		},
		{
			name:     "mixed query combining ye and yo words matches symmetrically",
			docBody:  "# Ёлка и зелёный отчёт\nЧёрный список закреплённых расчётов.\n",
			queries:  []string{"елка зеленый отчет черный закрепленных расчетов", "ёлка зелёный отчёт чёрный закреплённых расчётов", "ЕЛКА зелёный ОТЧЕТ чёрный закрепленных расчётов"},
			wantWord: "Чёрный",
		},
		{
			name:     "decomposed NFD yo in document matches precomposed yo and ye queries",
			docBody:  "# План\nОтче\u0308т за годовой период.\n",
			queries:  []string{"отчет", "отчёт", "ОТЧЕТ", "ОТЧЁТ", "отче\u0308т"},
			wantWord: "Отче\u0308т",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			idx := rag.NewBM25IndexFromFiles(map[string]string{
				"docs/adr/ADR-0001-report.md": tc.docBody,
			}, scope, "v1")

			var baseHits []rag.Hit
			for i, q := range tc.queries {
				hits := idx.Search(q, 8)
				if len(hits) != 1 {
					t.Fatalf("query %q: got %d hits, want 1 (%+v)", q, len(hits), hits)
				}
				if hits[0].Score <= 0 {
					t.Fatalf("query %q: expected positive BM25 score, got %v", q, hits[0].Score)
				}
				if !strings.Contains(hits[0].Abstract, tc.wantWord) {
					t.Fatalf("query %q: snippet %q does not contain %q", q, hits[0].Abstract, tc.wantWord)
				}
				if i == 0 {
					baseHits = hits
					continue
				}
				if hits[0].URI != baseHits[0].URI || hits[0].Score != baseHits[0].Score || hits[0].Abstract != baseHits[0].Abstract {
					t.Fatalf("query %q diverged from %q:\ngot:  %+v\nwant: %+v", q, tc.queries[0], hits[0], baseHits[0])
				}
			}
		})
	}
}

func TestFoldCyrillicYoAndAbstractTitlePrefixDeduplication(t *testing.T) {
	t.Parallel()

	if got := rag.FoldCyrillicYo("Ёлка и Отчёт и ОТЧЕ\u0308Т"); got != "елка и отчет и отчет" {
		t.Fatalf("FoldCyrillicYo returned %q, want %q", got, "елка и отчет и отчет")
	}

	idx := rag.NewBM25IndexFromFiles(map[string]string{
		"docs/report.md": "# Отчёт\nОтчет содержит итоговые показатели.\n",
	}, "vernier://resources/local/", "v1")

	doc, ok := idx.Get("docs/report.md")
	if !ok {
		t.Fatal("expected stored document")
	}
	if strings.Contains(doc.Abstract, " — ") {
		t.Fatalf("expected title prefix deduplication across yo/ye, got %q", doc.Abstract)
	}
	if !strings.Contains(doc.Abstract, "Отчет содержит итоговые показатели.") {
		t.Fatalf("unexpected abstract: %q", doc.Abstract)
	}
}

type bm25SummaryCase struct {
	name           string
	body           string
	wantTitle      string
	wantAbstract   string
	wantOverview   string
	forbidInOutput []string
}

func runBM25SummaryCases(t *testing.T, cases []bm25SummaryCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			idx := rag.NewBM25IndexFromFiles(map[string]string{
				"docs/sample.md": tc.body,
			}, "vernier://resources/local/", "v1")

			doc, ok := idx.Get("docs/sample.md")
			if !ok {
				t.Fatal("expected indexed document")
			}
			if doc.Title != tc.wantTitle {
				t.Fatalf("Title = %q, want %q", doc.Title, tc.wantTitle)
			}
			if doc.Abstract != tc.wantAbstract {
				t.Fatalf("Abstract = %q, want %q", doc.Abstract, tc.wantAbstract)
			}
			if doc.Overview != tc.wantOverview {
				t.Fatalf("Overview = %q, want %q", doc.Overview, tc.wantOverview)
			}
			for _, bad := range tc.forbidInOutput {
				if strings.Contains(doc.Abstract, bad) || strings.Contains(doc.Overview, bad) {
					t.Fatalf("forbidden token %q leaked into summary: abstract=%q overview=%q", bad, doc.Abstract, doc.Overview)
				}
			}
		})
	}
}

func TestBM25SummaryAnnotationWithNestedAndCrossFences(t *testing.T) {
	t.Parallel()

	runBM25SummaryCases(t, []bm25SummaryCase{
		{
			name:           "shorter tilde line inside four-tilde fence does not invert annotation",
			body:           "# Lake\n~~~~md\n~~~\nInside example\n~~~~\nOutside example\n",
			wantTitle:      "Lake",
			wantAbstract:   "Lake — Outside example",
			wantOverview:   "# Lake\nOutside example",
			forbidInOutput: []string{"Inside example", "~~~"},
		},
		{
			name:           "shorter backtick line inside four-backtick fence does not invert annotation",
			body:           "# River\n````markdown\n```go\nInside backtick code\n```\n````\nOutside backtick prose\n",
			wantTitle:      "River",
			wantAbstract:   "River — Outside backtick prose",
			wantOverview:   "# River\nOutside backtick prose",
			forbidInOutput: []string{"Inside backtick code"},
		},
		{
			name:           "cross-delimiter tilde inside backtick fence and backticks inside tilde fence",
			body:           "# Bridge\n```md\n~~~\nInside ticks\n~~~\n```\n~~~~\n```\nInside tildes\n```\n~~~~\nVisible summary line\n",
			wantTitle:      "Bridge",
			wantAbstract:   "Bridge — Visible summary line",
			wantOverview:   "# Bridge\nVisible summary line",
			forbidInOutput: []string{"Inside ticks", "Inside tildes"},
		},
		{
			name:           "closing fence with info string or four-space indent does not close outer fence",
			body:           "# Fence Rules\n~~~~md\n~~~~ not-a-close\n    ~~~~\nStill inside fence\n  ~~~~\nOutside after valid indented close\n",
			wantTitle:      "Fence Rules",
			wantAbstract:   "Fence Rules — Outside after valid indented close",
			wantOverview:   "# Fence Rules\nOutside after valid indented close",
			forbidInOutput: []string{"not-a-close", "Still inside fence"},
		},
		{
			name:           "unclosed top-level fence suppresses trailing code without leaking",
			body:           "# Unclosed\n~~~~md\n~~~\nHidden inside unclosed fence\n",
			wantTitle:      "Unclosed",
			wantAbstract:   "Unclosed",
			wantOverview:   "# Unclosed",
			forbidInOutput: []string{"Hidden inside unclosed fence"},
		},
		{
			name:           "frontmatter followed by nested tilde fence preserves real summary",
			body:           "---\nstatus: accepted\ntitle: ignored\n---\n# ADR-0099\n~~~~yaml\n~~~\nsecret_in_fence: true\n~~~~\nActual decision text.\n",
			wantTitle:      "ADR-0099",
			wantAbstract:   "ADR-0099 — Actual decision text.",
			wantOverview:   "# ADR-0099\nActual decision text.",
			forbidInOutput: []string{"status: accepted", "secret_in_fence"},
		},
	})
}

func TestBM25SummaryAnnotationWithIndentedContainersAndTitles(t *testing.T) {
	t.Parallel()

	runBM25SummaryCases(t, []bm25SummaryCase{
		{
			name:           "indented tilde line is an indented code block and does not swallow following prose",
			body:           "# Harbor\n\n    ~~~\n    Indented code line\n\nOutside after indented block\n",
			wantTitle:      "Harbor",
			wantAbstract:   "Harbor — Outside after indented block",
			wantOverview:   "# Harbor\nOutside after indented block",
			forbidInOutput: []string{"Indented code line", "~~~"},
		},
		{
			name:           "tab-indented code block is excluded from summary",
			body:           "# Pier\n\n\t# Fake Tab Heading\n\tTab code payload\n\nReal summary paragraph\n",
			wantTitle:      "Pier",
			wantAbstract:   "Pier — Real summary paragraph",
			wantOverview:   "# Pier\nReal summary paragraph",
			forbidInOutput: []string{"Fake Tab Heading", "Tab code payload"},
		},
		{
			name:           "inline backtick code span at line start does not open a fenced block",
			body:           "# Inline\n```inline code```\nFollowing prose stays visible\n",
			wantTitle:      "Inline",
			wantAbstract:   "Inline — ```inline code```",
			wantOverview:   "# Inline\n```inline code```\nFollowing prose stays visible",
			forbidInOutput: nil,
		},
		{
			name:           "unclosed fence inside blockquote ends with the blockquote",
			body:           "# Quoted\n> ~~~~md\n> ~~~\n> Inside quoted code\n\nOutside after blockquote\n",
			wantTitle:      "Quoted",
			wantAbstract:   "Quoted — Outside after blockquote",
			wantOverview:   "# Quoted\nOutside after blockquote",
			forbidInOutput: []string{"Inside quoted code"},
		},
		{
			name:           "fenced code block inside list item is excluded while prose remains",
			body:           "# List Doc\n- Step overview\n  ~~~~sh\n  ~~~\n  Inside list fence\n  ~~~~\nAfter list prose\n",
			wantTitle:      "List Doc",
			wantAbstract:   "List Doc — - Step overview",
			wantOverview:   "# List Doc\n- Step overview\nAfter list prose",
			forbidInOutput: []string{"Inside list fence"},
		},
		{
			name:           "heading inside fenced code block is ignored when extracting document title",
			body:           "~~~sh\n# Fake Shell Comment Title\n~~~\n# Real Document Guide\nGuide body line\n",
			wantTitle:      "Real Document Guide",
			wantAbstract:   "Real Document Guide — Guide body line",
			wantOverview:   "# Real Document Guide\nGuide body line",
			forbidInOutput: []string{"Fake Shell Comment Title"},
		},
	})
}

func TestBM25ConcurrentASTAndYoSearchSafety(t *testing.T) {
	t.Parallel()

	docs := map[string]string{
		"docs/a.md": "# Отчёт\n~~~~md\n~~~\nHidden code\n~~~~\nОтчёт за период.\n",
		"docs/b.md": "# План\n```sh\n# Fake\n```\nРасчет показателей.\n",
	}
	idx := rag.NewBM25IndexFromFiles(docs, "vernier://resources/local/", "v1")

	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for j := range 25 {
				if worker%2 == 0 && j%5 == 0 {
					idx.UpdateFromFiles(docs, "vernier://resources/local/", fmt.Sprintf("v-%d-%d", worker, j))
					continue
				}
				h1 := idx.Search("отчет", 5)
				h2 := idx.Search("отчёт", 5)
				if len(h1) != len(h2) || len(h1) == 0 || h1[0].Score != h2[0].Score {
					t.Errorf("concurrent yo/ye search mismatch: %+v vs %+v", h1, h2)
				}
			}
		}(i)
	}
	wg.Wait()
}

func mutateCyrillicYo(s string, bits []bool, useNFD bool) string {
	var b strings.Builder
	b.Grow(len(s))
	bitIdx := 0
	for _, r := range s {
		switch r {
		case 'е', 'ё':
			pickYo := bitIdx < len(bits) && bits[bitIdx]
			bitIdx++
			if !pickYo {
				b.WriteRune('е')
			} else if useNFD {
				b.WriteString("е\u0308")
			} else {
				b.WriteRune('ё')
			}
		case 'Е', 'Ё':
			pickYo := bitIdx < len(bits) && bits[bitIdx]
			bitIdx++
			if !pickYo {
				b.WriteRune('Е')
			} else if useNFD {
				b.WriteString("Е\u0308")
			} else {
				b.WriteRune('Ё')
			}
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func TestBM25PropertyCyrillicYoEquivalence(t *testing.T) {
	t.Parallel()

	vocab := []string{
		"отчёт", "расчёт", "ёлка", "зелёный", "чёрный",
		"закреплённый", "объём", "перекрёсток", "приёмка", "счётчик",
		"версия", "каталог", "поиск", "индекс",
	}

	rapid.Check(t, func(rt *rapid.T) {
		docCount := rapid.IntRange(1, 5).Draw(rt, "docCount")
		files := make(map[string]string, docCount)
		for d := range docCount {
			wordCount := rapid.IntRange(2, 8).Draw(rt, fmt.Sprintf("doc_%d_words", d))
			words := make([]string, wordCount)
			for i := range wordCount {
				base := rapid.SampledFrom(vocab).Draw(rt, fmt.Sprintf("doc_%d_w_%d", d, i))
				bits := rapid.SliceOfN(rapid.Bool(), 1, 4).Draw(rt, fmt.Sprintf("doc_%d_bits_%d", d, i))
				nfd := rapid.Bool().Draw(rt, fmt.Sprintf("doc_%d_nfd_%d", d, i))
				words[i] = mutateCyrillicYo(base, bits, nfd)
			}
			files[fmt.Sprintf("docs/doc-%d.md", d)] = fmt.Sprintf("# Документ %d\n\n%s.\n", d, strings.Join(words, " "))
		}

		idx := rag.NewBM25IndexFromFiles(files, "vernier://resources/local/", "v1")

		qLen := rapid.IntRange(1, 4).Draw(rt, "queryLen")
		baseTerms := make([]string, qLen)
		for i := range qLen {
			baseTerms[i] = rapid.SampledFrom(vocab).Draw(rt, fmt.Sprintf("q_%d", i))
		}
		baseQuery := strings.Join(baseTerms, " ")

		allYe := mutateCyrillicYo(baseQuery, make([]bool, 16), false)
		allYoBits := slices.Repeat([]bool{true}, 16)
		allYo := mutateCyrillicYo(baseQuery, allYoBits, false)
		mixedBits := rapid.SliceOfN(rapid.Bool(), 1, 16).Draw(rt, "mixedBits")
		useNFD := rapid.Bool().Draw(rt, "queryNFD")
		mixed := mutateCyrillicYo(baseQuery, mixedBits, useNFD)

		hitsYe := idx.Search(allYe, 10)
		hitsYo := idx.Search(allYo, 10)
		hitsMixed := idx.Search(mixed, 10)

		for _, other := range [][]rag.Hit{hitsYo, hitsMixed} {
			if len(hitsYe) != len(other) {
				rt.Fatalf("hit count mismatch for query %q: ye=%d other=%d", baseQuery, len(hitsYe), len(other))
			}
			for i := range hitsYe {
				if hitsYe[i].URI != other[i].URI || hitsYe[i].Score != other[i].Score || hitsYe[i].Abstract != other[i].Abstract {
					rt.Fatalf("hit[%d] mismatch for query %q:\nye:    %+v\nother: %+v", i, baseQuery, hitsYe[i], other[i])
				}
			}
		}
	})
}

func TestBM25PropertyNestedCodeFenceNeverInvertsSummary(t *testing.T) {
	t.Parallel()

	rapid.Check(t, func(rt *rapid.T) {
		useTilde := rapid.Bool().Draw(rt, "useTilde")
		outerChar := "`"
		otherChar := "~"
		if useTilde {
			outerChar = "~"
			otherChar = "`"
		}
		outerLen := rapid.IntRange(4, 7).Draw(rt, "outerLen")
		innerLen := rapid.IntRange(3, outerLen-1).Draw(rt, "innerLen")
		innerCount := rapid.IntRange(1, 3).Draw(rt, "innerCount")
		infoLang := rapid.SampledFrom([]string{"", "md", "markdown", "sh", "yaml"}).Draw(rt, "infoLang")
		openIndent := strings.Repeat(" ", rapid.IntRange(0, 3).Draw(rt, "openIndent"))
		closeIndent := strings.Repeat(" ", rapid.IntRange(0, 3).Draw(rt, "closeIndent"))

		outerOpen := openIndent + strings.Repeat(outerChar, outerLen) + infoLang
		outerClose := closeIndent + strings.Repeat(outerChar, outerLen)

		insideToken := "INSIDE_CODE_SENTINEL"
		fakeHeading := "FAKE_HEADING_INSIDE_CODE"
		outsideToken := "OUTSIDE_PROSE_SENTINEL"
		realTitle := "Real Document Title"

		var sb strings.Builder
		sb.WriteString("# " + realTitle + "\n")
		sb.WriteString(outerOpen + "\n")
		for i := range innerCount {
			if rapid.Bool().Draw(rt, fmt.Sprintf("cross_%d", i)) {
				sb.WriteString(strings.Repeat(otherChar, rapid.IntRange(3, outerLen+2).Draw(rt, fmt.Sprintf("cross_len_%d", i))) + "\n")
			} else {
				sb.WriteString(strings.Repeat(outerChar, innerLen) + "\n")
			}
			sb.WriteString("# " + fakeHeading + "\n")
			sb.WriteString(fmt.Sprintf("%s_%d\n", insideToken, i))
		}
		sb.WriteString(outerClose + "\n")
		sb.WriteString(outsideToken + "\n")

		idx := rag.NewBM25IndexFromFiles(map[string]string{
			"docs/prop.md": sb.String(),
		}, "vernier://resources/local/", "v1")

		doc, ok := idx.Get("docs/prop.md")
		if !ok {
			rt.Fatal("expected indexed document")
		}
		if doc.Title != realTitle {
			rt.Fatalf("Title = %q, want %q for doc:\n%s", doc.Title, realTitle, sb.String())
		}
		if strings.Contains(doc.Abstract, insideToken) || strings.Contains(doc.Overview, insideToken) {
			rt.Fatalf("code fence inverted annotation; inside sentinel leaked into abstract=%q overview=%q\ndoc:\n%s", doc.Abstract, doc.Overview, sb.String())
		}
		if strings.Contains(doc.Abstract, fakeHeading) || strings.Contains(doc.Overview, fakeHeading) {
			rt.Fatalf("fake heading inside code leaked into abstract=%q overview=%q\ndoc:\n%s", doc.Abstract, doc.Overview, sb.String())
		}
		if !strings.Contains(doc.Abstract, outsideToken) || !strings.Contains(doc.Overview, outsideToken) {
			rt.Fatalf("outside prose missing from summary: abstract=%q overview=%q\ndoc:\n%s", doc.Abstract, doc.Overview, sb.String())
		}
	})
}
