package knowledge

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"vernier/internal/desk/deskkit"
	"vernier/internal/research"
)

type ResearchHandler struct {
	Service     ResearchService
	RecordTaint func(context.Context, int64, string, string)
}

func (a ResearchHandler) Search(w http.ResponseWriter, r *http.Request) {
	if a.Service.Queries == nil || a.RecordTaint == nil {
		deskkit.WriteSecurityError(w, r, http.StatusServiceUnavailable, "База данных недоступна.")
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, deskkit.MaxAPIBodyBytes+1))
	if err != nil {
		deskkit.WriteSecurityError(w, r, http.StatusBadRequest, "Не удалось прочитать тело запроса.")
		return
	}
	if int64(len(raw)) > deskkit.MaxAPIBodyBytes {
		deskkit.WriteSecurityError(w, r, http.StatusRequestEntityTooLarge, "Размер тела запроса превышает допустимый лимит.")
		return
	}
	var req research.SearchRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		deskkit.WriteSecurityError(w, r, http.StatusBadRequest, "Некорректный JSON-запрос.")
		return
	}
	req.Query = strings.TrimSpace(req.Query)
	if req.Query == "" {
		deskkit.WriteSecurityError(w, r, http.StatusBadRequest, "Поле query обязательно для поиска научных статей.")
		return
	}
	sources, err := research.NormalizeSources(req.Sources)
	if err != nil {
		deskkit.WriteSecurityError(w, r, http.StatusBadRequest, err.Error())
		return
	}
	req.Sources = sources
	req.Limit = research.NormalizeLimit(req.Limit)
	qHash := research.ComputeQueryHash(req.Query, req.Sources, req.Limit)

	res, status, errMsg := a.Service.Search(r.Context(), req, qHash)
	if status != http.StatusOK {
		deskkit.WriteSecurityError(w, r, status, errMsg)
		return
	}
	a.RecordTaint(r.Context(), req.RunID, req.TaskID, "research:search:"+qHash[:12])
	writeResearchJSON(w, http.StatusOK, res)
}

func (a ResearchHandler) FetchPaper(w http.ResponseWriter, r *http.Request) {
	if a.Service.Queries == nil || a.RecordTaint == nil {
		deskkit.WriteSecurityError(w, r, http.StatusServiceUnavailable, "База данных недоступна.")
		return
	}
	rawID := strings.TrimPrefix(strings.TrimSpace(r.PathValue("id")), "/")
	if decoded, err := url.PathUnescape(rawID); err == nil && strings.TrimSpace(decoded) != "" {
		rawID = strings.TrimSpace(decoded)
	}
	canonicalID, _, upstreamID, err := research.NormalizePaperID(rawID)
	if err != nil {
		deskkit.WriteSecurityError(w, r, http.StatusBadRequest, err.Error())
		return
	}
	doiLookup := ""
	if strings.HasPrefix(canonicalID, "doi:") {
		doiLookup = upstreamID
	}
	qv := r.URL.Query()
	offline := parseResearchBoolQuery(qv.Get("offline"))
	refresh := parseResearchBoolQuery(qv.Get("refresh"))

	res, status, errMsg := a.Service.Fetch(r.Context(), rawID, canonicalID, doiLookup, offline, refresh)
	if status != http.StatusOK {
		deskkit.WriteSecurityError(w, r, status, errMsg)
		return
	}
	runID, _ := strconv.ParseInt(strings.TrimSpace(qv.Get("run_id")), 10, 64)
	a.RecordTaint(r.Context(), runID, strings.TrimSpace(qv.Get("task_id")), "research:paper:"+res.Paper.PaperID)
	writeResearchJSON(w, http.StatusOK, res)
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
