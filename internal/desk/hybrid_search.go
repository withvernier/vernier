package desk

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/gitcheck"
	"vernier/internal/openspec"
	"vernier/internal/viking"
)

const (
	hybridCandidateLimit     = 48
	hybridResultLimit        = 8
	hybridMaxHitsPerURI      = 2
	hybridMinCosine          = 0.15
	hybridEmbedBatchSize     = 16
	defaultHybridEmbedBudget = 2500 * time.Millisecond
)

type chunkKey struct {
	path  string
	index int
}

// searchHybridLocal indexes confirmed target-branch documents into PostgreSQL 17 and runs
// lexical (Russian + English tsvector + optional pg_trgm) + optional vector RRF ranking.
func (a *App) searchHybridLocal(ctx context.Context, repo gitcheck.Repository, scope, query string) (viking.SearchResult, []SearchIssue, error) {
	repo = a.resolveHybridSearchRepo(repo)
	branch := normalizeSearchBranch(repo.Branch)
	sha, err := repo.Head(ctx, repo.Branch)
	if err != nil || sha == "" {
		return viking.SearchResult{}, nil, fmt.Errorf("не удалось определить HEAD ветки %s: %w", repo.Branch, err)
	}
	indexed, syncIssues, err := a.syncHybridIndex(ctx, repo, sha, scope)
	if err != nil {
		return viking.SearchResult{}, syncIssues, err
	}
	if !indexed {
		return viking.SearchResult{
			Scope:   scope,
			Backend: viking.BackendLocalHybrid,
			Mode:    viking.ModeLexical,
			Status:  viking.StatusNoMatches,
			Reason:  "В целевой ветке нет подтверждённых документов для локального поиска.",
			Hits:    []viking.Hit{},
		}, syncIssues, nil
	}

	lexical, err := a.queryHybridLexical(ctx, repo.Key, branch, sha, query, hybridCandidateLimit)
	if err != nil {
		return viking.SearchResult{}, syncIssues, err
	}

	var chunks []viking.Chunk
	ensureChunks := func() ([]viking.Chunk, error) {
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

	merged := make(map[chunkKey]viking.RankedCandidate, len(lexical)+hybridCandidateLimit)
	for _, c := range lexical {
		merged[chunkKey{path: c.Chunk.Path, index: c.Chunk.ChunkIndex}] = c
	}
	if len(lexical) < hybridResultLimit {
		loadedChunks, loadErr := ensureChunks()
		if loadErr != nil {
			return viking.SearchResult{}, syncIssues, loadErr
		}
		mergeTrigramFallback(merged, loadedChunks, query, len(lexical))
	}

	mode := viking.ModeLexical
	degraded := false
	reason := "Выполнен встроенный лексический поиск PostgreSQL (русская и английская морфология)."
	issues := slices.Clone(syncIssues)

	if a.embedder != nil {
		loadedChunks, loadErr := ensureChunks()
		if loadErr != nil {
			return viking.SearchResult{}, syncIssues, loadErr
		}
		vecCandidates, inProgress, vecErr := a.queryHybridVectors(ctx, repo, sha, scope, query, loadedChunks, hybridCandidateLimit)
		switch {
		case vecErr == nil && len(vecCandidates) > 0:
			mode = viking.ModeHybrid
			if inProgress {
				reason = "Индексация эмбеддингов продолжается в фоне; выполнен гибридный поиск по доступным векторам и PostgreSQL FTS."
				issues = append(issues, SearchIssue{
					Code:    "indexing_in_progress",
					Message: reason,
				})
			} else {
				reason = "Выполнен встроенный гибридный поиск PostgreSQL (FTS + эмбеддинги + RRF)."
			}
			for _, vc := range vecCandidates {
				key := chunkKey{path: vc.Chunk.Path, index: vc.Chunk.ChunkIndex}
				if existing, ok := merged[key]; ok {
					existing.VectorRank = vc.VectorRank
					existing.VectorScore = vc.VectorScore
					merged[key] = existing
				} else {
					merged[key] = vc
				}
			}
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
			mode = viking.ModeHybrid
			reason = "Выполнен встроенный гибридный поиск PostgreSQL (FTS + эмбеддинги + RRF)."
		}
	}

	result := viking.SearchResult{
		Scope: scope, Backend: viking.BackendLocalHybrid, Mode: mode,
		Degraded: degraded, Reason: reason,
	}
	return formatHybridSearchResult(result, merged, issues, query), issues, nil
}

func formatHybridSearchResult(result viking.SearchResult, merged map[chunkKey]viking.RankedCandidate, issues []SearchIssue, query string) viking.SearchResult {
	pool := make([]viking.RankedCandidate, 0, len(merged))
	for _, c := range merged {
		pool = append(pool, c)
	}
	fused := viking.FuseRRF(pool, len(pool))
	selected := deduplicateRankedCandidates(fused, hybridResultLimit, hybridMaxHitsPerURI)
	hits := make([]viking.Hit, 0, len(selected))
	for _, item := range selected {
		hit := viking.FormatChunkHit(item.Chunk, item.FusedScore, query)
		if snippet := buildInformativeChunkSnippet(item.Chunk, query); snippet != "" {
			hit.Abstract = snippet
		}
		hits = append(hits, hit)
	}

	result.Hits = hits
	result.Status = viking.StatusOK
	if len(hits) == 0 {
		result.Status = viking.StatusNoMatches
		if !inProgressIssue(issues) {
			result.Reason = "Совпадений в локальном гибридном индексе не найдено."
		}
	}
	return result
}

func deduplicateRankedCandidates(candidates []viking.RankedCandidate, limit, maxPerURI int) []viking.RankedCandidate {
	if limit <= 0 || len(candidates) == 0 {
		return nil
	}
	if maxPerURI <= 0 {
		return candidates[:min(len(candidates), limit)]
	}
	out := make([]viking.RankedCandidate, 0, min(len(candidates), limit))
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

func inProgressIssue(issues []SearchIssue) bool {
	for _, iss := range issues {
		if iss.Code == "indexing_in_progress" {
			return true
		}
	}
	return false
}

func (a *App) triggerHybridWarmup() {
	if a.db == nil || a.embedder == nil || a.warmupCtx == nil {
		return
	}
	repo, ok := a.activeSearchRepo()
	if !ok {
		return
	}
	a.triggerHybridWarmupForRepo(repo, a.defaultFallbackScope())
}

func (a *App) triggerHybridWarmupForRepo(repo gitcheck.Repository, scope string) {
	if a.db == nil || a.embedder == nil || a.warmupCtx == nil || a.warmupCtx.Err() != nil {
		return
	}
	sha, err := repo.Head(a.warmupCtx, repo.Branch)
	if err != nil || sha == "" {
		return
	}
	emb := a.embedder
	branch := normalizeSearchBranch(repo.Branch)
	key := repo.Key + "\x00" + branch + "\x00" + sha + "\x00" + emb.ModelID()

	a.warmupMu.Lock()
	if a.warmupInFlight == nil {
		a.warmupInFlight = map[string]struct{}{}
	}
	if _, busy := a.warmupInFlight[key]; busy {
		a.warmupMu.Unlock()
		return
	}
	a.warmupInFlight[key] = struct{}{}
	a.warmupWG.Add(1)
	a.warmupMu.Unlock()

	go func() {
		defer a.warmupWG.Done()
		defer func() {
			a.warmupMu.Lock()
			delete(a.warmupInFlight, key)
			a.warmupMu.Unlock()
		}()
		if _, _, err := a.syncHybridIndex(a.warmupCtx, repo, sha, scope); err != nil {
			return
		}
		_, _, _ = a.ensureChunkEmbeddingsForBranch(a.warmupCtx, repo.Key, branch, sha, emb)
	}()
}

func (a *App) stopHybridWarmup() {
	if a.warmupCancel != nil {
		a.warmupCancel()
	}
	a.warmupWG.Wait()
}

// WaitHybridWarmup waits for any active background embedding warmup to finish.
func (a *App) WaitHybridWarmup() {
	a.warmupWG.Wait()
}

func (a *App) syncHybridIndex(ctx context.Context, repo gitcheck.Repository, sha, scope string) (bool, []SearchIssue, error) {
	a.hybridMu.Lock()
	defer a.hybridMu.Unlock()

	branch := normalizeSearchBranch(repo.Branch)
	exists, err := a.hasIndexedChunksForBranch(ctx, repo.Key, branch, sha)
	if err != nil {
		return false, nil, err
	}
	if exists {
		return true, nil, nil
	}

	var issues []SearchIssue
	files, err := repo.Documents(
		ctx,
		sha,
		isLocalSearchDocument,
		"openspec/architecture.yaml",
		"openspec/specs",
		"openspec/changes",
		"docs",
		"README.md",
	)
	if err != nil {
		files, err = repo.Documents(ctx, sha, openspec.IsDocument, "openspec/architecture.yaml", "openspec/specs", "docs/adr")
		if err != nil {
			return false, nil, err
		}
		issues = append(issues, SearchIssue{
			Code:    "local_index_partial",
			Message: "Расширенный локальный индекс недоступен; индексирован базовый каталог OpenSpec/ADR.",
		})
	}

	cleanFiles := make(map[string]string, len(files))
	skipped := 0
	for p, body := range files {
		if len(body) > maxLocalSearchDocBytes || !utf8.ValidString(body) || strings.IndexByte(body, 0) >= 0 {
			skipped++
			continue
		}
		cleanFiles[p] = body
	}
	if skipped > 0 {
		issues = append(issues, SearchIssue{
			Code:    "local_index_skipped_docs",
			Message: fmt.Sprintf("Пропущено %d локальных документов (не-UTF-8 или превышен лимит размера).", skipped),
		})
	}
	chunks := viking.ChunkFiles(cleanFiles, scope, sha)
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
			TrustZone:     viking.TrustZoneConfirmed,
			DocTier:       c.DocTier,
		}
	}
	if err := a.replaceBranchSearchChunks(ctx, repo.Key, branch, copyRows); err != nil {
		return false, issues, err
	}
	return true, issues, nil
}

func (a *App) hasIndexedChunks(ctx context.Context, repoKey, sha string) (bool, error) {
	return dbgen.New(a.db).SearchHasIndexedChunks(ctx, dbgen.SearchHasIndexedChunksParams{
		RepoKey:   repoKey,
		CommitSha: sha,
	})
}

func vikingChunkFromFields(sha, path string, chunkIndex int32, uri, title, heading, anchor, body, hash, zone, tier string) viking.Chunk {
	return viking.Chunk{
		Path: path, ChunkIndex: int(chunkIndex), URI: uri, Title: title, Heading: heading,
		SectionAnchor: anchor, Body: body, ContentSHA256: hash, TrustZone: zone, DocTier: tier, Version: sha,
	}
}

func (a *App) loadIndexedChunks(ctx context.Context, repoKey, branch, sha string) ([]viking.Chunk, error) {
	rows, err := dbgen.New(a.db).SearchLoadIndexedChunks(ctx, dbgen.SearchLoadIndexedChunksParams{
		RepoKey: repoKey, CommitSha: sha, Branch: normalizeSearchBranch(branch),
	})
	if err != nil {
		return nil, err
	}
	out := make([]viking.Chunk, 0, len(rows))
	for _, r := range rows {
		out = append(out, vikingChunkFromFields(sha, r.Path, r.ChunkIndex, r.Uri, r.Title, r.Heading, r.SectionAnchor, r.Body, r.ContentSha256, r.TrustZone, r.DocTier))
	}
	return out, nil
}

func (a *App) queryHybridLexical(ctx context.Context, repoKey, branch, sha, query string, limit int) ([]viking.RankedCandidate, error) {
	trimmed := strings.TrimSpace(query)
	likePattern := "%" + escapeLikePattern(trimmed) + "%"
	normBranch := normalizeSearchBranch(branch)
	q := dbgen.New(a.db)

	if a.hasTrgm {
		rows, err := q.SearchHybridLexicalTrgm(ctx, dbgen.SearchHybridLexicalTrgmParams{
			RepoKey: repoKey, CommitSha: sha, LikePattern: likePattern, Branch: normBranch, ResultLimit: int32(limit), Query: trimmed,
		})
		if err != nil {
			return nil, err
		}
		out := make([]viking.RankedCandidate, 0, len(rows))
		for i, r := range rows {
			out = append(out, viking.RankedCandidate{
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
	out := make([]viking.RankedCandidate, 0, len(rows))
	for i, r := range rows {
		out = append(out, viking.RankedCandidate{
			Chunk:        vikingChunkFromFields(sha, r.Path, r.ChunkIndex, r.Uri, r.Title, r.Heading, r.SectionAnchor, r.Body, r.ContentSha256, r.TrustZone, r.DocTier),
			LexicalRank:  i + 1,
			LexicalScore: r.LexScore,
		})
	}
	return out, nil
}

func (a *App) queryHybridVectors(ctx context.Context, repo gitcheck.Repository, sha, scope, query string, chunks []viking.Chunk, limit int) ([]viking.RankedCandidate, bool, error) {
	budget := a.hybridEmbedBudget
	if budget <= 0 {
		budget = defaultHybridEmbedBudget
	}
	embedCtx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()

	vecsByHash, remaining, err := a.ensureChunkEmbeddingsForBranch(embedCtx, repo.Key, normalizeSearchBranch(repo.Branch), sha, a.embedder)
	inProgress := false
	if err != nil {
		timedOut := remaining > 0 && (errors.Is(err, context.DeadlineExceeded) || embedCtx.Err() != nil) && ctx.Err() == nil
		if !timedOut {
			return nil, false, err
		}
		inProgress = true
		a.triggerHybridWarmupForRepo(repo, scope)
		if len(vecsByHash) == 0 {
			return nil, true, nil
		}
	}

	qBudget := max(budget, 2*time.Second)
	qCtx, qCancel := context.WithTimeout(ctx, qBudget)
	defer qCancel()
	queryVecs, err := a.embedder.Embed(qCtx, []string{query})
	if err != nil || len(queryVecs) != 1 {
		if inProgress {
			return nil, true, nil
		}
		if err == nil {
			err = viking.ErrUnavailable
		}
		return nil, false, err
	}
	qVec := queryVecs[0]

	scored := make([]viking.RankedCandidate, 0, len(chunks))
	for _, c := range chunks {
		vec, ok := vecsByHash[c.ContentSHA256]
		if !ok {
			continue
		}
		sim := viking.CosineSimilarity(qVec, vec)
		if sim < hybridMinCosine {
			continue
		}
		scored = append(scored, viking.RankedCandidate{
			Chunk:       c,
			VectorScore: sim,
		})
	}
	slices.SortFunc(scored, func(a, b viking.RankedCandidate) int {
		if c := cmp.Compare(b.VectorScore, a.VectorScore); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Chunk.Path, b.Chunk.Path); c != 0 {
			return c
		}
		return cmp.Compare(a.Chunk.ChunkIndex, b.Chunk.ChunkIndex)
	})
	if len(scored) > limit {
		scored = scored[:limit]
	}
	for i := range scored {
		scored[i].VectorRank = i + 1
	}
	return scored, inProgress, nil
}

func (a *App) ensureChunkEmbeddings(ctx context.Context, repoKey, sha string, emb *viking.Embedder) (map[string][]float32, int, error) {
	return a.ensureChunkEmbeddingsForBranch(ctx, repoKey, "", sha, emb)
}

func (a *App) ensureChunkEmbeddingsForBranch(ctx context.Context, repoKey, branch, sha string, emb *viking.Embedder) (map[string][]float32, int, error) {
	modelID := emb.ModelID()
	rows, err := dbgen.New(a.db).SearchListChunksWithEmbeddings(ctx, dbgen.SearchListChunksWithEmbeddingsParams{
		RepoKey:   repoKey,
		CommitSha: sha,
		ModelID:   modelID,
		Branch:    normalizeSearchBranch(branch),
	})
	if err != nil {
		return nil, 0, err
	}

	vecs := make(map[string][]float32)
	var missingHashes []string
	var missingTexts []string
	for _, r := range rows {
		if len(r.Vector) > 0 {
			if decoded, decErr := viking.DecodeVector(r.Vector); decErr == nil {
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

	for start := 0; start < len(missingHashes); start += hybridEmbedBatchSize {
		remaining := len(missingHashes) - start
		if ctx.Err() != nil {
			return vecs, remaining, ctx.Err()
		}
		end := min(start+hybridEmbedBatchSize, len(missingHashes))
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

func (a *App) persistEmbeddingBatch(ctx context.Context, modelID string, hashes []string, computed [][]float32, vecs map[string][]float32) error {
	return pgx.BeginFunc(ctx, a.db, func(tx pgx.Tx) error {
		q := dbgen.New(tx)
		for i, hash := range hashes {
			encoded := viking.EncodeVector(computed[i])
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
