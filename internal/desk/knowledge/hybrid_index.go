package knowledge

import (
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/dbgen"
	"vernier/internal/gitcheck"
	"vernier/internal/rag"
)

// HybridIndex shares the project lock across on-demand searches and background indexing.
type HybridIndex struct {
	DB          *pgxpool.Pool
	IndexLock   *sync.Mutex
	Embedder    *rag.HTTPEmbedder
	HasTrgm     bool
	EmbedBudget time.Duration
	Warmup      func(gitcheck.Repository, string)

	vecMu     sync.RWMutex
	vecCache  map[hybridVectorKey]*hybridVectorSnapshot
	vecBuilds int
}

type hybridVectorKey struct {
	repoKey, branch, sha, modelID string
}

type hybridVectorSnapshot struct {
	fingerprint [32]byte
	index       *rag.HNSWVectorIndex
	chunks      map[string]rag.DocChunk
}

const (
	hybridCandidateLimit     = 48
	hybridResultLimit        = 8
	HybridMaxHitsPerURI      = 2
	hybridMinCosine          = 0.15
	HybridEmbedBatchSize     = 16
	defaultHybridEmbedBudget = 2500 * time.Millisecond
)

// Search indexes confirmed target-branch documents into PostgreSQL 17 and runs
// lexical (Russian + English tsvector + optional pg_trgm) + optional vector RRF ranking.
func (a *HybridIndex) Search(ctx context.Context, repo gitcheck.Repository, scope, query string) (rag.SearchResult, []SearchIssue, error) {
	branch := NormalizeSearchBranch(repo.Branch)
	sha, err := repo.Head(ctx, repo.Branch)
	if err != nil || sha == "" {
		return rag.SearchResult{}, nil, fmt.Errorf("не удалось определить HEAD ветки %s: %w", repo.Branch, err)
	}
	indexed, syncIssues, err := a.Sync(ctx, repo, sha, scope)
	if err != nil {
		return rag.SearchResult{}, syncIssues, err
	}
	if !indexed {
		return rag.SearchResult{
			Scope:   scope,
			Backend: rag.BackendLocalHybrid,
			Mode:    rag.ModeLexical,
			Status:  rag.StatusNoMatches,
			Reason:  "В целевой ветке нет подтверждённых документов для локального поиска.",
			Hits:    []rag.Hit{},
		}, syncIssues, nil
	}

	lexical, err := a.queryHybridLexical(ctx, repo.Key, branch, sha, query, hybridCandidateLimit)
	if err != nil {
		return rag.SearchResult{}, syncIssues, err
	}

	var chunks []rag.DocChunk
	ensureChunks := func() ([]rag.DocChunk, error) {
		if chunks != nil {
			return chunks, nil
		}
		loaded, loadErr := a.loadIndexedChunks(ctx, repo.Key, branch, sha)
		if loadErr != nil {
			return nil, loadErr
		}
		chunks = loaded
		return chunks, nil
	}

	candidates := HybridCandidates{Lexical: lexical}
	if len(lexical) < hybridResultLimit {
		loadedChunks, loadErr := ensureChunks()
		if loadErr != nil {
			return rag.SearchResult{}, syncIssues, loadErr
		}
		candidates.Trigrams = rag.RankUnicodeTrigrams(loadedChunks, query, hybridCandidateLimit)
	}

	mode := rag.ModeLexical
	degraded := false
	reason := "Выполнен встроенный лексический поиск PostgreSQL (русская и английская морфология)."
	issues := slices.Clone(syncIssues)

	if a.Embedder != nil {
		loadedChunks, loadErr := ensureChunks()
		if loadErr != nil {
			return rag.SearchResult{}, syncIssues, loadErr
		}
		vecCandidates, inProgress, vecErr := a.queryHybridVectors(ctx, repo, sha, scope, query, loadedChunks, hybridCandidateLimit)
		switch {
		case vecErr == nil && len(vecCandidates) > 0:
			mode = rag.ModeHybrid
			if inProgress {
				reason = "Индексация эмбеддингов продолжается в фоне; выполнен гибридный поиск по доступным векторам и PostgreSQL FTS."
				issues = append(issues, SearchIssue{
					Code:    "indexing_in_progress",
					Message: reason,
				})
			} else {
				reason = "Выполнен встроенный гибридный поиск PostgreSQL (FTS + эмбеддинги + RRF)."
			}
			candidates.Vectors = vecCandidates
		case inProgress:
			degraded = true
			reason = "Индексация эмбеддингов выполняется в фоне; показан быстрый лексический поиск PostgreSQL. Повторите запрос через несколько секунд."
			issues = append(issues, SearchIssue{
				Code:    "indexing_in_progress",
				Message: reason,
			})
		case vecErr != nil:
			degraded = true
			reason = "Эмбеддер недоступен; выполнен встроенный лексический поиск PostgreSQL."
			issues = append(issues, SearchIssue{
				Code:    "embedder_unavailable",
				Message: reason,
			})
		default:
			mode = rag.ModeHybrid
			reason = "Выполнен встроенный гибридный поиск PostgreSQL (FTS + эмбеддинги + RRF)."
		}
	}

	result := rag.SearchResult{
		Scope: scope, Backend: rag.BackendLocalHybrid, Mode: mode,
		Degraded: degraded, Reason: reason,
	}
	result.Hits = candidates.Hits(query, hybridResultLimit, HybridMaxHitsPerURI)
	result.Status = rag.StatusOK
	if len(result.Hits) == 0 {
		result.Status = rag.StatusNoMatches
		if !IndexingInProgress(issues) {
			result.Reason = "Совпадений в локальном гибридном индексе не найдено."
		}
	}
	return result, issues, nil
}

func IndexingInProgress(issues []SearchIssue) bool {
	for _, iss := range issues {
		if iss.Code == "indexing_in_progress" {
			return true
		}
	}
	return false
}

func (a *HybridIndex) Sync(ctx context.Context, repo gitcheck.Repository, sha, scope string) (bool, []SearchIssue, error) {
	a.IndexLock.Lock()
	defer a.IndexLock.Unlock()

	branch := NormalizeSearchBranch(repo.Branch)
	exists, err := a.HasIndexedChunks(ctx, repo.Key, branch, sha)
	if err != nil {
		return false, nil, err
	}
	if exists {
		return true, nil, nil
	}

	chunks, issues, err := BuildHybridChunks(ctx, repo, sha, scope)
	if err != nil {
		return false, nil, err
	}
	if len(chunks) == 0 {
		return false, issues, nil
	}

	copyRows := make([]dbgen.SearchCopyChunksParams, len(chunks))
	for i, c := range chunks {
		copyRows[i] = dbgen.SearchCopyChunksParams{
			RepoKey:       repo.Key,
			Branch:        branch,
			CommitSha:     sha,
			Path:          c.Path,
			ChunkIndex:    int32(c.ChunkIndex),
			Uri:           c.URI,
			Title:         c.Title,
			Heading:       c.Heading,
			SectionAnchor: c.SectionAnchor,
			Body:          c.Body,
			ContentSha256: c.ContentSHA256,
			TrustZone:     rag.TrustZoneConfirmed,
			DocTier:       c.DocTier,
		}
	}
	if err := a.replaceBranchSearchChunks(ctx, repo.Key, branch, copyRows); err != nil {
		return false, issues, err
	}
	return true, issues, nil
}

func vikingChunkFromFields(sha, path string, chunkIndex int32, uri, title, heading, anchor, body, hash, zone, tier string) rag.DocChunk {
	return rag.DocChunk{
		Path: path, ChunkIndex: int(chunkIndex), URI: uri, Title: title, Heading: heading,
		SectionAnchor: anchor, Body: body, ContentSHA256: hash, TrustZone: zone, DocTier: tier, Version: sha,
	}
}

func (a *HybridIndex) loadIndexedChunks(ctx context.Context, repoKey, branch, sha string) ([]rag.DocChunk, error) {
	rows, err := dbgen.New(a.DB).SearchLoadIndexedChunks(ctx, dbgen.SearchLoadIndexedChunksParams{
		RepoKey: repoKey, CommitSha: sha, Branch: NormalizeSearchBranch(branch),
	})
	if err != nil {
		return nil, err
	}
	out := make([]rag.DocChunk, 0, len(rows))
	for _, r := range rows {
		out = append(out, vikingChunkFromFields(sha, r.Path, r.ChunkIndex, r.Uri, r.Title, r.Heading, r.SectionAnchor, r.Body, r.ContentSha256, r.TrustZone, r.DocTier))
	}
	return out, nil
}

func (a *HybridIndex) queryHybridLexical(ctx context.Context, repoKey, branch, sha, query string, limit int) ([]rag.RankedCandidate, error) {
	trimmed := strings.TrimSpace(query)
	likePattern := "%" + escapeLikePattern(trimmed) + "%"
	normBranch := NormalizeSearchBranch(branch)
	q := dbgen.New(a.DB)

	if a.HasTrgm {
		rows, err := q.SearchHybridLexicalTrgm(ctx, dbgen.SearchHybridLexicalTrgmParams{
			RepoKey: repoKey, CommitSha: sha, LikePattern: likePattern, Branch: normBranch, ResultLimit: int32(limit), Query: trimmed,
		})
		if err != nil {
			return nil, err
		}
		out := make([]rag.RankedCandidate, 0, len(rows))
		for i, r := range rows {
			out = append(out, rag.RankedCandidate{
				Chunk:        vikingChunkFromFields(sha, r.Path, r.ChunkIndex, r.Uri, r.Title, r.Heading, r.SectionAnchor, r.Body, r.ContentSha256, r.TrustZone, r.DocTier),
				LexicalRank:  i + 1,
				LexicalScore: r.LexScore,
			})
		}
		return out, nil
	}

	rows, err := q.SearchHybridLexical(ctx, dbgen.SearchHybridLexicalParams{
		RepoKey: repoKey, CommitSha: sha, LikePattern: likePattern, Branch: normBranch, ResultLimit: int32(limit), Query: trimmed,
	})
	if err != nil {
		return nil, err
	}
	out := make([]rag.RankedCandidate, 0, len(rows))
	for i, r := range rows {
		out = append(out, rag.RankedCandidate{
			Chunk:        vikingChunkFromFields(sha, r.Path, r.ChunkIndex, r.Uri, r.Title, r.Heading, r.SectionAnchor, r.Body, r.ContentSha256, r.TrustZone, r.DocTier),
			LexicalRank:  i + 1,
			LexicalScore: r.LexScore,
		})
	}
	return out, nil
}

func (a *HybridIndex) queryHybridVectors(ctx context.Context, repo gitcheck.Repository, sha, scope, query string, chunks []rag.DocChunk, limit int) ([]rag.RankedCandidate, bool, error) {
	budget := a.EmbedBudget
	if budget <= 0 {
		budget = defaultHybridEmbedBudget
	}
	embedCtx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()

	branch := NormalizeSearchBranch(repo.Branch)
	vecsByHash, remaining, err := a.EnsureEmbeddings(embedCtx, repo.Key, branch, sha)
	inProgress := false
	if err != nil {
		timedOut := remaining > 0 && (errors.Is(err, context.DeadlineExceeded) || embedCtx.Err() != nil) && ctx.Err() == nil
		if !timedOut {
			return nil, false, err
		}
		inProgress = true
		if a.Warmup != nil {
			a.Warmup(repo, scope)
		}
		if len(vecsByHash) == 0 {
			return nil, true, nil
		}
	}

	qBudget := max(budget, 2*time.Second)
	qCtx, qCancel := context.WithTimeout(ctx, qBudget)
	defer qCancel()
	queryVecs, err := a.Embedder.Embed(qCtx, []string{query})
	if err != nil || len(queryVecs) != 1 {
		if inProgress {
			return nil, true, nil
		}
		if err == nil {
			err = rag.ErrUnavailable
		}
		return nil, false, err
	}
	key := hybridVectorKey{repoKey: repo.Key, branch: branch, sha: sha, modelID: a.Embedder.ModelID()}
	return a.rankHybridVectors(key, chunks, vecsByHash, queryVecs[0], limit), inProgress, nil
}

// InvalidateVectorCache drops cached HNSW vector indexes for a repository branch
// (or for the entire repository/index when branch or repoKey is empty).
func (a *HybridIndex) InvalidateVectorCache(repoKey, branch string) {
	normBranch := NormalizeSearchBranch(branch)
	a.vecMu.Lock()
	defer a.vecMu.Unlock()
	if repoKey == "" {
		clear(a.vecCache)
		return
	}
	for k := range a.vecCache {
		if k.repoKey == repoKey && (normBranch == "" || k.branch == normBranch) {
			delete(a.vecCache, k)
		}
	}
}

func (a *HybridIndex) rankHybridVectors(key hybridVectorKey, chunks []rag.DocChunk, vecsByHash map[string][]float32, queryVec []float32, limit int) []rag.RankedCandidate {
	if limit <= 0 || len(chunks) == 0 || len(vecsByHash) == 0 || len(queryVec) == 0 {
		return nil
	}
	snap := a.vectorSnapshot(key, chunks, vecsByHash)
	if snap == nil || snap.index.Len() == 0 {
		return nil
	}
	hits := snap.index.Search(queryVec, rag.SearchFilter{SourceKeys: []string{key.repoKey}}, limit)
	scored := make([]rag.RankedCandidate, 0, len(hits))
	for _, h := range hits {
		if h.Score < hybridMinCosine {
			continue
		}
		if chunk, ok := snap.chunks[h.ChunkID]; ok {
			scored = append(scored, rag.RankedCandidate{Chunk: chunk, VectorScore: h.Score})
		}
	}
	slices.SortFunc(scored, func(x, y rag.RankedCandidate) int {
		return cmp.Or(
			cmp.Compare(y.VectorScore, x.VectorScore),
			cmp.Compare(x.Chunk.Path, y.Chunk.Path),
			cmp.Compare(x.Chunk.ChunkIndex, y.Chunk.ChunkIndex),
		)
	})
	for i := range scored {
		scored[i].VectorRank = i + 1
	}
	return scored
}

func (a *HybridIndex) vectorSnapshot(key hybridVectorKey, chunks []rag.DocChunk, vecsByHash map[string][]float32) *hybridVectorSnapshot {
	fp := hybridVectorFingerprint(chunks, vecsByHash)
	a.vecMu.RLock()
	if snap, ok := a.vecCache[key]; ok && snap.fingerprint == fp {
		a.vecMu.RUnlock()
		return snap
	}
	a.vecMu.RUnlock()

	built := buildHybridVectorSnapshot(key.repoKey, chunks, vecsByHash, fp)
	a.vecMu.Lock()
	defer a.vecMu.Unlock()
	if a.vecCache == nil {
		a.vecCache = make(map[hybridVectorKey]*hybridVectorSnapshot)
	}
	if cur, ok := a.vecCache[key]; ok && cur.fingerprint == fp {
		return cur
	}
	for existing := range a.vecCache {
		if existing.repoKey == key.repoKey && existing.branch == key.branch && existing != key {
			delete(a.vecCache, existing)
		}
	}
	a.vecCache[key] = built
	a.vecBuilds++
	return built
}

func buildHybridVectorSnapshot(repoKey string, chunks []rag.DocChunk, vecsByHash map[string][]float32, fp [32]byte) *hybridVectorSnapshot {
	idx := rag.NewHNSWVectorIndex()
	chunkMap := make(map[string]rag.DocChunk, len(chunks))
	records := make([]rag.VectorRecord, 0, len(chunks))
	for _, c := range chunks {
		vec, ok := vecsByHash[c.ContentSHA256]
		if !ok || len(vec) == 0 {
			continue
		}
		cid := fmt.Sprintf("%s\x00%010d", c.Path, c.ChunkIndex)
		chunkMap[cid] = c
		records = append(records, rag.VectorRecord{
			ChunkID: cid, DocURI: c.URI, SourceKey: repoKey, SectionPath: c.Heading, Content: c.Body, Vector: vec,
		})
	}
	idx.Upsert(records...)
	return &hybridVectorSnapshot{fingerprint: fp, index: idx, chunks: chunkMap}
}

func hybridVectorFingerprint(chunks []rag.DocChunk, vecsByHash map[string][]float32) [32]byte {
	h := sha256.New()
	for _, c := range chunks {
		vec, ok := vecsByHash[c.ContentSHA256]
		if !ok || len(vec) == 0 {
			continue
		}
		_, _ = fmt.Fprintf(h, "%d:%s|%d|%d:%s|%d:%s|", len(c.Path), c.Path, c.ChunkIndex, len(c.URI), c.URI, len(c.ContentSHA256), c.ContentSHA256)
		h.Write(rag.EncodeVector(vec))
	}
	var sum [32]byte
	h.Sum(sum[:0])
	return sum
}

// PrepareWarmup pins one revision and model before Desk reserves the background job.
func (a *HybridIndex) PrepareWarmup(ctx context.Context, repo gitcheck.Repository, scope string) (string, func()) {
	if a.Embedder == nil || ctx.Err() != nil {
		return "", nil
	}
	sha, err := repo.Head(ctx, repo.Branch)
	if err != nil || sha == "" {
		return "", nil
	}
	branch := NormalizeSearchBranch(repo.Branch)
	key := repo.Key + "\x00" + branch + "\x00" + sha + "\x00" + a.Embedder.ModelID()
	return key, func() {
		if _, _, err := a.Sync(ctx, repo, sha, scope); err != nil {
			return
		}
		_, _, _ = a.EnsureEmbeddings(ctx, repo.Key, branch, sha)
	}
}

func (a *HybridIndex) EnsureEmbeddings(ctx context.Context, repoKey, branch, sha string) (map[string][]float32, int, error) {
	emb := a.Embedder
	if emb == nil {
		return nil, 0, rag.ErrUnavailable
	}
	modelID := emb.ModelID()
	rows, err := dbgen.New(a.DB).SearchListChunksWithEmbeddings(ctx, dbgen.SearchListChunksWithEmbeddingsParams{
		RepoKey:   repoKey,
		CommitSha: sha,
		ModelID:   modelID,
		Branch:    NormalizeSearchBranch(branch),
	})
	if err != nil {
		return nil, 0, err
	}

	vecs := make(map[string][]float32)
	var missingHashes []string
	var missingTexts []string
	for _, r := range rows {
		if len(r.Vector) > 0 {
			if decoded, decErr := rag.DecodeVector(r.Vector); decErr == nil {
				vecs[r.ContentSha256] = decoded
				continue
			}
		}
		missingHashes = append(missingHashes, r.ContentSha256)
		missingTexts = append(missingTexts, strings.TrimSpace(r.Title+"\n"+r.Heading+"\n"+r.Body))
	}
	if len(missingHashes) == 0 {
		return vecs, 0, nil
	}

	for start := 0; start < len(missingHashes); start += HybridEmbedBatchSize {
		remaining := len(missingHashes) - start
		if ctx.Err() != nil {
			return vecs, remaining, ctx.Err()
		}
		end := min(start+HybridEmbedBatchSize, len(missingHashes))
		computed, err := emb.Embed(ctx, missingTexts[start:end])
		if err != nil {
			return vecs, remaining, err
		}
		if err := a.persistEmbeddingBatch(ctx, modelID, missingHashes[start:end], computed, vecs); err != nil {
			return vecs, remaining, err
		}
	}
	return vecs, 0, nil
}

func (a *HybridIndex) persistEmbeddingBatch(ctx context.Context, modelID string, hashes []string, computed [][]float32, vecs map[string][]float32) error {
	return pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		q := dbgen.New(tx)
		for i, hash := range hashes {
			encoded := rag.EncodeVector(computed[i])
			if err := q.SearchInsertChunkEmbedding(ctx, dbgen.SearchInsertChunkEmbeddingParams{
				ContentSha256: hash,
				ModelID:       modelID,
				Dims:          int32(len(computed[i])),
				Vector:        encoded,
			}); err != nil {
				return err
			}
			vecs[hash] = computed[i]
		}
		return nil
	})
}

func escapeLikePattern(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}

func NormalizeSearchBranch(branch string) string {
	return strings.TrimPrefix(strings.TrimSpace(branch), "refs/heads/")
}

func (a *HybridIndex) HasIndexedChunks(ctx context.Context, repoKey, branch, sha string) (bool, error) {
	q := dbgen.New(a.DB)
	normBranch := NormalizeSearchBranch(branch)
	if normBranch != "" {
		exists, err := q.SearchHasIndexedChunksByBranch(ctx, dbgen.SearchHasIndexedChunksByBranchParams{
			RepoKey:   repoKey,
			Branch:    normBranch,
			CommitSha: sha,
		})
		if err != nil || exists {
			return exists, err
		}
	}
	return q.SearchHasIndexedChunks(ctx, dbgen.SearchHasIndexedChunksParams{
		RepoKey:   repoKey,
		CommitSha: sha,
	})
}

func (a *HybridIndex) replaceBranchSearchChunks(ctx context.Context, repoKey, branch string, copyRows []dbgen.SearchCopyChunksParams) error {
	normBranch := NormalizeSearchBranch(branch)
	err := pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		q := dbgen.New(tx)
		if err := q.SearchDeleteChunksByRepoBranch(ctx, dbgen.SearchDeleteChunksByRepoBranchParams{
			RepoKey: repoKey,
			Branch:  normBranch,
		}); err != nil {
			return err
		}
		_, err := q.SearchCopyChunks(ctx, copyRows)
		return err
	})
	if err == nil {
		a.InvalidateVectorCache(repoKey, normBranch)
	}
	return err
}
