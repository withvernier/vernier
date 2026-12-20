package coordination_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"vernier/internal/desk/orchestration/coordination"
)

func TestWorkCreateDefaultsProjectRepo(t *testing.T) {
	f := newProjectFixture(t)

	// 1. Direct create with empty Repo defaults to w.app.project for non-group tasks.
	createdID := f.post(t, Command{Action: "create", Title: "Default repo task"}, 200)
	// 2. Group task with empty Repo keeps Repo empty.
	groupID := f.post(t, Command{Action: "create", Title: "Group without repo", Group: true}, 200)
	// 3. Explicit opt-out Repo: "none" creates a report-only task with empty Repo.
	reportID := f.post(t, Command{Action: "create", Title: "Report without repo", Repo: "none"}, 200)
	// 4. Taking a letter with empty Repo defaults to w.app.project.
	f.post(t, Command{Action: "receive", Sender: "Анна", Title: "Входящее письмо", Body: "Нужно починить"}, 200)
	if len(f.Letters) == 0 {
		t.Fatal("expected received letter")
	}
	takenID := f.post(t, Command{Action: "take", ID: f.Letters[0].ID, Title: "Taken task"}, 200)

	req := httptest.NewRequest(http.MethodGet, origin+"/api/state", nil)
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("Authorization", "Bearer "+f.app.OperatorToken())
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/state HTTP %d: %s", rec.Code, rec.Body.String())
	}

	type taskView struct {
		ID     string `json:"id"`
		Kind   string `json:"kind"`
		Repo   string `json:"repo"`
		Branch string `json:"branch"`
	}
	var view struct {
		Data struct {
			Tasks []taskView `json:"tasks"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil {
		t.Fatalf("decode state: %v", err)
	}

	byID := make(map[string]taskView, len(view.Data.Tasks))
	for _, tk := range view.Data.Tasks {
		byID[tk.ID] = tk
	}
	wantRepo := f.app.project
	wantBranch := f.app.repos[wantRepo].Branch

	if got := byID[createdID]; got.Repo != wantRepo || got.Branch != wantBranch {
		t.Fatalf("create default repo/branch = (%q, %q), want (%q, %q)", got.Repo, got.Branch, wantRepo, wantBranch)
	}
	if got := byID[takenID]; got.Repo != wantRepo || got.Branch != wantBranch {
		t.Fatalf("take default repo/branch = (%q, %q), want (%q, %q)", got.Repo, got.Branch, wantRepo, wantBranch)
	}
	if got := byID[groupID]; got.Kind != "group" || got.Repo != "" || got.Branch != "" {
		t.Fatalf("group task = (kind=%q repo=%q branch=%q), want (group, \"\", \"\")", got.Kind, got.Repo, got.Branch)
	}
	if got := byID[reportID]; got.Kind != "work" || got.Repo != "" || got.Branch != "" {
		t.Fatalf("report opt-out task = (kind=%q repo=%q branch=%q), want (work, \"\", \"\")", got.Kind, got.Repo, got.Branch)
	}
}

const workApplyInsertFailure = "forced late write failure"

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
	putAutonomySettings(t, f, coordination.CoordinatorAutonomyUpdateRequest{
		AutonomyMode: strPtr(coordination.AutonomyModeSemiAuto), AuditSamplePct: intPtr(0),
	})

	cases := []struct {
		path, actor string
		warn        bool
	}{
		{path: "docs/clean.md", actor: coordination.AutonomyActorSystem},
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
			if !slices.ContainsFunc(audit, func(entry coordination.AutonomyAuditEntry) bool {
				return entry.RequestID == out.Request && entry.Stage == "A2"
			}) {
				t.Fatalf("A2 audit event missing for review %d: %+v", out.Request, audit)
			}
		})
	}
}
