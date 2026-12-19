package knowledge

import (
	"errors"
	"net/http"
	"testing"

	"github.com/danielgtaylor/huma/v2"

	"vernier/internal/gitcheck"
)

func TestGitDiffExplicitUnknownRepoDoesNotFallBack(t *testing.T) {
	repos := map[string]gitcheck.Repository{"one": {Key: "one"}}
	_, err := ReadGitDiff(t.Context(), repos, "one", "other", "", "HEAD")
	var status huma.StatusError
	if !errors.As(err, &status) || status.GetStatus() != http.StatusNotFound || status.Error() != "Репозиторий не найден." {
		t.Fatalf("unexpected error: %v", err)
	}
}
