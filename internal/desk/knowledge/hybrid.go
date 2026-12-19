package knowledge

import "vernier/internal/rag"

// HybridCandidates contains rankings for a single repository snapshot.
// A trigram match supplements the lexical list. A vector match can
// contribute a second rank for the same chunk.
type HybridCandidates struct {
	Lexical, Trigrams, Vectors []rag.RankedCandidate
}

type chunkKey struct {
	path  string
	index int
}

func keyForChunk(chunk rag.DocChunk) chunkKey {
	return chunkKey{path: chunk.Path, index: chunk.ChunkIndex}
}

// Hits fuses ranks before applying limits so duplicates cannot crowd out
// other documents. The caller retains the original candidate slices.
func (c HybridCandidates) Hits(query string, limit, maxPerURI int) []rag.Hit {
	merged := make(map[chunkKey]rag.RankedCandidate, len(c.Lexical)+len(c.Trigrams)+len(c.Vectors))
	for _, candidate := range c.Lexical {
		merged[keyForChunk(candidate.Chunk)] = candidate
	}
	nextRank := len(c.Lexical) + 1
	for _, candidate := range c.Trigrams {
		key := keyForChunk(candidate.Chunk)
		if _, exists := merged[key]; exists {
			continue
		}
		candidate.LexicalRank = nextRank
		nextRank++
		merged[key] = candidate
	}
	for _, candidate := range c.Vectors {
		key := keyForChunk(candidate.Chunk)
		if existing, ok := merged[key]; ok {
			existing.VectorRank = candidate.VectorRank
			existing.VectorScore = candidate.VectorScore
			merged[key] = existing
		} else {
			merged[key] = candidate
		}
	}

	pool := make([]rag.RankedCandidate, 0, len(merged))
	for _, candidate := range merged {
		pool = append(pool, candidate)
	}
	fused := rag.FuseHybridRRF(pool, len(pool))
	selected := deduplicateRankedCandidates(fused, limit, maxPerURI)
	hits := make([]rag.Hit, 0, len(selected))
	for _, item := range selected {
		hit := rag.FormatChunkHit(item.Chunk, item.FusedScore, query)
		if snippet := buildInformativeChunkSnippet(item.Chunk, query); snippet != "" {
			hit.Abstract = snippet
		}
		hits = append(hits, hit)
	}
	return hits
}

func deduplicateRankedCandidates(candidates []rag.RankedCandidate, limit, maxPerURI int) []rag.RankedCandidate {
	if limit <= 0 || len(candidates) == 0 {
		return nil
	}
	if maxPerURI <= 0 {
		return candidates[:min(len(candidates), limit)]
	}
	out := make([]rag.RankedCandidate, 0, min(len(candidates), limit))
	counts := make(map[string]int, limit)
	for _, c := range candidates {
		if c.Chunk.URI != "" && counts[c.Chunk.URI] >= maxPerURI {
			continue
		}
		if c.Chunk.URI != "" {
			counts[c.Chunk.URI]++
		}
		out = append(out, c)
		if len(out) >= limit {
			break
		}
	}
	return out
}
