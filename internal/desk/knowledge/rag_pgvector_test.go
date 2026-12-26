package knowledge

import (
	"cmp"
	"context"
	"errors"
	"math"
	"os"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	pgvector "github.com/pgvector/pgvector-go"
	pgxvec "github.com/pgvector/pgvector-go/pgx"

	"vernier/internal/desk/dbgen"
	"vernier/internal/rag"
)

func TestPGVectorBinaryCodecRoundTrip(t *testing.T) {
	want := []float32{0.25, -0.5, 0.75, 1.0}
	vec := pgvector.NewVector(want)
	encoded, err := vec.EncodeBinary(nil)
	if err != nil {
		t.Fatalf("EncodeBinary: %v", err)
	}
	var decoded pgvector.Vector
	if err := decoded.DecodeBinary(encoded); err != nil {
		t.Fatalf("DecodeBinary: %v", err)
	}
	if !slices.Equal(decoded.Slice(), want) {
		t.Fatalf("decoded = %v, want %v", decoded.Slice(), want)
	}
	var codec pgxvec.VectorCodec
	if !codec.FormatSupported(pgx.BinaryFormatCode) || !codec.FormatSupported(pgx.TextFormatCode) {
		t.Fatal("VectorCodec must support both binary and text formats")
	}
	if codec.PreferredFormat() != pgx.BinaryFormatCode {
		t.Fatalf("PreferredFormat = %d, want binary", codec.PreferredFormat())
	}
}

func TestPGVectorZeroConfigLocalPG17Fallback(t *testing.T) {
	pool := openIngestDatabase(t)
	ctx := t.Context()

	migSQL, err := os.ReadFile("../sql/migrations/extra/065_rag_pgvector.sql")
	if err != nil {
		t.Fatalf("read 065_rag_pgvector.sql: %v", err)
	}
	// Migration must be idempotent and succeed on zero-config local PG17 without pgvector.
	for i := range 2 {
		if _, err := pool.Exec(ctx, string(migSQL)); err != nil {
			t.Fatalf("apply 065_rag_pgvector.sql (attempt %d): %v", i+1, err)
		}
	}

	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatalf("acquire conn: %v", err)
	}
	registered, regErr := RegisterPGVectorTypes(ctx, conn.Conn())
	conn.Release()
	if regErr != nil {
		t.Fatalf("RegisterPGVectorTypes unexpected error on local PG17: %v", regErr)
	}

	svc := NewRAGService(pool)
	status := svc.VectorBackendStatus(ctx)
	if !registered {
		if status.Available || status.Backend != VectorBackendHNSW {
			t.Fatalf("local PG17 without pgvector: status = %+v, want Available=false Backend=%q", status, VectorBackendHNSW)
		}
	}

	// Seed one embedded chunk in rag_chunks and verify SearchDense works seamlessly.
	seedPGVectorTestChunk(t, pool, "src-local", "docs/spec.md", "Local Spec", 1, "trusted", "test-model", []float32{1, 0, 0, 0})

	emb := &pgvecStubEmbedder{model: "test-model", vec: []float32{1, 0, 0, 0}}
	svc.SetRAGEmbedder(emb)

	// Even if VRN_RAG_VECTOR_BACKEND=pgvector is requested on local PG17, fallback to HNSW succeeds.
	t.Setenv(envRAGVectorBackend, VectorBackendPGVector)
	svc.ResetVectorCache()
	meta := make(map[string]RAGChunkMeta)
	mode, hits := svc.SearchDense(ctx, "spec query", "src-local", 1, 5, meta)
	if mode != "hybrid" || len(hits) != 1 || hits[0].SourceKey != "src-local" {
		t.Fatalf("SearchDense fallback = mode:%q hits:%+v", mode, hits)
	}
	if m := meta[hits[0].ChunkID]; m.Title != "Local Spec" || m.Trust != "trusted" {
		t.Fatalf("unexpected chunk meta: %+v", m)
	}
}

func TestPGVectorBackendSearchSyncAndIsolation(t *testing.T) {
	pool := openIngestDatabase(t)
	ctx := t.Context()

	idA := seedPGVectorTestChunk(t, pool, "proj-a", "docs/a.md", "Doc A", 1, "trusted", "embed-v1", []float32{1, 0, 0, 0})
	idB := seedPGVectorTestChunk(t, pool, "proj-b", "docs/b.md", "Doc B", 2, "untrusted", "embed-v1", []float32{0.9, 0.43589, 0, 0})

	fake := newFakePGVectorStore()
	fake.chunkMeta[idA] = pgvectorSearchRow{ChunkID: idA, DocURI: "rag://proj-a/docs/a.md", SourceKey: "proj-a", Authority: 1, SectionPath: "Intro", Content: "alpha", Title: "Doc A", ContentSHA256: "sha-a", Trust: "trusted"}
	fake.chunkMeta[idB] = pgvectorSearchRow{ChunkID: idB, DocURI: "rag://proj-b/docs/b.md", SourceKey: "proj-b", Authority: 2, SectionPath: "Intro", Content: "beta", Title: "Doc B", ContentSHA256: "sha-b", Trust: "untrusted"}

	svc := NewRAGService(pool)
	svc.setPGVectorStore(fake)
	svc.SetRAGEmbedder(&pgvecStubEmbedder{model: "embed-v1", vec: []float32{1, 0, 0, 0}})

	// Probe caches pgvector availability.
	st1 := svc.VectorBackendStatus(ctx)
	st2 := svc.VectorBackendStatus(ctx)
	if !st1.Available || st1.Backend != VectorBackendPGVector || st1.Schema != "public" || st1.Version != "0.8.0" {
		t.Fatalf("unexpected pgvector status: %+v", st1)
	}
	if st2 != st1 || fake.probeCalls != 1 {
		t.Fatalf("expected cached probe (calls=%d): %+v", fake.probeCalls, st2)
	}

	// First SearchDense backfills existing rag_chunks into pgvector and queries pgvector.
	meta := make(map[string]RAGChunkMeta)
	mode, hits := svc.SearchDense(ctx, "alpha", "", 0, 5, meta)
	if mode != "hybrid" || len(hits) != 2 || fake.searchCalls != 1 || fake.upsertCalls != 2 {
		t.Fatalf("mode=%q hits=%d searchCalls=%d upsertCalls=%d", mode, len(hits), fake.searchCalls, fake.upsertCalls)
	}
	if hits[0].SourceKey != "proj-a" || math.Abs(hits[0].Score-1.0) > 1e-4 {
		t.Fatalf("top hit = %+v, want proj-a with score ~1.0", hits[0])
	}
	if meta[hits[0].ChunkID].Title != "Doc A" || meta[hits[1].ChunkID].Trust != "untrusted" {
		t.Fatalf("unexpected meta map: %+v", meta)
	}

	// Source & authority isolation filters must restrict candidates.
	metaFiltered := make(map[string]RAGChunkMeta)
	mode, hits = svc.SearchDense(ctx, "beta", "proj-b", 2, 5, metaFiltered)
	if mode != "hybrid" || len(hits) != 1 || hits[0].SourceKey != "proj-b" || hits[0].Authority != 2 {
		t.Fatalf("filtered search = mode:%q hits:%+v", mode, hits)
	}

	// Explicit HNSW mode bypasses pgvector (rollback path per ADR-0059).
	svc.SetVectorBackendMode(VectorBackendHNSW)
	if s := svc.VectorBackendStatus(ctx); s.Backend != VectorBackendHNSW || s.Available {
		t.Fatalf("forced HNSW status = %+v", s)
	}
	prevSearchCalls := fake.searchCalls
	mode, hits = svc.SearchDense(ctx, "alpha", "proj-a", 1, 5, make(map[string]RAGChunkMeta))
	if mode != "hybrid" || len(hits) != 1 || fake.searchCalls != prevSearchCalls {
		t.Fatalf("HNSW override should not call pgvector: mode=%q hits=%d calls=%d", mode, len(hits), fake.searchCalls)
	}

	// Runtime pgvector search error must fall back cleanly to local HNSW.
	svc.SetVectorBackendMode(VectorBackendAuto)
	fake.searchErr = errors.New("simulated pgvector timeout")
	mode, hits = svc.SearchDense(ctx, "alpha", "proj-a", 1, 5, make(map[string]RAGChunkMeta))
	if mode != "hybrid" || len(hits) != 1 || hits[0].SourceKey != "proj-a" {
		t.Fatalf("fallback after pgvector error failed: mode=%q hits=%+v", mode, hits)
	}
}

func TestPGVectorMirrorChunkDuringBackfill(t *testing.T) {
	fake := newFakePGVectorStore()
	svc := NewRAGService(nil)
	svc.setPGVectorStore(fake)

	svc.mirrorChunkToPGVector(t.Context(), 42, "embed-v1", []float32{0.6, 0.8})
	if fake.upsertCalls != 1 {
		t.Fatalf("upsertCalls = %d, want 1", fake.upsertCalls)
	}
	if got := fake.vectors["embed-v1"][42]; !slices.Equal(got, []float32{0.6, 0.8}) {
		t.Fatalf("mirrored vector = %v, want [0.6 0.8]", got)
	}

	// Upsert errors must be non-fatal.
	fake.upsertErr = errors.New("disk full")
	svc.mirrorChunkToPGVector(t.Context(), 43, "embed-v1", []float32{1, 0})
}

func seedPGVectorTestChunk(t *testing.T, pool *pgxpool.Pool, sourceKey, relPath, title string, authority int16, trust, model string, vec []float32) int64 {
	t.Helper()
	ctx := t.Context()
	q := dbgen.New(pool)
	if _, err := q.RagUpsertSource(ctx, dbgen.RagUpsertSourceParams{
		SourceKey: sourceKey, Title: sourceKey, RootPath: "/tmp/" + sourceKey,
		Authority: authority, Trust: trust, IncludeGlobs: []byte(`["*.md"]`),
	}); err != nil {
		t.Fatalf("RagUpsertSource: %v", err)
	}
	docID, err := q.RagUpsertDocument(ctx, dbgen.RagUpsertDocumentParams{
		SourceKey: sourceKey, RelPath: relPath, Uri: "rag://" + sourceKey + "/" + relPath,
		Title: title, ContentSha256: "sha-" + sourceKey, SizeBytes: 64,
		TocJson: []byte(`[]`), RawMarkdown: "# " + title, Tainted: false,
	})
	if err != nil {
		t.Fatalf("RagUpsertDocument: %v", err)
	}
	chunkID, err := q.RagInsertChunk(ctx, dbgen.RagInsertChunkParams{
		DocID: docID, SourceKey: sourceKey, ChunkIdx: 0, SectionPath: "Intro",
		Content: "content for " + title, EmbedText: "content for " + title,
		Embedding: rag.EncodeVector(vec), EmbeddingDim: int32(len(vec)), EmbeddingModel: model,
	})
	if err != nil {
		t.Fatalf("RagInsertChunk: %v", err)
	}
	return chunkID
}

type pgvecStubEmbedder struct {
	model string
	vec   []float32
}

func (e *pgvecStubEmbedder) Embed(context.Context, []string) ([][]float32, error) {
	return [][]float32{slices.Clone(e.vec)}, nil
}
func (e *pgvecStubEmbedder) Model() string                  { return e.model }
func (e *pgvecStubEmbedder) Provider() string               { return "stub" }
func (e *pgvecStubEmbedder) Available(context.Context) bool { return true }

type fakePGVectorStore struct {
	probeCalls  int
	upsertCalls int
	searchCalls int
	upsertErr   error
	searchErr   error
	vectors     map[string]map[int64][]float32
	chunkMeta   map[int64]pgvectorSearchRow
}

func newFakePGVectorStore() *fakePGVectorStore {
	return &fakePGVectorStore{
		vectors:   make(map[string]map[int64][]float32),
		chunkMeta: make(map[int64]pgvectorSearchRow),
	}
}

func (f *fakePGVectorStore) Probe(context.Context) (PGVectorStatus, error) {
	f.probeCalls++
	return PGVectorStatus{Available: true, Schema: "public", Version: "0.8.0", Backend: VectorBackendPGVector}, nil
}

func (f *fakePGVectorStore) UpsertChunk(_ context.Context, chunkID int64, model string, vec []float32) error {
	f.upsertCalls++
	if f.upsertErr != nil {
		return f.upsertErr
	}
	if f.vectors[model] == nil {
		f.vectors[model] = make(map[int64][]float32)
	}
	f.vectors[model][chunkID] = slices.Clone(vec)
	return nil
}

func (f *fakePGVectorStore) CountModel(_ context.Context, model string) (int64, error) {
	return int64(len(f.vectors[model])), nil
}

func (f *fakePGVectorStore) Search(_ context.Context, queryVec []float32, model, sourceKey string, authority, limit int) ([]pgvectorSearchRow, error) {
	f.searchCalls++
	if f.searchErr != nil {
		return nil, f.searchErr
	}
	var out []pgvectorSearchRow
	for id, vec := range f.vectors[model] {
		if len(vec) != len(queryVec) {
			continue
		}
		meta, ok := f.chunkMeta[id]
		if !ok {
			continue
		}
		if sourceKey != "" && meta.SourceKey != sourceKey {
			continue
		}
		if authority > 0 && meta.Authority != authority {
			continue
		}
		row := meta
		row.Score = rag.CosineSimilarity(queryVec, vec)
		out = append(out, row)
	}
	slices.SortFunc(out, func(a, b pgvectorSearchRow) int {
		return cmp.Or(
			cmp.Compare(b.Score, a.Score),
			cmp.Compare(a.Authority, b.Authority),
			cmp.Compare(a.ChunkID, b.ChunkID),
		)
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}
