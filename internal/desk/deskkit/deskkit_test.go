package deskkit

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestPrincipalContextAndActor(t *testing.T) {
	ctx := context.Background()
	for _, empty := range []context.Context{nil, ctx, WithPrincipal(ctx, Principal{ID: "operator"})} {
		if p := PrincipalFromContext(empty); p.Role != RoleUnknown || p.ID != "unknown" || p.IsOperator() || p.IsAgent() || p.IsConnector() {
			t.Fatalf("unverified principal: %+v", p)
		}
	}
	for role, actor := range map[PrincipalRole]string{RoleAgent: "agent", RoleOperator: "developer", RoleConnector: "connector", RoleUnknown: "unknown"} {
		want := Principal{Role: role, ID: "caller"}
		got := PrincipalFromContext(WithPrincipal(ctx, want))
		if got != want || got.IsOperator() != (role == RoleOperator) || got.IsAgent() != (role == RoleAgent) || got.IsConnector() != (role == RoleConnector) || got.CommandActor() != actor {
			t.Fatalf("%s principal: %+v, actor %q", role, got, got.CommandActor())
		}
	}
	if NormalizeCommandActor("  AgEnT ") != "agent" || NormalizeCommandActor(" ") != "developer" {
		t.Fatal("command identity compatibility")
	}
}

func TestMapAPIError(t *testing.T) {
	if MapAPIError(nil) != nil {
		t.Fatal("nil error unexpectedly mapped")
	}
	existing := huma.Error404NotFound("file missing")
	if got := MapAPIError(fmt.Errorf("wrapped: %w", existing)); got != existing {
		t.Fatalf("existing Huma error replaced: %v", got)
	}
	for _, tc := range []struct {
		err    error
		status int
		detail string
	}{
		{Stale, http.StatusConflict, Stale.Error()},
		{pgx.ErrNoRows, http.StatusConflict, Stale.Error()},
		{MissingConfirmation, http.StatusUnprocessableEntity, MissingConfirmation.Error()},
		{ErrTaintBlocked, http.StatusForbidden, "wrapped: " + ErrTaintBlocked.Error()},
		{Problem("invalid task"), http.StatusBadRequest, "invalid task"},
		{BadRequest("bad input"), http.StatusBadRequest, "bad input"},
		{Unauthorized("need auth"), http.StatusUnauthorized, "need auth"},
		{Forbidden("no permission"), http.StatusForbidden, "no permission"},
		{NotFound("missing entity"), http.StatusNotFound, "missing entity"},
		{Conflict("already exists"), http.StatusConflict, "already exists"},
		{PreconditionFailed("stale etag"), http.StatusPreconditionFailed, "stale etag"},
		{UnprocessableEntity("cannot process"), http.StatusUnprocessableEntity, "cannot process"},
		{NotImplemented("not configured"), http.StatusNotImplemented, "not configured"},
		{BadGateway("upstream down"), http.StatusBadGateway, "upstream down"},
		{ServiceUnavailable("db offline"), http.StatusServiceUnavailable, "db offline"},
		{StatusError(http.StatusTooManyRequests, "slow down"), http.StatusTooManyRequests, "slow down"},
		{Internal("secret failure", errors.New("sql boom")), http.StatusInternalServerError, "secret failure"},
		{errors.New("internal data"), http.StatusInternalServerError, InternalAPIErrorMessage},
	} {
		t.Run(http.StatusText(tc.status), func(t *testing.T) {
			err := MapAPIError(fmt.Errorf("wrapped: %w", tc.err))
			var got huma.StatusError
			if !errors.As(err, &got) || got.GetStatus() != tc.status || got.Error() != tc.detail {
				t.Fatalf("mapping %T: got %v, want %d %q", tc.err, err, tc.status, tc.detail)
			}
		})
	}
}

func TestMapAPIErrorLogsInternalCauseDetail(t *testing.T) {
	var buf bytes.Buffer
	origOut := log.Writer()
	origFlags := log.Flags()
	log.SetOutput(&buf)
	log.SetFlags(0)
	defer func() {
		log.SetOutput(origOut)
		log.SetFlags(origFlags)
	}()

	_ = ToHumaError(errors.New("disk quota exceeded on /var/pg"))
	_ = ToHumaError(Internal("", errors.New("wrapped root cause")))
	logged := buf.String()
	if !strings.Contains(logged, "disk quota exceeded on /var/pg") {
		t.Fatalf("500 log missing raw error detail: %q", logged)
	}
	if !strings.Contains(logged, "wrapped root cause") {
		t.Fatalf("500 log missing wrapped cause: %q", logged)
	}
}

func TestMapAPIErrorTimeouts(t *testing.T) {
	var buf bytes.Buffer
	origOut := log.Writer()
	origFlags := log.Flags()
	log.SetOutput(&buf)
	log.SetFlags(0)
	defer func() {
		log.SetOutput(origOut)
		log.SetFlags(origFlags)
	}()

	for _, tc := range []struct {
		name       string
		err        error
		wantStatus int
		wantDetail string
		wantLog    string
	}{
		{
			name: "pg_statement_timeout_57014",
			err: fmt.Errorf("load state: %w", &pgconn.PgError{
				Code:    "57014",
				Message: "canceling statement due to statement timeout",
			}),
			wantStatus: http.StatusServiceUnavailable,
			wantDetail: DBTimeoutAPIErrorMessage,
			wantLog:    "canceling statement due to statement timeout",
		},
		{
			name:       "context_deadline_exceeded",
			err:        fmt.Errorf("acquire pool conn: %w", context.DeadlineExceeded),
			wantStatus: http.StatusGatewayTimeout,
			wantDetail: GatewayTimeoutAPIErrorMessage,
			wantLog:    context.DeadlineExceeded.Error(),
		},
		{
			name: "other_pg_error_stays_500",
			err: fmt.Errorf("insert row: %w", &pgconn.PgError{
				Code:    "23505",
				Message: "duplicate key value violates unique constraint",
			}),
			wantStatus: http.StatusInternalServerError,
			wantDetail: InternalAPIErrorMessage,
			wantLog:    "duplicate key value violates unique constraint",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			buf.Reset()
			err := MapAPIError(tc.err)
			var got huma.StatusError
			if !errors.As(err, &got) || got.GetStatus() != tc.wantStatus || got.Error() != tc.wantDetail {
				t.Fatalf("MapAPIError(%v): got %v, want %d %q", tc.err, err, tc.wantStatus, tc.wantDetail)
			}
			if strings.Contains(got.Error(), tc.wantLog) {
				t.Fatalf("HTTP detail leaked internal cause: %q", got.Error())
			}
			if !strings.Contains(buf.String(), tc.wantLog) {
				t.Fatalf("log missing root cause %q: %q", tc.wantLog, buf.String())
			}
		})
	}
}

func TestStructuredErrorUnwrap(t *testing.T) {
	cause := errors.New("root cause")
	err := Conflict("conflict detail", cause)
	if !errors.Is(err, cause) {
		t.Fatal("expected Error.Unwrap to expose wrapped cause")
	}
	if err.HTTPStatus() != http.StatusConflict || err.Error() != "conflict detail" {
		t.Fatalf("unexpected Error metadata: status=%d msg=%q", err.HTTPStatus(), err.Error())
	}
}

func TestWriteJSON(t *testing.T) {
	w := httptest.NewRecorder()
	WriteJSON(w, http.StatusCreated, map[string]string{"ok": "yes"})
	if w.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201", w.Code)
	}
	if ct := w.Header().Get("Content-Type"); ct != "application/json; charset=utf-8" {
		t.Fatalf("Content-Type = %q, want application/json; charset=utf-8", ct)
	}
	if strings.TrimSpace(w.Body.String()) != `{"ok":"yes"}` {
		t.Fatalf("body = %q", w.Body.String())
	}
}

func TestWriteSecurityError(t *testing.T) {
	for _, path := range []string{"/api/action", "/index.html"} {
		w := httptest.NewRecorder()
		WriteSecurityError(w, httptest.NewRequest(http.MethodGet, path, nil), http.StatusForbidden, "no access")
		if w.Code != http.StatusForbidden {
			t.Fatalf("%s status %d", path, w.Code)
		}
		ct := w.Header().Get("Content-Type")
		if path == "/api/action" {
			var body struct {
				Title, Detail string
				Status        int
			}
			if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || ct != "application/problem+json" || body.Title != "Forbidden" || body.Detail != "no access" || body.Status != w.Code {
				t.Fatalf("%s: %s %s", path, ct, w.Body)
			}
		} else if !strings.HasPrefix(ct, "text/plain") || w.Body.String() != "no access\n" {
			t.Fatalf("%s: %s %s", path, ct, w.Body)
		}
	}
}

func TestStreamEventPrivacy(t *testing.T) {
	raw, err := json.Marshal(StreamEvent{Rev: 2, Kind: "review", Private: true, Request: 3, TS: "now"})
	if err != nil || string(raw) != "{\"rev\":2,\"kind\":\"review\",\"request\":3,\"ts\":\"now\"}" {
		t.Fatalf("event: %s, %v", raw, err)
	}
}
