package reviewpolicy

import (
	"errors"
	"net/http"
	"testing"

	"github.com/danielgtaylor/huma/v2"
)

func TestPlanDiffRejectsInvalidRequestBeforeDatabaseRead(t *testing.T) {
	for _, id := range []string{"", "0", "-1", "bad", "9223372036854775808"} {
		_, err := ReadPlanDiff(t.Context(), nil, "project", id)
		var status huma.StatusError
		if !errors.As(err, &status) || status.GetStatus() != http.StatusNotFound {
			t.Errorf("%q: %v", id, err)
		}
	}
}
