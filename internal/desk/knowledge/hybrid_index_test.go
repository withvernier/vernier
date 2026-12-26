package knowledge

import (
	"cmp"
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"sync"
	"testing"

	"vernier/internal/rag"
)

func TestHybridBranchAndLexicalPattern(t *testing.T) {
	for in, want := range map[string]string{" refs/heads/feat/search ": "feat/search", "refs/tags/v1": "refs/tags/v1", "main": "main", "": ""} {
		if got := NormalizeSearchBranch(in); got != want {
			t.Errorf("branch %q normalized to %q, want %q", in, got, want)
		}
	}
	if got := escapeLikePattern("a%_b"); got != "a\\%\\_b" {
		t.Errorf("LIKE wildcard not escaped: %q", got)
	}
}

func TestHybridIndexHNSWRankingAndCacheReuse(t *testing.T) {
	idx := &HybridIndex{}
	chunks := []rag.DocChunk{
		{Path: "docs/a.md", ChunkIndex: 1, URI: "vernier://resources/git/proj/docs/a.md", ContentSHA256: "tie-a1"},
		{Path: "docs/a.md", ChunkIndex: 0, URI: "vernier://resources/git/proj/docs/a.md", ContentSHA256: "tie-a0"},
		{Path: "docs/best.md", ChunkIndex: 0, URI: "vernier://resources/git/proj/docs/best.md", ContentSHA256: "best"},
		{Path: "docs/mid.md", ChunkIndex: 0, URI: "vernier://resources/git/proj/docs/mid.md", ContentSHA256: "mid"},
		{Path: "docs/low.md", ChunkIndex: 0, URI: "vernier://resources/git/proj/docs/low.md", ContentSHA256: "low"},
		{Path: "docs/missing.md", ChunkIndex: 0, URI: "vernier://resources/git/proj/docs/missing.md", ContentSHA256: "missing"},
	}
	vecs := map[string][]float32{
		"best":   {1, 0, 0, 0},
		"tie-a0": {0.8, 0.6, 0, 0},
		"tie-a1": {0.8, 0.6, 0, 0},
		"mid":    {0.5, 0.8660254, 0, 0},
		"low":    {0.10, 0.995, 0, 0}, // cosine ~0.10 < hybridMinCosine (0.15)
	}

	key := hybridVectorKey{repoKey: "proj", branch: "main", sha: "sha-1", modelID: "ollama:model-v1"}
	got := idx.rankHybridVectors(key, chunks, vecs, []float32{1, 0, 0, 0}, 10)
	if len(got) != 4 {
		t.Fatalf("got %d candidates, want 4: %+v", len(got), got)
	}
	wantOrder := []struct {
		path string
		idx  int
		sim  float64
	}{
		{"docs/best.md", 0, 1.0},
		{"docs/a.md", 0, 0.8},
		{"docs/a.md", 1, 0.8},
		{"docs/mid.md", 0, 0.5},
	}
	for i, w := range wantOrder {
		if got[i].Chunk.Path != w.path || got[i].Chunk.ChunkIndex != w.idx || got[i].VectorRank != i+1 || math.Abs(got[i].VectorScore-w.sim) > 1e-4 {
			t.Fatalf("candidate %d = %+v, want path=%s idx=%d rank=%d sim=%.2f", i, got[i], w.path, w.idx, i+1, w.sim)
		}
	}
	if idx.vecBuilds != 1 {
		t.Fatalf("vecBuilds = %d, want 1", idx.vecBuilds)
	}

	// Second search with the same snapshot must reuse cached HNSW index.
	if got2 := idx.rankHybridVectors(key, chunks, vecs, []float32{0.99, 0.1, 0, 0}, 2); len(got2) != 2 || got2[0].Chunk.Path != "docs/best.md" {
		t.Fatalf("unexpected cached search results: %+v", got2)
	}
	if idx.vecBuilds != 1 {
		t.Fatalf("expected HNSW cache reuse, vecBuilds = %d, want 1", idx.vecBuilds)
	}

	// Switching embedding model rebuilds the index and evicts the old model for the same repo/branch.
	vecsV2 := map[string][]float32{
		"mid":  {1, 0, 0, 0},
		"best": {0, 1, 0, 0},
	}
	keyV2 := hybridVectorKey{repoKey: "proj", branch: "main", sha: "sha-1", modelID: "ollama:model-v2"}
	gotV2 := idx.rankHybridVectors(keyV2, chunks, vecsV2, []float32{1, 0, 0, 0}, 5)
	if len(gotV2) != 1 || gotV2[0].Chunk.Path != "docs/mid.md" {
		t.Fatalf("model switch returned stale results: %+v", gotV2)
	}
	if idx.vecBuilds != 2 || len(idx.vecCache) != 1 {
		t.Fatalf("expected rebuild and eviction on model switch: builds=%d cacheLen=%d", idx.vecBuilds, len(idx.vecCache))
	}
}

func TestHybridIndexHNSWGraphRecallAndCacheReuse(t *testing.T) {
	const (
		numChunks   = 256
		dims        = 32
		numClusters = 8
		topK        = 10
	)
	rng := rand.New(rand.NewPCG(101, 202))
	centroids := make([][]float32, numClusters)
	for c := range numClusters {
		v := make([]float32, dims)
		for d := range dims {
			v[d] = float32(rng.NormFloat64())
		}
		centroids[c] = rag.Normalize(v)
	}

	chunks := make([]rag.DocChunk, numChunks)
	vecs := make(map[string][]float32, numChunks)
	for i := range numChunks {
		hash := fmt.Sprintf("hash-%04d", i)
		chunks[i] = rag.DocChunk{
			Path: fmt.Sprintf("docs/doc-%04d.md", i), ChunkIndex: 0,
			URI: fmt.Sprintf("vernier://resources/git/proj/docs/doc-%04d.md", i), ContentSHA256: hash,
		}
		center := centroids[i%numClusters]
		v := make([]float32, dims)
		for d := range dims {
			v[d] = center[d] + float32(rng.NormFloat64()*0.22)
		}
		vecs[hash] = rag.Normalize(v)
	}

	idx := &HybridIndex{}
	key := hybridVectorKey{repoKey: "proj", branch: "main", sha: "sha-graph", modelID: "ollama:bge-m3"}
	var recallSum float64
	const numQueries = 16
	for q := range numQueries {
		center := centroids[q%numClusters]
		qVec := make([]float32, dims)
		for d := range dims {
			qVec[d] = center[d] + float32(rng.NormFloat64()*0.18)
		}
		rag.Normalize(qVec)

		got := idx.rankHybridVectors(key, chunks, vecs, qVec, topK)
		for i, c := range got {
			if c.VectorScore < hybridMinCosine || c.VectorRank != i+1 {
				t.Fatalf("query %d candidate %d violated contract: %+v", q, i, c)
			}
		}

		// Exact cosine ground truth on the same chunks.
		var exact []rag.RankedCandidate
		for _, c := range chunks {
			sim := rag.CosineSimilarity(qVec, vecs[c.ContentSHA256])
			if sim >= hybridMinCosine {
				exact = append(exact, rag.RankedCandidate{Chunk: c, VectorScore: sim})
			}
		}
		slices.SortFunc(exact, func(a, b rag.RankedCandidate) int {
			return cmp.Or(cmp.Compare(b.VectorScore, a.VectorScore), cmp.Compare(a.Chunk.Path, b.Chunk.Path), cmp.Compare(a.Chunk.ChunkIndex, b.Chunk.ChunkIndex))
		})
		if len(exact) > topK {
			exact = exact[:topK]
		}
		want := make(map[string]struct{}, len(exact))
		for _, e := range exact {
			want[e.Chunk.Path] = struct{}{}
		}
		matched := 0
		for _, g := range got {
			if _, ok := want[g.Chunk.Path]; ok {
				matched++
			}
		}
		recallSum += float64(matched) / float64(max(1, len(exact)))
	}

	avgRecall := recallSum / numQueries
	if avgRecall < 0.90 {
		t.Fatalf("HybridIndex HNSW recall@%d = %.4f, want >= 0.90", topK, avgRecall)
	}
	if idx.vecBuilds != 1 {
		t.Fatalf("expected single HNSW build across %d queries, got %d", numQueries, idx.vecBuilds)
	}
}

func TestHybridIndexProjectIsolationAndInvalidation(t *testing.T) {
	idx := &HybridIndex{}
	chunksA := []rag.DocChunk{
		{Path: "docs/spec.md", ChunkIndex: 0, URI: "vernier://resources/git/proj-a/docs/spec.md", Body: "project A primary", ContentSHA256: "ha-0"},
		{Path: "docs/secret.md", ChunkIndex: 0, URI: "vernier://resources/git/proj-a/docs/secret.md", Body: "project A revocable", ContentSHA256: "ha-1"},
	}
	vecsA := map[string][]float32{"ha-0": {0.8, 0.6}, "ha-1": {1, 0}}

	// Project B intentionally reuses the exact same Path and ChunkIndex as Project A.
	chunksB := []rag.DocChunk{
		{Path: "docs/spec.md", ChunkIndex: 0, URI: "vernier://resources/git/proj-b/docs/spec.md", Body: "project B primary", ContentSHA256: "hb-0"},
	}
	vecsB := map[string][]float32{"hb-0": {1, 0}}

	keyA := hybridVectorKey{repoKey: "proj-a", branch: "main", sha: "sha-shared", modelID: "ollama:bge-m3"}
	keyB := hybridVectorKey{repoKey: "proj-b", branch: "main", sha: "sha-shared", modelID: "ollama:bge-m3"}

	gotA := idx.rankHybridVectors(keyA, chunksA, vecsA, []float32{1, 0}, 5)
	gotB := idx.rankHybridVectors(keyB, chunksB, vecsB, []float32{1, 0}, 5)
	if len(gotA) != 2 || gotA[0].Chunk.URI != "vernier://resources/git/proj-a/docs/secret.md" {
		t.Fatalf("unexpected project A results: %+v", gotA)
	}
	if len(gotB) != 1 || gotB[0].Chunk.URI != "vernier://resources/git/proj-b/docs/spec.md" {
		t.Fatalf("unexpected project B results: %+v", gotB)
	}
	if len(idx.vecCache) != 2 {
		t.Fatalf("expected isolated cache entries for both projects, got %d", len(idx.vecCache))
	}

	// Revoking/removing a document from project A excludes stale hits immediately.
	gotAfterRevoke := idx.rankHybridVectors(keyA, chunksA[:1], vecsA, []float32{1, 0}, 5)
	if len(gotAfterRevoke) != 1 || gotAfterRevoke[0].Chunk.Path != "docs/spec.md" {
		t.Fatalf("revoked document leaked into search results: %+v", gotAfterRevoke)
	}

	// Invalidating project A branch keeps project B cached.
	idx.InvalidateVectorCache("proj-a", "refs/heads/main")
	if _, ok := idx.vecCache[keyA]; ok {
		t.Fatal("expected project A snapshot to be invalidated")
	}
	if _, ok := idx.vecCache[keyB]; !ok {
		t.Fatal("expected project B snapshot to remain cached")
	}

	// Global invalidation clears remaining entries.
	idx.InvalidateVectorCache("", "")
	if len(idx.vecCache) != 0 {
		t.Fatalf("expected empty cache after global invalidation, got %d", len(idx.vecCache))
	}
}

func TestHybridIndexHNSWConcurrentSearchAndInvalidation(t *testing.T) {
	idx := &HybridIndex{}
	chunks := []rag.DocChunk{
		{Path: "docs/target.md", ChunkIndex: 0, URI: "vernier://resources/git/proj/docs/target.md", ContentSHA256: "target"},
		{Path: "docs/other.md", ChunkIndex: 0, URI: "vernier://resources/git/proj/docs/other.md", ContentSHA256: "other"},
	}
	vecs := map[string][]float32{"target": {1, 0, 0}, "other": {0, 1, 0}}
	key := hybridVectorKey{repoKey: "proj", branch: "main", sha: "sha-1", modelID: "ollama:bge-m3"}

	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for range 40 {
				hits := idx.rankHybridVectors(key, chunks, vecs, []float32{1, 0, 0}, 2)
				if len(hits) != 1 || hits[0].Chunk.Path != "docs/target.md" {
					t.Errorf("inconsistent concurrent search hits: %+v", hits)
					return
				}
			}
		})
	}
	wg.Go(func() {
		for range 20 {
			idx.InvalidateVectorCache("proj", "main")
		}
	})
	wg.Wait()
	finalHits := idx.rankHybridVectors(key, chunks, vecs, []float32{1, 0, 0}, 2)
	if len(finalHits) != 1 || finalHits[0].Chunk.Path != "docs/target.md" || finalHits[0].VectorRank != 1 {
		t.Fatalf("unexpected final hits after concurrent invalidation: %+v", finalHits)
	}
	if idx.vecBuilds < 1 {
		t.Fatalf("expected at least 1 HNSW build, got %d", idx.vecBuilds)
	}
}
