package deskkit

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const (
	pgCodeQueryCanceled           = "57014"
	DBTimeoutAPIErrorMessage      = "База данных временно перегружена (таймаут запроса). Повторите попытку."
	GatewayTimeoutAPIErrorMessage = "Превышено время ожидания операции. Повторите попытку."
)

// ToHumaError converts domain errors into Huma status errors at the HTTP boundary.
func ToHumaError(err error) error {
	if err == nil {
		return nil
	}
	var statusErr huma.StatusError
	if errors.As(err, &statusErr) {
		return statusErr
	}
	var appErr *Error
	if errors.As(err, &appErr) {
		status := appErr.HTTPStatus()
		if status >= http.StatusInternalServerError {
			if appErr.Err != nil {
				slog.Error(fmt.Sprintf("ошибка операции (%d): %s: %v", status, appErr.Detail, appErr.Err))
			} else {
				slog.Error(fmt.Sprintf("ошибка операции (%d): %s", status, appErr.Error()))
			}
		}
		detail := appErr.Detail
		if detail == "" {
			if status == http.StatusInternalServerError {
				detail = InternalAPIErrorMessage
			} else {
				detail = appErr.Error()
			}
		}
		return huma.NewError(status, detail)
	}
	var p Problem
	var pgErr *pgconn.PgError
	switch {
	case errors.Is(err, Stale) || errors.Is(err, pgx.ErrNoRows):
		return huma.Error409Conflict(Stale.Error())
	case errors.Is(err, MissingConfirmation):
		return huma.Error422UnprocessableEntity(MissingConfirmation.Error())
	case errors.Is(err, ErrTaintBlocked):
		return huma.Error403Forbidden(err.Error())
	case errors.As(err, &p):
		return huma.Error400BadRequest(p.Error())
	case errors.As(err, &pgErr) && pgErr.Code == pgCodeQueryCanceled:
		slog.Error(fmt.Sprintf("ошибка операции (%d): %T: %v", http.StatusServiceUnavailable, err, err))
		return huma.Error503ServiceUnavailable(DBTimeoutAPIErrorMessage)
	case errors.Is(err, context.DeadlineExceeded):
		slog.Error(fmt.Sprintf("ошибка операции (%d): %T: %v", http.StatusGatewayTimeout, err, err))
		return huma.Error504GatewayTimeout(GatewayTimeoutAPIErrorMessage)
	default:
		slog.Error(fmt.Sprintf("ошибка операции: %T: %v", err, err))
		return huma.Error500InternalServerError(InternalAPIErrorMessage)
	}
}

// MapAPIError converts a domain or infrastructure error into a Huma HTTP error.
func MapAPIError(err error) error {
	return ToHumaError(err)
}
