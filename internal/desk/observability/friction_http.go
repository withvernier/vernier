package observability

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
)

// FrictionHandler serves authenticated endpoints. Desk owns route ACLs,
// lineage and task taint decisions, and the lifetime of the event broker.
type FrictionHandler struct {
	Metrics    *Metrics
	CheckTaint func(context.Context, *dbgen.Queries, int64, string) error
	Publish    func(deskkit.StreamEvent)
}

func (a *FrictionHandler) Submit(w http.ResponseWriter, r *http.Request) {
	if a == nil || a.Metrics == nil || a.Metrics.DB == nil {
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
	var req FrictionSubmitRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		deskkit.WriteSecurityError(w, r, http.StatusBadRequest, "Некорректный JSON-запрос.")
		return
	}
	resp, err := a.submitFrictionReport(r.Context(), req)
	if err != nil {
		writeFrictionError(w, r, err)
		return
	}
	writeFrictionJSON(w, http.StatusOK, resp)
}

func (a *FrictionHandler) List(w http.ResponseWriter, r *http.Request) {
	if a == nil || a.Metrics == nil || a.Metrics.DB == nil {
		deskkit.WriteSecurityError(w, r, http.StatusServiceUnavailable, "База данных недоступна.")
		return
	}
	isOp := deskkit.PrincipalFromContext(r.Context()).IsOperator()
	qv := r.URL.Query()
	statusFilter := strings.ToLower(strings.TrimSpace(qv.Get("status")))
	if statusFilter != "" && !validFrictionStatuses[statusFilter] {
		deskkit.WriteSecurityError(w, r, http.StatusBadRequest, "Некорректный фильтр status (разрешены: open, triaged, resolved, wontfix).")
		return
	}
	catFilter := strings.ToLower(strings.TrimSpace(qv.Get("category")))
	if catFilter != "" && !validFrictionCategories[catFilter] {
		deskkit.WriteSecurityError(w, r, http.StatusBadRequest, "Некорректный фильтр category.")
		return
	}
	sevFilter := strings.ToLower(strings.TrimSpace(qv.Get("severity")))
	if sevFilter != "" && !validFrictionSeverities[sevFilter] {
		deskkit.WriteSecurityError(w, r, http.StatusBadRequest, "Некорректный фильтр severity (разрешены: low, med, high).")
		return
	}
	corrFilter := strings.ToLower(strings.TrimSpace(qv.Get("corroboration_status")))
	if corrFilter != "" {
		if !isOp {
			deskkit.WriteSecurityError(w, r, http.StatusForbidden, "Фильтрация по corroboration_status доступна только оператору.")
			return
		}
		if !validCorroborationStatuses[corrFilter] {
			deskkit.WriteSecurityError(w, r, http.StatusBadRequest, "Некорректный фильтр corroboration_status.")
			return
		}
	}
	limit := defaultFrictionListLimit
	if rawLimit := strings.TrimSpace(qv.Get("limit")); rawLimit != "" {
		parsed, err := strconv.Atoi(rawLimit)
		if err != nil || parsed <= 0 || parsed > maxFrictionListLimit {
			deskkit.WriteSecurityError(w, r, http.StatusBadRequest, "Параметр limit должен быть в диапазоне 1..200.")
			return
		}
		limit = parsed
	}
	rows, err := dbgen.New(a.Metrics.DB).FrictionListReports(r.Context(), dbgen.FrictionListReportsParams{
		StatusFilter:        statusFilter,
		CategoryFilter:      catFilter,
		SeverityFilter:      sevFilter,
		TaskKeyFilter:       strings.TrimSpace(qv.Get("task")),
		CorroborationFilter: corrFilter,
		SkillShaFilter:      strings.TrimSpace(qv.Get("skill_sha")),
		RowLimit:            int32(limit),
	})
	if err != nil {
		deskkit.WriteSecurityError(w, r, http.StatusInternalServerError, deskkit.InternalAPIErrorMessage)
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
	if errors.Is(err, deskkit.ErrTaintBlocked) {
		deskkit.WriteSecurityError(w, r, http.StatusForbidden, err.Error())
		return
	}
	var p deskkit.Problem
	if errors.As(err, &p) {
		deskkit.WriteSecurityError(w, r, http.StatusBadRequest, p.Error())
		return
	}
	deskkit.WriteSecurityError(w, r, http.StatusInternalServerError, deskkit.InternalAPIErrorMessage)
}

func writeFrictionJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
