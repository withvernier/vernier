package desk

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/plugindesk"
	"vernier/internal/gitcheck"
)

func canonicalPathForTest(t *testing.T, p string) string {
	t.Helper()
	if real, err := filepath.EvalSymlinks(p); err == nil {
		return filepath.Clean(real)
	}
	return filepath.Clean(p)
}

func initTempGitRepo(t *testing.T, dir string) string {
	t.Helper()
	run := func(args ...string) string {
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, string(out))
		}
		return strings.TrimSpace(string(out))
	}
	run("init", "-b", "main")
	run("config", "user.name", "Test User")
	run("config", "user.email", "test@example.com")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hello\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run("add", "README.md")
	run("commit", "-m", "initial")
	return run("rev-parse", "--short", "HEAD")
}

func TestTelegramReloadStrictActiveProjectNoFallbackAndPolicyParsing(t *testing.T) {
	requireDeskPostgres(t)
	ctx := t.Context()

	// Create two distinct git repos: active project WITHOUT reload script, and another repo WITH macos/sync-app.sh.
	activeDir := filepath.Join(t.TempDir(), "active-proj")
	otherDir := filepath.Join(t.TempDir(), "other-proj")
	if err := os.MkdirAll(activeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(otherDir, "macos"), 0o755); err != nil {
		t.Fatal(err)
	}
	activeSHA := initTempGitRepo(t, activeDir)
	_ = initTempGitRepo(t, otherDir)
	if err := os.WriteFile(filepath.Join(otherDir, "macos", "sync-app.sh"), []byte("#!/bin/sh\necho ok\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	a := openSharedProjectApp(t, filepath.Join(t.TempDir(), "data"), activeDir, "main")
	// Add unrelated repo into a.repos map — strict active project resolution MUST ignore it!
	otherRepo, err := gitcheck.Open(ctx, otherDir, "main")
	if err != nil {
		t.Fatalf("open otherRepo: %v", err)
	}
	a.repos[otherRepo.Key] = otherRepo

	rawActs := newAppTelegramActions(a)
	mrActs, ok := rawActs.(plugindesk.TelegramMergeReloadActions)
	if !ok {
		t.Fatalf("newAppTelegramActions does not implement plugindesk.TelegramMergeReloadActions")
	}

	// 1. Active project has neither macos/sync-app.sh nor policy.yaml reload_command -> MUST report Configured=false (NEVER fall back to otherDir!).
	target, err := mrActs.InspectReloadTarget(ctx)
	if err != nil {
		t.Fatalf("InspectReloadTarget: %v", err)
	}
	if target.Configured {
		t.Fatalf("expected Configured=false for active project without reload script, got %+v", target)
	}
	if canonicalPathForTest(t, target.RepoPath) != canonicalPathForTest(t, activeDir) || target.Project != "active-proj" || target.Branch != "main" || target.ShortSHA != activeSHA {
		t.Fatalf("unexpected target metadata: %+v (want dir=%s sha=%s)", target, activeDir, activeSHA)
	}

	// 2. Add trusted .vernier/policy.yaml reload_command in activeDir -> Configured=true with strategy=policy_command.
	if err := os.MkdirAll(filepath.Join(activeDir, ".vernier"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(activeDir, ".vernier", "policy.yaml"), []byte("version: 1\nreload_command: make reload-local\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	target, err = mrActs.InspectReloadTarget(ctx)
	if err != nil || !target.Configured || target.Strategy != "policy_command" {
		t.Fatalf("InspectReloadTarget(policy) = (%+v, %v), want Configured=true policy_command", target, err)
	}

	// 3. Reject invalid/multi-document policy.yaml or newline injection fail-closed.
	badPolicy := filepath.Join(t.TempDir(), "bad.yaml")
	_ = os.WriteFile(badPolicy, []byte("reload_command: \"echo a\\nrm -rf /\"\n"), 0o600)
	if got := readTrustedPolicyReloadCommand(badPolicy); got != "" {
		t.Fatalf("newline command must be rejected, got %q", got)
	}
	multiDoc := filepath.Join(t.TempDir(), "multi.yaml")
	_ = os.WriteFile(multiDoc, []byte("reload_command: make a\n---\nreload_command: make b\n"), 0o600)
	if got := readTrustedPolicyReloadCommand(multiDoc); got != "" {
		t.Fatalf("multi-document YAML must be rejected, got %q", got)
	}

	// 4. Add macos/sync-app.sh in activeDir -> preferred strategy=sync_app.
	if err := os.MkdirAll(filepath.Join(activeDir, "macos"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(activeDir, "macos", "sync-app.sh"), []byte("#!/bin/sh\necho ok\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	target, err = mrActs.InspectReloadTarget(ctx)
	if err != nil || !target.Configured || target.Strategy != "sync_app" {
		t.Fatalf("InspectReloadTarget(sync_app) = (%+v, %v), want Configured=true sync_app", target, err)
	}
}

func assertReloadEnvForTest(t *testing.T) {
	t.Helper()
	env := buildTelegramReloadEnv([]string{"HOME=/Users/tester", "PATH=/custom/bin"}, 12345)
	envMap := map[string]string{}
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok {
			envMap[k] = v
		}
	}
	if envMap["VERNIER_WAIT_DESK_PID"] != "12345" || envMap["VERNIER_APP_DST"] != "/Applications/Vernier.app" {
		t.Fatalf("unexpected reload env vars: pid=%q dst=%q", envMap["VERNIER_WAIT_DESK_PID"], envMap["VERNIER_APP_DST"])
	}
	for _, wantPath := range []string{"/Users/tester/.bun/bin", "/Users/tester/.local/bin", "/Users/tester/go/bin", "/opt/homebrew/opt/postgresql@17/bin", "/opt/homebrew/bin", "/usr/local/go/bin", "/usr/local/bin", "/usr/bin", "/bin"} {
		if !strings.Contains(envMap["PATH"], wantPath) {
			t.Fatalf("reload PATH missing %q: %s", wantPath, envMap["PATH"])
		}
	}
}

func TestTelegramReloadSingleFlightEnvMarkerAndFailureTail(t *testing.T) {
	requireDeskPostgres(t)
	ctx := t.Context()

	repoDir := filepath.Join(t.TempDir(), "vernier-dogfood")
	if err := os.MkdirAll(filepath.Join(repoDir, "macos"), 0o755); err != nil {
		t.Fatal(err)
	}
	headSHA := initTempGitRepo(t, repoDir)
	if err := os.WriteFile(filepath.Join(repoDir, "macos", "sync-app.sh"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	dataDir := filepath.Join(t.TempDir(), "data")
	a := openSharedProjectApp(t, dataDir, repoDir, "main")
	mrActs := newAppTelegramActions(a).(plugindesk.TelegramMergeReloadActions)
	assertReloadEnvForTest(t)

	// Hook reload starter to test single-flight lock + async build failure tail notification.
	releaseCh := make(chan struct{})
	releaseOnce := sync.OnceFunc(func() { close(releaseCh) })
	failCh := make(chan plugindesk.TelegramReloadNotification, 1)
	var capturedRepo string
	var capturedSpec projectReloadSpec
	var capturedEnv []string
	defaultTelegramReloadManager.mu.Lock()
	prevStarter := defaultTelegramReloadManager.starter
	defaultTelegramReloadManager.starter = func(rp string, spec projectReloadSpec, e []string, out io.Writer) (func() error, error) {
		capturedRepo, capturedSpec, capturedEnv = rp, spec, e
		return func() error {
			<-releaseCh
			_, _ = io.WriteString(out, "line1\ncompiling...\nERROR: build failed on sync-app.sh\n")
			return errors.New("exit status 1")
		}, nil
	}
	defaultTelegramReloadManager.mu.Unlock()
	t.Cleanup(func() {
		releaseOnce()
		defaultTelegramReloadManager.wg.Wait()
		defaultTelegramReloadManager.mu.Lock()
		defaultTelegramReloadManager.starter = prevStarter
		defaultTelegramReloadManager.mu.Unlock()
	})

	res, err := mrActs.StartProjectReload(ctx, func(n plugindesk.TelegramReloadNotification) {
		failCh <- n
	})
	if err != nil {
		t.Fatalf("StartProjectReload: %v", err)
	}
	if res.Project != "vernier-dogfood" || res.Strategy != "sync_app" || res.ShortSHA != headSHA {
		t.Fatalf("unexpected reload result: %+v", res)
	}
	if canonicalPathForTest(t, capturedRepo) != canonicalPathForTest(t, repoDir) || capturedSpec.Strategy != "sync_app" {
		t.Fatalf("unexpected captured starter args: repo=%q spec=%+v", capturedRepo, capturedSpec)
	}
	if !strings.Contains(strings.Join(capturedEnv, "\n"), "VERNIER_WAIT_DESK_PID="+strconv.Itoa(os.Getpid())) {
		t.Fatalf("captured env missing VERNIER_WAIT_DESK_PID")
	}

	// Single-flight lock must reject concurrent invocation and InspectReloadTarget must report InProgress=true.
	if st, err := mrActs.InspectReloadTarget(ctx); err != nil || !st.InProgress {
		t.Fatalf("expected InProgress=true while reload running, got (%+v, %v)", st, err)
	}
	if _, err := mrActs.StartProjectReload(ctx, nil); err == nil || !strings.Contains(err.Error(), "уже выполняется") {
		t.Fatalf("concurrent StartProjectReload = %v, want single-flight error", err)
	}

	// Same-PID pending marker must NOT be consumed prematurely before restart.
	if notif, err := mrActs.ConsumeReloadNotification(ctx); err != nil || notif != nil {
		t.Fatalf("ConsumeReloadNotification(same PID) = (%+v, %v), want (nil, nil)", notif, err)
	}

	// Release waiter -> triggers failure callback with build tail and releases single-flight lock.
	releaseOnce()
	select {
	case notif := <-failCh:
		if notif.Success || !strings.Contains(notif.Detail, "ERROR: build failed on sync-app.sh") {
			t.Fatalf("unexpected failure notification: %+v", notif)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for reload failure notification")
	}
	defaultTelegramReloadManager.wg.Wait()
	if st, err := mrActs.InspectReloadTarget(ctx); err != nil || st.InProgress {
		t.Fatalf("expected InProgress=false after reload exit, got (%+v, %v)", st, err)
	}

	// Simulate post-restart marker from previous PID -> ConsumeReloadNotification returns Success=true and deletes marker.
	markerPath := filepath.Join(a.authRoot, telegramReloadMarkerFilename)
	rawMarker, _ := json.Marshal(telegramReloadMarker{
		Project:  "vernier-dogfood",
		RepoPath: canonicalPathForTest(t, repoDir),
		Branch:   "main",
		ShortSHA: "oldsha",
		PID:      os.Getpid() + 99999,
		Status:   "pending",
	})
	if err := os.WriteFile(markerPath, rawMarker, 0o600); err != nil {
		t.Fatal(err)
	}
	notif, err := mrActs.ConsumeReloadNotification(ctx)
	if err != nil || notif == nil || !notif.Success || notif.Project != "vernier-dogfood" || notif.Branch != "main" || notif.ShortSHA != headSHA {
		t.Fatalf("ConsumeReloadNotification(post-restart) = (%+v, %v), want success with live head %s", notif, err, headSHA)
	}
	if _, err := os.Stat(markerPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("marker file must be removed after consumption, stat err=%v", err)
	}
}

func runGitInDirForTest(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git -C %s %v: %v\n%s", dir, args, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func seedAcceptedMergeTaskForTest(t *testing.T, a *App, repoDir, title, filePath, content, branch string) string {
	t.Helper()
	ctx := t.Context()
	wtDir := filepath.Join(t.TempDir(), strings.ReplaceAll(branch, "/", "-"))
	runGitInDirForTest(t, repoDir, "worktree", "add", "-b", branch, wtDir, "main")
	wtDir = canonicalPathForTest(t, wtDir)
	wtBase := runGitInDirForTest(t, wtDir, "rev-parse", "HEAD")

	opCtx := deskkit.WithPrincipal(ctx, deskkit.Principal{Role: RoleOperator, ID: "operator:local"})
	agentCtx := deskkit.WithPrincipal(ctx, deskkit.Principal{Role: RoleAgent, ID: "agent:token"})
	curRev, err := dbgen.New(a.db).GetDeskRev(ctx)
	if err != nil {
		t.Fatalf("GetDeskRev: %v", err)
	}
	created, err := applyChange(a, opCtx, Command{Action: "create", Rev: curRev, Title: title, Repo: a.project, Branch: "main"})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	planRes, err := applyChange(a, agentCtx, Command{
		Action: "plan", Task: created.Task, Rev: created.Rev,
		Rows: []Criteria{{Text: "Добавить " + filePath, Paths: []string{filePath}}},
	})
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	appPlan, err := applyChange(a, opCtx, Command{Action: "approve", ID: planRes.Request, Rev: planRes.Rev})
	if err != nil {
		t.Fatalf("approve plan: %v", err)
	}
	startRes, err := applyChange(a, agentCtx, Command{
		Action: "start", Task: created.Task, Part: "R1", Rev: appPlan.Rev,
		Holder: "agent", Root: wtDir, Branch: branch, SHA: wtBase,
	})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wtDir, filePath), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	runGitInDirForTest(t, wtDir, "add", filePath)
	runGitInDirForTest(t, wtDir, "commit", "-m", "feat: "+filePath)
	commitSHA := runGitInDirForTest(t, wtDir, "rev-parse", "HEAD")

	subRes, err := applyChange(a, agentCtx, Command{
		Action: "submit", Task: created.Task, Part: "R1", Run: startRes.Run, Rev: startRes.Rev,
		Root: wtDir, Branch: branch, SHA: commitSHA, Holder: "agent", Body: "Готово к слиянию",
	})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	if _, err := applyChange(a, opCtx, Command{Action: "approve", ID: subRes.Request, Rev: subRes.Rev}); err != nil {
		t.Fatalf("approve submit: %v", err)
	}
	return commitSHA
}

func TestTelegramMergeActionsRealA4SingleAndBlockedAndReloadable(t *testing.T) {
	requireDeskPostgres(t)
	ctx := t.Context()

	repoDir := filepath.Join(t.TempDir(), "vernier-merge")
	if err := os.MkdirAll(filepath.Join(repoDir, "macos"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = initTempGitRepo(t, repoDir)
	// Commit macos/sync-app.sh and a minimal .vernier/policy.yaml on main so repo is clean & reloadable.
	if err := os.WriteFile(filepath.Join(repoDir, "macos", "sync-app.sh"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repoDir, ".vernier"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, ".vernier", "policy.yaml"), []byte("version: 1\nprofile: standard\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGitInDirForTest(t, repoDir, "add", ".")
	runGitInDirForTest(t, repoDir, "commit", "-m", "add sync-app and policy")

	a := openSharedProjectApp(t, filepath.Join(t.TempDir(), "data"), repoDir, "main")
	mrActs := newAppTelegramActions(a).(plugindesk.TelegramMergeReloadActions)
	featSHA := seedAcceptedMergeTaskForTest(t, a, repoDir, "Слить через Telegram A4", "feature.txt", "merged via telegram A4\n", "feat/tg-merge-demo")

	// ListMerges must return the task as ready (canMerge=true) and Reloadable=true.
	list, err := mrActs.ListMerges(ctx)
	if err != nil {
		t.Fatalf("ListMerges: %v", err)
	}
	if !list.Reloadable || len(list.Ready) != 1 || !list.Ready[0].CanMerge {
		t.Fatalf("ListMerges = %+v, want 1 ready merge and Reloadable=true", list)
	}
	taskKey := list.Ready[0].TaskKey

	// Unknown task must return honest Russian error.
	if _, err := mrActs.ExecuteMergeTask(ctx, "VRN-999999", 0); err == nil || !strings.Contains(err.Error(), "не найдена") {
		t.Fatalf("ExecuteMergeTask(unknown) = %v, want not-found Russian error", err)
	}

	// Execute real A4 single merge via MergeFromMail(confirm_l4=true) and verify main advanced to featSHA!
	mergeRes, err := mrActs.ExecuteMergeTask(ctx, taskKey, list.Rev)
	if err != nil {
		t.Fatalf("ExecuteMergeTask(%s): %v", taskKey, err)
	}
	if !mergeRes.Reloadable || mergeRes.Target != "main" || mergeRes.MergedCount != 1 {
		t.Fatalf("unexpected ExecuteMergeTask result: %+v", mergeRes)
	}
	if gotHead := runGitInDirForTest(t, repoDir, "rev-parse", "main"); gotHead != featSHA {
		t.Fatalf("main HEAD = %s, want %s after real A4 merge", gotHead, featSHA)
	}
	if got := fmt.Sprint(mergeRes.MergedTasks); !strings.Contains(got, taskKey) {
		t.Fatalf("MergedTasks = %v, want %s", mergeRes.MergedTasks, taskKey)
	}

	// Now seed two disjoint branches off new main and execute real A4 batch merge via ExecuteMergeAll!
	_ = seedAcceptedMergeTaskForTest(t, a, repoDir, "Пакетное слияние A", "batch_a.txt", "a\n", "feat/tg-batch-a")
	_ = seedAcceptedMergeTaskForTest(t, a, repoDir, "Пакетное слияние B", "batch_b.txt", "b\n", "feat/tg-batch-b")

	batchRes, err := mrActs.ExecuteMergeAll(ctx, 0)
	if err != nil {
		t.Fatalf("ExecuteMergeAll: %v", err)
	}
	if !batchRes.Reloadable || batchRes.Target != "main" || batchRes.MergedCount != 2 || len(batchRes.MergedTasks) != 2 {
		t.Fatalf("unexpected ExecuteMergeAll result: %+v", batchRes)
	}
	if _, err := os.Stat(filepath.Join(repoDir, "batch_a.txt")); err != nil {
		t.Fatalf("batch_a.txt missing on main after batch merge: %v", err)
	}
	if _, err := os.Stat(filepath.Join(repoDir, "batch_b.txt")); err != nil {
		t.Fatalf("batch_b.txt missing on main after batch merge: %v", err)
	}
}
