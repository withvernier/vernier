package deskkit

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5"
)

const (
	MaxAPIBodyBytes         = 128 << 10
	InternalAPIErrorMessage = "Не удалось обработать запись. Проверьте данные и обновите страницу."
)

type Problem string

func (p Problem) Error() string { return string(p) }

const Stale = Problem("Карточка изменилась. Обновите страницу и проверьте новую версию.")

const MissingConfirmation = Problem("Подтвердите, что ознакомились с последствиями изменения")

// ErrTaintBlocked signals that a side-effect operation was rejected by IFC Taint Policy
// until an explicit human Endorsed confirmation is recorded for the active work_run.
var ErrTaintBlocked = errors.New("IFC taint: требуется явное подтверждение Endorsed")

func MapAPIError(err error) error {
	if err == nil {
		return nil
	}
	var statusErr huma.StatusError
	if errors.As(err, &statusErr) {
		return statusErr
	}
	var p Problem
	switch {
	case errors.Is(err, Stale) || errors.Is(err, pgx.ErrNoRows):
		return huma.Error409Conflict(Stale.Error())
	case errors.Is(err, MissingConfirmation):
		return huma.Error422UnprocessableEntity(MissingConfirmation.Error())
	case errors.Is(err, ErrTaintBlocked):
		return huma.Error403Forbidden(err.Error())
	case errors.As(err, &p):
		return huma.Error400BadRequest(p.Error())
	default:
		log.Printf("ошибка операции: %T", err)
		return huma.Error500InternalServerError(InternalAPIErrorMessage)
	}
}

func WriteSecurityError(w http.ResponseWriter, r *http.Request, status int, detail string) {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{"title": http.StatusText(status), "status": status, "detail": detail})
		return
	}
	http.Error(w, detail, status)
}
