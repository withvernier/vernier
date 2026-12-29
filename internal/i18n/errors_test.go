package i18n

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"vernier/internal/errx"
)

type structParamsError struct {
	Err    error
	Params map[string]string
}

func (e *structParamsError) Error() string {
	if e == nil || e.Err == nil {
		return ""
	}
	return e.Err.Error()
}

func (e *structParamsError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

type methodParamsError struct {
	err    error
	params map[string]string
}

func (e *methodParamsError) Error() string {
	if e == nil || e.err == nil {
		return ""
	}
	return e.err.Error()
}

func (e *methodParamsError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.err
}

func (e *methodParamsError) ErrorParams() map[string]string {
	if e == nil {
		return nil
	}
	return e.params
}

type asErrxAdapter struct {
	target *errx.Error
	Params map[string]string
}

func (e *asErrxAdapter) Error() string {
	if e == nil || e.target == nil {
		return ""
	}
	return e.target.Error()
}

func (e *asErrxAdapter) As(target any) bool {
	if e == nil || e.target == nil {
		return false
	}
	out, ok := target.(**errx.Error)
	if !ok || out == nil {
		return false
	}
	*out = e.target
	return true
}

func TestLocalizePublicErrorCodeParamsAndFailClosed(t *testing.T) {
	t.Run("nil_and_typed_nil", func(t *testing.T) {
		var typedNil *errx.Error
		if msg, ok := LocalizePublicError(LocaleRU, nil); ok || msg != "" {
			t.Fatalf("nil error = (%q, %v), want (\"\", false)", msg, ok)
		}
		if msg, ok := LocalizePublicError(LocaleRU, typedNil); ok || msg != "" {
			t.Fatalf("typed nil error = (%q, %v), want (\"\", false)", msg, ok)
		}
	})

	t.Run("unknown_driver_error_fails_closed", func(t *testing.T) {
		driverErr := errors.New("pq: relation \"secret_tokens\" does not exist at /var/lib/pg")
		if msg, ok := LocalizePublicError(LocaleRU, driverErr); ok || msg != "" {
			t.Fatalf("driver error = (%q, %v), want (\"\", false)", msg, ok)
		}
		wrappedDriver := fmt.Errorf("query users: %w", driverErr)
		if msg, ok := LocalizePublicError(LocaleEN, wrappedDriver); ok || msg != "" {
			t.Fatalf("wrapped driver error = (%q, %v), want (\"\", false)", msg, ok)
		}
	})

	t.Run("kind_internal_fails_closed_even_with_code_public_or_cause", func(t *testing.T) {
		cases := []error{
			errx.Internal("desk.error.internal", "raw sql leak", errors.New("dial tcp 10.0.0.1:5432")),
			errx.Internal("desk.error.not_found", "should not leak", nil),
			errx.Internal("", "internal detail", nil),
			errx.Internal("db_crash", "", errx.NotFound("desk.error.not_found", "inner public")),
			fmt.Errorf("outer: %w", errx.Internal("db_crash", "leak", nil)),
			errors.Join(errx.Internal("db_crash", "leak"), errx.BadRequest("desk.error.bad_request", "bad")),
		}
		for i, err := range cases {
			if msg, ok := LocalizePublicError(LocaleRU, err); ok || msg != "" {
				t.Errorf("case %d: LocalizePublicError(KindInternal) = (%q, %v), want (\"\", false)", i, msg, ok)
			}
		}
	})

	t.Run("catalog_code_localized_across_all_locales", func(t *testing.T) {
		err := errx.Forbidden("desk.error.taint_blocked", "fallback public", errors.New("internal cause"))
		for _, loc := range SupportedLocales() {
			got, ok := LocalizePublicError(loc, err)
			want := T(loc, "desk.error.taint_blocked")
			if !ok || got != want {
				t.Errorf("locale %s: got (%q, %v), want (%q, true)", loc, got, ok, want)
			}
		}
	})

	t.Run("wrapped_errx_hides_fmt_prefix_and_normalizes_locale", func(t *testing.T) {
		inner := errx.Conflict("schedule.error.branches_changed", "stale", errors.New("git ref moved"))
		wrapped := fmt.Errorf("verify schedule /tmp/repo: %w", inner)
		got, ok := LocalizePublicError("ru_RU.UTF-8", wrapped)
		want := T(LocaleRU, "schedule.error.branches_changed")
		if !ok || got != want {
			t.Fatalf("got (%q, %v), want (%q, true)", got, ok, want)
		}
		if strings.Contains(got, "/tmp/repo") || strings.Contains(got, "git ref moved") {
			t.Fatalf("internal details leaked into localized message: %q", got)
		}
	})

	t.Run("unregistered_code_falls_back_to_public_message", func(t *testing.T) {
		err := errx.BadRequest("legacy_custom_code", "Custom safe message", errors.New("secret detail"))
		got, ok := LocalizePublicError(LocaleRU, err)
		if !ok || got != "Custom safe message" {
			t.Fatalf("unregistered code with Public = (%q, %v), want (\"Custom safe message\", true)", got, ok)
		}

		noPub := errx.NotFound("legacy_custom_code", "", errors.New("secret detail"))
		if got, ok := LocalizePublicError(LocaleRU, noPub); ok || got != "" {
			t.Fatalf("unregistered code without Public = (%q, %v), want (\"\", false)", got, ok)
		}
	})
}

func TestLocalizePublicErrorParamsAndInternalBoundary(t *testing.T) {
	t.Run("params_substituted_from_struct_field_method_and_adapter", func(t *testing.T) {
		viaStruct := &structParamsError{
			Err:    errx.NotFound("desk.error.task_not_found", ""),
			Params: map[string]string{"task": "VRN-1415"},
		}
		gotEN, ok := LocalizePublicError(LocaleEN, viaStruct)
		if !ok || gotEN != "Task VRN-1415 was not found." {
			t.Fatalf("struct params EN = (%q, %v)", gotEN, ok)
		}
		gotRU, ok := LocalizePublicError(LocaleRU, viaStruct)
		if !ok || gotRU != "Задача VRN-1415 не найдена." {
			t.Fatalf("struct params RU = (%q, %v)", gotRU, ok)
		}

		viaMethod := fmt.Errorf("merge check: %w", &methodParamsError{
			err:    errx.Conflict("merge.error.branch_not_ready", ""),
			params: map[string]string{"branch": "feat/i18n"},
		})
		gotDE, ok := LocalizePublicError(LocaleDE, viaMethod)
		wantDE := T(LocaleDE, "merge.error.branch_not_ready", "branch", "feat/i18n")
		if !ok || gotDE != wantDE {
			t.Fatalf("method params DE = (%q, %v), want (%q, true)", gotDE, ok, wantDE)
		}

		viaAdapter := &asErrxAdapter{
			target: errx.NotFound("desk.error.task_not_found", ""),
			Params: map[string]string{"task": "VRN-77"},
		}
		gotJA, ok := LocalizePublicError(LocaleJA, viaAdapter)
		wantJA := T(LocaleJA, "desk.error.task_not_found", "task", "VRN-77")
		if !ok || gotJA != wantJA {
			t.Fatalf("adapter params JA = (%q, %v), want (%q, true)", gotJA, ok, wantJA)
		}
	})

	t.Run("internal_boundary_blocks_nested_params_and_public", func(t *testing.T) {
		nestedSecret := &structParamsError{
			Err:    errx.NotFound("desk.error.task_not_found", "inner public"),
			Params: map[string]string{"task": "SECRET-999"},
		}
		wrapped := errx.BadRequest("desk.error.task_not_found", "", errx.Internal("db", "raw", nestedSecret))
		got, ok := LocalizePublicError(LocaleEN, wrapped)
		if !ok || strings.Contains(got, "SECRET-999") {
			t.Fatalf("params crossed KindInternal boundary: (%q, %v)", got, ok)
		}

		emptyOuter := errx.BadRequest("", "", errx.Internal("db", "raw", errx.NotFound("desk.error.not_found", "inner")))
		if msg, ok := LocalizePublicError(LocaleEN, emptyOuter); ok || msg != "" {
			t.Fatalf("empty outer wrapping KindInternal = (%q, %v), want (\"\", false)", msg, ok)
		}
	})
}

func TestLocalizeErrorFailClosedAndFallback(t *testing.T) {
	t.Run("nil_and_typed_nil_return_empty", func(t *testing.T) {
		var typedNil *errx.Error
		if got := LocalizeError(LocaleRU, nil); got != "" {
			t.Fatalf("LocalizeError(nil) = %q, want empty", got)
		}
		if got := LocalizeError(LocaleRU, typedNil); got != "" {
			t.Fatalf("LocalizeError(typedNil) = %q, want empty", got)
		}
	})

	t.Run("driver_and_internal_errors_map_to_internal_key", func(t *testing.T) {
		secretDriver := errors.New("SQLSTATE 42P01: relation passwords does not exist")
		internalErr := errx.Internal("db_leak", "dial tcp 127.0.0.1:5432", secretDriver)

		for _, loc := range SupportedLocales() {
			want := T(loc, KeyErrorInternal)
			if got := LocalizeError(loc, secretDriver); got != want {
				t.Errorf("locale %s driver error = %q, want %q", loc, got, want)
			}
			if got := LocalizeError(loc, internalErr); got != want {
				t.Errorf("locale %s internal error = %q, want %q", loc, got, want)
			}
		}
	})

	t.Run("non_internal_without_code_or_public_uses_kind_fallback", func(t *testing.T) {
		kinds := []struct {
			kind errx.Kind
			key  string
		}{
			{errx.KindBadRequest, "desk.error.bad_request"},
			{errx.KindUnauthorized, "desk.error.unauthorized"},
			{errx.KindForbidden, "desk.error.forbidden"},
			{errx.KindNotFound, "desk.error.not_found"},
			{errx.KindConflict, "desk.error.conflict"},
			{errx.KindPreconditionFailed, "desk.error.precondition_failed"},
			{errx.KindUnprocessableEntity, "desk.error.unprocessable_entity"},
			{errx.KindNotImplemented, "desk.error.not_implemented"},
			{errx.KindBadGateway, "desk.error.bad_gateway"},
			{errx.KindServiceUnavailable, "desk.error.service_unavailable"},
			{errx.KindInternal, KeyErrorInternal},
		}

		for _, tc := range kinds {
			err := errx.Wrap(tc.kind, "unknown_unregistered_code", "", errors.New("internal driver msg"))
			got := LocalizeError(LocaleRU, err)
			want := T(LocaleRU, tc.key)
			if got != want {
				t.Errorf("kind %s: got %q, want %q", tc.kind, got, want)
			}
			if strings.Contains(got, "internal driver msg") {
				t.Errorf("kind %s leaked cause: %q", tc.kind, got)
			}
		}
	})

	t.Run("known_domain_error_prefixes_exist_in_all_locales", func(t *testing.T) {
		requiredKeys := []string{
			"desk.error.internal",
			"desk.error.bad_request",
			"desk.error.unauthorized",
			"desk.error.forbidden",
			"desk.error.not_found",
			"desk.error.conflict",
			"desk.error.precondition_failed",
			"desk.error.unprocessable_entity",
			"desk.error.not_implemented",
			"desk.error.bad_gateway",
			"desk.error.service_unavailable",
			"desk.error.missing_confirmation",
			"desk.error.task_not_found",
			"desk.error.data_dir_project_mismatch",
			"chat.error.fallback",
			"chat.error.db_internal",
			"chat.error.service",
			"chat.error.not_found_or_stale",
			"chat.error.timeout",
			"chat.error.canceled",
			"chat.error.stale_card",
			"schedule.error.local_branch_commit_required",
			"schedule.error.missing_repo_path",
			"schedule.error.branches_changed",
			"merge.error.branch_heads_changed",
			"merge.error.branch_not_ready",
			"merge.error.derived_materialization_timeout",
			"merge.error.derived_materialization_failed",
			"merge.error.derived_verify_only_drift",
			"merge.error.derived_git_forbidden",
			"merge.error.derived_symlink_forbidden",
			"merge.error.derived_unsupported_object",
			"merge.error.derived_invalid_path",
			"merge.error.derived_outside_outputs",
			"merge.error.derived_diff_parse",
		}
		for _, loc := range SupportedLocales() {
			for _, key := range requiredKeys {
				if val, ok := Lookup(loc, key); !ok || strings.TrimSpace(val) == "" {
					t.Errorf("locale %s missing or empty key %q", loc, key)
				}
			}
		}
	})
}
