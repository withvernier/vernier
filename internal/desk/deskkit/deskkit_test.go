package deskkit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5"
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
