package knowledge

import (
	"errors"
	"net/http"
	"testing"

	"vernier/internal/desk/deskkit"
	"vernier/internal/gitcheck"
)

func TestGitDiffExplicitUnknownRepoDoesNotFallBack(t *testing.T) {
	repos := map[string]gitcheck.Repository{"one": {Key: "one"}}
	_, err := ReadGitDiff(t.Context(), repos, "one", "other", "", "HEAD")
	var appErr *deskkit.Error
	if !errors.As(err, &appErr) || appErr.HTTPStatus() != http.StatusNotFound || appErr.Error() != "Репозиторий не найден." {
		t.Fatalf("unexpected error: %v", err)
	}
}
