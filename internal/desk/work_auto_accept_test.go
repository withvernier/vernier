package desk

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestWorkAutoAcceptPlanBlocksOnPreflightWarning(t *testing.T) {
	f := newMergeFixture(t)
	repo := f.app.repos[f.app.project]
	policyDir := filepath.Join(repo.Path, ".vernier")
	if err := os.MkdirAll(policyDir, 0o700); err != nil {
		t.Fatal(err)
	}
	policy := `version: 1
plan_preflight: warn
plan_coupling:
  - name: docs-guide
    when: ["docs/warn.md"]
    suggest: ["docs/related.md"]
`
	if err := os.WriteFile(filepath.Join(policyDir, "policy.yaml"), []byte(policy), 0o600); err != nil {
		t.Fatal(err)
	}
	putAutonomySettings(t, f, CoordinatorAutonomyUpdateRequest{
		AutonomyMode: strPtr(AutonomyModeSemiAuto), AuditSamplePct: intPtr(0),
	})

	cases := []struct {
		path, actor string
		warn        bool
	}{
		{path: "docs/clean.md", actor: AutonomyActorSystem},
		{path: "docs/warn.md", warn: true},
	}
	for _, tc := range cases {
		t.Run(tc.path, func(t *testing.T) {
			taskID := f.post(t, Command{Action: "create", Repo: repo.Key, Title: tc.path}, 200)
			out := postActionRes(t, f, Command{Action: "plan", Task: taskID, Rows: []Criteria{
				{Text: "Update documentation", Paths: []string{tc.path}, RequiredChecks: []string{"unit"}},
			}})
			if got := len(out.Warnings) > 0; got != tc.warn {
				t.Fatalf("unexpected plan warnings: %+v", out.Warnings)
			}
			assertDecisionActor(t, f, out.Request, tc.actor)
			audit := getAutonomyStatus(t, f).AuditLog
			if !slices.ContainsFunc(audit, func(entry AutonomyAuditEntry) bool {
				return entry.RequestID == out.Request && entry.Stage == "L2"
			}) {
				t.Fatalf("L2 audit event missing for review %d: %+v", out.Request, audit)
			}
		})
	}
}
