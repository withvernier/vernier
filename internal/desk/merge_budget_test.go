package desk

import (
	"context"
	"testing"
	"time"

	"vernier/internal/gitcheck"
)

func TestMergeOperationBudget(t *testing.T) {
	a := &App{project: "test", repos: map[string]gitcheck.Repository{"test": {Key: "test"}}}
	for _, tc := range []struct {
		name, raw string
		want      time.Duration
	}{
		{"old", `{"*":"true"}`, 150 * time.Second},
		{"old generation", `{"*":"true","derived_artifacts":[{"triggers":["a"],"outputs":["b"],"command":"run"}]}`, 150 * time.Second},
		{"long check", `{"*":"true","$limits":{"checks_sec":480}}`, 510 * time.Second},
		{"sequential", `{"*":"true","$limits":{"checks_sec":480},"derived_artifacts":[{"triggers":["a"],"outputs":["b"],"command":"build","timeout_sec":60},{"triggers":["b"],"outputs":["c"],"command":"gen"}]}`, 690 * time.Second},
		{"generation only", `{"*":"true","derived_artifacts":[{"triggers":["a"],"outputs":["b"],"command":"run","timeout_sec":600}]}`, 750 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("VRN_MERGE_CHECKS", tc.raw)
			if got := a.mergeOperationBudget(); got != tc.want {
				t.Fatal(got, tc.want)
			}
			for _, route := range []string{"/api/git/merge", "/p/test/api/git/merge-batch"} {
				if got := a.operationResponseTimeout(route); got != max(6*time.Minute, tc.want+15*time.Second) {
					t.Fatal(route, got)
				}
			}
			parent, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			ctx, stop := a.mergeContext(parent)
			defer stop()
			want, _ := parent.Deadline()
			if got, _ := ctx.Deadline(); !got.Equal(want) {
				t.Fatal(got, want)
			}
			cancel()
			if ctx.Err() != context.Canceled {
				t.Fatal(ctx.Err())
			}
		})
	}
}
