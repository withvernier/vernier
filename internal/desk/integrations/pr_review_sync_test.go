package integrations

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"vernier/internal/desk/deskkit"
	"vernier/internal/gitcheck"
)

func requirePRStatus(t *testing.T, err error, code int) {
	t.Helper()
	var status huma.StatusError
	if !errors.As(err, &status) || status.GetStatus() != code {
		t.Fatalf("want HTTP %d, got %v", code, err)
	}
}

func TestPRRejectsBeforeResolvingCredentials(t *testing.T) {
	adapter := PullRequests{Connect: func(context.Context, string, string) (*gitcheck.PRProviderClient, gitcheck.PRAPIRemoteInfo, error) {
		t.Fatal("credentials requested before role, A4 or payload check")
		return nil, gitcheck.PRAPIRemoteInfo{}, nil
	}}
	for _, role := range []deskkit.PrincipalRole{deskkit.RoleAgent, deskkit.RoleConnector, deskkit.RoleUnknown} {
		ctx := deskkit.WithPrincipal(t.Context(), deskkit.Principal{Role: role})
		_, err := adapter.Status(ctx, &PrRemoteStatusInput{Number: "42"})
		requirePRStatus(t, err, http.StatusForbidden)
		_, err = adapter.Create(ctx, []byte(`{"confirm_l4":true}`))
		requirePRStatus(t, err, http.StatusForbidden)
		_, err = adapter.ImportComments(ctx, []byte(`{"pr_number":42}`))
		requirePRStatus(t, err, http.StatusForbidden)
	}
	ctx := deskkit.WithPrincipal(t.Context(), deskkit.Principal{Role: deskkit.RoleOperator})
	for _, body := range []string{`{}`, `{"confirm_l4":true,"unknown":true}`, `{"confirm_l4":true} {}`} {
		_, err := adapter.Create(ctx, []byte(body))
		requirePRStatus(t, err, http.StatusBadRequest)
	}
	_, err := adapter.ImportComments(ctx, []byte(`{"pr_number":-1}`))
	requirePRStatus(t, err, http.StatusBadRequest)
	_, err = adapter.Status(ctx, &PrRemoteStatusInput{PRNumber: "oops"})
	requirePRStatus(t, err, http.StatusBadRequest)
}

func TestPRWithoutOperatorToken(t *testing.T) {
	adapter := PullRequests{Connect: func(context.Context, string, string) (*gitcheck.PRProviderClient, gitcheck.PRAPIRemoteInfo, error) {
		return nil, gitcheck.PRAPIRemoteInfo{Provider: "github"}, nil
	}}
	ctx := deskkit.WithPrincipal(t.Context(), deskkit.Principal{Role: deskkit.RoleOperator})
	status, err := adapter.Status(ctx, &PrRemoteStatusInput{Number: "42"})
	if err != nil || status.Number != 42 || status.TokenConfigured || status.State != "unknown" || status.CIStatus != "unknown" || status.Provider != "github" {
		t.Fatalf("unexpected status %+v, %v", status, err)
	}
	_, err = adapter.Create(ctx, []byte(`{"confirm_l4":true}`))
	requirePRStatus(t, err, http.StatusPreconditionFailed)
	_, err = adapter.ImportComments(ctx, []byte(`{"pr_number":42}`))
	requirePRStatus(t, err, http.StatusPreconditionFailed)
}
