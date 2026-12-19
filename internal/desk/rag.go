package desk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/rag"
	"vernier/internal/runtimeconfig"
	"vernier/internal/security"
)

var (
	ragSourceKeyRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	ragStatesMu    sync.Mutex
	ragStates      = make(map[*App]*ragAppState)
)

func init() {
	opOnly, readRoles := []PrincipalRole{RoleOperator}, []PrincipalRole{RoleOperator, RoleAgent}
	routes := []struct {
		method, path string
		roles        []PrincipalRole
		fn           func(*App, http.ResponseWriter, *http.Request)
	}{
		{http.MethodGet, "/api/rag/sources", readRoles, (*App).handleRAGListSources},
		{http.MethodPost, "/api/rag/sources", opOnly, (*App).handleRAGUpsertSource},
		{http.MethodDelete, "/api/rag/sources/{key}", opOnly, (*App).handleRAGDeleteSource},
		{http.MethodPost, "/api/rag/reindex", opOnly, (*App).handleRAGReindex},
		{http.MethodGet, "/api/rag/search", readRoles, (*App).handleRAGSearch},
		{http.MethodGet, "/api/rag/read", readRoles, (*App).handleRAGRead},
	}
	RegisterFeatureMux("rag", func(mux *http.ServeMux, a *App) {
		for _, rt := range routes {
			fn := rt.fn
			mux.HandleFunc(rt.method+" "+rt.path, func(w http.ResponseWriter, r *http.Request) {
				if a == nil || a.db == nil {
					writeSecurityError(w, r, http.StatusServiceUnavailable, "База данных недоступна.")
					return
				}
				fn(a, w, r)
			})
		}
	})
	for _, rt := range routes {
		RegisterRouteACL(RouteACLRule{Method: rt.method, Path: rt.path, AllowedRoles: rt.roles})
	}
}

type ragChunkMeta struct{ Title, ContentSHA256, Trust string }

type ragAppState struct {
	mu        sync.RWMutex
	embedder  rag.Embedder
	runtime   ragRuntimeState
	vecIndex  *rag.MemoryVectorIndex
	vecMeta   map[string]ragChunkMeta
	vecModel  string
	vecLoaded bool
}

type ragReindexResponse struct {
	IndexedDocs       int    `json:"indexed_docs"`
	IndexedChunks     int    `json:"indexed_chunks"`
	EmbeddedChunks    int    `json:"embedded_chunks"`
	SkippedUnchanged  int    `json:"skipped_unchanged"`
	SkippedTooLarge   int    `json:"skipped_too_large"`
	SkippedExcluded   int    `json:"skipped_excluded"`
	SkippedExtractor  int    `json:"skipped_extractor"`
	SkippedPDFTimeout int    `json:"skipped_pdf_timeout"`
	Mode              string `json:"mode"`
}

func (a *App) ragState() *ragAppState {
	ragStatesMu.Lock()
	defer ragStatesMu.Unlock()
	if st, ok := ragStates[a]; ok {
		return st
	}
	st := &ragAppState{}
	ragStates[a] = st
	return st
}

// SetRAGEmbedder overrides the RAG dense embedder for this App instance.
func (a *App) SetRAGEmbedder(emb rag.Embedder) {
	st := a.ragState()
	st.mu.Lock()
	st.embedder, st.vecLoaded, st.vecIndex, st.vecMeta, st.vecModel = emb, false, nil, nil, ""
	st.mu.Unlock()
}

func (a *App) resetRAGVecCache() {
	st := a.ragState()
	st.mu.Lock()
	st.vecLoaded, st.vecIndex, st.vecMeta, st.vecModel = false, nil, nil, ""
	st.mu.Unlock()
}

func (a *App) resolveRAGEmbedder() rag.Embedder {
	return a.resolveRAGEmbedderRuntime()
}

func (a *App) handleRAGListSources(w http.ResponseWriter, r *http.Request) {
	rows, err := dbgen.New(a.db).RagListSources(r.Context())
	if err != nil {
		writeSecurityError(w, r, http.StatusInternalServerError, internalAPIErrorMessage)
		return
	}
	sources := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		sources = append(sources, ragSourceToMap(row))
	}
	writeArtifactJSON(w, http.StatusOK, map[string]any{
		"sources":  sources,
		"embedder": a.ragEmbedderStatusMap(r.Context()),
		"runtime":  a.ragRuntimeStatus(),
	})
}

func (a *App) handleRAGUpsertSource(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SourceKey    string   `json:"source_key"`
		Title        string   `json:"title"`
		RootPath     string   `json:"root_path"`
		Authority    int      `json:"authority"`
		Trust        string   `json:"trust"`
		IncludeGlobs []string `json:"include_globs"`
	}
	if err := decodeJSONRequest(r, &req); err != nil {
		writeSecurityError(w, r, http.StatusBadRequest, "Некорректный JSON-запрос.")
		return
	}
	key, title, rootPath, trust := strings.TrimSpace(req.SourceKey), strings.TrimSpace(req.Title), strings.TrimSpace(req.RootPath), strings.ToLower(strings.TrimSpace(req.Trust))
	if title == "" {
		title = key
	}
	if trust == "" {
		trust = "trusted"
	}
	cleanRoot := filepath.Clean(rootPath)
	info, statErr := os.Stat(cleanRoot)
	if !ragSourceKeyRe.MatchString(key) || !filepath.IsAbs(rootPath) || statErr != nil || !info.IsDir() ||
		req.Authority < rag.AuthorityNormative || req.Authority > rag.AuthorityHistorical || (trust != "trusted" && trust != "untrusted") {
		writeSecurityError(w, r, http.StatusBadRequest, "Проверьте source_key, существующий абсолютный root_path, authority (1..4) и trust.")
		return
	}
	globs := slices.DeleteFunc(append([]string{}, req.IncludeGlobs...), func(s string) bool { return strings.TrimSpace(s) == "" })
	for i := range globs {
		globs[i] = strings.TrimSpace(globs[i])
	}
	globsJSON, _ := json.Marshal(globs)
	q := dbgen.New(a.db)
	if _, err := q.RagUpsertSource(r.Context(), dbgen.RagUpsertSourceParams{
		SourceKey: key, Title: title, RootPath: cleanRoot, Authority: int16(req.Authority), Trust: trust, IncludeGlobs: globsJSON,
	}); err != nil {
		writeSecurityError(w, r, http.StatusInternalServerError, internalAPIErrorMessage)
		return
	}
	row, err := q.RagGetSource(r.Context(), key)
	if err != nil {
		writeSecurityError(w, r, http.StatusInternalServerError, internalAPIErrorMessage)
		return
	}
	a.resetRAGVecCache()
	writeArtifactJSON(w, http.StatusOK, map[string]any{"source": ragSourceToMap(dbgen.RagListSourcesRow(row))})
}

func (a *App) handleRAGDeleteSource(w http.ResponseWriter, r *http.Request) {
	key := strings.TrimSpace(r.PathValue("key"))
	if key == "" {
		writeSecurityError(w, r, http.StatusBadRequest, "Укажите ключ источника.")
		return
	}
	if rows, err := dbgen.New(a.db).RagDeleteSource(r.Context(), key); err != nil {
		writeSecurityError(w, r, http.StatusInternalServerError, internalAPIErrorMessage)
	} else if rows == 0 {
		writeSecurityError(w, r, http.StatusNotFound, "Источник RAG не найден.")
	} else {
		a.resetRAGVecCache()
		writeArtifactJSON(w, http.StatusOK, map[string]any{"deleted": true})
	}
}

func (a *App) handleRAGReindex(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SourceKey string `json:"source_key"`
		Force     bool   `json:"force"`
	}
	if r.Body != nil {
		if raw, err := io.ReadAll(io.LimitReader(r.Body, 64<<10)); err != nil || (len(strings.TrimSpace(string(raw))) > 0 && json.Unmarshal(raw, &req) != nil) {
			writeSecurityError(w, r, http.StatusBadRequest, "Некорректный JSON-запрос.")
			return
		}
	}
	profile, err := runtimeconfig.Load()
	if err != nil {
		writeSecurityError(w, r, http.StatusInternalServerError, err.Error())
		return
	}
	sources, err := dbgen.New(a.db).RagListSources(r.Context())
	if err != nil {
		writeSecurityError(w, r, http.StatusInternalServerError, internalAPIErrorMessage)
		return
	}
	if sk := strings.TrimSpace(req.SourceKey); sk != "" {
		sources = slices.DeleteFunc(sources, func(s dbgen.RagListSourcesRow) bool { return s.SourceKey != sk })
		if len(sources) == 0 {
			writeSecurityError(w, r, http.StatusNotFound, "Источник RAG не найден.")
			return
		}
	}
	emb := a.resolveRAGEmbedder()
	embedAvail := emb != nil && emb.Available(r.Context())
	pdf := rag.DefaultPDFToTextConverter()
	pdf.Timeout = profile.Integrations.PDFTimeout
	extract := rag.ExtractOptions{PDFConverter: pdf, MaxFileBytes: int64(profile.Integrations.MaxFileBytes)}
	resp := ragReindexResponse{Mode: "lexical_only"}
	for _, src := range sources {
		if err := a.reindexRAGSource(r.Context(), src, req.Force, emb, &embedAvail, &resp, extract); err != nil {
			writeSecurityError(w, r, http.StatusInternalServerError, fmt.Sprintf("Ошибка переиндексации %s: %v", src.SourceKey, err))
			return
		}
	}
	if embedAvail {
		resp.Mode = "hybrid"
	}
	a.resetRAGVecCache()
	writeArtifactJSON(w, http.StatusOK, resp)
}

func (a *App) reindexRAGSource(ctx context.Context, src dbgen.RagListSourcesRow, force bool, emb rag.Embedder, embedAvail *bool, stats *ragReindexResponse, extract rag.ExtractOptions) error {
	scanRes, err := rag.ScanDir(ctx, src.RootPath, rag.ScanOptions{IncludeGlobs: unmarshalJSONSlice[string](src.IncludeGlobs), MaxFileSize: extract.MaxFileBytes})
	if err != nil {
		return err
	}
	q := dbgen.New(a.db)
	existingRows, err := q.RagListDocsBySource(ctx, src.SourceKey)
	if err != nil {
		return err
	}
	stats.SkippedTooLarge += scanRes.SkippedTooLarge
	stats.SkippedExcluded += scanRes.Skipped - scanRes.SkippedTooLarge
	existingSHA := make(map[string]string, len(existingRows))
	for _, row := range existingRows {
		existingSHA[row.RelPath] = row.ContentSha256
	}
	keepPaths := make([]string, 0, len(scanRes.Files))
	for _, f := range scanRes.Files {
		if !force && existingSHA[f.RelPath] == f.ContentSHA256 {
			stats.SkippedUnchanged++
		} else if err := a.indexSingleRAGFile(ctx, src, f, stats, extract); err != nil {
			if errors.Is(err, rag.ErrFileTooLarge) {
				stats.SkippedTooLarge++
				continue
			}
			return err
		}
		keepPaths = append(keepPaths, f.RelPath)
	}
	if err := q.RagDeleteStaleDocuments(ctx, dbgen.RagDeleteStaleDocumentsParams{SourceKey: src.SourceKey, KeepRelPaths: keepPaths}); err != nil {
		return err
	}
	if err := backfillRAGSourceEmbeddings(ctx, q, src.SourceKey, emb, embedAvail, stats); err != nil {
		return err
	}
	return q.RagTouchSourceIndexedAt(ctx, src.SourceKey)
}

func (a *App) indexSingleRAGFile(ctx context.Context, src dbgen.RagListSourcesRow, f rag.ScannedFile, stats *ragReindexResponse, opts rag.ExtractOptions) error {
	extracted, err := rag.ExtractFile(ctx, src.RootPath, f.RelPath, opts)
	if err != nil {
		if errors.Is(err, rag.ErrUnsupportedFormat) || errors.Is(err, rag.ErrPDFConverterUnavailable) {
			stats.SkippedExtractor++
			return nil
		}
		if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
			stats.SkippedPDFTimeout++
			return nil
		}
		return err
	}
	uri, tainted := "rag://"+src.SourceKey+"/"+f.RelPath, false
	if src.Trust == "untrusted" {
		if rep, aErr := security.AuditText(ctx, uri, extracted.Title+"\n"+extracted.Markdown); aErr == nil && len(rep.Findings) > 0 {
			tainted = true
		}
	}
	redTitle, _, err := security.Redact(ctx, extracted.Title)
	if err != nil {
		return err
	}
	redMD, _, err := security.Redact(ctx, extracted.Markdown)
	if err != nil {
		return err
	}
	_, toc := rag.BuildSectionsAndTOC(redMD)
	if toc == nil {
		toc = []rag.TOCEntry{}
	}
	tocJSON, _ := json.Marshal(toc)
	chunks := rag.ChunkMarkdown(redMD, rag.ChunkOptions{SourceKey: src.SourceKey, AuthorityLabel: rag.AuthorityLabel(int(src.Authority)), RelPath: f.RelPath})
	if err = pgx.BeginFunc(ctx, a.db, func(tx pgx.Tx) error {
		txQ := dbgen.New(tx)
		docID, uErr := txQ.RagUpsertDocument(ctx, dbgen.RagUpsertDocumentParams{
			SourceKey: src.SourceKey, RelPath: f.RelPath, Uri: uri, Title: redTitle,
			ContentSha256: f.ContentSHA256, SizeBytes: f.SizeBytes, TocJson: tocJSON, RawMarkdown: redMD, Tainted: tainted,
		})
		if uErr != nil {
			return uErr
		}
		if err := txQ.RagDeleteChunksByDoc(ctx, docID); err != nil {
			return err
		}
		for _, ch := range chunks {
			if _, err := txQ.RagInsertChunk(ctx, dbgen.RagInsertChunkParams{
				DocID: docID, SourceKey: src.SourceKey, ChunkIdx: int32(ch.Index),
				SectionPath: ch.SectionPath, Content: ch.Content, EmbedText: ch.EmbedText,
			}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	stats.IndexedDocs++
	stats.IndexedChunks += len(chunks)
	return nil
}

func backfillRAGSourceEmbeddings(ctx context.Context, q *dbgen.Queries, sourceKey string, emb rag.Embedder, embedAvail *bool, stats *ragReindexResponse) error {
	if !*embedAvail || emb == nil {
		return nil
	}
	model := emb.Model()
	for {
		rows, err := q.RagListUnembeddedChunks(ctx, dbgen.RagListUnembeddedChunksParams{SourceKey: sourceKey, TargetModel: model, RowLimit: 64})
		if err != nil || len(rows) == 0 {
			return err
		}
		texts := make([]string, len(rows))
		for i, row := range rows {
			texts[i] = row.EmbedText
		}
		vecs, embErr := emb.Embed(ctx, texts)
		if embErr != nil || len(vecs) != len(rows) {
			*embedAvail = false
			return nil
		}
		for i, row := range rows {
			if len(vecs[i]) == 0 {
				continue
			}
			if err := q.RagUpdateChunkEmbedding(ctx, dbgen.RagUpdateChunkEmbeddingParams{
				ID: row.ID, Embedding: rag.EncodeVector(vecs[i]), EmbeddingDim: int32(len(vecs[i])), EmbeddingModel: model,
			}); err != nil {
				return err
			}
			stats.EmbeddedChunks++
		}
	}
}

func (a *App) handleRAGSearch(w http.ResponseWriter, r *http.Request) {
	qVal, sourceKey := strings.TrimSpace(r.URL.Query().Get("q")), strings.TrimSpace(r.URL.Query().Get("source"))
	authority, aErr := parseRangeInt(r.URL.Query().Get("authority"), 1, 4, 0)
	limit, lErr := parseRangeInt(r.URL.Query().Get("limit"), 1, 50, 8)
	if qVal == "" || aErr != nil || lErr != nil {
		writeSecurityError(w, r, http.StatusBadRequest, "Проверьте параметры q, authority (1..4) и limit (1..50).")
		return
	}
	candLimit := max(limit*4, 32)
	lexRows, err := dbgen.New(a.db).RagSearchLexical(r.Context(), dbgen.RagSearchLexicalParams{
		Query: qVal, SourceKey: sourceKey, Authority: int16(authority), RowLimit: int32(candLimit),
	})
	if err != nil {
		writeSecurityError(w, r, http.StatusInternalServerError, internalAPIErrorMessage)
		return
	}
	lexHits, metaByChunk := make([]rag.SearchHit, 0, len(lexRows)), make(map[string]ragChunkMeta, len(lexRows))
	for _, row := range lexRows {
		cid := strconv.FormatInt(row.ID, 10)
		lexHits = append(lexHits, rag.SearchHit{
			ChunkID: cid, DocURI: row.Uri, SourceKey: row.SourceKey, Authority: int(row.Authority),
			SectionPath: row.SectionPath, Content: row.Content, Score: row.LexScore, LexicalScore: row.LexScore,
		})
		metaByChunk[cid] = ragChunkMeta{Title: row.Title, ContentSHA256: row.ContentSha256, Trust: row.Trust}
	}
	mode, denseHits := a.searchRAGDense(r.Context(), qVal, sourceKey, authority, candLimit, metaByChunk)
	fused := a.fuseAndRerankRAGHits(r.Context(), qVal, lexHits, denseHits, limit)
	hits := make([]map[string]any, 0, len(fused))
	for _, h := range fused {
		m := metaByChunk[h.ChunkID]
		title, _, _ := security.Redact(r.Context(), m.Title)
		clean := strings.Join(strings.Fields(h.Content), " ")
		if utf8.RuneCountInString(clean) > 320 {
			clean = string([]rune(clean)[:320]) + "..."
		}
		snip, _, _ := security.Redact(r.Context(), clean)
		hits = append(hits, map[string]any{
			"uri": h.DocURI, "source_key": h.SourceKey, "title": title, "section_path": h.SectionPath,
			"authority": h.Authority, "trust": m.Trust, "score": h.Score, "content_sha256": m.ContentSHA256, "snippet": snip,
		})
	}
	writeArtifactJSON(w, http.StatusOK, map[string]any{"mode": mode, "hits": hits})
}

func (a *App) searchRAGDense(ctx context.Context, query, sourceKey string, authority, candLimit int, metaByChunk map[string]ragChunkMeta) (string, []rag.SearchHit) {
	emb := a.resolveRAGEmbedder()
	if emb == nil || !emb.Available(ctx) {
		return "lexical_only", nil
	}
	vecIdx, vecMeta, err := a.ensureRAGVectorIndex(ctx, emb.Model())
	if err != nil || vecIdx == nil || vecIdx.Len() == 0 {
		return "lexical_only", nil
	}
	qVecs, err := emb.Embed(ctx, []string{query})
	if err != nil || len(qVecs) != 1 || len(qVecs[0]) == 0 {
		return "lexical_only", nil
	}
	filter := rag.SearchFilter{MinAuthority: authority, MaxAuthority: authority}
	if sourceKey != "" {
		filter.SourceKeys = []string{sourceKey}
	}
	for k, v := range vecMeta {
		if _, exists := metaByChunk[k]; !exists {
			metaByChunk[k] = v
		}
	}
	return "hybrid", vecIdx.Search(qVecs[0], filter, candLimit)
}

func (a *App) ensureRAGVectorIndex(ctx context.Context, model string) (*rag.MemoryVectorIndex, map[string]ragChunkMeta, error) {
	st := a.ragState()
	st.mu.RLock()
	if st.vecLoaded && st.vecModel == model {
		idx, meta := st.vecIndex, st.vecMeta
		st.mu.RUnlock()
		return idx, meta, nil
	}
	st.mu.RUnlock()
	rows, err := dbgen.New(a.db).RagListEmbeddedChunks(ctx, model)
	if err != nil {
		return nil, nil, err
	}
	idx, meta, records := rag.NewMemoryVectorIndex(), make(map[string]ragChunkMeta, len(rows)), make([]rag.VectorRecord, 0, len(rows))
	for _, row := range rows {
		if vec, decErr := rag.DecodeVector(row.Embedding); decErr == nil && len(vec) > 0 {
			cid := strconv.FormatInt(row.ID, 10)
			records = append(records, rag.VectorRecord{
				ChunkID: cid, DocURI: row.Uri, SourceKey: row.SourceKey, Authority: int(row.Authority), SectionPath: row.SectionPath, Content: row.Content, Vector: vec,
			})
			meta[cid] = ragChunkMeta{Title: row.Title, ContentSHA256: row.ContentSha256, Trust: row.Trust}
		}
	}
	idx.Upsert(records...)
	st.mu.Lock()
	st.vecIndex, st.vecMeta, st.vecModel, st.vecLoaded = idx, meta, model, true
	st.mu.Unlock()
	return idx, meta, nil
}

func (a *App) handleRAGRead(w http.ResponseWriter, r *http.Request) {
	rawURI, section := strings.TrimSpace(r.URL.Query().Get("uri")), strings.TrimSpace(r.URL.Query().Get("section"))
	maxBytes, mErr := parseRangeInt(r.URL.Query().Get("max_bytes"), 1, 256<<10, 12000)
	if rawURI == "" || mErr != nil {
		writeSecurityError(w, r, http.StatusBadRequest, "Проверьте параметры uri и max_bytes.")
		return
	}
	wantTOC := r.URL.Query().Get("toc") == "1" || strings.EqualFold(r.URL.Query().Get("toc"), "true")
	q := dbgen.New(a.db)
	doc, err := q.RagGetDocumentByURI(r.Context(), rawURI)
	var fragment string
	if errors.Is(err, pgx.ErrNoRows) {
		if base, frag, ok := strings.Cut(rawURI, "#"); ok && base != "" {
			doc, err = q.RagGetDocumentByURI(r.Context(), base)
			fragment = frag
		}
	}
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeSecurityError(w, r, http.StatusNotFound, "Документ RAG не найден.")
		} else {
			writeSecurityError(w, r, http.StatusInternalServerError, internalAPIErrorMessage)
		}
		return
	}
	content := truncateRAGUTF8(doc.RawMarkdown, maxBytes)
	switch {
	case section != "":
		secText, _, ok := rag.ReadSection(doc.RawMarkdown, section, maxBytes)
		if !ok {
			writeSecurityError(w, r, http.StatusNotFound, "Секция документа не найдена.")
			return
		}
		content = secText
	case wantTOC:
		content = ""
	case fragment != "":
		if secText, _, ok := rag.ReadSection(doc.RawMarkdown, fragment, maxBytes); ok {
			content = secText
		}
	}
	redTitle, _, _ := security.Redact(r.Context(), doc.Title)
	redContent, _, _ := security.Redact(r.Context(), content)
	writeArtifactJSON(w, http.StatusOK, map[string]any{
		"uri": doc.Uri, "title": redTitle, "content_sha256": doc.ContentSha256,
		"authority": int(doc.Authority), "trust": doc.Trust, "tainted": doc.Tainted,
		"toc": unmarshalJSONSlice[rag.TOCEntry](doc.TocJson), "content": redContent,
	})
}

func ragSourceToMap(row dbgen.RagListSourcesRow) map[string]any {
	m := map[string]any{
		"source_key": row.SourceKey, "title": row.Title, "root_path": row.RootPath,
		"authority": int(row.Authority), "trust": row.Trust,
		"include_globs": unmarshalJSONSlice[string](row.IncludeGlobs),
		"doc_count":     row.DocCount, "chunk_count": row.ChunkCount, "embedded_count": row.EmbeddedCount,
	}
	if row.LastIndexedAt != nil && !row.LastIndexedAt.IsZero() {
		m["last_indexed_at"] = row.LastIndexedAt.UTC().Format(time.RFC3339)
	}
	return m
}

func unmarshalJSONSlice[T any](raw json.RawMessage) []T {
	out := []T{}
	if len(raw) > 0 && json.Unmarshal(raw, &out) == nil && out != nil {
		return out
	}
	return []T{}
}

func firstEnv(keys ...string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return v
		}
	}
	return ""
}

func parseRangeInt(raw string, minVal, maxVal, defVal int) (int, error) {
	if s := strings.TrimSpace(raw); s == "" {
		return defVal, nil
	} else if v, err := strconv.Atoi(s); err == nil && v >= minVal && v <= maxVal {
		return v, nil
	}
	return 0, errors.New("out of range")
}

func truncateRAGUTF8(s string, maxBytes int) string {
	const notice = "\n... [truncated]"
	if len(s) <= maxBytes {
		return s
	}
	budget, suffix := maxBytes-len(notice), notice
	if budget <= 0 {
		budget, suffix = maxBytes, ""
	}
	for budget > 0 && !utf8.RuneStart(s[budget]) {
		budget--
	}
	return strings.TrimRight(s[:budget], " \t\n") + suffix
}
