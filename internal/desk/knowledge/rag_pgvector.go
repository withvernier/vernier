package knowledge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	pgvector "github.com/pgvector/pgvector-go"
	pgxvec "github.com/pgvector/pgvector-go/pgx"

	"vernier/internal/desk/dbgen"
	"vernier/internal/rag"
)

const (
	VectorBackendAuto     = "auto"
	VectorBackendHNSW     = "hnsw"
	VectorBackendPGVector = "pgvector"

	envRAGVectorBackend = "VRN_RAG_VECTOR_BACKEND"
)

var pgIdentRe = regexp.MustCompile(`^[a-z_][a-z0-9_]*$`)

// PGVectorStatus describes whether the optional PostgreSQL pgvector backend is
// available on the current connection pool and which dense backend is active.
type PGVectorStatus struct {
	Available bool   `json:"available"`
	Schema    string `json:"schema,omitempty"`
	Version   string `json:"version,omitempty"`
	Backend   string `json:"backend"`
}

type pgvectorSearchRow struct {
	ChunkID       int64   `json:"chunk_id"`
	DocURI        string  `json:"doc_uri"`
	SourceKey     string  `json:"source_key"`
	Authority     int     `json:"authority"`
	SectionPath   string  `json:"section_path"`
	Content       string  `json:"content"`
	Title         string  `json:"title"`
	ContentSHA256 string  `json:"content_sha256"`
	Trust         string  `json:"trust"`
	Score         float64 `json:"score"`
}

type pgvectorStore interface {
	Probe(ctx context.Context) (PGVectorStatus, error)
	UpsertChunk(ctx context.Context, chunkID int64, model string, vec []float32) error
	CountModel(ctx context.Context, model string) (int64, error)
	Search(ctx context.Context, queryVec []float32, model, sourceKey string, authority, limit int) ([]pgvectorSearchRow, error)
}

type pgvectorState struct {
	modeOverride  string
	storeOverride pgvectorStore
	probed        bool
	status        PGVectorStatus
	syncedModel   string
}

func (s *pgvectorState) resetCache() {
	s.probed = false
	s.status = PGVectorStatus{}
	s.syncedModel = ""
}

func isPGUndefinedTypeError(err error) bool {
	var pgErr *pgconn.PgError
	// 42704: undefined_object (e.g. type "vector" does not exist)
	return errors.As(err, &pgErr) && pgErr.Code == "42704"
}

// RegisterPGVectorTypes registers pgvector codecs on a pgx connection when the
// vector extension type exists on the database search_path. On zero-config
// local PostgreSQL 17 without pgvector it returns (false, nil).
func RegisterPGVectorTypes(ctx context.Context, conn *pgx.Conn) (bool, error) {
	if conn == nil {
		return false, errors.New("pgvector: nil pgx connection")
	}
	if _, ok := conn.TypeMap().TypeForName("vector"); ok {
		return true, nil
	}
	inTx := conn.PgConn() != nil && conn.PgConn().TxStatus() == 'T'
	if inTx {
		if _, err := conn.Exec(ctx, "SAVEPOINT vrn_pgvector_probe"); err != nil {
			return false, err
		}
	}
	_, loadErr := conn.LoadType(ctx, "vector")
	if inTx {
		if loadErr != nil {
			_, _ = conn.Exec(ctx, "ROLLBACK TO SAVEPOINT vrn_pgvector_probe")
		}
		_, _ = conn.Exec(ctx, "RELEASE SAVEPOINT vrn_pgvector_probe")
	}
	if loadErr != nil {
		if isPGUndefinedTypeError(loadErr) {
			return false, nil
		}
		var pgErr *pgconn.PgError
		if errors.As(loadErr, &pgErr) || errors.Is(loadErr, context.Canceled) || errors.Is(loadErr, context.DeadlineExceeded) || conn.IsClosed() {
			return false, loadErr
		}
	}
	if err := pgxvec.RegisterTypes(ctx, conn); err != nil {
		return false, err
	}
	return true, nil
}

func registerPGVectorConn(ctx context.Context, conn *pgx.Conn, extSchema string) (bool, error) {
	ok, err := RegisterPGVectorTypes(ctx, conn)
	if ok || err != nil {
		return ok, err
	}
	schema := strings.TrimSpace(extSchema)
	if schema == "" || schema == "ctx_next" || !pgIdentRe.MatchString(schema) {
		return false, nil
	}
	var registered bool
	txErr := pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
		stmt := fmt.Sprintf("SET LOCAL search_path = ctx_next, %s, pg_catalog", pgx.Identifier{schema}.Sanitize())
		if _, execErr := tx.Exec(ctx, stmt); execErr != nil {
			return execErr
		}
		var regErr error
		registered, regErr = RegisterPGVectorTypes(ctx, conn)
		return regErr
	})
	if txErr != nil {
		return false, txErr
	}
	return registered, nil
}

type pgPGVectorStore struct {
	pool      *pgxpool.Pool
	extSchema string
}

func (s *pgPGVectorStore) Probe(ctx context.Context) (PGVectorStatus, error) {
	if s == nil || s.pool == nil {
		return PGVectorStatus{Backend: VectorBackendHNSW}, nil
	}
	var avail bool
	var schema, version string
	err := s.pool.QueryRow(ctx, "CALL ctx_next.rag_pgvector_status(NULL, NULL, NULL)").Scan(&avail, &schema, &version)
	if err != nil {
		if isPGMissingRoutineError(err) {
			return PGVectorStatus{Backend: VectorBackendHNSW}, nil
		}
		return PGVectorStatus{Backend: VectorBackendHNSW}, err
	}
	status := PGVectorStatus{
		Available: avail,
		Schema:    schema,
		Version:   version,
		Backend:   VectorBackendHNSW,
	}
	if avail {
		status.Backend = VectorBackendPGVector
		s.extSchema = schema
	}
	return status, nil
}

func (s *pgPGVectorStore) withRegisteredConn(ctx context.Context, fn func(*pgx.Conn) error) error {
	if s == nil || s.pool == nil {
		return errors.New("pgvector: pool is nil")
	}
	pooled, err := s.pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer pooled.Release()
	ok, err := registerPGVectorConn(ctx, pooled.Conn(), s.extSchema)
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("pgvector: vector type is not registered in database")
	}
	return fn(pooled.Conn())
}

func (s *pgPGVectorStore) UpsertChunk(ctx context.Context, chunkID int64, model string, vec []float32) error {
	if len(vec) == 0 {
		return errors.New("pgvector: empty embedding vector")
	}
	return s.withRegisteredConn(ctx, func(conn *pgx.Conn) error {
		_, err := conn.Exec(
			ctx,
			"CALL ctx_next.rag_pgvector_upsert($1, $2, $3, $4)",
			chunkID, model, int32(len(vec)), pgvector.NewVector(vec),
		)
		return err
	})
}

func (s *pgPGVectorStore) CountModel(ctx context.Context, model string) (int64, error) {
	if s == nil || s.pool == nil {
		return 0, errors.New("pgvector: pool is nil")
	}
	var total int64
	err := s.pool.QueryRow(ctx, "CALL ctx_next.rag_pgvector_count($1, NULL)", model).Scan(&total)
	return total, err
}

func (s *pgPGVectorStore) Search(ctx context.Context, queryVec []float32, model, sourceKey string, authority, limit int) ([]pgvectorSearchRow, error) {
	if len(queryVec) == 0 || limit <= 0 {
		return nil, nil
	}
	var raw []byte
	err := s.withRegisteredConn(ctx, func(conn *pgx.Conn) error {
		return conn.QueryRow(
			ctx,
			"CALL ctx_next.rag_pgvector_search($1, $2, $3, $4, $5, $6, NULL)",
			pgvector.NewVector(queryVec), model, int32(len(queryVec)), sourceKey, int16(authority), int32(limit),
		).Scan(&raw)
	})
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return nil, nil
	}
	var rows []pgvectorSearchRow
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil, fmt.Errorf("pgvector: decode search rows: %w", err)
	}
	return rows, nil
}

func isPGMissingRoutineError(err error) bool {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		// 42883: undefined_function, 42P01: undefined_table, 3F000: invalid_schema_name
		return pgErr.Code == "42883" || pgErr.Code == "42P01" || pgErr.Code == "3F000"
	}
	return false
}

// SetVectorBackendMode overrides VRN_RAG_VECTOR_BACKEND for this RAGService.
// Supported modes: "auto" (default), "hnsw" (or "local"/"memory"), "pgvector".
func (st *RAGService) SetVectorBackendMode(mode string) {
	st.mu.Lock()
	st.pgvec.modeOverride = strings.ToLower(strings.TrimSpace(mode))
	st.pgvec.resetCache()
	st.vecLoaded, st.vecIndex, st.vecMeta, st.vecModel = false, nil, nil, ""
	st.mu.Unlock()
}

func (st *RAGService) setPGVectorStore(store pgvectorStore) {
	st.mu.Lock()
	st.pgvec.storeOverride = store
	st.pgvec.resetCache()
	st.mu.Unlock()
}

func (st *RAGService) resolveVectorBackendMode() string {
	st.mu.RLock()
	mode := st.pgvec.modeOverride
	st.mu.RUnlock()
	if mode == "" {
		ragCfg, _, err := st.loadEffectiveConfigs()
		if err == nil {
			mode = strings.ToLower(strings.TrimSpace(ragCfg.VectorBackend))
		}
	}
	switch mode {
	case "hnsw", "local", "memory":
		return VectorBackendHNSW
	case "pgvector":
		return VectorBackendPGVector
	default:
		return VectorBackendAuto
	}
}

func (st *RAGService) currentPGVectorStore(extSchema string) pgvectorStore {
	st.mu.RLock()
	override := st.pgvec.storeOverride
	st.mu.RUnlock()
	if override != nil {
		return override
	}
	if st.db == nil {
		return nil
	}
	return &pgPGVectorStore{pool: st.db, extSchema: extSchema}
}

// VectorBackendStatus reports the active dense vector backend ("pgvector" or "hnsw")
// and pgvector extension metadata when available.
func (st *RAGService) VectorBackendStatus(ctx context.Context) PGVectorStatus {
	mode := st.resolveVectorBackendMode()
	if mode == VectorBackendHNSW {
		return PGVectorStatus{Available: false, Backend: VectorBackendHNSW}
	}
	st.mu.RLock()
	if st.pgvec.probed {
		status := st.pgvec.status
		st.mu.RUnlock()
		return status
	}
	st.mu.RUnlock()

	store := st.currentPGVectorStore("")
	if store == nil {
		return PGVectorStatus{Available: false, Backend: VectorBackendHNSW}
	}
	status, err := store.Probe(ctx)
	if err != nil {
		slog.Warn("RAG pgvector probe failed; falling back to local HNSW", "error", err)
		return PGVectorStatus{Available: false, Backend: VectorBackendHNSW}
	}
	if status.Available {
		status.Backend = VectorBackendPGVector
	} else {
		status.Backend = VectorBackendHNSW
		if mode == VectorBackendPGVector {
			slog.Warn("VRN_RAG_VECTOR_BACKEND=pgvector requested, but pgvector extension is unavailable; falling back to local HNSW")
		}
	}
	st.mu.Lock()
	st.pgvec.probed = true
	st.pgvec.status = status
	st.mu.Unlock()
	return status
}

func (st *RAGService) mirrorChunkToPGVector(ctx context.Context, chunkID int64, model string, vec []float32) {
	status := st.VectorBackendStatus(ctx)
	if !status.Available || status.Backend != VectorBackendPGVector {
		return
	}
	store := st.currentPGVectorStore(status.Schema)
	if store == nil {
		return
	}
	if err := store.UpsertChunk(ctx, chunkID, model, vec); err != nil {
		slog.Warn("RAG pgvector chunk upsert failed; local HNSW remains available", "chunk_id", chunkID, "model", model, "error", err)
	}
}

func (st *RAGService) ensurePGVectorModelSynced(ctx context.Context, store pgvectorStore, model string) (int64, error) {
	st.mu.RLock()
	alreadySynced := st.pgvec.syncedModel == model && model != ""
	st.mu.RUnlock()

	count, err := store.CountModel(ctx, model)
	if err != nil {
		return 0, err
	}
	if count > 0 || alreadySynced || st.db == nil {
		if count > 0 {
			st.mu.Lock()
			st.pgvec.syncedModel = model
			st.mu.Unlock()
		}
		return count, nil
	}

	rows, err := dbgen.New(st.db).RagListEmbeddedChunks(ctx, model)
	if err != nil {
		return 0, err
	}
	var synced int64
	for _, row := range rows {
		vec, decErr := rag.DecodeVector(row.Embedding)
		if decErr != nil || len(vec) == 0 {
			continue
		}
		if err := store.UpsertChunk(ctx, row.ID, model, vec); err != nil {
			return 0, err
		}
		synced++
	}
	st.mu.Lock()
	st.pgvec.syncedModel = model
	st.mu.Unlock()
	return synced, nil
}

func (st *RAGService) searchDensePGVector(ctx context.Context, emb rag.Embedder, query, sourceKey string, authority, candLimit int, metaByChunk map[string]RAGChunkMeta) (string, []rag.SearchHit, bool) {
	status := st.VectorBackendStatus(ctx)
	if !status.Available || status.Backend != VectorBackendPGVector {
		return "", nil, false
	}
	store := st.currentPGVectorStore(status.Schema)
	if store == nil {
		return "", nil, false
	}
	model := emb.Model()
	count, err := st.ensurePGVectorModelSynced(ctx, store, model)
	if err != nil {
		slog.Warn("RAG pgvector sync failed; falling back to local HNSW", "model", model, "error", err)
		return "", nil, false
	}
	if count == 0 {
		return "lexical_only", nil, true
	}
	qVecs, err := emb.Embed(ctx, []string{query})
	if err != nil || len(qVecs) != 1 || len(qVecs[0]) == 0 {
		return "lexical_only", nil, true
	}
	rows, err := store.Search(ctx, qVecs[0], model, sourceKey, authority, candLimit)
	if err != nil {
		slog.Warn("RAG pgvector search failed; falling back to local HNSW", "model", model, "error", err)
		return "", nil, false
	}
	hits := make([]rag.SearchHit, 0, len(rows))
	for _, row := range rows {
		cid := strconv.FormatInt(row.ChunkID, 10)
		hits = append(hits, rag.SearchHit{
			ChunkID:     cid,
			DocURI:      row.DocURI,
			SourceKey:   row.SourceKey,
			Authority:   row.Authority,
			SectionPath: row.SectionPath,
			Content:     row.Content,
			Score:       row.Score,
			VectorScore: row.Score,
		})
		if _, exists := metaByChunk[cid]; !exists {
			metaByChunk[cid] = RAGChunkMeta{
				Title:         row.Title,
				ContentSHA256: row.ContentSHA256,
				Trust:         row.Trust,
			}
		}
	}
	return "hybrid", hits, true
}
