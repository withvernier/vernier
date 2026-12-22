package reports_test

import (
	"fmt"
	"os/exec"
	"strings"
	"testing"
	"time"

	"vernier/internal/desk/orchestration/reports"
)

func TestParseGitLogOutputWithPrefixPrioritizesProjectPrefixAndSupportsGenericKeys(t *testing.T) {
	raw := "" +
		"1111111aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\x1f1100\x1fparent0\x1fAPP-102 release note\n" +
		"2222222bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb\x1f1200\x1fparent1 parent2\x1fMerge branch 'feat/app-103-r1' into trunk\n" +
		"3333333ccccccccccccccccccccccccccccccccc\x1f1300\x1fparent2\x1ffix(VRN-101): backport for APP-104\n" +
		"4444444ddddddddddddddddddddddddddddddddd\x1f1400\x1fparent3\x1fVRN-101 base\n" +
		"5555555eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee\x1f1500\x1fparent4\x1fchore: utf-8 and APP-0 without valid key\n"

	commits := reports.ParseGitLogOutputWithPrefix(raw, 1000, 2000, "APP")
	if len(commits) != 5 {
		t.Fatalf("len(commits) = %d, want 5 (%+v)", len(commits), commits)
	}

	wantTasks := []string{"APP-102", "APP-103", "APP-104", "", ""}
	for i, want := range wantTasks {
		if commits[i].Task != want {
			t.Errorf("commits[%d] (%q): task = %q, want %q", i, commits[i].Subject, commits[i].Task, want)
		}
	}
	if !commits[1].IsMerge {
		t.Errorf("commits[1] should be marked as merge")
	}

	// Default / empty prefix extracts only VRN keys and ignores other project prefixes.
	defaultCommits := reports.ParseGitLogOutput(raw, 1000, 2000)
	if len(defaultCommits) != 5 {
		t.Fatalf("len(defaultCommits) = %d, want 5", len(defaultCommits))
	}
	if defaultCommits[0].Task != "" {
		t.Errorf("defaultCommits[0].Task = %q, want empty for non-VRN key", defaultCommits[0].Task)
	}
	if defaultCommits[2].Task != "VRN-101" {
		t.Errorf("defaultCommits[2].Task = %q, want VRN-101 (project default VRN matches)", defaultCommits[2].Task)
	}
	if defaultCommits[3].Task != "VRN-101" {
		t.Errorf("defaultCommits[3].Task = %q, want VRN-101", defaultCommits[3].Task)
	}
}

func TestParseGitLogOutputWithPrefixIgnoresStandardsAndOtherPrefixes(t *testing.T) {
	cases := []struct {
		subject string
		wantAPP string
		wantVRN string
	}{
		{"fix UTF-8 encoding", "", ""},
		{"fix utf-8 encoding", "", ""},
		{"ISO-8601 dates", "", ""},
		{"SHA-256 digest", "", ""},
		{"TLS-1 handshake", "", ""},
		{"RFC-9110 headers", "", ""},
		{"HTTP-2 push", "", ""},
		{"APP-2147483648 overflow", "", ""},
		{"fix UTF-8 for APP-24", "APP-24", ""},
		{"fix UTF-8 for VRN-24", "", "VRN-24"},
	}

	var b strings.Builder
	for i, tc := range cases {
		fmt.Fprintf(&b, "%040x\x1f%d\x1fparent0\x1f%s\n", i+1, 1100+i, tc.subject)
	}
	raw := b.String()

	appCommits := reports.ParseGitLogOutputWithPrefix(raw, 1000, 2000, "APP")
	if len(appCommits) != len(cases) {
		t.Fatalf("len(appCommits) = %d, want %d", len(appCommits), len(cases))
	}
	for i, tc := range cases {
		if appCommits[i].Task != tc.wantAPP {
			t.Errorf("APP %q: task = %q, want %q", tc.subject, appCommits[i].Task, tc.wantAPP)
		}
	}

	vrnCommits := reports.ParseGitLogOutput(raw, 1000, 2000)
	if len(vrnCommits) != len(cases) {
		t.Fatalf("len(vrnCommits) = %d, want %d", len(vrnCommits), len(cases))
	}
	for i, tc := range cases {
		if vrnCommits[i].Task != tc.wantVRN {
			t.Errorf("VRN %q: task = %q, want %q", tc.subject, vrnCommits[i].Task, tc.wantVRN)
		}
	}
}

func TestReadGitCommitsRespectsTargetBranchAndDefaultFallback(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(ctx, "git", append([]string{
			"-C", dir,
			"-c", "user.name=Test",
			"-c", "user.email=test@example.invalid",
			"-c", "commit.gpgSign=false",
		}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, string(out))
		}
	}

	runGit("init", "--template=", "-b", "main")
	runGit("commit", "--allow-empty", "-m", "VRN-101 base")
	runGit("commit", "--allow-empty", "-m", "APP-102 release note")
	runGit("switch", "-c", "release")
	runGit("commit", "--allow-empty", "-m", "APP-103 release")

	from := time.Now().UTC().Add(-time.Hour)
	to := time.Now().UTC().Add(time.Hour)

	// With main + release and HEAD=release: empty targetBranch preserves main -> HEAD fallback (reads main).
	mainFallback := reports.ReadGitCommits(ctx, dir, from, to, reports.ActivityTimelineOptions{
		TaskPrefix: "APP",
	})
	if len(mainFallback) != 2 {
		t.Fatalf("main fallback len = %d, want 2 (%+v)", len(mainFallback), mainFallback)
	}
	assertCommitTasks(t, mainFallback, []string{"", "APP-102"})

	// Rename main -> trunk while HEAD remains on release.
	runGit("branch", "-m", "main", "trunk")

	// Explicit targetBranch="trunk" reads trunk's 2 commits even though HEAD=release.
	trunkCommits := reports.ReadGitCommits(ctx, dir, from, to, reports.ActivityTimelineOptions{
		TaskPrefix:   "APP",
		TargetBranch: "trunk",
	})
	if len(trunkCommits) != 2 {
		t.Fatalf("trunk len = %d, want 2 (%+v)", len(trunkCommits), trunkCommits)
	}
	assertCommitTasks(t, trunkCommits, []string{"", "APP-102"})
	for _, c := range trunkCommits {
		if strings.Contains(c.Subject, "APP-103") {
			t.Errorf("trunk history must not include release-only commit %+v", c)
		}
	}

	// Explicit targetBranch="release" reads release's 3 commits with APP-102 and APP-103.
	releaseCommits := reports.ReadGitCommits(ctx, dir, from, to, reports.ActivityTimelineOptions{
		TaskPrefix:   "APP",
		TargetBranch: "release",
	})
	if len(releaseCommits) != 3 {
		t.Fatalf("release len = %d, want 3 (%+v)", len(releaseCommits), releaseCommits)
	}
	assertCommitTasks(t, releaseCommits, []string{"", "APP-102", "APP-103"})

	// Empty targetBranch without main falls back to HEAD (release, 3 commits).
	headFallback := reports.ReadGitCommits(ctx, dir, from, to, reports.ActivityTimelineOptions{
		TaskPrefix: "APP",
	})
	if len(headFallback) != 3 {
		t.Fatalf("HEAD fallback len = %d, want 3 (%+v)", len(headFallback), headFallback)
	}
	assertCommitTasks(t, headFallback, []string{"", "APP-102", "APP-103"})

	// Missing explicit targetBranch does not silently fall back to HEAD or main.
	missingCommits := reports.ReadGitCommits(ctx, dir, from, to, reports.ActivityTimelineOptions{
		TaskPrefix:   "APP",
		TargetBranch: "nonexistent-branch",
	})
	if len(missingCommits) != 0 {
		t.Fatalf("missing targetBranch len = %d, want 0 (%+v)", len(missingCommits), missingCommits)
	}
}

func TestReadGitCommitsPrefersLocalBranchOverSameNameTag(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	runGit := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(ctx, "git", append([]string{
			"-C", dir,
			"-c", "user.name=Test",
			"-c", "user.email=test@example.invalid",
			"-c", "commit.gpgSign=false",
		}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, string(out))
		}
		return strings.TrimSpace(string(out))
	}

	runGit("init", "--template=", "-b", "release")
	runGit("commit", "--allow-empty", "-m", "APP-1 base")
	firstSHA := runGit("rev-parse", "HEAD")
	runGit("commit", "--allow-empty", "-m", "APP-2 new")
	// Lightweight tag with the same name as the branch pointing to the older commit.
	runGit("tag", "--no-sign", "release", "HEAD~1")

	from := time.Now().UTC().Add(-time.Hour)
	to := time.Now().UTC().Add(time.Hour)

	for _, ref := range []string{"release", "refs/heads/release", "HEAD"} {
		commits := reports.ReadGitCommits(ctx, dir, from, to, reports.ActivityTimelineOptions{
			TaskPrefix:   "APP",
			TargetBranch: ref,
		})
		if len(commits) != 2 {
			t.Fatalf("ref %q: len(commits) = %d, want 2 (%+v)", ref, len(commits), commits)
		}
		assertCommitTasks(t, commits, []string{"APP-1", "APP-2"})
	}

	shaCommits := reports.ReadGitCommits(ctx, dir, from, to, reports.ActivityTimelineOptions{
		TaskPrefix:   "APP",
		TargetBranch: firstSHA,
	})
	if len(shaCommits) != 1 || shaCommits[0].Task != "APP-1" {
		t.Fatalf("SHA ref %q: got %+v, want single APP-1 commit", firstSHA, shaCommits)
	}
}

func TestFormatActivityTaskKeyUsesNormalizedPrefix(t *testing.T) {
	cases := []struct {
		prefix string
		number int32
		want   string
	}{
		{"APP", 102, "APP-102"},
		{"app", 103, "APP-103"},
		{"", 42, "VRN-42"},
		{"bad-prefix!", 42, "VRN-42"},
		{"APP", 0, ""},
		{"APP", -5, ""},
	}
	for _, tc := range cases {
		if got := reports.FormatActivityTaskKey(tc.prefix, tc.number); got != tc.want {
			t.Errorf("FormatActivityTaskKey(%q, %d) = %q, want %q", tc.prefix, tc.number, got, tc.want)
		}
	}
}

func TestReadActivityTimelineFormatsRunsAndFrictionWithTaskPrefix(t *testing.T) {
	ctx := t.Context()
	pool, _ := initTempPGPool(t, "ctx-activity-prefix-")
	app := &App{db: pool, project: "vernier-test"}
	if _, err := migrationsFor(app).migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	now := time.Now().UTC()
	taskID := "77777777-7777-7777-7777-777777777701"
	mustExec(t, ctx, pool, `INSERT INTO ctx_next.task(id, kind, title, owner_id) VALUES ($1, 'work', 'Prefix timeline task', 'local')`, taskID)
	var taskNum int
	if err := pool.QueryRow(ctx, `INSERT INTO ctx_next.item(task_id, repo, branch) VALUES ($1, 'vernier-test', 'trunk') RETURNING number`, taskID).Scan(&taskNum); err != nil {
		t.Fatalf("insert item: %v", err)
	}
	mustExec(t, ctx, pool, `INSERT INTO ctx_next.criterion(task_id, code, revision, meaning) VALUES ($1, 'R1', 1, 'part 1')`, taskID)
	mustExec(t, ctx, pool, `INSERT INTO ctx_next.plan(task_id, rev, body_ref) VALUES ($1, 1, 'sha256:plan')`, taskID)
	mustExec(t, ctx, pool, `INSERT INTO ctx_next.plan_part(task_id, plan_rev, part, target_branches) VALUES ($1, 1, 'R1', '{"vernier-test":"trunk"}'::jsonb)`, taskID)
	mustExec(t, ctx, pool, `INSERT INTO ctx_next.part_criterion(task_id, plan_rev, part, code, revision) VALUES ($1, 1, 'R1', 'R1', 1)`, taskID)

	var planReqID int64
	if err := pool.QueryRow(ctx, `INSERT INTO ctx_next.review_request(task_id, plan_rev, part, reviewer, requested_by, artifact_ref, requested_at) VALUES ($1, 1, NULL, 'local', 'agent', 'sha256:plan', $2) RETURNING id`, taskID, now.Add(-50*time.Minute)).Scan(&planReqID); err != nil {
		t.Fatalf("insert plan review_request: %v", err)
	}
	mustExec(t, ctx, pool, `INSERT INTO ctx_next.decision(request_id, actor_id, verdict, reason, decided_at) VALUES ($1, 'local', 'approve', 'ok', $2)`, planReqID, now.Add(-45*time.Minute))

	var returnedReqID int64
	if err := pool.QueryRow(ctx, `INSERT INTO ctx_next.review_request(task_id, plan_rev, part, reviewer, requested_by, artifact_ref, commits, requested_at) VALUES ($1, 1, 'R1', 'local', 'agent', 'sha256:ret', '{"vernier-test":"aaa1"}'::jsonb, $2) RETURNING id`, taskID, now.Add(-40*time.Minute)).Scan(&returnedReqID); err != nil {
		t.Fatalf("insert returned review_request: %v", err)
	}
	mustExec(t, ctx, pool, `INSERT INTO ctx_next.decision(request_id, actor_id, verdict, reason, decided_at) VALUES ($1, 'local', 'return', 'needs fixes', $2)`, returnedReqID, now.Add(-35*time.Minute))

	var pendingReqID int64
	if err := pool.QueryRow(ctx, `INSERT INTO ctx_next.review_request(task_id, plan_rev, part, reviewer, requested_by, artifact_ref, commits, requested_at) VALUES ($1, 1, 'R1', 'local', 'agent', 'sha256:pend', '{"vernier-test":"bbb2"}'::jsonb, $2) RETURNING id`, taskID, now.Add(-10*time.Minute)).Scan(&pendingReqID); err != nil {
		t.Fatalf("insert pending review_request: %v", err)
	}
	mustExec(t, ctx, pool, `INSERT INTO ctx_next.work_run(task_id, plan_rev, part, root, branch, base_sha, holder, started_at, ended_at, outcome, request_id) VALUES ($1, 1, 'R1', '/tmp/wt-app', 'feat/app-r1', '0000000000000000000000000000000000000001', 'agent-1', $2, $3, 'stopped', NULL)`, taskID, now.Add(-30*time.Minute), now.Add(-20*time.Minute))
	_ = pendingReqID
	mustExec(t, ctx, pool, `INSERT INTO ctx_next.test_guard_outcome(task_id, plan_rev, part, code_sha, findings_digest, passed, evidence_ref, observed_at) VALUES ($1, 1, 'R1', '0000000000000000000000000000000000000002', '0000000000000000000000000000000000000000000000000000000000000001', false, 'sha256:tg', $2)`, taskID, now.Add(-15*time.Minute))

	wantAPP := fmt.Sprintf("APP-%d", taskNum)
	respAPP, err := reports.ReadActivityTimelineWithOptions(ctx, pool, "", "12h", reports.ActivityTimelineOptions{
		TaskPrefix: "app",
	})
	if err != nil {
		t.Fatalf("ReadActivityTimelineWithOptions APP: %v", err)
	}
	if len(respAPP.Runs) != 1 || respAPP.Runs[0].Task != wantAPP {
		t.Fatalf("APP runs = %+v, want 1 run with task %s", respAPP.Runs, wantAPP)
	}
	if respAPP.Friction.Returns != 1 || respAPP.Friction.FailedRuns != 1 || respAPP.Friction.TestGuardFails != 1 || respAPP.Friction.PendingReviews != 1 {
		t.Fatalf("APP friction counts = %+v, want 1 each", respAPP.Friction)
	}
	if len(respAPP.Friction.Items) != 4 {
		t.Fatalf("APP friction items len = %d, want 4 (%+v)", len(respAPP.Friction.Items), respAPP.Friction.Items)
	}
	for _, item := range respAPP.Friction.Items {
		if item.Task != wantAPP {
			t.Errorf("APP friction item %+v: task = %q, want %q", item, item.Task, wantAPP)
		}
	}

	// Default options fall back to VRN-<N>.
	wantVRN := fmt.Sprintf("VRN-%d", taskNum)
	respVRN, err := reports.ReadActivityTimeline(ctx, pool, "", "12h")
	if err != nil {
		t.Fatalf("ReadActivityTimeline default: %v", err)
	}
	if len(respVRN.Runs) != 1 || respVRN.Runs[0].Task != wantVRN {
		t.Fatalf("VRN runs = %+v, want 1 run with task %s", respVRN.Runs, wantVRN)
	}
	for _, item := range respVRN.Friction.Items {
		if item.Task != wantVRN {
			t.Errorf("VRN friction item %+v: task = %q, want %q", item, item.Task, wantVRN)
		}
	}
}

func assertCommitTasks(t *testing.T, commits []reports.ActivityTimelineCommit, want []string) {
	t.Helper()
	got := make(map[string]bool, len(commits))
	for _, c := range commits {
		got[c.Task] = true
	}
	for _, w := range want {
		if !got[w] {
			t.Errorf("expected task %q in commits %+v", w, commits)
		}
	}
}
