package plugindesk

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"reflect"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"vernier/internal/desk/deskkit"
	"vernier/internal/errx"
	"vernier/internal/i18n"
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

	chatErrPrefixRU = "⚠️ Ошибка: "
	chatErrPrefixEN = "⚠️ Error: "

	chatErrFallbackEN      = "⚠️ Failed to complete the request."
	chatErrDBInternalEN    = "⚠️ Error: internal database error"
	chatErrServiceEN       = "⚠️ Error: internal service error"
	chatErrNotFoundStaleEN = "⚠️ Error: record was not found or is already stale"
	chatErrTimeoutEN       = "⚠️ Error: request timed out"
	chatErrCanceledEN      = "⚠️ Error: operation canceled"
)

type chatErrorMsgKind int

const (
	chatMsgFallback chatErrorMsgKind = iota
	chatMsgDBInternal
	chatMsgService
	chatMsgNotFoundStale
	chatMsgTimeout
	chatMsgCanceled
	chatMsgStaleCard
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

func chatNormalizeLocale(loc i18n.Locale) i18n.Locale {
	if strings.TrimSpace(loc) == "" {
		return i18n.LocaleRU
	}
	return i18n.NormalizeLocale(loc)
}

func chatErrorPrefix(loc i18n.Locale) string {
	if msg, ok := chatLookupCatalogKey(loc, "chat.error.prefix"); ok {
		return msg
	}
	if loc == i18n.LocaleRU {
		return chatErrPrefixRU
	}
	return chatErrPrefixEN
}

func chatLocalizedMessage(loc i18n.Locale, kind chatErrorMsgKind) string {
	switch kind {
	case chatMsgDBInternal:
		return chatLookupOrFallback(loc, "chat.error.db_internal", chatErrDBInternalMsg, chatErrDBInternalEN)
	case chatMsgService:
		return chatLookupOrFallback(loc, "chat.error.service_internal", chatErrServiceMsg, chatErrServiceEN)
	case chatMsgNotFoundStale:
		return chatLookupOrFallback(loc, "chat.error.not_found_stale", chatErrNotFoundStaleMsg, chatErrNotFoundStaleEN)
	case chatMsgTimeout:
		return chatLookupOrFallback(loc, "chat.error.timeout", chatErrTimeoutMsg, chatErrTimeoutEN)
	case chatMsgCanceled:
		return chatLookupOrFallback(loc, "chat.error.canceled", chatErrCanceledMsg, chatErrCanceledEN)
	case chatMsgStaleCard:
		if msg, ok := chatLookupCatalogKey(loc, "chat.error.stale_card"); ok {
			return msg
		}
		if loc == i18n.LocaleRU {
			return chatErrStaleCardMsg
		}
		return chatErrorPrefix(loc) + i18n.T(loc, "desk.error.stale_snapshot")
	default:
		return chatLookupOrFallback(loc, "chat.error.fallback", chatErrFallbackMsg, chatErrFallbackEN)
	}
}

func chatLookupOrFallback(loc i18n.Locale, key, ruFallback, enFallback string) string {
	if msg, ok := chatLookupCatalogKey(loc, key); ok {
		return msg
	}
	if loc == i18n.LocaleRU {
		return ruFallback
	}
	return enFallback
}

func chatLookupCatalogKey(loc i18n.Locale, key string) (string, bool) {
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

func chatLookupErrorCode(loc i18n.Locale, code string) (string, bool) {
	code = strings.TrimSpace(code)
	if code == "" {
		return "", false
	}
	for _, key := range []string{code, "desk.error." + code, "error." + code} {
		if msg, ok := chatLookupCatalogKey(loc, key); ok {
			return msg, true
		}
	}
	return "", false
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
	return chatSanitizePublicErrorTextLocale(i18n.LocaleRU, raw)
}

func chatSanitizePublicErrorTextLocale(loc i18n.Locale, raw string) string {
	loc = chatNormalizeLocale(loc)
	msg := chatSanitizeSingleLine(raw, chatMaxErrorRunes)
	if msg == "" || plugins.CheckOutboundCommentSafe(msg) != nil {
		return chatLocalizedMessage(loc, chatMsgFallback)
	}
	msg = chatErrGoFileRe.ReplaceAllString(chatErrWinPathRe.ReplaceAllString(chatErrUnixPathRe.ReplaceAllString(msg, "<path>"), "<path>"), "<src>")
	if chatErrSQLRe.MatchString(msg) {
		return chatLocalizedMessage(loc, chatMsgDBInternal)
	}
	if chatErrInternalRe.MatchString(msg) {
		return chatLocalizedMessage(loc, chatMsgService)
	}
	clean := chatSanitizeSingleLine(msg, chatMaxErrorRunes)
	if clean == "" {
		return chatLocalizedMessage(loc, chatMsgFallback)
	}
	return chatErrorPrefix(loc) + clean
}

// chatFormatErrorReply converts an internal or domain error into a boundary-safe
// chat reply using the default Russian locale for backward compatibility.
func chatFormatErrorReply(err error) string {
	return chatFormatErrorReplyLocale(i18n.LocaleRU, err)
}

// chatFormatErrorReplyLocale converts an internal or domain error into a
// localized, boundary-safe chat reply using typed error checks, i18n catalog
// lookups, and fail-closed text sanitization as defense-in-depth.
func chatFormatErrorReplyLocale(loc i18n.Locale, err error) string {
	loc = chatNormalizeLocale(loc)
	if chatIsNilError(err) {
		return chatLocalizedMessage(loc, chatMsgFallback)
	}
	switch {
	case errors.Is(err, deskkit.Stale):
		return chatLocalizedMessage(loc, chatMsgStaleCard)
	case errors.Is(err, context.DeadlineExceeded):
		return chatLocalizedMessage(loc, chatMsgTimeout)
	case errors.Is(err, context.Canceled):
		return chatLocalizedMessage(loc, chatMsgCanceled)
	case errors.Is(err, pgx.ErrNoRows):
		return chatLocalizedMessage(loc, chatMsgNotFoundStale)
	case errors.Is(err, deskkit.ErrTaintBlocked):
		return chatSanitizePublicErrorTextLocale(loc, i18n.T(loc, "desk.error.taint_blocked"))
	}

	var deskErr *deskkit.Error
	if errors.As(err, &deskErr) && deskErr != nil {
		if (deskErr.Status == 0 && deskErr.Kind == deskkit.KindInternal) || deskErr.HTTPStatus() >= http.StatusInternalServerError {
			return chatLocalizedMessage(loc, chatMsgService)
		}
		if msg, ok := chatLookupErrorCode(loc, deskErr.Code); ok {
			return chatSanitizePublicErrorTextLocale(loc, msg)
		}
		if pub, ok := deskkit.PublicMessage(err); ok {
			return chatSanitizePublicErrorTextLocale(loc, pub)
		}
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr != nil {
			return chatLocalizedMessage(loc, chatMsgDBInternal)
		}
		return chatSanitizePublicErrorTextLocale(loc, deskErr.Error())
	}

	var errxErr *errx.Error
	if errors.As(err, &errxErr) && errxErr != nil {
		if msg, ok := chatLookupErrorCode(loc, errx.CodeOf(err)); ok {
			return chatSanitizePublicErrorTextLocale(loc, msg)
		}
		if pub, ok := deskkit.PublicMessage(err); ok {
			return chatSanitizePublicErrorTextLocale(loc, pub)
		}
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr != nil {
			return chatLocalizedMessage(loc, chatMsgDBInternal)
		}
		if errxErr.Kind == errx.KindInternal || errxErr.HTTPStatus() >= http.StatusInternalServerError {
			return chatLocalizedMessage(loc, chatMsgService)
		}
		return chatLocalizedMessage(loc, chatMsgFallback)
	}

	if pub, ok := deskkit.PublicMessage(err); ok {
		return chatSanitizePublicErrorTextLocale(loc, pub)
	}

	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr != nil {
		return chatLocalizedMessage(loc, chatMsgDBInternal)
	}

	return chatSanitizePublicErrorTextLocale(loc, cmp.Or(chatSanitizeSingleLine(err.Error(), chatMaxErrorRunes), "unknown error"))
}
