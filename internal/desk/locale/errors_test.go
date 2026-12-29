package locale

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"vernier/internal/desk/deskkit"
	"vernier/internal/errx"
	"vernier/internal/i18n"
)

func TestLocalizeErrorContextAndCatalogCodes(t *testing.T) {
	t.Parallel()

	ctxEN := WithLocale(context.Background(), i18n.LocaleEN)
	ctxRU := WithLocale(context.Background(), i18n.LocaleRU)
	ctxJA := WithLocale(context.Background(), i18n.LocaleJA)

	t.Run("nil_and_typed_nil_return_empty", func(t *testing.T) {
		t.Parallel()
		var nilDesk *deskkit.Error
		var nilErrx *errx.Error
		for _, err := range []error{nil, nilDesk, nilErrx} {
			if got := LocalizeError(ctxEN, err); got != "" {
				t.Fatalf("LocalizeError(%T) = %q, want empty", err, got)
			}
		}
	})

	t.Run("errx_full_and_short_catalog_codes", func(t *testing.T) {
		t.Parallel()
		fullCodeErr := errx.NotFound("desk.error.not_found", "fallback", errors.New("sql: secret"))
		if got, want := LocalizeError(ctxEN, fullCodeErr), i18n.T(i18n.LocaleEN, "desk.error.not_found"); got != want {
			t.Fatalf("EN full code = %q, want %q", got, want)
		}
		if got, want := LocalizeError(ctxRU, fullCodeErr), i18n.T(i18n.LocaleRU, "desk.error.not_found"); got != want {
			t.Fatalf("RU full code = %q, want %q", got, want)
		}
		if got, want := LocalizeError(ctxJA, fullCodeErr), i18n.T(i18n.LocaleJA, "desk.error.not_found"); got != want {
			t.Fatalf("JA full code = %q, want %q", got, want)
		}

		shortCodeErr := deskkit.Forbidden("raw forbidden").WithCode("operator_only")
		if got, want := LocalizeError(ctxEN, shortCodeErr), i18n.T(i18n.LocaleEN, "desk.error.operator_only"); got != want {
			t.Fatalf("EN short code = %q, want %q", got, want)
		}
		if got, want := LocalizeError(ctxRU, shortCodeErr), i18n.T(i18n.LocaleRU, "desk.error.operator_only"); got != want {
			t.Fatalf("RU short code = %q, want %q", got, want)
		}
	})

	t.Run("known_sentinels_and_driver_errors", func(t *testing.T) {
		t.Parallel()
		if got, want := LocalizeError(ctxEN, deskkit.Stale), i18n.T(i18n.LocaleEN, "desk.error.stale_snapshot"); got != want {
			t.Fatalf("EN stale = %q, want %q", got, want)
		}
		if got, want := LocalizeError(ctxRU, fmt.Errorf("load: %w", pgx.ErrNoRows)), i18n.T(i18n.LocaleRU, "desk.error.stale_snapshot"); got != want {
			t.Fatalf("RU pgx.ErrNoRows = %q, want %q", got, want)
		}
		if got, want := LocalizeError(ctxEN, deskkit.ErrTaintBlocked), i18n.T(i18n.LocaleEN, "desk.error.taint_blocked"); got != want {
			t.Fatalf("EN taint = %q, want %q", got, want)
		}
		if got, want := LocalizeError(ctxRU, deskkit.MissingConfirmation), i18n.T(i18n.LocaleRU, "desk.error.missing_confirmation"); got != want {
			t.Fatalf("RU missing confirmation = %q, want %q", got, want)
		}
		if got, want := LocalizeError(ctxEN, deskkit.MissingConfirmation), i18n.T(i18n.LocaleEN, "desk.error.missing_confirmation"); got != want {
			t.Fatalf("EN missing confirmation = %q, want %q", got, want)
		}
		if got, want := LocalizeError(ctxRU, &pgconn.PgError{Code: pgCodeQueryCanceled}), deskkit.DBTimeoutAPIErrorMessage; got != want {
			t.Fatalf("RU db timeout = %q, want %q", got, want)
		}
		if got, want := LocalizeError(ctxEN, context.DeadlineExceeded), enGatewayTimeoutAPIErrorMsg; got != want {
			t.Fatalf("EN gateway timeout = %q, want %q", got, want)
		}
	})

	t.Run("fail_closed_for_internal_and_unclassified_errors", func(t *testing.T) {
		t.Parallel()
		for _, err := range []error{
			errors.New("dial tcp 10.0.0.5:5432: secret password"),
			deskkit.Internal("pg dump failed", errors.New("secret_table")),
			errx.Internal("unknown_internal", "", errors.New("token=abc123")),
		} {
			gotEN := LocalizeError(ctxEN, err)
			wantEN := i18n.T(i18n.LocaleEN, "desk.error.internal")
			if gotEN != wantEN || strings.Contains(gotEN, "secret") || strings.Contains(gotEN, "token") {
				t.Fatalf("EN fail-closed failed for %v: got %q, want %q", err, gotEN, wantEN)
			}
			gotRU := LocalizeError(ctxRU, err)
			wantRU := i18n.T(i18n.LocaleRU, "desk.error.internal")
			if gotRU != wantRU {
				t.Fatalf("RU fail-closed failed for %v: got %q, want %q", err, gotRU, wantRU)
			}
		}
	})

	t.Run("public_messages_and_status_fallbacks", func(t *testing.T) {
		t.Parallel()
		if got := LocalizeError(ctxEN, deskkit.BadRequest("Invalid task key", errors.New("sql error"))); got != "Invalid task key" {
			t.Fatalf("deskkit.BadRequest detail = %q", got)
		}
		if got, want := LocalizeError(ctxEN, deskkit.BadRequest("", errors.New("sql error"))), i18n.T(i18n.LocaleEN, "desk.error.bad_request"); got != want {
			t.Fatalf("deskkit.BadRequest empty detail = %q, want %q", got, want)
		}
		if got, want := LocalizeError(ctxRU, errx.NotFound("custom_missing", "", errors.New("no rows"))), i18n.T(i18n.LocaleRU, "desk.error.not_found"); got != want {
			t.Fatalf("errx.NotFound empty public = %q, want %q", got, want)
		}
		if got := LocalizeError(ctxEN, errx.Internal("ro_fs", "Storage is read-only", errors.New("/var/data"))); got != "Storage is read-only" {
			t.Fatalf("errx.Internal explicit public = %q", got)
		}
		if got := LocalizeError(ctxEN, deskkit.Problem("Custom problem")); got != "Custom problem" {
			t.Fatalf("deskkit.Problem = %q", got)
		}
	})
}

func TestToHumaErrorContext(t *testing.T) {
	t.Parallel()

	ctxEN := WithLocale(context.Background(), i18n.LocaleEN)
	ctxRU := WithLocale(context.Background(), i18n.LocaleRU)

	if got := ToHumaErrorContext(ctxEN, nil); got != nil {
		t.Fatalf("ToHumaErrorContext(nil) = %v, want nil", got)
	}
	var nilDesk *deskkit.Error
	if got := ToHumaErrorContext(ctxEN, nilDesk); got != nil {
		t.Fatalf("ToHumaErrorContext(typed nil) = %v, want nil", got)
	}

	existing := huma.NewError(http.StatusTeapot, "already huma")
	if got := ToHumaErrorContext(ctxEN, existing); got != existing {
		t.Fatalf("ToHumaErrorContext(existing huma) = %v, want %v", got, existing)
	}

	cases := []struct {
		name       string
		ctx        context.Context
		err        error
		wantStatus int
		wantDetail string
	}{
		{
			name:       "stale_conflict_en",
			ctx:        ctxEN,
			err:        deskkit.Stale,
			wantStatus: http.StatusConflict,
			wantDetail: i18n.T(i18n.LocaleEN, "desk.error.stale_snapshot"),
		},
		{
			name:       "stale_conflict_ru",
			ctx:        ctxRU,
			err:        pgx.ErrNoRows,
			wantStatus: http.StatusConflict,
			wantDetail: i18n.T(i18n.LocaleRU, "desk.error.stale_snapshot"),
		},
		{
			name:       "taint_forbidden_en",
			ctx:        ctxEN,
			err:        deskkit.ErrTaintBlocked,
			wantStatus: http.StatusForbidden,
			wantDetail: i18n.T(i18n.LocaleEN, "desk.error.taint_blocked"),
		},
		{
			name:       "missing_confirmation_422_en",
			ctx:        ctxEN,
			err:        deskkit.MissingConfirmation,
			wantStatus: http.StatusUnprocessableEntity,
			wantDetail: i18n.T(i18n.LocaleEN, "desk.error.missing_confirmation"),
		},
		{
			name:       "problem_400",
			ctx:        ctxEN,
			err:        deskkit.Problem("Bad payload"),
			wantStatus: http.StatusBadRequest,
			wantDetail: "Bad payload",
		},
		{
			name:       "deskkit_coded_403_ru",
			ctx:        ctxRU,
			err:        deskkit.Forbidden("forbidden").WithCode("operator_only"),
			wantStatus: http.StatusForbidden,
			wantDetail: i18n.T(i18n.LocaleRU, "desk.error.operator_only"),
		},
		{
			name:       "errx_not_found_404_en",
			ctx:        ctxEN,
			err:        errx.NotFound("not_found", "", errors.New("secret row")),
			wantStatus: http.StatusNotFound,
			wantDetail: i18n.T(i18n.LocaleEN, "desk.error.not_found"),
		},
		{
			name:       "pg_query_canceled_503_en",
			ctx:        ctxEN,
			err:        &pgconn.PgError{Code: pgCodeQueryCanceled, Message: "canceling statement"},
			wantStatus: http.StatusServiceUnavailable,
			wantDetail: enDBTimeoutAPIErrorMessage,
		},
		{
			name:       "deadline_exceeded_504_ru",
			ctx:        ctxRU,
			err:        context.DeadlineExceeded,
			wantStatus: http.StatusGatewayTimeout,
			wantDetail: deskkit.GatewayTimeoutAPIErrorMessage,
		},
		{
			name:       "unknown_500_fail_closed_en",
			ctx:        ctxEN,
			err:        errors.New("raw internal panic"),
			wantStatus: http.StatusInternalServerError,
			wantDetail: i18n.T(i18n.LocaleEN, "desk.error.internal"),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			mapped := ToHumaErrorContext(tc.ctx, tc.err)
			var statusErr huma.StatusError
			if !errors.As(mapped, &statusErr) {
				t.Fatalf("ToHumaErrorContext(%v) did not return huma.StatusError: %T", tc.err, mapped)
			}
			if statusErr.GetStatus() != tc.wantStatus {
				t.Fatalf("status = %d, want %d", statusErr.GetStatus(), tc.wantStatus)
			}
			if statusErr.Error() != tc.wantDetail {
				t.Fatalf("detail = %q, want %q", statusErr.Error(), tc.wantDetail)
			}
		})
	}
}
