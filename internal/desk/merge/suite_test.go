package merge

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"vernier/internal/desk/mergepolicy"
	"vernier/internal/gitcheck"
)

type testSuitePart struct {
	Commit   string
	Required []string
}
type testSuiteReview struct{}

func TestBuildIntegrationSuite(t *testing.T) {
	sha := strings.Repeat("a", 40)
	repo := gitcheck.Repository{Key: "repo"}
	plans := []gitcheck.Integration{{TargetHead: sha, SHA: "abc", Commits: []string{"abc"}}}
	policy := mergepolicy.Policy{Checks: map[string]mergepolicy.Check{"check": {Command: "go test ./..."}}}
	load := func() (mergepolicy.Policy, error) { return policy, nil }
	part := func(p testSuitePart, _ string) (string, []string) { return p.Commit, p.Required }
	verify := func(testSuitePart, []testSuiteReview, string, string, string) (string, bool) {
		t.Fatal("unexpected proof lookup")
		return "", false
	}
	match := func(_ map[string]mergepolicy.Check, name string) int {
		if name == "check" {
			return 1
		}
		return 0
	}
	missing := func(name string) error { return errors.New(name) }
	data := json.RawMessage(`{"tasks":[{"parts":[{"Commit":"abc","Required":["check"]}]}]}`)
	suite, err := BuildIntegrationSuite(context.Background(), repo, load, part, verify, match, missing, sha, plans, data, false)
	if err != nil || len(suite.Commands) != 2 || suite.Commands[1] != "go test ./..." || suite.ID == "" {
		t.Fatalf("suite %+v: %v", suite, err)
	}
	batch, err := BuildIntegrationSuite(context.Background(), repo, load, part, verify, match, missing, sha, plans, data, true)
	if err != nil || batch.ID == suite.ID {
		t.Fatalf("batch %+v: %v", batch, err)
	}
	if _, err = BuildIntegrationSuite(context.Background(), repo, load, part, verify, match, missing, "invalid", plans, data, true); err == nil {
		t.Fatal("accepted invalid target")
	}
	bad := json.RawMessage(`{"tasks":[{"parts":[{"Commit":"abc","Required":["unknown"]}]}]}`)
	if _, err = BuildIntegrationSuite(context.Background(), repo, load, part, verify, match, missing, sha, plans, bad, false); err == nil || err.Error() != "unknown" {
		t.Fatalf("missing check: %v", err)
	}
}
