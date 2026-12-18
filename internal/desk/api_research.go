package desk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/research"
)

const (
	researchPaperCacheTTL = 7 * 24 * time.Hour
	researchQueryCacheTTL = 24 * time.Hour
)

var (
	researchClientsMu sync.RWMutex
	researchClients   = make(map[*App]*research.Client)
)

func init() {
	agentRoles := []PrincipalRole{RoleOperator, RoleAgent}
	RegisterFeatureMux("research", func(mux *http.ServeMux, a *App) {
		mux.HandleFunc("POST /api/agent/research/search", a.handleResearchSearch)
		mux.HandleFunc("GET /api/agent/research/paper/{id...}", a.handleResearchFetchPaper)
	})
	RegisterRouteACL(RouteACLRule{Method: http.MethodPost, Path: "/api/agent/research/search", AllowedRoles: agentRoles})
	RegisterRouteACL(RouteACLRule{Method: http.MethodGet, PathPrefix: "/api/agent/research/paper/", AllowedRoles: agentRoles})
}

// SetResearchClient overrides the scientific research HTTP client for an App instance (used in offline tests).
func (a *App) SetResearchClient(c *research.Client) {
	researchClientsMu.Lock()
	defer researchClientsMu.Unlock()
	if c == nil {
		delete(researchClients, a)
		return
	}
	researchClients[a] = c
}

func (a *App) researchClient() (*research.Client, error) {
	researchClientsMu.RLock()
	cli := researchClients[a]
	researchClientsMu.RUnlock()
	if cli != nil {
		return cli, nil
	}
	return research.NewClient(research.Config{})
}

func (a *App) handleResearchSearch(w http.ResponseWriter, r *http.Request) {
	if a == nil || a.db == nil {
		writeSecurityError(w, r, http.StatusServiceUnavailable, "База данных недоступна.")
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxAPIBodyBytes+1))
	if err != nil {
		writeSecurityError(w, r, http.StatusBadRequest, "Не удалось прочитать тело запроса.")
		return
	}
	if int64(len(raw)) > maxAPIBodyBytes {
		writeSecurityError(w, r, http.StatusRequestEntityTooLarge, "Размер тела запроса превышает допустимый лимит.")
		return
	}
	var req research.SearchRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		writeSecurityError(w, r, http.StatusBadRequest, "Некорректный JSON-запрос.")
		return
	}
	req.Query = strings.TrimSpace(req.Query)
	if req.Query == "" {
		writeSecurityError(w, r, http.StatusBadRequest, "Поле query обязательно для поиска научных статей.")
		return
	}
	sources, err := research.NormalizeSources(req.Sources)
	if err != nil {
		writeSecurityError(w, r, http.StatusBadRequest, err.Error())
		return
	}
	req.Sources = sources
	req.Limit = research.NormalizeLimit(req.Limit)
	qHash := research.ComputeQueryHash(req.Query, req.Sources, req.Limit)

	res, status, errMsg := a.executeResearchSearch(r.Context(), req, qHash)
	if status != http.StatusOK {
		writeSecurityError(w, r, status, errMsg)
		return
	}
	a.maybeRecordResearchTaint(r.Context(), req.RunID, req.TaskID, "research:search:"+qHash[:12])
	writeResearchJSON(w, http.StatusOK, res)
}

func (a *App) executeResearchSearch(ctx context.Context, req research.SearchRequest, qHash string) (research.SearchResult, int, string) {
	q := dbgen.New(a.db)
	if !req.Refresh {
		if cached, ok := loadCachedResearchQuery(ctx, q, qHash); ok {
			return cached, http.StatusOK, ""
		}
	}
	if req.Offline {
		res, err := searchResearchOfflineFTS(ctx, q, req, qHash, false, "")
		if err != nil {
			return research.SearchResult{}, http.StatusInternalServerError, internalAPIErrorMessage
		}
		return res, http.StatusOK, ""
	}
	cli, err := a.researchClient()
	if err != nil {
		return research.SearchResult{}, http.StatusInternalServerError, internalAPIErrorMessage
	}
	res, searchErr := cli.Search(ctx, req)
	if searchErr != nil {
		fallback, fErr := searchResearchOfflineFTS(ctx, q, req, qHash, true, fmt.Sprintf("upstream unavailable (%v); served from offline PG17 FTS cache", searchErr))
		if fErr == nil && len(fallback.Papers) > 0 {
			return fallback, http.StatusOK, ""
		}
		return research.SearchResult{}, http.StatusBadGateway, fmt.Sprintf("Внешние научные источники недоступны: %v", searchErr)
	}
	persistResearchSearch(ctx, q, res)
	return res, http.StatusOK, ""
}

func (a *App) handleResearchFetchPaper(w http.ResponseWriter, r *http.Request) {
	if a == nil || a.db == nil {
		writeSecurityError(w, r, http.StatusServiceUnavailable, "База данных недоступна.")
		return
	}
	rawID := strings.TrimPrefix(strings.TrimSpace(r.PathValue("id")), "/")
	if decoded, err := url.PathUnescape(rawID); err == nil && strings.TrimSpace(decoded) != "" {
		rawID = strings.TrimSpace(decoded)
	}
	canonicalID, _, upstreamID, err := research.NormalizePaperID(rawID)
	if err != nil {
		writeSecurityError(w, r, http.StatusBadRequest, err.Error())
		return
	}
	doiLookup := ""
	if strings.HasPrefix(canonicalID, "doi:") {
		doiLookup = upstreamID
	}
	qv := r.URL.Query()
	offline := parseResearchBoolQuery(qv.Get("offline"))
	refresh := parseResearchBoolQuery(qv.Get("refresh"))

	res, status, errMsg := a.executeResearchFetch(r.Context(), rawID, canonicalID, doiLookup, offline, refresh)
	if status != http.StatusOK {
		writeSecurityError(w, r, status, errMsg)
		return
	}
	runID, _ := strconv.ParseInt(strings.TrimSpace(qv.Get("run_id")), 10, 64)
	a.maybeRecordResearchTaint(r.Context(), runID, strings.TrimSpace(qv.Get("task_id")), "research:paper:"+res.Paper.PaperID)
	writeResearchJSON(w, http.StatusOK, res)
}

func (a *App) executeResearchFetch(ctx context.Context, rawID, canonicalID, doiLookup string, offline, refresh bool) (research.FetchResult, int, string) {
	q := dbgen.New(a.db)
	cachedRow, cacheErr := q.ResearchGetPaperByIDOrDOI(ctx, dbgen.ResearchGetPaperByIDOrDOIParams{
		PaperID: canonicalID,
		Doi:     doiLookup,
	})
	hasCached := cacheErr == nil
	if hasCached && ((cachedRow.IsFresh && !refresh) || offline) {
		paper := mapCachedPaperRow(cachedRow.PaperID, cachedRow.Source, cachedRow.Doi, cachedRow.Title, cachedRow.Authors, cachedRow.PublishedYear, cachedRow.Venue, cachedRow.Citations, cachedRow.Url, cachedRow.Abstract, cachedRow.Payload, cachedRow.Tainted)
		return research.FetchResult{
			Paper:           paper,
			Cached:          true,
			OfflineFallback: offline && !cachedRow.IsFresh,
			IFC:             paper.IFC,
		}, http.StatusOK, ""
	}
	if offline {
		return research.FetchResult{}, http.StatusNotFound, "Статья не найдена в офлайн-кэше PG17."
	}
	cli, err := a.researchClient()
	if err != nil {
		return research.FetchResult{}, http.StatusInternalServerError, internalAPIErrorMessage
	}
	res, fetchErr := cli.Fetch(ctx, rawID)
	if fetchErr != nil {
		if hasCached {
			paper := mapCachedPaperRow(cachedRow.PaperID, cachedRow.Source, cachedRow.Doi, cachedRow.Title, cachedRow.Authors, cachedRow.PublishedYear, cachedRow.Venue, cachedRow.Citations, cachedRow.Url, cachedRow.Abstract, cachedRow.Payload, cachedRow.Tainted)
			return research.FetchResult{
				Paper:           paper,
				Cached:          true,
				OfflineFallback: true,
				Warnings:        []string{fmt.Sprintf("upstream unavailable (%v); served stale cached paper", fetchErr)},
				IFC:             paper.IFC,
			}, http.StatusOK, ""
		}
		if errors.Is(fetchErr, research.ErrPaperNotFound) {
			return research.FetchResult{}, http.StatusNotFound, "Статья не найдена в arXiv/OpenAlex."
		}
		return research.FetchResult{}, http.StatusBadGateway, fmt.Sprintf("Ошибка запроса к научным источникам: %v", fetchErr)
	}
	persistResearchPaper(ctx, q, res.Paper)
	return res, http.StatusOK, ""
}

func loadCachedResearchQuery(ctx context.Context, q *dbgen.Queries, qHash string) (research.SearchResult, bool) {
	row, err := q.ResearchGetFreshQueryCache(ctx, qHash)
	if err != nil {
		return research.SearchResult{}, false
	}
	var res research.SearchResult
	if json.Unmarshal(row.Payload, &res) != nil {
		return research.SearchResult{}, false
	}
	res.Cached = true
	res.IFC.Integrity = research.IFCIntegrityUntrusted
	res.IFC.Confidentiality = research.IFCConfidentialityPublic
	res.IFC.TrustLevel = research.TrustLevelUntrustedExternal
	res.IFC.Sanitized = true
	return res, true
}

func searchResearchOfflineFTS(ctx context.Context, q *dbgen.Queries, req research.SearchRequest, qHash string, fallback bool, warning string) (research.SearchResult, error) {
	rows, err := q.ResearchSearchPapersOfflineFTS(ctx, dbgen.ResearchSearchPapersOfflineFTSParams{
		Sources:  req.Sources,
		RowLimit: int32(req.Limit),
		Query:    req.Query,
	})
	if err != nil {
		return research.SearchResult{}, err
	}
	papers := make([]research.Paper, 0, len(rows))
	ifc := research.DefaultIFCLabels()
	for _, row := range rows {
		p := mapCachedPaperRow(row.PaperID, row.Source, row.Doi, row.Title, row.Authors, row.PublishedYear, row.Venue, row.Citations, row.Url, row.Abstract, row.Payload, row.Tainted)
		if p.IFC.Tainted {
			ifc.Tainted = true
		}
		if p.IFC.AuditBlocked {
			ifc.AuditBlocked = true
		}
		papers = append(papers, p)
	}
	var warnings []string
	if warning != "" {
		warnings = []string{warning}
	}
	return research.SearchResult{
		Query:           req.Query,
		QueryHash:       qHash,
		Sources:         req.Sources,
		Papers:          papers,
		Cached:          true,
		OfflineFallback: fallback,
		Warnings:        warnings,
		IFC:             ifc,
	}, nil
}

func persistResearchSearch(ctx context.Context, q *dbgen.Queries, res research.SearchResult) {
	paperIDs := make([]string, 0, len(res.Papers))
	for _, p := range res.Papers {
		persistResearchPaper(ctx, q, p)
		paperIDs = append(paperIDs, p.PaperID)
	}
	sourcesJSON, err := json.Marshal(res.Sources)
	if err != nil {
		return
	}
	idsJSON, err := json.Marshal(paperIDs)
	if err != nil {
		return
	}
	payloadJSON, err := json.Marshal(res)
	if err != nil {
		return
	}
	logNonFatalErr("research.upsert_query_cache", q.ResearchUpsertQueryCache(ctx, dbgen.ResearchUpsertQueryCacheParams{
		QueryHash: res.QueryHash,
		QueryText: res.Query,
		Sources:   sourcesJSON,
		PaperIds:  idsJSON,
		Payload:   payloadJSON,
		ExpiresAt: time.Now().UTC().Add(researchQueryCacheTTL),
	}))
}

func persistResearchPaper(ctx context.Context, q *dbgen.Queries, p research.Paper) {
	authorsJSON, err := json.Marshal(p.Authors)
	if err != nil {
		authorsJSON = json.RawMessage(`[]`)
	}
	payloadJSON, err := json.Marshal(p)
	if err != nil {
		payloadJSON = json.RawMessage(`{}`)
	}
	logNonFatalErr("research.upsert_paper_cache", q.ResearchUpsertPaper(ctx, dbgen.ResearchUpsertPaperParams{
		PaperID:       p.PaperID,
		Source:        p.Source,
		Doi:           p.DOI,
		Title:         p.Title,
		Authors:       authorsJSON,
		PublishedYear: int32(p.Year),
		Venue:         p.Venue,
		Citations:     int32(p.Citations),
		Url:           p.URL,
		Abstract:      p.Abstract,
		Payload:       payloadJSON,
		Tainted:       p.IFC.Tainted,
		ExpiresAt:     time.Now().UTC().Add(researchPaperCacheTTL),
	}))
}

func mapCachedPaperRow(
	paperID, source, doi, title string,
	authorsRaw json.RawMessage,
	year int32,
	venue string,
	citations int32,
	paperURL, abstract string,
	payloadRaw json.RawMessage,
	tainted bool,
) research.Paper {
	var p research.Paper
	if len(payloadRaw) > 0 && json.Unmarshal(payloadRaw, &p) == nil && p.PaperID != "" {
		p.IFC.Integrity = research.IFCIntegrityUntrusted
		p.IFC.Confidentiality = research.IFCConfidentialityPublic
		p.IFC.TrustLevel = research.TrustLevelUntrustedExternal
		p.IFC.Sanitized = true
		if tainted {
			p.IFC.Tainted = true
		}
		return p
	}
	var authors []string
	_ = json.Unmarshal(authorsRaw, &authors)
	if authors == nil {
		authors = []string{}
	}
	ifc := research.DefaultIFCLabels()
	ifc.Tainted = tainted
	return research.Paper{
		PaperID:   paperID,
		Source:    source,
		DOI:       doi,
		Title:     title,
		Authors:   authors,
		Year:      int(year),
		Venue:     venue,
		Citations: int(citations),
		URL:       paperURL,
		Abstract:  abstract,
		IFC:       ifc,
	}
}

func (a *App) maybeRecordResearchTaint(ctx context.Context, runID int64, taskID, source string) {
	if a == nil || a.db == nil || runID <= 0 || !uuidPattern.MatchString(strings.TrimSpace(taskID)) {
		return
	}
	q := dbgen.New(a.db)
	marked, err := q.TaintMarkRun(ctx, dbgen.TaintMarkRunParams{
		ID:          runID,
		TaskID:      strings.TrimSpace(taskID),
		TaintSource: source,
	})
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			logNonFatalErr("research.taint_mark_run", err)
		}
		return
	}
	if marked.ParentRunID != nil && *marked.ParentRunID > 0 {
		logNonFatalErr("research.taint_propagate_ancestors", q.TaintPropagateToAncestors(ctx, dbgen.TaintPropagateToAncestorsParams{
			TaintSource: fmt.Sprintf("child_run:%d:%s", marked.ID, source),
			ParentRunID: *marked.ParentRunID,
		}))
	}
}

// verifyActionCardCitations enforces the Citation Grounding Gate for Chief Coordinator Action Cards:
// every scientific citation (arxiv:ID, doi:DOI, openalex:W..., paper:ID) must exist in PG17 research_paper_cache.
func (e *deskChiefEngine) verifyActionCardCitations(ctx context.Context, q *dbgen.Queries, card coordinator.ActionCardDraft) error {
	texts := make([]string, 0, 3+len(card.Rationale))
	texts = append(texts, card.Title, card.Summary, card.Foil)
	texts = append(texts, card.Rationale...)
	return research.CheckCitations(ctx, texts, func(c context.Context, ref research.CitationRef) (bool, error) {
		return q.ResearchPaperExistsForCitation(c, dbgen.ResearchPaperExistsForCitationParams{
			PaperID: ref.CanonicalID,
			Doi:     ref.DOI,
		})
	})
}

func parseResearchBoolQuery(raw string) bool {
	s := strings.ToLower(strings.TrimSpace(raw))
	return s == "1" || s == "true" || s == "yes"
}

func writeResearchJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-VRN-IFC-Integrity", research.IFCIntegrityUntrusted)
	w.Header().Set("X-VRN-IFC-Confidentiality", research.IFCConfidentialityPublic)
	w.Header().Set("X-VRN-Trust-Level", research.TrustLevelUntrustedExternal)
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
