package coordinator

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func init() {
	if os.Getenv(hostCLISemDirEnvKey) == "" {
		_ = os.Setenv(hostCLISemDirEnvKey, filepath.Join(os.TempDir(), "vrn-coord-test-sem-"+strconv.Itoa(os.Getpid())))
	}
}

func TestWorkerGoEnvPopulatesHostCachesTrimpathAndPerRunTmpDir(t *testing.T) {
	t.Parallel()

	tmpBase := t.TempDir()
	resolve := func() (string, string) {
		return "/host/gocache", "/host/gomodcache"
	}

	env1, cleanup1, err := prepareWorkerGoEnvWith([]string{"PATH=/usr/bin"}, resolve, tmpBase)
	if err != nil {
		t.Fatalf("prepareWorkerGoEnvWith #1: %v", err)
	}
	if cleanup1 == nil {
		t.Fatal("expected non-nil cleanup for allocated GOTMPDIR")
	}
	defer cleanup1()

	env2, cleanup2, err := prepareWorkerGoEnvWith([]string{"PATH=/usr/bin"}, resolve, tmpBase)
	if err != nil {
		t.Fatalf("prepareWorkerGoEnvWith #2: %v", err)
	}
	if cleanup2 == nil {
		t.Fatal("expected non-nil cleanup for second allocated GOTMPDIR")
	}
	defer cleanup2()

	wantProcs := strconv.Itoa(resolveWorkerGoMaxProcs(runtime.NumCPU(), nil))
	assertEnvValue(t, env1, "GOCACHE", "/host/gocache")
	assertEnvValue(t, env1, "GOMODCACHE", "/host/gomodcache")
	assertEnvValue(t, env1, "GOMAXPROCS", wantProcs)
	assertEnvValue(t, env1, "GOFLAGS", "-trimpath -p="+wantProcs)
	assertEnvValue(t, env1, "UV_THREADPOOL_SIZE", wantProcs)

	_, dir1, ok1 := lastEnvEntry(env1, "GOTMPDIR")
	_, dir2, ok2 := lastEnvEntry(env2, "GOTMPDIR")
	if !ok1 || !ok2 || dir1 == "" || dir2 == "" {
		t.Fatalf("expected non-empty GOTMPDIR values, got %q and %q", dir1, dir2)
	}
	if dir1 == dir2 {
		t.Fatalf("expected distinct per-run GOTMPDIRs, both got %q", dir1)
	}
	if !strings.HasPrefix(filepath.Base(dir1), workerGoTmpDirPrefix) {
		t.Fatalf("unexpected GOTMPDIR prefix: %q", dir1)
	}

	marker := filepath.Join(dir1, "compile.tmp")
	if err := os.WriteFile(marker, []byte("ok"), 0o600); err != nil {
		t.Fatalf("write marker in GOTMPDIR: %v", err)
	}

	cleanup1()
	cleanup1() // idempotent
	if _, err := os.Stat(dir1); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected GOTMPDIR %q removed after cleanup, stat err=%v", dir1, err)
	}
}

func TestWorkerGoEnvPreservesExplicitOverridesAndAvoidsDuplicateTrimpath(t *testing.T) {
	t.Parallel()

	tmpBase := t.TempDir()
	customTmp := t.TempDir()
	resolveCalls := 0
	resolve := func() (string, string) {
		resolveCalls++
		return "/host/gocache", "/host/gomodcache"
	}

	env := []string{
		"GOCACHE=/custom/gocache",
		"GOMODCACHE=/custom/gomodcache",
		"GOFLAGS=-mod=readonly -trimpath -p=4",
		"UV_THREADPOOL_SIZE=6",
		"GOTMPDIR=" + customTmp,
	}
	got, cleanup, err := prepareWorkerGoEnvWith(env, resolve, tmpBase)
	if err != nil {
		t.Fatalf("prepareWorkerGoEnvWith: %v", err)
	}
	if cleanup != nil {
		t.Fatal("expected nil cleanup when GOTMPDIR is explicitly provided")
	}
	if resolveCalls != 0 {
		t.Fatalf("expected cache resolver skipped when caches already set, got %d calls", resolveCalls)
	}
	assertEnvValue(t, got, "GOCACHE", "/custom/gocache")
	assertEnvValue(t, got, "GOMODCACHE", "/custom/gomodcache")
	assertEnvValue(t, got, "GOFLAGS", "-mod=readonly -trimpath -p=4")
	assertEnvValue(t, got, "UV_THREADPOOL_SIZE", "6")
	assertEnvValue(t, got, "GOTMPDIR", customTmp)

	// Appends -trimpath and -p to existing GOFLAGS without duplicating, and replaces empty entries.
	wantProcs := strconv.Itoa(resolveWorkerGoMaxProcs(runtime.NumCPU(), nil))
	got2, cleanup2, err := prepareWorkerGoEnvWith([]string{
		"GOCACHE=",
		"GOMODCACHE=",
		"GOFLAGS=-mod=readonly",
		"UV_THREADPOOL_SIZE=",
		"GOTMPDIR=",
	}, resolve, tmpBase)
	if err != nil {
		t.Fatalf("prepareWorkerGoEnvWith empty entries: %v", err)
	}
	if cleanup2 == nil {
		t.Fatal("expected cleanup when GOTMPDIR was empty")
	}
	defer cleanup2()
	assertEnvValue(t, got2, "GOCACHE", "/host/gocache")
	assertEnvValue(t, got2, "GOMODCACHE", "/host/gomodcache")
	assertEnvValue(t, got2, "GOFLAGS", "-mod=readonly -trimpath -p="+wantProcs)
	assertEnvValue(t, got2, "UV_THREADPOOL_SIZE", wantProcs)
	_, allocated, ok := lastEnvEntry(got2, "GOTMPDIR")
	if !ok || allocated == "" {
		t.Fatalf("expected allocated GOTMPDIR, got %q", allocated)
	}

	// Recognizes --trimpath, -trimpath=true, and -p without duplication.
	for _, existing := range []string{"--trimpath", "-trimpath=true", "'-trimpath' -v"} {
		assertEnvValue(t, ensureWorkerGoFlagsTrimpath([]string{"GOFLAGS=" + existing}), "GOFLAGS", existing)
	}
	for _, existing := range []string{"-trimpath -p=3", "--trimpath --p=2"} {
		assertEnvValue(t, ensureWorkerGoFlags([]string{"GOFLAGS=" + existing}, 5), "GOFLAGS", existing)
	}
}

func TestStartProcessGoTmpDirCLIExitAndHostGoEnv(t *testing.T) {
	workDir := t.TempDir()
	hostGC, hostGM := hostWorkerGoCacheEnv()

	runOnce := func(extra map[string]string) map[string]string {
		script := `
printf 'GOTMPDIR=%s\n' "${GOTMPDIR:-}"
printf 'GOCACHE=%s\n' "${GOCACHE:-}"
printf 'GOMODCACHE=%s\n' "${GOMODCACHE:-}"
printf 'GOFLAGS=%s\n' "${GOFLAGS:-}"
touch "${GOTMPDIR}/artifact.tmp"
`
		kv := map[string]string{}
		var mu sync.Mutex
		proc, err := StartProcess(t.Context(), StartProcessOptions{
			Binary: "/bin/sh",
			Profile: RunnerProfile{
				Binary:     "/bin/sh",
				Args:       []string{"-c", script},
				Parser:     ParserText,
				PromptMode: PromptModeStdin,
			},
			WorkDir:  workDir,
			ExtraEnv: extra,
			OnRawLine: func(stream StreamKind, line string) {
				if stream != StreamStdout {
					return
				}
				if k, v, ok := strings.Cut(strings.TrimSpace(line), "="); ok {
					mu.Lock()
					kv[k] = v
					mu.Unlock()
				}
			},
		})
		if err != nil {
			t.Fatalf("StartProcess: %v", err)
		}
		res := proc.Wait()
		if res.ExitCode != 0 || res.Err != nil {
			t.Fatalf("unexpected run result: %+v", res)
		}
		return kv
	}

	first := runOnce(nil)
	second := runOnce(map[string]string{"GOFLAGS": "-v -trimpath"})

	for _, run := range []map[string]string{first, second} {
		gotTmp := run["GOTMPDIR"]
		if gotTmp == "" {
			t.Fatalf("expected non-empty GOTMPDIR in child env: %+v", run)
		}
		if strings.HasPrefix(gotTmp, workDir) {
			t.Fatalf("expected GOTMPDIR %q outside workDir %q", gotTmp, workDir)
		}
		if !strings.HasPrefix(filepath.Base(gotTmp), workerGoTmpDirPrefix) {
			t.Fatalf("unexpected GOTMPDIR basename: %q", gotTmp)
		}
		if _, err := os.Stat(gotTmp); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected GOTMPDIR %q removed on exit, stat err=%v", gotTmp, err)
		}
		if hostGC != "" && run["GOCACHE"] != hostGC {
			t.Fatalf("GOCACHE=%q, want host %q", run["GOCACHE"], hostGC)
		}
		if hostGM != "" && run["GOMODCACHE"] != hostGM {
			t.Fatalf("GOMODCACHE=%q, want host %q", run["GOMODCACHE"], hostGM)
		}
	}
	if first["GOTMPDIR"] == second["GOTMPDIR"] {
		t.Fatalf("expected distinct GOTMPDIR per run, both got %q", first["GOTMPDIR"])
	}
	if !hasTrimpathFlag(first["GOFLAGS"]) || !hasParallelFlag(first["GOFLAGS"]) {
		t.Fatalf("expected -trimpath and -p in GOFLAGS, got %q", first["GOFLAGS"])
	}
	if strings.Count(second["GOFLAGS"], "-trimpath") != 1 || !hasParallelFlag(second["GOFLAGS"]) {
		t.Fatalf("expected single -trimpath and -p in GOFLAGS, got %q", second["GOFLAGS"])
	}
}

func TestStartProcessGoTmpDirCleanupOnStartError(t *testing.T) {
	tmpBase := t.TempDir()
	t.Setenv("TMPDIR", tmpBase)
	workDir := t.TempDir()

	profiles := []struct {
		name    string
		profile RunnerProfile
	}{
		{
			name: "cli",
			profile: RunnerProfile{
				Binary:     "/nonexistent/vrn-worker-missing-cli",
				Parser:     ParserText,
				PromptMode: PromptModeStdin,
			},
		},
		{
			name: "acp",
			profile: RunnerProfile{
				Binary:     "/nonexistent/vrn-worker-missing-acp",
				Parser:     ParserACP,
				PromptMode: PromptModeACP,
			},
		},
	}

	for _, tc := range profiles {
		t.Run(tc.name, func(t *testing.T) {
			_, err := StartProcess(t.Context(), StartProcessOptions{
				Binary:  tc.profile.Binary,
				Profile: tc.profile,
				WorkDir: workDir,
			})
			if err == nil {
				t.Fatalf("expected StartProcess error for missing binary %q", tc.profile.Binary)
			}
			assertNoLeakedWorkerGoTmpDirs(t, tmpBase)
		})
	}
}

func TestStartProcessGoTmpDirCleanupOnStop(t *testing.T) {
	workDir := t.TempDir()
	gotTmpCh := make(chan string, 1)
	script := `
mkdir -p "$GOTMPDIR/sub"
touch "$GOTMPDIR/sub/file.tmp"
printf 'GOTMP=%s\n' "$GOTMPDIR"
exec sleep 30
`
	proc, err := StartProcess(t.Context(), StartProcessOptions{
		Binary: "/bin/sh",
		Profile: RunnerProfile{
			Binary:     "/bin/sh",
			Args:       []string{"-c", script},
			Parser:     ParserText,
			PromptMode: PromptModeStdin,
		},
		WorkDir:   workDir,
		StopGrace: 300 * time.Millisecond,
		OnRawLine: func(stream StreamKind, line string) {
			if stream == StreamStdout && strings.HasPrefix(line, "GOTMP=") {
				select {
				case gotTmpCh <- strings.TrimSpace(strings.TrimPrefix(line, "GOTMP=")):
				default:
				}
			}
		},
	})
	if err != nil {
		t.Fatalf("StartProcess: %v", err)
	}

	gotTmp := waitForLineValue(t, gotTmpCh, 5*time.Second)
	if _, err := os.Stat(gotTmp); err != nil {
		t.Fatalf("expected GOTMPDIR %q to exist while running: %v", gotTmp, err)
	}

	if err := proc.Stop(t.Context(), 300*time.Millisecond); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	res := proc.Wait()
	if !res.Stopped {
		t.Fatalf("expected Stopped=true, got %+v", res)
	}
	if _, err := os.Stat(gotTmp); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected GOTMPDIR %q removed after Stop, stat err=%v", gotTmp, err)
	}
}

func TestStartProcessGoTmpDirCleanupOnCancelAndTimeout(t *testing.T) {
	script := "touch \"$GOTMPDIR/pending.tmp\"\nprintf 'GOTMP=%s\\n' \"$GOTMPDIR\"\nexec sleep 30\n"
	mkOpts := func(ch chan string) StartProcessOptions {
		return StartProcessOptions{
			Binary:    "/bin/sh",
			Profile:   RunnerProfile{Binary: "/bin/sh", Args: []string{"-c", script}, Parser: ParserText, PromptMode: PromptModeStdin},
			WorkDir:   t.TempDir(),
			StopGrace: 300 * time.Millisecond,
			OnRawLine: func(stream StreamKind, line string) {
				if stream == StreamStdout && strings.HasPrefix(line, "GOTMP=") {
					select {
					case ch <- strings.TrimSpace(strings.TrimPrefix(line, "GOTMP=")):
					default:
					}
				}
			},
		}
	}
	t.Run("cancel", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		gotTmpCh := make(chan string, 1)
		proc, err := StartProcess(ctx, mkOpts(gotTmpCh))
		if err != nil {
			t.Fatalf("StartProcess: %v", err)
		}
		gotTmp := waitForLineValue(t, gotTmpCh, 5*time.Second)
		cancel()
		_ = proc.Wait()
		if _, err := os.Stat(gotTmp); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected GOTMPDIR %q removed on context cancel, stat err=%v", gotTmp, err)
		}
	})
	t.Run("timeout", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 400*time.Millisecond)
		defer cancel()
		gotTmpCh := make(chan string, 1)
		proc, err := StartProcess(ctx, mkOpts(gotTmpCh))
		if err != nil {
			t.Fatalf("StartProcess: %v", err)
		}
		gotTmp := waitForLineValue(t, gotTmpCh, 5*time.Second)
		_ = proc.Wait()
		if _, err := os.Stat(gotTmp); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected GOTMPDIR %q removed on context timeout, stat err=%v", gotTmp, err)
		}
	})
}

func TestStartProcessGoTmpDirACPLifecycleAndStop(t *testing.T) {
	hostGC, hostGM := hostWorkerGoCacheEnv()
	gotTmpCh := make(chan string, 1)
	kv := map[string]string{}
	var mu sync.Mutex

	script := `
touch "$GOTMPDIR/acp.tmp"
printf 'GOTMPDIR=%s\n' "${GOTMPDIR:-}" >&2
printf 'GOCACHE=%s\n' "${GOCACHE:-}" >&2
printf 'GOMODCACHE=%s\n' "${GOMODCACHE:-}" >&2
printf 'GOFLAGS=%s\n' "${GOFLAGS:-}" >&2
exec sleep 30
`
	proc, err := StartProcess(t.Context(), StartProcessOptions{
		Binary: "/bin/sh",
		Profile: RunnerProfile{
			Binary:     "/bin/sh",
			Args:       []string{"-c", script},
			Parser:     ParserACP,
			PromptMode: PromptModeACP,
		},
		WorkDir:   t.TempDir(),
		StopGrace: 300 * time.Millisecond,
		OnRawLine: func(stream StreamKind, line string) {
			if stream != StreamStderr {
				return
			}
			if k, v, ok := strings.Cut(strings.TrimSpace(line), "="); ok {
				mu.Lock()
				kv[k] = v
				mu.Unlock()
				if k == "GOTMPDIR" {
					select {
					case gotTmpCh <- v:
					default:
					}
				}
			}
		},
	})
	if err != nil {
		t.Fatalf("StartProcess ACP: %v", err)
	}

	gotTmp := waitForLineValue(t, gotTmpCh, 5*time.Second)
	if _, err := os.Stat(gotTmp); err != nil {
		t.Fatalf("expected ACP GOTMPDIR %q to exist while running: %v", gotTmp, err)
	}

	if err := proc.Stop(t.Context(), 300*time.Millisecond); err != nil {
		t.Fatalf("Stop ACP: %v", err)
	}
	_ = proc.Wait()

	if _, err := os.Stat(gotTmp); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected ACP GOTMPDIR %q removed after Stop, stat err=%v", gotTmp, err)
	}

	mu.Lock()
	defer mu.Unlock()
	if !hasTrimpathFlag(kv["GOFLAGS"]) {
		t.Fatalf("expected -trimpath in ACP GOFLAGS, got %q", kv["GOFLAGS"])
	}
	if hostGC != "" && kv["GOCACHE"] != hostGC {
		t.Fatalf("ACP GOCACHE=%q, want host %q", kv["GOCACHE"], hostGC)
	}
	if hostGM != "" && kv["GOMODCACHE"] != hostGM {
		t.Fatalf("ACP GOMODCACHE=%q, want host %q", kv["GOMODCACHE"], hostGM)
	}
}

func assertEnvValue(t *testing.T, env []string, key, want string) {
	t.Helper()
	_, got, ok := lastEnvEntry(env, key)
	if !ok || got != want {
		t.Fatalf("env[%s]=%q (found=%v), want %q (full env=%v)", key, got, ok, want, env)
	}
}

func assertNoLeakedWorkerGoTmpDirs(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir(%q): %v", dir, err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), workerGoTmpDirPrefix) {
			t.Fatalf("leaked worker GOTMPDIR %q in %q", e.Name(), dir)
		}
	}
}

func waitForLineValue(t *testing.T, ch <-chan string, timeout time.Duration) string {
	t.Helper()
	select {
	case v := <-ch:
		if v == "" {
			t.Fatal("received empty value from child process")
		}
		return v
	case <-time.After(timeout):
		t.Fatalf("timed out after %v waiting for child process output", timeout)
		return ""
	}
}

func TestPrepareWorkerGoEnvLimitsGoMaxProcs(t *testing.T) {
	t.Parallel()

	noEnv := func(string) (string, bool) { return "", false }
	for _, tc := range []struct {
		cpus        int
		maxParallel string
		want        string
	}{
		{1, "", "1"}, {2, "", "1"}, {4, "", "2"}, {6, "", "2"},
		{8, "", "2"}, {12, "", "2"}, {16, "", "2"}, {24, "", "4"}, {32, "", "5"},
		{16, "4", "4"}, {16, "2", "8"}, {16, "1", "8"}, {16, "8", "2"},
	} {
		lookup := noEnv
		if tc.maxParallel != "" {
			mp := tc.maxParallel
			lookup = func(k string) (string, bool) {
				if k == hostCLIMaxParallelEnvKey {
					return mp, true
				}
				return "", false
			}
		}
		got, cleanup, err := prepareWorkerGoEnvWithOptions([]string{"PATH=/usr/bin"}, nil, t.TempDir(), tc.cpus, lookup)
		if err != nil {
			t.Fatalf("cpus=%d maxParallel=%q: %v", tc.cpus, tc.maxParallel, err)
		}
		runCleanup(cleanup)
		assertEnvValue(t, got, "GOMAXPROCS", tc.want)
		assertEnvValue(t, got, "GOFLAGS", "-trimpath -p="+tc.want)
		assertEnvValue(t, got, "UV_THREADPOOL_SIZE", tc.want)
	}

	envOverride := func(k string) (string, bool) {
		if k == workerGoMaxProcsEnvKey {
			return " 5 ", true
		}
		return "", false
	}
	got, cleanup, err := prepareWorkerGoEnvWithOptions([]string{"PATH=/usr/bin"}, nil, t.TempDir(), 16, envOverride)
	if err != nil {
		t.Fatalf("env override: %v", err)
	}
	runCleanup(cleanup)
	assertEnvValue(t, got, "GOMAXPROCS", "5")
	assertEnvValue(t, got, "GOFLAGS", "-trimpath -p=5")

	explicit, cleanup2, err := prepareWorkerGoEnvWithOptions([]string{"GOMAXPROCS=7"}, nil, t.TempDir(), 16, envOverride)
	if err != nil {
		t.Fatalf("explicit override: %v", err)
	}
	runCleanup(cleanup2)
	assertEnvValue(t, explicit, "GOMAXPROCS", "7")
	assertEnvValue(t, explicit, "GOFLAGS", "-trimpath -p=7")

	for _, bad := range []string{"", "0", "-3", "auto"} {
		badLookup := func(k string) (string, bool) {
			if k == workerGoMaxProcsEnvKey {
				return bad, true
			}
			return "", false
		}
		assertEnvValue(t, ensureWorkerGoMaxProcsWith([]string{"GOMAXPROCS="}, 10, badLookup), "GOMAXPROCS", "2")
	}

	// Default host CLI semaphore timeout must be bounded (5s) and honor ctx cancel.
	if d := resolveHostCLISemWaitTimeout(noEnv); d != defaultHostCLISemWaitTimeout {
		t.Fatalf("default host CLI sem wait timeout=%v, want %v", d, defaultHostCLISemWaitTimeout)
	}
}

func TestPrepareWorkerGoEnvStartProcessPassesGoMaxProcs(t *testing.T) {
	t.Setenv(workerGoMaxProcsEnvKey, "3")
	run := func(profEnv map[string]string) string {
		outCh := make(chan string, 1)
		proc, err := StartProcess(t.Context(), StartProcessOptions{
			Binary:  "/bin/sh",
			Profile: RunnerProfile{Binary: "/bin/sh", Args: []string{"-c", `printf 'GOMAXPROCS=%s\n' "${GOMAXPROCS:-}"`}, Parser: ParserText, PromptMode: PromptModeStdin, Env: profEnv},
			WorkDir: t.TempDir(),
			OnRawLine: func(stream StreamKind, line string) {
				if stream == StreamStdout && strings.HasPrefix(line, "GOMAXPROCS=") {
					select {
					case outCh <- strings.TrimSpace(strings.TrimPrefix(line, "GOMAXPROCS=")):
					default:
					}
				}
			},
		})
		if err != nil {
			t.Fatalf("StartProcess: %v", err)
		}
		if res := proc.Wait(); res.ExitCode != 0 || res.Err != nil {
			t.Fatalf("Wait: %+v", res)
		}
		return waitForLineValue(t, outCh, 5*time.Second)
	}
	if got := run(nil); got != "3" {
		t.Fatalf("worker GOMAXPROCS=%q, want 3", got)
	}
	if got := run(map[string]string{"GOMAXPROCS": "6"}); got != "6" {
		t.Fatalf("profile-overridden GOMAXPROCS=%q, want 6", got)
	}
}

func TestHostCLISemaphoreAcquireHonorsContext(t *testing.T) {
	semDir := t.TempDir()
	t.Setenv(hostCLISemDirEnvKey, semDir)
	t.Setenv(hostCLIMaxParallelEnvKey, "1")
	t.Setenv(hostCLISemWaitEnvKey, "")

	sem := NewHostCLISemaphore(semDir, 1)
	release, ok, err := sem.TryAcquire()
	if err != nil || !ok {
		t.Fatalf("TryAcquire: ok=%v err=%v", ok, err)
	}
	defer release()

	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Millisecond)
	defer cancel()
	_, err = acquireHostCLISlotForProcess(ctx, StartProcessOptions{Binary: "claude"})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("acquireHostCLISlotForProcess err=%v, want DeadlineExceeded", err)
	}
}
