package errx

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// Kind classifies domain errors into stable, transport-independent categories
// that map deterministically to HTTP status codes at external boundaries.
type Kind int

const (
	KindInternal Kind = iota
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

// String returns the canonical lowercase machine name of k.
func (k Kind) String() string {
	switch k {
	case KindBadRequest:
		return "bad_request"
	case KindUnauthorized:
		return "unauthorized"
	case KindForbidden:
		return "forbidden"
	case KindNotFound:
		return "not_found"
	case KindConflict:
		return "conflict"
	case KindPreconditionFailed:
		return "precondition_failed"
	case KindUnprocessableEntity:
		return "unprocessable_entity"
	case KindNotImplemented:
		return "not_implemented"
	case KindBadGateway:
		return "bad_gateway"
	case KindServiceUnavailable:
		return "service_unavailable"
	default:
		return "internal"
	}
}

// HTTPStatus returns the canonical HTTP status code for k.
func (k Kind) HTTPStatus() int {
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

// Error is a structured domain error carrying a category (Kind), a stable
// machine-readable Code, a boundary-safe Public message, optional named
// localization Params, and an internal Cause.
type Error struct {
	Kind   Kind
	Code   string
	Public string
	Params map[string]string
	Cause  error
}

// HTTPStatus returns the HTTP status code for e, or http.StatusOK if e is nil.
func (e *Error) HTTPStatus() int {
	if e == nil {
		return http.StatusOK
	}
	return e.Kind.HTTPStatus()
}

// Error returns a diagnostic string suitable for logs and internal error chains.
// External boundaries must use PublicMessage rather than Error to avoid leaking
// internal causes.
func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	code := strings.TrimSpace(e.Code)
	pub := strings.TrimSpace(e.Public)
	switch {
	case code != "" && pub != "" && e.Cause != nil:
		return fmt.Sprintf("%s: %s: %v", code, pub, e.Cause)
	case code != "" && pub != "":
		return fmt.Sprintf("%s: %s", code, pub)
	case code != "" && e.Cause != nil:
		return fmt.Sprintf("%s: %v", code, e.Cause)
	case pub != "" && e.Cause != nil:
		return fmt.Sprintf("%s: %v", pub, e.Cause)
	case pub != "":
		return pub
	case e.Cause != nil:
		return e.Cause.Error()
	case code != "":
		return code
	default:
		return http.StatusText(e.HTTPStatus())
	}
}

// Unwrap returns the underlying internal cause for errors.Is and errors.As.
func (e *Error) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// Is reports whether target matches e. Two *Error values match if they are the
// same pointer or if both have non-empty, equal trimmed Code values.
func (e *Error) Is(target error) bool {
	if e == nil || target == nil {
		return false
	}
	t, ok := target.(*Error)
	if !ok || t == nil {
		return false
	}
	if e == t {
		return true
	}
	eCode := strings.TrimSpace(e.Code)
	tCode := strings.TrimSpace(t.Code)
	return eCode != "" && tCode != "" && eCode == tCode
}

// New constructs a structured *Error without an underlying cause.
func New(kind Kind, code, public string) *Error {
	return &Error{
		Kind:   kind,
		Code:   strings.TrimSpace(code),
		Public: strings.TrimSpace(public),
	}
}

// Wrap constructs a structured *Error wrapping cause.
func Wrap(kind Kind, code, public string, cause error) *Error {
	return &Error{
		Kind:   kind,
		Code:   strings.TrimSpace(code),
		Public: strings.TrimSpace(public),
		Cause:  cause,
	}
}

// WithParams returns a copy of e with params merged into Params without
// mutating e or the caller's map. Keys are trimmed and empty keys are ignored.
// Returns nil if e is nil.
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

// WrapSentinel clones sentinel with cause attached without mutating sentinel.
// If sentinel is nil, it returns nil when cause is nil or a KindInternal wrapper
// around cause otherwise.
func WrapSentinel(sentinel *Error, cause error) *Error {
	if sentinel == nil {
		if cause == nil {
			return nil
		}
		return &Error{Kind: KindInternal, Cause: cause}
	}
	return &Error{
		Kind:   sentinel.Kind,
		Code:   strings.TrimSpace(sentinel.Code),
		Public: strings.TrimSpace(sentinel.Public),
		Params: cloneParams(sentinel.Params),
		Cause:  cause,
	}
}

func joinCauses(causes []error) error {
	var nonNil []error
	for _, err := range causes {
		if err != nil {
			nonNil = append(nonNil, err)
		}
	}
	switch len(nonNil) {
	case 0:
		return nil
	case 1:
		return nonNil[0]
	default:
		return errors.Join(nonNil...)
	}
}

// BadRequest constructs a KindBadRequest error with optional underlying cause(s).
func BadRequest(code, public string, cause ...error) *Error {
	return Wrap(KindBadRequest, code, public, joinCauses(cause))
}

// Unauthorized constructs a KindUnauthorized error with optional underlying cause(s).
func Unauthorized(code, public string, cause ...error) *Error {
	return Wrap(KindUnauthorized, code, public, joinCauses(cause))
}

// Forbidden constructs a KindForbidden error with optional underlying cause(s).
func Forbidden(code, public string, cause ...error) *Error {
	return Wrap(KindForbidden, code, public, joinCauses(cause))
}

// NotFound constructs a KindNotFound error with optional underlying cause(s).
func NotFound(code, public string, cause ...error) *Error {
	return Wrap(KindNotFound, code, public, joinCauses(cause))
}

// Conflict constructs a KindConflict error with optional underlying cause(s).
func Conflict(code, public string, cause ...error) *Error {
	return Wrap(KindConflict, code, public, joinCauses(cause))
}

// PreconditionFailed constructs a KindPreconditionFailed error with optional underlying cause(s).
func PreconditionFailed(code, public string, cause ...error) *Error {
	return Wrap(KindPreconditionFailed, code, public, joinCauses(cause))
}

// UnprocessableEntity constructs a KindUnprocessableEntity error with optional underlying cause(s).
func UnprocessableEntity(code, public string, cause ...error) *Error {
	return Wrap(KindUnprocessableEntity, code, public, joinCauses(cause))
}

// Internal constructs a KindInternal error with optional underlying cause(s).
func Internal(code, public string, cause ...error) *Error {
	return Wrap(KindInternal, code, public, joinCauses(cause))
}

// NotImplemented constructs a KindNotImplemented error with optional underlying cause(s).
func NotImplemented(code, public string, cause ...error) *Error {
	return Wrap(KindNotImplemented, code, public, joinCauses(cause))
}

// BadGateway constructs a KindBadGateway error with optional underlying cause(s).
func BadGateway(code, public string, cause ...error) *Error {
	return Wrap(KindBadGateway, code, public, joinCauses(cause))
}

// Unavailable constructs a KindServiceUnavailable error with optional underlying cause(s).
func Unavailable(code, public string, cause ...error) *Error {
	return Wrap(KindServiceUnavailable, code, public, joinCauses(cause))
}

// PublicMessage extracts the boundary-safe public message from err.
// It fails closed (returns "", false) for nil errors, unclassified errors, and
// KindInternal errors without an explicit Public message so internal causes
// cannot leak across external boundaries.
func PublicMessage(err error) (string, bool) {
	if err == nil {
		return "", false
	}
	var e *Error
	for errors.As(err, &e) {
		if e == nil {
			return "", false
		}
		if msg := strings.TrimSpace(e.Public); msg != "" {
			return msg, true
		}
		if e.Kind == KindInternal {
			return "", false
		}
		if e.Cause == nil {
			return "", false
		}
		err = e.Cause
	}
	return "", false
}

// CodeOf extracts the first non-empty machine code from the *Error chain in err.
func CodeOf(err error) string {
	if err == nil {
		return ""
	}
	var e *Error
	for errors.As(err, &e) {
		if e == nil {
			return ""
		}
		if code := strings.TrimSpace(e.Code); code != "" {
			return code
		}
		if e.Cause == nil {
			return ""
		}
		err = e.Cause
	}
	return ""
}

// ParamsOf extracts a defensive copy of the first non-empty Params map from the
// *Error chain in err. It fails closed (returns nil) on KindInternal errors
// without explicit Params so inner parameters cannot leak across an internal
// error boundary.
func ParamsOf(err error) map[string]string {
	if err == nil {
		return nil
	}
	var e *Error
	for errors.As(err, &e) {
		if e == nil {
			return nil
		}
		if params := cloneParams(e.Params); len(params) > 0 {
			return params
		}
		if e.Kind == KindInternal {
			return nil
		}
		if e.Cause == nil {
			return nil
		}
		err = e.Cause
	}
	return nil
}

// KindOf returns the Kind of the outermost *Error in err.
func KindOf(err error) (Kind, bool) {
	if err == nil {
		return KindInternal, false
	}
	var e *Error
	if !errors.As(err, &e) || e == nil {
		return KindInternal, false
	}
	return e.Kind, true
}

// HTTPStatusOf returns the HTTP status code of the outermost *Error in err,
// http.StatusOK for nil, or http.StatusInternalServerError for unclassified errors.
func HTTPStatusOf(err error) int {
	if err == nil {
		return http.StatusOK
	}
	var e *Error
	if errors.As(err, &e) && e != nil {
		return e.HTTPStatus()
	}
	return http.StatusInternalServerError
}
