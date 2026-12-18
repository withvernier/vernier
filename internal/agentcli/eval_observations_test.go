package agentcli

import (
	"encoding/json"
	"strings"
	"testing"
	"vernier/internal/eval"
)

func TestEvalScenarioOmitsRawArguments(t *testing.T) {
	dir, _, _ := initCLITestGitRepo(t)
	t.Setenv("MOCK_MODE", "secret-value")
	report, err := eval.Evaluate(t.Context(), eval.Request{RepoDir: dir, Ref: "HEAD", Commands: []string{"echo secret-argument"}})
	if err != nil {
		t.Fatal(err)
	}
	ev, err := buildEvalScenarioEvidence("unit", report)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(ev)
	if err != nil || strings.Contains(string(data), "secret-") || !strings.Contains(ev.Report, "MOCK_MODE") || ev.Test != "shell" {
		t.Fatalf("unsafe or incomplete evidence: %s (%v)", data, err)
	}
}
