package transaction

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/desktest"
	"vernier/internal/desk/reviewpolicy"
	"vernier/internal/eval"
	"vernier/internal/gitcheck"
	"vernier/internal/openspec"
)

func TestValidatePlanOpenSpecDependencies(t *testing.T) {
	t.Parallel()

	const prefix = "openspec/changes/add-export/"
	bundle := &openspec.Bundle{
		Change: "add-export",
		Files: []openspec.File{
			{Path: "docs/adr/ADR-0001-export.md"},
			{Path: "openspec/architecture.yaml"},
			{Path: prefix + "proposal.md"},
			{Path: prefix + "specs/mail/spec.md"},
		},
	}

	// Split ownership of pinned OpenSpec files across R1 and R2 creates an implicit mutual dependency cycle.
	err := validatePlanOpenSpecDependencies(bundle, []Criteria{
		{Text: "Proposal", Paths: []string{prefix + "proposal.md"}},
		{Text: "Specs", Paths: []string{prefix + "specs/"}},
	})
	if err == nil || !strings.Contains(err.Error(), "циклическая зависимость") || !strings.Contains(err.Error(), "OpenSpec") {
		t.Fatalf("expected OpenSpec cycle error for split ownership, got %v", err)
	}

	// Explicit dependency from OpenSpec owner R1 to code part R2 creates a cycle with implicit OpenSpec readiness.
	err = validatePlanOpenSpecDependencies(bundle, []Criteria{
		{Text: "Spec", Paths: []string{prefix}, Depends: []string{"R2"}},
		{Text: "Code", Paths: []string{"src/"}},
	})
	if err == nil || !strings.Contains(err.Error(), "циклическая зависимость") || !strings.Contains(err.Error(), "OpenSpec") {
		t.Fatalf("expected OpenSpec cycle error for reverse dependency, got %v", err)
	}

	// Single OpenSpec owner R1 with code in R2 is acyclic and accepted.
	if err := validatePlanOpenSpecDependencies(bundle, []Criteria{
		{Text: "Spec", Paths: []string{prefix}},
		{Text: "Code", Paths: []string{"src/"}},
	}); err != nil {
		t.Fatalf("expected valid single-owner OpenSpec plan, got %v", err)
	}

	// Single OpenSpec owner R2 with code in R1 is acyclic and accepted.
	if err := validatePlanOpenSpecDependencies(bundle, []Criteria{
		{Text: "Code", Paths: []string{"src/"}},
		{Text: "Spec", Paths: []string{prefix}},
	}); err != nil {
		t.Fatalf("expected valid R2-owner OpenSpec plan, got %v", err)
	}

	// Nil bundle imposes no implicit OpenSpec dependencies.
	if err := validatePlanOpenSpecDependencies(nil, []Criteria{
		{Text: "Proposal", Paths: []string{prefix + "proposal.md"}},
		{Text: "Specs", Paths: []string{prefix + "specs/"}},
	}); err != nil {
		t.Fatalf("expected nil error without OpenSpec bundle, got %v", err)
	}

	// Single initial owner R1 covers the whole OpenSpec bundle, while R2 and R3 depend on R1
	// and re-touch distinct OpenSpec files; the plan is executable and must be accepted.
	if err := validatePlanOpenSpecDependencies(bundle, []Criteria{
		{Text: "Contract", Paths: []string{prefix, "docs/adr/ADR-0001-export.md", "openspec/architecture.yaml"}},
		{Text: "Code and proposal update", Paths: []string{"src/export.go", prefix + "proposal.md"}, Depends: []string{"R1"}},
		{Text: "Tests and specs update", Paths: []string{"src/export_test.go", prefix + "specs/"}, Depends: []string{"R1"}},
	}); err != nil {
		t.Fatalf("expected executable single-owner-first plan with follow-up OpenSpec touches to pass, got %v", err)
	}

	// Real cycle across split OpenSpec owners (proposal.md vs tasks.md with no common initial provider).
	tasksBundle := &openspec.Bundle{
		Change: "add-export",
		Files: []openspec.File{
			{Path: prefix + "proposal.md"},
			{Path: prefix + "tasks.md"},
		},
	}
	err = validatePlanOpenSpecDependencies(tasksBundle, []Criteria{
		{Text: "Proposal", Paths: []string{prefix + "proposal.md"}},
		{Text: "Tasks", Paths: []string{prefix + "tasks.md"}},
	})
	if err == nil || !strings.Contains(err.Error(), "циклическая зависимость") || !strings.Contains(err.Error(), "OpenSpec") {
		t.Fatalf("expected OpenSpec cycle error when R1 owns only proposal.md and R2 owns only tasks.md, got %v", err)
	}

	// Explicit cycle R1 -> R2 -> R1 must be rejected.
	err = validatePlanOpenSpecDependencies(bundle, []Criteria{
		{Text: "Part 1", Paths: []string{prefix, "src/a.go"}, Depends: []string{"R2"}},
		{Text: "Part 2", Paths: []string{"src/b.go"}, Depends: []string{"R1"}},
	})
	if err == nil || !strings.Contains(err.Error(), "циклическая зависимость") || !strings.Contains(err.Error(), "OpenSpec") {
		t.Fatalf("expected cycle error for explicit R1 -> R2 -> R1 cycle, got %v", err)
	}
}

func runPlanGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.CommandContext(
		t.Context(),
		"git",
		append([]string{"-C", dir, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgSign=false"}, args...)...,
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
}

func writePlanTestFile(t *testing.T, root, rel, body string) {
	t.Helper()
	full := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(full), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestValidatePlanSpecCustomPrefix(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writePlanTestFile(t, dir, ".vernier/policy.yaml", "project:\n  task_prefix: APP\n")

	w := Work{
		Context: t.Context(),
		Services: &Services{
			Project: "r",
			Repos:   map[string]gitcheck.Repository{"r": {Key: "r", Path: dir, Branch: "main"}},
		},
	}
	if got := w.effectiveTaskPrefix("r"); got != "APP" {
		t.Fatalf("effectiveTaskPrefix(r) = %q, want APP", got)
	}
	if got := (Work{}).effectiveTaskPrefix("r"); got != "VRN" {
		t.Fatalf("default effectiveTaskPrefix = %q, want VRN", got)
	}

	rows := []Criteria{
		{Text: "Part 1", Paths: []string{"pkg/a.go"}},
		{Text: "Part 2", Paths: []string{"pkg/b.go"}, Depends: []string{"APP-101:R1", "APP-102:R1"}},
	}
	if err := w.normalizePlanCriteria("t1", "r", 101, rows); err != nil {
		t.Fatalf("normalizePlanCriteria with APP prefix failed: %v", err)
	}
	if len(rows[1].Depends) != 2 || rows[1].Depends[0] != "APP-102:R1" || rows[1].Depends[1] != "R1" {
		t.Fatalf("unexpected normalized APP depends: %+v", rows[1].Depends)
	}

	makeBundle := func(taskKey string) *openspec.Bundle {
		return &openspec.Bundle{
			Change: "add-export",
			Files: []openspec.File{
				{Path: "docs/adr/ADR-0001-export.md", Body: "---\nstatus: proposed\naffects_c4: [desk]\ncapabilities: [mail]\n---\n# ADR-0001: Export\n"},
				{Path: "openspec/architecture.yaml", Body: "components:\n  - {id: desk, capabilities: [mail]}\n"},
				{Path: "openspec/changes/add-export/proposal.md", Body: "---\ntask: " + taskKey + "\nadrs: [ADR-0001]\n---\n# Export\n"},
				{Path: "openspec/changes/add-export/specs/mail/spec.md", Body: "## ADDED Requirements\n\n### Requirement: Export\nSystem SHALL export.\n#### Scenario: Example\n- **WHEN** asked\n- **THEN** export\n"},
			},
		}
	}

	// In an APP-prefixed repo, a bundle targeting VRN-101 must be rejected.
	vrnCmd := Command{OpenSpec: makeBundle("VRN-101")}
	if err := w.validatePlanSpec(&vrnCmd, "r", 101); err == nil {
		t.Fatal("expected validatePlanSpec to reject VRN-101 bundle in APP-prefixed repository")
	}

	// In an APP-prefixed repo, validatePlanSpec must validate against APP-101, never hardcoded VRN-101.
	appCmd := Command{OpenSpec: makeBundle("APP-101")}
	if err := w.validatePlanSpec(&appCmd, "r", 101); err != nil && strings.Contains(err.Error(), "VRN-101") {
		t.Fatalf("validatePlanSpec used hardcoded VRN-101 instead of APP-101: %v", err)
	}
}

func TestValidatePlanOpenSpecBaseAwareMissingOwner(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	const (
		manifestPath = "openspec/architecture.yaml"
		adrPath      = "docs/adr/ADR-0001-export.md"
		prefix       = "openspec/changes/add-export/"
		proposalBody = "---\ntask: VRN-101\nadrs: [ADR-0001]\n---\n# Export\n"
		deltaBody    = "## ADDED Requirements\n\n### Requirement: Export\nSystem SHALL export data.\n#### Scenario: Example\n- **WHEN** asked\n- **THEN** export\n"
	)
	manifestBody := "components:\n  - {id: desk, capabilities: [mail]}\n"
	adrBody := "---\nstatus: proposed\naffects_c4: [desk]\ncapabilities: [mail]\n---\n# ADR-0001: Export\n"

	writePlanTestFile(t, dir, manifestPath, manifestBody)
	writePlanTestFile(t, dir, adrPath, adrBody)
	runPlanGit(t, dir, "init", "--template=", "-b", "main")
	runPlanGit(t, dir, "add", manifestPath, adrPath)
	runPlanGit(t, dir, "commit", "-m", "base")

	bundle := &openspec.Bundle{
		Change: "add-export",
		Files: []openspec.File{
			{Path: adrPath, Body: adrBody},
			{Path: manifestPath, Body: manifestBody},
			{Path: prefix + "proposal.md", Body: proposalBody},
			{Path: prefix + "specs/mail/spec.md", Body: deltaBody},
		},
	}

	w := Work{
		Context: t.Context(),
		Services: &Services{
			Project: "r",
			Repos:   map[string]gitcheck.Repository{"r": {Key: "r", Path: dir, Branch: "main"}},
		},
	}

	// Missing spec.md on base with no owning part must be rejected with the missing path.
	rowsMissing := []Criteria{
		{Text: "Proposal", Paths: []string{prefix + "proposal.md"}},
		{Text: "Code", Paths: []string{"src/export.go"}},
		{Text: "Tests", Paths: []string{"src/export_test.go"}},
	}
	err := w.validatePlanOpenSpecDependencies("r", "main", bundle, rowsMissing)
	if err == nil || !strings.Contains(err.Error(), prefix+"specs/mail/spec.md") {
		t.Fatalf("expected missing OpenSpec owner error naming %sspecs/mail/spec.md, got %v", prefix, err)
	}

	// Single-row plan missing spec.md on base must also be rejected.
	err = w.validatePlanOpenSpecDependencies("r", "main", bundle, rowsMissing[:1])
	if err == nil || !strings.Contains(err.Error(), prefix+"specs/mail/spec.md") {
		t.Fatalf("expected single-row missing OpenSpec owner error naming %sspecs/mail/spec.md, got %v", prefix, err)
	}

	// Without repo services, validation stays backward-compatible.
	if err := (Work{}).validatePlanOpenSpecDependencies("r", "main", bundle, rowsMissing); err != nil {
		t.Fatalf("expected nil error when repo services are unavailable, got %v", err)
	}

	// Committing stale spec.md on main still requires an owning part because content differs.
	writePlanTestFile(t, dir, prefix+"specs/mail/spec.md", strings.Replace(deltaBody, "export data", "export old", 1))
	runPlanGit(t, dir, "add", prefix+"specs/mail/spec.md")
	runPlanGit(t, dir, "commit", "-m", "stale spec")
	err = w.validatePlanOpenSpecDependencies("r", "main", bundle, rowsMissing)
	if err == nil || !strings.Contains(err.Error(), prefix+"specs/mail/spec.md") {
		t.Fatalf("expected modified base spec without owner to be rejected, got %v", err)
	}

	// Once main has the exact pinned spec.md, a plan without a spec owner is valid.
	writePlanTestFile(t, dir, prefix+"specs/mail/spec.md", deltaBody)
	runPlanGit(t, dir, "add", prefix+"specs/mail/spec.md")
	runPlanGit(t, dir, "commit", "-m", "exact pinned spec")
	if err := w.validatePlanOpenSpecDependencies("r", "main", bundle, rowsMissing); err != nil {
		t.Fatalf("expected plan without spec owner to pass when main matches pinned spec, got %v", err)
	}
}

type planTestBranches struct{ repo gitcheck.Repository }

func (b planTestBranches) ActiveRepo() (gitcheck.Repository, bool)               { return b.repo, true }
func (b planTestBranches) ActiveBranch() string                                  { return b.repo.Branch }
func (b planTestBranches) RepoForBranch(_, _ string) (gitcheck.Repository, bool) { return b.repo, true }
func (b planTestBranches) LoadActivePolicy() reviewpolicy.RiskPolicy             { return reviewpolicy.DefaultRiskPolicy() }

type planRunEnv struct {
	t                 *testing.T
	pool              *pgxpool.Pool
	services          *Services
	wt1, wt2, baseSHA string
	rev               int64
}

func newPlanRunEnv(t *testing.T, suite *desktest.Suite) *planRunEnv {
	t.Helper()
	_, pool := suite.Database(t, desktest.Project)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repoDir, wt1, wt2 := filepath.Join(root, "repo"), filepath.Join(root, "wt-r1"), filepath.Join(root, "wt-r2")
	writePlanTestFile(t, repoDir, "README.md", "base\n")
	runPlanGit(t, repoDir, "init", "--template=", "-b", "main")
	runPlanGit(t, repoDir, "add", "README.md")
	runPlanGit(t, repoDir, "commit", "-m", "base")
	baseSHA := gitOutPlanTest(t, repoDir, "rev-parse", "HEAD")
	runPlanGit(t, repoDir, "worktree", "add", "-b", "feat/r1", wt1, "main")
	runPlanGit(t, repoDir, "worktree", "add", "-b", "feat/r2", wt2, "main")
	repo := gitcheck.Repository{Key: "r", Path: repoDir, Branch: "main"}
	desktest.MustExec(t, t.Context(), pool, `CREATE TABLE IF NOT EXISTS desk_project (repo text PRIMARY KEY, project_id uuid NOT NULL DEFAULT gen_random_uuid(), repository_id uuid NOT NULL DEFAULT gen_random_uuid(), base_branch text NOT NULL DEFAULT '', active_branch text NOT NULL DEFAULT '')`)
	desktest.MustExec(t, t.Context(), pool, `INSERT INTO desk_project (repo, base_branch, active_branch) VALUES ('r', 'main', 'main') ON CONFLICT DO NOTHING`)
	services := &Services{
		DB:             pool,
		Project:        "r",
		Repos:          map[string]gitcheck.Repository{"r": repo},
		BranchResolver: planTestBranches{repo: repo},
	}
	return &planRunEnv{t: t, pool: pool, services: services, wt1: wt1, wt2: wt2, baseSHA: baseSHA, rev: 1}
}

func gitOutPlanTest(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(
		t.Context(), "git",
		append([]string{"-C", dir, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgSign=false"}, args...)...,
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func (e *planRunEnv) mustApply(cmd Command) Result {
	e.t.Helper()
	var out Result
	err := pgx.BeginFunc(e.t.Context(), e.pool, func(tx pgx.Tx) error {
		taskID, err := e.services.NewWork(e.t.Context(), tx).Apply(cmd, &out, nil)
		if err != nil {
			return err
		}
		out.Task = taskID
		q := dbgen.New(tx)
		rev, err := q.BumpDeskRev(e.t.Context())
		if err != nil {
			return err
		}
		if taskID != "" {
			if _, err := q.BumpItemRev(e.t.Context(), dbgen.BumpItemRevParams{TaskID: taskID, GlobalRev: rev}); err != nil {
				return err
			}
		}
		out.Rev = rev
		e.rev = rev
		return nil
	})
	if err != nil {
		e.t.Fatalf("Apply(%s) failed: %v", cmd.Action, err)
	}
	return out
}

func (e *planRunEnv) runState(runID int64) (planRev int, outcome string, active bool) {
	e.t.Helper()
	var out *string
	var ended bool
	err := e.pool.QueryRow(
		e.t.Context(),
		`SELECT plan_rev, outcome, ended_at IS NOT NULL FROM work_run WHERE id = $1`,
		runID,
	).Scan(&planRev, &out, &ended)
	if err != nil {
		e.t.Fatalf("query work_run %d: %v", runID, err)
	}
	if out != nil {
		outcome = *out
	}
	return planRev, outcome, !ended
}

func (e *planRunEnv) handoffState(handoffID int64) (planRev int, status string) {
	e.t.Helper()
	err := e.pool.QueryRow(
		e.t.Context(),
		`SELECT plan_rev, status FROM run_handoff WHERE id = $1`,
		handoffID,
	).Scan(&planRev, &status)
	if err != nil {
		e.t.Fatalf("query run_handoff %d: %v", handoffID, err)
	}
	return planRev, status
}

func (e *planRunEnv) recordEvalOutcome(taskID string, runID int64, planRev int, part, root, branch, sha, tree string) string {
	e.t.Helper()
	rep := eval.Report{
		CommitSHA: sha, TreeSHA: tree, Passed: true,
		Checks: []eval.CheckResult{{Command: "go test ./pkg/r2", Passed: true}},
	}
	rep.EvidenceSHA256 = eval.ComputeEvidenceSHA256(rep)
	resp, err := e.services.ExecuteRecordCheckOutcome(e.t.Context(), CheckOutcomeRequest{
		Rev: e.rev, Run: runID, Plan: planRev, Task: taskID, Part: part,
		Repo: "r", Root: root, Branch: branch, SHA: sha, TreeSHA: tree,
		Holder: "w2", Source: "evaluate",
		Checks: []CheckOutcomeItem{{
			CheckKey:    "unit",
			Passed:      true,
			EvidenceRef: "sha256:" + rep.EvidenceSHA256,
		}},
	})
	if err != nil {
		e.t.Fatalf("ExecuteRecordCheckOutcome(plan=%d): %v", planRev, err)
	}
	e.rev = resp.Rev
	return eval.FormatEvalScenarioReport(rep)
}

func TestPlanRevisionPreservesUnaffectedRuns(t *testing.T) {
	var suite desktest.Suite
	t.Cleanup(suite.Close)
	env := newPlanRunEnv(t, &suite)

	task := env.mustApply(Command{Action: "create", Title: "Plan revision run preservation", Repo: "r"}).Task
	v1Rows := []Criteria{
		{Text: "Part R1 initial", Paths: []string{"pkg/r1/"}},
		{Text: "Part R2 stable", Paths: []string{"pkg/r2/"}, RequiredChecks: []string{"unit"}},
	}
	p1 := env.mustApply(Command{Action: "plan", Task: task, Spec: "Spec v1", Rows: v1Rows})
	env.mustApply(Command{Action: "approve", ID: p1.Request})

	r1 := env.mustApply(Command{Action: "start", Task: task, Part: "R1", Root: env.wt1, Branch: "feat/r1", SHA: env.baseSHA, Holder: "w1"}).Run
	r2 := env.mustApply(Command{Action: "start", Task: task, Part: "R2", Root: env.wt2, Branch: "feat/r2", SHA: env.baseSHA, Holder: "w2"}).Run

	h1 := env.mustApply(Command{Action: "handoff_offer", Task: task, Run: r1, Part: "R1", Holder: "w1", Recipient: "w1b", Root: env.wt1, Branch: "feat/r1", SHA: env.baseSHA}).Handoff
	h2 := env.mustApply(Command{Action: "handoff_offer", Task: task, Run: r2, Part: "R2", Holder: "w2", Recipient: "w2b", Root: env.wt2, Branch: "feat/r2", SHA: env.baseSHA}).Handoff

	// Present plan v2 modifying R1 via -impact R1 and adding R3, leaving R2 untouched.
	v2Rows := []Criteria{
		{Text: "Part R1 revised", Paths: []string{"pkg/r1/"}},
		{Text: "Part R2 stable", Paths: []string{"pkg/r2/"}, RequiredChecks: []string{"unit"}},
		{Text: "Part R3 added", Paths: []string{"pkg/r3/"}},
	}
	env.mustApply(Command{Action: "plan", Task: task, Spec: "Spec v2", Impact: []string{"R1"}, Rows: v2Rows})

	if _, outcome, active := env.runState(r1); active || outcome != "superseded" {
		t.Fatalf("R1 run after v2 present: active=%v outcome=%q, want superseded", active, outcome)
	}
	if _, h1Status := env.handoffState(h1); h1Status != "cancelled" {
		t.Fatalf("R1 handoff after v2 present: status=%q, want cancelled", h1Status)
	}
	if planRev, outcome, active := env.runState(r2); !active || outcome != "" || planRev != 1 {
		t.Fatalf("R2 run after v2 present: active=%v outcome=%q planRev=%d, want active planRev=1", active, outcome, planRev)
	}
	if h2Plan, h2Status := env.handoffState(h2); h2Plan != 1 || h2Status != "pending" {
		t.Fatalf("R2 handoff after v2 present: plan=%d status=%q, want plan=1 pending", h2Plan, h2Status)
	}

	// Replace unapproved draft v2 with v3 (still modifying R1 only, R2 untouched), then approve v3.
	v3Rows := []Criteria{
		{Text: "Part R1 revised again", Paths: []string{"pkg/r1/"}},
		{Text: "Part R2 stable", Paths: []string{"pkg/r2/"}, RequiredChecks: []string{"unit"}},
		{Text: "Part R3 added", Paths: []string{"pkg/r3/"}},
	}
	p3 := env.mustApply(Command{Action: "plan", Task: task, Replace: true, Spec: "Spec v3", Impact: []string{"R1"}, Rows: v3Rows})
	if planRev, _, active := env.runState(r2); !active || planRev != 1 {
		t.Fatalf("R2 run after v3 replace: active=%v planRev=%d, want active planRev=1", active, planRev)
	}
	env.mustApply(Command{Action: "approve", ID: p3.Request})

	if planRev, outcome, active := env.runState(r2); !active || outcome != "" || planRev != 3 {
		t.Fatalf("R2 run after v3 approve: active=%v outcome=%q planRev=%d, want active planRev=3", active, outcome, planRev)
	}
	if h2Plan, h2Status := env.handoffState(h2); h2Plan != 3 || h2Status != "pending" {
		t.Fatalf("R2 handoff after v3 approve: plan=%d status=%q, want plan=3 pending", h2Plan, h2Status)
	}
	env.mustApply(Command{Action: "handoff_cancel", Task: task, Handoff: h2, Holder: "w2", Body: "keeping run"})

	// Unaffected R2 run can check-write, evaluate, and submit under approved plan v3.
	cw, err := env.services.CheckWrite(t.Context(), WriteRequest{
		Rev: env.rev, Run: r2, Plan: 3, Task: task, Part: "R2",
		Repo: "r", Root: env.wt2, Branch: "feat/r2", SHA: env.baseSHA, Holder: "w2",
		Paths: []string{"pkg/r2/work.go"},
	})
	if err != nil || !cw.Allowed {
		t.Fatalf("CheckWrite on unaffected R2 under plan v3 failed: allowed=%v err=%v", cw.Allowed, err)
	}
	writePlanTestFile(t, env.wt2, "pkg/r2/work.go", "package r2\n")
	runPlanGit(t, env.wt2, "add", "pkg/r2/work.go")
	runPlanGit(t, env.wt2, "commit", "-m", "feat: r2")
	r2SHA := gitOutPlanTest(t, env.wt2, "rev-parse", "HEAD")
	r2Tree := gitOutPlanTest(t, env.wt2, "rev-parse", "HEAD^{tree}")
	report := env.recordEvalOutcome(task, r2, 3, "R2", env.wt2, "feat/r2", r2SHA, r2Tree)

	sub := env.mustApply(Command{
		Action: "submit", Task: task, Part: "R2", Run: r2,
		Root: env.wt2, Branch: "feat/r2", SHA: r2SHA, Holder: "w2", Body: "R2 completed",
		Evidence: []openspec.ScenarioEvidence{{
			Scenario: "unit", Test: "go test ./pkg/r2", Status: openspec.EvidencePassed,
			SHA: r2SHA, TreeSHA: r2Tree, Report: report,
		}},
	})
	var subPlanRev int
	if err := env.pool.QueryRow(t.Context(), `SELECT plan_rev FROM review_request WHERE id = $1`, sub.Request).Scan(&subPlanRev); err != nil || subPlanRev != 3 {
		t.Fatalf("submitted review_request plan_rev=%d err=%v, want 3", subPlanRev, err)
	}
	if planRev, outcome, active := env.runState(r2); active || outcome != "submitted" || planRev != 3 {
		t.Fatalf("R2 run after submit: active=%v outcome=%q planRev=%d, want submitted planRev=3", active, outcome, planRev)
	}

	t.Run("pre_eval_and_affected_basis", func(t *testing.T) {
		runPlanRevisionPreEvalAndAffectedCases(t, &suite)
	})
}

func runPlanRevisionPreEvalAndAffectedCases(t *testing.T, suite *desktest.Suite) {
	env := newPlanRunEnv(t, suite)

	// 1. Pre-plan evaluate outcome remains valid for submit after unaffected plan revision approval.
	task1 := env.mustApply(Command{Action: "create", Title: "Pre-eval survives plan bump", Repo: "r"}).Task
	p1 := env.mustApply(Command{Action: "plan", Task: task1, Rows: []Criteria{
		{Text: "Part R1", Paths: []string{"pkg/r1/"}},
		{Text: "Part R2", Paths: []string{"pkg/r2/"}, RequiredChecks: []string{"unit"}},
	}})
	env.mustApply(Command{Action: "approve", ID: p1.Request})
	r2 := env.mustApply(Command{Action: "start", Task: task1, Part: "R2", Root: env.wt2, Branch: "feat/r2", SHA: env.baseSHA, Holder: "w2"}).Run

	writePlanTestFile(t, env.wt2, "pkg/r2/pre.go", "package r2\n")
	runPlanGit(t, env.wt2, "add", "pkg/r2/pre.go")
	runPlanGit(t, env.wt2, "commit", "-m", "feat: r2 pre-eval")
	r2SHA := gitOutPlanTest(t, env.wt2, "rev-parse", "HEAD")
	r2Tree := gitOutPlanTest(t, env.wt2, "rev-parse", "HEAD^{tree}")
	report := env.recordEvalOutcome(task1, r2, 1, "R2", env.wt2, "feat/r2", r2SHA, r2Tree)

	p2 := env.mustApply(Command{Action: "plan", Task: task1, Rows: []Criteria{
		{Text: "Part R1", Paths: []string{"pkg/r1/"}},
		{Text: "Part R2", Paths: []string{"pkg/r2/"}, RequiredChecks: []string{"unit"}},
		{Text: "Part R3", Paths: []string{"pkg/r3/"}},
	}})
	env.mustApply(Command{Action: "approve", ID: p2.Request})
	if planRev, _, active := env.runState(r2); !active || planRev != 2 {
		t.Fatalf("R2 run after plan v2 approve: active=%v planRev=%d, want active planRev=2", active, planRev)
	}
	env.mustApply(Command{
		Action: "submit", Task: task1, Part: "R2", Run: r2,
		Root: env.wt2, Branch: "feat/r2", SHA: r2SHA, Holder: "w2", Body: "Submitted with pre-v2 eval",
		Evidence: []openspec.ScenarioEvidence{{
			Scenario: "unit", Test: "go test ./pkg/r2", Status: openspec.EvidencePassed,
			SHA: r2SHA, TreeSHA: r2Tree, Report: report,
		}},
	})

	// 2. Changing paths, required_checks, or spec without -impact MUST supersede affected runs.
	for _, tc := range []struct {
		name string
		v2   Command
	}{
		{
			name: "paths_changed",
			v2: Command{Action: "plan", Rows: []Criteria{
				{Text: "Part R1", Paths: []string{"pkg/r1/", "pkg/r1_extra/"}},
			}},
		},
		{
			name: "required_checks_changed",
			v2: Command{Action: "plan", Rows: []Criteria{
				{Text: "Part R1", Paths: []string{"pkg/r1/"}, RequiredChecks: []string{"unit"}},
			}},
		},
		{
			name: "spec_changed_without_impact",
			v2: Command{Action: "plan", Spec: "Spec changed globally", Rows: []Criteria{
				{Text: "Part R1", Paths: []string{"pkg/r1/"}},
			}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tk := env.mustApply(Command{Action: "create", Title: tc.name, Repo: "r"}).Task
			pr1 := env.mustApply(Command{Action: "plan", Task: tk, Spec: "Spec v1", Rows: []Criteria{
				{Text: "Part R1", Paths: []string{"pkg/r1/"}},
			}})
			env.mustApply(Command{Action: "approve", ID: pr1.Request})
			runID := env.mustApply(Command{Action: "start", Task: tk, Part: "R1", Root: env.wt1, Branch: "feat/r1", SHA: env.baseSHA, Holder: "w1"}).Run
			cmd := tc.v2
			cmd.Task = tk
			env.mustApply(cmd)
			if _, outcome, active := env.runState(runID); active || outcome != "superseded" {
				t.Fatalf("%s: run active=%v outcome=%q, want superseded", tc.name, active, outcome)
			}
		})
	}
}
