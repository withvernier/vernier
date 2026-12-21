package integration_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/merge"
	"vernier/internal/desk/mergediag"
	"vernier/internal/desk/orchestration/integration"
	"vernier/internal/gitcheck"
)

func TestMergeRejectsIncompatibleGreenBranches(t *testing.T) {
	f := newMergeFixture(t)
	policyDir := isolateMergeHome(t)
	repo := f.app.repos[f.app.project]
	git := f.git
	write := func(file string) string {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repo.Path, file), []byte("enabled\n"), 0600); err != nil {
			t.Fatal(err)
		}
		git("add", file)
		git("commit", "-m", "enable "+file)
		return git("rev-parse", "HEAD")
	}
	id := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "feature"}, 200)
	f.post(t, Command{Action: "plan", Task: id, Rows: []Criteria{{Text: "enable", Paths: []string{"feature.cfg"}}}}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Request}, 200)
	start := Command{Action: "start", Rev: f.Rev, Task: id, Part: "R1", Root: repo.Path, Branch: "feat/one", SHA: git("rev-parse", "HEAD")}
	run := acceptedAction(t, postFeature(f.handler, start)).Run
	f.read(t)
	sha := write("feature.cfg")
	f.post(t, Command{Action: "submit", Task: id, Part: "R1", Root: repo.Path, Branch: start.Branch, Run: run, SHA: sha, Body: "tested"}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Parts[0].Request}, 200)
	git("switch", "main")
	head := write("other.cfg")
	git("switch", "feat/one")
	f.read(t)
	checkReady := func(want bool) {
		t.Helper()
		req := httptest.NewRequest("GET", origin+"/api/state", nil)
		req.Header.Set("X-VRN-Desk", "1")
		attachOperatorSession(req, f.handler, testHost)
		rec := httptest.NewRecorder()
		f.handler.ServeHTTP(rec, req)
		if rec.Code != 200 {
			t.Fatal(rec.Code)
		}
		var state struct{ Merges []gitcheck.Integration }
		raw := rec.Body.Bytes()
		if err := json.Unmarshal(raw, &state); err != nil || len(state.Merges) != 1 {
			t.Fatal(err)
		}
		plan := state.Merges[0]
		if plan.CanMerge != want || (plan.MergeBlocked == "") != want {
			t.Fatalf("merge readiness: %+v", plan)
		}
	}
	checkReady(false)
	marker := filepath.Join(t.TempDir(), "should-not-run")
	policy, err := json.Marshal(map[string]string{"*": "touch " + marker})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(policyDir, repo.Key+".json"), policy, 0600); err != nil {
		t.Fatal(err)
	}
	checkReady(true)
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("checks ran on preflight")
	}
	input := f.confirmation(sha)
	input["confirm_l4"] = false
	f.reject(t, input)
	input["confirm_l4"] = true
	t.Setenv("VRN_MERGE_CHECKS", "{}")
	if rec := f.merge(t, input); rec.Code == 200 || !strings.Contains(rec.Body.String(), "VRN_MERGE_CHECKS") {
		t.Fatal(rec.Body)
	}
	const check = "test ! -e feature.cfg || test ! -e other.cfg"
	suite := merge.Suite{ID: "fixture", Commands: []string{check}}
	for _, ref := range []string{head, sha} {
		if _, err := suite.Run(repo)(t.Context(), ref); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("VRN_MERGE_CHECKS", `{"*":"`+check+`"}`)
	rec := f.merge(t, input)
	if rec.Code == 200 || !strings.Contains(rec.Body.String(), "не прошла") || git("rev-parse", "main") != head || f.Tasks[0].State != "merge_due" {
		t.Fatal(rec.Code, rec.Body)
	}
	t.Setenv("VRN_MERGE_CHECKS", `{"*":"test -e feature.cfg && test -e other.cfg"}`)
	input = f.confirmation(sha)
	rec = f.merge(t, input)
	if rec.Code != 200 || git("rev-parse", "main^1") != head || git("rev-parse", "main^2") != sha || f.Tasks[0].State != "evidence_complete" {
		t.Fatal(rec.Code, rec.Body)
	}
}

func TestIntegrationCheckPolicy(t *testing.T) {
	repo := gitcheck.Repository{Key: "repo"}
	plan := gitcheck.Integration{Commits: []string{"commit"}}
	data := []byte(`{"tasks":[{"parts":[{"commits":{"repo":"commit"},"required_checks":["contract"]}]}]}`)
	t.Setenv("VRN_MERGE_CHECKS", `{"*":"true"}`)
	if _, err := integrationSuite(t.Context(), repo, plan, data); err == nil {
		t.Fatal("missing required check")
	}
	t.Setenv("VRN_MERGE_CHECKS", `{"contract":"true"}`)
	first, err := integrationSuite(t.Context(), repo, plan, data)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("VRN_MERGE_CHECKS", `{"contract":"false"}`)
	next, err := integrationSuite(t.Context(), repo, plan, data)
	if err != nil || first.ID == next.ID {
		t.Fatal("policy change not detected")
	}
}

func TestMergeProofReuseOnlyForSameTreeAndSuite(t *testing.T) {
	f := newMergeFixture(t)
	repo := f.app.repos[f.app.project]
	t.Setenv("VRN_MERGE_CHECKS", `{"*":"echo run >> \"$VRN_TEST_RUN_LOG\""}`)
	log := filepath.Join(t.TempDir(), "runs")
	t.Setenv("VRN_TEST_RUN_LOG", log)
	sha := f.git("rev-parse", "HEAD")
	plan := gitcheck.Integration{SHA: sha, TargetHead: sha}
	checks, err := integrationSuite(t.Context(), repo, plan, []byte("{}"))
	if err != nil {
		t.Fatal(err)
	}
	// The fixture starts with a single commit. Use a candidate with a parent.
	f.git("commit", "--allow-empty", "-m", "test: second")
	tip := f.git("rev-parse", "HEAD")
	for range 2 {
		if _, err = checks.Run(repo)(t.Context(), tip); err != nil {
			t.Fatal(err)
		}
	}
	if err = os.WriteFile(filepath.Join(repo.Path, "another.txt"), []byte("line\n"), 0600); err != nil {
		t.Fatal(err)
	}
	f.git("add", "another.txt")
	f.git("commit", "-m", "test: tree changed")
	if _, err = checks.Run(repo)(t.Context(), f.git("rev-parse", "HEAD")); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(log)
	if err != nil || string(body) != "run\nrun\n" {
		t.Fatalf("expected two executions: %q, %v", body, err)
	}
}

func TestMergeInterruptedCheck(t *testing.T) {
	f := newMergeFixture(t)
	repo := f.app.repos[f.app.project]
	sha := f.git("rev-parse", "HEAD")
	for _, tc := range []struct{ command, want string }{
		{"kill -TERM $$", "прервана"},
		{"exit 2", "не прошла (код 2)"},
	} {
		suite := merge.Suite{ID: tc.command, Commands: []string{tc.command}}
		_, err := suite.Run(repo)(t.Context(), sha)
		if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "код -1") {
			t.Fatal(err)
		}
	}
}

func TestBatchIntegrationSuiteDiffCheckCatchesEarlierBranchInChain(t *testing.T) {
	f := newMergeFixture(t)
	repo := f.app.repos[f.app.project]
	git := f.git
	t.Setenv("VRN_MERGE_CHECKS", `{"*":"true"}`)

	git("switch", "main")
	base := git("rev-parse", "main")

	writeBranch := func(branch, file, content string) string {
		t.Helper()
		git("switch", "-c", branch, base)
		if err := os.WriteFile(filepath.Join(repo.Path, file), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		git("add", file)
		git("commit", "-m", "add "+file)
		return git("rev-parse", "HEAD")
	}

	// Create two independent branches; one has trailing whitespace.
	shaA := writeBranch("feat/batch-a", "a.txt", "trailing spaces   \n")
	shaB := writeBranch("feat/batch-b", "b.txt", "clean line\n")
	// Add a third clean branch so regardless of SHA sort order, at least one clean branch is after the dirty one,
	// or check explicitly that the dirty branch is not the last commit in compat.Compatible.
	shaC := writeBranch("feat/batch-c", "c.txt", "clean c\n")
	git("switch", "feat/one")

	plans := []gitcheck.Integration{
		{Repo: repo.Key, Target: "main", TargetHead: base, Source: "feat/batch-a", SHA: shaA, Commits: []string{shaA}, CanMerge: true, MergeMode: gitcheck.MergeModeThreeWay},
		{Repo: repo.Key, Target: "main", TargetHead: base, Source: "feat/batch-b", SHA: shaB, Commits: []string{shaB}, CanMerge: true, MergeMode: gitcheck.MergeModeThreeWay},
		{Repo: repo.Key, Target: "main", TargetHead: base, Source: "feat/batch-c", SHA: shaC, Commits: []string{shaC}, CanMerge: true, MergeMode: gitcheck.MergeModeThreeWay},
	}

	// Invalid targetHead must fail closed.
	if _, err := integration.BatchIntegrationSuite(t.Context(), repo, "not-a-sha", plans, []byte("{}")); err == nil {
		t.Fatal("expected invalid targetHead to be rejected")
	}

	suite, err := integration.BatchIntegrationSuite(t.Context(), repo, base, plans, []byte("{}"))
	if err != nil {
		t.Fatalf("integration.BatchIntegrationSuite failed: %v", err)
	}
	wantDiff := "git -c core.hooksPath=/dev/null diff --no-ext-diff --no-textconv --check " + base + " HEAD --"
	if len(suite.Commands) == 0 || suite.Commands[0] != wantDiff {
		t.Fatalf("commands[0] = %q, want %q", suite.Commands[0], wantDiff)
	}

	// Running CheckBatchIntegration must fail on `git diff --check <targetHead> HEAD --`.
	if _, _, err := repo.CheckBatchIntegration(t.Context(), base, plans, suite.ID, suite.Run(repo)); err == nil || !strings.Contains(err.Error(), "не прошла") {
		t.Fatalf("expected diff --check failure on batch with trailing whitespace, got %v", err)
	}
}

func TestMergeSuiteRunCancelableRespectsCtxDoneOnSharedSingleflight(t *testing.T) {
	f := newMergeFixture(t)
	repo := f.app.repos[f.app.project]
	sha := f.git("rev-parse", "HEAD")

	started := filepath.Join(t.TempDir(), "sf-started")
	release := filepath.Join(t.TempDir(), "sf-release")
	cmd := `touch '` + started + `'; while [ ! -f '` + release + `' ]; do sleep 0.05; done`
	suite := merge.Suite{ID: "shared-sf-cancel-" + sha, Commands: []string{cmd}}

	// Start a non-cancelable foreground caller that owns the singleflight execution.
	leaderDone := make(chan error, 1)
	go func() {
		_, err := suite.Run(repo)(context.Background(), sha)
		leaderDone <- err
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(started); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("leader singleflight check did not start")
		}
		time.Sleep(15 * time.Millisecond)
	}
	defer func() {
		_ = os.WriteFile(release, []byte("go\n"), 0o600)
		<-leaderDone
	}()

	// A cancelable caller joining the same singleflight MUST unblock immediately when its ctx cancels.
	cancelCtx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := suite.RunCancelable(repo)(cancelCtx, sha)
	elapsed := time.Since(start)
	if err == nil || !strings.Contains(err.Error(), "прервана") {
		t.Fatalf("expected cancellation error, got %v", err)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("runCancelable blocked on foreign singleflight for %v", elapsed)
	}
}

func TestMergeCheckDiagnosticsMissingCmd(t *testing.T) {
	t.Run("missing named required check", func(t *testing.T) {
		repo := gitcheck.Repository{Key: "repo"}
		plan := gitcheck.Integration{Commits: []string{"commit"}}
		data := []byte(`{"tasks":[{"parts":[{"commits":{"repo":"commit"},"required_checks":["go test ./internal/desk"]}]}]}`)
		t.Setenv("VRN_MERGE_CHECKS", `{"*":"true"}`)
		_, err := integrationSuite(t.Context(), repo, plan, data)
		if err == nil {
			t.Fatal("expected l4_missing_cmd error")
		}
		var mce *merge.CheckError
		if !errors.As(err, &mce) {
			t.Fatalf("expected *merge.CheckError, got %T: %v", err, err)
		}
		if mce.Diagnostic.Code != l4CodeMissingCmd || mce.Diagnostic.Scenario != "go test ./internal/desk" {
			t.Fatalf("unexpected diagnostic: %+v", mce.Diagnostic)
		}
		msg := err.Error()
		for _, want := range []string{l4CodeMissingCmd, "go test ./internal/desk", "VRN_MERGE_CHECKS"} {
			if !strings.Contains(msg, want) {
				t.Fatalf("missing %q in %q", want, msg)
			}
		}
	})

	t.Run("missing wildcard check for code change", func(t *testing.T) {
		f := newMergeFixture(t)
		isolateMergeHome(t)
		repo := f.app.repos[f.app.project]
		base := f.git("rev-parse", "main")
		if err := os.WriteFile(filepath.Join(repo.Path, "code.go"), []byte("package p\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		f.git("add", "code.go")
		f.git("commit", "-m", "add code")
		sha := f.git("rev-parse", "HEAD")
		plan := gitcheck.Integration{TargetHead: base, SHA: sha, Commits: []string{sha}}
		_, err := integrationSuite(t.Context(), repo, plan, []byte(`{"tasks":[]}`))
		var mce *merge.CheckError
		if !errors.As(err, &mce) || mce.Diagnostic.Code != l4CodeMissingCmd || mce.Diagnostic.Scenario != "*" {
			t.Fatalf("expected wildcard l4_missing_cmd, got err=%v", err)
		}
		if !strings.Contains(err.Error(), "VRN_MERGE_CHECKS") {
			t.Fatalf("expected VRN_MERGE_CHECKS hint in %q", err.Error())
		}
	})
}

func TestMergeCheckDiagnosticsCheckFailedPersistsArtifact(t *testing.T) {
	f := newMergeFixture(t)
	isolateMergeHome(t)
	sha := f.accept(t, "L4 check failed diagnostic")
	reqID := f.Tasks[0].Parts[0].Request
	treeSHA := f.git("rev-parse", sha+"^{tree}")

	failCmd := `printf '=== RUN TestDemo\n--- FAIL: TestDemo (0.01s)\n    token=ghp_123456789012345678901234567890\n    demo_test.go:12: want 42, got 0\nFAIL\n'; exit 3`
	policyRaw, err := json.Marshal(map[string]string{"*": failCmd})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("VRN_MERGE_CHECKS", string(policyRaw))

	rec := f.merge(t, f.confirmation(sha))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected HTTP 400 on L4 check failure, got %d: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{
		"не прошла (код 3)",
		l4CodeCheckFailed,
		"scenario=*",
		"exit_code=3",
		"tree_sha=" + treeSHA,
		"--- FAIL: TestDemo (0.01s)",
		"artifact_id=",
		"/api/review-artifacts/",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("expected %q in merge error body: %s", want, body)
		}
	}

	rows, err := dbgen.New(f.app.db).ReviewArtifactListByRequest(t.Context(), reqID)
	if err != nil {
		t.Fatalf("list artifacts: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("expected 1 review_artifact for request %d, got %d", reqID, len(rows))
	}
	art := rows[0]
	if art.Kind != "command_log" || art.Provenance != "harness_captured" || art.GroupKey != l4ArtifactGroupKey || art.TreeSha != treeSHA {
		t.Fatalf("unexpected artifact metadata: %+v", art)
	}
	if !strings.Contains(body, fmt.Sprintf("artifact_id=%d", art.ID)) {
		t.Fatalf("expected artifact_id=%d in body: %s", art.ID, body)
	}
	contentRow, err := dbgen.New(f.app.db).ReviewArtifactGetContent(t.Context(), art.ID)
	if err != nil {
		t.Fatalf("get artifact content: %v", err)
	}
	content := string(contentRow.Data)
	for _, want := range []string{"code: l4_check_failed", "exit_code: 3", "tree_sha: " + treeSHA, "demo_test.go:12: want 42, got 0"} {
		if !strings.Contains(content, want) {
			t.Fatalf("expected %q in artifact content:\n%s", want, content)
		}
	}
	if strings.Contains(content, "ghp_123456789012345678901234567890") {
		t.Fatalf("expected secret token to be scrubbed from artifact log:\n%s", content)
	}

	// Verify oversized output is safely capped to mergediag.MaxLogBytes with valid UTF-8.
	huge := mergediag.Diagnostic{
		Code:     l4CodeCheckFailed,
		Scenario: "big",
		ExitCode: 1,
		TreeSHA:  treeSHA,
		Output:   strings.Repeat("ошибка-строка\n", 15000),
	}.ArtifactLog()
	if len(huge) > mergediag.MaxLogBytes || !strings.HasSuffix(huge, "... [truncated]") {
		t.Fatalf("expected truncated payload <= %d bytes, got len=%d", mergediag.MaxLogBytes, len(huge))
	}
}

func TestMergeCheckDiagnosticsDirtyEval(t *testing.T) {
	f := newMergeFixture(t)
	isolateMergeHome(t)
	sha := f.accept(t, "L4 dirty eval diagnostic")
	reqID := f.Tasks[0].Parts[0].Request
	treeSHA := f.git("rev-parse", sha+"^{tree}")

	dirtyCmd := `echo "generated side effect"; echo "tmp" > l4_dirty_artifact.txt`
	policyRaw, err := json.Marshal(map[string]string{"*": dirtyCmd})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("VRN_MERGE_CHECKS", string(policyRaw))

	rec := f.merge(t, f.confirmation(sha))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected HTTP 400 on dirty_after_eval, got %d: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{
		"изменила файлы",
		l4CodeDirtyEval,
		"scenario=*",
		"tree_sha=" + treeSHA,
		"dirty_files=l4_dirty_artifact.txt",
		"artifact_id=",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("expected %q in dirty merge error body: %s", want, body)
		}
	}

	rows, err := dbgen.New(f.app.db).ReviewArtifactListByRequest(t.Context(), reqID)
	if err != nil || len(rows) != 1 {
		t.Fatalf("expected 1 dirty diagnostic artifact, got len=%d err=%v", len(rows), err)
	}
	contentRow, err := dbgen.New(f.app.db).ReviewArtifactGetContent(t.Context(), rows[0].ID)
	if err != nil {
		t.Fatalf("read dirty artifact content: %v", err)
	}
	content := string(contentRow.Data)
	for _, want := range []string{"code: l4_dirty_eval", "dirty_files: l4_dirty_artifact.txt", "tree_sha: " + treeSHA, "generated side effect"} {
		if !strings.Contains(content, want) {
			t.Fatalf("expected %q in dirty artifact content:\n%s", want, content)
		}
	}
}

func TestExtractFirstFailureLine(t *testing.T) {
	cases := []struct {
		name   string
		output string
		want   string
	}{
		{
			name:   "skips pass noise and picks FAIL line",
			output: "=== RUN TestOk\n--- PASS: TestOk (0.00s)\n=== RUN TestBad\n--- FAIL: TestBad (0.02s)\n    bad_test.go:10: boom\nFAIL\n",
			want:   "--- FAIL: TestBad (0.02s)",
		},
		{
			name:   "picks git diff check trailing whitespace",
			output: "a.txt:1: trailing whitespace.\n+hello   \n",
			want:   "a.txt:1: trailing whitespace.",
		},
		{
			name:   "falls back to first meaningful line",
			output: "=== RUN TestX\ncustom failure detail\nmore lines\n",
			want:   "custom failure detail",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := mergediag.FirstFailureLine(tc.output); got != tc.want {
				t.Fatalf("extractFirstFailureLine() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestMergeAllowsUnrelatedGlobalRevBumpAndRejectsTargetMutations(t *testing.T) {
	if merge.ValidateRevFloor(0, 10) == nil || merge.ValidateRevFloor(-1, 10) == nil || merge.ValidateRevFloor(11, 10) == nil {
		t.Fatal("merge.ValidateRevFloor must reject non-positive and future revisions")
	}
	if merge.ValidateRevFloor(10, 10) != nil || merge.ValidateRevFloor(10, 15) != nil {
		t.Fatal("merge.ValidateRevFloor must allow currentRev >= inputRev")
	}

	f := newMergeFixture(t)
	repo := f.app.repos[f.app.project]
	sha1 := f.accept(t, "merge rev isolation target")
	approvedRev := f.Rev

	// Diverge main so single merge takes the three-way prepare + revalidate path.
	f.git("switch", "main")
	f.git("commit", "--allow-empty", "-m", "main diverge for rev check")
	targetHead := f.git("rev-parse", "main")
	f.git("switch", "feat/one")
	f.read(t)

	baseInput := f.confirmation(sha1)
	baseInput["rev"] = approvedRev
	baseInput["targetHead"] = targetHead

	// Fail closed when input.Rev predates the task's updated_rev or exceeds current global rev.
	for _, badRev := range []int64{approvedRev - 1, approvedRev + 99} {
		bad := map[string]any{}
		for k, v := range baseInput {
			bad[k] = v
		}
		bad["rev"] = badRev
		if rec := f.merge(t, bad); rec.Code != http.StatusConflict || f.git("rev-parse", "main") != targetHead {
			t.Fatalf("rev=%d: got HTTP %d (%s), want 409 and unchanged main", badRev, rec.Code, rec.Body.String())
		}
	}

	// Bump global desk_meta.rev via an unrelated task BEFORE calling /api/git/merge.
	otherID := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "unrelated before merge"}, 200)
	f.post(t, Command{Action: "ask", Task: otherID, Title: "Unrelated question", Body: "Noise", Options: []string{"A", "B"}}, 200)
	if f.Rev <= approvedRev {
		t.Fatalf("expected global rev > %d after unrelated mutation, got %d", approvedRev, f.Rev)
	}

	// Also bump global desk_meta.rev via another unrelated task DURING prepareMergeStandard.
	started := filepath.Join(t.TempDir(), "single-started")
	release := filepath.Join(t.TempDir(), "single-release")
	t.Setenv("VRN_MERGE_CHECKS", `{"*":"touch '`+started+`' && while [ ! -f '`+release+`' ]; do sleep 0.02; done"}`)

	mergeDone := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		rec := httptest.NewRecorder()
		req := mergeMailRequest(t, baseInput)
		attachOperatorSession(req, f.handler, testHost)
		f.handler.ServeHTTP(rec, req)
		mergeDone <- rec
	}()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(started); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for single merge check to start")
		}
		time.Sleep(15 * time.Millisecond)
	}
	f.post(t, Command{Action: "create", Repo: repo.Key, Title: "unrelated during prepare"}, 200)
	if err := os.WriteFile(release, []byte("go\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	rec := <-mergeDone
	f.read(t)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"merged":true`) || !strings.Contains(rec.Body.String(), `"verified":true`) {
		t.Fatalf("expected single merge to succeed across unrelated rev bumps, got HTTP %d: %s", rec.Code, rec.Body.String())
	}

	// Fail closed when the TARGET task itself changes after approvedRev, or when targetHead moves.
	f.git("reset", "--hard", "main")
	t.Setenv("VRN_MERGE_CHECKS", `{"*":"true"}`)
	sha2 := f.accept(t, "target mutation fail-closed")
	targetTaskID := f.Tasks[len(f.Tasks)-1].ID
	task2Rev := f.Rev
	mainHead2 := f.git("rev-parse", "main")
	input2 := f.confirmation(sha2)
	input2["rev"] = task2Rev
	input2["targetHead"] = mainHead2

	f.post(t, Command{Action: "ask", Task: targetTaskID, Title: "Target changed", Body: "Must invalidate merge", Options: []string{"A", "B"}}, 200)
	if staleRec := f.merge(t, input2); staleRec.Code != http.StatusConflict || f.git("rev-parse", "main") != mainHead2 {
		t.Fatalf("expected 409 after mutating target task, got HTTP %d: %s", staleRec.Code, staleRec.Body.String())
	}

	input2["rev"] = f.Rev
	f.git("switch", "main")
	f.git("commit", "--allow-empty", "-m", "main moved unexpectedly")
	movedMain := f.git("rev-parse", "main")
	f.git("switch", "feat/one")
	if movedRec := f.merge(t, input2); movedRec.Code == http.StatusOK || f.git("rev-parse", "main") != movedMain {
		t.Fatalf("expected rejection when main moved past targetHead, got HTTP %d: %s", movedRec.Code, movedRec.Body.String())
	}
}

func TestMergePathsScopedChecks(t *testing.T) {
	f, marker := newMergeFixture(t), filepath.Join(t.TempDir(), "web-ran")
	repo, prev, prevID := f.app.repos[f.app.project], f.git("rev-parse", "main"), ""
	t.Setenv("VRN_MERGE_CHECKS", `{"web":{"command":"touch '`+marker+`'","paths":["web/"]}}`)
	for i, rel := range []string{"docs/guide.md", "web/app.ts"} {
		mErr, wErr := os.MkdirAll(filepath.Join(repo.Path, filepath.Dir(rel)), 0o755), os.WriteFile(filepath.Join(repo.Path, rel), []byte("ok\n"), 0o600)
		f.git("add", rel)
		f.git("commit", "-m", rel)
		sha := f.git("rev-parse", "HEAD")
		s, e1 := integrationSuite(t.Context(), repo, gitcheck.Integration{TargetHead: prev, SHA: sha, Commits: []string{sha}}, []byte("{}"))
		_, e2 := s.Run(repo)(t.Context(), sha)
		if _, st := os.Stat(marker); mErr != nil || wErr != nil || e1 != nil || e2 != nil || (len(s.SkippedByPaths) == 1) != (i == 0) || (st == nil) == (i == 0) || s.ID == prevID {
			t.Fatalf("%s: suite=%+v err=(%v,%v,%v,%v) stat=%v", rel, s, mErr, wErr, e1, e2, st)
		}
		prev, prevID = sha, s.ID
	}
}
