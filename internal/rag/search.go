package rag

import (
	"context"
	"sort"
	"sync"
)

const (
	// AuthorityNormative denotes highest-priority normative specs/contracts.
	AuthorityNormative = 1
	// AuthorityFunctional denotes functional requirements and analytical specs.
	AuthorityFunctional = 2
	// AuthorityProduct denotes product documentation and guides.
	AuthorityProduct = 3
	// AuthorityHistorical denotes historical notes, archives, and superseded plans.
	AuthorityHistorical = 4

	// DefaultRRFK is the standard Reciprocal Rank Fusion smoothing constant.
	DefaultRRFK = 60.0
)

// AuthorityLabel returns the canonical string label for an authority rank 1..4.
func AuthorityLabel(rank int) string {
	switch rank {
	case AuthorityNormative:
		return "normative"
	case AuthorityFunctional:
		return "functional"
	case AuthorityProduct:
		return "product"
	case AuthorityHistorical:
		return "historical"
	default:
		return "unknown"
	}
}

// AuthorityBoost returns the ranking multiplier for an authority rank 1..4.
// Lower numerical rank means higher authority.
func AuthorityBoost(rank int) float64 {
	switch rank {
	case AuthorityNormative:
		return 1.20
	case AuthorityFunctional:
		return 1.10
	case AuthorityProduct:
		return 1.00
	case AuthorityHistorical:
		return 0.85
	default:
		return 1.00
	}
}

// VectorRecord holds one indexed chunk and its embedding vector.
type VectorRecord struct {
	ChunkID     string
	DocURI      string
	SourceKey   string
	Authority   int
	SectionPath string
	Content     string
	Vector      []float32
}

// SearchFilter constrains vector or hybrid search by source key and authority bounds.
type SearchFilter struct {
	SourceKeys   []string
	MinAuthority int
	MaxAuthority int
}

func (f SearchFilter) matches(sourceKey string, authority int) bool {
	if len(f.SourceKeys) > 0 {
		matched := false
		for _, allowed := range f.SourceKeys {
			if allowed == sourceKey {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	if f.MinAuthority > 0 && authority < f.MinAuthority {
		return false
	}
	if f.MaxAuthority > 0 && (authority <= 0 || authority > f.MaxAuthority) {
		return false
	}
	return true
}

// SearchHit represents one ranked candidate from lexical, dense, or fused search.
type SearchHit struct {
	ChunkID      string  `json:"chunk_id"`
	DocURI       string  `json:"doc_uri"`
	SourceKey    string  `json:"source_key"`
	Authority    int     `json:"authority"`
	SectionPath  string  `json:"section_path"`
	Content      string  `json:"content"`
	Score        float64 `json:"score"`
	LexicalScore float64 `json:"lexical_score,omitempty"`
	VectorScore  float64 `json:"vector_score,omitempty"`
	LexicalRank  int     `json:"lexical_rank,omitempty"`
	VectorRank   int     `json:"vector_rank,omitempty"`
}

// VectorIndex abstracts in-memory or external dense vector lookup.
type VectorIndex interface {
	Upsert(records ...VectorRecord)
	DeleteByDoc(docURI string)
	Search(queryVec []float32, filter SearchFilter, topK int) []SearchHit
	Len() int
}

// MemoryVectorIndex is a thread-safe brute-force cosine index over normalized float32 vectors.
type MemoryVectorIndex struct {
	mu      sync.RWMutex
	records map[string]VectorRecord
}

// NewMemoryVectorIndex constructs an empty MemoryVectorIndex.
func NewMemoryVectorIndex() *MemoryVectorIndex {
	return &MemoryVectorIndex{
		records: make(map[string]VectorRecord),
	}
}

// Upsert inserts or replaces vector records, storing L2-normalized vector copies.
func (idx *MemoryVectorIndex) Upsert(records ...VectorRecord) {
	idx.mu.Lock()
	defer idx.mu.Unlock()
	for _, rec := range records {
		if rec.ChunkID == "" || len(rec.Vector) == 0 {
			continue
		}
		vecCopy := make([]float32, len(rec.Vector))
		copy(vecCopy, rec.Vector)
		Normalize(vecCopy)
		rec.Vector = vecCopy
		idx.records[rec.ChunkID] = rec
	}
}

// DeleteByDoc removes all chunks belonging to docURI.
func (idx *MemoryVectorIndex) DeleteByDoc(docURI string) {
	idx.mu.Lock()
	defer idx.mu.Unlock()
	for id, rec := range idx.records {
		if rec.DocURI == docURI {
			delete(idx.records, id)
		}
	}
}

// Len returns the number of indexed vector records.
func (idx *MemoryVectorIndex) Len() int {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	return len(idx.records)
}

// Search scores all matching records by cosine similarity and returns the topK hits.
func (idx *MemoryVectorIndex) Search(queryVec []float32, filter SearchFilter, topK int) []SearchHit {
	if len(queryVec) == 0 || topK <= 0 {
		return nil
	}
	q := make([]float32, len(queryVec))
	copy(q, queryVec)
	Normalize(q)

	idx.mu.RLock()
	hits := make([]SearchHit, 0, len(idx.records))
	for _, rec := range idx.records {
		if len(rec.Vector) != len(q) || !filter.matches(rec.SourceKey, rec.Authority) {
			continue
		}
		sim := float64(DotProduct(q, rec.Vector))
		hits = append(hits, SearchHit{
			ChunkID:     rec.ChunkID,
			DocURI:      rec.DocURI,
			SourceKey:   rec.SourceKey,
			Authority:   rec.Authority,
			SectionPath: rec.SectionPath,
			Content:     rec.Content,
			Score:       sim,
			VectorScore: sim,
		})
	}
	idx.mu.RUnlock()

	sortHitsDeterministic(hits)
	if len(hits) > topK {
		hits = hits[:topK]
	}
	for i := range hits {
		hits[i].VectorRank = i + 1
	}
	return hits
}

// RRFOptions configures Reciprocal Rank Fusion.
type RRFOptions struct {
	K                     float64
	LexicalWeight         float64
	VectorWeight          float64
	DisableAuthorityBoost bool
	DedupeByDoc           bool
	TopK                  int
}

// FuseRRF merges ranked lexical and dense candidates using Reciprocal Rank Fusion
// (weight / (k + rank)) with optional authority boosting and deterministic sorting.
func FuseRRF(lexical, dense []SearchHit, opts RRFOptions) []SearchHit {
	k := opts.K
	if k <= 0 {
		k = DefaultRRFK
	}
	lexW := opts.LexicalWeight
	if lexW <= 0 {
		lexW = 1.0
	}
	vecW := opts.VectorWeight
	if vecW <= 0 {
		vecW = 1.0
	}

	type acc struct {
		hit      SearchHit
		rrfScore float64
		seenLex  bool
		seenVec  bool
	}

	merged := make(map[string]*acc, len(lexical)+len(dense))

	keyFor := func(h SearchHit) string {
		if opts.DedupeByDoc && h.DocURI != "" {
			return h.DocURI
		}
		if h.ChunkID != "" {
			return h.ChunkID
		}
		return h.DocURI
	}

	for i, h := range lexical {
		key := keyFor(h)
		if key == "" {
			continue
		}
		rank := i + 1
		entry, exists := merged[key]
		if !exists {
			copied := h
			copied.Score = 0
			entry = &acc{hit: copied}
			merged[key] = entry
		}
		if !entry.seenLex {
			entry.seenLex = true
			entry.hit.LexicalRank = rank
			if h.LexicalScore != 0 {
				entry.hit.LexicalScore = h.LexicalScore
			} else {
				entry.hit.LexicalScore = h.Score
			}
			entry.rrfScore += lexW / (k + float64(rank))
		}
		fillMissingMeta(&entry.hit, h)
	}

	for i, h := range dense {
		key := keyFor(h)
		if key == "" {
			continue
		}
		rank := i + 1
		entry, exists := merged[key]
		if !exists {
			copied := h
			copied.Score = 0
			entry = &acc{hit: copied}
			merged[key] = entry
		}
		if !entry.seenVec {
			entry.seenVec = true
			entry.hit.VectorRank = rank
			if h.VectorScore != 0 {
				entry.hit.VectorScore = h.VectorScore
			} else {
				entry.hit.VectorScore = h.Score
			}
			entry.rrfScore += vecW / (k + float64(rank))
		}
		fillMissingMeta(&entry.hit, h)
	}

	out := make([]SearchHit, 0, len(merged))
	for _, entry := range merged {
		score := entry.rrfScore
		if !opts.DisableAuthorityBoost {
			score *= AuthorityBoost(entry.hit.Authority)
		}
		entry.hit.Score = score
		out = append(out, entry.hit)
	}

	sortHitsDeterministic(out)
	if opts.TopK > 0 && len(out) > opts.TopK {
		out = out[:opts.TopK]
	}
	return out
}

func fillMissingMeta(dst *SearchHit, src SearchHit) {
	if dst.ChunkID == "" {
		dst.ChunkID = src.ChunkID
	}
	if dst.DocURI == "" {
		dst.DocURI = src.DocURI
	}
	if dst.SourceKey == "" {
		dst.SourceKey = src.SourceKey
	}
	if dst.Authority == 0 {
		dst.Authority = src.Authority
	}
	if dst.SectionPath == "" {
		dst.SectionPath = src.SectionPath
	}
	if dst.Content == "" {
		dst.Content = src.Content
	}
}

func sortHitsDeterministic(hits []SearchHit) {
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].Score != hits[j].Score {
			return hits[i].Score > hits[j].Score
		}
		ai, aj := effectiveAuthority(hits[i].Authority), effectiveAuthority(hits[j].Authority)
		if ai != aj {
			return ai < aj
		}
		if hits[i].ChunkID != hits[j].ChunkID {
			return hits[i].ChunkID < hits[j].ChunkID
		}
		return hits[i].DocURI < hits[j].DocURI
	})
}

func effectiveAuthority(rank int) int {
	if rank <= 0 {
		return 99
	}
	return rank
}

// Reranker rescores fused candidates (e.g., via cross-encoder in Stage 2).
type Reranker interface {
	Rerank(ctx context.Context, query string, hits []SearchHit, topK int) ([]SearchHit, error)
}

// NoopReranker preserves the existing hit order and applies topK truncation.
type NoopReranker struct{}

// Rerank returns a shallow copy of up to topK hits without changing scores.
func (NoopReranker) Rerank(ctx context.Context, _ string, hits []SearchHit, topK int) ([]SearchHit, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	n := len(hits)
	if topK > 0 && topK < n {
		n = topK
	}
	out := make([]SearchHit, n)
	copy(out, hits[:n])
	return out, nil
}
