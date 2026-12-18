package desk

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"path"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/danielgtaylor/huma/v2"

	"vernier/internal/gitcheck"
	"vernier/internal/openspec"
	"vernier/internal/security"
	"vernier/internal/viking"
)

const maxLocalSearchDocBytes = 256 << 10

type searchQueryRequest struct {
	Query string `json:"query" required:"false"`
}

// SearchIssue describes a structured degradation, truncation, or security audit notice.
type SearchIssue struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// SearchResponse exposes structured search diagnostics and optional Git ref verification.
type SearchResponse struct {
	Available      bool                  `json:"available"`
	Degraded       bool                  `json:"degraded,omitempty"`
	Status         string                `json:"status"`
	Scope          string                `json:"scope,omitempty"`
	RequestedScope string                `json:"requested_scope,omitempty"`
	Backend        string                `json:"backend,omitempty"`
	Mode           string                `json:"mode,omitempty"`
	Reason         string                `json:"reason,omitempty"`
	Limitation     string                `json:"limitation,omitempty"`
	FilteredOut    int                   `json:"filtered_out,omitempty"`
	Truncated      int                   `json:"truncated,omitempty"`
	Issues         []SearchIssue         `json:"issues,omitempty"`
	Hits           []viking.Hit          `json:"hits"`
	GitRef         *gitcheck.RefSnapshot `json:"git_ref,omitempty"`
}

type bm25CacheEntry struct {
	sha    string
	scope  string
	index  *viking.BM25Index
	issues []SearchIssue
}

var (
	bm25CacheMu sync.RWMutex
	bm25Cache   = map[string]bm25CacheEntry{}
)

func (a *App) findContext(ctx context.Context, query string) ([]viking.Hit, error) {
	resp, code := a.searchContext(ctx, query)
	switch resp.Status {
	case viking.StatusOK, viking.StatusNoMatches:
		return resp.Hits, nil
	case viking.StatusBadQuery:
		msg := resp.Reason
		if msg == "" {
			msg = "Некорректный запрос поиска: укажите непустую фразу до 1000 байт."
		}
		return nil, huma.Error400BadRequest(msg)
	case viking.StatusAccessDenied, viking.StatusAccessUnknown:
		return nil, huma.Error403Forbidden(resp.Reason)
	case viking.StatusUnconfigured:
		return nil, huma.Error501NotImplemented("Поиск не настроен: не подключён локальный репозиторий проекта.")
	default:
		return nil, huma.NewError(code, resp.Reason)
	}
}

func (a *App) searchRaw(ctx context.Context, raw []byte) (SearchResponse, int) {
	var input searchQueryRequest
	if err := json.Unmarshal(raw, &input); err != nil {
		resp := SearchResponse{
			Status: viking.StatusBadQuery,
			Reason: "Некорректный формат запроса поиска.",
			Hits:   []viking.Hit{},
		}
		return resp, http.StatusBadRequest
	}
	return a.searchContext(ctx, input.Query)
}

func (a *App) searchContext(ctx context.Context, query string) (SearchResponse, int) {
	if ctx.Err() != nil {
		return restrictedSearch(ctx.Err())
	}
	resp := SearchResponse{Hits: []viking.Hit{}}

	if err := viking.ValidateQuery(query); err != nil {
		resp.Status = viking.StatusBadQuery
		resp.Reason = "Некорректный запрос поиска: нужна непустая фраза до 1000 байт."
		return resp, http.StatusBadRequest
	}
	if hasSecret, findings, err := security.HasSecrets(ctx, query); err != nil {
		resp.Status = viking.StatusBadQuery
		resp.Reason = "Проверка поискового запроса на секреты завершилась ошибкой; запрос отклонён."
		return resp, http.StatusBadRequest
	} else if hasSecret {
		resp.Status = viking.StatusBadQuery
		resp.Reason = fmt.Sprintf("Запрос содержит возможный секрет (%s) и отклонён.", security.FormatRuleIDs(findings))
		return resp, http.StatusBadRequest
	}

	fallbackScope := a.defaultFallbackScope()
	if a.db != nil {
		if repo, ok := a.searchRepo(); ok {
			if hybridRes, hybridIssues, hybridErr := a.searchHybridLocal(ctx, repo, fallbackScope, query); hybridErr == nil {
				return a.finalizeSearchResponse(ctx, hybridRes, hybridIssues...), http.StatusOK
			}
		}
	}
	if idx, idxIssues, ok := a.localBM25Index(ctx, fallbackScope); ok {
		reason := "Гибридный индекс PostgreSQL 17 не подключён; выполнен локальный резервный поиск Okapi BM25 по документам репозитория."
		bmRes, err := viking.SearchBM25(
			idx,
			fallbackScope,
			viking.BackendLocalBM25,
			query,
			reason,
		)
		if err == nil {
			issues := append([]SearchIssue{{
				Code:    "local_bm25_fallback",
				Message: reason,
			}}, idxIssues...)
			return a.finalizeSearchResponse(ctx, bmRes, issues...), http.StatusOK
		}
	}
	resp.Status = viking.StatusUnconfigured
	resp.Reason = "Поиск не настроен: не подключён локальный репозиторий проекта."
	resp.Limitation = "Откройте локальный Git-репозиторий проекта в vrn-desk, чтобы искать по материалам."
	resp.Issues = []SearchIssue{{
		Code:    "search_unconfigured",
		Message: resp.Reason,
	}}
	return resp, http.StatusNotImplemented
}

func (a *App) finalizeSearchResponse(ctx context.Context, res viking.SearchResult, extraIssues ...SearchIssue) SearchResponse {
	resp := SearchResponse{
		Available:   true,
		Degraded:    res.Degraded,
		Status:      res.Status,
		Scope:       res.Scope,
		Backend:     res.Backend,
		Mode:        res.Mode,
		Reason:      res.Reason,
		Limitation:  res.Limitation,
		FilteredOut: res.FilteredOut,
		Truncated:   res.Truncated,
		Hits:        []viking.Hit{},
	}

	var issues []SearchIssue
	addIssue := func(code, message string) {
		message = strings.TrimSpace(message)
		if code == "" || message == "" {
			return
		}
		for _, existing := range issues {
			if existing.Code == code && existing.Message == message {
				return
			}
		}
		issues = append(issues, SearchIssue{Code: code, Message: message})
	}
	for _, iss := range extraIssues {
		addIssue(iss.Code, iss.Message)
	}
	if resp.Degraded && len(issues) == 0 {
		msg := resp.Reason
		if msg == "" {
			msg = resp.Limitation
		}
		if msg == "" {
			msg = "Поиск выполнен в режиме деградации."
		}
		addIssue("search_degraded", msg)
	}
	if resp.Mode == viking.ModeTextFallback {
		msg := resp.Limitation
		if msg == "" {
			msg = "Выполнен резервный текстовый поиск вместо семантического."
		}
		addIssue("text_fallback", msg)
	}
	if resp.Mode == viking.ModeUndisclosed {
		msg := resp.Limitation
		if msg == "" {
			msg = "Поисковый провайдер не раскрыл способ поиска."
		}
		addIssue("mode_undisclosed", msg)
	}
	if resp.Truncated > 0 {
		addIssue("results_truncated", fmt.Sprintf("Часть результатов поиска усечена: скрыто %d совпадений.", resp.Truncated))
	}
	if resp.FilteredOut > 0 {
		addIssue("results_filtered", fmt.Sprintf("Часть результатов отфильтрована: %d.", resp.FilteredOut))
	}

	if len(res.Hits) > 0 {
		hits := make([]viking.Hit, len(res.Hits))
		copy(hits, res.Hits)
		for i := range hits {
			secretRedacted := false
			if hits[i].Abstract != "" {
				redacted, sf, err := security.Redact(ctx, hits[i].Abstract)
				if err != nil {
					hits[i].Abstract = "[REDACTED:detector-error]"
					addIssue("audit_detector_error", fmt.Sprintf("Ошибка проверки секретов для %s; фрагмент скрыт.", hits[i].URI))
				} else {
					hits[i].Abstract = redacted
					if len(sf) > 0 {
						secretRedacted = true
					}
				}
			}
			if hits[i].Title != "" {
				redacted, sf, err := security.Redact(ctx, hits[i].Title)
				if err != nil {
					hits[i].Title = "[REDACTED:detector-error]"
					addIssue("audit_detector_error", fmt.Sprintf("Ошибка проверки секретов для %s; заголовок скрыт.", hits[i].URI))
				} else {
					hits[i].Title = redacted
					if len(sf) > 0 {
						secretRedacted = true
					}
				}
			}
			if secretRedacted {
				addIssue("audit_secret_redacted", fmt.Sprintf("Возможные секреты в результате %s были отредактированы.", hits[i].URI))
			}

			if auditRep, auditErr := security.AuditText(ctx, hits[i].URI, hits[i].Title+"\n"+hits[i].Abstract); auditErr == nil && len(auditRep.Findings) > 0 {
				hits[i].Title, _ = security.StripDangerousUnicode(hits[i].Title)
				hits[i].Abstract, _ = security.StripDangerousUnicode(hits[i].Abstract)
				ruleIDs := uniqueAuditRuleIDs(auditRep.Findings, false)
				if len(ruleIDs) > 0 {
					addIssue("audit_finding", fmt.Sprintf("Аудит безопасности выявил %s в результате %s.", strings.Join(ruleIDs, ", "), hits[i].URI))
				}
			}
		}
		resp.Hits = hits
	}
	if len(issues) > 0 {
		resp.Issues = issues
	}
	a.verifySearchOrigins(ctx, &resp)
	a.verifyHybridSearchOrigins(ctx, &resp)
	return resp
}

// verifyHybridSearchOrigins binds local PostgreSQL hybrid/lexical hits to exact files
// confirmed in local Git at the indexed target-branch commit without weakening external checks.
func (a *App) verifyHybridSearchOrigins(ctx context.Context, resp *SearchResponse) {
	if resp == nil || len(resp.Hits) == 0 || resp.GitRef == nil {
		return
	}
	repo, ok := a.searchRepo()
	if !ok || repo.Key == "" || resp.Backend != viking.BackendLocalHybrid || resp.Scope != a.defaultFallbackScope() {
		return
	}
	sha := resp.Hits[0].Version
	if sha == "" {
		return
	}
	paths := make([]string, 0, len(resp.Hits))
	wanted := make(map[string]bool, len(resp.Hits))
	for _, h := range resp.Hits {
		if h.Version != sha {
			return
		}
		docPath, matched := strings.CutPrefix(h.URI, resp.Scope)
		if !matched || !isLocalSearchDocument(docPath) || viking.ValidateResourceURI(h.URI, resp.Scope) != nil {
			continue
		}
		if !wanted[docPath] {
			wanted[docPath] = true
			paths = append(paths, docPath)
		}
	}
	if len(paths) == 0 {
		return
	}
	files, err := repo.Documents(ctx, sha, func(p string) bool { return wanted[p] }, paths...)
	if err != nil {
		return
	}
	snap := resp.GitRef
	allVerified := true
	anyVerified := false
	for i, h := range resp.Hits {
		docPath, matched := strings.CutPrefix(h.URI, resp.Scope)
		body, ok := files[docPath]
		if !matched || !ok {
			allVerified = false
			continue
		}
		digest := fmt.Sprintf("%x", sha256.Sum256([]byte(body)))
		if h.Digest != "" && h.Digest != digest {
			allVerified = false
			continue
		}
		anyVerified = true
		resp.Hits[i].Digest = digest
		resp.Hits[i].Verification = gitcheck.RefStatusVerified
		ref := gitcheck.ResolvedRef{
			URI:      h.URI,
			Path:     docPath,
			Branch:   repo.Branch,
			SHA:      sha,
			Verified: true,
			Status:   gitcheck.RefStatusVerified,
			ADR:      gitcheck.ADRFromRepoPath(docPath),
		}
		snap.Refs[i] = ref
	}
	if anyVerified {
		snap.Branch = repo.Branch
		snap.SHA = sha
		if allVerified {
			snap.Status = gitcheck.RefStatusVerified
		}
	}
}

func uniqueAuditRuleIDs(findings []security.AuditFinding, highOnly bool) []string {
	seen := make(map[string]struct{}, len(findings))
	ids := make([]string, 0, len(findings))
	for _, f := range findings {
		if highOnly && f.Severity != security.SeverityHigh {
			continue
		}
		id := strings.TrimSpace(f.RuleID)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

func isLocalSearchDocument(name string) bool {
	if strings.HasPrefix(name, "openspec/changes/archive/") {
		return false
	}
	if openspec.IsDocument(name) || name == "README.md" {
		return true
	}
	if !strings.HasPrefix(name, "openspec/changes/") && !strings.HasPrefix(name, "docs/") {
		return false
	}
	for seg := range strings.SplitSeq(name, "/") {
		if strings.HasPrefix(seg, ".") {
			return false
		}
	}
	ext := strings.ToLower(path.Ext(name))
	return ext == ".md" || ext == ".yaml" || ext == ".yml"
}

func (a *App) defaultFallbackScope() string {
	if repo, ok := a.searchRepo(); ok && repo.Key != "" {
		candidate := "viking://resources/git/" + repo.Key + "/"
		if viking.ValidateResourceURI(candidate, "") == nil {
			return candidate
		}
	}
	return "viking://resources/local/"
}

func (a *App) localBM25Index(ctx context.Context, scope string) (*viking.BM25Index, []SearchIssue, bool) {
	repo, ok := a.searchRepo()
	if !ok {
		return nil, nil, false
	}
	sha, err := repo.Head(ctx, repo.Branch)
	if err != nil || sha == "" {
		return nil, nil, false
	}
	cacheKey := repo.Path + "\x00" + repo.Branch
	bm25CacheMu.RLock()
	entry, cached := bm25Cache[cacheKey]
	bm25CacheMu.RUnlock()
	if cached && entry.sha == sha && entry.scope == scope && entry.index != nil {
		return entry.index, slices.Clone(entry.issues), entry.index.Len() > 0
	}

	var indexIssues []SearchIssue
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
		if err != nil || len(files) == 0 {
			return nil, nil, false
		}
		indexIssues = append(indexIssues, SearchIssue{
			Code:    "local_index_partial",
			Message: "Расширенный локальный индекс (docs/changes/README) недоступен; индексирован только базовый каталог OpenSpec/ADR.",
		})
	}
	if len(files) == 0 {
		return nil, nil, false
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
		indexIssues = append(indexIssues, SearchIssue{
			Code:    "local_index_skipped_docs",
			Message: fmt.Sprintf("Пропущено %d локальных документов (не-UTF-8 или превышен лимит размера).", skipped),
		})
	}
	if len(cleanFiles) == 0 {
		return nil, nil, false
	}

	idx := viking.NewBM25IndexFromFiles(cleanFiles, scope, sha)
	if idx.Len() == 0 {
		return nil, nil, false
	}

	bm25CacheMu.Lock()
	bm25Cache[cacheKey] = bm25CacheEntry{
		sha:    sha,
		scope:  scope,
		index:  idx,
		issues: slices.Clone(indexIssues),
	}
	bm25CacheMu.Unlock()
	return idx, indexIssues, true
}

func (a *App) searchRepo() (gitcheck.Repository, bool) {
	if a.project != "" {
		repo, ok := a.repos[a.project]
		return repo, ok
	}
	if len(a.repos) == 1 {
		for _, repo := range a.repos {
			return repo, true
		}
	}
	return gitcheck.Repository{}, false
}
