package knowledge

import (
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"vernier/internal/rag"
)

func TestHybridHitsFuseByChunkAndPreserveLexicalRanks(t *testing.T) {
	first := rag.DocChunk{Path: "a", URI: "doc/a", ChunkIndex: 0, Body: "first"}
	second := rag.DocChunk{Path: "a", URI: "doc/a", ChunkIndex: 1, Body: "second"}
	other := rag.DocChunk{Path: "b", URI: "doc/b", ChunkIndex: 0, Body: "other"}
	third := rag.DocChunk{Path: "c", URI: "doc/c", ChunkIndex: 0, Body: "third"}
	duplicate := first
	duplicate.Body = "duplicate"
	candidates := HybridCandidates{
		Lexical: []rag.RankedCandidate{{Chunk: first, LexicalRank: 1}},
		Trigrams: []rag.RankedCandidate{
			{Chunk: duplicate, LexicalRank: 7},
			{Chunk: second, LexicalRank: 8},
			{Chunk: second, LexicalRank: 9},
			{Chunk: third, LexicalRank: 10},
		},
		Vectors: []rag.RankedCandidate{
			{Chunk: second, VectorRank: 1},
			{Chunk: other, VectorRank: 2},
			{Chunk: duplicate, VectorRank: 3},
		},
	}
	// The first two chunks share a path, while first and other share an
	// index. Only an exact path/index match can contribute a second rank.
	want := rag.FuseHybridRRF([]rag.RankedCandidate{
		{Chunk: first, LexicalRank: 1, VectorRank: 3},
		{Chunk: second, LexicalRank: 2, VectorRank: 1},
		{Chunk: other, VectorRank: 2},
		{Chunk: third, LexicalRank: 3},
	}, 4)
	hits := candidates.Hits("query", 8, 2)
	if len(hits) != len(want) {
		t.Fatalf("got %d hits, want %d: %+v", len(hits), len(want), hits)
	}
	for i, hit := range hits {
		if hit.URI != want[i].Chunk.URI || hit.Score != want[i].FusedScore || hit.Abstract != want[i].Chunk.Body {
			t.Errorf("hit %d: got %+v, want %+v", i, hit, want[i])
		}
	}
	if candidates.Trigrams[1].LexicalRank != 8 || candidates.Lexical[0].VectorRank != 0 {
		t.Fatal("fusion changed the input rankings")
	}
}

func TestHybridHitsFillLimitAfterPerURICap(t *testing.T) {
	var candidates HybridCandidates
	for i, uri := range []string{"a", "a", "a", "b", "", "", "c"} {
		candidates.Lexical = append(candidates.Lexical, rag.RankedCandidate{
			Chunk:       rag.DocChunk{Path: uri, URI: uri, ChunkIndex: i, Body: "body"},
			LexicalRank: i + 1,
		})
	}
	for _, tc := range []struct {
		limit, perURI int
		want          []string
	}{
		{3, 2, []string{"a", "a", "b"}},
		{5, 1, []string{"a", "b", "", "", "c"}},
		{3, 0, []string{"a", "a", "a"}},
		{0, 1, []string{}},
	} {
		hits := candidates.Hits("query", tc.limit, tc.perURI)
		var got []string
		for _, hit := range hits {
			got = append(got, hit.URI)
		}
		if hits == nil || !slices.Equal(got, tc.want) {
			t.Errorf("limit=%d perURI=%d: got %v, want %v", tc.limit, tc.perURI, got, tc.want)
		}
	}
}

func TestHybridSnippetPreservesScenarioAndUnicode(t *testing.T) {
	chunk := rag.DocChunk{
		Path: "docs/check.md",
		Body: "---\r\nprivate: hidden\r\n---\r\n# Check\r\n- **WHEN** opened\r\n- **THEN** ready\r\n- Test: TestReadiness",
	}
	hits := (HybridCandidates{Lexical: []rag.RankedCandidate{{Chunk: chunk, LexicalRank: 1}}}).Hits("TestReadiness", 1, 1)
	if len(hits) != 1 || hits[0].Abstract != "- **WHEN** opened - **THEN** ready - Test: TestReadiness" {
		t.Fatalf("unexpected scenario snippet: %+v", hits)
	}
	if got := countSnippetMatches("Отчёты и таблицы", snippetQueryTerms("ОТЧЕТ отчет таблица")); got != 2 {
		t.Fatalf("normalized match count: got %d, want 2", got)
	}
	long := strings.Repeat("ж", maxChunkSnippetRunes+1)
	snippet := buildInformativeChunkSnippet(rag.DocChunk{Body: long}, "ж")
	if !utf8.ValidString(snippet) || utf8.RuneCountInString(snippet) != maxChunkSnippetRunes || !strings.HasSuffix(snippet, "…") {
		t.Fatalf("invalid truncated snippet: %q", snippet)
	}
}
