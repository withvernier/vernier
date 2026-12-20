package reviewpolicy

import (
	"errors"
	"net/http"
	"testing"

	"vernier/internal/desk/deskkit"
)

func TestPlanDiffRejectsInvalidRequestBeforeDatabaseRead(t *testing.T) {
	for _, id := range []string{"", "0", "-1", "bad", "9223372036854775808"} {
		_, err := ReadPlanDiff(t.Context(), nil, "project", id)
		var appErr *deskkit.Error
		if !errors.As(err, &appErr) || appErr.HTTPStatus() != http.StatusNotFound {
			t.Errorf("%q: %v", id, err)
		}
	}
}
