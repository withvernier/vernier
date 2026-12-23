package rag

import (
	"cmp"
	"crypto/sha256"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"sync"
)

const (
	bm25K1               = 1.5
	bm25B                = 0.75
	bm25SnippetRunes     = 240
	bm25AbstractMaxRunes = 240
	bm25OverviewMaxRunes = 1600
)

// Document represents one local OpenSpec or ADR document indexed by BM25Index,
// storing raw Body alongside deterministic L0 (Abstract) and L1 (Overview) summaries.
type Document struct {
	Path     string
	URI      string
	Title    string
	Body     string
	Version  string
	Abstract string
	Overview string
}

// BM25Document aliases Document for callers referencing L0/L1 BM25 records.
type BM25Document = Document

type indexedDoc struct {
	doc   Document
	tf    map[string]int
	total int
}

// BM25Index is a concurrency-safe local Okapi BM25 fallback index over OpenSpec/ADR files.
type BM25Index struct {
	mu    sync.RWMutex
	docs  []indexedDoc
	df    map[string]int
	avgDL float64
}

// NewBM25Index builds a thread-safe Okapi BM25 index from documents.
func NewBM25Index(docs []Document) *BM25Index {
	idx := &BM25Index{}
	idx.Update(docs)
	return idx
}

// NewBM25IndexFromFiles builds a BM25Index from a path->body map (e.g. gitcheck.Repository.Documents).
func NewBM25IndexFromFiles(files map[string]string, scope, version string) *BM25Index {
	idx := &BM25Index{}
	idx.UpdateFromFiles(files, scope, version)
	return idx
}

// Update replaces the indexed corpus atomically under a write lock.
func (idx *BM25Index) Update(docs []Document) {
	if idx == nil {
		return
	}
	built := make([]indexedDoc, 0, len(docs))
	df := make(map[string]int)
	totalLen := 0

	for _, d := range docs {
		title := strings.TrimSpace(d.Title)
		if title == "" {
			title = extractDocumentTitle(d.Path, d.Body)
		}
		uri := strings.TrimSpace(d.URI)
		if uri == "" {
			uri = defaultDocumentURI(d.Path)
		}
		abstract, overview := strings.TrimSpace(d.Abstract), strings.TrimSpace(d.Overview)
		if abstract == "" || overview == "" {
			autoAbs, autoOv := extractBM25Tiers(title, d.Body)
			if abstract == "" {
				abstract = autoAbs
			}
			if overview == "" {
				overview = autoOv
			}
		}
		normalized := Document{
			Path: d.Path, URI: uri, Title: title, Body: d.Body, Version: d.Version, Abstract: abstract, Overview: overview,
		}
		tokenSrc := normalized.Title + "\n" + normalized.Path + "\n" + normalized.Body
		if strings.TrimSpace(d.Abstract) != "" || normalized.Body == "" {
			tokenSrc += "\n" + normalized.Abstract
		}
		if strings.TrimSpace(d.Overview) != "" || normalized.Body == "" {
			tokenSrc += "\n" + normalized.Overview
		}
		tokens := tokenizeBM25(tokenSrc)
		if len(tokens) == 0 {
			continue
		}
		tf := make(map[string]int, len(tokens))
		for _, tok := range tokens {
			tf[tok]++
		}
		for tok := range tf {
			df[tok]++
		}
		totalLen += len(tokens)
		built = append(built, indexedDoc{
			doc:   normalized,
			tf:    tf,
			total: len(tokens),
		})
	}

	avgDL := 0.0
	if len(built) > 0 {
		avgDL = float64(totalLen) / float64(len(built))
	}

	idx.mu.Lock()
	idx.docs = built
	idx.df = df
	idx.avgDL = avgDL
	idx.mu.Unlock()
}

// UpdateFromFiles builds documents deterministically from path->body files and updates the index.
func (idx *BM25Index) UpdateFromFiles(files map[string]string, scope, version string) {
	if idx == nil {
		return
	}
	prefix := normalizeFallbackScope(scope)
	keys := slices.Sorted(maps.Keys(files))
	docs := make([]Document, 0, len(keys))
	for _, p := range keys {
		cleanPath := strings.TrimPrefix(p, "/")
		docs = append(docs, Document{
			Path:    cleanPath,
			URI:     prefix + cleanPath,
			Title:   extractDocumentTitle(cleanPath, files[p]),
			Body:    files[p],
			Version: version,
		})
	}
	idx.Update(docs)
}

// Len returns the number of indexed documents.
func (idx *BM25Index) Len() int {
	if idx == nil {
		return 0
	}
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	return len(idx.docs)
}

// Get returns a stored BM25 document (including deterministic L0 Abstract and L1 Overview) by URI or Path.
func (idx *BM25Index) Get(uriOrPath string) (Document, bool) {
	if idx == nil || strings.TrimSpace(uriOrPath) == "" {
		return Document{}, false
	}
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	for _, item := range idx.docs {
		if item.doc.URI == uriOrPath || item.doc.Path == uriOrPath {
			return item.doc, true
		}
	}
	return Document{}, false
}

// Search scores indexed documents with Okapi BM25 (k1=1.5, b=0.75) and returns top hits.
func (idx *BM25Index) Search(query string, limit int) []Hit {
	hits, _ := idx.SearchWithStats(query, limit)
	return hits
}

// SearchWithStats scores indexed documents with Okapi BM25 and also reports how many matches were truncated.
func (idx *BM25Index) SearchWithStats(query string, limit int) ([]Hit, int) {
	if idx == nil {
		return []Hit{}, 0
	}
	if limit <= 0 {
		limit = maxHits
	}
	qTokens := tokenizeBM25(query)
	if len(qTokens) == 0 {
		return []Hit{}, 0
	}
	// Deduplicate query terms while preserving order for snippet extraction.
	seen := make(map[string]struct{}, len(qTokens))
	uniqueTerms := make([]string, 0, len(qTokens))
	for _, tok := range qTokens {
		if _, ok := seen[tok]; !ok {
			seen[tok] = struct{}{}
			uniqueTerms = append(uniqueTerms, tok)
		}
	}

	idx.mu.RLock()
	nDocs := len(idx.docs)
	if nDocs == 0 || idx.avgDL == 0 {
		idx.mu.RUnlock()
		return []Hit{}, 0
	}
	avgDL := idx.avgDL
	type scored struct {
		doc   Document
		score float64
	}
	matches := make([]scored, 0, min(nDocs, limit))
	nFloat := float64(nDocs)

	for _, item := range idx.docs {
		score := 0.0
		dlRatio := float64(item.total) / avgDL
		denomNorm := bm25K1 * (1.0 - bm25B + bm25B*dlRatio)
		for _, term := range uniqueTerms {
			tf := item.tf[term]
			if tf == 0 {
				continue
			}
			df := float64(idx.df[term])
			// Non-negative Okapi BM25 IDF (BM25+ / Lucene variant) handles small OpenSpec corpora safely.
			idf := math.Log(((nFloat - df + 0.5) / (df + 0.5)) + 1.0)
			tfFloat := float64(tf)
			score += idf * ((tfFloat * (bm25K1 + 1.0)) / (tfFloat + denomNorm))
		}
		if score > 0 {
			matches = append(matches, scored{doc: item.doc, score: score})
		}
	}
	idx.mu.RUnlock()

	slices.SortFunc(matches, func(a, b scored) int {
		if c := cmp.Compare(b.score, a.score); c != 0 {
			return c
		}
		return cmp.Compare(a.doc.URI, b.doc.URI)
	})

	truncated := 0
	if len(matches) > limit {
		truncated = len(matches) - limit
		matches = matches[:limit]
	}

	hits := make([]Hit, 0, len(matches))
	for _, m := range matches {
		snippet := extractBM25Snippet(m.doc.Body, uniqueTerms)
		if snippet == "" {
			snippet = m.doc.Abstract
		}
		digestSrc := m.doc.Body
		if digestSrc == "" {
			digestSrc = m.doc.Abstract + "\n" + m.doc.Overview
		}
		hits = append(hits, Hit{
			URI: m.doc.URI, Title: m.doc.Title, Abstract: snippet, Version: m.doc.Version,
			Digest: fmt.Sprintf("%x", sha256.Sum256([]byte(digestSrc))), Score: math.Round(m.score*10000) / 10000,
		})
	}
	return hits, truncated
}

// SearchBM25 executes a degraded local Okapi BM25 fallback search with explicit diagnostics.
func SearchBM25(index *BM25Index, scope, backend, q, degradedReason string) (SearchResult, error) {
	if backend == "" {
		backend = BackendLocalBM25
	}
	res := SearchResult{Scope: scope, Backend: backend, Mode: ModeBM25Fallback, Degraded: true, Hits: []Hit{}}
	if err := ValidateQuery(q); err != nil {
		res.Status, res.Reason = StatusBadQuery, ErrBadQuery.Error()
		return res, ErrBadQuery
	}
	if index == nil || index.Len() == 0 {
		res.Status = StatusIndexUnavailable
		res.Reason = "Локальный резервный индекс OpenSpec/ADR недоступен или пуст."
		res.Limitation = "Резервный поиск BM25 невозможен без локальных документов OpenSpec/ADR."
		return res, ErrUnavailable
	}
	hits, truncated := index.SearchWithStats(q, maxHits)
	res.Hits, res.Truncated = hits, truncated
	res.Limitation = joinLimitations("Режим деградации (degraded): векторный поиск не использовался; ранжирование выполнено локально по Okapi BM25 поверх OpenSpec/ADR.", 0, truncated)
	if len(hits) == 0 {
		res.Status, res.Reason = StatusNoMatches, "Выполнен локальный резервный поиск Okapi BM25; совпадений не найдено."
		if degradedReason != "" {
			res.Reason = degradedReason + " Совпадений в локальном каталоге OpenSpec/ADR не найдено."
		}
		return res, nil
	}
	res.Status, res.Reason = StatusOK, "Найдены совпадения через локальный резервный поиск Okapi BM25 по каталогу OpenSpec/ADR."
	if degradedReason != "" {
		res.Reason = degradedReason
	}
	return res, nil
}
