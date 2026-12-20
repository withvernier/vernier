package deskkit

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
)

const (
	MaxAPIBodyBytes         = 128 << 10
	InternalAPIErrorMessage = "Не удалось обработать запись. Проверьте данные и обновите страницу."
)

// ErrorKind classifies domain errors into HTTP-mappable categories without coupling domain packages to HTTP frameworks.
type ErrorKind int

const (
	KindInternal ErrorKind = iota
	KindBadRequest
	KindUnauthorized
	KindForbidden
	KindNotFound
	KindConflict
	KindPreconditionFailed
	KindUnprocessableEntity
	KindNotImplemented
	KindBadGateway
	KindServiceUnavailable
)

// HTTPStatus returns the canonical HTTP status code for k.
func (k ErrorKind) HTTPStatus() int {
	switch k {
	case KindBadRequest:
		return http.StatusBadRequest
	case KindUnauthorized:
		return http.StatusUnauthorized
	case KindForbidden:
		return http.StatusForbidden
	case KindNotFound:
		return http.StatusNotFound
	case KindConflict:
		return http.StatusConflict
	case KindPreconditionFailed:
		return http.StatusPreconditionFailed
	case KindUnprocessableEntity:
		return http.StatusUnprocessableEntity
	case KindNotImplemented:
		return http.StatusNotImplemented
	case KindBadGateway:
		return http.StatusBadGateway
	case KindServiceUnavailable:
		return http.StatusServiceUnavailable
	default:
		return http.StatusInternalServerError
	}
}

// Error is a structured domain error mapped to HTTP status codes at the API boundary.
type Error struct {
	Kind   ErrorKind
	Status int
	Detail string
	Err    error
}

// HTTPStatus returns the HTTP status code represented by this error.
func (e *Error) HTTPStatus() int {
	if e == nil {
		return http.StatusOK
	}
	if e.Status > 0 {
		return e.Status
	}
	return e.Kind.HTTPStatus()
}

func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	if e.Detail != "" {
		return e.Detail
	}
	if e.Err != nil {
		return e.Err.Error()
	}
	return http.StatusText(e.HTTPStatus())
}

func (e *Error) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

func newKindError(kind ErrorKind, detail string, errs []error) *Error {
	var cause error
	switch len(errs) {
	case 1:
		cause = errs[0]
	default:
		if len(errs) > 1 {
			cause = errors.Join(errs...)
		}
	}
	return &Error{Kind: kind, Detail: detail, Err: cause}
}

func BadRequest(detail string, errs ...error) *Error {
	return newKindError(KindBadRequest, detail, errs)
}

func Unauthorized(detail string, errs ...error) *Error {
	return newKindError(KindUnauthorized, detail, errs)
}

func Forbidden(detail string, errs ...error) *Error {
	return newKindError(KindForbidden, detail, errs)
}

func NotFound(detail string, errs ...error) *Error {
	return newKindError(KindNotFound, detail, errs)
}

func Conflict(detail string, errs ...error) *Error {
	return newKindError(KindConflict, detail, errs)
}

func PreconditionFailed(detail string, errs ...error) *Error {
	return newKindError(KindPreconditionFailed, detail, errs)
}

func UnprocessableEntity(detail string, errs ...error) *Error {
	return newKindError(KindUnprocessableEntity, detail, errs)
}

func Internal(detail string, errs ...error) *Error {
	return newKindError(KindInternal, detail, errs)
}

func NotImplemented(detail string, errs ...error) *Error {
	return newKindError(KindNotImplemented, detail, errs)
}

func BadGateway(detail string, errs ...error) *Error {
	return newKindError(KindBadGateway, detail, errs)
}

func ServiceUnavailable(detail string, errs ...error) *Error {
	return newKindError(KindServiceUnavailable, detail, errs)
}

// StatusError creates a structured error with an explicit HTTP status code.
func StatusError(status int, detail string, errs ...error) *Error {
	err := newKindError(KindInternal, detail, errs)
	err.Status = status
	return err
}

type Problem string

func (p Problem) Error() string { return string(p) }

const Stale = Problem("Карточка изменилась. Обновите страницу и проверьте новую версию.")

const MissingConfirmation = Problem("Подтвердите, что ознакомились с последствиями изменения")

// ErrTaintBlocked signals that a side-effect operation was rejected by IFC Taint Policy
// until an explicit human Endorsed confirmation is recorded for the active work_run.
var ErrTaintBlocked = errors.New("IFC taint: требуется явное подтверждение Endorsed")

// WriteJSON writes payload encoded as JSON with Content-Type "application/json; charset=utf-8".
func WriteJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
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
