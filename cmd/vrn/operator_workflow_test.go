package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"vernier/internal/agentcli/deskclient"
)

func TestCtxOpenAndDelegatedDeskBackup(t *testing.T) {
	// 1. vrn open --print
	var out, errOut bytes.Buffer
	if err := runWithProgram(t.Context(), "vrn", []string{"-port", "8795", "open", "tasks", "--print"}, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("vrn open tasks --print: %v", err)
	}
	if got := strings.TrimSpace(out.String()); got != "http://127.0.0.1:8795/#tasks" {
		t.Fatalf("open url=%q want http://127.0.0.1:8795/#tasks", got)
	}
	if err := runWithProgram(t.Context(), "vrn", []string{"open", "invalid_section", "--print"}, strings.NewReader(""), &out, &errOut); err == nil {
		t.Fatal("expected error for invalid section")
	}

	// 2. vrn backup & vrn desk start delegate to resolved vrn-desk binary
	fakeBin := filepath.Join(t.TempDir(), "fake-vrn-desk")
	if err := os.WriteFile(fakeBin, []byte("#!/bin/sh\necho \"ARGV:$*\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	origResolve := resolveDeskBinaryFn
	resolveDeskBinaryFn = func() (string, error) { return fakeBin, nil }
	t.Cleanup(func() { resolveDeskBinaryFn = origResolve })

	out.Reset()
	if err := runWithProgram(t.Context(), "vrn", []string{"backup", "verify", "/tmp/snap"}, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("vrn backup verify: %v", err)
	}
	if got := strings.TrimSpace(out.String()); got != "ARGV:backup verify /tmp/snap" {
		t.Fatalf("backup delegation=%q", got)
	}

	out.Reset()
	if err := runWithProgram(t.Context(), "vrn", []string{"-port", "8799", "desk", "start", "-project"}, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("vrn desk start: %v", err)
	}
	if got := strings.TrimSpace(out.String()); got != "ARGV:-port 8799 -project" {
		t.Fatalf("desk start delegation=%q", got)
	}
}

func TestCtxOperatorSetupInitWorktreePruneAndHiddenHook(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	// 1. vrn setup --dry-run
	var out, errOut bytes.Buffer
	if err := runWithProgram(t.Context(), "vrn", []string{"setup", "--dry-run"}, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("vrn setup --dry-run: %v", err)
	}
	if !strings.Contains(out.String(), `"dry_run":true`) {
		t.Fatalf("unexpected vrn setup output: %s", out.String())
	}

	// 2. vrn init --dry-run and vrn worktree prune --dry-run in temp git repo
	repo := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(context.Background(), "git", append([]string{"-C", repo, "-c", "user.name=Test", "-c", "user.email=test@example.invalid"}, args...)...)
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, b)
		}
	}
	git("init", "--template=", "-b", "main")
	git("commit", "--allow-empty", "-m", "init")
	t.Chdir(repo)

	out.Reset()
	if err := runWithProgram(t.Context(), "vrn", []string{"init", "--dry-run"}, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("vrn init --dry-run: %v", err)
	}
	if !strings.Contains(out.String(), `"ok":true`) {
		t.Fatalf("unexpected vrn init output: %s", out.String())
	}

	out.Reset()
	if err := runWithProgram(t.Context(), "vrn", []string{"worktree", "prune", "--dry-run"}, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("vrn worktree prune --dry-run: %v", err)
	}
	if !strings.Contains(out.String(), `"dry_run":true`) {
		t.Fatalf("unexpected vrn worktree prune output: %s", out.String())
	}

	// 3. Hidden vrn hook runs cleanly for session_start
	out.Reset()
	if err := runWithProgram(t.Context(), "vrn", []string{"hook", "-harness", "agy", "-event", "session_start", "-dir", repo}, strings.NewReader(`{}`), &out, &errOut); err != nil {
		t.Fatalf("vrn hook session_start: %v", err)
	}
}

func TestDeskRestartStopsStartsForwardsUIDirAndVerifiesReadiness(t *testing.T) {
	origResolve := resolveDeskBinaryFn
	origFind := findDeskPIDsOnPortFn
	origSignal := signalDeskPIDFn
	origWaitPort := waitPortReleasedFn
	origStartBg := startDeskBackgroundFn
	origProbe := probeDeskRevisionFn
	origPoll := deskPollInterval
	origReadyTimeout := deskReadyTimeout
	t.Cleanup(func() {
		resolveDeskBinaryFn = origResolve
		findDeskPIDsOnPortFn = origFind
		signalDeskPIDFn = origSignal
		waitPortReleasedFn = origWaitPort
		startDeskBackgroundFn = origStartBg
		probeDeskRevisionFn = origProbe
		deskPollInterval = origPoll
		deskReadyTimeout = origReadyTimeout
	})
	deskPollInterval = 5 * time.Millisecond
	deskReadyTimeout = 500 * time.Millisecond

	// 1. Running desk: stops existing PID, waits port release, forwards --ui-dir as -ui-dir, verifies readiness.
	var signaledPIDs []int
	var waitedPort int
	var startedBin string
	var startedArgs []string
	probeCalls := 0

	resolveDeskBinaryFn = func() (string, error) { return "/fake/vrn-desk", nil }
	findDeskPIDsOnPortFn = func(_ context.Context, port int) ([]int, error) {
		if port != 8799 {
			t.Fatalf("unexpected port in findDeskPIDsOnPortFn: %d", port)
		}
		return []int{4242}, nil
	}
	signalDeskPIDFn = func(pid int) error {
		signaledPIDs = append(signaledPIDs, pid)
		return nil
	}
	waitPortReleasedFn = func(_ context.Context, port int, _ time.Duration) error {
		waitedPort = port
		return nil
	}
	startDeskBackgroundFn = func(bin string, args []string, port int, startupDir string) (int, string, <-chan error, error) {
		startedBin = bin
		startedArgs = append([]string(nil), args...)
		if port != 8799 {
			t.Fatalf("unexpected port in startDeskBackgroundFn: %d", port)
		}
		return 5151, "/tmp/vrn-desk-8799.log", make(chan error, 1), nil
	}
	probeDeskRevisionFn = func(_ context.Context, port int) (int64, int, error) {
		probeCalls++
		if probeCalls == 1 {
			return 0, 0, errors.New("connection refused")
		}
		return 88, http.StatusOK, nil
	}

	var out, errOut bytes.Buffer
	if err := runWithProgram(t.Context(), "vrn", []string{
		"--port", "8799", "desk", "restart", "--ui-dir", "/tmp/my-ui", "-project", "-repo", "/tmp/repo",
	}, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("vrn desk restart failed: %v (out=%s)", err, out.String())
	}
	if !slices.Equal(signaledPIDs, []int{4242}) || waitedPort != 8799 || startedBin != "/fake/vrn-desk" {
		t.Fatalf("unexpected restart steps: signaled=%v waitedPort=%d bin=%q", signaledPIDs, waitedPort, startedBin)
	}
	wantArgs := []string{"-port", "8799", "-ui-dir", "/tmp/my-ui", "-project", "-repo", "/tmp/repo"}
	if !slices.Equal(startedArgs, wantArgs) {
		t.Fatalf("forwarded args=%v want %v", startedArgs, wantArgs)
	}
	var res struct {
		OK          bool     `json:"ok"`
		Restarted   bool     `json:"restarted"`
		StoppedPIDs []int    `json:"stopped_pids"`
		PID         int      `json:"pid"`
		Rev         int64    `json:"rev"`
		Args        []string `json:"args"`
	}
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		t.Fatalf("decode restart json: %v (raw=%s)", err, out.String())
	}
	if !res.OK || !res.Restarted || !slices.Equal(res.StoppedPIDs, []int{4242}) || res.PID != 5151 || res.Rev != 88 || !slices.Equal(res.Args, wantArgs) {
		t.Fatalf("unexpected restart result: %+v", res)
	}
}

func TestDeskRestartNotRunningCrashStopAndPortRelease(t *testing.T) {
	origResolve := resolveDeskBinaryFn
	origFind := findDeskPIDsOnPortFn
	origStartBg := startDeskBackgroundFn
	origProbe := probeDeskRevisionFn
	origPoll := deskPollInterval
	origReadyTimeout := deskReadyTimeout
	t.Cleanup(func() {
		resolveDeskBinaryFn = origResolve
		findDeskPIDsOnPortFn = origFind
		startDeskBackgroundFn = origStartBg
		probeDeskRevisionFn = origProbe
		deskPollInterval = origPoll
		deskReadyTimeout = origReadyTimeout
	})
	deskPollInterval = 5 * time.Millisecond
	deskReadyTimeout = 500 * time.Millisecond
	resolveDeskBinaryFn = func() (string, error) { return "/fake/vrn-desk", nil }

	// 1. Not running desk: ignores errDeskNotRunning, supports --port and --ui-dir=... syntax.
	var startedArgs []string
	findDeskPIDsOnPortFn = func(_ context.Context, port int) ([]int, error) {
		if port != 8801 {
			t.Fatalf("expected overridden port 8801, got %d", port)
		}
		return nil, errDeskNotRunning
	}
	startDeskBackgroundFn = func(bin string, args []string, port int, startupDir string) (int, string, <-chan error, error) {
		startedArgs = append([]string(nil), args...)
		return 6161, "", make(chan error, 1), nil
	}
	probeDeskRevisionFn = func(_ context.Context, port int) (int64, int, error) {
		if port != 8801 {
			t.Fatalf("expected readiness probe on 8801, got %d", port)
		}
		return 101, http.StatusOK, nil
	}
	var out, errOut bytes.Buffer
	if err := runWithProgram(t.Context(), "vrn", []string{
		"desk", "restart", "--port", "8801", "--ui-dir=/tmp/ui-dist",
	}, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("vrn desk restart when not running failed: %v", err)
	}
	if !slices.Equal(startedArgs, []string{"-port", "8801", "-ui-dir=/tmp/ui-dist"}) {
		t.Fatalf("unexpected args with --port and --ui-dir=: %v", startedArgs)
	}
	if !strings.Contains(out.String(), `"restarted":true`) || !strings.Contains(out.String(), `"rev":101`) {
		t.Fatalf("unexpected restart output when not running: %s", out.String())
	}

	// 2. Startup crash: fails fast when child exits before becoming ready.
	startDeskBackgroundFn = func(bin string, args []string, port int, startupDir string) (int, string, <-chan error, error) {
		ch := make(chan error, 1)
		ch <- errors.New("exit status 2")
		return 7171, "/tmp/vrn-desk-8801.log", ch, nil
	}
	probeDeskRevisionFn = func(_ context.Context, _ int) (int64, int, error) {
		return 0, 0, errors.New("connection refused")
	}
	out.Reset()
	err := runWithProgram(t.Context(), "vrn", []string{"desk", "restart", "--port", "8801"}, strings.NewReader(""), &out, &errOut)
	if err == nil || !strings.Contains(err.Error(), "завершился до готовности") {
		t.Fatalf("expected early-exit error, got %v", err)
	}

	// 3. vrn desk stop is idempotent when not running.
	out.Reset()
	if err := runWithProgram(t.Context(), "vrn", []string{"desk", "stop", "--port", "8801"}, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("vrn desk stop when not running failed: %v", err)
	}
	if !strings.Contains(out.String(), `"stopped":false`) {
		t.Fatalf("unexpected desk stop output: %s", out.String())
	}

	// 4. vrn desk start also normalizes --ui-dir -> -ui-dir when delegating.
	fakeBin := filepath.Join(t.TempDir(), "fake-vrn-desk")
	if err := os.WriteFile(fakeBin, []byte("#!/bin/sh\necho \"ARGV:$*\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	resolveDeskBinaryFn = func() (string, error) { return fakeBin, nil }
	out.Reset()
	if err := runWithProgram(t.Context(), "vrn", []string{"-port", "8795", "desk", "start", "--ui-dir", "/tmp/ui"}, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("vrn desk start --ui-dir failed: %v", err)
	}
	if got := strings.TrimSpace(out.String()); got != "ARGV:-port 8795 -ui-dir /tmp/ui" {
		t.Fatalf("desk start --ui-dir delegation=%q", got)
	}

	// 5. waitPortReleased waits until a real loopback listener closes.
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	go func() {
		time.Sleep(30 * time.Millisecond)
		_ = ln.Close()
	}()
	if err := waitPortReleased(t.Context(), port, time.Second); err != nil {
		t.Fatalf("waitPortReleased failed: %v", err)
	}

	// 6. Help mentions restart and --ui-dir.
	out.Reset()
	if err := runWithProgram(t.Context(), "vrn", []string{"desk", "--help"}, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("vrn desk --help: %v", err)
	}
	if !strings.Contains(out.String(), "restart") || !strings.Contains(out.String(), "--ui-dir") {
		t.Fatalf("desk --help missing restart/--ui-dir:\n%s", out.String())
	}
}

func TestDeskStartupDeadline(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	readyTimeout, idleTimeout := 2*time.Second, 10*time.Second
	deadline := newDeskStartupDeadline(now, readyTimeout, idleTimeout)
	deadline.observe(dir, now.Add(time.Second))
	if want := now.Add(readyTimeout); deadline.at != want {
		t.Fatalf("quiet startup deadline = %v, want %v", deadline.at, want)
	}

	backup := filepath.Join(dir, "backup")
	if err := os.Mkdir(backup, 0700); err != nil {
		t.Fatal(err)
	}
	stamp := time.Unix(1_000, 0)
	if err := os.Chtimes(backup, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	deadline.observe(dir, now.Add(time.Second))
	if want := now.Add(time.Second + idleTimeout); deadline.at != want {
		t.Fatalf("backup deadline = %v, want %v", deadline.at, want)
	}
	stamp = stamp.Add(time.Second)
	if err := os.Chtimes(backup, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	deadline.observe(dir, now.Add(5*time.Second))
	deadline.observe(dir, now.Add(7*time.Second))
	if want := now.Add(5*time.Second + idleTimeout); deadline.at != want {
		t.Fatalf("backup deadline after progress and stalling = %v, want %v", deadline.at, want)
	}

	if err := os.Mkdir(filepath.Join(dir, "complete"), 0700); err != nil {
		t.Fatal(err)
	}
	deadline.observe(dir, now.Add(8*time.Second))
	if want := now.Add(8*time.Second + readyTimeout); deadline.at != want {
		t.Fatalf("HTTP startup deadline = %v, want %v", deadline.at, want)
	}
}

func TestDeskStartupWaitsForHTTPAfterSlowMigration(t *testing.T) {
	origProbe, origPoll := probeDeskRevisionFn, deskPollInterval
	t.Cleanup(func() { probeDeskRevisionFn, deskPollInterval = origProbe, origPoll })
	deskPollInterval = time.Millisecond
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "migrate"), 0700); err != nil {
		t.Fatal(err)
	}
	const timeout = 5 * time.Millisecond
	calls := 0
	probeDeskRevisionFn = func(ctx context.Context, port int) (int64, int, error) {
		calls++
		if calls == 1 {
			time.Sleep(2 * timeout)
			return 0, 0, errors.New("starting")
		}
		return 123, http.StatusOK, nil
	}
	rev, err := waitDeskReadyWithProgress(t.Context(), 8799, nil, dir, timeout)
	if err != nil || rev != 123 || calls != 2 {
		t.Fatalf("slow launch: revision=%d, probes=%d, error=%v", rev, calls, err)
	}
}

func TestDeskStartupCancellationDuringMigration(t *testing.T) {
	origProbe := probeDeskRevisionFn
	t.Cleanup(func() { probeDeskRevisionFn = origProbe })
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "migrate"), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	probeDeskRevisionFn = func(ctx context.Context, port int) (int64, int, error) {
		cancel()
		return 0, 0, ctx.Err()
	}
	if _, err := waitDeskReadyWithProgress(ctx, 8799, nil, dir, time.Second); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled launch: %v", err)
	}
}

func TestDeskStartupExitDuringMigration(t *testing.T) {
	origProbe := probeDeskRevisionFn
	t.Cleanup(func() { probeDeskRevisionFn = origProbe })
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "migrate"), 0700); err != nil {
		t.Fatal(err)
	}
	crash := errors.New("exit status 2")
	exitCh := make(chan error, 1)
	probeDeskRevisionFn = func(ctx context.Context, port int) (int64, int, error) {
		exitCh <- crash
		return 0, 0, errors.New("connection refused")
	}
	if _, err := waitDeskReadyWithProgress(t.Context(), 8799, exitCh, dir, time.Second); !errors.Is(err, crash) {
		t.Fatalf("failed migration: %v", err)
	}
}

func TestDeskLaunchCompatibilityAndNoLiveDeskDiagnostics(t *testing.T) {
	home := t.TempDir()
	portsDir := filepath.Join(home, ".vernier", "runtime", "ports")
	if err := os.MkdirAll(portsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("VRN_CONFIG_DIR", filepath.Join(home, "cfg"))
	t.Setenv("VRN_RUNTIME_PORTS_DIR", portsDir)
	for _, k := range []string{"VRN_PORT", "VRN_SERVER_URL", "VRN_PROJECT", "VRN_REPO", "VRN_PROFILE"} {
		t.Setenv(k, "")
		_ = os.Unsetenv(k)
	}

	repo := t.TempDir()
	for _, args := range [][]string{{"init", "--template=", "-b", "main"}, {"commit", "--allow-empty", "-m", "init"}} {
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", repo, "-c", "user.name=Test", "-c", "user.email=t@e.invalid"}, args...)...)
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, b)
		}
	}
	t.Chdir(repo)
	root, ok := deskclient.CanonicalGitRepoRoot(repo)
	if !ok {
		t.Fatal("expected canonical repo root")
	}

	fakeBin := filepath.Join(t.TempDir(), "fake-vrn-desk")
	if err := os.WriteFile(fakeBin, []byte("#!/bin/sh\necho \"ARGV:$*\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	origResolve := resolveDeskBinaryFn
	resolveDeskBinaryFn = func() (string, error) { return fakeBin, nil }
	t.Cleanup(func() { resolveDeskBinaryFn = origResolve })

	// 1. vrn desk start / serve without -port retain default 8791 when no live Desk exists.
	var out, errOut bytes.Buffer
	if err := runWithProgram(t.Context(), "vrn", []string{"desk", "start", "-project"}, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("vrn desk start without live desk: %v", err)
	}
	if got := strings.TrimSpace(out.String()); got != "ARGV:-port 8791 -project" {
		t.Fatalf("desk start args = %q, want default 8791", got)
	}
	out.Reset()
	if err := runWithProgram(t.Context(), "vrn", []string{"desk", "serve"}, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("vrn desk serve without live desk: %v", err)
	}
	if got := strings.TrimSpace(out.String()); got != "ARGV:-port 8791" {
		t.Fatalf("desk serve args = %q, want default 8791", got)
	}

	// 2. vrn desk status / stop, vrn status, and vrn agent brief report ErrNoLiveDesk (no 8791 fallback).
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"desk status", []string{"desk", "status"}},
		{"desk stop", []string{"desk", "stop"}},
		{"status", []string{"status"}},
		{"agent brief", []string{"agent", "brief"}},
	} {
		out.Reset()
		err := runWithProgram(t.Context(), "vrn", tc.args, strings.NewReader(""), &out, &errOut)
		if !errors.Is(err, deskclient.ErrNoLiveDesk) {
			t.Fatalf("vrn %s err = %v, want ErrNoLiveDesk", tc.name, err)
		}
		if !strings.Contains(err.Error(), root) || strings.Contains(err.Error(), "8791") || strings.Contains(out.String(), "8791") {
			t.Fatalf("vrn %s leaked 8791 or missed repo diagnostic: err=%v out=%s", tc.name, err, out.String())
		}
	}

	// 3. vrn doctor still runs without live Desk and reports diagnostic error in desk check.
	out.Reset()
	if err := runWithProgram(t.Context(), "vrn", []string{"doctor"}, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("vrn doctor without live desk: %v", err)
	}
	if !strings.Contains(out.String(), deskclient.ErrNoLiveDesk.Error()) || strings.Contains(out.String(), "127.0.0.1:8791") {
		t.Fatalf("unexpected vrn doctor output: %s", out.String())
	}

	// 4. Live dynamic port registered in runtime/ports is picked up by vrn desk status automatically.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/revision" {
			_, _ = w.Write([]byte("77"))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	dynPort, err := strconv.Atoi(strings.TrimPrefix(srv.URL, "http://127.0.0.1:"))
	if err != nil {
		t.Fatal(err)
	}
	hash := deskclient.RepoRootHash(root)
	raw, _ := json.Marshal(deskclient.RuntimePortRecord{Repo: root, RepoHash: hash, Port: dynPort, PID: os.Getpid()})
	if err := os.WriteFile(filepath.Join(portsDir, hash[:16]+".json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := runWithProgram(t.Context(), "vrn", []string{"desk", "status"}, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("vrn desk status via dynamic port %d: %v (out=%s)", dynPort, err, out.String())
	}
	if !strings.Contains(out.String(), `"running":true`) || !strings.Contains(out.String(), srv.URL) {
		t.Fatalf("unexpected dynamic desk status output: %s", out.String())
	}
}
