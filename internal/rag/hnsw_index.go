package rag

import (
	"math"
	"sync"

	"github.com/coder/hnsw"
)

// HNSWVectorIndex is a thread-safe cosine index over L2-normalized vectors.
// Each dimension gets its own graph so embeddings of different sizes can coexist.
type HNSWVectorIndex struct {
	mu      sync.RWMutex
	records map[string]VectorRecord
	graphs  map[int]*hnsw.Graph[string]
}

// NewHNSWVectorIndex constructs an empty index.
func NewHNSWVectorIndex() *HNSWVectorIndex {
	return &HNSWVectorIndex{
		records: make(map[string]VectorRecord),
		graphs:  make(map[int]*hnsw.Graph[string]),
	}
}

// Upsert inserts or replaces records, storing normalized copies of finite vectors.
func (idx *HNSWVectorIndex) Upsert(records ...VectorRecord) {
	idx.mu.Lock()
	defer idx.mu.Unlock()
	for _, rec := range records {
		if rec.ChunkID == "" || len(rec.Vector) == 0 {
			continue
		}
		vec, _ := normalizedVectorCopy(rec.Vector)
		if vec == nil {
			continue
		}
		if old, exists := idx.records[rec.ChunkID]; exists {
			idx.remove(old)
		}
		dims := len(vec)
		graph := idx.graphs[dims]
		if graph == nil {
			graph = hnsw.NewGraph[string]()
			// Negative dot product ranks unit vectors by cosine similarity
			// and gives zero vectors a finite distance.
			graph.Distance = func(a, b []float32) float32 { return -DotProduct(a, b) }
			idx.graphs[dims] = graph
		}
		graph.Add(hnsw.MakeNode(rec.ChunkID, vec))
		rec.Vector = vec
		idx.records[rec.ChunkID] = rec
	}
}

// DeleteByDoc removes all chunks belonging to docURI.
func (idx *HNSWVectorIndex) DeleteByDoc(docURI string) {
	idx.mu.Lock()
	defer idx.mu.Unlock()
	for _, rec := range idx.records {
		if rec.DocURI == docURI {
			idx.remove(rec)
		}
	}
}

func (idx *HNSWVectorIndex) remove(rec VectorRecord) {
	dims := len(rec.Vector)
	graph := idx.graphs[dims]
	graph.Delete(rec.ChunkID)
	if graph.Len() == 0 {
		delete(idx.graphs, dims)
	}
	delete(idx.records, rec.ChunkID)
}

// Len returns the number of indexed records.
func (idx *HNSWVectorIndex) Len() int {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	return len(idx.records)
}

// Search returns the topK candidates that match filter, ranked by cosine similarity.
func (idx *HNSWVectorIndex) Search(queryVec []float32, filter SearchFilter, topK int) []SearchHit {
	if len(queryVec) == 0 || topK <= 0 {
		return nil
	}
	query, nonzero := normalizedVectorCopy(queryVec)
	if query == nil {
		return nil
	}

	idx.mu.RLock()
	defer idx.mu.RUnlock()
	graph := idx.graphs[len(query)]
	if graph == nil {
		return []SearchHit{}
	}

	var hits []SearchHit
	if nonzero && topK < graph.Len() {
		hits = idx.graphHits(graph, query, filter, topK)
	}
	if hits == nil {
		hits = idx.exactHits(query, filter)
		sortHitsDeterministic(hits)
	}
	hits = hits[:min(topK, len(hits))]
	for i := range hits {
		hits[i].VectorRank = i + 1
	}
	return hits
}

func (idx *HNSWVectorIndex) graphHits(graph *hnsw.Graph[string], query []float32, filter SearchFilter, topK int) []SearchHit {
	// Overfetch to leave room for filtering and to detect ties at the cutoff.
	const minCandidates = 64
	limit := min(graph.Len(), max(minCandidates, topK+1))
	neighbors := graph.SearchWithDistance(query, limit)
	if len(neighbors) < limit {
		return nil
	}
	hits := make([]SearchHit, 0, len(neighbors))
	for _, node := range neighbors {
		rec := idx.records[node.Key]
		if filter.matches(rec.SourceKey, rec.Authority) {
			hits = append(hits, vectorHit(rec, -node.Distance))
		}
	}
	sortHitsDeterministic(hits)
	if limit < graph.Len() && (len(hits) < topK || hits[topK-1].Score == float64(-neighbors[len(neighbors)-1].Distance)) {
		// Selective filters and ties can require candidates beyond the shortlist.
		return nil
	}
	return hits
}

func (idx *HNSWVectorIndex) exactHits(query []float32, filter SearchFilter) []SearchHit {
	hits := []SearchHit{}
	for _, rec := range idx.records {
		if len(rec.Vector) == len(query) && filter.matches(rec.SourceKey, rec.Authority) {
			hits = append(hits, vectorHit(rec, DotProduct(query, rec.Vector)))
		}
	}
	return hits
}

func vectorHit(rec VectorRecord, score float32) SearchHit {
	return SearchHit{
		ChunkID:     rec.ChunkID,
		DocURI:      rec.DocURI,
		SourceKey:   rec.SourceKey,
		Authority:   rec.Authority,
		SectionPath: rec.SectionPath,
		Content:     rec.Content,
		Score:       float64(score),
		VectorScore: float64(score),
	}
}

func normalizedVectorCopy(vector []float32) (normalized []float32, nonzero bool) {
	var sum float64
	for _, value := range vector {
		v := float64(value)
		sum += v * v
	}
	if math.IsNaN(sum) || math.IsInf(sum, 0) {
		return nil, false
	}
	normalized = make([]float32, len(vector))
	if sum == 0 {
		return normalized, false
	}
	// Keep the scale in float64 so subnormal float32 inputs can be normalized.
	scale := 1 / math.Sqrt(sum)
	for i, value := range vector {
		normalized[i] = float32(float64(value) * scale)
	}
	return normalized, true
}
