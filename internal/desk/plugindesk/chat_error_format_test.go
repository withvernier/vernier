package plugindesk

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"vernier/internal/desk/deskkit"
	"vernier/internal/errx"
	"vernier/internal/i18n"
)

type chatFormatErrorCase struct {
	name      string
	err       error
	want      string
	forbidden []string
}

func assertChatFormatErrorCases(t *testing.T, cases []chatFormatErrorCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := chatFormatErrorReply(tc.err)
			if got != tc.want {
				t.Fatalf("chatFormatErrorReply(%v) = %q, want %q", tc.err, got, tc.want)
			}
			for _, bad := range tc.forbidden {
				if strings.Contains(strings.ToLower(got), strings.ToLower(bad)) {
					t.Fatalf("chatFormatErrorReply(%v) leaked forbidden %q in %q", tc.err, bad, got)
				}
			}
		})
	}
}

func TestChatFormatErrorReplyDriverAndContextErrors(t *testing.T) {
	t.Parallel()

	assertChatFormatErrorCases(t, []chatFormatErrorCase{
		{
			name: "nil_error_fallback",
			err:  nil,
			want: chatErrFallbackMsg,
		},
		{
			name:      "pgx_no_rows_direct",
			err:       pgx.ErrNoRows,
			want:      chatErrNotFoundStaleMsg,
			forbidden: []string{"no rows", "result set"},
		},
		{
			name:      "pgx_no_rows_wrapped",
			err:       fmt.Errorf("load task VRN-1413 from /var/lib/pg: %w", pgx.ErrNoRows),
			want:      chatErrNotFoundStaleMsg,
			forbidden: []string{"no rows", "result set", "/var/lib/pg"},
		},
		{
			name:      "pgconn_pg_error_direct",
			err:       &pgconn.PgError{Code: "42P01", Message: `relation "secret_tokens" does not exist`},
			want:      chatErrDBInternalMsg,
			forbidden: []string{"42P01", "secret_tokens", "SQLSTATE"},
		},
		{
			name:      "pgconn_pg_error_without_sqlstate_wrapped",
			err:       fmt.Errorf("persist state: %w", &pgconn.PgError{Message: "permission denied for table credentials"}),
			want:      chatErrDBInternalMsg,
			forbidden: []string{"credentials", "permission denied"},
		},
		{
			name:      "context_deadline_exceeded_wrapped",
			err:       fmt.Errorf("rpc call to 10.0.0.4:5432: %w", context.DeadlineExceeded),
			want:      chatErrTimeoutMsg,
			forbidden: []string{"deadline exceeded", "10.0.0.4"},
		},
		{
			name:      "context_canceled_wrapped",
			err:       fmt.Errorf("stream closed: %w", context.Canceled),
			want:      chatErrCanceledMsg,
			forbidden: []string{"context canceled", "stream closed"},
		},
		{
			name:      "deskkit_stale_direct",
			err:       deskkit.Stale,
			want:      chatErrStaleCardMsg,
			forbidden: []string{"Обновите страницу"},
		},
		{
			name:      "deskkit_stale_wrapped",
			err:       fmt.Errorf("decide review #42: %w", deskkit.Stale),
			want:      chatErrStaleCardMsg,
			forbidden: []string{"Обновите страницу", "decide review"},
		},
	})
}

func TestChatFormatErrorReplyStructuredDomainErrors(t *testing.T) {
	t.Parallel()

	assertChatFormatErrorCases(t, []chatFormatErrorCase{
		{
			name:      "deskkit_bad_request_public_detail",
			err:       deskkit.BadRequest("Некорректный ключ задачи", errors.New("sql: secret table")),
			want:      "⚠️ Ошибка: Некорректный ключ задачи",
			forbidden: []string{"secret table", "sql:"},
		},
		{
			name:      "deskkit_internal_fail_closed",
			err:       deskkit.Internal("pg dump failed at /Users/alice/vernier/db.go:77", errors.New("dial tcp 127.0.0.1:5432")),
			want:      chatErrServiceMsg,
			forbidden: []string{"pg dump", "/Users/alice", "db.go:77", "127.0.0.1"},
		},
		{
			name:      "deskkit_status_502_fail_closed",
			err:       deskkit.BadGateway("upstream secret host 10.1.2.3 refused"),
			want:      chatErrServiceMsg,
			forbidden: []string{"10.1.2.3", "upstream secret"},
		},
		{
			name:      "deskkit_status_503_fail_closed",
			err:       deskkit.StatusError(http.StatusServiceUnavailable, "backend pool exhausted"),
			want:      chatErrServiceMsg,
			forbidden: []string{"pool exhausted"},
		},
		{
			name:      "deskkit_status_400_override_public",
			err:       &deskkit.Error{Status: http.StatusBadRequest, Detail: "Пустой текст ответа"},
			want:      "⚠️ Ошибка: Пустой текст ответа",
			forbidden: []string{"внутренняя ошибка"},
		},
		{
			name:      "deskkit_problem_custom",
			err:       fmt.Errorf("submit: %w", deskkit.Problem("Необходимо подтверждение оператора")),
			want:      "⚠️ Ошибка: Необходимо подтверждение оператора",
			forbidden: []string{"submit:"},
		},
		{
			name:      "deskkit_missing_confirmation",
			err:       deskkit.MissingConfirmation,
			want:      "⚠️ Ошибка: " + string(deskkit.MissingConfirmation),
			forbidden: []string{"внутренняя ошибка"},
		},
		{
			name:      "errx_bad_request_public",
			err:       fmt.Errorf("handle cmd: %w", errx.BadRequest("invalid_arg", "Неверный аргумент команды", errors.New("strconv failed"))),
			want:      "⚠️ Ошибка: Неверный аргумент команды",
			forbidden: []string{"invalid_arg", "strconv", "handle cmd"},
		},
		{
			name:      "errx_internal_without_public_fail_closed",
			err:       errx.Internal("db_broken", "", errors.New("password leaked")),
			want:      chatErrServiceMsg,
			forbidden: []string{"db_broken", "password leaked"},
		},
		{
			name:      "errx_internal_with_pg_cause_fail_closed",
			err:       errx.Internal("db_query", "", &pgconn.PgError{Code: "23505", Message: "duplicate key on secret_idx"}),
			want:      chatErrDBInternalMsg,
			forbidden: []string{"23505", "secret_idx", "duplicate key"},
		},
		{
			name:      "errx_internal_with_explicit_public",
			err:       errx.Internal("storage_ro", "Хранилище временно только для чтения", errors.New("ro fs /var/data")),
			want:      "⚠️ Ошибка: Хранилище временно только для чтения",
			forbidden: []string{"ro fs", "/var/data", "storage_ro"},
		},
		{
			name:      "errx_non_internal_empty_public_fail_closed",
			err:       errx.BadRequest("parse_err", "", errors.New("raw parser stack")),
			want:      chatErrFallbackMsg,
			forbidden: []string{"parse_err", "raw parser stack"},
		},
	})
}

func TestChatFormatErrorReplySanitizationDefenseInDepth(t *testing.T) {
	t.Parallel()

	t.Run("unix_and_windows_paths_and_go_source", func(t *testing.T) {
		t.Parallel()
		err := errors.New(`failed to read /Users/alice/Projects/vernier/secret.env and C:\Users\alice\secret.txt at internal/desk/plugindesk/chat_bridge.go:123`)
		got := chatFormatErrorReply(err)
		for _, bad := range []string{"/Users/alice", `C:\Users\alice`, "chat_bridge.go:123"} {
			if strings.Contains(got, bad) {
				t.Fatalf("path/source %q leaked in %q", bad, got)
			}
		}
		if !strings.Contains(got, "<path>") || !strings.Contains(got, "<src>") {
			t.Fatalf("expected <path> and <src> placeholders in %q", got)
		}
	})

	t.Run("raw_sql_leaks_sanitized", func(t *testing.T) {
		t.Parallel()
		for _, raw := range []string{
			`ERROR: relation "secret_tbl" does not exist (SQLSTATE 42P01)`,
			`pq: duplicate key value violates unique constraint "users_pkey"`,
			`SELECT password_hash FROM users WHERE id = 1`,
		} {
			got := chatFormatErrorReply(errors.New(raw))
			if got != chatErrDBInternalMsg {
				t.Fatalf("chatFormatErrorReply(%q) = %q, want %q", raw, got, chatErrDBInternalMsg)
			}
		}
	})

	t.Run("raw_runtime_and_dial_leaks_sanitized", func(t *testing.T) {
		t.Parallel()
		for _, raw := range []string{
			"runtime error: invalid memory address or nil pointer dereference",
			"panic: unexpected nil store",
			"dial tcp 10.0.0.12:5432: connect: connection refused",
		} {
			got := chatFormatErrorReply(errors.New(raw))
			if got != chatErrServiceMsg {
				t.Fatalf("chatFormatErrorReply(%q) = %q, want %q", raw, got, chatErrServiceMsg)
			}
		}
	})

	t.Run("secret_in_plain_and_structured_error_redacted", func(t *testing.T) {
		t.Parallel()
		secretTok := "ghp_" + strings.Repeat("A1b2C3", 6)
		for _, err := range []error{
			errors.New("auth failed with token " + secretTok),
			deskkit.BadRequest("bad token " + secretTok),
			errx.Forbidden("bad_tok", "invalid " + secretTok),
		} {
			got := chatFormatErrorReply(err)
			if got != chatErrFallbackMsg || strings.Contains(got, secretTok) {
				t.Fatalf("secret leaked or not redacted: got %q", got)
			}
			logLine := chatSanitizeErrLog(err)
			if logLine != chatErrRedactedLogMsg || strings.Contains(logLine, secretTok) {
				t.Fatalf("chatSanitizeErrLog leaked secret: got %q", logLine)
			}
		}
	})

	t.Run("typed_nil_errors_are_safe", func(t *testing.T) {
		t.Parallel()
		var nilDesk *deskkit.Error
		var nilErrx *errx.Error
		var nilPg *pgconn.PgError
		for _, err := range []error{nilDesk, nilErrx, nilPg} {
			got := chatFormatErrorReply(err)
			if got != chatErrFallbackMsg {
				t.Fatalf("chatFormatErrorReply(%T) = %q, want %q", err, got, chatErrFallbackMsg)
			}
			if logLine := chatSanitizeErrLog(err); logLine != "" {
				t.Fatalf("chatSanitizeErrLog(%T) = %q, want empty", err, logLine)
			}
		}
	})
}

func TestChatFormatErrorReplyLocale(t *testing.T) {
	t.Parallel()

	t.Run("english_driver_and_sentinel_errors", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name string
			err  error
			want string
		}{
			{"nil", nil, chatErrFallbackEN},
			{"stale", deskkit.Stale, chatErrPrefixEN + i18n.T(i18n.LocaleEN, "desk.error.stale_snapshot")},
			{"timeout", context.DeadlineExceeded, chatErrTimeoutEN},
			{"canceled", context.Canceled, chatErrCanceledEN},
			{"no_rows", pgx.ErrNoRows, chatErrNotFoundStaleEN},
			{"taint", deskkit.ErrTaintBlocked, chatErrPrefixEN + i18n.T(i18n.LocaleEN, "desk.error.taint_blocked")},
			{"pg_error", &pgconn.PgError{Code: "42P01", Message: "secret"}, chatErrDBInternalEN},
			{"internal", deskkit.Internal("secret", errors.New("boom")), chatErrServiceEN},
		} {
			if got := chatFormatErrorReplyLocale(i18n.LocaleEN, tc.err); got != tc.want {
				t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
			}
		}
	})

	t.Run("catalog_error_codes_localized_across_locales", func(t *testing.T) {
		t.Parallel()
		errNotFound := errx.NotFound("desk.error.not_found", "raw fallback", errors.New("pg: no rows"))
		if got, want := chatFormatErrorReplyLocale(i18n.LocaleEN, errNotFound), chatErrPrefixEN+i18n.T(i18n.LocaleEN, "desk.error.not_found"); got != want {
			t.Fatalf("EN not_found = %q, want %q", got, want)
		}
		if got, want := chatFormatErrorReplyLocale(i18n.LocaleRU, errNotFound), chatErrPrefixRU+i18n.T(i18n.LocaleRU, "desk.error.not_found"); got != want {
			t.Fatalf("RU not_found = %q, want %q", got, want)
		}
		if got, want := chatFormatErrorReplyLocale(i18n.LocaleJA, errNotFound), chatErrPrefixEN+i18n.T(i18n.LocaleJA, "desk.error.not_found"); got != want {
			t.Fatalf("JA not_found = %q, want %q", got, want)
		}

		errOperatorOnly := deskkit.Forbidden("raw forbidden").WithCode("operator_only")
		if got, want := chatFormatErrorReplyLocale(i18n.LocaleEN, errOperatorOnly), chatErrPrefixEN+i18n.T(i18n.LocaleEN, "desk.error.operator_only"); got != want {
			t.Fatalf("EN operator_only = %q, want %q", got, want)
		}
		if got, want := chatFormatErrorReplyLocale(i18n.LocaleRU, errOperatorOnly), chatErrPrefixRU+i18n.T(i18n.LocaleRU, "desk.error.operator_only"); got != want {
			t.Fatalf("RU operator_only = %q, want %q", got, want)
		}
	})

	t.Run("empty_locale_defaults_to_russian_and_sanitizes_secrets", func(t *testing.T) {
		t.Parallel()
		if got := chatFormatErrorReplyLocale("", context.DeadlineExceeded); got != chatErrTimeoutMsg {
			t.Fatalf("empty locale timeout = %q, want %q", got, chatErrTimeoutMsg)
		}
		secretTok := "ghp_" + strings.Repeat("Z9y8X7", 6)
		if got := chatFormatErrorReplyLocale(i18n.LocaleEN, errors.New("token "+secretTok)); got != chatErrFallbackEN || strings.Contains(got, secretTok) {
			t.Fatalf("EN secret redaction failed: %q", got)
		}
	})
}
