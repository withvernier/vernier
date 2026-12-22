package workspace

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"vernier/internal/desk/deskkit"
	"vernier/internal/gitcheck"
)

func TestWorkspaceRejectsHostActionsInRemoteMode(t *testing.T) {
	var svc Service
	ctx := WithRemoteMode(context.Background(), true)

	for _, action := range []string{"editor", "mac"} {
		_, err := svc.Execute(ctx, ProjectContext{}, gitcheck.Repository{}, Action{
			Task:   1,
			Action: action,
		})
		if err == nil {
			t.Fatalf("remote mode action %q unexpectedly succeeded", action)
		}
		var problem *deskkit.Error
		if !errors.As(err, &problem) || problem.Kind != deskkit.KindForbidden || problem.Kind.HTTPStatus() != http.StatusForbidden {
			t.Fatalf("remote mode action %q: expected 403 Forbidden deskkit.Error, got %T (%+v)", action, err, err)
		}
	}
}
