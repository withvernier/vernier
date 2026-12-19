package agentcli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestEvaluateExplicitPortRoutesOutcomeAndArtifact(t *testing.T) {
	repo, base, head := initCLIGoRegressionRepo(t)
	runCLITestGit(t, repo, "branch", "-m", "feat/eval-outcome")
	explicit, uploaded := startArtifactMockDesk(t, repo, head)
	var unexpected atomic.Int32
	fallback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		unexpected.Add(1)
		http.NotFound(w, r)
	}))
	t.Cleanup(fallback.Close)
	const prefix = "http://127.0.0.1:"
	t.Setenv("VRN_PORT", strings.TrimPrefix(fallback.URL, prefix))

	for _, tc := range []struct {
		name  string
		flags []string
	}{
		{"command", []string{"-cmd", "echo ok"}},
		{"regression", []string{"-base", base, "-pkg", "./calc", "-test", "TestClampZeroNegative"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := len(uploaded())
			args := []string{"agent", "-port", strings.TrimPrefix(explicit.URL, prefix), "evaluate", "-ref", head, "-dir", repo}
			var out bytes.Buffer
			if err := RunAgent(t.Context(), "vrn", append(args, tc.flags...), strings.NewReader(""), &out); err != nil {
				t.Fatal(err)
			}
			var result struct {
				Outcome  bool `json:"outcome_recorded"`
				Artifact bool `json:"artifact_recorded"`
			}
			if err := json.Unmarshal(out.Bytes(), &result); err != nil || !result.Outcome || !result.Artifact {
				t.Fatalf("expected both records on Desk: %+v (%v)", result, err)
			}
			if len(uploaded()) != before+1 || unexpected.Load() != 0 {
				t.Fatalf("flag port uploads: %d, environment port requests: %d", len(uploaded()), unexpected.Load())
			}
		})
	}
}
