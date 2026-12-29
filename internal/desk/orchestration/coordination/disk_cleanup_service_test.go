package coordination_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"vernier/internal/desk/coord"
	"vernier/internal/desk/orchestration/coordination"
	"vernier/internal/runtimeconfig"
)

func writeDiskCleanupTestFile(t *testing.T, path string, size int, modTime time.Time) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(path, bytes.Repeat([]byte("x"), size), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	if !modTime.IsZero() {
		_ = os.Chtimes(path, modTime, modTime)
		_ = os.Chtimes(filepath.Dir(path), modTime, modTime)
	}
}

func writeDiskCleanupPolicyYAML(t *testing.T, repoPath string, paths ...string) {
	t.Helper()
	var b strings.Builder
	b.WriteString("version: 1\ndisk_cleanup:\n  enabled: true\n  auto_detect: false\n")
	if len(paths) > 0 {
		b.WriteString("  paths:\n")
		for _, p := range paths {
			b.WriteString("    - " + p + "\n")
		}
	}
	policyPath := filepath.Join(repoPath, ".vernier", "policy.yaml")
	if err := os.MkdirAll(filepath.Dir(policyPath), 0o755); err != nil {
		t.Fatalf("mkdir .vernier: %v", err)
	}
	if err := os.WriteFile(policyPath, []byte(b.String()), 0o644); err != nil {
		t.Fatalf("write policy.yaml: %v", err)
	}
}

func doCleanupRequest(
	t *testing.T, f *coordTestFixture, path string, body any, authHeader, actorHeader string,
) *httptest.ResponseRecorder {
	t.Helper()
	var rdr *bytes.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rdr = bytes.NewReader(raw)
	} else {
		rdr = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(http.MethodPost, "http://"+f.host+path, rdr)
	req.Host = f.host
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("Origin", "http://"+f.host)
	if authHeader != "" {
		req.Header.Set("Authorization", authHeader)
	}
	if actorHeader != "" {
		req.Header.Set("X-VRN-Actor", actorHeader)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	return rec
}

func decodeCleanupResponse(t *testing.T, rec *httptest.ResponseRecorder) coordination.CoordinatorCleanupResponse {
	t.Helper()
	var out coordination.CoordinatorCleanupResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode cleanup response (%d %s): %v", rec.Code, rec.Body.String(), err)
	}
	return out
}

func TestDiskCleanupEndpointACLAndManualModes(t *testing.T) {
	tempRoot := t.TempDir()
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	const freeBytes int64 = 9000 * 1024 * 1024

	f, sup, _ := newSupervisorFixture(t,
		coordination.WithSupervisorWorktreePoolSize(2),
		coordination.WithSupervisorBreaker(10, 2*time.Minute),
		coordination.WithSupervisorDiskCleanup(coordination.SupervisorDiskCleanupOptions{
			Config: &runtimeconfig.DiskCleanup{
				Enabled:     true,
				ThresholdMB: 5120,
				Cooldown:    30 * time.Minute,
			},
			CheckInterval: time.Hour,
			DiskFreeBytes: func(string) (int64, bool) { return freeBytes, true },
			Now:           func() time.Time { return now },
			TempRoot:      tempRoot,
		}),
	)
	allowTestBinaries(f, "/bin/sh")
	saveShellProfile(t, f, "quick-fail", "Quick Fail", "mkdir -p pkg && echo '// fail' > pkg/a.go && exit 1")

	repoPath := f.app.repos[f.app.project].Path
	writeDiskCleanupPolicyYAML(t, repoPath, "tmp-cache")
	policyFile := filepath.Join(repoPath, "tmp-cache", "artifact.bin")
	writeDiskCleanupTestFile(t, policyFile, 4096, now)

	staleTempDir := filepath.Join(tempRoot, "vrn-worker-gotmp-stale1")
	writeDiskCleanupTestFile(t, filepath.Join(staleTempDir, "blob.dat"), 8192, now.Add(-2*time.Hour))

	// Seed one idle pooled worktree slot, then create an unregistered orphan worktree.
	d1 := waitForDispatchTerminal(t, f, refreshAndApproveSingle(t, f, "P1 · idle slot seed", []string{"pkg/a.go"}, "quick-fail").ID, 15*time.Second)
	if !sup.RecycleDispatchWorktree(t.Context(), f.app.project, d1.WorktreePath, d1.Branch) {
		t.Fatalf("expected worktree %q retained in idle pool", d1.WorktreePath)
	}
	if got := sup.WorktreePool().Len(repoPath); got != 1 {
		t.Fatalf("expected pool len=1 before cleanup, got %d", got)
	}
	orphanDir := filepath.Join(repoPath, ".worktrees", "coord-orphan-acl")
	writeDiskCleanupTestFile(t, filepath.Join(orphanDir, "junk.txt"), 4096, now.Add(-2*time.Hour))

	// Control case: agent Bearer token, agent actor header, and connector token receive 403 Forbidden.
	agentTok := f.app.base().Credentials().AgentToken()
	if rec := doCleanupRequest(t, f, "/api/coordinator/cleanup", map[string]any{"dry_run": true}, "Bearer "+agentTok, ""); rec.Code != http.StatusForbidden {
		t.Fatalf("agent bearer POST /api/coordinator/cleanup = %d, want 403 body=%s", rec.Code, rec.Body.String())
	}
	if rec := doCleanupRequest(t, f, "/api/coordinator/cleanup", nil, "", "agent"); rec.Code != http.StatusForbidden {
		t.Fatalf("agent header POST /api/coordinator/cleanup = %d, want 403 body=%s", rec.Code, rec.Body.String())
	}
	if rec := doCleanupRequest(t, f, "/api/coordinator/cleanup", nil, "Bearer "+f.app.ConnectorToken(), ""); rec.Code != http.StatusForbidden {
		t.Fatalf("connector bearer POST /api/coordinator/cleanup = %d, want 403 body=%s", rec.Code, rec.Body.String())
	}

	// Operator dry_run via JSON body previews targets without deleting anything.
	dryBodyRec := f.doOperator(t, http.MethodPost, "/api/coordinator/cleanup", coordination.CoordinatorCleanupRequest{DryRun: true})
	if dryBodyRec.Code != http.StatusOK {
		t.Fatalf("operator dry_run body = %d %s", dryBodyRec.Code, dryBodyRec.Body.String())
	}
	dryBody := decodeCleanupResponse(t, dryBodyRec)
	if !dryBody.DryRun || !dryBody.Triggered || dryBody.Trigger != "manual" {
		t.Fatalf("unexpected dry_run response metadata: %+v", dryBody)
	}
	if dryBody.IdleSlotsDrained != 1 || len(dryBody.OrphanWorktrees) != 1 || dryBody.FreedBytes <= 0 {
		t.Fatalf("expected dry_run preview of idle slot, orphan worktree, and bytes, got %+v", dryBody)
	}
	if _, err := os.Stat(policyFile); err != nil {
		t.Fatalf("dry_run must not delete policy file: %v", err)
	}
	if _, err := os.Stat(staleTempDir); err != nil {
		t.Fatalf("dry_run must not delete stale temp dir: %v", err)
	}
	if _, err := os.Stat(orphanDir); err != nil {
		t.Fatalf("dry_run must not delete orphan worktree: %v", err)
	}
	if got := sup.WorktreePool().Len(repoPath); got != 1 {
		t.Fatalf("dry_run must not drain idle pool slots, got len=%d", got)
	}

	// Operator dry_run via query parameter with empty body also succeeds.
	dryQueryRec := f.doOperator(t, http.MethodPost, "/api/coordinator/cleanup?dry_run=true", nil)
	if dryQueryRec.Code != http.StatusOK {
		t.Fatalf("operator dry_run query = %d %s", dryQueryRec.Code, dryQueryRec.Body.String())
	}
	dryQuery := decodeCleanupResponse(t, dryQueryRec)
	if !dryQuery.DryRun || dryQuery.IdleSlotsDrained != 1 {
		t.Fatalf("expected query dry_run=true preview, got %+v", dryQuery)
	}

	// Operator real cleanup with empty body deletes targets and drains pool.
	realRec := f.doOperator(t, http.MethodPost, "/api/coordinator/cleanup", nil)
	if realRec.Code != http.StatusOK {
		t.Fatalf("operator real cleanup = %d %s", realRec.Code, realRec.Body.String())
	}
	realRes := decodeCleanupResponse(t, realRec)
	if realRes.DryRun || !realRes.Triggered || realRes.IdleSlotsDrained != 1 || len(realRes.OrphanWorktrees) != 1 || realRes.FreedBytes <= 0 {
		t.Fatalf("unexpected real cleanup response: %+v", realRes)
	}
	if got := sup.WorktreePool().Len(repoPath); got != 0 {
		t.Fatalf("expected pool drained to 0, got %d", got)
	}
	for _, removedPath := range []string{policyFile, staleTempDir, orphanDir} {
		if _, err := os.Stat(removedPath); !os.IsNotExist(err) {
			t.Fatalf("expected %q removed after cleanup, err=%v", removedPath, err)
		}
	}
}

func TestDiskCleanupAutoTriggerSkipsAboveThresholdAndWhenDisabled(t *testing.T) {
	tempRoot := t.TempDir()
	now := time.Date(2026, 12, 29, 11, 0, 0, 0, time.UTC)
	var freeBytes atomic.Int64
	freeBytes.Store(8192 * 1024 * 1024) // 8192 MB >= 5120 MB threshold

	f, sup, _ := newSupervisorFixture(t,
		coordination.WithSupervisorDiskCleanup(coordination.SupervisorDiskCleanupOptions{
			Config: &runtimeconfig.DiskCleanup{
				Enabled:     true,
				ThresholdMB: 5120,
				Cooldown:    30 * time.Minute,
			},
			CheckInterval: 15 * time.Millisecond,
			DiskFreeBytes: func(string) (int64, bool) { return freeBytes.Load(), true },
			Now:           func() time.Time { return now },
			TempRoot:      tempRoot,
		}),
	)

	repoPath := f.app.repos[f.app.project].Path
	writeDiskCleanupPolicyYAML(t, repoPath, "tmp-skip")
	policyFile := filepath.Join(repoPath, "tmp-skip", "keep.bin")
	writeDiskCleanupTestFile(t, policyFile, 4096, now)
	orphanDir := filepath.Join(repoPath, ".worktrees", "coord-orphan-keep")
	writeDiskCleanupTestFile(t, filepath.Join(orphanDir, "keep.txt"), 4096, now.Add(-2*time.Hour))
	staleTempDir := filepath.Join(tempRoot, "vrn-worker-gotmp-keep")
	writeDiskCleanupTestFile(t, filepath.Join(staleTempDir, "keep.dat"), 4096, now.Add(-2*time.Hour))

	// Wait across multiple background monitor ticks while free space is above threshold.
	time.Sleep(80 * time.Millisecond)

	res, err := sup.MaybeAutoCleanup(t.Context())
	if err != nil {
		t.Fatalf("MaybeAutoCleanup: %v", err)
	}
	if res.Triggered || !res.Skipped || res.SkipReason != "above_threshold" {
		t.Fatalf("expected skipped above_threshold, got %+v", res)
	}
	for _, kept := range []string{policyFile, orphanDir, staleTempDir} {
		if _, statErr := os.Stat(kept); statErr != nil {
			t.Fatalf("above-threshold auto-cleanup must not touch %q: %v", kept, statErr)
		}
	}

	// Disabled config skips auto-trigger even below threshold, while manual cleanup still works.
	tempRoot2 := t.TempDir()
	f2, sup2, _ := newSupervisorFixture(t,
		coordination.WithSupervisorDiskCleanup(coordination.SupervisorDiskCleanupOptions{
			Config: &runtimeconfig.DiskCleanup{
				Enabled:     false,
				ThresholdMB: 5120,
				Cooldown:    30 * time.Minute,
			},
			CheckInterval: time.Hour,
			DiskFreeBytes: func(string) (int64, bool) { return 512 * 1024 * 1024, true },
			Now:           func() time.Time { return now },
			TempRoot:      tempRoot2,
		}),
	)
	repoPath2 := f2.app.repos[f2.app.project].Path
	writeDiskCleanupPolicyYAML(t, repoPath2, "manual-ok")
	manualFile := filepath.Join(repoPath2, "manual-ok", "target.bin")
	writeDiskCleanupTestFile(t, manualFile, 2048, now)

	autoDisabled, err := sup2.MaybeAutoCleanup(t.Context())
	if err != nil {
		t.Fatalf("MaybeAutoCleanup disabled: %v", err)
	}
	if autoDisabled.Triggered || !autoDisabled.Skipped || autoDisabled.SkipReason != "disabled" {
		t.Fatalf("expected skipped disabled, got %+v", autoDisabled)
	}
	if _, err := os.Stat(manualFile); err != nil {
		t.Fatalf("disabled auto-cleanup must not remove %q: %v", manualFile, err)
	}
	manualRec := f2.doOperator(t, http.MethodPost, "/api/coordinator/cleanup", nil)
	if manualRec.Code != http.StatusOK {
		t.Fatalf("manual cleanup while auto disabled = %d %s", manualRec.Code, manualRec.Body.String())
	}
	if _, err := os.Stat(manualFile); !os.IsNotExist(err) {
		t.Fatalf("expected manual cleanup to remove %q, err=%v", manualFile, err)
	}
}

func waitForAutoDiskCleanupTargetsRemoved(t *testing.T, sup *DeskCoordinatorSupervisor, repoPath string, paths ...string) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(25 * time.Millisecond) {
		allGone := sup.WorktreePool().Len(repoPath) == 0
		for _, p := range paths {
			if _, err := os.Stat(p); !os.IsNotExist(err) {
				allGone = false
				break
			}
		}
		if allGone {
			return
		}
	}
	t.Fatalf("background auto-cleanup did not complete within deadline (poolLen=%d)", sup.WorktreePool().Len(repoPath))
}

func TestDiskCleanupAutoTriggerBackgroundCooldownAndActiveRunProtection(t *testing.T) {
	tempRoot := t.TempDir()
	var clockMu sync.Mutex
	curTime := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	nowFn := func() time.Time { clockMu.Lock(); defer clockMu.Unlock(); return curTime }
	advanceClock := func(d time.Duration) { clockMu.Lock(); curTime = curTime.Add(d); clockMu.Unlock() }

	// Start above threshold so background ticker stays quiet while we set up active run & fixtures.
	var freeBytes atomic.Int64
	freeBytes.Store(8192 * 1024 * 1024)

	f, sup, _ := newSupervisorFixture(t,
		coordination.WithSupervisorWorktreePoolSize(2),
		coordination.WithSupervisorBreaker(10, 2*time.Minute),
		coordination.WithSupervisorDiskCleanup(coordination.SupervisorDiskCleanupOptions{
			Config:        &runtimeconfig.DiskCleanup{Enabled: true, ThresholdMB: 5120, Cooldown: 30 * time.Minute},
			CheckInterval: 20 * time.Millisecond,
			DiskFreeBytes: func(string) (int64, bool) { return freeBytes.Load(), true },
			Now:           nowFn,
			TempRoot:      tempRoot,
		}),
	)
	allowTestBinaries(f, "/bin/sh")
	saveShellProfiles(t, f, "quick-fail", map[string]string{
		"quick-fail": "mkdir -p pkg && printf '// fail' > pkg/a.go && exit 1",
		"active-wip": "mkdir -p pkg && printf 'active-work' > pkg/wip.txt && sleep 30",
	})

	repoPath := f.app.repos[f.app.project].Path
	writeDiskCleanupPolicyYAML(t, repoPath, "tmp-auto")
	policyFile := filepath.Join(repoPath, "tmp-auto", "old.bin")
	writeDiskCleanupTestFile(t, policyFile, 4096, curTime)

	// Start an active dispatch whose worktree MUST be protected from cleanup.
	dActive := waitForDispatchRunningWithWorktree(t, f, refreshAndApprovePending(t, f, "P1 · active worker", []string{"pkg/b.go"}, "active-wip").ID, 15*time.Second)
	defer func() { _ = f.doOperator(t, http.MethodPost, "/api/coordinator/stop-all", nil) }()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(25 * time.Millisecond) {
		if _, err := os.Stat(filepath.Join(dActive.WorktreePath, "pkg", "wip.txt")); err == nil {
			break
		}
	}

	// Seed an idle pooled slot and an unregistered orphan worktree.
	dIdle := waitForDispatchTerminal(t, f, refreshAndApprovePending(t, f, "P1 · idle pool worker", []string{"pkg/a.go"}, "quick-fail").ID, 15*time.Second)
	if !sup.RecycleDispatchWorktree(t.Context(), f.app.project, dIdle.WorktreePath, dIdle.Branch) {
		t.Fatalf("expected idle worktree %q retained in pool", dIdle.WorktreePath)
	}
	orphanDir := filepath.Join(repoPath, ".worktrees", "coord-orphan-bg")
	writeDiskCleanupTestFile(t, filepath.Join(orphanDir, "orphan.bin"), 4096, curTime.Add(-2*time.Hour))
	staleTempDir := filepath.Join(tempRoot, "vrn-worker-gotmp-bg-stale")
	writeDiskCleanupTestFile(t, filepath.Join(staleTempDir, "stale.dat"), 4096, curTime.Add(-2*time.Hour))
	freshTempDir := filepath.Join(tempRoot, "vrn-worker-gotmp-bg-fresh")
	writeDiskCleanupTestFile(t, filepath.Join(freshTempDir, "fresh.dat"), 4096, curTime.Add(-5*time.Minute))

	// Drop free disk space below threshold_mb (5120 MB) -> background monitor must auto-trigger!
	freeBytes.Store(1024 * 1024 * 1024)
	waitForAutoDiskCleanupTargetsRemoved(t, sup, repoPath, orphanDir, staleTempDir, policyFile)

	// Active dispatch worktree and fresh runner temp dir MUST remain completely intact!
	if raw, err := os.ReadFile(filepath.Join(dActive.WorktreePath, "pkg", "wip.txt")); err != nil || string(raw) != "active-work" {
		t.Fatalf("active dispatch worktree was harmed during auto-cleanup: raw=%q err=%v", string(raw), err)
	}
	if _, err := os.Stat(freshTempDir); err != nil {
		t.Fatalf("fresh runner temp dir must be protected by grace window: %v", err)
	}

	// Cooldown 30m: immediate follow-up call while still below threshold must skip with "cooldown".
	cdRes, err := sup.MaybeAutoCleanup(t.Context())
	if err != nil {
		t.Fatalf("MaybeAutoCleanup during cooldown: %v", err)
	}
	if cdRes.Triggered || !cdRes.Skipped || cdRes.SkipReason != "cooldown" {
		t.Fatalf("expected skipped cooldown within 30m, got %+v", cdRes)
	}

	// Advance clock past 30m cooldown -> auto-cleanup fires again.
	advanceClock(31 * time.Minute)
	secondStale := filepath.Join(tempRoot, "vrn-worker-gotmp-after-cooldown")
	writeDiskCleanupTestFile(t, filepath.Join(secondStale, "stale2.dat"), 4096, nowFn().Add(-2*time.Hour))
	afterCD, err := sup.MaybeAutoCleanup(t.Context())
	if err != nil {
		t.Fatalf("MaybeAutoCleanup after cooldown: %v", err)
	}
	if !afterCD.Triggered || afterCD.ActiveRunsProtected == 0 {
		t.Fatalf("expected auto-cleanup to fire after cooldown with protected active runs, got %+v", afterCD)
	}
	if _, err := os.Stat(secondStale); !os.IsNotExist(err) {
		t.Fatalf("expected stale temp dir %q removed after cooldown, err=%v", secondStale, err)
	}
	if _, err := os.Stat(filepath.Join(dActive.WorktreePath, "pkg", "wip.txt")); err != nil {
		t.Fatalf("active dispatch worktree must still exist after second cleanup: %v", err)
	}
}

type blockingDiskCleaner struct {
	entered chan struct{}
	release chan struct{}
	once    sync.Once
	runs    atomic.Int32
}

func (b *blockingDiskCleaner) Name() string { return "blocking-test-cleaner" }
func (b *blockingDiskCleaner) Detect(context.Context, coord.DiskCleanupRequest) bool {
	return true
}
func (b *blockingDiskCleaner) Clean(ctx context.Context, req coord.DiskCleanupRequest) coord.DiskCleanupItemResult {
	b.runs.Add(1)
	b.once.Do(func() { close(b.entered) })
	select {
	case <-b.release:
	case <-ctx.Done():
		return coord.DiskCleanupItemResult{Name: b.Name(), Kind: "test", Error: ctx.Err().Error()}
	}
	return coord.DiskCleanupItemResult{Name: b.Name(), Kind: "test", DryRun: req.DryRun, FreedBytes: 1024}
}

func TestDiskCleanupInFlightConcurrencyAndRaceProtection(t *testing.T) {
	tempRoot := t.TempDir()
	now := time.Date(2026, 12, 29, 13, 0, 0, 0, time.UTC)
	blocker := &blockingDiskCleaner{
		entered: make(chan struct{}),
		release: make(chan struct{}),
	}
	disabledAutoPolicy := coord.DiskCleanupPolicy{Enabled: true, AutoDetect: false}

	_, sup, _ := newSupervisorFixture(t,
		coordination.WithSupervisorDiskCleanup(coordination.SupervisorDiskCleanupOptions{
			Config: &runtimeconfig.DiskCleanup{
				Enabled:     true,
				ThresholdMB: 5120,
				Cooldown:    30 * time.Minute,
			},
			CheckInterval: time.Hour,
			DiskFreeBytes: func(string) (int64, bool) { return 512 * 1024 * 1024, true },
			Now:           func() time.Time { return now },
			TempRoot:      tempRoot,
			RunnerOptions: &coord.DiskCleanupOptions{
				Policy:        &disabledAutoPolicy,
				ExtraCleaners: []coord.DiskCleaner{blocker},
			},
		}),
	)

	firstDone := make(chan coordination.CoordinatorCleanupResponse, 1)
	go func() {
		res, err := sup.MaybeAutoCleanup(t.Context())
		if err != nil {
			t.Errorf("first MaybeAutoCleanup err: %v", err)
		}
		firstDone <- res
	}()

	select {
	case <-blocker.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for first cleanup to enter blocking cleaner")
	}

	// Concurrent auto-trigger while cleanup is in-flight must immediately skip with "in_flight".
	secondAuto, err := sup.MaybeAutoCleanup(t.Context())
	if err != nil {
		t.Fatalf("second MaybeAutoCleanup: %v", err)
	}
	if secondAuto.Triggered || !secondAuto.Skipped || secondAuto.SkipReason != "in_flight" {
		t.Fatalf("expected skipped in_flight for concurrent auto trigger, got %+v", secondAuto)
	}

	// Concurrent manual cleanup serializes cleanly behind the in-flight run.
	manualDone := make(chan coordination.CoordinatorCleanupResponse, 1)
	go func() {
		res, mErr := sup.RunDiskCleanup(t.Context(), coordination.CoordinatorCleanupRequest{DryRun: true})
		if mErr != nil {
			t.Errorf("concurrent manual RunDiskCleanup err: %v", mErr)
		}
		manualDone <- res
	}()

	close(blocker.release)

	firstRes := <-firstDone
	manualRes := <-manualDone
	if !firstRes.Triggered || !manualRes.Triggered || !manualRes.DryRun {
		t.Fatalf("expected both serialized cleanups to complete cleanly: first=%+v manual=%+v", firstRes, manualRes)
	}
	if got := blocker.runs.Load(); got != 2 {
		t.Fatalf("expected blocker cleaner to run exactly twice (auto + serialized manual), got %d", got)
	}
	if !slices.ContainsFunc(firstRes.Items, func(it coord.DiskCleanupItemResult) bool { return it.Name == "blocking-test-cleaner" }) {
		t.Fatalf("expected blocking-test-cleaner item in first result, got %+v", firstRes.Items)
	}
}
