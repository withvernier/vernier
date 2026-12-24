package coordination

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/coordinator"
	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/knowledge"
	"vernier/internal/rag"
	"vernier/internal/security"
)

const (
	defaultSupervisorRAGLimit = 8
	maxSupervisorRAGLimit     = 32
	maxRAGFallbackTerms       = 3
	minRAGFallbackTermRunes   = 4
	workerPinnedBriefTimeout  = 800 * time.Millisecond
)

type supervisorRAGState struct {
	mu         sync.Mutex
	service    *knowledge.RAGService
	retriever  coord.RAGRetriever
	adapter    *RAGServiceAdapter
	sourceHits map[string]int64
}

// WithSupervisorRAGService injects a live RAGService for dispatch and PLAN prompt enrichment.
func WithSupervisorRAGService(svc *knowledge.RAGService) CoordinatorSupervisorOption {
	return func(s *DeskCoordinatorSupervisor) {
		st := s.ensureRAGStateLocked()
		st.service = svc
		st.adapter = nil
	}
}

// WithSupervisorRAGRetriever injects a custom RAGRetriever for dispatch and PLAN prompt enrichment.
func WithSupervisorRAGRetriever(retriever coord.RAGRetriever) CoordinatorSupervisorOption {
	return func(s *DeskCoordinatorSupervisor) {
		st := s.ensureRAGStateLocked()
		st.retriever = retriever
	}
}

// RAGSourceHits returns a snapshot of retrieval hit counts grouped by RAG source_key.
func (s *DeskCoordinatorSupervisor) RAGSourceHits() map[string]int64 {
	if s == nil {
		return map[string]int64{}
	}
	s.mu.Lock()
	st := s.rag
	s.mu.Unlock()
	if st == nil {
		return map[string]int64{}
	}
	st.mu.Lock()
	out := make(map[string]int64, len(st.sourceHits))
	maps.Copy(out, st.sourceHits)
	adapter := st.adapter
	st.mu.Unlock()
	if adapter != nil {
		for k, v := range adapter.SourceHits() {
			out[k] += v
		}
	}
	return out
}

func (s *DeskCoordinatorSupervisor) ensureRAGStateLocked() *supervisorRAGState {
	if s.rag == nil {
		s.rag = &supervisorRAGState{sourceHits: make(map[string]int64)}
	}
	return s.rag
}

func (s *DeskCoordinatorSupervisor) ragRetriever() coord.RAGRetriever {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	st := s.ensureRAGStateLocked()
	s.mu.Unlock()

	st.mu.Lock()
	defer st.mu.Unlock()
	if st.retriever != nil {
		return countingRAGRetriever{inner: st.retriever, state: st}
	}
	if s.app == nil || s.app.DB == nil {
		return nil
	}
	if st.adapter == nil {
		svc := st.service
		if svc == nil {
			svc = knowledge.NewRAGService(s.app.DB)
			st.service = svc
		}
		st.adapter = NewRAGServiceAdapter(s.app.DB, svc)
	}
	return st.adapter
}

func (s *DeskCoordinatorSupervisor) workerPinnedBrief(ctx context.Context, wave string) string {
	query := knowledge.SharedContextQuery{ProjectID: s.app.Project, Scope: knowledge.SharedContextWorker}
	// The consumer is the dispatched worker, even when an operator starts or resumes it.
	worker := deskkit.WithPrincipal(ctx, deskkit.Principal{Role: deskkit.RoleAgent})
	var briefs []knowledge.PinnedBrief
	if s.app.DB != nil && query.Validate(worker) == nil {
		readCtx, cancel := context.WithTimeout(worker, workerPinnedBriefTimeout)
		defer cancel()
		// A failed read leaves the wave conventions available for this launch.
		briefs, _ = knowledge.NewLocalPG17Provider(s.app.DB).RecallPinnedBriefSnapshot(readCtx, query)
	}
	brief, err := BuildCoordinatorPinnedBrief(worker, query, briefs, wave)
	if err != nil {
		return wave
	}
	return brief.Text
}

type countingRAGRetriever struct {
	inner coord.RAGRetriever
	state *supervisorRAGState
}

func (c countingRAGRetriever) Retrieve(ctx context.Context, query string, limit int) ([]coordinator.RAGContextSnippet, error) {
	snippets, err := c.inner.Retrieve(ctx, query, limit)
	if err != nil || len(snippets) == 0 {
		return snippets, err
	}
	c.state.mu.Lock()
	for _, snip := range snippets {
		if key := strings.TrimSpace(snip.SourceKey); key != "" {
			c.state.sourceHits[key]++
		}
	}
	c.state.mu.Unlock()
	return snippets, nil
}

// RAGServiceAdapter bridges Desk's live RAGService (lexical/BM25 + dense + FuseAndRerank)
// to coord.RAGRetriever and counts retrieval hits per source_key.
type RAGServiceAdapter struct {
	db      *pgxpool.Pool
	service *knowledge.RAGService
	mu      sync.Mutex
	hits    map[string]int64
}

// NewRAGServiceAdapter builds an adapter over the PostgreSQL RAG store and RAGService.
func NewRAGServiceAdapter(db *pgxpool.Pool, service *knowledge.RAGService) *RAGServiceAdapter {
	if service == nil && db != nil {
		service = knowledge.NewRAGService(db)
	}
	return &RAGServiceAdapter{
		db:      db,
		service: service,
		hits:    make(map[string]int64),
	}
}

// SourceHits returns a copy of accumulated retrieval counts per source_key.
func (a *RAGServiceAdapter) SourceHits() map[string]int64 {
	if a == nil {
		return map[string]int64{}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make(map[string]int64, len(a.hits))
	maps.Copy(out, a.hits)
	return out
}

// Retrieve runs lexical search, optional dense vector search, and FuseAndRerank over RAGService.
func (a *RAGServiceAdapter) Retrieve(ctx context.Context, query string, limit int) ([]coordinator.RAGContextSnippet, error) {
	if a == nil || a.db == nil || a.service == nil {
		return nil, nil
	}
	qVal := strings.TrimSpace(query)
	if qVal == "" {
		return nil, nil
	}
	if limit <= 0 {
		limit = defaultSupervisorRAGLimit
	}
	if limit > maxSupervisorRAGLimit {
		limit = maxSupervisorRAGLimit
	}

	q := dbgen.New(a.db)
	hasChunks, hasEmbedded, err := inspectRAGSourceInventory(ctx, q)
	if err != nil || !hasChunks {
		return nil, err
	}

	candLimit := max(limit*4, 32)
	lexRows, lexErr := searchRAGLexicalWithFallback(ctx, q, qVal, candLimit)
	if lexErr != nil && !hasEmbedded {
		return nil, lexErr
	}
	lexHits, metaByChunk := buildRAGLexicalHits(lexRows)

	var denseHits []rag.SearchHit
	if hasEmbedded && ctx.Err() == nil {
		_, denseHits = a.service.SearchDense(ctx, qVal, "", 0, candLimit, metaByChunk)
	}
	if len(lexHits) == 0 && len(denseHits) == 0 {
		return nil, nil
	}
	fused := a.service.FuseAndRerank(ctx, qVal, lexHits, denseHits, limit)
	if len(fused) == 0 {
		return nil, nil
	}
	snippets := buildRAGPromptSnippets(ctx, fused, metaByChunk)
	a.recordHits(snippets)
	return snippets, nil
}

func (a *RAGServiceAdapter) recordHits(snippets []coordinator.RAGContextSnippet) {
	if len(snippets) == 0 {
		return
	}
	a.mu.Lock()
	for _, snip := range snippets {
		if key := strings.TrimSpace(snip.SourceKey); key != "" {
			a.hits[key]++
		}
	}
	a.mu.Unlock()
}

func inspectRAGSourceInventory(ctx context.Context, q *dbgen.Queries) (hasChunks, hasEmbedded bool, err error) {
	sources, err := q.RagListSources(ctx)
	if err != nil {
		return false, false, err
	}
	for _, src := range sources {
		if src.ChunkCount > 0 {
			hasChunks = true
		}
		if src.EmbeddedCount > 0 {
			hasEmbedded = true
		}
	}
	return hasChunks, hasEmbedded, nil
}

func searchRAGLexicalWithFallback(ctx context.Context, q *dbgen.Queries, query string, candLimit int) ([]dbgen.RagSearchLexicalRow, error) {
	rows, err := q.RagSearchLexical(ctx, dbgen.RagSearchLexicalParams{
		Query: query, RowLimit: int32(candLimit),
	})
	if err != nil || len(rows) > 0 {
		return rows, err
	}
	if lines := splitUniqueNonEmptyLines(query); len(lines) > 1 {
		if merged, mErr := mergeRAGLexicalSubqueries(ctx, q, lines, candLimit, false); mErr != nil || len(merged) > 0 {
			return merged, mErr
		}
	}
	if terms := extractRAGFallbackTerms(query); len(terms) > 0 {
		return mergeRAGLexicalSubqueries(ctx, q, terms, candLimit, true)
	}
	return nil, nil
}

func mergeRAGLexicalSubqueries(
	ctx context.Context, q *dbgen.Queries, subqueries []string, candLimit int, sumScores bool,
) ([]dbgen.RagSearchLexicalRow, error) {
	byID := make(map[int64]dbgen.RagSearchLexicalRow)
	for _, sub := range subqueries {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		rows, err := q.RagSearchLexical(ctx, dbgen.RagSearchLexicalParams{
			Query: sub, RowLimit: int32(candLimit),
		})
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			if prev, exists := byID[row.ID]; exists {
				if sumScores {
					prev.LexScore += row.LexScore
					byID[row.ID] = prev
				} else if row.LexScore > prev.LexScore {
					byID[row.ID] = row
				}
				continue
			}
			byID[row.ID] = row
		}
	}
	if len(byID) == 0 {
		return nil, nil
	}
	out := make([]dbgen.RagSearchLexicalRow, 0, len(byID))
	for _, row := range byID {
		out = append(out, row)
	}
	slices.SortStableFunc(out, func(a, b dbgen.RagSearchLexicalRow) int {
		if order := cmp.Compare(b.LexScore, a.LexScore); order != 0 {
			return order
		}
		if order := cmp.Compare(a.Authority, b.Authority); order != 0 {
			return order
		}
		return cmp.Compare(a.ID, b.ID)
	})
	if len(out) > candLimit {
		out = out[:candLimit]
	}
	return out, nil
}

func splitUniqueNonEmptyLines(raw string) []string {
	parts := strings.Split(raw, "\n")
	seen := make(map[string]struct{}, len(parts))
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		clean := strings.TrimSpace(part)
		if clean == "" {
			continue
		}
		if _, dup := seen[clean]; dup {
			continue
		}
		seen[clean] = struct{}{}
		out = append(out, clean)
	}
	return out
}

func extractRAGFallbackTerms(query string) []string {
	fields := strings.FieldsFunc(query, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	seen := make(map[string]struct{}, len(fields))
	terms := make([]string, 0, len(fields))
	for _, field := range fields {
		lower := strings.ToLower(field)
		if utf8.RuneCountInString(lower) < minRAGFallbackTermRunes {
			continue
		}
		if _, dup := seen[lower]; dup {
			continue
		}
		seen[lower] = struct{}{}
		terms = append(terms, field)
	}
	slices.SortStableFunc(terms, func(a, b string) int {
		return cmp.Compare(utf8.RuneCountInString(b), utf8.RuneCountInString(a))
	})
	if len(terms) > maxRAGFallbackTerms {
		terms = terms[:maxRAGFallbackTerms]
	}
	return terms
}

func buildRAGLexicalHits(rows []dbgen.RagSearchLexicalRow) ([]rag.SearchHit, map[string]knowledge.RAGChunkMeta) {
	hits := make([]rag.SearchHit, 0, len(rows))
	meta := make(map[string]knowledge.RAGChunkMeta, len(rows))
	for _, row := range rows {
		cid := strconv.FormatInt(row.ID, 10)
		hits = append(hits, rag.SearchHit{
			ChunkID:      cid,
			DocURI:       row.Uri,
			SourceKey:    row.SourceKey,
			Authority:    int(row.Authority),
			SectionPath:  row.SectionPath,
			Content:      row.Content,
			Score:        row.LexScore,
			LexicalScore: row.LexScore,
		})
		meta[cid] = knowledge.RAGChunkMeta{
			Title:         row.Title,
			ContentSHA256: row.ContentSha256,
			Trust:         row.Trust,
		}
	}
	return hits, meta
}

func buildRAGPromptSnippets(
	ctx context.Context, fused []rag.SearchHit, metaByChunk map[string]knowledge.RAGChunkMeta,
) []coordinator.RAGContextSnippet {
	snippets := make([]coordinator.RAGContextSnippet, 0, len(fused))
	for _, h := range fused {
		if ctx.Err() != nil {
			break
		}
		meta := metaByChunk[h.ChunkID]
		excerpt := redactRAGPromptField(ctx, strings.Join(strings.Fields(h.Content), " "))
		if excerpt == "" {
			continue
		}
		title := redactRAGPromptField(ctx, meta.Title)
		trust := "untrusted"
		if strings.EqualFold(strings.TrimSpace(meta.Trust), "trusted") {
			trust = "trusted"
		}
		snippets = append(snippets, coordinator.RAGContextSnippet{
			SourceKey: h.SourceKey,
			Title:     title,
			Locator:   formatRAGPromptLocator(h.DocURI, h.SectionPath),
			Authority: h.Authority,
			Trust:     trust,
			Score:     h.Score,
			Excerpt:   excerpt,
		})
	}
	return snippets
}

func redactRAGPromptField(ctx context.Context, raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	redacted, _, err := security.Redact(ctx, trimmed)
	if err != nil {
		return ""
	}
	return redacted
}

func formatRAGPromptLocator(docURI, sectionPath string) string {
	uri := strings.TrimSpace(docURI)
	section := strings.TrimSpace(sectionPath)
	if uri == "" || section == "" {
		return uri
	}
	return uri + "#" + section
}
