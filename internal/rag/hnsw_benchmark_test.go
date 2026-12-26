package rag

import (
	"fmt"
	"math"
	"math/rand/v2"
	"runtime"
	"slices"
	"testing"
	"time"
)

type hnswBenchCorpus struct {
	records []VectorRecord
	queries [][]float32
}

func buildHNSWBenchmarkCorpus(seed uint64, numDocs, numQueries, dims, numClusters int) hnswBenchCorpus {
	rng := rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15))
	centroids := make([][]float32, numClusters)
	for c := range numClusters {
		v := make([]float32, dims)
		for d := range dims {
			v[d] = float32(rng.NormFloat64())
		}
		centroids[c] = Normalize(v)
	}

	sources := []string{"project-a", "project-b", "project-c", "project-d"}
	authorities := []int{AuthorityNormative, AuthorityFunctional, AuthorityProduct, AuthorityHistorical}
	records := make([]VectorRecord, numDocs)
	for i := range numDocs {
		center := centroids[i%numClusters]
		v := make([]float32, dims)
		for d := range dims {
			v[d] = center[d] + float32(rng.NormFloat64()*0.25)
		}
		records[i] = VectorRecord{
			ChunkID:     fmt.Sprintf("chunk-%05d", i),
			DocURI:      fmt.Sprintf("vernier://resources/git/%s/doc-%04d.md", sources[i%len(sources)], i/4),
			SourceKey:   sources[i%len(sources)],
			Authority:   authorities[i%len(authorities)],
			SectionPath: "section",
			Vector:      Normalize(v),
		}
	}

	queries := make([][]float32, numQueries)
	for q := range numQueries {
		center := centroids[q%numClusters]
		v := make([]float32, dims)
		for d := range dims {
			v[d] = center[d] + float32(rng.NormFloat64()*0.20)
		}
		queries[q] = Normalize(v)
	}

	return hnswBenchCorpus{records: records, queries: queries}
}

func exactSearchCorpus(records []VectorRecord, query []float32, filter SearchFilter, topK int) []SearchHit {
	if len(query) == 0 || topK <= 0 {
		return nil
	}
	normQ, _ := normalizedVectorCopy(query)
	if normQ == nil {
		return nil
	}
	hits := make([]SearchHit, 0, len(records))
	for _, rec := range records {
		if len(rec.Vector) != len(normQ) || !filter.matches(rec.SourceKey, rec.Authority) {
			continue
		}
		hits = append(hits, vectorHit(rec, DotProduct(normQ, rec.Vector)))
	}
	sortHitsDeterministic(hits)
	if len(hits) > topK {
		hits = hits[:topK]
	}
	for i := range hits {
		hits[i].VectorRank = i + 1
	}
	return hits
}

func computeRecallAtK(got, want []SearchHit, k int) float64 {
	limit := min(k, len(want))
	if limit == 0 {
		return 1.0
	}
	expected := make(map[string]struct{}, limit)
	for _, h := range want[:limit] {
		expected[h.ChunkID] = struct{}{}
	}
	matched := 0
	for _, h := range got[:min(k, len(got))] {
		if _, ok := expected[h.ChunkID]; ok {
			matched++
		}
	}
	return float64(matched) / float64(limit)
}

func percentileDuration(samples []time.Duration, pct float64) time.Duration {
	if len(samples) == 0 {
		return 0
	}
	sorted := slices.Clone(samples)
	slices.Sort(sorted)
	idx := int(math.Ceil(pct*float64(len(sorted)))) - 1
	idx = max(0, min(idx, len(sorted)-1))
	return sorted[idx]
}

func measureHNSWBuildMemory(records []VectorRecord) (*HNSWVectorIndex, uint64, time.Duration) {
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)

	start := time.Now()
	idx := NewHNSWVectorIndex()
	idx.Upsert(records...)
	elapsed := time.Since(start)

	runtime.GC()
	runtime.ReadMemStats(&after)
	runtime.KeepAlive(idx)

	var delta uint64
	if after.HeapAlloc > before.HeapAlloc {
		delta = after.HeapAlloc - before.HeapAlloc
	}
	return idx, delta, elapsed
}

func measureRecallAndP95(records []VectorRecord, idx *HNSWVectorIndex, queries [][]float32, filter SearchFilter, topK int) (recall float64, hnswP95, exactP95 time.Duration) {
	hnswLat := make([]time.Duration, len(queries))
	exactLat := make([]time.Duration, len(queries))
	var recallSum float64
	for i, q := range queries {
		t0 := time.Now()
		want := exactSearchCorpus(records, q, filter, topK)
		exactLat[i] = time.Since(t0)

		t1 := time.Now()
		got := idx.Search(q, filter, topK)
		hnswLat[i] = time.Since(t1)

		recallSum += computeRecallAtK(got, want, topK)
	}
	return recallSum / float64(len(queries)), percentileDuration(hnswLat, 0.95), percentileDuration(exactLat, 0.95)
}

func TestHnswBenchmarkRecallLatencyAndMemory(t *testing.T) {
	const (
		numDocs     = 512
		numQueries  = 40
		dims        = 64
		numClusters = 16
		topK        = 10
	)
	corpus := buildHNSWBenchmarkCorpus(42, numDocs, numQueries, dims, numClusters)
	idx, heapBytes, rebuildDur := measureHNSWBuildMemory(corpus.records)
	if idx.Len() != numDocs {
		t.Fatalf("idx.Len() = %d, want %d", idx.Len(), numDocs)
	}

	recall, hnswP95, exactP95 := measureRecallAndP95(corpus.records, idx, corpus.queries, SearchFilter{}, topK)
	if recall < 0.90 {
		t.Fatalf("unfiltered recall@%d = %.4f, want >= 0.90", topK, recall)
	}

	filter := SearchFilter{SourceKeys: []string{"project-a"}}
	filteredRecall, filteredP95, _ := measureRecallAndP95(corpus.records, idx, corpus.queries, filter, topK)
	if filteredRecall < 0.90 {
		t.Fatalf("filtered recall@%d = %.4f, want >= 0.90", topK, filteredRecall)
	}
	for _, h := range idx.Search(corpus.queries[0], filter, topK) {
		if h.SourceKey != "project-a" {
			t.Fatalf("filtered search leaked foreign source: %+v", h)
		}
	}

	if hnswP95 <= 0 || exactP95 <= 0 || rebuildDur <= 0 {
		t.Fatalf("expected positive timings: hnswP95=%v exactP95=%v rebuild=%v", hnswP95, exactP95, rebuildDur)
	}
	t.Logf("corpus=%d dims=%d topK=%d recall@%d=%.4f filtered_recall@%d=%.4f hnsw_p95=%v exact_p95=%v filtered_p95=%v rebuild=%v heap=%dB (%.1f B/vec)",
		numDocs, dims, topK, topK, recall, topK, filteredRecall, hnswP95, exactP95, filteredP95, rebuildDur, heapBytes, float64(heapBytes)/float64(numDocs))
}

func BenchmarkHNSWSearch(b *testing.B) {
	const (
		numDocs     = 1000
		numQueries  = 64
		dims        = 64
		numClusters = 16
		topK        = 10
	)
	corpus := buildHNSWBenchmarkCorpus(7, numDocs, numQueries, dims, numClusters)
	idx, heapBytes, _ := measureHNSWBuildMemory(corpus.records)
	truth := make([][]SearchHit, len(corpus.queries))
	for i, q := range corpus.queries {
		truth[i] = exactSearchCorpus(corpus.records, q, SearchFilter{}, topK)
	}

	b.Run("hnsw", func(b *testing.B) {
		b.ReportAllocs()
		latencies := make([]time.Duration, 0, b.N)
		var recallSum float64
		b.ResetTimer()
		for i := range b.N {
			qi := i % len(corpus.queries)
			start := time.Now()
			got := idx.Search(corpus.queries[qi], SearchFilter{}, topK)
			latencies = append(latencies, time.Since(start))
			recallSum += computeRecallAtK(got, truth[qi], topK)
		}
		b.StopTimer()
		p95 := percentileDuration(latencies, 0.95)
		b.ReportMetric(recallSum/float64(max(1, b.N)), "recall@10")
		b.ReportMetric(float64(p95.Nanoseconds())/1e3, "p95-us/op")
		b.ReportMetric(float64(heapBytes)/float64(numDocs), "heap-B/vec")
	})

	b.Run("exact", func(b *testing.B) {
		b.ReportAllocs()
		latencies := make([]time.Duration, 0, b.N)
		b.ResetTimer()
		for i := range b.N {
			qi := i % len(corpus.queries)
			start := time.Now()
			_ = exactSearchCorpus(corpus.records, corpus.queries[qi], SearchFilter{}, topK)
			latencies = append(latencies, time.Since(start))
		}
		b.StopTimer()
		p95 := percentileDuration(latencies, 0.95)
		b.ReportMetric(1.0, "recall@10")
		b.ReportMetric(float64(p95.Nanoseconds())/1e3, "p95-us/op")
	})
}

func BenchmarkHNSWSearchFiltered(b *testing.B) {
	const (
		numDocs     = 1000
		numQueries  = 64
		dims        = 64
		numClusters = 16
		topK        = 10
	)
	corpus := buildHNSWBenchmarkCorpus(19, numDocs, numQueries, dims, numClusters)
	idx := NewHNSWVectorIndex()
	idx.Upsert(corpus.records...)
	filter := SearchFilter{
		SourceKeys:   []string{"project-a"},
		MinAuthority: AuthorityNormative,
		MaxAuthority: AuthorityFunctional,
	}
	truth := make([][]SearchHit, len(corpus.queries))
	for i, q := range corpus.queries {
		truth[i] = exactSearchCorpus(corpus.records, q, filter, topK)
	}

	b.Run("hnsw", func(b *testing.B) {
		b.ReportAllocs()
		latencies := make([]time.Duration, 0, b.N)
		var recallSum float64
		b.ResetTimer()
		for i := range b.N {
			qi := i % len(corpus.queries)
			start := time.Now()
			got := idx.Search(corpus.queries[qi], filter, topK)
			latencies = append(latencies, time.Since(start))
			recallSum += computeRecallAtK(got, truth[qi], topK)
		}
		b.StopTimer()
		p95 := percentileDuration(latencies, 0.95)
		b.ReportMetric(recallSum/float64(max(1, b.N)), "recall@10")
		b.ReportMetric(float64(p95.Nanoseconds())/1e3, "p95-us/op")
	})

	b.Run("exact", func(b *testing.B) {
		b.ReportAllocs()
		latencies := make([]time.Duration, 0, b.N)
		b.ResetTimer()
		for i := range b.N {
			qi := i % len(corpus.queries)
			start := time.Now()
			_ = exactSearchCorpus(corpus.records, corpus.queries[qi], filter, topK)
			latencies = append(latencies, time.Since(start))
		}
		b.StopTimer()
		p95 := percentileDuration(latencies, 0.95)
		b.ReportMetric(1.0, "recall@10")
		b.ReportMetric(float64(p95.Nanoseconds())/1e3, "p95-us/op")
	})
}

func BenchmarkHNSWRebuild(b *testing.B) {
	const (
		numDocs     = 1000
		dims        = 64
		numClusters = 16
	)
	corpus := buildHNSWBenchmarkCorpus(31, numDocs, 1, dims, numClusters)
	_, heapBytes, _ := measureHNSWBuildMemory(corpus.records)

	b.ReportAllocs()
	latencies := make([]time.Duration, 0, b.N)
	b.ResetTimer()
	for range b.N {
		start := time.Now()
		idx := NewHNSWVectorIndex()
		idx.Upsert(corpus.records...)
		latencies = append(latencies, time.Since(start))
		if idx.Len() != numDocs {
			b.Fatalf("rebuilt len = %d, want %d", idx.Len(), numDocs)
		}
	}
	b.StopTimer()
	p95 := percentileDuration(latencies, 0.95)
	b.ReportMetric(float64(p95.Nanoseconds())/1e6, "p95-ms/op")
	b.ReportMetric(float64(heapBytes)/float64(numDocs), "heap-B/vec")
}
