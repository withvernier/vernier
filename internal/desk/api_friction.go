package desk

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"vernier/internal/desk/dbgen"
)

func init() {
	opOnly := []PrincipalRole{RoleOperator}
	agentRoles := []PrincipalRole{RoleOperator, RoleAgent}
	RegisterFeatureMux("agent-friction", func(mux *http.ServeMux, a *App) {
		mux.HandleFunc("POST /api/agent/friction", a.handleAgentFrictionSubmit)
		mux.HandleFunc("GET /api/agent/friction", a.handleCoordinatorFrictionList)
		mux.HandleFunc("GET /api/coordinator/friction", a.handleCoordinatorFrictionList)
	})
	RegisterRouteACL(RouteACLRule{Method: http.MethodPost, Path: "/api/agent/friction", AllowedRoles: agentRoles})
	RegisterRouteACL(RouteACLRule{Method: http.MethodGet, Path: "/api/agent/friction", AllowedRoles: agentRoles})
	RegisterRouteACL(RouteACLRule{Method: http.MethodGet, Path: "/api/coordinator/friction", AllowedRoles: opOnly})
}

func (a *App) handleAgentFrictionSubmit(w http.ResponseWriter, r *http.Request) {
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
	var req FrictionSubmitRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		writeSecurityError(w, r, http.StatusBadRequest, "Некорректный JSON-запрос.")
		return
	}
	resp, err := a.submitFrictionReport(r.Context(), req)
	if err != nil {
		writeFrictionError(w, r, err)
		return
	}
	writeFrictionJSON(w, http.StatusOK, resp)
}

func (a *App) handleCoordinatorFrictionList(w http.ResponseWriter, r *http.Request) {
	if a == nil || a.db == nil {
		writeSecurityError(w, r, http.StatusServiceUnavailable, "База данных недоступна.")
		return
	}
	isOp := principalFromContext(r.Context()).IsOperator()
	qv := r.URL.Query()
	statusFilter := strings.ToLower(strings.TrimSpace(qv.Get("status")))
	if statusFilter != "" && !validFrictionStatuses[statusFilter] {
		writeSecurityError(w, r, http.StatusBadRequest, "Некорректный фильтр status (разрешены: open, triaged, resolved, wontfix).")
		return
	}
	catFilter := strings.ToLower(strings.TrimSpace(qv.Get("category")))
	if catFilter != "" && !validFrictionCategories[catFilter] {
		writeSecurityError(w, r, http.StatusBadRequest, "Некорректный фильтр category.")
		return
	}
	sevFilter := strings.ToLower(strings.TrimSpace(qv.Get("severity")))
	if sevFilter != "" && !validFrictionSeverities[sevFilter] {
		writeSecurityError(w, r, http.StatusBadRequest, "Некорректный фильтр severity (разрешены: low, med, high).")
		return
	}
	corrFilter := strings.ToLower(strings.TrimSpace(qv.Get("corroboration_status")))
	if corrFilter != "" {
		if !isOp {
			writeSecurityError(w, r, http.StatusForbidden, "Фильтрация по corroboration_status доступна только оператору.")
			return
		}
		if !validCorroborationStatuses[corrFilter] {
			writeSecurityError(w, r, http.StatusBadRequest, "Некорректный фильтр corroboration_status.")
			return
		}
	}
	limit := defaultFrictionListLimit
	if rawLimit := strings.TrimSpace(qv.Get("limit")); rawLimit != "" {
		parsed, err := strconv.Atoi(rawLimit)
		if err != nil || parsed <= 0 || parsed > maxFrictionListLimit {
			writeSecurityError(w, r, http.StatusBadRequest, "Параметр limit должен быть в диапазоне 1..200.")
			return
		}
		limit = parsed
	}
	rows, err := dbgen.New(a.db).FrictionListReports(r.Context(), dbgen.FrictionListReportsParams{
		StatusFilter:        statusFilter,
		CategoryFilter:      catFilter,
		SeverityFilter:      sevFilter,
		TaskKeyFilter:       strings.TrimSpace(qv.Get("task")),
		CorroborationFilter: corrFilter,
		SkillShaFilter:      strings.TrimSpace(qv.Get("skill_sha")),
		RowLimit:            int32(limit),
	})
	if err != nil {
		writeSecurityError(w, r, http.StatusInternalServerError, internalAPIErrorMessage)
		return
	}
	if isOp {
		items := make([]OperatorFrictionReportView, 0, len(rows))
		for _, row := range rows {
			items = append(items, mapOperatorFrictionView(row))
		}
		writeFrictionJSON(w, http.StatusOK, map[string]any{
			"reports": items,
			"count":   len(items),
		})
		return
	}
	items := make([]AgentFrictionReportView, 0, len(rows))
	for _, row := range rows {
		items = append(items, mapAgentFrictionView(row))
	}
	writeFrictionJSON(w, http.StatusOK, map[string]any{
		"reports": items,
		"count":   len(items),
	})
}

func writeFrictionError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, ErrTaintBlocked) {
		writeSecurityError(w, r, http.StatusForbidden, err.Error())
		return
	}
	var p problem
	if errors.As(err, &p) {
		writeSecurityError(w, r, http.StatusBadRequest, p.Error())
		return
	}
	writeSecurityError(w, r, http.StatusInternalServerError, internalAPIErrorMessage)
}

func writeFrictionJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
