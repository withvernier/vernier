package rag

import (
	"math"
	"testing"
)

func TestVectorEncodeDecodeAndCosineSimilarity(t *testing.T) {
	orig := []float32{0.5, -0.25, 0.75, 0.0}
	raw := EncodeVector(orig)
	got, err := DecodeVector(raw)
	if err != nil {
		t.Fatalf("DecodeVector failed: %v", err)
	}
	if len(got) != len(orig) {
		t.Fatalf("length mismatch: %d != %d", len(got), len(orig))
	}
	for i := range orig {
		if got[i] != orig[i] {
			t.Fatalf("index %d: got %v want %v", i, got[i], orig[i])
		}
	}
	if sim := CosineSimilarity(orig, got); math.Abs(sim-1.0) > 1e-6 {
		t.Fatalf("expected self cosine similarity 1.0, got %v", sim)
	}
	if sim := CosineSimilarity([]float32{1, 0}, []float32{0, 1}); math.Abs(sim) > 1e-6 {
		t.Fatalf("expected orthogonal cosine similarity 0.0, got %v", sim)
	}
	if _, err := DecodeVector([]byte{1, 2, 3}); err == nil {
		t.Fatal("expected error for malformed byte length")
	}
}

func TestFuseRRFPrioritizesActiveSpecAndHybridConsensus(t *testing.T) {
	active := RankedCandidate{
		Chunk:       DocChunk{Path: "openspec/specs/context-sources/spec.md", DocTier: TierActiveSpec, ChunkIndex: 0},
		LexicalRank: 1,
		VectorRank:  2,
	}
	archive := RankedCandidate{
		Chunk:       DocChunk{Path: "openspec/changes/archive/old/spec.md", DocTier: TierArchive, ChunkIndex: 0},
		LexicalRank: 1,
		VectorRank:  1,
	}
	semanticOnly := RankedCandidate{
		Chunk:      DocChunk{Path: "docs/adr/ADR-0010.md", DocTier: TierADR, ChunkIndex: 0},
		VectorRank: 1,
	}

	fused := FuseHybridRRF([]RankedCandidate{archive, semanticOnly, active}, 8)
	if len(fused) != 3 {
		t.Fatalf("expected 3 fused results, got %d", len(fused))
	}
	if fused[0].Chunk.Path != active.Chunk.Path {
		t.Fatalf("expected active spec to rank first over archive, got %q (scores: active=%v archive=%v)",
			fused[0].Chunk.Path, active.FusedScore, archive.FusedScore)
	}
	if fused[1].Chunk.Path != archive.Chunk.Path {
		t.Fatalf("expected dual-signal archive second over single-signal ADR, got %q", fused[1].Chunk.Path)
	}
}

func TestRankUnicodeTrigramsMatchesCyrillicTypos(t *testing.T) {
	chunks := []DocChunk{
		{Path: "openspec/specs/worktree-git/spec.md", Title: "Слияние", Body: "Бесконтактное слияние ветки."},
		{Path: "docs/other.md", Title: "Прочее", Body: "Совсем другой текст про почту."},
	}
	got := RankUnicodeTrigrams(chunks, "бесконтакное", 5)
	if len(got) != 1 || got[0].Chunk.Path != chunks[0].Path {
		t.Fatalf("expected Cyrillic typo match on first chunk, got %+v", got)
	}
}

func TestRankUnicodeTrigramsAvoidsStemmedSingleWordFalsePositive(t *testing.T) {
	chunks := []DocChunk{
		{
			Path:  "openspec/specs/worktree-git/spec.md",
			Title: "worktree-git",
			Body:  "Бесконтактное слияние ветки после проверки.",
		},
		{
			Path:  "openspec/specs/ui/spec.md",
			Title: "ui",
			Body:  "Проверка версткй на мобильном экране.",
		},
	}

	got := RankUnicodeTrigrams(chunks, "проверка вёрстки", 5)
	if len(got) != 1 || got[0].Chunk.Path != chunks[1].Path {
		t.Fatalf("expected only typo layout chunk to match without false positive on inflected single word, got %+v", got)
	}

	onlyUnrelated := RankUnicodeTrigrams(chunks[:1], "проверка вёрстки", 5)
	if len(onlyUnrelated) != 0 {
		t.Fatalf("expected no trigram match for single inflected word in two-word query, got %+v", onlyUnrelated)
	}
}
