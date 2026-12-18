package viking

import (
	"cmp"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
)

const (
	// BackendLocalHybrid identifies the built-in PostgreSQL 17 hybrid search projection.
	BackendLocalHybrid = "local_hybrid"

	// ModeHybrid indicates both lexical (PG FTS/trgm) and dense vector rankings contributed.
	ModeHybrid = "hybrid"
	// ModeLexical indicates only lexical (PG FTS/trgm) ranking was used without embeddings.
	ModeLexical = "lexical"

	defaultRRFK = 60.0
)

// RankedCandidate combines lexical and semantic ranks for one indexed chunk before RRF fusion.
type RankedCandidate struct {
	Chunk        Chunk
	LexicalRank  int
	LexicalScore float64
	VectorRank   int
	VectorScore  float64
	FusedScore   float64
}

// EncodeVector serializes a float32 vector to deterministic little-endian bytes.
func EncodeVector(vec []float32) []byte {
	out := make([]byte, len(vec)*4)
	for i, v := range vec {
		binary.LittleEndian.PutUint32(out[i*4:(i+1)*4], math.Float32bits(v))
	}
	return out
}

// DecodeVector deserializes little-endian float32 bytes produced by EncodeVector.
func DecodeVector(raw []byte) ([]float32, error) {
	if len(raw) == 0 || len(raw)%4 != 0 {
		return nil, errors.New("некорректный буфер вектора float32")
	}
	dims := len(raw) / 4
	out := make([]float32, dims)
	for i := range dims {
		v := math.Float32frombits(binary.LittleEndian.Uint32(raw[i*4 : (i+1)*4]))
		if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
			return nil, errors.New("декодированный вектор содержит NaN или Inf")
		}
		out[i] = v
	}
	return out, nil
}

// CosineSimilarity computes exact cosine similarity between two equal-length vectors.
func CosineSimilarity(a, b []float32) float64 {
	if len(a) == 0 || len(a) != len(b) {
		return 0
	}
	var dot, normA, normB float64
	for i := range a {
		av := float64(a[i])
		bv := float64(b[i])
		dot += av * bv
		normA += av * av
		normB += bv * bv
	}
	if normA == 0 || normB == 0 {
		return 0
	}
	return dot / (math.Sqrt(normA) * math.Sqrt(normB))
}

// FuseRRF merges lexical and vector candidate rankings with Reciprocal Rank Fusion and tier priority.
func FuseRRF(candidates []RankedCandidate, limit int) []RankedCandidate {
	if limit <= 0 || len(candidates) == 0 {
		return nil
	}
	scored := make([]RankedCandidate, 0, len(candidates))
	for _, c := range candidates {
		var rrf float64
		if c.LexicalRank > 0 {
			rrf += 1.0 / (defaultRRFK + float64(c.LexicalRank))
		}
		if c.VectorRank > 0 {
			rrf += 1.0 / (defaultRRFK + float64(c.VectorRank))
		}
		if rrf == 0 {
			continue
		}
		c.FusedScore = math.Round(rrf*TierWeight(c.Chunk.DocTier)*1000000) / 1000000
		scored = append(scored, c)
	}
	slices.SortFunc(scored, func(a, b RankedCandidate) int {
		if c := cmp.Compare(b.FusedScore, a.FusedScore); c != 0 {
			return c
		}
		if c := cmp.Compare(TierWeight(b.Chunk.DocTier), TierWeight(a.Chunk.DocTier)); c != 0 {
			return c
		}
		if c := cmp.Compare(b.LexicalScore, a.LexicalScore); c != 0 {
			return c
		}
		if c := cmp.Compare(b.VectorScore, a.VectorScore); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Chunk.Path, b.Chunk.Path); c != 0 {
			return c
		}
		return cmp.Compare(a.Chunk.ChunkIndex, b.Chunk.ChunkIndex)
	})
	if len(scored) > limit {
		scored = scored[:limit]
	}
	return scored
}

// FormatChunkHit converts a ranked chunk into a standard search Hit with heading context and snippet.
func FormatChunkHit(chunk Chunk, score float64, query string) Hit {
	terms := tokenizeBM25(query)
	title := strings.TrimSpace(chunk.Title)
	heading := strings.TrimSpace(chunk.Heading)
	if heading != "" && heading != title {
		if title == "" || strings.HasPrefix(heading, title) {
			title = heading
		} else {
			title = fmt.Sprintf("%s — %s", title, heading)
		}
	}
	if title == "" {
		title = chunk.Path
	}
	return Hit{
		URI:      chunk.URI,
		Title:    title,
		Abstract: extractBM25Snippet(chunk.Body, terms),
		Version:  chunk.Version,
		Score:    score,
	}
}

// RankUnicodeTrigrams ranks chunks by Unicode character-trigram similarity (supports Cyrillic/Latin typos
// even when PostgreSQL pg_trgm runs under C/--no-locale).
func RankUnicodeTrigrams(chunks []Chunk, query string, limit int) []RankedCandidate {
	if limit <= 0 || len(chunks) == 0 {
		return nil
	}
	qTokens := tokenizeNormalized(query)
	if len(qTokens) == 0 {
		return nil
	}
	qGrams := make([]map[string]struct{}, 0, len(qTokens))
	for _, tok := range qTokens {
		if g := charTrigrams(tok); len(g) > 0 {
			qGrams = append(qGrams, g)
		}
	}
	if len(qGrams) == 0 {
		return nil
	}

	var scored []RankedCandidate
	for _, c := range chunks {
		docTokens := tokenizeNormalized(c.Title + " " + c.Heading + " " + c.Body)
		if len(docTokens) == 0 {
			continue
		}
		var totalSim float64
		matched := 0
		for _, qg := range qGrams {
			best := 0.0
			for _, dt := range docTokens {
				dg := charTrigrams(dt)
				if sim := trigramJaccard(qg, dg); sim > best {
					best = sim
				}
			}
			if best >= 0.42 {
				matched++
				totalSim += best
			}
		}
		if matched == 0 {
			continue
		}
		avg := totalSim / float64(len(qGrams))
		if avg < 0.42 {
			continue
		}
		scored = append(scored, RankedCandidate{
			Chunk:        c,
			LexicalScore: avg,
		})
	}
	slices.SortFunc(scored, func(a, b RankedCandidate) int {
		if c := cmp.Compare(b.LexicalScore, a.LexicalScore); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Chunk.Path, b.Chunk.Path); c != 0 {
			return c
		}
		return cmp.Compare(a.Chunk.ChunkIndex, b.Chunk.ChunkIndex)
	})
	if len(scored) > limit {
		scored = scored[:limit]
	}
	for i := range scored {
		scored[i].LexicalRank = i + 1
	}
	return scored
}

func charTrigrams(word string) map[string]struct{} {
	runes := []rune(word)
	if len(runes) < 3 {
		return nil
	}
	padded := make([]rune, 0, len(runes)+3)
	padded = append(padded, ' ', ' ')
	padded = append(padded, runes...)
	padded = append(padded, ' ')
	out := make(map[string]struct{}, len(padded)-2)
	for i := 0; i <= len(padded)-3; i++ {
		out[string(padded[i:i+3])] = struct{}{}
	}
	return out
}

func trigramJaccard(a, b map[string]struct{}) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	inter := 0
	for k := range a {
		if _, ok := b[k]; ok {
			inter++
		}
	}
	if inter == 0 {
		return 0
	}
	return float64(inter) / float64(len(a)+len(b)-inter)
}
