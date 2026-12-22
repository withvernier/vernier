package knowledge

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/gitcheck"
	"vernier/internal/rag"
	"vernier/internal/security"
)

// UniversalSearchRequest is the payload for POST /api/search/universal.
type UniversalSearchRequest struct {
	PreferredPaths []string `json:"preferred_paths,omitempty" maxItems:"16" doc:"Project-relative paths to validate and prioritize in empty code searches"`
	Query          string   `json:"query" required:"false" doc:"Free-text search query across the whole project"`
	Scope          string   `json:"scope,omitempty" doc:"Use code for file names and contents, or recently changed files when the query is empty"`
	Limit          int      `json:"limit,omitempty" doc:"Maximum number of unified results (default 20, max 50)"`
}

// UniversalSearchResponse is the typed envelope returned by POST /api/search/universal.
type UniversalSearchResponse struct {
	Query  string               `json:"query"`
	Status string               `json:"status"`
	Hits   []UniversalSearchHit `json:"hits"`
	Total  int                  `json:"total"`
}

// UniversalSearch combines the operator's authorized state with indexed documents and Git.
type UniversalSearch struct {
	*SearchService
	Queries   *dbgen.Queries
	ReadState func(context.Context) (json.RawMessage, error)
	RunGit    func(context.Context, string, ...string) (string, error)
}

const (
	universalDefaultLimit = 20
	universalMaxLimit     = 50
	universalCodeTimeout  = 500 * time.Millisecond
)

func (a *UniversalSearch) SearchUniversal(ctx context.Context, req UniversalSearchRequest) (UniversalSearchResponse, int) {
	raw := strings.TrimSpace(req.Query)
	limit := min(max(req.Limit, 0), universalMaxLimit)
	if limit == 0 {
		limit = universalDefaultLimit
	}
	if req.Scope == "code" && raw == "" {
		return a.searchCodeFiles(ctx, raw, limit, req.PreferredPaths)
	}
	if (req.Scope != "" && req.Scope != "code") || rag.ValidateQuery(raw) != nil {
		return UniversalSearchResponse{Status: rag.StatusBadQuery, Hits: []UniversalSearchHit{}}, http.StatusBadRequest
	}
	if hasSecret, _, err := security.HasSecrets(ctx, raw); err != nil || hasSecret {
		return UniversalSearchResponse{Status: rag.StatusBadQuery, Hits: []UniversalSearchHit{}}, http.StatusBadRequest
	}
	if req.Scope == "code" {
		return a.searchCodeFiles(ctx, raw, limit, nil)
	}

	search := NewOperatorSearch(raw)
	repo, hasRepo, sha, scope := a.resolveUniversalRepo(ctx)

	var (
		docsEntry *universalDocsEntry
		bm25Hits  []rag.Hit
		dbEntry   universalDBEntry
		ragRows   []dbgen.RagSearchLexicalRow
		codeFiles []universalCodeFile
		grepOut   string
		wg        sync.WaitGroup
	)
	if hasRepo && sha != "" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			docsEntry, bm25Hits = a.collectUniversalDocsAndC4(ctx, repo, sha, scope, raw)
		}()
	}
	if a.Queries != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			dbEntry = a.collectUniversalDBEntities(ctx)
		}()
	}
	codeCtx, cancelCode := context.WithTimeout(ctx, universalCodeTimeout)
	defer cancelCode()
	if a.Queries != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if rows, err := a.Queries.RagSearchLexical(codeCtx, dbgen.RagSearchLexicalParams{Query: raw, RowLimit: 24}); err == nil {
				ragRows = rows
			}
		}()
	}
	if hasRepo && sha != "" && a.RunGit != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			codeFiles = a.loadUniversalCodeFileList(codeCtx, repo, sha)
			grepOut = runUniversalGitGrep(codeCtx, repo.Path, sha, raw, search.tokens, a.RunGit)
		}()
	}
	wg.Wait()

	if docsEntry != nil {
		search.addCachedDocuments(docsEntry, scope, bm25Hits, false)
	}
	if dbEntry.hasSnap {
		search.addStateSnapshot(dbEntry.snap)
	}
	if dbEntry.hasZones {
		search.AddZones(dbEntry.zones)
	}
	if len(ragRows) > 0 {
		search.AddRAG(ragRows)
	}
	if len(codeFiles) > 0 {
		search.AddCodeFiles(codeFiles)
	}
	if grepOut != "" {
		search.addGitGrepOutput(sha, grepOut)
	}

	hits, total := search.Hits(ctx, limit, time.Now().UTC())
	status := rag.StatusOK
	if len(hits) == 0 {
		status = rag.StatusNoMatches
	}
	return UniversalSearchResponse{Query: raw, Status: status, Hits: hits, Total: total}, http.StatusOK
}

func (a *UniversalSearch) resolveUniversalRepo(ctx context.Context) (gitcheck.Repository, bool, string, string) {
	if a.SearchService == nil || a.Repo == nil {
		return gitcheck.Repository{}, false, "", ""
	}
	repo, ok := a.ActiveRepo()
	if !ok {
		return gitcheck.Repository{}, false, "", ""
	}
	scope := a.FallbackScope()
	sha, err := repo.Head(ctx, repo.Branch)
	if err != nil {
		return repo, true, "", scope
	}
	return repo, true, sha, scope
}

func (a *UniversalSearch) collectUniversalDocsAndC4(ctx context.Context, repo gitcheck.Repository, sha, scope, query string) (*universalDocsEntry, []rag.Hit) {
	key := universalDocsKey{repoKey: repo.Key, repoPath: repo.Path, sha: sha, scope: scope}
	load := func(loadCtx context.Context) (map[string]string, error) {
		return repo.Documents(loadCtx, sha, IsUniversalRepoDoc,
			"openspec/architecture.yaml", "openspec/specs", "openspec/changes", "docs", "README.md")
	}
	var (
		entry *universalDocsEntry
		err   error
	)
	if store := a.SearchService.universalStore(); store != nil {
		entry, err = store.getDocs(ctx, key, load)
	} else if rawDocs, lErr := load(ctx); lErr == nil {
		entry = buildUniversalDocsEntry(key, rawDocs)
	} else {
		err = lErr
	}
	if err != nil || entry == nil {
		return nil, nil
	}
	var hits []rag.Hit
	if a.Queries == nil {
		if idx := entry.bm25Index(); idx != nil {
			if res, bErr := rag.SearchBM25(idx, scope, rag.BackendLocalBM25, query, ""); bErr == nil {
				hits = res.Hits
			}
		}
	}
	return entry, hits
}

func (a *UniversalSearch) collectUniversalDBEntities(ctx context.Context) universalDBEntry {
	if a.Queries == nil {
		return universalDBEntry{}
	}
	canSeePrivate := deskkit.PrincipalFromContext(ctx).CanReviewOrMerge()
	load := func(loadCtx context.Context) (universalDBEntry, error) {
		var (
			entry    universalDBEntry
			firstErr error
		)
		if a.ReadState != nil {
			raw, err := a.ReadState(loadCtx)
			if err != nil {
				firstErr = err
			} else if uErr := json.Unmarshal(raw, &entry.snap); uErr != nil {
				firstErr = uErr
			} else {
				if !canSeePrivate {
					entry.snap = filterPrivateSnapshot(entry.snap)
				}
				entry.hasSnap = true
			}
		}
		rows, err := a.loadUniversalZones(loadCtx, canSeePrivate)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
		} else {
			entry.zones = rows
			entry.hasZones = true
		}
		return entry, firstErr
	}
	if store := a.SearchService.universalStore(); store != nil {
		if rev, err := a.Queries.GetDeskRev(ctx); err == nil && rev > 0 {
			entry, _ := store.getDBSnapshotForVisibility(ctx, rev, canSeePrivate, load)
			return entry
		}
	}
	entry, _ := load(ctx)
	return entry
}

func (a *UniversalSearch) loadUniversalZones(ctx context.Context, canSeePrivate bool) ([]dbgen.ZoneListAllRow, error) {
	if canSeePrivate {
		return a.Queries.ZoneListAll(ctx)
	}
	excluded, err := a.Queries.ZoneListExcludingZone(ctx, ZonePrivate)
	if err != nil {
		return nil, err
	}
	rows := make([]dbgen.ZoneListAllRow, len(excluded))
	for i, r := range excluded {
		rows[i] = dbgen.ZoneListAllRow(r)
	}
	return rows, nil
}

func filterPrivateSnapshot(snap universalStateSnapshot) universalStateSnapshot {
	if len(snap.Letters) == 0 {
		return snap
	}
	n := 0
	for _, l := range snap.Letters {
		if l.Private || (l.Provenance != nil && strings.EqualFold(strings.TrimSpace(l.Provenance.Confidentiality), ZonePrivate)) {
			continue
		}
		snap.Letters[n] = l
		n++
	}
	snap.Letters = snap.Letters[:n:n]
	return snap
}

func (a *UniversalSearch) loadUniversalCodeFileList(ctx context.Context, repo gitcheck.Repository, sha string) []universalCodeFile {
	if a.RunGit == nil {
		return nil
	}
	key := universalCodeKey{repoKey: repo.Key, repoPath: repo.Path, sha: sha}
	load := func(loadCtx context.Context) ([]universalCodeFile, error) {
		return loadUniversalCodeFiles(loadCtx, repo.Path, sha, a.RunGit)
	}
	if store := a.SearchService.universalStore(); store != nil {
		files, _ := store.getCodeFiles(ctx, key, load)
		return files
	}
	files, _ := load(ctx)
	return files
}
