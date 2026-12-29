package errx

import (
	"errors"
	"fmt"
	"maps"
	"net/http"
	"testing"
)

func TestKindHTTPStatusAndString(t *testing.T) {
	t.Parallel()

	cases := []struct {
		kind   Kind
		status int
		name   string
	}{
		{KindInternal, http.StatusInternalServerError, "internal"},
		{KindBadRequest, http.StatusBadRequest, "bad_request"},
		{KindUnauthorized, http.StatusUnauthorized, "unauthorized"},
		{KindForbidden, http.StatusForbidden, "forbidden"},
		{KindNotFound, http.StatusNotFound, "not_found"},
		{KindConflict, http.StatusConflict, "conflict"},
		{KindPreconditionFailed, http.StatusPreconditionFailed, "precondition_failed"},
		{KindUnprocessableEntity, http.StatusUnprocessableEntity, "unprocessable_entity"},
		{KindNotImplemented, http.StatusNotImplemented, "not_implemented"},
		{KindBadGateway, http.StatusBadGateway, "bad_gateway"},
		{KindServiceUnavailable, http.StatusServiceUnavailable, "service_unavailable"},
		{Kind(999), http.StatusInternalServerError, "internal"},
	}

	for _, tc := range cases {
		if got := tc.kind.HTTPStatus(); got != tc.status {
			t.Errorf("Kind(%d).HTTPStatus() = %d, want %d", tc.kind, got, tc.status)
		}
		if got := tc.kind.String(); got != tc.name {
			t.Errorf("Kind(%d).String() = %q, want %q", tc.kind, got, tc.name)
		}
	}
}

func TestConstructorsAndShortcuts(t *testing.T) {
	t.Parallel()

	cause1 := errors.New("root cause 1")
	cause2 := errors.New("root cause 2")

	base := New(KindConflict, " rev_conflict ", " Карточка изменилась ")
	if base.Kind != KindConflict || base.Code != "rev_conflict" || base.Public != "Карточка изменилась" || base.Cause != nil {
		t.Fatalf("unexpected New result: %+v", base)
	}
	if base.HTTPStatus() != http.StatusConflict {
		t.Fatalf("New HTTPStatus = %d, want %d", base.HTTPStatus(), http.StatusConflict)
	}

	wrapped := Wrap(KindNotFound, "task_missing", "Задача не найдена", cause1)
	if wrapped.Kind != KindNotFound || wrapped.Code != "task_missing" || wrapped.Public != "Задача не найдена" || !errors.Is(wrapped, cause1) {
		t.Fatalf("unexpected Wrap result: %+v", wrapped)
	}

	shortcuts := []struct {
		name string
		fn   func(code, public string, cause ...error) *Error
		kind Kind
	}{
		{"BadRequest", BadRequest, KindBadRequest},
		{"Unauthorized", Unauthorized, KindUnauthorized},
		{"Forbidden", Forbidden, KindForbidden},
		{"NotFound", NotFound, KindNotFound},
		{"Conflict", Conflict, KindConflict},
		{"PreconditionFailed", PreconditionFailed, KindPreconditionFailed},
		{"UnprocessableEntity", UnprocessableEntity, KindUnprocessableEntity},
		{"Internal", Internal, KindInternal},
		{"NotImplemented", NotImplemented, KindNotImplemented},
		{"BadGateway", BadGateway, KindBadGateway},
		{"Unavailable", Unavailable, KindServiceUnavailable},
	}

	for _, tc := range shortcuts {
		e0 := tc.fn("code_"+tc.name, "msg "+tc.name)
		if e0.Kind != tc.kind || e0.Code != "code_"+tc.name || e0.Public != "msg "+tc.name || e0.Cause != nil {
			t.Errorf("%s() without cause = %+v", tc.name, e0)
		}
		eNil := tc.fn("code_"+tc.name, "msg "+tc.name, nil, nil)
		if eNil.Cause != nil {
			t.Errorf("%s() with nil causes had non-nil Cause: %v", tc.name, eNil.Cause)
		}
		e1 := tc.fn("code_"+tc.name, "msg "+tc.name, cause1)
		if !errors.Is(e1, cause1) || e1.Unwrap() != cause1 {
			t.Errorf("%s() single cause unwrap mismatch", tc.name)
		}
		e2 := tc.fn("code_"+tc.name, "msg "+tc.name, nil, cause1, cause2)
		if !errors.Is(e2, cause1) || !errors.Is(e2, cause2) {
			t.Errorf("%s() joined causes missing cause1/cause2", tc.name)
		}
	}
}

func TestErrorStringFormattingAndNilSafety(t *testing.T) {
	t.Parallel()

	var nilErr *Error
	if nilErr.Error() != "" {
		t.Fatalf("nil *Error.Error() = %q, want empty", nilErr.Error())
	}
	if nilErr.Unwrap() != nil {
		t.Fatalf("nil *Error.Unwrap() = %v, want nil", nilErr.Unwrap())
	}
	if nilErr.HTTPStatus() != http.StatusOK {
		t.Fatalf("nil *Error.HTTPStatus() = %d, want 200", nilErr.HTTPStatus())
	}
	if nilErr.Is(NotFound("x", "y")) {
		t.Fatal("nil *Error.Is should be false")
	}

	cause := errors.New("sql: no rows")
	cases := []struct {
		name string
		err  *Error
		want string
	}{
		{"all_fields", &Error{Kind: KindNotFound, Code: "task_not_found", Public: "Задача не найдена", Cause: cause}, "task_not_found: Задача не найдена: sql: no rows"},
		{"code_and_public", &Error{Kind: KindNotFound, Code: "task_not_found", Public: "Задача не найдена"}, "task_not_found: Задача не найдена"},
		{"code_and_cause", &Error{Kind: KindInternal, Code: "db_error", Cause: cause}, "db_error: sql: no rows"},
		{"public_and_cause", &Error{Kind: KindBadRequest, Public: "Неверный запрос", Cause: cause}, "Неверный запрос: sql: no rows"},
		{"public_only", &Error{Kind: KindBadRequest, Public: "Неверный запрос"}, "Неверный запрос"},
		{"cause_only", &Error{Kind: KindInternal, Cause: cause}, "sql: no rows"},
		{"code_only", &Error{Kind: KindForbidden, Code: "acl_denied"}, "acl_denied"},
		{"empty_fields", &Error{Kind: KindForbidden}, http.StatusText(http.StatusForbidden)},
	}
	for _, tc := range cases {
		if got := tc.err.Error(); got != tc.want {
			t.Errorf("%s: Error() = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestWrapSentinelAndErrorsIs(t *testing.T) {
	t.Parallel()

	sentinel := NotFound("task_not_found", "Задача не найдена")
	otherSentinel := NotFound("run_not_found", "Запуск не найден")
	codeless1 := NotFound("", "Без кода 1")
	codeless2 := NotFound("", "Без кода 2")
	dbCause := errors.New("pgx: no rows in result set")

	wrapped := WrapSentinel(sentinel, dbCause)
	if sentinel.Cause != nil {
		t.Fatal("WrapSentinel must not mutate sentinel")
	}
	if !errors.Is(wrapped, sentinel) {
		t.Fatal("wrapped error must match sentinel via Code")
	}
	if !errors.Is(wrapped, dbCause) {
		t.Fatal("wrapped error must match underlying cause via Unwrap")
	}
	if errors.Is(wrapped, otherSentinel) {
		t.Fatal("wrapped error must not match sentinel with different Code")
	}

	// Matching across %w chains.
	chain := fmt.Errorf("load task VRN-1410: %w", wrapped)
	if !errors.Is(chain, sentinel) {
		t.Fatal("fmt.Errorf %w chain must match sentinel")
	}
	if !errors.Is(chain, dbCause) {
		t.Fatal("fmt.Errorf %w chain must match underlying cause")
	}

	// Codeless *Error matches only by pointer identity.
	if !errors.Is(codeless1, codeless1) {
		t.Fatal("codeless error must match itself by pointer identity")
	}
	if errors.Is(codeless1, codeless2) {
		t.Fatal("distinct codeless errors must not match each other")
	}
	if errors.Is(wrapped, codeless1) || errors.Is(codeless1, wrapped) {
		t.Fatal("codeless error must not match coded error")
	}
	if sentinel.Is(nil) || sentinel.Is(errors.New("plain")) {
		t.Fatal("Is must return false for nil or non-*Error target")
	}

	// Nil-safe WrapSentinel edge cases.
	if got := WrapSentinel(nil, nil); got != nil {
		t.Fatalf("WrapSentinel(nil, nil) = %v, want nil", got)
	}
	nilSentinelWrap := WrapSentinel(nil, dbCause)
	if nilSentinelWrap == nil || nilSentinelWrap.Kind != KindInternal || !errors.Is(nilSentinelWrap, dbCause) {
		t.Fatalf("WrapSentinel(nil, cause) = %+v", nilSentinelWrap)
	}
	if got := WrapSentinel(sentinel, nil); !errors.Is(got, sentinel) || got.Cause != nil {
		t.Fatalf("WrapSentinel(sentinel, nil) = %+v", got)
	}

	// Typed nil in error interface.
	var typedNil *Error
	var errIface error = typedNil
	if errors.Is(errIface, sentinel) {
		t.Fatal("typed nil *Error must not match sentinel")
	}
	if sentinel.Is(errIface) {
		t.Fatal("sentinel must not match typed nil *Error")
	}
}

func TestErrorsAsThroughChains(t *testing.T) {
	t.Parallel()

	inner := Conflict("stale_rev", "Ревизия устарела", errors.New("rev 10 != 11"))
	wrapped := fmt.Errorf("apply decision: %w", inner)

	var got *Error
	if !errors.As(wrapped, &got) {
		t.Fatal("errors.As failed to extract *Error")
	}
	if got != inner {
		t.Fatalf("errors.As extracted %+v, want %+v", got, inner)
	}

	joined := errors.Join(errors.New("first"), wrapped)
	var fromJoin *Error
	if !errors.As(joined, &fromJoin) || fromJoin != inner {
		t.Fatalf("errors.As on joined error got %+v, want %+v", fromJoin, inner)
	}
}

func TestPublicMessage(t *testing.T) {
	t.Parallel()

	if msg, ok := PublicMessage(nil); ok || msg != "" {
		t.Fatalf("PublicMessage(nil) = (%q, %v), want (\"\", false)", msg, ok)
	}
	var typedNil *Error
	if msg, ok := PublicMessage(typedNil); ok || msg != "" {
		t.Fatalf("PublicMessage(typedNil) = (%q, %v), want (\"\", false)", msg, ok)
	}
	if msg, ok := PublicMessage(errors.New("pq: secret table missing")); ok || msg != "" {
		t.Fatalf("PublicMessage(plain) = (%q, %v), want (\"\", false)", msg, ok)
	}

	domainErr := fmt.Errorf("handle request: %w", Forbidden("acl_denied", "  Недостаточно прав  ", errors.New("role=agent")))
	if msg, ok := PublicMessage(domainErr); !ok || msg != "Недостаточно прав" {
		t.Fatalf("PublicMessage(domainErr) = (%q, %v), want (\"Недостаточно прав\", true)", msg, ok)
	}

	// Internal error without Public fails closed even if cause has a Public message.
	internalFailClosed := Internal("db_panic", "", domainErr)
	if msg, ok := PublicMessage(internalFailClosed); ok || msg != "" {
		t.Fatalf("PublicMessage(internalFailClosed) = (%q, %v), want (\"\", false)", msg, ok)
	}

	// Internal error with explicit Public message is allowed.
	internalExplicit := Internal("storage_readonly", "Хранилище временно только для чтения", errors.New("ro fs"))
	if msg, ok := PublicMessage(internalExplicit); !ok || msg != "Хранилище временно только для чтения" {
		t.Fatalf("PublicMessage(internalExplicit) = (%q, %v)", msg, ok)
	}

	// Non-internal wrapper with empty Public falls through to inner *Error Public message.
	outerEmpty := Conflict("merge_conflict", "", domainErr)
	if msg, ok := PublicMessage(outerEmpty); !ok || msg != "Недостаточно прав" {
		t.Fatalf("PublicMessage(outerEmpty) = (%q, %v), want inner public message", msg, ok)
	}

	// Non-internal error with empty Public and plain cause fails closed.
	emptyWithPlain := BadRequest("bad_input", "", errors.New("strconv.Atoi: invalid syntax"))
	if msg, ok := PublicMessage(emptyWithPlain); ok || msg != "" {
		t.Fatalf("PublicMessage(emptyWithPlain) = (%q, %v), want (\"\", false)", msg, ok)
	}
}

func TestCodeOfKindOfAndHTTPStatusOf(t *testing.T) {
	t.Parallel()

	var typedNil *Error

	if got := CodeOf(nil); got != "" {
		t.Fatalf("CodeOf(nil) = %q, want empty", got)
	}
	if got := CodeOf(typedNil); got != "" {
		t.Fatalf("CodeOf(typedNil) = %q, want empty", got)
	}
	if got := CodeOf(errors.New("plain")); got != "" {
		t.Fatalf("CodeOf(plain) = %q, want empty", got)
	}

	inner := PreconditionFailed("dirty_worktree", "Есть незакоммиченные изменения")
	outerCodeless := Conflict("", "Конфликт", inner)
	outerCoded := BadRequest("outer_code", "Внешняя ошибка", inner)

	if got := CodeOf(fmt.Errorf("wrap: %w", inner)); got != "dirty_worktree" {
		t.Fatalf("CodeOf(wrapped inner) = %q, want dirty_worktree", got)
	}
	if got := CodeOf(outerCodeless); got != "dirty_worktree" {
		t.Fatalf("CodeOf(outerCodeless) = %q, want dirty_worktree", got)
	}
	if got := CodeOf(outerCoded); got != "outer_code" {
		t.Fatalf("CodeOf(outerCoded) = %q, want outer_code", got)
	}
	if got := CodeOf(BadRequest("", "без кода", errors.New("plain"))); got != "" {
		t.Fatalf("CodeOf(codeless) = %q, want empty", got)
	}

	if k, ok := KindOf(nil); ok || k != KindInternal {
		t.Fatalf("KindOf(nil) = (%v, %v), want (KindInternal, false)", k, ok)
	}
	if k, ok := KindOf(typedNil); ok || k != KindInternal {
		t.Fatalf("KindOf(typedNil) = (%v, %v), want (KindInternal, false)", k, ok)
	}
	if k, ok := KindOf(errors.New("plain")); ok || k != KindInternal {
		t.Fatalf("KindOf(plain) = (%v, %v), want (KindInternal, false)", k, ok)
	}
	if k, ok := KindOf(Internal("db_down", "")); !ok || k != KindInternal {
		t.Fatalf("KindOf(Internal) = (%v, %v), want (KindInternal, true)", k, ok)
	}
	if k, ok := KindOf(fmt.Errorf("wrap: %w", Unavailable("upstream", "Сервис недоступен"))); !ok || k != KindServiceUnavailable {
		t.Fatalf("KindOf(Unavailable) = (%v, %v), want (KindServiceUnavailable, true)", k, ok)
	}

	if got := HTTPStatusOf(nil); got != http.StatusOK {
		t.Fatalf("HTTPStatusOf(nil) = %d, want 200", got)
	}
	if got := HTTPStatusOf(typedNil); got != http.StatusInternalServerError {
		t.Fatalf("HTTPStatusOf(typedNil) = %d, want 500", got)
	}
	if got := HTTPStatusOf(errors.New("plain")); got != http.StatusInternalServerError {
		t.Fatalf("HTTPStatusOf(plain) = %d, want 500", got)
	}
	if got := HTTPStatusOf(fmt.Errorf("wrap: %w", inner)); got != http.StatusPreconditionFailed {
		t.Fatalf("HTTPStatusOf(inner) = %d, want 412", got)
	}
}

func TestWithParamsAndWrapSentinel(t *testing.T) {
	t.Parallel()

	var nilErr *Error
	if nilErr.WithParams(map[string]string{"task": "VRN-1"}) != nil {
		t.Fatal("nil *Error.WithParams must return nil")
	}

	orig := NotFound("desk.error.not_found", "Задача не найдена")
	input := map[string]string{" task ": "VRN-1415", "   ": "ignored", "": "empty"}
	withOne := orig.WithParams(input)
	input[" task "] = "mutated"

	if orig.Params != nil {
		t.Fatalf("WithParams mutated original error: %v", orig.Params)
	}
	wantOne := map[string]string{"task": "VRN-1415"}
	if !maps.Equal(withOne.Params, wantOne) {
		t.Fatalf("WithParams = %v, want %v", withOne.Params, wantOne)
	}
	if withOne.Error() != "desk.error.not_found: Задача не найдена" {
		t.Fatalf("Error() must remain canonical when Params are set, got %q", withOne.Error())
	}

	merged := withOne.WithParams(map[string]string{"task": "VRN-9999", "branch": "main"})
	if !maps.Equal(withOne.Params, wantOne) {
		t.Fatalf("second WithParams mutated base error: %v", withOne.Params)
	}
	wantMerged := map[string]string{"task": "VRN-9999", "branch": "main"}
	if !maps.Equal(merged.Params, wantMerged) {
		t.Fatalf("merged Params = %v, want %v", merged.Params, wantMerged)
	}

	if got := orig.WithParams(nil).Params; got != nil {
		t.Fatalf("WithParams(nil) on paramless error = %v, want nil", got)
	}
	if got := orig.WithParams(map[string]string{"  ": "x"}).Params; got != nil {
		t.Fatalf("WithParams(blank keys) = %v, want nil", got)
	}
	cloned := withOne.WithParams(nil)
	cloned.Params["task"] = "changed"
	if withOne.Params["task"] != "VRN-1415" {
		t.Fatal("WithParams(nil) must isolate Params map from original")
	}

	cause := errors.New("rev 10 != 11")
	sentinel := Conflict("desk.error.stale_snapshot", "Снимок устарел").WithParams(map[string]string{"entity": "task"})
	wrapped := WrapSentinel(sentinel, cause).WithParams(map[string]string{"rev": "12"})
	if !maps.Equal(sentinel.Params, map[string]string{"entity": "task"}) {
		t.Fatalf("WrapSentinel/WithParams mutated sentinel: %v", sentinel.Params)
	}
	if !errors.Is(wrapped, sentinel) || !errors.Is(wrapped, cause) {
		t.Fatal("wrapped sentinel with Params must preserve Is and Unwrap")
	}
	wantWrapped := map[string]string{"entity": "task", "rev": "12"}
	if !maps.Equal(wrapped.Params, wantWrapped) {
		t.Fatalf("wrapped sentinel Params = %v, want %v", wrapped.Params, wantWrapped)
	}
}

func TestParamsOf(t *testing.T) {
	t.Parallel()

	var typedNil *Error
	if got := ParamsOf(nil); got != nil {
		t.Fatalf("ParamsOf(nil) = %v, want nil", got)
	}
	if got := ParamsOf(typedNil); got != nil {
		t.Fatalf("ParamsOf(typedNil) = %v, want nil", got)
	}
	if got := ParamsOf(errors.New("plain")); got != nil {
		t.Fatalf("ParamsOf(plain) = %v, want nil", got)
	}
	if got := ParamsOf(BadRequest("code", "msg")); got != nil {
		t.Fatalf("ParamsOf(without params) = %v, want nil", got)
	}
	if got := ParamsOf(&Error{Kind: KindBadRequest, Params: map[string]string{"  ": "x"}}); got != nil {
		t.Fatalf("ParamsOf(blank-key params) = %v, want nil", got)
	}

	inner := NotFound("desk.error.not_found", "Задача не найдена").WithParams(map[string]string{"task": "VRN-1415"})
	got := ParamsOf(fmt.Errorf("load: %w", inner))
	if !maps.Equal(got, map[string]string{"task": "VRN-1415"}) {
		t.Fatalf("ParamsOf(wrapped inner) = %v", got)
	}
	got["task"] = "mutated"
	if inner.Params["task"] != "VRN-1415" {
		t.Fatal("ParamsOf must return a defensive copy")
	}

	// Non-internal outer without params falls through to inner params.
	outerEmpty := Conflict("desk.error.conflict", "Конфликт", inner)
	if !maps.Equal(ParamsOf(outerEmpty), map[string]string{"task": "VRN-1415"}) {
		t.Fatalf("ParamsOf(outerEmpty) = %v, want inner params", ParamsOf(outerEmpty))
	}

	// Outer with own params takes precedence over inner params.
	outerWithParams := Conflict("desk.error.stale_snapshot", "Устарело", inner).WithParams(map[string]string{"rev": "42"})
	if !maps.Equal(ParamsOf(outerWithParams), map[string]string{"rev": "42"}) {
		t.Fatalf("ParamsOf(outerWithParams) = %v, want outer params", ParamsOf(outerWithParams))
	}

	// Internal without own params fails closed and does not leak inner params.
	if got := ParamsOf(Internal("db_panic", "", inner)); got != nil {
		t.Fatalf("ParamsOf(Internal without params) = %v, want nil (fail-closed)", got)
	}

	// Internal with explicit own params returns those params.
	internalExplicit := Internal("storage_ro", "Только для чтения", errors.New("ro fs")).WithParams(map[string]string{"store": "pg"})
	if !maps.Equal(ParamsOf(internalExplicit), map[string]string{"store": "pg"}) {
		t.Fatalf("ParamsOf(Internal explicit) = %v", ParamsOf(internalExplicit))
	}

	// Works across errors.Join chains.
	joined := errors.Join(errors.New("first"), fmt.Errorf("second: %w", inner))
	if !maps.Equal(ParamsOf(joined), map[string]string{"task": "VRN-1415"}) {
		t.Fatalf("ParamsOf(joined) = %v", ParamsOf(joined))
	}
}
