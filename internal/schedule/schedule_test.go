package schedule

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"vernier/internal/openspec"
)

func initTestRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Tester",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Tester",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(repo, "keep.go"), []byte("package keep\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "old.go"), []byte("package old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", ".")
	run("commit", "-m", "init")
	return repo
}

func TestMWISSelectsOptimalBatchAndRespectsPriority(t *testing.T) {
	t.Parallel()
	snap := Snapshot{
		Rev: 10,
		Tasks: []Task{
			{
				ID: "t1", Number: 1, Title: "P1 · wide", Kind: "work", Repo: "r", Branch: "main", State: "results_due", Verdict: "approve", Plan: 1,
				Parts: []PartSpec{{Key: "R1", State: "missing", Paths: []string{"pkg/"}}},
			},
			{
				ID: "t2", Number: 2, Title: "P1 · leaf a", Kind: "work", Repo: "r", Branch: "main", State: "results_due", Verdict: "approve", Plan: 1,
				Parts: []PartSpec{{Key: "R1", State: "missing", Paths: []string{"pkg/a.go"}}},
			},
			{
				ID: "t3", Number: 3, Title: "P1 · leaf b", Kind: "work", Repo: "r", Branch: "main", State: "results_due", Verdict: "approve", Plan: 1,
				Parts: []PartSpec{{Key: "R1", State: "missing", Paths: []string{"pkg/b.go"}}},
			},
		},
	}
	report := Build(t.Context(), snap, "", Options{})
	if len(report.Compatible) != 2 {
		t.Fatalf("expected 2 compatible leaves, got %+v", report.Compatible)
	}
	if report.Compatible[0].Task != "VRN-2" || report.Compatible[1].Task != "VRN-3" {
		t.Fatalf("unexpected compatible order: %+v", report.Compatible)
	}
	if len(report.Waiting) != 1 || report.Waiting[0].Task != "VRN-1" {
		t.Fatalf("expected VRN-1 waiting due to path conflict, got %+v", report.Waiting)
	}
}

func TestStackBaseAndPlanPathDrift(t *testing.T) {
	repo := initTestRepo(t)
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Tester",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Tester",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}

	// Create accepted unmerged R1 branch.
	run("checkout", "-b", "feat/vrn-1-r1")
	if err := os.WriteFile(filepath.Join(repo, "r1.go"), []byte("package r1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "r1.go")
	run("commit", "-m", "r1 work")
	r1SHA := run("rev-parse", "HEAD")

	// Switch back to main and delete old.go to cause path drift.
	run("checkout", "main")
	run("rm", "old.go")
	run("commit", "-m", "delete old.go")

	snap := Snapshot{
		Rev:   7,
		Repos: map[string]Repo{"repo": {Path: repo, Branch: "main"}},
		Tasks: []Task{
			{
				ID: "t1", Number: 1, Title: "P1 · stacked", Kind: "work", Repo: "repo", Branch: "main", State: "results_due", Verdict: "approve", Plan: 1,
				Parts: []PartSpec{
					{Key: "R1", State: "accepted", Paths: []string{"r1.go"}, Commits: map[string]string{"repo": r1SHA}, Due: []string{"repo"}},
					{Key: "R2", State: "missing", Paths: []string{"keep.go"}, Depends: []string{"R1"}},
				},
				History: []Review{
					{ID: 10, Plan: 1, Key: "R1", Commits: map[string]string{"repo": r1SHA}, Checkout: &Checkout{Branch: "feat/vrn-1-r1"}},
				},
			},
			{
				ID: "t2", Number: 2, Title: "P1 · drifted", Kind: "work", Repo: "repo", Branch: "main", State: "results_due", Verdict: "approve", Plan: 1,
				Parts: []PartSpec{
					{Key: "R1", State: "missing", Paths: []string{"old.go"}},
				},
			},
		},
	}

	report := Build(context.Background(), snap, "", Options{})
	if len(report.Compatible) != 1 || report.Compatible[0].Task != "VRN-1" || report.Compatible[0].Part != "R2" {
		t.Fatalf("expected VRN-1 R2 compatible, got %+v", report.Compatible)
	}
	if report.Compatible[0].StackBase == nil || report.Compatible[0].StackBase.Branch != "feat/vrn-1-r1" {
		t.Fatalf("expected stack_base on feat/vrn-1-r1, got %+v", report.Compatible[0].StackBase)
	}
	if len(report.Waiting) != 1 || report.Waiting[0].Task != "VRN-2" || report.Waiting[0].Reasons[0].Code != "plan_path_drift" {
		t.Fatalf("expected VRN-2 blocked with plan_path_drift, got %+v", report.Waiting)
	}
}

func TestDecodeSnapshot(t *testing.T) {
	t.Parallel()
	raw := []byte(`{"rev":42,"tasks":[{"id":"u1","number":9,"title":"P0 · fix","kind":"work","repo":"r","branch":"main","state":"results_due","verdict":"approve","plan":1,"parts":[{"key":"R1","state":"missing","paths":["a.go"]}]}]}`)
	snap, err := DecodeSnapshot(raw, map[string]Repo{"r": {Path: "/tmp/repo", Branch: "main"}})
	if err != nil {
		t.Fatalf("DecodeSnapshot: %v", err)
	}
	if snap.Rev != 42 || len(snap.Tasks) != 1 || snap.Tasks[0].Key() != "VRN-9" || Priority(snap.Tasks[0].Title) != 0 {
		t.Fatalf("unexpected decoded snapshot: %+v", snap)
	}
	if _, err := DecodeSnapshot([]byte(`{invalid`), nil); err == nil {
		t.Fatal("expected error for invalid JSON")
	}
}

func TestPartSpecHelpersAndUtilities(t *testing.T) {
	t.Parallel()

	for _, st := range []string{"missing", "stale", "resubmit", "returned"} {
		if !(PartSpec{State: st}).Unfinished() {
			t.Errorf("expected state %q to be Unfinished", st)
		}
	}
	for _, st := range []string{"review", "accepted", ""} {
		if (PartSpec{State: st}).Unfinished() {
			t.Errorf("expected state %q not to be Unfinished", st)
		}
	}

	critCases := []struct {
		ref  *CriticalRef
		want string
	}{
		{nil, ""},
		{&CriticalRef{Status: "approved"}, ""},
		{&CriticalRef{Status: "pending"}, "wait_critical"},
		{&CriticalRef{Status: "returned"}, "request_critical"},
		{&CriticalRef{Status: "renew"}, "request_critical"},
		{&CriticalRef{Status: "unauthorized"}, "check_authority"},
		{&CriticalRef{Status: "custom"}, "inspect"},
	}
	for _, tc := range critCases {
		if got := (PartSpec{Critical: tc.ref}).CriticalStep(); got != tc.want {
			t.Errorf("CriticalStep(%+v) = %q, want %q", tc.ref, got, tc.want)
		}
	}

	if PartOrder("R1") != 1 || PartOrder("R12") != 12 || PartOrder("custom") != 1<<30 {
		t.Fatalf("unexpected PartOrder values: R1=%d R12=%d custom=%d", PartOrder("R1"), PartOrder("R12"), PartOrder("custom"))
	}
	if got := JoinReasonMessages([]Reason{{Message: "a"}, {Message: ""}, {Message: "b"}}); got != "a; b" {
		t.Fatalf("JoinReasonMessages = %q, want %q", got, "a; b")
	}
	if !ScopeCoversPath([]string{"pkg/"}, "pkg/sub/a.go") || !ScopeCoversPath([]string{"a.go"}, "a.go") || ScopeCoversPath([]string{"pkg/"}, "cmd/a.go") {
		t.Fatal("unexpected ScopeCoversPath result")
	}
}

func TestCollectActiveRunsSortingAndHolders(t *testing.T) {
	t.Parallel()

	tasks := []Task{
		{ID: "g", Number: 1, Kind: "group", State: "results_due", Runs: []Run{{ID: 1, Part: "R1", Holder: "h1"}}},
		{ID: "done", Number: 2, Kind: "work", State: "evidence_complete", Runs: []Run{{ID: 2, Part: "R1", Holder: "h2"}}},
		{
			ID: "t3", Number: 3, Kind: "work", Repo: "r", State: "results_due",
			Parts: []PartSpec{{Key: "R1", Paths: []string{"a.go"}}, {Key: "R2", Paths: []string{"b.go"}}},
			Runs: []Run{
				{ID: 12, Part: "R2", Holder: "beta"},
				{ID: 10, Part: "R1", Holder: "   "},
				{ID: 11, Part: "R1", Holder: "alpha"},
			},
		},
	}

	active, busy, byPart, byHolder := CollectActiveRuns(tasks)
	if len(active) != 3 {
		t.Fatalf("expected 3 active runs, got %+v", active)
	}
	if active[0].Run != 10 || active[0].Holder != "agent" || active[1].Run != 11 || active[2].Run != 12 {
		t.Fatalf("unexpected active run ordering/defaults: %+v", active)
	}
	if len(busy) != 3 || busy[0].Holder != "agent" || busy[1].Holder != "alpha" || busy[2].Holder != "beta" {
		t.Fatalf("unexpected busy holder ordering: %+v", busy)
	}
	if _, ok := byPart[[2]string{"VRN-3", "R2"}]; !ok {
		t.Fatal("expected VRN-3:R2 in activeByTaskPart")
	}
	if byHolder["alpha"].Run != 11 {
		t.Fatalf("expected alpha run 11, got %+v", byHolder["alpha"])
	}
}

func TestUnmetDependenciesAllForms(t *testing.T) {
	t.Parallel()

	t1 := Task{
		Number: 1, Verdict: "approve", State: "results_due",
		Parts: []PartSpec{
			{Key: "R1", State: "accepted"},
			{Key: "R2", State: "review"},
			{Key: "R3", State: "missing", Depends: []string{" ", "r1", "R2", "R9", "VRN-2:R1", "VRN-2:R2", "VRN-3", "VRN-4", "VRN-99"}},
		},
	}
	byKey := map[string]Task{
		"VRN-1": t1,
		"VRN-2": {
			Number: 2, Verdict: "approve", State: "results_due",
			Parts: []PartSpec{{Key: "R1", State: "accepted"}, {Key: "R2", State: "missing"}},
		},
		"VRN-3": {Number: 3, State: "evidence_complete"},
		"VRN-4": {Number: 4, State: "results_due"},
	}

	reasons := UnmetDependencies(t1, t1.Parts[2], byKey)
	gotDeps := make([]string, 0, len(reasons))
	for _, r := range reasons {
		if r.Code != "dependency" || len(r.Depends) != 1 {
			t.Fatalf("unexpected dependency reason: %+v", r)
		}
		gotDeps = append(gotDeps, r.Depends[0]+":"+r.Status)
	}
	want := []string{"R2:review", "R9:missing", "VRN-2:R2:missing", "VRN-4:results_due", "VRN-99:missing"}
	if !slices.Equal(gotDeps, want) {
		t.Fatalf("got unmet deps %v, want %v", gotDeps, want)
	}
}

func TestApprovedOpenSpecAndReadinessBlocker(t *testing.T) {
	t.Parallel()

	bundle := &openspec.Bundle{
		Files: []openspec.File{
			{Path: "openspec/a.yaml"},
			{Path: "openspec/b.yaml"},
			{Path: "openspec/self.yaml"},
		},
	}
	task := Task{
		Number: 7, Repo: "r", Plan: 2, Request: 50,
		Parts: []PartSpec{
			{Key: "R1", State: "missing", Paths: []string{"openspec/a.yaml"}},
			{Key: "R2", State: "accepted", Paths: []string{"openspec/b.yaml"}},
			{Key: "R3", State: "review", Paths: []string{"openspec/"}},
			{Key: "R4", State: "missing", Paths: []string{"openspec/self.yaml", "pkg/x.go"}},
		},
		History: []Review{
			{ID: 40, Plan: 1, OpenSpec: &openspec.Bundle{}},
			{ID: 50, Plan: 2, OpenSpec: bundle},
		},
	}

	if got := ApprovedOpenSpec(task); got != bundle {
		t.Fatalf("ApprovedOpenSpec did not return matching bundle: %+v", got)
	}
	if got := ApprovedOpenSpec(Task{Plan: 2}); got != nil {
		t.Fatalf("expected nil OpenSpec for empty history, got %+v", got)
	}

	// R4 needs openspec/a.yaml provided by unaccepted R1 and R3 (plural verb, sorted providers);
	// openspec/b.yaml is already accepted in R2; openspec/self.yaml is covered by R4 itself.
	reason := OpenSpecReadinessBlocker(task, task.Parts[3], bundle)
	if reason == nil || reason.Code != "openspec_not_ready" {
		t.Fatalf("expected openspec_not_ready, got %+v", reason)
	}
	if !slices.Equal(reason.Files, []string{"openspec/a.yaml"}) || !slices.Equal(reason.Providers, []string{"R1", "R3"}) {
		t.Fatalf("unexpected OpenSpec blocker details: %+v", reason)
	}
	if !strings.Contains(reason.Message, "ещё не приняты") {
		t.Fatalf("expected plural message for 2 providers, got %q", reason.Message)
	}

	// Single provider -> singular verb
	taskSingle := task
	taskSingle.Parts = []PartSpec{task.Parts[0], task.Parts[3]}
	if r := OpenSpecReadinessBlocker(taskSingle, taskSingle.Parts[1], bundle); r == nil || !strings.Contains(r.Message, "ещё не принята") {
		t.Fatalf("expected singular message for 1 provider, got %+v", r)
	}
	if r := OpenSpecReadinessBlocker(task, task.Parts[3], nil); r != nil {
		t.Fatalf("expected nil blocker for nil bundle, got %+v", r)
	}
}

func TestBuildReasonsHolderAndDeterminism(t *testing.T) {
	t.Parallel()

	tasks := []Task{
		{
			ID: "t3", Number: 3, Title: "P1 · busy and active conflict", Kind: "work", Repo: "r", Branch: "main", State: "results_due", Verdict: "approve", Plan: 1,
			Parts: []PartSpec{
				{Key: "R2", State: "missing", Paths: []string{"active.go"}},
				{Key: "R1", State: "missing", Paths: []string{"free1.go"}, Critical: &CriticalRef{Status: "pending", Letter: 99}},
			},
		},
		{
			ID: "t1", Number: 1, Title: "P1 · active holder", Kind: "work", Repo: "r", Branch: "main", State: "results_due", Verdict: "approve", Plan: 1,
			Parts: []PartSpec{
				{Key: "R1", State: "missing", Paths: []string{"active.go"}},
				{Key: "R2", State: "accepted", Paths: []string{"done.go"}},
			},
			Runs: []Run{{ID: 5, Part: "R1", Holder: "worker-a", Branch: "b1"}},
		},
		{
			ID: "t2", Number: 2, Title: "P0 · ready", Kind: "work", Repo: "r", Branch: "main", State: "results_due", Verdict: "approve", Plan: 1,
			Parts: []PartSpec{
				{Key: "R1", State: "missing", Paths: []string{"clean.go"}},
			},
		},
		{ID: "g1", Number: 4, Kind: "group", State: "results_due", Verdict: "approve"},
	}

	// Nil context + busy requested holder blocks even clean P0 task with holder_busy.
	var nilCtx context.Context
	busyRep := Build(nilCtx, Snapshot{Rev: 3, Tasks: tasks}, " worker-a ", Options{})
	if len(busyRep.Compatible) != 0 || busyRep.Holder != "worker-a" {
		t.Fatalf("expected no compatible parts when holder is busy, got %+v", busyRep)
	}

	// Free holder (and "agent") allows VRN-2:R1; VRN-3:R1 blocked by critical_l3; VRN-3:R2 blocked by active path_conflict.
	repA := Build(t.Context(), Snapshot{Rev: 3, Tasks: tasks}, "agent", Options{})
	if len(repA.Compatible) != 1 || repA.Compatible[0].Task != "VRN-2" {
		t.Fatalf("expected VRN-2:R1 compatible, got %+v", repA.Compatible)
	}
	if len(repA.Waiting) != 2 || repA.Waiting[0].Part != "R1" || repA.Waiting[0].Reasons[0].Code != "critical_l3" || repA.Waiting[1].Reasons[0].Code != "path_conflict" {
		t.Fatalf("unexpected waiting list: %+v", repA.Waiting)
	}

	// Reversed task order must yield identical Compatible and Waiting order (determinism).
	revTasks := slices.Clone(tasks)
	slices.Reverse(revTasks)
	repB := Build(t.Context(), Snapshot{Rev: 3, Tasks: revTasks}, "agent", Options{})
	if len(repA.Compatible) != len(repB.Compatible) || len(repA.Waiting) != len(repB.Waiting) {
		t.Fatalf("non-deterministic report lengths: A=%+v B=%+v", repA, repB)
	}
	for i := range repA.Waiting {
		if repA.Waiting[i].Task != repB.Waiting[i].Task || repA.Waiting[i].Part != repB.Waiting[i].Part {
			t.Fatalf("non-deterministic waiting order at %d: %+v vs %+v", i, repA.Waiting[i], repB.Waiting[i])
		}
	}
}

func TestOpenSpecSplitOwnershipAvoidsDeadlock(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	const prefix = "openspec/changes/add-export/"
	const proposalBody = "---\ntask: VRN-101\nadrs: [ADR-0001]\n---\n# Export\n"
	const deltaBody = "## ADDED Requirements\n\n### Requirement: Export\nSystem SHALL export data.\n#### Scenario: Example\n- **WHEN** asked\n- **THEN** export\n"
	files := map[string]string{
		"openspec/architecture.yaml":  "components:\n  - {id: desk, capabilities: [mail]}\n",
		"docs/adr/ADR-0001-export.md": "---\nstatus: proposed\naffects_c4: [desk]\ncapabilities: [mail]\n---\n# ADR-0001: Export\n",
		prefix + "proposal.md":        proposalBody,
		prefix + "specs/mail/spec.md": deltaBody,
		prefix + "design.md":          "# Design",
		prefix + "tasks.md":           "- [ ] Export",
	}
	for path, body := range files {
		name := filepath.Join(dir, path)
		if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	b, err := openspec.Change(dir, "add-export", "VRN-101")
	if err != nil {
		t.Fatal(err)
	}
	if err = b.Validate("VRN-101"); err != nil {
		t.Fatal(err)
	}

	// Split ownership: R1 owns proposal.md, R2 owns specs/ -> R1 must be runnable and R2 waits on R1.
	task := Task{
		Number: 101, Repo: "r", Branch: "main", Plan: 1, Request: 1, State: "results_due", Verdict: "approve",
		History: []Review{{ID: 1, Plan: 1, OpenSpec: &b}},
		Parts: []PartSpec{
			{Key: "R1", State: "missing", Paths: []string{prefix + "proposal.md"}},
			{Key: "R2", State: "missing", Paths: []string{prefix + "specs/"}},
		},
	}
	r := Build(t.Context(), Snapshot{Tasks: []Task{task}}, "", Options{})
	if len(r.Compatible) != 1 || r.Compatible[0].Part != "R1" {
		t.Fatalf("expected R1 compatible on split OpenSpec ownership, got %+v (waiting=%+v)", r.Compatible, r.Waiting)
	}
	if len(r.Waiting) != 1 || r.Waiting[0].Part != "R2" || len(r.Waiting[0].Reasons) != 1 ||
		r.Waiting[0].Reasons[0].Code != "openspec_not_ready" || !slices.Equal(r.Waiting[0].Reasons[0].Providers, []string{"R1"}) {
		t.Fatalf("expected R2 waiting on R1 openspec_not_ready, got %+v", r.Waiting)
	}

	// Reversed part keys: R1 owns specs/, R2 owns proposal.md -> proposal owner R2 runs first, R1 waits on R2.
	reversed := task
	reversed.Parts = []PartSpec{
		{Key: "R1", State: "missing", Paths: []string{prefix + "specs/"}},
		{Key: "R2", State: "missing", Paths: []string{prefix + "proposal.md"}},
	}
	rRev := Build(t.Context(), Snapshot{Tasks: []Task{reversed}}, "", Options{})
	if len(rRev.Compatible) != 1 || rRev.Compatible[0].Part != "R2" {
		t.Fatalf("expected proposal owner R2 compatible, got %+v (waiting=%+v)", rRev.Compatible, rRev.Waiting)
	}
	if len(rRev.Waiting) != 1 || rRev.Waiting[0].Part != "R1" || !slices.Equal(rRev.Waiting[0].Reasons[0].Providers, []string{"R2"}) {
		t.Fatalf("expected R1 waiting on R2, got %+v", rRev.Waiting)
	}

	// Single owner vs code: R1 owns prefix, R2 owns src/ -> R1 runs first, R2 waits on R1.
	single := task
	single.Parts = []PartSpec{
		{Key: "R1", State: "missing", Paths: []string{prefix}},
		{Key: "R2", State: "missing", Paths: []string{"src/"}},
	}
	rSingle := Build(t.Context(), Snapshot{Tasks: []Task{single}}, "", Options{})
	if len(rSingle.Compatible) != 1 || rSingle.Compatible[0].Part != "R1" {
		t.Fatalf("expected R1 compatible for single owner, got %+v", rSingle.Compatible)
	}
	if len(rSingle.Waiting) != 1 || rSingle.Waiting[0].Part != "R2" || rSingle.Waiting[0].Reasons[0].Code != "openspec_not_ready" {
		t.Fatalf("expected R2 waiting on R1, got %+v", rSingle.Waiting)
	}

	// Explicit reverse dependency (R1 owns prefix and explicitly Depends on R2): must not deadlock.
	explicitRev := task
	explicitRev.Parts = []PartSpec{
		{Key: "R1", State: "missing", Paths: []string{prefix}, Depends: []string{"R2"}},
		{Key: "R2", State: "missing", Paths: []string{"src/"}},
	}
	rExp := Build(t.Context(), Snapshot{Tasks: []Task{explicitRev}}, "", Options{})
	if len(rExp.Compatible) != 1 || rExp.Compatible[0].Part != "R2" {
		t.Fatalf("expected R2 compatible when R1 explicitly depends on R2, got %+v (waiting=%+v)", rExp.Compatible, rExp.Waiting)
	}
	if len(rExp.Waiting) != 1 || rExp.Waiting[0].Part != "R1" || rExp.Waiting[0].Reasons[0].Code != "dependency" {
		t.Fatalf("expected R1 waiting on explicit dependency, got %+v", rExp.Waiting)
	}
}

func TestSelectPartsPreservesWaitingBranch(t *testing.T) {
	t.Parallel()

	tasks := []Task{
		{Number: 1, Repo: "r", Branch: "release", State: "results_due", Verdict: "approve", Parts: []PartSpec{{Key: "R1", State: "missing", Paths: []string{"x.go"}}}},
		{Number: 2, Repo: "r", Branch: "release", State: "results_due", Verdict: "approve", Parts: []PartSpec{{Key: "R1", State: "missing", Paths: []string{"x.go"}}}},
	}
	r := Build(t.Context(), Snapshot{ActiveBranch: "release", Tasks: tasks}, "", Options{})
	if len(r.Compatible) != 1 {
		t.Fatalf("expected 1 compatible part, got %+v", r.Compatible)
	}
	if len(r.Waiting) != 1 || r.Waiting[0].Branch != "release" {
		t.Fatalf("expected waiting branch to be preserved as %q, got %+v", "release", r.Waiting)
	}
}

func TestCustomTaskPrefixDecodeAndSchedule(t *testing.T) {
	t.Parallel()

	raw := []byte(`{"rev":55,"task_prefix":" rint ","tasks":[` +
		`{"id":"t1","number":42,"title":"P1 · custom dep","kind":"work","repo":"r","branch":"main","state":"results_due","verdict":"approve","plan":1,` +
		`"parts":[{"key":"R1","state":"missing","paths":["a.go"],"depends":["RINT-43:R1","PROJ2-7"]}]},` +
		`{"id":"t2","number":43,"title":"P1 · provider","kind":"work","repo":"r","branch":"main","state":"results_due","verdict":"approve","plan":1,` +
		`"parts":[{"key":"R1","state":"missing","paths":["b.go"]}]},` +
		`{"id":"t3","number":7,"task_prefix":"proj2","title":"P1 · done","kind":"work","repo":"r","branch":"main","state":"evidence_complete","verdict":"approve","plan":1}` +
		`]}`)
	snap, err := DecodeSnapshot(raw, nil)
	if err != nil {
		t.Fatalf("DecodeSnapshot: %v", err)
	}
	if snap.TaskPrefix != "RINT" {
		t.Fatalf("snap.TaskPrefix = %q, want RINT", snap.TaskPrefix)
	}
	if snap.Tasks[0].Key() != "RINT-42" || snap.Tasks[1].Key() != "RINT-43" || snap.Tasks[2].Key() != "PROJ2-7" {
		t.Fatalf("unexpected task keys: %s, %s, %s", snap.Tasks[0].Key(), snap.Tasks[1].Key(), snap.Tasks[2].Key())
	}
	if got := (Task{Number: 12}).Key(); got != "VRN-12" {
		t.Fatalf("default Task.Key() = %q, want VRN-12", got)
	}
	if got := NormalizeTaskPrefix("bad-prefix"); got != DefaultTaskPrefix {
		t.Fatalf("NormalizeTaskPrefix(invalid) = %q, want %q", got, DefaultTaskPrefix)
	}

	report := Build(t.Context(), snap, "", Options{})
	if len(report.Compatible) != 1 || report.Compatible[0].Task != "RINT-43" || report.Compatible[0].Part != "R1" {
		t.Fatalf("expected RINT-43:R1 compatible, got %+v", report.Compatible)
	}
	if len(report.Waiting) != 1 || report.Waiting[0].Task != "RINT-42" {
		t.Fatalf("expected RINT-42 waiting, got %+v", report.Waiting)
	}
	if len(report.Waiting[0].Reasons) != 1 || !slices.Equal(report.Waiting[0].Reasons[0].Depends, []string{"RINT-43:R1"}) {
		t.Fatalf("expected unmet dep only on RINT-43:R1 (PROJ2-7 is complete), got %+v", report.Waiting[0].Reasons)
	}
}

func TestDecodeSnapshotWithPrefixAndApplyTaskPrefix(t *testing.T) {
	t.Parallel()
	raw := []byte(`{"rev":1,"tasks":[` +
		`{"id":"t1","number":101,"kind":"work","repo":"r","branch":"main","state":"results_due","verdict":"approve","plan":1,` +
		`"parts":[{"key":"R1","state":"accepted","paths":["a.go"]},{"key":"R2","state":"missing","paths":["b.go"]}]},` +
		`{"id":"t2","number":102,"kind":"work","repo":"r","branch":"main","state":"results_due","verdict":"approve","plan":1,` +
		`"parts":[{"key":"R1","state":"missing","paths":["c.go"],"depends":["APP-101:R1"]}]},` +
		`{"id":"t3","number":7,"task_prefix":"proj2","kind":"work","repo":"r","branch":"main","state":"evidence_complete","verdict":"approve","plan":1}]}`)

	snap, err := DecodeSnapshotWithPrefix(raw, nil, " app ")
	if err != nil {
		t.Fatalf("DecodeSnapshotWithPrefix: %v", err)
	}
	if snap.TaskPrefix != "APP" || snap.Tasks[0].Key() != "APP-101" || snap.Tasks[1].Key() != "APP-102" || snap.Tasks[2].Key() != "PROJ2-7" {
		t.Fatalf("unexpected decoded keys: prefix=%q tasks=%+v", snap.TaskPrefix, snap.Tasks)
	}
	rep := Build(t.Context(), snap, "", Options{})
	if len(rep.Compatible) != 2 || len(rep.Waiting) != 0 || rep.Compatible[0].Task != "APP-101" || rep.Compatible[1].Task != "APP-102" {
		t.Fatalf("expected APP-101:R2 and APP-102:R1 ready, got compat=%+v waiting=%+v", rep.Compatible, rep.Waiting)
	}

	snap2, err := DecodeSnapshot(raw, nil)
	if err != nil {
		t.Fatalf("DecodeSnapshot: %v", err)
	}
	snap2.ApplyTaskPrefix("APP")
	if snap2.TaskPrefix != "APP" || snap2.Tasks[0].Key() != "APP-101" || snap2.Tasks[1].Key() != "APP-102" || snap2.Tasks[2].Key() != "PROJ2-7" {
		t.Fatalf("unexpected keys after ApplyTaskPrefix: prefix=%q tasks=%+v", snap2.TaskPrefix, snap2.Tasks)
	}
	rep2 := Build(t.Context(), snap2, "", Options{})
	if len(rep2.Compatible) != 2 || len(rep2.Waiting) != 0 {
		t.Fatalf("expected 2 ready parts after ApplyTaskPrefix, got compat=%+v waiting=%+v", rep2.Compatible, rep2.Waiting)
	}
}
