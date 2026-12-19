package artifacts

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
)

func IsContentPath(p string) bool {
	rest, ok := strings.CutPrefix(p, "/api/review-artifacts/")
	if !ok {
		return false
	}
	idStr, ok := strings.CutSuffix(rest, "/content")
	if !ok || idStr == "" {
		return false
	}
	for i := 0; i < len(idStr); i++ {
		if idStr[i] < '0' || idStr[i] > '9' {
			return false
		}
	}
	return true
}

func (s *Service) Create(w http.ResponseWriter, r *http.Request) {
	if s == nil || s.DB == nil {
		deskkit.WriteSecurityError(w, r, http.StatusServiceUnavailable, "База данных недоступна.")
		return
	}
	var req createRequest
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(&req); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			deskkit.WriteSecurityError(w, r, http.StatusRequestEntityTooLarge, "Размер запроса превышает допустимый лимит 4 МиБ.")
			return
		}
		deskkit.WriteSecurityError(w, r, http.StatusBadRequest, "Некорректный JSON-запрос.")
		return
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		deskkit.WriteSecurityError(w, r, http.StatusBadRequest, "Некорректный JSON-запрос.")
		return
	}
	in, err := validatePayload(req)
	if err != nil {
		deskkit.WriteSecurityError(w, r, http.StatusBadRequest, err.Error())
		return
	}
	dto, status, errMsg := s.Persist(r.Context(), in)
	if errMsg != "" {
		deskkit.WriteSecurityError(w, r, status, errMsg)
		return
	}
	WriteJSON(w, http.StatusOK, dto)
}

func (s *Service) List(w http.ResponseWriter, r *http.Request) {
	if s == nil || s.DB == nil {
		deskkit.WriteSecurityError(w, r, http.StatusServiceUnavailable, "База данных недоступна.")
		return
	}
	reqID, hasReq, err := parsePositiveQueryID(r, "request_id")
	if err != nil {
		deskkit.WriteSecurityError(w, r, http.StatusBadRequest, "Некорректный параметр request_id.")
		return
	}
	runID, hasRun, err := parsePositiveQueryID(r, "run_id")
	if err != nil {
		deskkit.WriteSecurityError(w, r, http.StatusBadRequest, "Некорректный параметр run_id.")
		return
	}
	if !hasReq && !hasRun {
		deskkit.WriteSecurityError(w, r, http.StatusBadRequest, "Укажите request_id или run_id.")
		return
	}
	q := dbgen.New(s.DB)
	items := make([]Record, 0)
	if hasReq {
		rows, qErr := q.ReviewArtifactListByRequest(r.Context(), reqID)
		if qErr != nil {
			deskkit.WriteSecurityError(w, r, http.StatusInternalServerError, deskkit.InternalAPIErrorMessage)
			return
		}
		for _, row := range rows {
			items = append(items, recordFromRow(dbgen.ReviewArtifactInsertRow(row)))
		}
	} else {
		rows, qErr := q.ReviewArtifactListByRun(r.Context(), &runID)
		if qErr != nil {
			deskkit.WriteSecurityError(w, r, http.StatusInternalServerError, deskkit.InternalAPIErrorMessage)
			return
		}
		for _, row := range rows {
			items = append(items, recordFromRow(dbgen.ReviewArtifactInsertRow(row)))
		}
	}
	WriteJSON(w, http.StatusOK, map[string]any{"artifacts": items})
}

func (s *Service) Content(w http.ResponseWriter, r *http.Request) {
	if s == nil || s.DB == nil {
		deskkit.WriteSecurityError(w, r, http.StatusServiceUnavailable, "База данных недоступна.")
		return
	}
	id, err := strconv.ParseInt(strings.TrimSpace(r.PathValue("id")), 10, 64)
	if err != nil || id <= 0 {
		deskkit.WriteSecurityError(w, r, http.StatusBadRequest, "Некорректный идентификатор артефакта.")
		return
	}
	row, err := dbgen.New(s.DB).ReviewArtifactGetContent(r.Context(), id)
	if errors.Is(err, pgx.ErrNoRows) {
		deskkit.WriteSecurityError(w, r, http.StatusNotFound, "Артефакт не найден.")
		return
	}
	if err != nil {
		deskkit.WriteSecurityError(w, r, http.StatusInternalServerError, deskkit.InternalAPIErrorMessage)
		return
	}
	mediaType := normalizeMIME(row.MediaType)
	if !allowedMIME(mediaType) {
		deskkit.WriteSecurityError(w, r, http.StatusForbidden, "Тип содержимого артефакта запрещён.")
		return
	}
	w.Header().Set("Content-Type", mediaType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'")
	w.Header().Set("Cache-Control", "private, max-age=300")
	w.Header().Set("Content-Length", strconv.Itoa(len(row.Data)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(row.Data)
}

func parsePositiveQueryID(r *http.Request, key string) (int64, bool, error) {
	raw := strings.TrimSpace(r.URL.Query().Get(key))
	if raw == "" {
		return 0, false, nil
	}
	val, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || val <= 0 {
		return 0, false, errors.New("invalid id")
	}
	return val, true, nil
}

func WriteJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
