package knowledge

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"

	"vernier/internal/desk/deskkit"
	"vernier/internal/gitcheck"
	"vernier/internal/rag"
	"vernier/internal/security"
)

// SearchService selects the configured index and verifies hits against repository content.
type SearchService struct {
	Repo          deskkit.RepoProvider[gitcheck.Repository]
	Active        deskkit.RepoProvider[gitcheck.Repository]
	BaseBranch    func() string
	Cache         *Cache
	Hybrid        *HybridIndex
	universalOnce sync.Once
	universal     *universalCache
}

func (a *SearchService) universalStore() *universalCache {
	if a == nil {
		return nil
	}
	if a.Cache != nil {
		return universalCacheFor(a.Cache)
	}
	a.universalOnce.Do(func() {
		a.universal = newUniversalCache()
	})
	return a.universal
}

type SearchQueryRequest struct {
	Query string `json:"query" required:"false"`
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
	Hits           []rag.Hit             `json:"hits"`
	GitRef         *gitcheck.RefSnapshot `json:"git_ref,omitempty"`
}

func (a *SearchService) Find(ctx context.Context, query string) ([]rag.Hit, error) {
	resp, code := a.Search(ctx, query)
	switch resp.Status {
	case rag.StatusOK, rag.StatusNoMatches:
		return resp.Hits, nil
	case rag.StatusBadQuery:
		msg := resp.Reason
		if msg == "" {
			msg = "Некорректный запрос поиска: укажите непустую фразу до 1000 байт."
		}
		return nil, deskkit.BadRequest(msg)
	case rag.StatusAccessDenied, rag.StatusAccessUnknown:
		return nil, deskkit.Forbidden(resp.Reason)
	case rag.StatusUnconfigured:
		return nil, deskkit.NotImplemented("Поиск не настроен: не подключён локальный репозиторий проекта.")
	default:
		return nil, deskkit.StatusError(code, resp.Reason)
	}
}

func (a *SearchService) SearchRaw(ctx context.Context, raw []byte) (SearchResponse, int) {
	var input SearchQueryRequest
	if err := json.Unmarshal(raw, &input); err != nil {
		resp := SearchResponse{
			Status: rag.StatusBadQuery,
			Reason: "Некорректный формат запроса поиска.",
			Hits:   []rag.Hit{},
		}
		return resp, http.StatusBadRequest
	}
	return a.Search(ctx, input.Query)
}

func (a *SearchService) Search(ctx context.Context, query string) (SearchResponse, int) {
	if ctx.Err() != nil {
		return restrictedSearch(ctx.Err())
	}
	resp := SearchResponse{Hits: []rag.Hit{}}

	if err := rag.ValidateQuery(query); err != nil {
		resp.Status = rag.StatusBadQuery
		resp.Reason = "Некорректный запрос поиска: нужна непустая фраза до 1000 байт."
		return resp, http.StatusBadRequest
	}
	if hasSecret, findings, err := security.HasSecrets(ctx, query); err != nil {
		resp.Status = rag.StatusBadQuery
		resp.Reason = "Проверка поискового запроса на секреты завершилась ошибкой; запрос отклонён."
		return resp, http.StatusBadRequest
	} else if hasSecret {
		resp.Status = rag.StatusBadQuery
		resp.Reason = fmt.Sprintf("Запрос содержит возможный секрет (%s) и отклонён.", security.FormatRuleIDs(findings))
		return resp, http.StatusBadRequest
	}

	fallbackScope := a.FallbackScope()
	if a.Hybrid != nil {
		if repo, ok := a.Repo(); ok {
			if hybridRes, hybridIssues, hybridErr := a.SearchHybrid(ctx, repo, fallbackScope, query); hybridErr == nil {
				return a.Finalize(ctx, hybridRes, hybridIssues...), http.StatusOK
			}
		}
	}
	if idx, idxIssues, ok := a.BM25Index(ctx, fallbackScope); ok {
		reason := "Гибридный индекс PostgreSQL 17 не подключён; выполнен локальный резервный поиск Okapi BM25 по документам репозитория."
		bmRes, err := rag.SearchBM25(
			idx,
			fallbackScope,
			rag.BackendLocalBM25,
			query,
			reason,
		)
		if err == nil {
			issues := append([]SearchIssue{{
				Code:    "local_bm25_fallback",
				Message: reason,
			}}, idxIssues...)
			return a.Finalize(ctx, bmRes, issues...), http.StatusOK
		}
	}
	resp.Status = rag.StatusUnconfigured
	resp.Reason = "Поиск не настроен: не подключён локальный репозиторий проекта."
	resp.Limitation = "Откройте локальный Git-репозиторий проекта в vrn-desk, чтобы искать по материалам."
	resp.Issues = []SearchIssue{{
		Code:    "search_unconfigured",
		Message: resp.Reason,
	}}
	return resp, http.StatusNotImplemented
}

func (a *SearchService) Finalize(ctx context.Context, res rag.SearchResult, extraIssues ...SearchIssue) SearchResponse {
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
		Hits:        []rag.Hit{},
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
	if resp.Mode == rag.ModeTextFallback {
		msg := resp.Limitation
		if msg == "" {
			msg = "Выполнен резервный текстовый поиск вместо семантического."
		}
		addIssue("text_fallback", msg)
	}
	if resp.Mode == rag.ModeUndisclosed {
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
		hits := make([]rag.Hit, len(res.Hits))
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
func (a *SearchService) verifyHybridSearchOrigins(ctx context.Context, resp *SearchResponse) {
	if resp == nil || len(resp.Hits) == 0 || resp.GitRef == nil {
		return
	}
	repo, ok := a.Repo()
	if !ok || repo.Key == "" || resp.Backend != rag.BackendLocalHybrid || resp.Scope != a.FallbackScope() {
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
		if !matched || !IsLocalSearchDocument(docPath) || rag.ValidateResourceURI(h.URI, resp.Scope) != nil {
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

func (a *SearchService) FallbackScope() string {
	if repo, ok := a.Repo(); ok && repo.Key != "" {
		candidate := "vernier://resources/git/" + repo.Key + "/"
		if rag.ValidateResourceURI(candidate, "") == nil {
			return candidate
		}
	}
	return "vernier://resources/local/"
}

func (a *SearchService) BM25Index(ctx context.Context, scope string) (*rag.BM25Index, []SearchIssue, bool) {
	repo, ok := a.Repo()
	if !ok || a.Cache == nil {
		return nil, nil, false
	}
	return a.Cache.BM25(ctx, repo, scope)
}
