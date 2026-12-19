// Package search coordinates retrieval services and background indexing for a single Desk.
package search

import (
	"context"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/knowledge"
	"vernier/internal/gitcheck"
	"vernier/internal/rag"
)

// Runtime owns the index lock, cache and lazy model runtime across HTTP requests.
type Runtime struct {
	Cache       knowledge.Cache
	indexLock   sync.Mutex
	EmbedBudget time.Duration
	ragMu       sync.Mutex
	ragService  *knowledge.RAGService
}

func (rt *Runtime) RAG(db *pgxpool.Pool) *knowledge.RAGService {
	rt.ragMu.Lock()
	defer rt.ragMu.Unlock()
	if rt.ragService == nil {
		rt.ragService = knowledge.NewRAGService(db)
	}
	return rt.ragService
}

func (rt *Runtime) HasRAG() bool {
	rt.ragMu.Lock()
	defer rt.ragMu.Unlock()
	return rt.ragService != nil
}

func (rt *Runtime) Close() {
	rt.ragMu.Lock()
	st := rt.ragService
	rt.ragService = nil
	rt.ragMu.Unlock()
	if st != nil {
		st.Close()
	}
}

// Warmup shares cancellation and shutdown accounting with Desk background jobs.
type Warmup struct {
	Context  context.Context
	Mu       *sync.Mutex
	Workers  *sync.WaitGroup
	InFlight *map[string]struct{}
}

func (rt *Runtime) Hybrid(db *pgxpool.Pool, embedder *rag.HTTPEmbedder, trgm bool, jobs Warmup) *knowledge.HybridIndex {
	index := &knowledge.HybridIndex{
		DB: db, IndexLock: &rt.indexLock, HasTrgm: trgm, Embedder: embedder, EmbedBudget: rt.EmbedBudget,
	}
	index.Warmup = func(repo gitcheck.Repository, scope string) {
		if db == nil || embedder == nil || jobs.Context == nil || jobs.Context.Err() != nil {
			return
		}
		key, warm := index.PrepareWarmup(jobs.Context, repo, scope)
		if warm != nil {
			jobs.start(key, warm)
		}
	}
	return index
}

func (j Warmup) start(key string, fn func()) {
	j.Mu.Lock()
	if j.Context.Err() != nil {
		j.Mu.Unlock()
		return
	}
	if *j.InFlight == nil {
		*j.InFlight = map[string]struct{}{}
	}
	pending := *j.InFlight
	if _, busy := pending[key]; busy {
		j.Mu.Unlock()
		return
	}
	pending[key] = struct{}{}
	j.Workers.Add(1)
	j.Mu.Unlock()
	go func() {
		defer j.Workers.Done()
		defer func() { j.Mu.Lock(); delete(pending, key); j.Mu.Unlock() }()
		fn()
	}()
}
