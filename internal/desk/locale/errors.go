package locale

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"vernier/internal/desk/deskkit"
	"vernier/internal/errx"
	"vernier/internal/i18n"
)

const (
	pgCodeQueryCanceled           = "57014"
	enInternalAPIErrorMessage     = "Unable to process the request. Check your input and refresh the page."
	enDBTimeoutAPIErrorMessage    = "Database is temporarily overloaded (query timeout). Please retry."
	enGatewayTimeoutAPIErrorMsg   = "Operation timed out. Please retry."
	enMissingConfirmationErrorMsg = "Confirm that you have reviewed the consequences of this change."
)

type statusCoder interface {
	GetStatus() int
}

// LocalizeError renders a boundary-safe, localized user-facing message for err
// using the request locale stored in ctx (falling back to environment locale).
// Unknown and internal errors fail closed without leaking internal diagnostics.
func LocalizeError(ctx context.Context, err error) string {
	if isNilError(err) {
		return ""
	}
	return localizeErrorForLocale(FromContext(ctx), err)
}

// ToHumaErrorContext converts err into a Huma HTTP status error with a localized
// detail message resolved from ctx. It delegates Huma construction and 5xx logging
// to deskkit.ToHumaError to preserve Desk package import boundaries.
func ToHumaErrorContext(ctx context.Context, err error) error {
	if isNilError(err) {
		return nil
	}
	var existingStatus statusCoder
	if errors.As(err, &existingStatus) {
		return deskkit.ToHumaError(err)
	}

	detail := LocalizeError(ctx, err)

	var appErr *deskkit.Error
	if errors.As(err, &appErr) && appErr != nil {
		return deskkit.ToHumaError(deskkit.StatusError(appErr.HTTPStatus(), detail, appErr.Err))
	}

	var errxErr *errx.Error
	if errors.As(err, &errxErr) && errxErr != nil {
		return deskkit.ToHumaError(deskkit.StatusError(errxErr.HTTPStatus(), detail, errxErr.Cause))
	}

	var p deskkit.Problem
	var pgErr *pgconn.PgError
	switch {
	case errors.Is(err, deskkit.Stale) || errors.Is(err, pgx.ErrNoRows):
		return deskkit.ToHumaError(deskkit.StatusError(http.StatusConflict, detail))
	case errors.Is(err, deskkit.MissingConfirmation):
		return deskkit.ToHumaError(deskkit.StatusError(http.StatusUnprocessableEntity, detail))
	case errors.Is(err, deskkit.ErrTaintBlocked):
		return deskkit.ToHumaError(deskkit.StatusError(http.StatusForbidden, detail))
	case errors.As(err, &p):
		return deskkit.ToHumaError(deskkit.StatusError(http.StatusBadRequest, detail))
	case errors.As(err, &pgErr) && pgErr != nil && pgErr.Code == pgCodeQueryCanceled:
		return deskkit.ToHumaError(deskkit.StatusError(http.StatusServiceUnavailable, detail, err))
	case errors.Is(err, context.DeadlineExceeded):
		return deskkit.ToHumaError(deskkit.StatusError(http.StatusGatewayTimeout, detail, err))
	default:
		return deskkit.ToHumaError(deskkit.StatusError(http.StatusInternalServerError, detail, err))
	}
}

func localizeErrorForLocale(loc i18n.Locale, err error) string {
	loc = i18n.NormalizeLocale(loc)

	if code := extractErrorCode(err); code != "" {
		if msg, ok := lookupErrorCode(loc, code); ok {
			return msg
		}
	}

	switch {
	case errors.Is(err, deskkit.Stale) || errors.Is(err, pgx.ErrNoRows):
		return i18n.T(loc, "desk.error.stale_snapshot")
	case errors.Is(err, deskkit.ErrTaintBlocked):
		return i18n.T(loc, "desk.error.taint_blocked")
	case errors.Is(err, deskkit.MissingConfirmation):
		return lookupOrFallback(loc, "desk.error.missing_confirmation", deskkit.MissingConfirmation.Error(), enMissingConfirmationErrorMsg)
	}

	var appErr *deskkit.Error
	if errors.As(err, &appErr) && appErr != nil {
		return localizeDeskError(loc, appErr)
	}

	var errxErr *errx.Error
	if errors.As(err, &errxErr) && errxErr != nil {
		return localizeErrxError(loc, err, errxErr)
	}

	if pub, ok := deskkit.PublicMessage(err); ok {
		return pub
	}

	var pgErr *pgconn.PgError
	switch {
	case errors.As(err, &pgErr) && pgErr != nil && pgErr.Code == pgCodeQueryCanceled:
		return lookupOrFallback(loc, "desk.error.db_timeout", deskkit.DBTimeoutAPIErrorMessage, enDBTimeoutAPIErrorMessage)
	case errors.Is(err, context.DeadlineExceeded):
		return lookupOrFallback(loc, "desk.error.gateway_timeout", deskkit.GatewayTimeoutAPIErrorMessage, enGatewayTimeoutAPIErrorMsg)
	default:
		return internalFallback(loc)
	}
}

func localizeDeskError(loc i18n.Locale, appErr *deskkit.Error) string {
	status := appErr.HTTPStatus()
	if status == http.StatusInternalServerError {
		return internalFallback(loc)
	}
	if detail := strings.TrimSpace(appErr.Detail); detail != "" {
		return detail
	}
	return statusFallback(loc, status)
}

func localizeErrxError(loc i18n.Locale, orig error, errxErr *errx.Error) string {
	if pub, ok := deskkit.PublicMessage(orig); ok {
		return pub
	}
	return statusFallback(loc, errxErr.HTTPStatus())
}

func statusFallback(loc i18n.Locale, status int) string {
	switch status {
	case http.StatusBadRequest:
		return i18n.T(loc, "desk.error.bad_request")
	case http.StatusNotFound:
		return i18n.T(loc, "desk.error.not_found")
	default:
		if status >= http.StatusInternalServerError {
			return internalFallback(loc)
		}
		if text := http.StatusText(status); text != "" {
			return text
		}
		return internalFallback(loc)
	}
}

func internalFallback(loc i18n.Locale) string {
	return lookupOrFallback(loc, "desk.error.internal", deskkit.InternalAPIErrorMessage, enInternalAPIErrorMessage)
}

func lookupOrFallback(loc i18n.Locale, key, ruFallback, enFallback string) string {
	if msg, ok := lookupLocalizedKey(loc, key); ok {
		return msg
	}
	if loc == i18n.LocaleRU {
		return ruFallback
	}
	return enFallback
}

func extractErrorCode(err error) string {
	var appErr *deskkit.Error
	if errors.As(err, &appErr) && appErr != nil {
		if code := strings.TrimSpace(appErr.Code); code != "" {
			return code
		}
	}
	return errx.CodeOf(err)
}

func lookupErrorCode(loc i18n.Locale, code string) (string, bool) {
	code = strings.TrimSpace(code)
	if code == "" {
		return "", false
	}
	for _, key := range []string{code, "desk.error." + code, "error." + code} {
		if msg, ok := lookupLocalizedKey(loc, key); ok {
			return msg, true
		}
	}
	return "", false
}

func lookupLocalizedKey(loc i18n.Locale, key string) (string, bool) {
	if msg, ok := i18n.Lookup(loc, key); ok {
		return msg, true
	}
	if loc != i18n.DefaultLocale {
		if msg, ok := i18n.Lookup(i18n.DefaultLocale, key); ok {
			return msg, true
		}
	}
	return "", false
}

func isNilError(err error) bool {
	if err == nil {
		return true
	}
	v := reflect.ValueOf(err)
	return v.Kind() == reflect.Pointer && v.IsNil()
}
