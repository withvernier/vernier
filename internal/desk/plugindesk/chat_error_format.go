package plugindesk

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"reflect"
	"regexp"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"vernier/internal/desk/deskkit"
	"vernier/internal/errx"
	"vernier/internal/plugins"
)

const (
	chatErrFallbackMsg      = "⚠️ Не удалось выполнить запрос."
	chatErrDBInternalMsg    = "⚠️ Ошибка: внутренняя ошибка базы данных"
	chatErrServiceMsg       = "⚠️ Ошибка: внутренняя ошибка сервиса"
	chatErrNotFoundStaleMsg = "⚠️ Ошибка: запись не найдена или уже устарела"
	chatErrTimeoutMsg       = "⚠️ Ошибка: превышено время ожидания ответа"
	chatErrCanceledMsg      = "⚠️ Ошибка: операция отменена"
	chatErrStaleCardMsg     = "⚠️ Ошибка: карточка изменилась. Обновите сводку (/pending) и повторите."
	chatErrRedactedLogMsg   = "error redacted by secret filter"
)

var (
	chatErrUnixPathRe = regexp.MustCompile(`/(?:Users|home|var|tmp|etc|private|opt|srv|root|proc|sys|Volumes)/[^\s"'` + "`" + `,:;)\]}]+`)
	chatErrWinPathRe  = regexp.MustCompile(`[A-Za-z]:\\[^\s"'` + "`" + `,:;)\]}]+`)
	chatErrGoFileRe   = regexp.MustCompile(`\b[A-Za-z0-9_./-]+\.go:\d+(?::\d+)?\b`)
	chatErrSQLRe      = regexp.MustCompile(`(?i)(?:ERROR:\s*.*\(SQLSTATE\s+[0-9A-Z]+\)|SQLSTATE\s+[0-9A-Z]+|(?:pgx|pq|sql):\s+[^;\n]+|\b(?:SELECT|INSERT\s+INTO|UPDATE\s+\w+\s+SET|DELETE\s+FROM)\b.*)`)
	chatErrInternalRe = regexp.MustCompile(`(?i)(?:runtime error:.*|goroutine\s+\d+.*|panic:.*|dial\s+(?:tcp|unix)\s+[^\s:]+(?::\d+)?)`)
)

func chatIsNilError(err error) bool {
	if err == nil {
		return true
	}
	v := reflect.ValueOf(err)
	return v.Kind() == reflect.Pointer && v.IsNil()
}

func chatSanitizeErrLog(err error) string {
	if chatIsNilError(err) {
		return ""
	}
	if msg := cmp.Or(chatSanitizeSingleLine(err.Error(), chatMaxErrorRunes), "unknown error"); plugins.CheckOutboundCommentSafe(msg) == nil {
		return msg
	}
	return chatErrRedactedLogMsg
}

func chatSanitizePublicErrorText(raw string) string {
	msg := chatSanitizeSingleLine(raw, chatMaxErrorRunes)
	if msg == "" || plugins.CheckOutboundCommentSafe(msg) != nil {
		return chatErrFallbackMsg
	}
	msg = chatErrGoFileRe.ReplaceAllString(chatErrWinPathRe.ReplaceAllString(chatErrUnixPathRe.ReplaceAllString(msg, "<path>"), "<path>"), "<src>")
	if chatErrSQLRe.MatchString(msg) {
		return chatErrDBInternalMsg
	}
	if chatErrInternalRe.MatchString(msg) {
		return chatErrServiceMsg
	}
	clean := chatSanitizeSingleLine(msg, chatMaxErrorRunes)
	if clean == "" {
		return chatErrFallbackMsg
	}
	return "⚠️ Ошибка: " + clean
}

// chatFormatErrorReply converts an internal or domain error into a boundary-safe
// chat reply using typed error checks first and fail-closed text sanitization as
// defense-in-depth.
func chatFormatErrorReply(err error) string {
	if chatIsNilError(err) {
		return chatErrFallbackMsg
	}
	switch {
	case errors.Is(err, deskkit.Stale):
		return chatErrStaleCardMsg
	case errors.Is(err, context.DeadlineExceeded):
		return chatErrTimeoutMsg
	case errors.Is(err, context.Canceled):
		return chatErrCanceledMsg
	case errors.Is(err, pgx.ErrNoRows):
		return chatErrNotFoundStaleMsg
	}

	var deskErr *deskkit.Error
	if errors.As(err, &deskErr) && deskErr != nil {
		if (deskErr.Status == 0 && deskErr.Kind == deskkit.KindInternal) || deskErr.HTTPStatus() >= http.StatusInternalServerError {
			return chatErrServiceMsg
		}
		if pub, ok := deskkit.PublicMessage(err); ok {
			return chatSanitizePublicErrorText(pub)
		}
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr != nil {
			return chatErrDBInternalMsg
		}
		return chatSanitizePublicErrorText(deskErr.Error())
	}

	var errxErr *errx.Error
	if errors.As(err, &errxErr) && errxErr != nil {
		if pub, ok := deskkit.PublicMessage(err); ok {
			return chatSanitizePublicErrorText(pub)
		}
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr != nil {
			return chatErrDBInternalMsg
		}
		if errxErr.Kind == errx.KindInternal || errxErr.HTTPStatus() >= http.StatusInternalServerError {
			return chatErrServiceMsg
		}
		return chatErrFallbackMsg
	}

	if pub, ok := deskkit.PublicMessage(err); ok {
		return chatSanitizePublicErrorText(pub)
	}

	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr != nil {
		return chatErrDBInternalMsg
	}

	return chatSanitizePublicErrorText(cmp.Or(chatSanitizeSingleLine(err.Error(), chatMaxErrorRunes), "unknown error"))
}
