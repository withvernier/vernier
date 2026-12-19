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

	"github.com/jackc/pgx/v5"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/knowledge"
	"vernier/internal/research"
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

func (a *App) researchService() knowledge.ResearchService {
	return knowledge.ResearchService{Queries: dbgen.New(a.db), Client: a.researchClient, Log: logNonFatalErr, InternalError: internalAPIErrorMessage}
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

	res, status, errMsg := a.researchService().Search(r.Context(), req, qHash)
	if status != http.StatusOK {
		writeSecurityError(w, r, status, errMsg)
		return
	}
	a.maybeRecordResearchTaint(r.Context(), req.RunID, req.TaskID, "research:search:"+qHash[:12])
	writeResearchJSON(w, http.StatusOK, res)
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

	res, status, errMsg := a.researchService().Fetch(r.Context(), rawID, canonicalID, doiLookup, offline, refresh)
	if status != http.StatusOK {
		writeSecurityError(w, r, status, errMsg)
		return
	}
	runID, _ := strconv.ParseInt(strings.TrimSpace(qv.Get("run_id")), 10, 64)
	a.maybeRecordResearchTaint(r.Context(), runID, strings.TrimSpace(qv.Get("task_id")), "research:paper:"+res.Paper.PaperID)
	writeResearchJSON(w, http.StatusOK, res)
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
