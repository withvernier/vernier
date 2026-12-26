package coordination_test

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"vernier/internal/coordinator"
	"vernier/internal/desk/orchestration/coordination"
	deskruntime "vernier/internal/desk/runtime"
	"vernier/internal/gitcheck"
)

type spySnapshotBackend struct {
	inner        gitcheck.SnapshotBackend
	mu           sync.Mutex
	hashPaths    []string
	captureCalls int
	onCapture    func(count int)
}

func newSpySnapshotBackend() *spySnapshotBackend {
	return &spySnapshotBackend{inner: gitcheck.DefaultSnapshotBackend}
}

func (b *spySnapshotBackend) HashFileBlob(ctx context.Context, root, relPath string) (string, error) {
	b.mu.Lock()
	b.hashPaths = append(b.hashPaths, relPath)
	b.mu.Unlock()
	return b.inner.HashFileBlob(ctx, root, relPath)
}

func (b *spySnapshotBackend) CaptureLiveCheckpoint(ctx context.Context, root string, runID int64) (gitcheck.LiveCheckpoint, error) {
	cp, err := b.inner.CaptureLiveCheckpoint(ctx, root, runID)
	b.mu.Lock()
	b.captureCalls++
	n := b.captureCalls
	cb := b.onCapture
	b.mu.Unlock()
	if cb != nil {
		cb(n)
	}
	return cp, err
}

func (b *spySnapshotBackend) DiffTrees(ctx context.Context, repoRoot, baseTree, headTree string, maxTotalBytes, maxFileBytes int) (gitcheck.DiffPatch, error) {
	return b.inner.DiffTrees(ctx, repoRoot, baseTree, headTree, maxTotalBytes, maxFileBytes)
}

func (b *spySnapshotBackend) DiffTreeFileBlobs(ctx context.Context, repoRoot, baseTree, headTree string) (map[string]string, error) {
	return b.inner.DiffTreeFileBlobs(ctx, repoRoot, baseTree, headTree)
}

func (b *spySnapshotBackend) CleanupLiveSnapshotRef(ctx context.Context, repoRoot string, runID int64) error {
	return b.inner.CleanupLiveSnapshotRef(ctx, repoRoot, runID)
}

func (b *spySnapshotBackend) stats() (hashCount, captureCount int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.hashPaths), b.captureCalls
}

func runSnapTestGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", append([]string{
		"-C", dir,
		"-c", "user.name=Tester",
		"-c", "user.email=tester@example.invalid",
		"-c", "core.hooksPath=/dev/null",
		"-c", "commit.gpgSign=false",
	}, args...)...)
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func waitForSnapDispatchTerminal(t *testing.T, f *coordTestFixture, dispatchID int64, timeout time.Duration) coordination.CoordinatorDispatch {
	t.Helper()
	var last coordination.CoordinatorDispatch
	for deadline := time.Now().Add(timeout); time.Now().Before(deadline); time.Sleep(40 * time.Millisecond) {
		if d, ok := findDispatchByID(f.getStatus(t), dispatchID); ok {
			last = d
			switch d.Status {
			case coordinator.DispatchCompleted, coordinator.DispatchFailed, coordinator.DispatchStopped:
				return d
			}
		}
	}
	t.Fatalf("timed out waiting for dispatch %d to terminate; last=%+v", dispatchID, last)
	return last
}

func TestClassifyDispatchSnapshotCommand(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		cmd       string
		preSubmit bool
		post      string
	}{
		{name: "go_test", cmd: "go test -race ./internal/desk/orchestration/coordination", post: "test_run"},
		{name: "bun_test", cmd: "cd web && bun test", post: "test_run"},
		{name: "npm_run_test", cmd: "npm run test:unit", post: "test_run"},
		{name: "pytest", cmd: "python3 -m pytest tests/", post: "test_run"},
		{name: "vrn_evaluate", cmd: `vrn agent evaluate -ref HEAD -cmd 'go test -race ./pkg'`, post: "eval_check"},
		{name: "vrn_eval_short", cmd: "vrn agent eval ./pkg", post: "eval_check"},
		{name: "vrn_evaluate_subshell", cmd: `EV=$(vrn agent evaluate -ref HEAD -scenario 'VRN-1213' -cmd 'go test ./...' | jq -c '[.scenario_evidence]')`, post: "eval_check"},
		{name: "go_run_vrn_arch_check", cmd: "go run ./cmd/vrn agent arch check -reflexion -strict", post: "eval_check"},
		{name: "vrn_test_guard", cmd: "vrn agent test-guard -worktree", post: "eval_check"},
		{name: "test_and_evaluate_prefers_eval", cmd: "go test -race ./pkg && vrn agent evaluate -ref HEAD -cmd 'go test ./pkg'", post: "eval_check"},
		{name: "vrn_submit_pipe", cmd: `NEXT=$(vrn agent next VRN-1213) && REV=12 && printf '%s' "$EV" | vrn agent submit VRN-1213 -rev "$REV" -part R4 -run 1 -sha abc -evidence - -body done`, preSubmit: true},
		{name: "vrn_submit_with_port_flag", cmd: `VRN_PORT=8791 vrn agent -port 8791 submit VRN-1213 -rev 12 -part R4 -body ok`, preSubmit: true},
		{name: "vrn_eval_then_submit", cmd: `EV=$(vrn agent evaluate -ref HEAD -cmd 'go test ./...') && vrn agent submit VRN-1213 -rev 12 -part R4 -body ok`, preSubmit: true, post: "eval_check"},
		{name: "submit_help_ignored", cmd: "vrn agent submit --help"},
		{name: "evaluate_help_ignored", cmd: "vrn agent evaluate -h"},
		{name: "commit_msg_with_keywords_ignored", cmd: `git commit -m "fix; go test ./... && vrn agent evaluate && vrn agent submit"`},
		{name: "echo_ignored", cmd: `echo "vrn agent submit"`},
		{name: "git_status_ignored", cmd: "git status --short"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			gotPre, gotPost := coordination.ClassifyDispatchSnapshotCommand(tc.cmd)
			if gotPre != tc.preSubmit || gotPost != tc.post {
				t.Fatalf("ClassifyDispatchSnapshotCommand(%q) = (pre=%v, post=%q), want (pre=%v, post=%q)",
					tc.cmd, gotPre, gotPost, tc.preSubmit, tc.post)
			}
		})
	}
}

func buildSnapshotE2EWorkerScript(gate1, gate3 string) string {
	return strings.Join([]string{
		"cat >/dev/null",
		// 1. Read pkg/a.go then Edit pkg/a.go (agent_observed)
		`printf '%s\n' '{"type":"assistant","message":{"id":"m1","content":[{"type":"tool_use","id":"tu-read-a","name":"Read","input":{"file_path":"pkg/a.go"}}]}}'`,
		`printf '%s\n' '{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"tu-read-a","is_error":false,"content":"ok"}]}}'`,
		`printf '%s\n' '{"type":"assistant","message":{"id":"m2","content":[{"type":"tool_use","id":"tu-edit-a1","name":"Edit","input":{"file_path":"pkg/a.go"}}]}}'`,
		`printf 'package pkg\n\nfunc A() int { return 1 }\n' > pkg/a.go`,
		`printf '%s\n' '{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"tu-edit-a1","is_error":false,"content":"ok"}]}}'`,
		// 2. Edit pkg/b.go without prior Read (blind_edit)
		`printf '%s\n' '{"type":"assistant","message":{"id":"m3","content":[{"type":"tool_use","id":"tu-edit-b1","name":"Edit","input":{"file_path":"pkg/b.go"}}]}}'`,
		`printf 'package pkg\n\nfunc B() int { return 2 }\n' > pkg/b.go`,
		`printf '%s\n' '{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"tu-edit-b1","is_error":false,"content":"ok"}]}}'`,
		// 3. Create new file pkg/new.go (agent_observed, NOT blind_edit)
		`printf '%s\n' '{"type":"assistant","message":{"id":"m4","content":[{"type":"tool_use","id":"tu-write-new","name":"Write","input":{"file_path":"pkg/new.go"}}]}}'`,
		`printf 'package pkg\n\nfunc New() int { return 3 }\n' > pkg/new.go`,
		`printf '%s\n' '{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"tu-write-new","is_error":false,"content":"ok"}]}}'`,
		// 4. Level 2 checkpoint #1: test_run (even on failing test)
		`printf '%s\n' '{"type":"assistant","message":{"id":"m5","content":[{"type":"tool_use","id":"tu-test-1","name":"Bash","input":{"command":"go test ./pkg/..."}}]}}'`,
		`printf '%s\n' '{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"tu-test-1","is_error":true,"content":"--- FAIL: TestA\nexit status 1"}]}}'`,
		`while [ ! -f "` + gate1 + `" ]; do sleep 0.01; done`,
		// 5. Edit pkg/a.go second time (chains prev_blob_oid = v1)
		`printf '%s\n' '{"type":"assistant","message":{"id":"m6","content":[{"type":"tool_use","id":"tu-edit-a2","name":"Edit","input":{"file_path":"pkg/a.go"}}]}}'`,
		`printf 'package pkg\n\nfunc A() int { return 42 }\n' > pkg/a.go`,
		`printf '%s\n' '{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"tu-edit-a2","is_error":false,"content":"ok"}]}}'`,
		// 6. Level 2 checkpoint #2: eval_check
		`printf '%s\n' '{"type":"assistant","message":{"id":"m7","content":[{"type":"tool_use","id":"tu-eval-1","name":"Bash","input":{"command":"EV=$(vrn agent evaluate -ref HEAD -cmd '\''go test ./pkg/...'\'')"}}]}}'`,
		`printf '%s\n' '{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"tu-eval-1","is_error":false,"content":"ok"}]}}'`,
		// 7. Level 2 checkpoint #3: pre_submit on EventToolStart
		`printf '%s\n' '{"type":"assistant","message":{"id":"m8","content":[{"type":"tool_use","id":"tu-submit-1","name":"Bash","input":{"command":"vrn agent submit VRN-1 -rev 1 -part R1 -body done"}}]}}'`,
		`while [ ! -f "` + gate3 + `" ]; do sleep 0.01; done`,
		`printf '%s\n' '{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"tu-submit-1","is_error":false,"content":"submitted"}]}}'`,
		`printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"result":"done"}'`,
	}, "\n")
}

func assertSnapshotE2EResults(t *testing.T, svc *deskruntime.SnapshotService, runID int64, baseBlobA, baseBlobB string) {
	t.Helper()
	listResp, err := svc.ListRunSnapshots(t.Context(), runID, deskruntime.ListRunSnapshotsFilter{})
	if err != nil {
		t.Fatalf("ListRunSnapshots: %v", err)
	}
	if listResp.BlobCount != 4 || len(listResp.WriteBlobSnapshots) != 4 {
		t.Fatalf("expected 4 Level-1 blob snapshots, got count=%d rows=%+v", listResp.BlobCount, listResp.WriteBlobSnapshots)
	}
	b0, b1, b2, b3 := listResp.WriteBlobSnapshots[0], listResp.WriteBlobSnapshots[1], listResp.WriteBlobSnapshots[2], listResp.WriteBlobSnapshots[3]
	if b0.FilePath != "pkg/a.go" || b0.OriginKind != "agent_observed" || b0.PrevBlobOid != baseBlobA || b0.NewBlobOid == "" || b0.NewBlobOid == baseBlobA || b0.ToolCallID != "tu-edit-a1" {
		t.Fatalf("unexpected blob[0]: %+v", b0)
	}
	if b1.FilePath != "pkg/b.go" || b1.OriginKind != "blind_edit" || b1.PrevBlobOid != baseBlobB || b1.NewBlobOid == "" || b1.ToolCallID != "tu-edit-b1" {
		t.Fatalf("unexpected blob[1]: %+v", b1)
	}
	if b2.FilePath != "pkg/new.go" || b2.OriginKind != "agent_observed" || b2.PrevBlobOid != "" || b2.NewBlobOid == "" || b2.ToolCallID != "tu-write-new" {
		t.Fatalf("unexpected blob[2]: %+v", b2)
	}
	if b3.FilePath != "pkg/a.go" || b3.OriginKind != "agent_observed" || b3.PrevBlobOid != b0.NewBlobOid || b3.NewBlobOid == "" || b3.NewBlobOid == b0.NewBlobOid || b3.ToolCallID != "tu-edit-a2" {
		t.Fatalf("unexpected blob[3]: %+v", b3)
	}

	if listResp.LiveCount != 3 || len(listResp.LiveSnapshots) != 3 {
		t.Fatalf("expected 3 Level-2 live checkpoints, got count=%d rows=%+v", listResp.LiveCount, listResp.LiveSnapshots)
	}
	l0, l1, l2 := listResp.LiveSnapshots[0], listResp.LiveSnapshots[1], listResp.LiveSnapshots[2]
	if l0.TriggerKind != "test_run" || l0.ActorKind != "worker" || l0.OriginKind != "agent_observed" || l0.TreeSHA == "" {
		t.Fatalf("unexpected live[0]: %+v", l0)
	}
	if l0.FileBlobs["pkg/a.go"] != b0.NewBlobOid || l0.FileBlobs["pkg/b.go"] != b1.NewBlobOid || l0.FileBlobs["pkg/new.go"] != b2.NewBlobOid {
		t.Fatalf("live[0] file_blobs mismatch: %+v", l0.FileBlobs)
	}
	if l1.TriggerKind != "eval_check" || l1.ActorKind != "worker" || l1.ParentTreeSHA != l0.TreeSHA || l1.TreeSHA == l0.TreeSHA {
		t.Fatalf("unexpected live[1]: %+v", l1)
	}
	if l1.FileBlobs["pkg/a.go"] != b3.NewBlobOid {
		t.Fatalf("live[1] pkg/a.go blob = %q, want %q", l1.FileBlobs["pkg/a.go"], b3.NewBlobOid)
	}
	if l2.TriggerKind != "pre_submit" || l2.ActorKind != "worker" || l2.ParentTreeSHA != l1.TreeSHA || l2.TreeSHA != l1.TreeSHA {
		t.Fatalf("unexpected live[2]: %+v", l2)
	}

	// Verify tree..tree diff between test_run (seq 1) and eval_check (seq 2).
	diffResp, err := svc.DiffRunSnapshots(t.Context(), runID, deskruntime.DiffRunSnapshotsRequest{FromSeq: 1, ToSeq: 2})
	if err != nil {
		t.Fatalf("DiffRunSnapshots(1..2): %v", err)
	}
	if len(diffResp.Files) != 1 || diffResp.Files[0].Path != "pkg/a.go" || !strings.Contains(diffResp.Files[0].Patch, "+func A() int { return 42 }") {
		raw, _ := json.Marshal(diffResp)
		t.Fatalf("unexpected tree..tree diff 1..2: %s", raw)
	}
}

func TestSupervisorSnapshotsEndToEndLevel1AndLevel2(t *testing.T) {
	spy := newSpySnapshotBackend()
	f, _, _ := newSupervisorFixture(t, coordination.WithSupervisorSnapshotBackend(spy))
	allowTestBinaries(f, "/bin/sh")

	repo, ok := f.app.activeRepo()
	if !ok {
		t.Fatalf("active repo missing")
	}
	runSnapTestGit(t, repo.Path, "add", "pkg/a.go", "pkg/b.go", "pkg/c.go")
	runSnapTestGit(t, repo.Path, "commit", "-m", "commit pkg fixtures")
	baseBlobA := runSnapTestGit(t, repo.Path, "rev-parse", "HEAD:pkg/a.go")
	baseBlobB := runSnapTestGit(t, repo.Path, "rev-parse", "HEAD:pkg/b.go")

	gate1 := filepath.Join(f.cfgDir, "gate1")
	gate3 := filepath.Join(f.cfgDir, "gate3")
	spy.onCapture = func(n int) {
		if n == 1 {
			_ = os.WriteFile(gate1, []byte("ok"), 0o600)
		} else if n == 3 {
			_ = os.WriteFile(gate3, []byte("ok"), 0o600)
		}
	}

	saveTestRunnerProfile(t, f, "claude-snap", coordinator.RunnerProfile{
		Label: "Claude Snap", Binary: "/bin/sh", Args: []string{"-c", buildSnapshotE2EWorkerScript(gate1, gate3)},
		Parser: coordinator.ParserClaudeJSONL, PromptMode: coordinator.PromptModeStdin,
	})
	dispatched := refreshAndApproveSingle(t, f, "P1 · supervisor snapshots e2e", []string{"pkg/a.go", "pkg/b.go", "pkg/new.go"}, "claude-snap")
	finalDispatch := waitForSnapDispatchTerminal(t, f, dispatched.ID, 15*time.Second)
	if finalDispatch.WorkRunID <= 0 {
		t.Fatalf("expected positive WorkRunID on dispatch, got %+v", finalDispatch)
	}

	hashCount, captureCount := spy.stats()
	if hashCount != 4 || captureCount != 3 {
		t.Fatalf("expected O(1) hashCount=4 and checkpoint captureCount=3, got hashCount=%d captureCount=%d", hashCount, captureCount)
	}

	svc := &deskruntime.SnapshotService{DB: f.app.db, RepoLookup: f.app.repoForBranch}
	assertSnapshotE2EResults(t, svc, finalDispatch.WorkRunID, baseBlobA, baseBlobB)

	// Verify GC removed refs/vernier/live/<run_id> after the run ended.
	liveRef, err := gitcheck.LiveSnapshotRef(finalDispatch.WorkRunID)
	if err != nil {
		t.Fatalf("LiveSnapshotRef: %v", err)
	}
	cmd := exec.CommandContext(t.Context(), "git", "-C", repo.Path, "rev-parse", "--verify", "--quiet", liveRef)
	if err := cmd.Run(); err == nil {
		t.Fatalf("expected live ref %s to be cleaned up by GC when work_run ended", liveRef)
	}
}

func TestSupervisorSnapshotsO1HotPathGuardsAndDeletion(t *testing.T) {
	spy := newSpySnapshotBackend()
	f, sup, _ := newSupervisorFixture(t, coordination.WithSupervisorSnapshotBackend(spy))

	repo, ok := f.app.activeRepo()
	if !ok {
		t.Fatalf("active repo missing")
	}
	runSnapTestGit(t, repo.Path, "add", "pkg/a.go", "pkg/b.go", "pkg/c.go")
	runSnapTestGit(t, repo.Path, "commit", "-m", "commit pkg fixtures")
	baseSHA := runSnapTestGit(t, repo.Path, "rev-parse", "HEAD")

	wtDir := filepath.Join(repo.Path, ".worktrees", "wt-guard")
	runSnapTestGit(t, repo.Path, "worktree", "add", "-b", "coord/snap-guard", wtDir, "main")
	if resolved, rErr := filepath.EvalSymlinks(wtDir); rErr == nil {
		wtDir = resolved
	}
	t.Cleanup(func() { cleanupRunnerWorktree(repo.Path, wtDir, "coord/snap-guard") })

	taskID := f.createApprovedTask(t, "P1 · o1 guards", []string{"pkg/a.go", "pkg/b.go"})
	rev := f.currentRev(t)
	startRes, err := f.app.change(t.Context(), Command{
		Action: "start", Rev: rev, Task: taskID, Part: "R1", Plan: 1,
		Holder: "worker-snap-guard", Root: wtDir, Branch: "coord/snap-guard", SHA: baseSHA,
	})
	if err != nil || startRes.Run <= 0 {
		t.Fatalf("start work_run: res=%+v err=%v", startRes, err)
	}
	t.Cleanup(func() { f.app.stopRunnerWorkRunBestEffort(taskID, startRes.Run, "worker-snap-guard") })

	profile := coordinator.RunnerProfile{Label: "claude", Binary: "claude", Parser: coordinator.ParserClaudeJSONL}
	ad := sup.TrackDispatch(coordination.CoordinatorDispatch{
		ID: 901, TaskID: taskID, TaskKey: "VRN-1", PartKey: "R1", ProfileID: "claude", WorktreePath: wtDir,
	}, profile, startRes.Run)
	ad.ConfigureEpisodeRepo(wtDir, baseSHA)

	var recorded atomic.Bool
	// 1. Denied write and failed write must not call HashFileBlob or CaptureLiveCheckpoint.
	sup.HandleDispatchEvent(ad, 901, "", &recorded, coordinator.ParsedEvent{
		Kind: coordinator.EventToolEnd, IsError: true,
		Tool: &coordinator.ToolEvent{CallID: "c-deny", Action: "write", ToolName: "Edit", Paths: []string{"pkg/a.go"}, Denied: true, DenyCode: "write_scope_denied"},
	})
	sup.HandleDispatchEvent(ad, 901, "", &recorded, coordinator.ParsedEvent{
		Kind: coordinator.EventToolEnd, IsError: true,
		Tool: &coordinator.ToolEvent{CallID: "c-fail", Action: "write", ToolName: "Edit", Paths: []string{"pkg/a.go"}},
	})
	// 2. Out-of-worktree traversal and .git paths are rejected without hitting backend.
	sup.HandleDispatchEvent(ad, 901, "", &recorded, coordinator.ParsedEvent{
		Kind: coordinator.EventToolEnd,
		Tool: &coordinator.ToolEvent{CallID: "c-escape", Action: "write", ToolName: "Write", Paths: []string{"../escape.go", ".git/config"}},
	})
	// 3. Denied test command must not trigger Level-2 checkpoint.
	sup.HandleDispatchEvent(ad, 901, "", &recorded, coordinator.ParsedEvent{
		Kind: coordinator.EventToolEnd, IsError: true,
		Tool: &coordinator.ToolEvent{CallID: "c-deny-test", Action: "exec", ToolName: "Bash", Command: "go test ./...", Denied: true, DenyCode: "hook_denied"},
	})
	if h, c := spy.stats(); h != 0 || c != 0 {
		t.Fatalf("expected 0 backend calls for denied/failed/escaped events, got hash=%d capture=%d", h, c)
	}

	// 4. Valid edits via absolute path + shell rm deletion stay strictly O(1) (0 CaptureLiveCheckpoint calls).
	absA := filepath.Join(wtDir, "pkg", "a.go")
	if err := os.WriteFile(absA, []byte("package pkg\n\nfunc A() int { return 7 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sup.HandleDispatchEvent(ad, 901, "", &recorded, coordinator.ParsedEvent{
		Kind: coordinator.EventToolEnd,
		Tool: &coordinator.ToolEvent{CallID: "c-abs", Action: "write", ToolName: "Edit", Paths: []string{absA}},
	})
	if err := os.Remove(filepath.Join(wtDir, "pkg", "b.go")); err != nil {
		t.Fatal(err)
	}
	sup.HandleDispatchEvent(ad, 901, "", &recorded, coordinator.ParsedEvent{
		Kind: coordinator.EventToolEnd,
		Tool: &coordinator.ToolEvent{CallID: "c-rm", Action: "exec", ToolName: "Bash", Command: "rm pkg/b.go"},
	})
	if h, c := spy.stats(); h != 2 || c != 0 {
		t.Fatalf("expected O(1) hot path hash=2 capture=0, got hash=%d capture=%d", h, c)
	}

	// 5. Planning dispatch (workRunID=0, part=plan) never invokes snapshot backend.
	planAD := sup.TrackDispatch(coordination.CoordinatorDispatch{
		ID: 902, TaskID: taskID, TaskKey: "VRN-1", PartKey: "plan", ProfileID: "claude", WorktreePath: repo.Path,
	}, profile, 0)
	sup.HandleDispatchEvent(planAD, 902, "", &recorded, coordinator.ParsedEvent{
		Kind: coordinator.EventToolEnd,
		Tool: &coordinator.ToolEvent{CallID: "c-plan", Action: "exec", ToolName: "Bash", Command: "go test ./..."},
	})
	if h, c := spy.stats(); h != 2 || c != 0 {
		t.Fatalf("plan dispatch must not capture snapshots, got hash=%d capture=%d", h, c)
	}

	// 6. Explicit CaptureDispatchCheckpoint records a Level-2 checkpoint and updates SnapshotStats.
	cp, err := sup.CaptureDispatchCheckpoint(t.Context(), ad, "pre_submit")
	if err != nil {
		t.Fatalf("CaptureDispatchCheckpoint: %v", err)
	}
	if cp.TriggerKind != "pre_submit" || cp.ActorKind != "worker" || cp.TreeSHA == "" {
		t.Fatalf("unexpected explicit checkpoint: %+v", cp)
	}
	stats := ad.SnapshotStats()
	if stats.Coverage != coordinator.LedgerCoverageFull || stats.BlobRecorded != 2 || stats.LiveRecorded != 1 || stats.BlobErrors != 0 || stats.LiveErrors != 0 {
		t.Fatalf("unexpected SnapshotStats: %+v", stats)
	}

	svc := &deskruntime.SnapshotService{DB: f.app.db, RepoLookup: f.app.repoForBranch}
	resp, err := svc.ListRunSnapshots(t.Context(), startRes.Run, deskruntime.ListRunSnapshotsFilter{})
	if err != nil {
		t.Fatalf("ListRunSnapshots: %v", err)
	}
	if len(resp.WriteBlobSnapshots) != 2 {
		t.Fatalf("expected 2 blob snapshots (edit + deletion), got %+v", resp.WriteBlobSnapshots)
	}
	if resp.WriteBlobSnapshots[0].FilePath != "pkg/a.go" || resp.WriteBlobSnapshots[0].NewBlobOid == "" {
		t.Fatalf("unexpected edit blob snapshot: %+v", resp.WriteBlobSnapshots[0])
	}
	if resp.WriteBlobSnapshots[1].FilePath != "pkg/b.go" || resp.WriteBlobSnapshots[1].PrevBlobOid == "" || resp.WriteBlobSnapshots[1].NewBlobOid != "" {
		t.Fatalf("unexpected deletion blob snapshot: %+v", resp.WriteBlobSnapshots[1])
	}
}
