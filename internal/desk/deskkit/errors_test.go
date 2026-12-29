package deskkit

import (
	"errors"
	"fmt"
	"maps"
	"net/http"
	"testing"

	"vernier/internal/errx"
)

type asOnlyErrxWrapper struct {
	target *errx.Error
}

func (w asOnlyErrxWrapper) Error() string { return "custom as wrapper" }

func (w asOnlyErrxWrapper) As(target any) bool {
	out, ok := target.(**errx.Error)
	if !ok || out == nil {
		return false
	}
	*out = w.target
	return true
}

func TestConstructorsHTTPStatusAndErrorFormatting(t *testing.T) {
	t.Parallel()

	cause1 := errors.New("root cause 1")
	cause2 := errors.New("root cause 2")

	cases := []struct {
		name   string
		fn     func(detail string, errs ...error) *Error
		kind   ErrorKind
		status int
	}{
		{"BadRequest", BadRequest, KindBadRequest, http.StatusBadRequest},
		{"Unauthorized", Unauthorized, KindUnauthorized, http.StatusUnauthorized},
		{"Forbidden", Forbidden, KindForbidden, http.StatusForbidden},
		{"NotFound", NotFound, KindNotFound, http.StatusNotFound},
		{"Conflict", Conflict, KindConflict, http.StatusConflict},
		{"PreconditionFailed", PreconditionFailed, KindPreconditionFailed, http.StatusPreconditionFailed},
		{"UnprocessableEntity", UnprocessableEntity, KindUnprocessableEntity, http.StatusUnprocessableEntity},
		{"Internal", Internal, KindInternal, http.StatusInternalServerError},
		{"NotImplemented", NotImplemented, KindNotImplemented, http.StatusNotImplemented},
		{"BadGateway", BadGateway, KindBadGateway, http.StatusBadGateway},
		{"ServiceUnavailable", ServiceUnavailable, KindServiceUnavailable, http.StatusServiceUnavailable},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := tc.kind.HTTPStatus(); got != tc.status {
				t.Fatalf("kind.HTTPStatus() = %d, want %d", got, tc.status)
			}

			e0 := tc.fn("detail "+tc.name)
			if e0.Kind != tc.kind || e0.HTTPStatus() != tc.status || e0.Error() != "detail "+tc.name || e0.Unwrap() != nil {
				t.Fatalf("unexpected error without cause: %+v", e0)
			}

			e1 := tc.fn("", cause1)
			if e1.HTTPStatus() != tc.status || e1.Error() != cause1.Error() || !errors.Is(e1, cause1) || e1.Unwrap() != cause1 {
				t.Fatalf("unexpected error with single cause: %+v", e1)
			}

			e2 := tc.fn("multi "+tc.name, cause1, cause2)
			if !errors.Is(e2, cause1) || !errors.Is(e2, cause2) {
				t.Fatalf("expected multi-cause error to match both causes")
			}

			eEmpty := tc.fn("")
			if eEmpty.Error() != http.StatusText(tc.status) {
				t.Fatalf("empty Error() = %q, want %q", eEmpty.Error(), http.StatusText(tc.status))
			}
		})
	}

	if got := ErrorKind(999).HTTPStatus(); got != http.StatusInternalServerError {
		t.Fatalf("unknown ErrorKind.HTTPStatus() = %d, want 500", got)
	}

	status429 := StatusError(http.StatusTooManyRequests, "Слишком много запросов", cause1)
	if status429.HTTPStatus() != http.StatusTooManyRequests || status429.Status != http.StatusTooManyRequests || status429.Kind != KindInternal || !errors.Is(status429, cause1) {
		t.Fatalf("StatusError(429) = %+v", status429)
	}

	status404 := StatusError(http.StatusNotFound, "Не найдено")
	if status404.HTTPStatus() != http.StatusNotFound || status404.Kind != KindNotFound {
		t.Fatalf("StatusError(404) = %+v", status404)
	}

	// Nil safety and sentinels backward compatibility.
	var nilErr *Error
	if nilErr.HTTPStatus() != http.StatusOK || nilErr.Error() != "" || nilErr.Unwrap() != nil || nilErr.WithCode("x") != nil || nilErr.AsErrx() != nil {
		t.Fatalf("nil *Error methods broke nil safety")
	}
	if Stale.Error() == "" || MissingConfirmation.Error() == "" || ErrTaintBlocked == nil || ErrTaintBlocked.Error() == "" {
		t.Fatalf("sentinels must remain non-empty")
	}
}

func TestCodeWithCodeAndErrorsIs(t *testing.T) {
	t.Parallel()

	cause := errors.New("pgx: no rows")
	orig := NotFound("Задача не найдена", cause)
	coded := orig.WithCode("  task_not_found  ")

	if orig.Code != "" {
		t.Fatalf("WithCode mutated original error: %q", orig.Code)
	}
	if coded.Code != "task_not_found" || coded.Detail != orig.Detail || coded.Kind != orig.Kind || !errors.Is(coded, cause) {
		t.Fatalf("unexpected WithCode copy: %+v", coded)
	}
	if coded.Error() != "Задача не найдена" {
		t.Fatalf("Error() must remain backward compatible, got %q", coded.Error())
	}

	sameCodeDesk := Conflict("Другой текст").WithCode("task_not_found")
	diffCodeDesk := NotFound("Задача не найдена").WithCode("run_not_found")
	errxSentinel := errx.NotFound("task_not_found", "Задача не найдена")
	otherErrxSentinel := errx.NotFound("other_code", "Другое")
	codelessErrx := errx.NotFound("", "Без кода")

	if !errors.Is(coded, coded) {
		t.Fatal("coded error must match itself")
	}
	if !errors.Is(coded, sameCodeDesk) {
		t.Fatal("coded error must match *deskkit.Error with equal Code")
	}
	if errors.Is(coded, diffCodeDesk) {
		t.Fatal("coded error must not match different Code")
	}
	if !errors.Is(coded, errxSentinel) {
		t.Fatal("coded *deskkit.Error must match *errx.Error sentinel with equal Code")
	}
	if errors.Is(coded, otherErrxSentinel) || errors.Is(coded, codelessErrx) {
		t.Fatal("coded *deskkit.Error must not match unrelated or codeless *errx.Error")
	}
	if !errors.Is(fmt.Errorf("wrap: %w", coded), errxSentinel) {
		t.Fatal("wrapped *deskkit.Error must match *errx.Error sentinel")
	}
	if !errors.Is(fmt.Errorf("wrap: %w", coded), cause) {
		t.Fatal("wrapped *deskkit.Error must still match underlying cause via Unwrap")
	}

	// Codeless *deskkit.Error only matches by pointer identity.
	codeless1 := NotFound("a")
	codeless2 := NotFound("a")
	if !errors.Is(codeless1, codeless1) || errors.Is(codeless1, codeless2) || errors.Is(codeless1, coded) {
		t.Fatal("codeless matching semantics violated")
	}

	var nilDesk *Error
	var nilErrx *errx.Error
	if nilDesk.Is(coded) || coded.Is(nil) || coded.Is(nilDesk) || coded.Is(nilErrx) || coded.Is(errors.New("plain")) {
		t.Fatal("nil or unrelated targets must not match Is")
	}
}

func TestAsErrxAndFromErrxRoundTrip(t *testing.T) {
	t.Parallel()

	cause := errors.New("underlying io error")
	kindPairs := []struct {
		deskKind ErrorKind
		errxKind errx.Kind
	}{
		{KindInternal, errx.KindInternal},
		{KindBadRequest, errx.KindBadRequest},
		{KindUnauthorized, errx.KindUnauthorized},
		{KindForbidden, errx.KindForbidden},
		{KindNotFound, errx.KindNotFound},
		{KindConflict, errx.KindConflict},
		{KindPreconditionFailed, errx.KindPreconditionFailed},
		{KindUnprocessableEntity, errx.KindUnprocessableEntity},
		{KindNotImplemented, errx.KindNotImplemented},
		{KindBadGateway, errx.KindBadGateway},
		{KindServiceUnavailable, errx.KindServiceUnavailable},
	}

	for _, pair := range kindPairs {
		xe := errx.Wrap(pair.errxKind, "code_"+pair.errxKind.String(), "Публичное сообщение", cause)
		de := FromErrx(xe)
		if de == nil {
			t.Fatalf("FromErrx(%v) returned nil", pair.errxKind)
		}
		if de.Kind != pair.deskKind || de.Code != xe.Code || de.Detail != "Публичное сообщение" || de.Err != cause || !errors.Is(de, cause) {
			t.Fatalf("FromErrx(%v) mismatch: %+v", pair.errxKind, de)
		}

		back := de.AsErrx()
		if back == nil || back.Kind != pair.errxKind || back.Code != xe.Code || back.Cause != cause {
			t.Fatalf("AsErrx(%v) mismatch: %+v", pair.deskKind, back)
		}
		if pair.deskKind == KindInternal {
			if back.Public != "" {
				t.Fatalf("AsErrx(KindInternal) leaked Public = %q, want empty (fail-closed)", back.Public)
			}
		} else if back.Public != "Публичное сообщение" {
			t.Fatalf("AsErrx(%v).Public = %q, want public message", pair.deskKind, back.Public)
		}
	}

	// FromErrx edge cases.
	var nilDesk *Error
	var nilErrx *errx.Error
	if FromErrx(nil) != nil || FromErrx(nilDesk) != nil || FromErrx(nilErrx) != nil || FromErrx(errors.New("plain")) != nil {
		t.Fatal("FromErrx must return nil for nil, typed nil, and plain errors")
	}

	wrappedErrx := fmt.Errorf("load entity: %w", errx.Forbidden("acl_denied", "Нет доступа", cause))
	fromWrapped := FromErrx(wrappedErrx)
	if fromWrapped == nil || fromWrapped.Kind != KindForbidden || fromWrapped.Code != "acl_denied" || fromWrapped.Detail != "Нет доступа" || !errors.Is(fromWrapped, cause) {
		t.Fatalf("FromErrx(wrapped) = %+v", fromWrapped)
	}

	// Outer *errx.Error wrapping inner *deskkit.Error must prefer outer *errx.Error.
	innerDesk := NotFound("Внутреннее")
	outerErrx := errx.Conflict("outer_conflict", "Внешний конфликт", innerDesk)
	fromMixed := FromErrx(outerErrx)
	if fromMixed == nil || fromMixed.Kind != KindConflict || fromMixed.Code != "outer_conflict" || fromMixed.Detail != "Внешний конфликт" || !errors.Is(fromMixed, innerDesk) {
		t.Fatalf("FromErrx(outer errx wrapping deskkit) = %+v", fromMixed)
	}

	// Already a *deskkit.Error preserves custom Status (e.g. 429).
	existing429 := StatusError(http.StatusTooManyRequests, "Слишком много запросов").WithCode("rate_limited")
	if got := FromErrx(existing429); got != existing429 || got.HTTPStatus() != http.StatusTooManyRequests {
		t.Fatalf("FromErrx on existing *deskkit.Error did not preserve value: %+v", got)
	}

	// Joined errors and custom As-only wrappers.
	joined := errors.Join(errors.New("first"), errx.Unavailable("db_down", "БД недоступна"))
	if got := FromErrx(joined); got == nil || got.Kind != KindServiceUnavailable || got.Code != "db_down" {
		t.Fatalf("FromErrx(joined) = %+v", got)
	}

	asOnly := asOnlyErrxWrapper{target: errx.BadRequest("bad_payload", "Неверный формат")}
	if got := FromErrx(asOnly); got == nil || got.Kind != KindBadRequest || got.Code != "bad_payload" || got.Detail != "Неверный формат" {
		t.Fatalf("FromErrx(asOnly) = %+v", got)
	}

	// StatusError with explicit 404 or 429 in AsErrx.
	if xe := (&Error{Status: http.StatusNotFound, Detail: "Нет файла"}).AsErrx(); xe.Kind != errx.KindNotFound || xe.Public != "Нет файла" {
		t.Fatalf("Status-only 404 AsErrx = %+v", xe)
	}
	if xe := StatusError(http.StatusTooManyRequests, "Подождите").AsErrx(); xe.Public != "Подождите" {
		t.Fatalf("StatusError(429) AsErrx = %+v", xe)
	}
	if xe := StatusError(http.StatusInternalServerError, "secret db msg").AsErrx(); xe.Kind != errx.KindInternal || xe.Public != "" {
		t.Fatalf("StatusError(500) AsErrx must fail closed, got %+v", xe)
	}
}

func TestErrxInteroperabilityAndChains(t *testing.T) {
	t.Parallel()

	rootCause := errors.New("sql: connection refused")
	deskErr := PreconditionFailed("  Есть незакоммиченные правки  ", rootCause).WithCode("  dirty_worktree ")
	wrapped := fmt.Errorf("submit VRN-1410: %w", deskErr)

	// errors.As extracts *errx.Error seamlessly.
	var xe *errx.Error
	if !errors.As(wrapped, &xe) || xe == nil {
		t.Fatal("errors.As(wrapped, &errxTarget) failed")
	}
	if xe.Kind != errx.KindPreconditionFailed || xe.Code != "dirty_worktree" || xe.Public != "Есть незакоммиченные правки" || !errors.Is(xe, rootCause) {
		t.Fatalf("extracted *errx.Error mismatch: %+v", xe)
	}

	// errx boundary helpers work directly on *deskkit.Error and %w chains.
	if msg, ok := errx.PublicMessage(wrapped); !ok || msg != "Есть незакоммиченные правки" {
		t.Fatalf("errx.PublicMessage(wrapped) = (%q, %v)", msg, ok)
	}
	if code := errx.CodeOf(wrapped); code != "dirty_worktree" {
		t.Fatalf("errx.CodeOf(wrapped) = %q, want dirty_worktree", code)
	}
	if kind, ok := errx.KindOf(wrapped); !ok || kind != errx.KindPreconditionFailed {
		t.Fatalf("errx.KindOf(wrapped) = (%v, %v)", kind, ok)
	}
	if status := errx.HTTPStatusOf(wrapped); status != http.StatusPreconditionFailed {
		t.Fatalf("errx.HTTPStatusOf(wrapped) = %d, want 412", status)
	}

	// Original *deskkit.Error and underlying cause remain intact.
	var gotDesk *Error
	if !errors.As(wrapped, &gotDesk) || gotDesk != deskErr {
		t.Fatalf("errors.As for *deskkit.Error broken: %+v", gotDesk)
	}
	if !errors.Is(wrapped, rootCause) {
		t.Fatal("errors.Is(wrapped, rootCause) broken")
	}

	// Nested chain: codeless/empty outer *deskkit.Error wrapping coded *errx.Error terminates cleanly without loops.
	innerErrx := errx.Conflict("stale_rev", "Ревизия устарела", rootCause)
	outerEmpty := BadRequest("", innerErrx)
	chain := fmt.Errorf("apply: %w", outerEmpty)
	if code := errx.CodeOf(chain); code != "stale_rev" {
		t.Fatalf("errx.CodeOf(nested) = %q, want stale_rev", code)
	}
	if msg, ok := errx.PublicMessage(chain); !ok || msg != "Ревизия устарела" {
		t.Fatalf("errx.PublicMessage(nested) = (%q, %v)", msg, ok)
	}
	if kind, ok := errx.KindOf(chain); !ok || kind != errx.KindBadRequest {
		t.Fatalf("errx.KindOf(nested) = (%v, %v), want KindBadRequest", kind, ok)
	}

	// Codeless, detail-less, cause-less *deskkit.Error must terminate cleanly without loops.
	bare := BadRequest("")
	if code := errx.CodeOf(bare); code != "" {
		t.Fatalf("errx.CodeOf(bare) = %q, want empty", code)
	}
	if msg, ok := errx.PublicMessage(bare); ok || msg != "" {
		t.Fatalf("errx.PublicMessage(bare) = (%q, %v), want empty/false", msg, ok)
	}

	// Non-matching As target returns false cleanly.
	var nilDesk *Error
	if nilDesk.As(&xe) {
		t.Fatal("nil *Error.As must return false")
	}
	var otherTarget *Problem
	if deskErr.As(&otherTarget) {
		t.Fatal("As must return false for non-*errx.Error target")
	}
	if deskErr.As((*errx.Error)(nil)) {
		t.Fatal("As must return false for nil pointer-to-pointer or wrong type")
	}
}

func TestPublicMessageAndFailClosedInternal(t *testing.T) {
	t.Parallel()

	rawCause := errors.New("pq: relation \"secret_tokens\" does not exist")
	safeDesk := NotFound("  Задача не найдена  ", rawCause)
	safeErrx := errx.Forbidden("acl_denied", "  Доступ запрещён  ", rawCause)

	var nilDesk *Error
	var nilErrx *errx.Error

	cases := []struct {
		name    string
		err     error
		wantMsg string
		wantOK  bool
	}{
		{"nil", nil, "", false},
		{"typed_nil_desk", nilDesk, "", false},
		{"typed_nil_errx", nilErrx, "", false},
		{"plain_error", rawCause, "", false},
		{"desk_non_internal", safeDesk, "Задача не найдена", true},
		{"desk_non_internal_wrapped", fmt.Errorf("fetch: %w", safeDesk), "Задача не найдена", true},
		{"desk_internal_fail_closed", Internal("sql syntax error", rawCause).WithCode("db_err"), "", false},
		{"desk_internal_wrapped_fail_closed", fmt.Errorf("op: %w", Internal("secret", safeDesk)), "", false},
		{"desk_internal_wrapping_errx_fail_closed", Internal("secret", safeErrx), "", false},
		{"desk_internal_wrapping_problem_fail_closed", Internal("secret", Stale), "", false},
		{"desk_status_500_fail_closed", StatusError(http.StatusInternalServerError, "secret 500"), "", false},
		{"desk_zero_value_fail_closed", &Error{Detail: "unclassified detail"}, "", false},
		{"desk_status_429_public", StatusError(http.StatusTooManyRequests, "  Слишком много запросов  "), "Слишком много запросов", true},
		{"desk_empty_detail_raw_cause", BadRequest("", rawCause), "", false},
		{"desk_empty_detail_inner_problem", BadRequest("", Stale), Stale.Error(), true},
		{"desk_empty_detail_inner_errx", BadRequest("", safeErrx), "Доступ запрещён", true},
		{"problem_stale", fmt.Errorf("save: %w", Stale), Stale.Error(), true},
		{"problem_missing_confirmation", MissingConfirmation, MissingConfirmation.Error(), true},
		{"problem_whitespace_only", Problem("   "), "", false},
		{"errx_non_internal", fmt.Errorf("check: %w", safeErrx), "Доступ запрещён", true},
		{"errx_internal_without_public_fail_closed", errx.Internal("db_panic", "", safeDesk), "", false},
		{"errx_internal_with_explicit_public", errx.Internal("ro_mode", "Только для чтения", rawCause), "Только для чтения", true},
		{"errx_outer_precedence_over_inner_desk", errx.Conflict("c", "Внешнее сообщение", safeDesk), "Внешнее сообщение", true},
		{"desk_outer_precedence_over_inner_errx", Conflict("Внешний конфликт", safeErrx), "Внешний конфликт", true},
		{"joined_errors", errors.Join(rawCause, safeDesk), "Задача не найдена", true},
		{"as_only_wrapper", asOnlyErrxWrapper{target: safeErrx}, "Доступ запрещён", true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			gotMsg, gotOK := PublicMessage(tc.err)
			if gotOK != tc.wantOK || gotMsg != tc.wantMsg {
				t.Fatalf("PublicMessage(%v) = (%q, %v), want (%q, %v)", tc.err, gotMsg, gotOK, tc.wantMsg, tc.wantOK)
			}
		})
	}

	// Verify errx.PublicMessage also fails closed for deskkit.Internal even with detail and inner public error.
	internalDesk := Internal("secret sql dump", safeErrx).WithCode("db_failure")
	if msg, ok := errx.PublicMessage(internalDesk); ok || msg != "" {
		t.Fatalf("errx.PublicMessage(deskkit.Internal) leaked (%q, %v), want (\"\", false)", msg, ok)
	}
	if code := errx.CodeOf(internalDesk); code != "db_failure" {
		t.Fatalf("errx.CodeOf(deskkit.Internal) = %q, want db_failure", code)
	}
	if kind, ok := errx.KindOf(internalDesk); !ok || kind != errx.KindInternal {
		t.Fatalf("errx.KindOf(deskkit.Internal) = (%v, %v), want (KindInternal, true)", kind, ok)
	}

	// Explicit Status: 500 overrides Kind and stays fail-closed across both helpers.
	override500 := &Error{Kind: KindNotFound, Status: http.StatusInternalServerError, Detail: "secret", Err: safeErrx}
	if msg, ok := PublicMessage(override500); ok || msg != "" {
		t.Fatalf("PublicMessage(Status:500 override) leaked (%q, %v)", msg, ok)
	}
	if msg, ok := errx.PublicMessage(override500); ok || msg != "" {
		t.Fatalf("errx.PublicMessage(Status:500 override) leaked (%q, %v)", msg, ok)
	}
}

func TestParamsWithParamsAndErrxInteroperability(t *testing.T) {
	t.Parallel()

	var nilDesk *Error
	if nilDesk.WithParams(map[string]string{"task": "VRN-1"}) != nil {
		t.Fatal("nil *Error.WithParams must return nil")
	}

	cause := errors.New("pgx: no rows")
	orig := NotFound("Задача не найдена", cause).WithCode("desk.error.not_found")
	input := map[string]string{" task ": "VRN-1415", "": "skip", "   ": "skip"}
	p1 := orig.WithParams(input)
	input[" task "] = "mutated"

	if orig.Params != nil {
		t.Fatalf("WithParams mutated original error: %v", orig.Params)
	}
	wantOne := map[string]string{"task": "VRN-1415"}
	if !maps.Equal(p1.Params, wantOne) {
		t.Fatalf("WithParams = %v, want %v", p1.Params, wantOne)
	}

	p2 := p1.WithParams(map[string]string{"task": "VRN-2", "branch": "main"})
	if !maps.Equal(p1.Params, wantOne) {
		t.Fatalf("second WithParams mutated base error: %v", p1.Params)
	}
	wantTwo := map[string]string{"task": "VRN-2", "branch": "main"}
	if !maps.Equal(p2.Params, wantTwo) {
		t.Fatalf("merged Params = %v, want %v", p2.Params, wantTwo)
	}

	// WithCode must clone Params to avoid aliasing.
	reCoded := p1.WithCode("desk.error.other")
	reCoded.Params["task"] = "changed"
	if p1.Params["task"] != "VRN-1415" {
		t.Fatal("WithCode must isolate Params map from original")
	}

	// errx.ParamsOf works through *deskkit.Error and %w chains.
	wrappedDesk := fmt.Errorf("load task: %w", p2)
	gotParams := errx.ParamsOf(wrappedDesk)
	if !maps.Equal(gotParams, wantTwo) {
		t.Fatalf("errx.ParamsOf(wrappedDesk) = %v, want %v", gotParams, wantTwo)
	}
	gotParams["branch"] = "mutated"
	if p2.Params["branch"] != "main" {
		t.Fatal("errx.ParamsOf must return a defensive copy")
	}

	// Round-trip FromErrx <-> AsErrx preserves Params without aliasing.
	xe := errx.Conflict("desk.error.stale_snapshot", "Снимок устарел", cause).WithParams(map[string]string{"rev": "42"})
	de := FromErrx(xe)
	if de == nil || !maps.Equal(de.Params, map[string]string{"rev": "42"}) {
		t.Fatalf("FromErrx did not preserve Params: %+v", de)
	}
	de.Params["rev"] = "99"
	if xe.Params["rev"] != "42" {
		t.Fatal("FromErrx must clone Params from *errx.Error")
	}
	back := de.AsErrx()
	if back == nil || !maps.Equal(back.Params, map[string]string{"rev": "99"}) {
		t.Fatalf("AsErrx did not preserve Params: %+v", back)
	}
	back.Params["rev"] = "100"
	if de.Params["rev"] != "99" {
		t.Fatal("AsErrx must clone Params from *deskkit.Error")
	}

	// FromErrx on As-only wrapper preserves Params.
	asOnly := asOnlyErrxWrapper{target: xe}
	if fromAs := FromErrx(asOnly); fromAs == nil || !maps.Equal(fromAs.Params, map[string]string{"rev": "42"}) {
		t.Fatalf("FromErrx(asOnly) did not preserve Params: %+v", fromAs)
	}

	// Non-internal deskkit wrapper without Params falls through to inner *errx.Error Params.
	outerDesk := BadRequest("", xe)
	if !maps.Equal(errx.ParamsOf(outerDesk), map[string]string{"rev": "42"}) {
		t.Fatalf("errx.ParamsOf(outerDesk) = %v, want inner params", errx.ParamsOf(outerDesk))
	}

	// Internal deskkit error without own Params fails closed for errx.ParamsOf.
	if got := errx.ParamsOf(Internal("secret sql", xe).WithCode("db_err")); got != nil {
		t.Fatalf("errx.ParamsOf(deskkit.Internal without params) = %v, want nil", got)
	}

	// Internal deskkit error with explicit own Params keeps Public fail-closed while preserving Params.
	internalWithParams := Internal("secret sql", cause).WithCode("db_err").WithParams(map[string]string{"op": "sync"})
	if msg, ok := errx.PublicMessage(internalWithParams); ok || msg != "" {
		t.Fatalf("errx.PublicMessage(internalWithParams) leaked (%q, %v)", msg, ok)
	}
	if !maps.Equal(errx.ParamsOf(internalWithParams), map[string]string{"op": "sync"}) {
		t.Fatalf("errx.ParamsOf(internalWithParams) = %v", errx.ParamsOf(internalWithParams))
	}
}
