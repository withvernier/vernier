package coordination_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"vernier/internal/desk/core/planning"
	"vernier/internal/desk/orchestration/coordination"
	"vernier/internal/desk/reviewpolicy"
	"vernier/internal/desk/transaction"
	"vernier/internal/openspec"
)

func TestParsePolicyYAMLPlanPreflightAndCoupling(t *testing.T) {
	// 1. Validate the real repository .vernier/policy.yaml
	repoRoot, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	pol := reviewpolicy.LoadRepoPolicy(repoRoot)
	if pol.Invalid {
		t.Fatalf("repo .vernier/policy.yaml failed to parse: %s", pol.ParseError)
	}
	if pol.EffectivePlanPreflight() != reviewpolicy.PlanPreflightModeWarn {
		t.Fatalf("expected warn mode, got %q", pol.EffectivePlanPreflight())
	}
	if len(pol.PlanCoupling) < 3 {
		t.Fatalf("expected at least 3 plan_coupling rules in repo policy, got %d", len(pol.PlanCoupling))
	}

	// 2. Verify sql migration coupling rule triggers on migration without migrations.go / sqlc.yaml / dbgen/
	w := reviewpolicy.EvaluatePolicyCoupling(pol.PlanCoupling, "R1", []string{"internal/desk/sql/migrations/030_test.sql"})
	if len(w) != 1 || w[0].Code != "missing_coupled_paths" {
		t.Fatalf("expected missing_coupled_paths for sql migration, got %+v", w)
	}
	for _, want := range []string{"internal/desk/migrations.go", "sqlc.yaml", "internal/desk/dbgen/"} {
		if !slices.Contains(w[0].Candidates, want) {
			t.Fatalf("expected %q in candidates %v", want, w[0].Candidates)
		}
	}

	// 3. Invalid plan_preflight mode fails closed
	if _, err := reviewpolicy.ParsePolicyYAML([]byte("version: 1\nplan_preflight: explode\n")); err == nil {
		t.Fatal("expected error for invalid plan_preflight mode")
	}
}

func setupDeskPreflightRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.invalid",
			"GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.invalid",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	write := func(rel, content string) {
		t.Helper()
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	runGit("init", "-b", "main")
	write("openspec/architecture.yaml", `system:
  id: demo
  name: Demo
people:
  - id: dev
    name: Dev
external:
  - id: git
    name: Git
containers:
  - id: srv
    name: Server
components:
  - id: desk
    name: Desk
    container: srv
    code: [internal/desk]
    capabilities: [core]
relations:
  - from: dev
    to: desk
    label: uses
traces:
  - component: desk
    file: internal/desk/api_items.go
    symbol: Items
    test: internal/desk/api_items_test.go
`)
	write("internal/desk/large.go", strings.Repeat("// line\n", 535))
	write("internal/desk/http.go", "package desk\n")
	write("internal/desk/principal.go", "package desk\n")
	write(".vernier/policy.yaml", `version: 1
plan_preflight: warn
plan_coupling:
  - name: desk-api
    when:
      - "internal/desk/api_*.go"
    suggest:
      - "internal/desk/http.go"
`)

	for i := 1; i <= 3; i++ {
		write("internal/desk/api_items.go", "package desk // v"+string(rune('0'+i))+"\n")
		write("internal/desk/service_items.go", "package desk // v"+string(rune('0'+i))+"\n")
		runGit("add", ".")
		runGit("commit", "-m", "co-change api and service")
	}
	return dir
}

func TestRunDeskPlanPreflightAllFourChecksAndBlockMode(t *testing.T) {
	dir := setupDeskPreflightRepo(t)

	policy := reviewpolicy.LoadRepoPolicy(dir)
	if policy.Invalid {
		t.Fatalf("unexpected invalid policy: %s", policy.ParseError)
	}

	rows := []Criteria{
		{
			Text: "Test all four preflight checks",
			Paths: []string{
				"internal/desk/large.go",     // erosion_headroom_low (535 lines, no new sibling in internal/desk)
				"internal/desk/api_items.go", // missing_coupled_paths (policy -> http.go; git log -> service_items.go)
				"internal/desk/htpt.go",      // wait: new file in internal/desk would count as sibling! Put typo in another dir:
			},
		},
		{
			Text: "Second part with typo and new unowned dir",
			Paths: []string{
				"desk/http.go",                // ghost_path_typo -> internal/desk/http.go
				"internal/billing/invoice.go", // missing_c4_manifest (new unowned dir)
			},
		},
	}
	// Keep R1 without any new file in internal/desk so erosion_headroom_low fires
	rows[0].Paths = []string{"internal/desk/large.go", "internal/desk/api_items.go"}

	warnings, err := transaction.RunDeskPlanPreflight(t.Context(), dir, policy, rows)
	if err != nil {
		t.Fatalf("warn mode should not return error, got: %v", err)
	}

	byCode := map[string][]openspec.PlanPreflightWarning{}
	for _, w := range warnings {
		byCode[w.Code] = append(byCode[w.Code], w)
	}
	for _, code := range []string{"ghost_path_typo", "erosion_headroom_low", "missing_c4_manifest", "missing_coupled_paths"} {
		if len(byCode[code]) == 0 {
			t.Fatalf("expected warning %q, got warnings: %+v", code, warnings)
		}
	}
	// Verify both policy (http.go) and git log (service_items.go) coupled paths were detected
	var allCoupled []string
	for _, w := range byCode["missing_coupled_paths"] {
		allCoupled = append(allCoupled, w.Candidates...)
	}
	if !slices.Contains(allCoupled, "internal/desk/http.go") || !slices.Contains(allCoupled, "internal/desk/service_items.go") {
		t.Fatalf("expected both policy and git log coupled paths, got %v", allCoupled)
	}

	// Verify block mode rejects with problem error
	policy.PlanPreflight = reviewpolicy.PlanPreflightModeBlock
	if _, err := transaction.RunDeskPlanPreflight(t.Context(), dir, policy, rows); err == nil {
		t.Fatal("expected error in plan_preflight: block mode")
	}

	// Verify warm execution completes quickly without full cold-path stalls
	policy.PlanPreflight = reviewpolicy.PlanPreflightModeWarn
	start := time.Now()
	if _, err := transaction.RunDeskPlanPreflight(t.Context(), dir, policy, rows); err != nil {
		t.Fatalf("warm run failed: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("warm runDeskPlanPreflight took %v (> 2s)", elapsed)
	}
}

func TestPlanPreflightWarningSourcesPreserveWarnAndBlock(t *testing.T) {
	dir := setupDeskPreflightRepo(t)
	const api = "internal/desk/api_items.go"
	const service = "internal/desk/service_items.go"
	for _, tc := range []struct {
		name, code, source string
		paths              []string
		policy             bool
	}{
		{"policy", "missing_coupled_paths", "Политика:", []string{api, service}, true},
		{"history", "missing_coupled_paths", "История Git:", []string{api}, false},
		{"typo", "ghost_path_typo", "Проверка путей:", []string{"desk/http.go", "openspec/architecture.yaml", "docs/adr/"}, false},
		{"c4", "missing_c4_manifest", "Проверка C4:", []string{"internal/billing/invoice.go"}, false},
		{"erosion", "erosion_headroom_low", "Проверка лимитов:", []string{"internal/desk/large.go"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			policy := reviewpolicy.LoadRepoPolicy(dir)
			if !tc.policy {
				policy.PlanCoupling = nil
			}
			rows := []Criteria{{Text: "Keep planned paths", Paths: slices.Clone(tc.paths)}}
			warn, err := transaction.RunDeskPlanPreflight(t.Context(), dir, policy, rows)
			if err != nil || len(warn) != 1 || warn[0].Code != tc.code || !strings.HasPrefix(warn[0].Message, tc.source) {
				t.Fatalf("warn produced %+v, %v", warn, err)
			}
			policy.PlanPreflight = reviewpolicy.PlanPreflightModeBlock
			block, err := transaction.RunDeskPlanPreflight(t.Context(), dir, policy, rows)
			if err == nil || !strings.Contains(err.Error(), tc.code) {
				t.Fatalf("block changed findings or accepted warning: %+v, %v", block, err)
			}
			if diff := cmp.Diff(warn, block); diff != "" {
				t.Fatalf("block vs warn (-want +got):\n%s", diff)
			}
			if !slices.Equal(rows[0].Paths, tc.paths) {
				t.Fatalf("preflight modified the planned scope: %v", rows[0].Paths)
			}
		})
	}
}

func TestPlanPreflightUnavailableHistoryIsDiagnostic(t *testing.T) {
	dir := t.TempDir()
	if out, err := exec.Command("git", "-C", dir, "init", "-b", "main").CombinedOutput(); err != nil {
		t.Fatalf("init repo without commits: %v %s", err, out)
	}
	if err := os.WriteFile(filepath.Join(dir, "file.go"), []byte("package example"), 0600); err != nil {
		t.Fatal(err)
	}
	rows := []Criteria{{Text: "Read missing history", Paths: []string{"file.go"}}}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, tc := range []struct {
		name string
		ctx  context.Context
		text string
	}{
		{"without commits", t.Context(), "недоступна"},
		{"cancelled", ctx, "отменена"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, mode := range []string{reviewpolicy.PlanPreflightModeWarn, reviewpolicy.PlanPreflightModeBlock} {
				warnings, err := transaction.RunDeskPlanPreflight(tc.ctx, dir, reviewpolicy.RiskPolicy{PlanPreflight: mode}, rows)
				if err != nil || len(warnings) != 1 || warnings[0].Code != reviewpolicy.GitHistoryUnavailable ||
					warnings[0].Part != "R1" ||
					!strings.Contains(warnings[0].Message, tc.text) {
					t.Fatalf("%s produced %+v, %v", mode, warnings, err)
				}
			}
		})
	}
}

func TestPlanPreflightDeduplicatesHistoryAgainstPolicy(t *testing.T) {
	dir := setupDeskPreflightRepo(t)
	policy := reviewpolicy.LoadRepoPolicy(dir)
	policy.PlanCoupling[0].Suggest = append(policy.PlanCoupling[0].Suggest, "INTERNAL/desk/SERVICE_items.go")
	rows := []Criteria{{Text: "Deduplicate policy and history", Paths: []string{"internal/desk/api_items.go"}}}
	warnings, err := transaction.RunDeskPlanPreflight(t.Context(), dir, policy, rows)
	if err != nil || len(warnings) != 1 || !strings.HasPrefix(warnings[0].Message, "Политика:") ||
		!slices.Contains(warnings[0].Candidates, "INTERNAL/desk/SERVICE_items.go") ||
		!slices.Equal(rows[0].Paths, []string{"internal/desk/api_items.go"}) {
		t.Fatalf("policy did not cover the historical suggestion: %+v, %v", warnings, err)
	}

	policy.PlanPreflight = reviewpolicy.PlanPreflightModeBlock
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	warnings, err = transaction.RunDeskPlanPreflight(ctx, dir, policy, rows)
	if err == nil || !strings.Contains(err.Error(), "missing_coupled_paths") || strings.Contains(err.Error(), reviewpolicy.GitHistoryUnavailable) ||
		len(warnings) != 2 || warnings[1].Code != reviewpolicy.GitHistoryUnavailable {
		t.Fatalf("block omitted policy or included an unavailable check as blocker: %+v, %v", warnings, err)
	}
}

func TestPlanPreflightUnavailableHistoryRequiresManualApproval(t *testing.T) {
	f := newMergeFixture(t)
	repo := f.app.repos[f.app.project]
	putAutonomySettings(t, f, coordination.CoordinatorAutonomyUpdateRequest{
		AutonomyMode: strPtr(coordination.AutonomyModeSemiAuto), AuditSamplePct: intPtr(0), MergeVetoSeconds: intPtr(0),
	})

	plan := func(title, file, check string) transaction.Result {
		task := f.post(t, Command{Action: "create", Repo: repo.Key, Title: title}, 200)
		return postActionRes(t, f, Command{
			Action: "plan", Task: task,
			Rows: []Criteria{{Text: "Update documentation", Paths: []string{file}, RequiredChecks: []string{check}}},
		})
	}
	ok := plan("History available", "docs/available.md", "unit-available")
	if len(ok.Warnings) != 0 {
		t.Fatalf("unexpected warnings with usable history: %+v", ok.Warnings)
	}
	assertDecisionActor(t, f, ok.Request, coordination.AutonomyActorSystem)

	f.git("commit", "--allow-empty", "-m", "Force a fresh history lookup")
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	shim := fmt.Sprintf(`#!/bin/sh
case "$*" in
  *" log -n "*" --name-only "*) exit 42 ;;
esac
exec "%s" "$@"
`, git)
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(shim), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	failed := plan("History unavailable", "docs/unavailable.md", "unit-unavailable")
	if len(failed.Warnings) != 1 || failed.Warnings[0].Code != reviewpolicy.GitHistoryUnavailable {
		t.Fatalf("history failure lost from the plan response: %+v", failed.Warnings)
	}
	assertDecisionActor(t, f, failed.Request, "")
	audit := getAutonomyStatus(t, f).AuditLog
	for _, entry := range audit {
		if entry.RequestID == failed.Request && entry.Stage == "A2" && strings.Contains(entry.Reason, "Предупреждения или ошибки Plan Preflight") {
			return
		}
	}
	t.Fatalf("audit does not explain manual approval for request %d", failed.Request)
}

func TestPlanPreflightSharedCheckScenario(t *testing.T) {
	existing := []planning.CheckEntry{
		{TaskID: "task-1", Label: "VRN-101:R1", Repo: "repo-a", Branch: "main", Part: "R1", Checks: []string{"go test ./internal/desk", "lint"}},
		{TaskID: "task-2", Label: "VRN-102:R1", Repo: "repo-a", Branch: "release/v2", Part: "R1", Checks: []string{"go test ./internal/eval"}},
	}
	rows := []Criteria{{Text: "Desk work", Paths: []string{"internal/desk/a.go"}, RequiredChecks: []string{"go test ./internal/desk"}}}

	// 1. Same branch + same -check emits shared_check_scenario with overlaps.
	warn := planning.SharedCheckWarnings("main", "task-3", rows, existing)
	if len(warn) != 1 || warn[0].Code != planning.SharedCheckScenarioCode || warn[0].Part != "R1" ||
		warn[0].Path != "go test ./internal/desk" || !slices.Equal(warn[0].Overlaps, []string{"VRN-101:R1"}) {
		t.Fatalf("expected shared_check_scenario on main, got %+v", warn)
	}

	// 2. Different branch + same -check emits no warning.
	if got := planning.SharedCheckWarnings("feature/other", "task-3", rows, existing); len(got) != 0 {
		t.Fatalf("unexpected shared_check_scenario on different branch: %+v", got)
	}

	// 3. Same branch + different -check emits no warning.
	otherRows := []Criteria{{Text: "Eval work", Paths: []string{"internal/eval/a.go"}, RequiredChecks: []string{"go test ./internal/eval"}}}
	if got := planning.SharedCheckWarnings("main", "task-3", otherRows, existing); len(got) != 0 {
		t.Fatalf("unexpected shared_check_scenario for distinct check: %+v", got)
	}

	// 4. Same task (plan -replace) does not collide with itself.
	if got := planning.SharedCheckWarnings("main", "task-1", rows, existing); len(got) != 0 {
		t.Fatalf("unexpected self-collision on plan -replace: %+v", got)
	}

	// 5. End-to-end plan flow emits shared_check_scenario on second task on same branch without blocking L2 auto-accept.
	f := newMergeFixture(t)
	repo := f.app.repos[f.app.project]
	putAutonomySettings(t, f, coordination.CoordinatorAutonomyUpdateRequest{
		AutonomyMode: strPtr(coordination.AutonomyModeSemiAuto), AuditSamplePct: intPtr(0), MergeVetoSeconds: intPtr(0),
	})
	t1 := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "First check user"}, 200)
	p1 := postActionRes(t, f, Command{
		Action: "plan", Task: t1,
		Rows: []Criteria{{Text: "Doc 1", Paths: []string{"docs/s1.md"}, RequiredChecks: []string{"shared-suite"}}},
	})
	if len(p1.Warnings) != 0 {
		t.Fatalf("first task should have no shared_check_scenario warnings, got %+v", p1.Warnings)
	}
	t2 := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Second check user"}, 200)
	p2 := postActionRes(t, f, Command{
		Action: "plan", Task: t2,
		Rows: []Criteria{{Text: "Doc 2", Paths: []string{"docs/s2.md"}, RequiredChecks: []string{"shared-suite"}}},
	})
	if !slices.ContainsFunc(p2.Warnings, func(w openspec.PlanPreflightWarning) bool {
		return w.Code == planning.SharedCheckScenarioCode && w.Path == "shared-suite" && len(w.Overlaps) == 1
	}) {
		t.Fatalf("second task missing shared_check_scenario warning: %+v", p2.Warnings)
	}
	assertDecisionActor(t, f, p2.Request, coordination.AutonomyActorSystem)
}

func TestDeskPlanPreflightDepsWarnDeduplicationAndNoExpansion(t *testing.T) {
	dir := setupDeskPreflightRepo(t)
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.invalid",
			"GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.invalid",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	write := func(rel, content string) {
		t.Helper()
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	write("internal/desk/api_metrics.go", "package desk\nimport \"github.com/danielgtaylor/huma/v2\"\ntype OptimizationMetricsResponse struct { Window string `json:\"window\"` }\ntype metricsOut struct { Body OptimizationMetricsResponse }\nfunc regMetrics(api huma.API) { huma.Register(api, huma.Operation{Path: \"/api/metrics\"}, func() (*metricsOut, error) { return &metricsOut{Body: buildOpt()}, nil }) }\n")
	write("internal/desk/day_summary.go", "package desk\ntype daySummaryResponse struct { Date string `json:\"date\"`; Rev int `json:\"rev\"`; Priorities []int `json:\"priorities\"`; ActiveRuns []int `json:\"active_runs\"`; Telemetry int `json:\"telemetry\"`; Merges int `json:\"merges\"`; Zones int `json:\"zones\"`; ReturnCodes int `json:\"return_codes\"`; StageLatencies int `json:\"stage_latencies\"` }\n")
	write("internal/desk/internal_helper.go", "package desk\ntype localScratch struct { key string }\nfunc localTrim(s string) string { return localScratch{key: s}.key }\n")
	write("web/openapi.json", `{"components":{"schemas":{"OptimizationMetricsResponse":{"properties":{"window":{"type":"string"}},"required":["window"]},"DaySummaryResponse":{"properties":{"date":{"type":"string"},"rev":{"type":"integer"},"priorities":{"type":"array"},"active_runs":{"type":"array"},"telemetry":{"type":"object"},"merges":{"type":"object"},"zones":{"type":"object"}},"required":["date","rev","priorities","active_runs","telemetry","merges","zones"]}}}}`)
	write("web/src/api/generated/desk.ts", "export const getMetrics = () => {};\n")
	write("web/test/app-stream-regression.test.tsx", `const summary = { active_runs: [], date: "2026-12-17", merges: {}, priorities: [], rev: 1, telemetry: {}, zones: {} };`)
	for i := 1; i <= 3; i++ {
		v := string(rune('0' + i))
		write("internal/desk/metrics_optimization.go", "package desk\n// v"+v+"\nfunc buildOpt() OptimizationMetricsResponse { return OptimizationMetricsResponse{Window: \"7d\"} }\n")
		write("internal/desk/metrics_cache.go", "package desk\n// cache v"+v+"\n")
		write("internal/desk/api_metrics.go", "package desk\n// v"+v+"\nimport \"github.com/danielgtaylor/huma/v2\"\ntype OptimizationMetricsResponse struct { Window string `json:\"window\"` }\ntype metricsOut struct { Body OptimizationMetricsResponse }\nfunc regMetrics(api huma.API) { huma.Register(api, huma.Operation{Path: \"/api/metrics\"}, func() (*metricsOut, error) { return &metricsOut{Body: buildOpt()}, nil }) }\n")
		runGit("add", ".")
		runGit("commit", "-m", "co-change metrics "+v)
	}

	policy := reviewpolicy.LoadRepoPolicy(dir)
	if policy.EffectivePlanPreflight() != reviewpolicy.PlanPreflightModeWarn {
		t.Fatalf("expected warn mode, got %q", policy.EffectivePlanPreflight())
	}

	// 1. Report #3 + git deduplication: api_metrics.go reported ONCE via static deps, not duplicated by git history;
	// git-only co-changed metrics_cache.go still appears via git history; warn mode never mutates Paths.
	orig := []string{"internal/desk/metrics_optimization.go"}
	rows := []Criteria{{Text: "Update optimization metrics", Paths: slices.Clone(orig)}}
	warnings, err := transaction.RunDeskPlanPreflight(t.Context(), dir, policy, rows)
	if err != nil {
		t.Fatalf("warn mode must not return error, got: %v", err)
	}
	if !slices.Equal(rows[0].Paths, orig) {
		t.Fatalf("preflight must not auto-expand Paths: got %v", rows[0].Paths)
	}
	apiMetricsHits, gitCacheHits, depsOpenAPIHits := 0, 0, 0
	for _, w := range warnings {
		if w.Code != "missing_coupled_paths" {
			continue
		}
		if slices.Contains(w.Candidates, "internal/desk/api_metrics.go") {
			apiMetricsHits++
			if !strings.HasPrefix(w.Message, "Проверка зависимостей:") {
				t.Fatalf("expected api_metrics.go from static deps (not duplicated by git), got %+v", w)
			}
		}
		if strings.HasPrefix(w.Message, "История Git:") && slices.Contains(w.Candidates, "internal/desk/metrics_cache.go") {
			gitCacheHits++
		}
		if strings.HasPrefix(w.Message, "Проверка зависимостей:") && slices.Contains(w.Candidates, "web/openapi.json") {
			depsOpenAPIHits++
		}
	}
	if apiMetricsHits != 1 || gitCacheHits != 1 || depsOpenAPIHits != 1 {
		t.Fatalf("unexpected dedup counts apiMetrics=%d gitCache=%d openAPI=%d; warnings=%+v", apiMetricsHits, gitCacheHits, depsOpenAPIHits, warnings)
	}

	// 2. Report #8 end-to-end in desk preflight: un-synced required fields warn about web test fixture.
	driftRows := []Criteria{{Text: "Regenerate OpenAPI", Paths: []string{"web/openapi.json", "web/src/api/generated/"}}}
	driftWarn, err := transaction.RunDeskPlanPreflight(t.Context(), dir, policy, driftRows)
	if err != nil {
		t.Fatalf("warn mode must not error on drift: %v", err)
	}
	if !slices.ContainsFunc(driftWarn, func(w openspec.PlanPreflightWarning) bool {
		return w.Code == "missing_coupled_paths" &&
			slices.Contains(w.Candidates, "web/test/app-stream-regression.test.tsx") &&
			strings.Contains(w.Message, "return_codes")
	}) {
		t.Fatalf("expected Report #8 web fixture warning, got %+v", driftWarn)
	}

	// 3. Negative cases: all coupled paths covered OR internal unreferenced helper -> 0 missing_coupled_paths warnings.
	for _, negPaths := range [][]string{
		{"internal/desk/metrics_optimization.go", "internal/desk/api_metrics.go", "internal/desk/http.go", "internal/desk/metrics_cache.go", "internal/desk/day_summary.go", "web/openapi.json", "web/src/api/generated/", "web/test/app-stream-regression.test.tsx"},
		{"internal/desk/", "web/"},
		{"internal/desk/internal_helper.go"},
	} {
		negWarn, err := transaction.RunDeskPlanPreflight(t.Context(), dir, policy, []Criteria{{Text: "Covered scope", Paths: negPaths}})
		if err != nil {
			t.Fatalf("unexpected error for %v: %v", negPaths, err)
		}
		for _, w := range negWarn {
			if w.Code == "missing_coupled_paths" {
				t.Fatalf("unexpected missing_coupled_paths for %v: %+v", negPaths, w)
			}
		}
	}
}
