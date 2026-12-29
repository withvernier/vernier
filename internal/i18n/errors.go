package i18n

import (
	"errors"
	"reflect"
	"strings"

	"vernier/internal/errx"
)

const (
	// KeyErrorInternal is the canonical fail-closed catalog key returned for
	// KindInternal errors and unclassified/driver errors.
	KeyErrorInternal = "desk.error.internal"

	maxErrorChainDepth = 64
)

type errorParamsProvider interface {
	ErrorParams() map[string]string
}

type paramsProvider interface {
	Params() map[string]string
}

// LocalizePublicError resolves a boundary-safe localized user message for err.
//
// It fails closed (returns "", false) for nil errors, unclassified/driver errors
// (no *errx.Error in chain), and KindInternal errors so internal causes, SQL
// diagnostics, filesystem paths, or internal parameters never leak across
// external boundaries.
//
// For non-internal *errx.Error values, LocalizePublicError looks up err.Code in
// the embedded i18n catalog (applying structured Params when present). If the
// code is absent from the catalog, it falls back to err.Public when non-empty.
func LocalizePublicError(loc Locale, err error) (string, bool) {
	if isNilError(err) {
		return "", false
	}
	var xe *errx.Error
	if !errors.As(err, &xe) || xe == nil {
		return "", false
	}
	if xe.Kind == errx.KindInternal {
		return "", false
	}

	cur := xe
	for depth := 0; cur != nil && depth < maxErrorChainDepth; depth++ {
		if cur.Kind == errx.KindInternal {
			return "", false
		}
		if code := strings.TrimSpace(cur.Code); code != "" && hasCatalogKey(code) {
			return formatLocalizedKey(loc, code, extractErrorParams(err, cur)), true
		}
		if pub := strings.TrimSpace(cur.Public); pub != "" {
			return pub, true
		}
		if cur.Cause == nil {
			return "", false
		}
		var next *errx.Error
		if !errors.As(cur.Cause, &next) || next == nil || next == cur {
			return "", false
		}
		cur = next
	}
	return "", false
}

// LocalizeError always produces a boundary-safe localized string for err,
// returning "" only for nil errors.
//
// When LocalizePublicError succeeds, its message is returned directly.
// Otherwise, LocalizeError fails closed: KindInternal and unclassified/driver
// errors map to KeyErrorInternal ("desk.error.internal"), while non-internal
// *errx.Error values without a catalog key or Public text map to a localized
// category fallback for their errx.Kind.
func LocalizeError(loc Locale, err error) string {
	if isNilError(err) {
		return ""
	}
	if msg, ok := LocalizePublicError(loc, err); ok {
		return msg
	}
	kind, ok := errx.KindOf(err)
	if !ok || kind == errx.KindInternal {
		return T(loc, KeyErrorInternal)
	}
	return T(loc, fallbackKeyForKind(kind))
}

func formatLocalizedKey(loc Locale, key string, params map[string]string) string {
	if len(params) == 0 {
		return T(loc, key)
	}
	return T(loc, key, params)
}

func hasCatalogKey(key string) bool {
	if key == "" {
		return false
	}
	val, ok := catalogs[DefaultLocale][key]
	return ok && val != ""
}

func fallbackKeyForKind(kind errx.Kind) string {
	switch kind {
	case errx.KindBadRequest:
		return "desk.error.bad_request"
	case errx.KindUnauthorized:
		return "desk.error.unauthorized"
	case errx.KindForbidden:
		return "desk.error.forbidden"
	case errx.KindNotFound:
		return "desk.error.not_found"
	case errx.KindConflict:
		return "desk.error.conflict"
	case errx.KindPreconditionFailed:
		return "desk.error.precondition_failed"
	case errx.KindUnprocessableEntity:
		return "desk.error.unprocessable_entity"
	case errx.KindNotImplemented:
		return "desk.error.not_implemented"
	case errx.KindBadGateway:
		return "desk.error.bad_gateway"
	case errx.KindServiceUnavailable:
		return "desk.error.service_unavailable"
	default:
		return KeyErrorInternal
	}
}

func isNilError(err error) bool {
	if err == nil {
		return true
	}
	v := reflect.ValueOf(err)
	return v.Kind() == reflect.Pointer && v.IsNil()
}

// extractErrorParams reads structured placeholder parameters from matched or
// from the surrounding error chain without crossing a KindInternal boundary.
// Supporting both exported Params map[string]string fields and provider methods
// keeps internal/i18n decoupled from internal/errx struct evolution.
func extractErrorParams(root error, matched *errx.Error) map[string]string {
	if params := directErrorParams(matched); len(params) > 0 {
		return params
	}
	return findParamsInChain(root, 0)
}

func findParamsInChain(err error, depth int) map[string]string {
	if isNilError(err) || depth >= maxErrorChainDepth {
		return nil
	}
	if xe, ok := err.(*errx.Error); ok && xe != nil && xe.Kind == errx.KindInternal {
		return nil
	}
	if params := directErrorParams(err); len(params) > 0 {
		return params
	}
	if u, ok := err.(interface{ Unwrap() error }); ok {
		return findParamsInChain(u.Unwrap(), depth+1)
	}
	if u, ok := err.(interface{ Unwrap() []error }); ok {
		for _, child := range u.Unwrap() {
			if params := findParamsInChain(child, depth+1); len(params) > 0 {
				return params
			}
		}
	}
	return nil
}

func directErrorParams(err error) map[string]string {
	if isNilError(err) {
		return nil
	}
	if p, ok := err.(errorParamsProvider); ok {
		if m := p.ErrorParams(); len(m) > 0 {
			return m
		}
	}
	if p, ok := err.(paramsProvider); ok {
		if m := p.Params(); len(m) > 0 {
			return m
		}
	}
	return readStructParamsField(err)
}

func readStructParamsField(err error) map[string]string {
	v := reflect.ValueOf(err)
	if v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return nil
		}
		v = v.Elem()
	}
	if v.Kind() != reflect.Struct {
		return nil
	}
	field := v.FieldByName("Params")
	if !field.IsValid() || !field.CanInterface() {
		return nil
	}
	params, ok := field.Interface().(map[string]string)
	if !ok || len(params) == 0 {
		return nil
	}
	return params
}
