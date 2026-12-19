package knowledge

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"sync"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/dbgen"
	"vernier/internal/rag"
	"vernier/internal/security"
)

type RAGChunkMeta struct{ Title, ContentSHA256, Trust string }

func NewRAGService(db *pgxpool.Pool) *RAGService { return &RAGService{db: db} }

type RAGService struct {
	db        *pgxpool.Pool
	mu        sync.RWMutex
	embedder  rag.Embedder
	runtime   ragRuntimeState
	vecIndex  *rag.MemoryVectorIndex
	vecMeta   map[string]RAGChunkMeta
	vecModel  string
	vecLoaded bool
}

type RAGReindexResponse struct {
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

// SetRAGEmbedder overrides the RAG dense embedder for this App instance.
func (st *RAGService) SetRAGEmbedder(emb rag.Embedder) {
	st.mu.Lock()
	st.embedder, st.vecLoaded, st.vecIndex, st.vecMeta, st.vecModel = emb, false, nil, nil, ""
	st.mu.Unlock()
}

func (st *RAGService) ResetVectorCache() {
	st.mu.Lock()
	st.vecLoaded, st.vecIndex, st.vecMeta, st.vecModel = false, nil, nil, ""
	st.mu.Unlock()
}

func (st *RAGService) ReindexSource(ctx context.Context, src dbgen.RagListSourcesRow, force bool, emb rag.Embedder, embedAvail *bool, stats *RAGReindexResponse, extract rag.ExtractOptions) error {
	scanRes, err := rag.ScanDir(ctx, src.RootPath, rag.ScanOptions{IncludeGlobs: DecodeJSONSlice[string](src.IncludeGlobs), MaxFileSize: extract.MaxFileBytes})
	if err != nil {
		return err
	}
	q := dbgen.New(st.db)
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
		} else if err := st.indexSingleRAGFile(ctx, src, f, stats, extract); err != nil {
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

func (st *RAGService) indexSingleRAGFile(ctx context.Context, src dbgen.RagListSourcesRow, f rag.ScannedFile, stats *RAGReindexResponse, opts rag.ExtractOptions) error {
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
	if err = pgx.BeginFunc(ctx, st.db, func(tx pgx.Tx) error {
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

func backfillRAGSourceEmbeddings(ctx context.Context, q *dbgen.Queries, sourceKey string, emb rag.Embedder, embedAvail *bool, stats *RAGReindexResponse) error {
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

func (st *RAGService) SearchDense(ctx context.Context, query, sourceKey string, authority, candLimit int, metaByChunk map[string]RAGChunkMeta) (string, []rag.SearchHit) {
	emb := st.Embedder()
	if emb == nil || !emb.Available(ctx) {
		return "lexical_only", nil
	}
	vecIdx, vecMeta, err := st.ensureRAGVectorIndex(ctx, emb.Model())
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

func (st *RAGService) ensureRAGVectorIndex(ctx context.Context, model string) (*rag.MemoryVectorIndex, map[string]RAGChunkMeta, error) {
	st.mu.RLock()
	if st.vecLoaded && st.vecModel == model {
		idx, meta := st.vecIndex, st.vecMeta
		st.mu.RUnlock()
		return idx, meta, nil
	}
	st.mu.RUnlock()
	rows, err := dbgen.New(st.db).RagListEmbeddedChunks(ctx, model)
	if err != nil {
		return nil, nil, err
	}
	idx, meta, records := rag.NewMemoryVectorIndex(), make(map[string]RAGChunkMeta, len(rows)), make([]rag.VectorRecord, 0, len(rows))
	for _, row := range rows {
		if vec, decErr := rag.DecodeVector(row.Embedding); decErr == nil && len(vec) > 0 {
			cid := strconv.FormatInt(row.ID, 10)
			records = append(records, rag.VectorRecord{
				ChunkID: cid, DocURI: row.Uri, SourceKey: row.SourceKey, Authority: int(row.Authority), SectionPath: row.SectionPath, Content: row.Content, Vector: vec,
			})
			meta[cid] = RAGChunkMeta{Title: row.Title, ContentSHA256: row.ContentSha256, Trust: row.Trust}
		}
	}
	idx.Upsert(records...)
	st.mu.Lock()
	st.vecIndex, st.vecMeta, st.vecModel, st.vecLoaded = idx, meta, model, true
	st.mu.Unlock()
	return idx, meta, nil
}

func DecodeJSONSlice[T any](raw json.RawMessage) []T {
	out := []T{}
	if len(raw) > 0 && json.Unmarshal(raw, &out) == nil && out != nil {
		return out
	}
	return []T{}
}
