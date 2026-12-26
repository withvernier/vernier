package hooks

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"vernier/internal/agentcli/deskclient"
	"vernier/internal/gitcheck"
	"vernier/internal/hook"
)

type spySnapshotBackend struct {
	inner        gitcheck.SnapshotBackend
	hashCalls    atomic.Int32
	liveCalls    atomic.Int32
	extraBlobs   map[string]string
	failHashPath string
}

func (b *spySnapshotBackend) base() gitcheck.SnapshotBackend {
	if b.inner != nil {
		return b.inner
	}
	return gitcheck.DefaultSnapshotBackend
}

func (b *spySnapshotBackend) HashFileBlob(ctx context.Context, root, relPath string) (string, error) {
	b.hashCalls.Add(1)
	if b.failHashPath != "" && relPath == b.failHashPath {
		return "", os.ErrPermission
	}
	return b.base().HashFileBlob(ctx, root, relPath)
}

func (b *spySnapshotBackend) CaptureLiveCheckpoint(ctx context.Context, root string, runID int64) (gitcheck.LiveCheckpoint, error) {
	b.liveCalls.Add(1)
	cp, err := b.base().CaptureLiveCheckpoint(ctx, root, runID)
	if err != nil {
		return cp, err
	}
	if len(b.extraBlobs) > 0 {
		if cp.FileBlobs == nil {
			cp.FileBlobs = map[string]string{}
		}
		for k, v := range b.extraBlobs {
			cp.FileBlobs[k] = v
		}
	}
	return cp, nil
}

func (b *spySnapshotBackend) DiffTrees(ctx context.Context, repoRoot, baseTree, headTree string, maxTotalBytes, maxFileBytes int) (gitcheck.DiffPatch, error) {
	return b.base().DiffTrees(ctx, repoRoot, baseTree, headTree, maxTotalBytes, maxFileBytes)
}

func (b *spySnapshotBackend) DiffTreeFileBlobs(ctx context.Context, repoRoot, baseTree, headTree string) (map[string]string, error) {
	return b.base().DiffTreeFileBlobs(ctx, repoRoot, baseTree, headTree)
}

func (b *spySnapshotBackend) CleanupLiveSnapshotRef(ctx context.Context, repoRoot string, runID int64) error {
	return b.base().CleanupLiveSnapshotRef(ctx, repoRoot, runID)
}

type mockSnapshotDesk struct {
	mu           sync.Mutex
	blobReqs     []WriteBlobSnapshotRequest
	liveReqs     []LiveSnapshotRequest
	lastAuth     string
	failBlobPath string
	failLiveCode int
	blobSeq      int64
	liveSeq      int64
}

func newMockSnapshotDeskServer(t *testing.T, state *mockSnapshotDesk) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		state.mu.Lock()
		defer state.mu.Unlock()
		state.lastAuth = r.Header.Get("Authorization")
		switch {
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/snapshots/blobs"):
			var req WriteBlobSnapshotRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if state.failBlobPath != "" && (state.failBlobPath == "*" || req.FilePath == state.failBlobPath) {
				w.Header().Set("Content-Type", "application/problem+json")
				w.WriteHeader(http.StatusInternalServerError)
				_ = json.NewEncoder(w).Encode(map[string]any{"detail": "simulated desk error"})
				return
			}
			state.blobSeq++
			state.blobReqs = append(state.blobReqs, req)
			_ = json.NewEncoder(w).Encode(WriteBlobSnapshotRecord{
				ID:          state.blobSeq,
				RunID:       42,
				TaskID:      "task-42",
				Part:        "R5",
				Repo:        "vernier",
				Seq:         state.blobSeq,
				ToolCallID:  req.ToolCallID,
				FilePath:    req.FilePath,
				PrevBlobOID: req.PrevBlobOID,
				NewBlobOID:  req.NewBlobOID,
				OriginKind:  req.OriginKind,
				CreatedAt:   time.Now().UTC(),
			})
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/snapshots"):
			if state.failLiveCode != 0 {
				w.Header().Set("Content-Type", "application/problem+json")
				w.WriteHeader(state.failLiveCode)
				_ = json.NewEncoder(w).Encode(map[string]any{"detail": "run closed"})
				return
			}
			var req LiveSnapshotRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			state.liveSeq++
			state.liveReqs = append(state.liveReqs, req)
			ref, _ := gitcheck.LiveSnapshotRef(42)
			_ = json.NewEncoder(w).Encode(LiveSnapshotRecord{
				ID:            state.liveSeq,
				RunID:         42,
				TaskID:        "task-42",
				Part:          "R5",
				Repo:          "vernier",
				Seq:           state.liveSeq,
				BaseSHA:       req.BaseSHA,
				ParentTreeSHA: req.ParentTreeSHA,
				TreeSHA:       req.TreeSHA,
				FileBlobs:     req.FileBlobs,
				TriggerKind:   req.TriggerKind,
				OriginKind:    req.OriginKind,
				ActorKind:     req.ActorKind,
				Ref:           ref,
				CreatedAt:     time.Now().UTC(),
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func initSnapshotTestRepo(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolved
	}
	runGit := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = dir
		cmd.Env = []string{
			"PATH=" + os.Getenv("PATH"),
			"HOME=" + dir,
			"GIT_CONFIG_GLOBAL=/dev/null",
			"GIT_CONFIG_NOSYSTEM=1",
			"GIT_AUTHOR_NAME=Tester",
			"GIT_AUTHOR_EMAIL=tester@example.org",
			"GIT_COMMITTER_NAME=Tester",
			"GIT_COMMITTER_EMAIL=tester@example.org",
		}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	runGit("init", "-b", "main")
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "app.go"), []byte("package main\n\nfunc v() int { return 1 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sub", "helper.go"), []byte("package sub\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", ".")
	runGit("commit", "-m", "initial")
	return dir, runGit("rev-parse", "HEAD")
}

func readGitIndexBytes(t *testing.T, repoDir string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repoDir, ".git", "index"))
	if err != nil {
		t.Fatalf("read .git/index: %v", err)
	}
	return data
}

func TestSnapshotClientPostToolWriteBlobsO1AndIndexUntouched(t *testing.T) {
	repoDir, headSHA := initSnapshotTestRepo(t)
	indexBefore := readGitIndexBytes(t, repoDir)

	if err := os.WriteFile(filepath.Join(repoDir, "app.go"), []byte("package main\n\nfunc v() int { return 2 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "sub", "helper.go"), []byte("package sub\n// edited\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	deskState := &mockSnapshotDesk{}
	srv := newMockSnapshotDeskServer(t, deskState)
	spy := &spySnapshotBackend{}
	client := NewSnapshotClient(deskclient.Client{Origin: srv.URL, Actor: "agent", HTTP: srv.Client()}, spy)

	tracker := hook.NewTrajectoryTracker(filepath.Join(t.TempDir(), "traj.json"))
	tracker.ObserveReadPaths([]string{"app.go"})

	binding := &RunBinding{RunID: 42, TaskID: "task-42", Part: "R5", Repo: "vernier", Root: repoDir, HeadSHA: headSHA}
	rep := client.RecordPostToolWriteBlobs(
		t.Context(),
		binding,
		filepath.Join(repoDir, "sub"),
		hook.HookEvent{
			Event:         hook.EventPostTool,
			ToolName:      "edit_file",
			ToolSucceeded: true,
			FilePaths:     []string{filepath.Join(repoDir, "app.go"), "./helper.go", "helper.go"},
		},
		tracker,
		PostToolSnapshotOptions{
			ToolCallID: "call-101",
			BlindPaths: map[string]bool{"sub/helper.go": true},
		},
	)

	if rep.Coverage != SnapshotCoverageFull || len(rep.Errors) != 0 || len(rep.Recorded) != 2 {
		t.Fatalf("unexpected PostTool report: %+v", rep)
	}
	if spy.hashCalls.Load() != 2 {
		t.Fatalf("HashFileBlob calls = %d, want 2 (O(1) per written file)", spy.hashCalls.Load())
	}
	if spy.liveCalls.Load() != 0 {
		t.Fatalf("CaptureLiveCheckpoint calls = %d, want 0 on PostToolUse hot path", spy.liveCalls.Load())
	}
	if string(readGitIndexBytes(t, repoDir)) != string(indexBefore) {
		t.Fatal(".git/index must not be mutated by Level-1 O(1) blob snapshot")
	}

	deskState.mu.Lock()
	defer deskState.mu.Unlock()
	if len(deskState.blobReqs) != 2 {
		t.Fatalf("sent blob requests = %d, want 2", len(deskState.blobReqs))
	}
	if deskState.blobReqs[0].FilePath != "app.go" || deskState.blobReqs[0].OriginKind != SnapshotOriginAgentObserved ||
		deskState.blobReqs[0].ToolCallID != "call-101" || len(deskState.blobReqs[0].NewBlobOID) != 40 {
		t.Fatalf("unexpected blobReq[0]: %+v", deskState.blobReqs[0])
	}
	if deskState.blobReqs[1].FilePath != "sub/helper.go" || deskState.blobReqs[1].OriginKind != SnapshotOriginBlindEdit ||
		len(deskState.blobReqs[1].NewBlobOID) != 40 {
		t.Fatalf("unexpected blobReq[1]: %+v", deskState.blobReqs[1])
	}
}

func TestSnapshotClientPostToolDeleteShellAndReadOnlySkips(t *testing.T) {
	repoDir, headSHA := initSnapshotTestRepo(t)
	if err := os.Remove(filepath.Join(repoDir, "app.go")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "gen.txt"), []byte("generated\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	deskState := &mockSnapshotDesk{}
	srv := newMockSnapshotDeskServer(t, deskState)
	spy := &spySnapshotBackend{}
	client := NewSnapshotClient(deskclient.Client{Origin: srv.URL, Actor: "agent", HTTP: srv.Client()}, spy)
	binding := &RunBinding{RunID: 42, Part: "R5", Root: repoDir, HeadSHA: headSHA}

	// 1. Read-only tool and failed tool perform zero hashing and zero requests.
	roRep := client.RecordPostToolWriteBlobs(t.Context(), binding, repoDir, hook.HookEvent{
		Event: hook.EventPostTool, ToolName: "read_file", ToolSucceeded: true, FilePaths: []string{"gen.txt"},
	}, nil, PostToolSnapshotOptions{})
	failRep := client.RecordPostToolWriteBlobs(t.Context(), binding, repoDir, hook.HookEvent{
		Event: hook.EventPostTool, ToolName: "edit_file", ToolSucceeded: false, FilePaths: []string{"gen.txt"},
	}, nil, PostToolSnapshotOptions{})
	if len(roRep.Recorded) != 0 || len(failRep.Recorded) != 0 || spy.hashCalls.Load() != 0 {
		t.Fatalf("read-only/failed events must not hash or post: ro=%+v fail=%+v calls=%d", roRep, failRep, spy.hashCalls.Load())
	}

	// 2. Shell command writing gen.txt and deleting app.go resolves HEAD prev_blob_oid for deletion.
	shRep := client.RecordPostToolWriteBlobs(t.Context(), binding, repoDir, hook.HookEvent{
		Event:         hook.EventPostTool,
		ToolName:      "run_command",
		ToolSucceeded: true,
		Command:       "echo generated > gen.txt && rm app.go && go test ./...",
	}, nil, PostToolSnapshotOptions{})
	if shRep.Coverage != SnapshotCoverageNotObserved || shRep.CheckpointTrigger != SnapshotTriggerTestRun || len(shRep.Recorded) != 2 {
		t.Fatalf("unexpected shell PostTool report: %+v", shRep)
	}

	deskState.mu.Lock()
	defer deskState.mu.Unlock()
	if len(deskState.blobReqs) != 2 {
		t.Fatalf("shell blobReqs = %d, want 2", len(deskState.blobReqs))
	}
	byPath := map[string]WriteBlobSnapshotRequest{}
	for _, r := range deskState.blobReqs {
		byPath[r.FilePath] = r
	}
	if byPath["gen.txt"].Deleted || len(byPath["gen.txt"].NewBlobOID) != 40 {
		t.Fatalf("unexpected gen.txt req: %+v", byPath["gen.txt"])
	}
	if !byPath["app.go"].Deleted || byPath["app.go"].NewBlobOID != "" || len(byPath["app.go"].PrevBlobOID) != 40 {
		t.Fatalf("expected deleted app.go with HEAD prev_blob_oid, got: %+v", byPath["app.go"])
	}
}

func TestSnapshotClientPostToolBlocksSecretsSensitiveAndOutsidePaths(t *testing.T) {
	repoDir, headSHA := initSnapshotTestRepo(t)
	if err := os.WriteFile(filepath.Join(repoDir, ".env"), []byte("SECRET=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "ok.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(repoDir, "ok.go"), filepath.Join(repoDir, "link.go")); err != nil {
		t.Fatal(err)
	}

	deskState := &mockSnapshotDesk{}
	srv := newMockSnapshotDeskServer(t, deskState)
	client := NewSnapshotClient(deskclient.Client{Origin: srv.URL, Actor: "agent", HTTP: srv.Client()}, nil)
	binding := &RunBinding{RunID: 42, Part: "R5", Root: repoDir, HeadSHA: headSHA}
	fakeSecret := "ghp_" + "9xK2mPqR7vN4wL8sT3bF6hJ1cD5zA0yE2uW4"

	rep := client.RecordPostToolWriteBlobs(t.Context(), binding, repoDir, hook.HookEvent{
		Event:         hook.EventPostTool,
		ToolName:      "edit_file",
		ToolSucceeded: true,
		FilePaths:     []string{".env", ".git/config", "../outside.go", "link.go", "ok.go"},
	}, nil, PostToolSnapshotOptions{ToolCallID: fakeSecret})

	if len(rep.Recorded) != 1 || rep.Recorded[0].FilePath != "ok.go" {
		t.Fatalf("expected only ok.go recorded, got: %+v", rep)
	}
	if len(rep.Skipped) != 4 {
		t.Fatalf("expected 4 skipped unsafe paths (.env, .git/config, ../outside.go, link.go), got: %v", rep.Skipped)
	}
	deskState.mu.Lock()
	defer deskState.mu.Unlock()
	if len(deskState.blobReqs) != 1 || deskState.blobReqs[0].ToolCallID != "" {
		t.Fatalf("secret tool_call_id must be stripped and unsafe paths skipped, got: %+v", deskState.blobReqs)
	}
}

func TestSnapshotClientPostToolBestEffortCoverageDegradation(t *testing.T) {
	repoDir, headSHA := initSnapshotTestRepo(t)
	if err := os.WriteFile(filepath.Join(repoDir, "a.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "b.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	deskState := &mockSnapshotDesk{failBlobPath: "b.go"}
	srv := newMockSnapshotDeskServer(t, deskState)
	client := NewSnapshotClient(deskclient.Client{Origin: srv.URL, Actor: "agent", HTTP: srv.Client()}, nil)
	tracker := hook.NewTrajectoryTracker(filepath.Join(t.TempDir(), "traj.json"))
	tracker.ObserveReadPaths([]string{"a.go", "b.go"})
	binding := &RunBinding{RunID: 42, Part: "R5", Root: repoDir, HeadSHA: headSHA}

	// Partial failure -> honest Coverage="partial", a.go still recorded.
	partial := client.RecordPostToolWriteBlobs(t.Context(), binding, repoDir, hook.HookEvent{
		Event: hook.EventPostTool, ToolName: "edit_file", ToolSucceeded: true, FilePaths: []string{"a.go", "b.go"},
	}, tracker, PostToolSnapshotOptions{})
	if partial.Coverage != SnapshotCoveragePartial || len(partial.Recorded) != 1 || len(partial.Errors) != 1 {
		t.Fatalf("expected partial coverage on 1/2 failure, got: %+v", partial)
	}

	// Total failure -> honest Coverage="not_observed", non-blocking.
	deskState.mu.Lock()
	deskState.failBlobPath = "*"
	deskState.mu.Unlock()
	failed := client.RecordPostToolWriteBlobs(t.Context(), binding, repoDir, hook.HookEvent{
		Event: hook.EventPostTool, ToolName: "edit_file", ToolSucceeded: true, FilePaths: []string{"a.go"},
	}, tracker, PostToolSnapshotOptions{})
	if failed.Coverage != SnapshotCoverageNotObserved || len(failed.Recorded) != 0 || len(failed.Errors) != 1 {
		t.Fatalf("expected not_observed coverage on total failure, got: %+v", failed)
	}
}

func TestSnapshotClientStopGateCheckpointLocalAndRemoteC1(t *testing.T) {
	repoDir, headSHA := initSnapshotTestRepo(t)
	indexBefore := readGitIndexBytes(t, repoDir)
	if err := os.WriteFile(filepath.Join(repoDir, "app.go"), []byte("package main\n\nfunc v() int { return 10 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	deskState := &mockSnapshotDesk{}
	srv := newMockSnapshotDeskServer(t, deskState)
	spy := &spySnapshotBackend{
		extraBlobs: map[string]string{
			".env":           strings.Repeat("a", 40),
			"operator.token": strings.Repeat("b", 40),
		},
	}
	remoteClient := deskclient.Client{
		Origin: srv.URL,
		Remote: true,
		Bearer: "c1-agent-token",
		Actor:  "agent",
		HTTP:   srv.Client(),
	}
	client := NewSnapshotClient(remoteClient, spy)
	tracker := hook.NewTrajectoryTracker(filepath.Join(t.TempDir(), "traj.json"))
	tracker.ObserveReadPaths([]string{"app.go"})
	binding := &RunBinding{RunID: 42, TaskID: "task-42", Part: "R5", Repo: "vernier", Root: repoDir, HeadSHA: headSHA}

	rep1 := client.CaptureStopGateCheckpoint(t.Context(), binding, repoDir, hook.StopGateReport{Passed: true}, tracker)
	if !rep1.Captured || rep1.Err != nil || rep1.Snapshot == nil || rep1.TriggerKind != SnapshotTriggerEvalCheck || rep1.Coverage != SnapshotCoverageFull {
		t.Fatalf("unexpected stop-gate checkpoint #1: %+v", rep1)
	}
	wantRef, _ := gitcheck.LiveSnapshotRef(42)
	if rep1.LocalRef != wantRef || len(rep1.LocalRefOID) != 40 || len(rep1.Snapshot.TreeSHA) != 40 {
		t.Fatalf("unexpected local ref / tree_sha: %+v", rep1)
	}
	if string(readGitIndexBytes(t, repoDir)) != string(indexBefore) {
		t.Fatal(".git/index must remain untouched after Level-2 checkpoint")
	}

	// Second checkpoint chains parent_tree_sha to checkpoint #1 tree_sha.
	if err := os.WriteFile(filepath.Join(repoDir, "app.go"), []byte("package main\n\nfunc v() int { return 20 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rep2 := client.CaptureStopGateCheckpoint(t.Context(), binding, repoDir, hook.StopGateReport{Passed: true}, tracker)
	if !rep2.Captured || rep2.Err != nil || rep2.Snapshot == nil {
		t.Fatalf("unexpected stop-gate checkpoint #2: %+v", rep2)
	}
	if rep2.Snapshot.ParentTreeSHA != rep1.Snapshot.TreeSHA || rep2.Snapshot.TreeSHA == rep1.Snapshot.TreeSHA {
		t.Fatalf("expected chained parent_tree_sha=%s, got parent=%s tree=%s", rep1.Snapshot.TreeSHA, rep2.Snapshot.ParentTreeSHA, rep2.Snapshot.TreeSHA)
	}

	deskState.mu.Lock()
	defer deskState.mu.Unlock()
	if deskState.lastAuth != "Bearer c1-agent-token" {
		t.Fatalf("expected remote Bearer auth header, got %q", deskState.lastAuth)
	}
	if len(deskState.liveReqs) != 2 {
		t.Fatalf("liveReqs = %d, want 2", len(deskState.liveReqs))
	}
	if _, leaked := deskState.liveReqs[0].FileBlobs[".env"]; leaked {
		t.Fatalf(".env must be filtered from file_blobs: %+v", deskState.liveReqs[0].FileBlobs)
	}
	if _, leaked := deskState.liveReqs[0].FileBlobs["operator.token"]; leaked {
		t.Fatalf("operator.token must be filtered from file_blobs: %+v", deskState.liveReqs[0].FileBlobs)
	}
	if deskState.liveReqs[0].FileBlobs["app.go"] == "" || deskState.liveReqs[0].ActorKind != SnapshotActorAgent {
		t.Fatalf("unexpected liveReqs[0]: %+v", deskState.liveReqs[0])
	}
}

func TestSnapshotClientGuardsAndDeskFailure(t *testing.T) {
	repoDir, headSHA := initSnapshotTestRepo(t)
	deskState := &mockSnapshotDesk{failLiveCode: http.StatusConflict}
	srv := newMockSnapshotDeskServer(t, deskState)
	client := NewSnapshotClient(deskclient.Client{Origin: srv.URL, Actor: "agent", HTTP: srv.Client()}, nil)
	binding := &RunBinding{RunID: 42, Part: "R5", Root: repoDir, HeadSHA: headSHA}

	// Operator-only trigger is rejected client-side before HTTP.
	for _, forbiddenTrigger := range []string{"operator_request", "hold_enter", "hold_release", ""} {
		rep := client.CaptureLiveCheckpoint(t.Context(), binding, repoDir, forbiddenTrigger, nil)
		if rep.Captured || rep.Err == nil || rep.Coverage != SnapshotCoverageNotObserved {
			t.Fatalf("trigger %q must be rejected: %+v", forbiddenTrigger, rep)
		}
	}

	// Operator-only origin / actor rejected by low-level methods.
	if _, err := client.RecordWriteBlob(t.Context(), 42, WriteBlobSnapshotRequest{
		FilePath: "app.go", NewBlobOID: strings.Repeat("a", 40), OriginKind: "human_direct",
	}); err == nil {
		t.Fatal("expected error for agent human_direct origin_kind")
	}
	if _, err := client.CaptureLiveSnapshot(t.Context(), 42, LiveSnapshotRequest{
		TriggerKind: SnapshotTriggerEvalCheck, TreeSHA: strings.Repeat("a", 40), ActorKind: "operator",
	}); err == nil {
		t.Fatal("expected error for agent actor_kind=operator")
	}

	// Desk 409 Conflict returns Captured=false with honest not_observed coverage and keeps LocalRef.
	closedRep := ReportStopGateSnapshot(t.Context(), client.Desk, binding, repoDir, hook.StopGateReport{Passed: true}, nil)
	if closedRep.Captured || closedRep.Err == nil || closedRep.Coverage != SnapshotCoverageNotObserved || closedRep.LocalRef == "" {
		t.Fatalf("expected non-fatal 409 conflict report with LocalRef, got: %+v", closedRep)
	}

	// Convenience facade with unavailable Desk is fail-open with not_observed coverage.
	noDesk := RecordPostToolWriteSnapshot(t.Context(), deskclient.Client{}, binding, repoDir, hook.HookEvent{
		Event: hook.EventPostTool, ToolName: "edit_file", ToolSucceeded: true, FilePaths: []string{"app.go"},
	}, nil)
	if noDesk.Coverage != SnapshotCoverageNotObserved || len(noDesk.Recorded) != 0 {
		t.Fatalf("expected fail-open report when Desk unavailable, got: %+v", noDesk)
	}
}

func TestClassifyHookCheckpointTrigger(t *testing.T) {
	cases := []struct {
		cmd  string
		want string
	}{
		{"vrn agent submit VRN-1213 -part R5", SnapshotTriggerPreSubmit},
		{"EV=$(vrn agent evaluate -ref HEAD) && vrn agent submit VRN-1213 -part R5", SnapshotTriggerPreSubmit},
		{"vrn agent evaluate -ref HEAD -scenario test", SnapshotTriggerEvalCheck},
		{"go run ./cmd/vrn agent arch check -reflexion -strict", SnapshotTriggerEvalCheck},
		{"vrn agent test-guard -worktree", SnapshotTriggerEvalCheck},
		{"vrn agent spec validate", SnapshotTriggerEvalCheck},
		{"go test -race ./internal/agentcli/hooks", SnapshotTriggerTestRun},
		{"bun test web/src", SnapshotTriggerTestRun},
		{"vrn agent submit --help", ""},
		{"git status", ""},
		{"", ""},
	}
	for _, tc := range cases {
		if got := ClassifyHookCheckpointTrigger(tc.cmd); got != tc.want {
			t.Fatalf("ClassifyHookCheckpointTrigger(%q) = %q, want %q", tc.cmd, got, tc.want)
		}
	}
}

func TestHookCmdSnapshotsPostToolStopAndHold(t *testing.T) {
	repoDir, headSHA := initSnapshotTestRepo(t)
	t.Setenv("VRN_AGENT_STATE_DIR", t.TempDir())
	t.Setenv("VRN_DISPATCH_ID", "")
	if err := os.MkdirAll(filepath.Join(repoDir, ".vrn"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, ".vrn", "checks.json"), []byte(`{"checks":[{"id":"unit","argv":["sh","-c","exit 0"],"required":true}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	spy, deskState := &spySnapshotBackend{}, &mockSnapshotDesk{}
	hookSnapshotBackend = spy
	t.Cleanup(func() { hookSnapshotBackend = nil })
	var holdActive atomic.Bool
	snapSrv := newMockSnapshotDeskServer(t, deskState)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/hook/binding":
			_ = json.NewEncoder(w).Encode(map[string]any{"rev": 9, "project": "vernier", "repo_root": repoDir, "binding": map[string]any{
				"run_id": 42, "task_id": "task-42", "task_key": "VRN-42", "part": "R1", "plan": 1, "verdict": "approve",
				"hold_active": holdActive.Load(), "allowed_paths": []string{"app.go", "sub/helper.go"}, "worktree_path": repoDir, "branch": "main", "base_sha": headSHA,
			}})
		case r.Method == http.MethodPost && r.URL.Path == "/api/check-outcome":
			var req struct{ Checks []any `json:"checks"` }
			_ = json.NewDecoder(r.Body).Decode(&req)
			_ = json.NewEncoder(w).Encode(map[string]any{"recorded": len(req.Checks), "passed": true, "rev": 10, "run": 42, "part": "R1"})
		case strings.HasPrefix(r.URL.Path, "/api/runs/42/snapshots"):
			snapSrv.Config.Handler.ServeHTTP(w, r)
		default:
			w.WriteHeader(http.StatusAccepted)
		}
	}))
	t.Cleanup(srv.Close)
	c := deskclient.Client{Origin: srv.URL, Actor: "agent", HTTP: srv.Client()}
	run := func(ev, body string) {
		t.Helper()
		var out bytes.Buffer
		if err := Cmd(t.Context(), c, []string{"-harness", "agy", "-event", ev, "-dir", repoDir}, strings.NewReader(body), &out); err != nil {
			t.Fatalf("%s failed: %v (out=%q)", ev, err, out.String())
		}
	}
	run("post_tool", `{"conversationId":"c1","toolCall":{"name":"read_file","args":{"Path":"app.go"}}}`)
	run("post_tool", `{"conversationId":"c1","toolCall":{"name":"edit_file","args":{"Path":"sub/helper.go"}}}`)
	if spy.hashCalls.Load() != 1 || spy.liveCalls.Load() != 0 {
		t.Fatalf("post_tool edit must be O(1): hash=%d live=%d", spy.hashCalls.Load(), spy.liveCalls.Load())
	}
	run("post_tool", `{"conversationId":"c1","toolCall":{"name":"run_command","args":{"CommandLine":"go test ./..."}}}`)
	deskState.mu.Lock()
	deskState.failLiveCode = http.StatusInternalServerError
	deskState.mu.Unlock()
	run("stop", `{"conversationId":"c1"}`)
	holdActive.Store(true)
	run("post_tool", `{"conversationId":"c1","toolCall":{"name":"edit_file","args":{"Path":"app.go"}}}`)
	run("stop", `{"conversationId":"c1"}`)
	deskState.mu.Lock()
	defer deskState.mu.Unlock()
	if spy.hashCalls.Load() != 1 || spy.liveCalls.Load() != 2 || len(deskState.blobReqs) != 1 || deskState.blobReqs[0].OriginKind != SnapshotOriginBlindEdit || len(deskState.liveReqs) != 1 || deskState.liveReqs[0].TriggerKind != SnapshotTriggerTestRun {
		t.Fatalf("unexpected snapshot calls/reqs: hash=%d live=%d blobs=%+v lives=%+v", spy.hashCalls.Load(), spy.liveCalls.Load(), deskState.blobReqs, deskState.liveReqs)
	}
}
