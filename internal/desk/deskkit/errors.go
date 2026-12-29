package deskkit

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"vernier/internal/errx"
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
	Code   string
	Params map[string]string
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

// WithCode returns a shallow copy of e with Code set to the trimmed machine code.
// It returns nil if e is nil.
func (e *Error) WithCode(code string) *Error {
	if e == nil {
		return nil
	}
	cp := *e
	cp.Code = strings.TrimSpace(code)
	cp.Params = cloneParams(e.Params)
	return &cp
}

// WithParams returns a copy of e with params merged into Params without
// mutating e or the caller's map. Keys are trimmed and empty keys are ignored.
// It returns nil if e is nil.
func (e *Error) WithParams(params map[string]string) *Error {
	if e == nil {
		return nil
	}
	cp := *e
	cp.Params = mergeParams(e.Params, params)
	return &cp
}

func cloneParams(src map[string]string) map[string]string {
	return mergeParams(nil, src)
}

func mergeParams(base, extra map[string]string) map[string]string {
	if len(base) == 0 && len(extra) == 0 {
		return nil
	}
	var out map[string]string
	for _, src := range [2]map[string]string{base, extra} {
		for k, v := range src {
			key := strings.TrimSpace(k)
			if key == "" {
				continue
			}
			if out == nil {
				out = make(map[string]string, len(base)+len(extra))
			}
			out[key] = v
		}
	}
	return out
}

func (e *Error) isInternal() bool {
	if e == nil {
		return false
	}
	if e.Status > 0 {
		return e.Status == http.StatusInternalServerError
	}
	return e.Kind == KindInternal
}

func (e *Error) effectiveKind() ErrorKind {
	if e == nil {
		return KindInternal
	}
	if e.Status > 0 {
		return kindFromHTTPStatus(e.Status)
	}
	return e.Kind
}

// AsErrx converts e into a structured *errx.Error.
// For internal errors (KindInternal / HTTP 500), Public is omitted (fail-closed)
// so internal diagnostics cannot leak across external boundaries.
// Returns nil if e is nil.
func (e *Error) AsErrx() *errx.Error {
	if e == nil {
		return nil
	}
	public := ""
	if !e.isInternal() {
		public = strings.TrimSpace(e.Detail)
	}
	return &errx.Error{
		Kind:   toErrxKind(e.effectiveKind()),
		Code:   strings.TrimSpace(e.Code),
		Public: public,
		Params: cloneParams(e.Params),
		Cause:  e.Err,
	}
}

// As enables errors.As(err, &errxErr) interoperability with internal/errx
// without changing Unwrap() or breaking errors.Is(err, cause).
func (e *Error) As(target any) bool {
	if e == nil {
		return false
	}
	out, ok := target.(**errx.Error)
	if !ok || out == nil {
		return false
	}
	*out = e.AsErrx()
	return true
}

// Is reports whether target matches e by pointer identity or by equal non-empty
// trimmed Code across *deskkit.Error and *errx.Error values.
func (e *Error) Is(target error) bool {
	if e == nil || target == nil {
		return false
	}
	eCode := strings.TrimSpace(e.Code)
	switch t := target.(type) {
	case *Error:
		if t == nil {
			return false
		}
		if e == t {
			return true
		}
		tCode := strings.TrimSpace(t.Code)
		return eCode != "" && tCode != "" && eCode == tCode
	case *errx.Error:
		if t == nil {
			return false
		}
		tCode := strings.TrimSpace(t.Code)
		return eCode != "" && tCode != "" && eCode == tCode
	default:
		return false
	}
}

func toErrxKind(k ErrorKind) errx.Kind {
	switch k {
	case KindBadRequest:
		return errx.KindBadRequest
	case KindUnauthorized:
		return errx.KindUnauthorized
	case KindForbidden:
		return errx.KindForbidden
	case KindNotFound:
		return errx.KindNotFound
	case KindConflict:
		return errx.KindConflict
	case KindPreconditionFailed:
		return errx.KindPreconditionFailed
	case KindUnprocessableEntity:
		return errx.KindUnprocessableEntity
	case KindNotImplemented:
		return errx.KindNotImplemented
	case KindBadGateway:
		return errx.KindBadGateway
	case KindServiceUnavailable:
		return errx.KindServiceUnavailable
	default:
		return errx.KindInternal
	}
}

func fromErrxKind(k errx.Kind) ErrorKind {
	switch k {
	case errx.KindBadRequest:
		return KindBadRequest
	case errx.KindUnauthorized:
		return KindUnauthorized
	case errx.KindForbidden:
		return KindForbidden
	case errx.KindNotFound:
		return KindNotFound
	case errx.KindConflict:
		return KindConflict
	case errx.KindPreconditionFailed:
		return KindPreconditionFailed
	case errx.KindUnprocessableEntity:
		return KindUnprocessableEntity
	case errx.KindNotImplemented:
		return KindNotImplemented
	case errx.KindBadGateway:
		return KindBadGateway
	case errx.KindServiceUnavailable:
		return KindServiceUnavailable
	default:
		return KindInternal
	}
}

func kindFromHTTPStatus(status int) ErrorKind {
	switch status {
	case http.StatusBadRequest:
		return KindBadRequest
	case http.StatusUnauthorized:
		return KindUnauthorized
	case http.StatusForbidden:
		return KindForbidden
	case http.StatusNotFound:
		return KindNotFound
	case http.StatusConflict:
		return KindConflict
	case http.StatusPreconditionFailed:
		return KindPreconditionFailed
	case http.StatusUnprocessableEntity:
		return KindUnprocessableEntity
	case http.StatusNotImplemented:
		return KindNotImplemented
	case http.StatusBadGateway:
		return KindBadGateway
	case http.StatusServiceUnavailable:
		return KindServiceUnavailable
	default:
		return KindInternal
	}
}

func fromErrxError(xe *errx.Error) *Error {
	if xe == nil {
		return nil
	}
	return &Error{
		Kind:   fromErrxKind(xe.Kind),
		Code:   strings.TrimSpace(xe.Code),
		Detail: strings.TrimSpace(xe.Public),
		Params: cloneParams(xe.Params),
		Err:    xe.Cause,
	}
}

// FromErrx converts an *errx.Error (or an already-structured *deskkit.Error)
// in err's chain into a *deskkit.Error, mapping Kind, Code, Public->Detail,
// Params, and Cause->Err. Returns nil if err is nil or contains no structured error.
func FromErrx(err error) *Error {
	if err == nil {
		return nil
	}
	switch e := err.(type) {
	case *Error:
		return e
	case *errx.Error:
		return fromErrxError(e)
	}
	if u, ok := err.(interface{ Unwrap() error }); ok {
		return FromErrx(u.Unwrap())
	}
	if u, ok := err.(interface{ Unwrap() []error }); ok {
		for _, child := range u.Unwrap() {
			if converted := FromErrx(child); converted != nil {
				return converted
			}
		}
		return nil
	}
	var xe *errx.Error
	if errors.As(err, &xe) && xe != nil {
		return fromErrxError(xe)
	}
	return nil
}

// PublicMessage extracts a boundary-safe user-facing message from err.
// It inspects *deskkit.Error (failing closed for KindInternal / HTTP 500),
// deskkit.Problem, and *errx.Error in outermost-first order.
// Returns ("", false) for nil, unclassified errors, and internal errors.
func PublicMessage(err error) (string, bool) {
	if err == nil {
		return "", false
	}
	switch e := err.(type) {
	case *Error:
		if e == nil || e.isInternal() {
			return "", false
		}
		if msg := strings.TrimSpace(e.Detail); msg != "" {
			return msg, true
		}
		return PublicMessage(e.Err)
	case *errx.Error:
		if e == nil {
			return "", false
		}
		if msg := strings.TrimSpace(e.Public); msg != "" {
			return msg, true
		}
		if e.Kind == errx.KindInternal {
			return "", false
		}
		return PublicMessage(e.Cause)
	case Problem:
		if msg := strings.TrimSpace(string(e)); msg != "" {
			return msg, true
		}
		return "", false
	}
	if u, ok := err.(interface{ Unwrap() error }); ok {
		return PublicMessage(u.Unwrap())
	}
	if u, ok := err.(interface{ Unwrap() []error }); ok {
		for _, child := range u.Unwrap() {
			if msg, ok := PublicMessage(child); ok {
				return msg, true
			}
		}
		return "", false
	}
	return errx.PublicMessage(err)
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
	err := newKindError(kindFromHTTPStatus(status), detail, errs)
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
