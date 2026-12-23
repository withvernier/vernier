package knowledge

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"vernier/internal/desk/dbgen"
	"vernier/internal/rag"
)

func TestBackfillRAGRecoversFromInvalidBatch(t *testing.T) {
	for _, batchFailure := range []string{"provider error", "request timeout", "wrong count", "empty vector"} {
		t.Run(batchFailure, func(t *testing.T) {
			prefix := strings.Repeat("界", 1200)
			longChunk := prefix + "語"
			db := newBackfillTestDB(t, "good", longChunk, "invalid")
			var singleCalls []string
			emb := &backfillTestEmbedder{embed: func(texts []string) ([][]float32, error) {
				if len(texts) > 1 {
					switch batchFailure {
					case "request timeout":
						return nil, context.DeadlineExceeded
					case "wrong count":
						return [][]float32{{1}}, nil
					case "empty vector":
						return [][]float32{{1}, nil, {1}}, nil
					default:
						return nil, errors.New("batch rejected")
					}
				}
				singleCalls = append(singleCalls, texts[0])
				switch texts[0] {
				case longChunk:
					return nil, errors.New("input exceeds token limit")
				case "invalid":
					return [][]float32{nil}, nil
				case "good", prefix:
					return [][]float32{{1}}, nil
				default:
					t.Fatal("retry changed the chunk incorrectly")
					return nil, nil
				}
			}}
			available := true
			var stats RAGReindexResponse
			if err := backfillRAGSourceEmbeddings(context.Background(), db, "test-source", emb, &available, &stats); err != nil {
				t.Fatal(err)
			}
			if !available || stats.EmbeddedChunks != 2 || stats.SkippedEmbedChunks != 1 || stats.EmbeddingError == "" {
				t.Fatalf("available=%v, stats=%+v", available, stats)
			}
			if !slices.Equal(db.updated, []int64{1, 2}) || !slices.Equal(singleCalls, []string{"good", longChunk, prefix, "invalid"}) {
				t.Fatalf("updated IDs %v, single embedding calls %d", db.updated, len(singleCalls))
			}
		})
	}
}

func TestBackfillRAGAdvancesPastSkippedPageAndRetriesNextRun(t *testing.T) {
	texts := make([]string, 17)
	for i := range texts[:16] {
		texts[i] = "invalid"
	}
	texts[16] = "good"
	db := newBackfillTestDB(t, texts...)
	fixed := false
	emb := &backfillTestEmbedder{embed: func(texts []string) ([][]float32, error) {
		if !fixed && slices.Contains(texts, "invalid") {
			return nil, errors.New("input rejected")
		}
		vecs := make([][]float32, len(texts))
		for i := range vecs {
			vecs[i] = []float32{1}
		}
		return vecs, nil
	}}
	available := true
	var stats RAGReindexResponse
	if err := backfillRAGSourceEmbeddings(context.Background(), db, "test-source", emb, &available, &stats); err != nil {
		t.Fatal(err)
	}
	if !available || stats.EmbeddedChunks != 1 || stats.SkippedEmbedChunks != 16 || stats.EmbeddingError == "" || !slices.Equal(db.updated, []int64{17}) {
		t.Fatalf("available=%v, stats=%+v, updated IDs=%v", available, stats, db.updated)
	}

	fixed = true
	stats = RAGReindexResponse{}
	if err := backfillRAGSourceEmbeddings(context.Background(), db, "test-source", emb, &available, &stats); err != nil {
		t.Fatal(err)
	}
	if !available || stats.EmbeddedChunks != 16 || stats.SkippedEmbedChunks != 0 || stats.EmbeddingError != "" || len(db.updated) != 17 {
		t.Fatalf("available=%v, stats=%+v, updated IDs=%v", available, stats, db.updated)
	}
}

func TestBackfillRAGStopsOnCancellationOrProviderLoss(t *testing.T) {
	for _, reason := range []string{"canceled", "offline", "startup failure", "offline during fallback"} {
		t.Run(reason, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			db := newBackfillTestDB(t, "first", "second")
			emb := &backfillTestEmbedder{}
			calls := 0
			emb.embed = func(_ []string) ([][]float32, error) {
				calls++
				switch reason {
				case "canceled":
					cancel()
					return nil, ctx.Err()
				case "startup failure":
					return nil, fmt.Errorf("%w: process exited", rag.ErrLlamaStartup)
				case "offline":
					emb.offline = true
				case "offline during fallback":
					emb.offline = calls > 1
				}
				return nil, errors.New("embedding request failed")
			}
			available := true
			var stats RAGReindexResponse
			if err := backfillRAGSourceEmbeddings(ctx, db, "test-source", emb, &available, &stats); err != nil {
				t.Fatal(err)
			}
			wantCalls := 1
			if reason == "offline during fallback" {
				wantCalls = 2
			}
			if available || stats.EmbeddingError == "" || stats.SkippedEmbedChunks != 0 || stats.EmbeddedChunks != 0 || calls != wantCalls {
				t.Fatalf("available=%v, stats=%+v, Embed calls=%d, want %d", available, stats, calls, wantCalls)
			}
		})
	}
}

type backfillTestEmbedder struct {
	embed   func([]string) ([][]float32, error)
	offline bool
}

func (e *backfillTestEmbedder) Embed(_ context.Context, texts []string) ([][]float32, error) {
	return e.embed(texts)
}

func (e *backfillTestEmbedder) Model() string                  { return "test-model" }
func (e *backfillTestEmbedder) Provider() string               { return "test" }
func (e *backfillTestEmbedder) Available(context.Context) bool { return !e.offline }

type backfillTestDB struct {
	dbgen.DBTX
	t       *testing.T
	chunks  []ragBackfillChunk
	updated []int64
	queries int
}

func newBackfillTestDB(t *testing.T, texts ...string) *backfillTestDB {
	t.Helper()
	db := &backfillTestDB{t: t}
	for i, chunk := range texts {
		db.chunks = append(db.chunks, ragBackfillChunk{ID: int64(i + 1), EmbedText: chunk})
	}
	return db
}

func (db *backfillTestDB) Query(_ context.Context, _ string, args ...any) (pgx.Rows, error) {
	db.t.Helper()
	db.queries++
	if db.queries > 10 {
		db.t.Fatal("backfill did not finish paging")
	}
	if len(args) != 4 || args[0] != "test-source" || args[1] != "test-model" || args[3] != int32(16) {
		db.t.Fatalf("unexpected query arguments: %v", args)
	}
	rows := &backfillTestRows{}
	afterID := args[2].(*int64)
	for _, chunk := range db.chunks {
		if (afterID == nil || chunk.ID > *afterID) && !slices.Contains(db.updated, chunk.ID) {
			rows.chunks = append(rows.chunks, chunk)
			if len(rows.chunks) == int(args[3].(int32)) {
				break
			}
		}
	}
	return rows, nil
}

func (db *backfillTestDB) Exec(_ context.Context, _ string, args ...any) (pgconn.CommandTag, error) {
	db.t.Helper()
	embedding, err := rag.DecodeVector(args[0].([]byte))
	if err != nil || !slices.Equal(embedding, []float32{1}) || args[1] != int32(1) || args[2] != "test-model" {
		db.t.Fatalf("unexpected embedding update: %v", args)
	}
	db.updated = append(db.updated, args[3].(int64))
	return pgconn.NewCommandTag("UPDATE 1"), nil
}

type backfillTestRows struct {
	pgx.Rows
	chunks []ragBackfillChunk
	next   int
}

func (r *backfillTestRows) Close()     {}
func (r *backfillTestRows) Err() error { return nil }
func (r *backfillTestRows) Next() bool {
	r.next++
	return r.next <= len(r.chunks)
}

func (r *backfillTestRows) Scan(dest ...any) error {
	chunk := r.chunks[r.next-1]
	*dest[0].(*int64) = chunk.ID
	*dest[1].(*string) = chunk.EmbedText
	return nil
}
