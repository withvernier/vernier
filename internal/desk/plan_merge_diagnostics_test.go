package desk

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"vernier/internal/desk/orchestration/coordination"
	"vernier/internal/desk/orchestration/integration"
	"vernier/internal/desk/transaction"
	"vernier/internal/gitcheck"
	"vernier/internal/openspec"
)

func TestPlanMergePolicyDiagnostics(t *testing.T) {
	repo := gitcheck.Repository{Key: "local-" + strings.Repeat("a", 64), Path: t.TempDir()}
	parts := []integration.PlanMergePart{
		{Key: "R1", RequiredChecks: []string{"unit", "current"}},
		{Key: "R2", RequiredChecks: []string{"contract"}},
	}
	path := "~/.vernier/merge-checks/" + repo.Key + ".json"
	for _, tt := range []struct {
		name, config string
		missing      []string
	}{
		{"stale name", `{"unit":"true","old":"true","contract":"true"}`, []string{"current"}},
		{"plain wildcard", `{"*":"true"}`, []string{"unit", "current", "contract"}},
		{"verified wildcard", `{"*":{"command":"true","accept_verified_scenarios":true}}`, nil},
		{"exact", `{"unit":"true","current":"true","contract":"true"}`, nil},
		{"invalid config", `{"unit":"true","current":" "}`, []string{"unit", "current", "contract"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("VRN_MERGE_CHECKS", tt.config)
			warnings := integration.PlanMergeWarnings(repo, parts)
			if len(warnings) != len(tt.missing) {
				t.Fatalf("warnings = %+v, want %v", warnings, tt.missing)
			}
			for i, w := range warnings {
				if w.Code != "merge_check_unavailable" || w.Path != path || !strings.Contains(w.Message, "«"+tt.missing[i]+"»") {
					t.Fatalf("warning = %+v for %q", w, tt.missing[i])
				}
			}
		})
	}
}

func TestPlanMergeDiagnosticsRefreshWithoutRunningChecks(t *testing.T) {
	f := newMergeFixture(t)
	repo := f.app.repos[f.app.project]
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("VRN_MERGE_CHECKS", "")
	if err := os.Unsetenv("VRN_MERGE_CHECKS"); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(home, ".vernier", "merge-checks")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(home, "command-ran")
	command := "touch '" + marker + "'"
	policyPath := filepath.Join(dir, repo.Key+".json")
	setNames := func(names ...string) {
		t.Helper()
		policy := make(map[string]string, len(names))
		for _, name := range names {
			policy[name] = command
		}
		raw, err := json.Marshal(policy)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(policyPath, raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	setNames("unit", "old")
	task := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Plan diagnostics"}, 200)
	plan := planAsAgent(t, f, task, []Criteria{
		{Text: "First criterion", Paths: []string{"docs/first.md"}, RequiredChecks: []string{"unit"}},
		{Text: "Second criterion", Paths: []string{"docs/second.md"}, RequiredChecks: []string{"current"}},
	})
	assertMissing := func(warnings []openspec.PlanPreflightWarning, part, name string) {
		t.Helper()
		if len(warnings) != 1 || warnings[0].Part != part ||
			warnings[0].Path != "~/.vernier/merge-checks/"+repo.Key+".json" ||
			!strings.Contains(warnings[0].Message, "«"+name+"»") {
			t.Fatalf("warnings: %+v", warnings)
		}
	}
	assertMissing(plan.Warnings, "R2", "current")
	assertDecisionActor(t, f, plan.Request, "")
	assertMissing(readPlanMergeWarnings(t, f, task, true), "R2", "current")

	setNames("current")
	approved := postActionRes(t, f, Command{Action: "approve", ID: plan.Request})
	assertMissing(approved.Warnings, "R1", "unit")
	assertMissing(readPlanMergeWarnings(t, f, task, false), "R1", "unit")

	setNames("unit", "current")
	if warnings := readPlanMergeWarnings(t, f, task, false); len(warnings) > 0 {
		t.Fatalf("stale warnings after policy update: %+v", warnings)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("diagnostics ran a command: %v", err)
	}
}

func TestPlanMergeDiagnosticsKeepL2AndL4Separate(t *testing.T) {
	f := newMergeFixture(t)
	repo := f.app.repos[f.app.project]
	t.Setenv("VRN_MERGE_CHECKS", `{"old":"true"}`)
	putAutonomySettings(t, f, coordination.CoordinatorAutonomyUpdateRequest{
		AutonomyMode: strPtr(coordination.AutonomyModeSemiAuto), AuditSamplePct: intPtr(0), MergeVetoSeconds: intPtr(0),
	})

	rows := []Criteria{{Text: "Update docs", Paths: []string{"docs/l4.md"}, RequiredChecks: []string{"unit"}}}
	operatorTask := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Operator plan"}, 200)
	operatorPlan := postActionRes(t, f, Command{Action: "plan", Task: operatorTask, Rows: rows})
	if len(operatorPlan.Warnings) != 0 {
		t.Fatalf("L2 operator plan warnings changed: %+v", operatorPlan.Warnings)
	}
	assertDecisionActor(t, f, operatorPlan.Request, coordination.AutonomyActorSystem)

	task := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Agent plan"}, 200)
	plan := planAsAgent(t, f, task, rows)
	hasMergeDiag := false
	for _, w := range plan.Warnings {
		if w.Code == "merge_check_unavailable" {
			hasMergeDiag = true
		}
	}
	if !hasMergeDiag {
		t.Fatalf("agent did not receive the L4 diagnostic: %+v", plan.Warnings)
	}
	assertDecisionActor(t, f, plan.Request, coordination.AutonomyActorSystem)

	result, sha := submitGreenPart(t, f, task, "feat/one", "docs/l4.md", "# L4 diagnostics\n")
	assertDecisionActor(t, f, result, coordination.AutonomyActorSystem)
	mainBefore := f.git("rev-parse", "main")
	input := f.confirmation(sha)
	rec := f.merge(t, input)
	if rec.Code == http.StatusOK || !strings.Contains(rec.Body.String(), "«unit»") || f.git("rev-parse", "main") != mainBefore {
		t.Fatalf("L4 accepted an unconfigured scenario: HTTP %d: %s", rec.Code, rec.Body.String())
	}

	t.Setenv("VRN_MERGE_CHECKS", `{"unit":"true"}`)
	if warnings := readPlanMergeWarnings(t, f, task, false); len(warnings) != 0 {
		t.Fatalf("warning remained after updating L4 policy: %+v", warnings)
	}
	f.applyMerge(t, f.confirmation(sha), true)
}

func planAsAgent(t *testing.T, f *mergeFixture, taskID string, rows []Criteria) transaction.Result {
	t.Helper()
	raw, err := json.Marshal(Command{Action: "plan", Task: taskID, Rev: f.Rev, Rows: rows})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, origin+"/api/action", bytes.NewReader(raw))
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("X-VRN-Actor", "agent")
	req.Header.Set("Origin", origin)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	res := acceptedAction(t, rec)
	f.read(t)
	return res
}

func readPlanMergeWarnings(t *testing.T, f *mergeFixture, taskID string, asAgent bool) []openspec.PlanPreflightWarning {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, origin+"/api/state", nil)
	req.Header.Set("X-VRN-Desk", "1")
	if asAgent {
		req.Header.Set("X-VRN-Actor", "agent")
	} else {
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		req.AddCookie(f.cookie)
	}
	f.handler.ServeHTTP(rec, req)
	var snapshot struct {
		Data struct {
			Tasks []struct {
				ID       string
				Warnings []openspec.PlanPreflightWarning `json:"merge_check_warnings"`
			}
		}
	}
	if rec.Code != http.StatusOK {
		t.Fatalf("state failed with %d: %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &snapshot); err != nil {
		t.Fatal(err)
	}
	for _, card := range snapshot.Data.Tasks {
		if card.ID == taskID {
			return card.Warnings
		}
	}
	t.Fatalf("missing task %s", taskID)
	return nil
}

func TestSuggestMergeCheckNames(t *testing.T) {
	registered := []string{
		"bun --cwd web test",
		"go test ./internal/desk ./internal/agentcli",
		"golangci-lint",
		"unit",
	}
	cases := []struct {
		name     string
		scenario string
		wantHead string
		wantNone bool
	}{
		{name: "case insensitive exact", scenario: "UNIT", wantHead: "unit"},
		{name: "small typo", scenario: "unitt", wantHead: "unit"},
		{name: "prefix match", scenario: "go test ./internal/desk", wantHead: "go test ./internal/desk ./internal/agentcli"},
		{name: "token overlap", scenario: "go test ./internal/agentcli", wantHead: "go test ./internal/desk ./internal/agentcli"},
		{name: "web token", scenario: "web", wantHead: "bun --cwd web test"},
		{name: "unrelated scenario", scenario: "completely-different-job", wantNone: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := integration.SuggestMergeCheckNames(tc.scenario, registered, 3)
			if tc.wantNone {
				if len(got) != 0 {
					t.Fatalf("integration.SuggestMergeCheckNames(%q) = %v, want empty", tc.scenario, got)
				}
				return
			}
			if len(got) == 0 || got[0] != tc.wantHead {
				t.Fatalf("integration.SuggestMergeCheckNames(%q) = %v, want head %q", tc.scenario, got, tc.wantHead)
			}
		})
	}
}

func TestPlanMergeWarningsIncludeClosestCandidatesWithoutLeakingCommands(t *testing.T) {
	repo := gitcheck.Repository{Key: "local-" + strings.Repeat("b", 64), Path: t.TempDir()}
	t.Setenv("VRN_MERGE_CHECKS", `{"go test ./internal/desk ./internal/agentcli":"echo SECRET_CMD_999","bun --cwd web test":"echo SECRET_WEB_999"}`)
	parts := []integration.PlanMergePart{
		{Key: "R1", RequiredChecks: []string{"go test ./internal/desk"}},
	}
	warnings := integration.PlanMergeWarnings(repo, parts)
	if len(warnings) != 1 {
		t.Fatalf("warnings = %+v, want 1", warnings)
	}
	w := warnings[0]
	if w.Code != "merge_check_unavailable" || w.Part != "R1" {
		t.Fatalf("unexpected warning metadata: %+v", w)
	}
	if !slices.Equal(w.Candidates, []string{"go test ./internal/desk ./internal/agentcli"}) {
		t.Fatalf("unexpected candidates: %+v", w.Candidates)
	}
	if !strings.Contains(w.Suggestion, "go test ./internal/desk ./internal/agentcli") || !strings.Contains(w.Suggestion, "vrn agent merge-checks list") {
		t.Fatalf("unexpected suggestion: %q", w.Suggestion)
	}
	if strings.Contains(w.Message+w.Suggestion, "SECRET_CMD_999") || strings.Contains(w.Message+w.Suggestion, "SECRET_WEB_999") {
		t.Fatalf("warning leaked shell command: %+v", w)
	}
}

func postAgentAction(t *testing.T, f *mergeFixture, cmd Command) transaction.Result {
	t.Helper()
	cmd.Rev = f.Rev
	raw, err := json.Marshal(cmd)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, origin+"/api/action", bytes.NewReader(raw))
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("X-VRN-Actor", "agent")
	req.Header.Set("Origin", origin)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	res := acceptedAction(t, rec)
	f.read(t)
	return res
}

func TestProposalPreflightEmitsMergeCheckWarningsWithSuggestions(t *testing.T) {
	f := newMergeFixture(t)
	repo := f.app.repos[f.app.project]
	t.Setenv("VRN_MERGE_CHECKS", `{"go test ./internal/desk ./internal/agentcli":"echo SECRET_GO","bun --cwd web test":"echo SECRET_WEB"}`)

	t.Run("fenced vrn-plan warns on missing scenario with closest candidate", func(t *testing.T) {
		body := "Новое предложение.\n\n```vrn-plan\n" +
			`[{"text":"R1 backend","paths":["internal/desk/api_mail.go"],"required_checks":["go test ./internal/desk"]}]` +
			"\n```"
		res := postAgentAction(t, f, Command{
			Action: "receive",
			Sender: "Агент",
			Title:  "Proposal with missing L4 check",
			Body:   body,
		})
		if res.Letter < 1 {
			t.Fatalf("expected letter id, got %+v", res)
		}
		if len(res.Warnings) == 0 {
			t.Fatalf("expected merge_check_unavailable warning on proposal, got none")
		}
		var found *openspec.PlanPreflightWarning
		for i := range res.Warnings {
			if res.Warnings[i].Code == "merge_check_unavailable" {
				found = &res.Warnings[i]
				break
			}
		}
		if found == nil {
			t.Fatalf("missing merge_check_unavailable in %+v", res.Warnings)
		}
		if found.Part != "R1" || !slices.Equal(found.Candidates, []string{"go test ./internal/desk ./internal/agentcli"}) {
			t.Fatalf("unexpected proposal warning: %+v", *found)
		}
		if strings.Contains(found.Message+found.Suggestion, "SECRET_GO") {
			t.Fatalf("proposal warning leaked shell command: %+v", *found)
		}
	})

	t.Run("direct rows warns on typo and stays quiet on exact match", func(t *testing.T) {
		bad := postAgentAction(t, f, Command{
			Action: "receive",
			Sender: "Агент",
			Title:  "Proposal via Rows with typo",
			Body:   "Описание",
			Rows: []Criteria{
				{Text: "Web check", Paths: []string{"web/openapi.json"}, RequiredChecks: []string{"bun --cwd web tst"}},
			},
		})
		if !slices.ContainsFunc(bad.Warnings, func(w openspec.PlanPreflightWarning) bool {
			return w.Code == "merge_check_unavailable" && slices.Contains(w.Candidates, "bun --cwd web test")
		}) {
			t.Fatalf("expected closest candidate warning for direct Rows proposal, got %+v", bad.Warnings)
		}

		good := postAgentAction(t, f, Command{
			Action: "receive",
			Sender: "Агент",
			Title:  "Proposal via Rows exact match",
			Body:   "Описание",
			Rows: []Criteria{
				{Text: "Web check", Paths: []string{"web/openapi.json"}, RequiredChecks: []string{"bun --cwd web test"}},
			},
		})
		if slices.ContainsFunc(good.Warnings, func(w openspec.PlanPreflightWarning) bool {
			return w.Code == "merge_check_unavailable"
		}) {
			t.Fatalf("exact match proposal must not emit merge_check_unavailable: %+v", good.Warnings)
		}
	})

	t.Run("operator take with approve_plan reports missing merge checks", func(t *testing.T) {
		body := "План для take.\n\n```vrn-plan\n" +
			`[{"text":"R1 backend","paths":["internal/desk/api_mail.go"],"required_checks":["go test ./internal/desk"]}]` +
			"\n```"
		prop := postAgentAction(t, f, Command{
			Action: "receive",
			Sender: "Агент",
			Title:  "Proposal for take",
			Body:   body,
		})
		taken := postActionRes(t, f, Command{
			Action:      "take",
			ID:          prop.Letter,
			Repo:        repo.Key,
			ApprovePlan: new(true),
		})
		if !slices.ContainsFunc(taken.Warnings, func(w openspec.PlanPreflightWarning) bool {
			return w.Code == "merge_check_unavailable" && slices.Contains(w.Candidates, "go test ./internal/desk ./internal/agentcli")
		}) {
			t.Fatalf("expected merge_check_unavailable warning on take, got %+v", taken.Warnings)
		}
	})
}
