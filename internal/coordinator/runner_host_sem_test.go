package coordinator

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestHostCLISemaphoreDefaultLimitAndTargetDetection(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		cpus int
		want int
	}{
		{1, 2}, {2, 2}, {4, 2}, {6, 3}, {8, 4}, {12, 6}, {16, 6}, {32, 6},
	} {
		if got := DefaultHostCLIMaxParallel(tc.cpus); got != tc.want {
			t.Fatalf("DefaultHostCLIMaxParallel(%d)=%d, want %d", tc.cpus, got, tc.want)
		}
	}

	lookup := func(val string) func(string) (string, bool) {
		return func(k string) (string, bool) {
			if k == hostCLIMaxParallelEnvKey {
				return val, true
			}
			return "", false
		}
	}
	if got := resolveHostCLIMaxParallel(16, lookup("3")); got != 3 {
		t.Fatalf("override limit=%d, want 3", got)
	}
	for _, bad := range []string{"", "0", "-1", "many"} {
		if got := resolveHostCLIMaxParallel(8, lookup(bad)); got != 4 {
			t.Fatalf("invalid %q fallback=%d, want 4", bad, got)
		}
	}

	for _, bin := range []string{"agy", "/usr/local/bin/claude", "/opt/bin/codex", "claude-agent-acp", "codex-acp", "gemini", "opencode", "CODEX.EXE"} {
		if !requiresHostCLISemaphore(StartProcessOptions{Binary: bin}) {
			t.Fatalf("expected %q to require host CLI semaphore", bin)
		}
	}
	if !requiresHostCLISemaphore(StartProcessOptions{
		Isolation: &Isolation{},
		Binary:    "/usr/bin/docker",
		Profile:   RunnerProfile{Binary: "codex"},
	}) {
		t.Fatal("expected docker-isolated codex profile to require host CLI semaphore")
	}
	for _, bin := range []string{"", "/bin/sh", "go", "/usr/bin/docker"} {
		if requiresHostCLISemaphore(StartProcessOptions{Binary: bin, Profile: RunnerProfile{Binary: bin}}) {
			t.Fatalf("did not expect %q to require host CLI semaphore", bin)
		}
	}
}

func TestHostCLISemaphoreConcurrencyCancelAndRelease(t *testing.T) {
	t.Parallel()

	sem := NewHostCLISemaphore(t.TempDir(), 2)
	r1, ok1, err := sem.TryAcquire()
	if err != nil || !ok1 {
		t.Fatalf("TryAcquire #1: ok=%v err=%v", ok1, err)
	}
	r2, ok2, err := sem.TryAcquire()
	if err != nil || !ok2 {
		t.Fatalf("TryAcquire #2: ok=%v err=%v", ok2, err)
	}
	if _, ok3, err := sem.TryAcquire(); err != nil || ok3 {
		t.Fatalf("TryAcquire #3 expected busy, got ok=%v err=%v", ok3, err)
	}

	cancelCtx, cancel := context.WithTimeout(t.Context(), 60*time.Millisecond)
	defer cancel()
	if _, err := sem.Acquire(cancelCtx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Acquire expected DeadlineExceeded, got %v", err)
	}

	acquiredCh := make(chan func(), 1)
	go func() {
		rel, acqErr := sem.Acquire(t.Context())
		if acqErr == nil {
			acquiredCh <- rel
		}
	}()

	time.Sleep(30 * time.Millisecond)
	r1()
	r1() // idempotent

	var r3 func()
	select {
	case r3 = <-acquiredCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for Acquire after release")
	}
	r2()
	r3()

	// Parallel contention check: peak concurrency must never exceed limit.
	var inFlight, peak atomic.Int32
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			rel, acqErr := sem.Acquire(t.Context())
			if acqErr != nil {
				t.Errorf("Acquire: %v", acqErr)
				return
			}
			defer rel()
			cur := inFlight.Add(1)
			for {
				prev := peak.Load()
				if cur <= prev || peak.CompareAndSwap(prev, cur) {
					break
				}
			}
			time.Sleep(25 * time.Millisecond)
			inFlight.Add(-1)
		})
	}
	wg.Wait()
	if got := peak.Load(); got > 2 {
		t.Fatalf("peak concurrency=%d, want <= 2", got)
	}
}

func TestHostCLISemaphoreCrossProcessEnforcement(t *testing.T) {
	semDir := t.TempDir()
	sem := NewHostCLISemaphore(semDir, 1)

	cmd := exec.Command(os.Args[0], "-test.run=^TestHostCLISemaphoreHelperProcess$")
	cmd.Env = append(os.Environ(),
		"VRN_TEST_HOST_SEM_HELPER=1",
		hostCLISemDirEnvKey+"="+semDir,
		hostCLIMaxParallelEnvKey+"=1",
	)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("StdoutPipe: %v", err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start helper: %v", err)
	}
	defer func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()

	lineCh := make(chan string, 1)
	go func() {
		scanner := bufio.NewScanner(stdout)
		if scanner.Scan() {
			lineCh <- strings.TrimSpace(scanner.Text())
		}
	}()
	select {
	case line := <-lineCh:
		if line != "LOCKED" {
			t.Fatalf("helper output=%q, want LOCKED", line)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for helper to lock slot")
	}

	if _, ok, err := sem.TryAcquire(); err != nil || ok {
		t.Fatalf("expected cross-process slot busy, got ok=%v err=%v", ok, err)
	}

	// Simulate abrupt crash (SIGKILL): kernel must release flock so parent acquires the slot.
	if err := cmd.Process.Kill(); err != nil {
		t.Fatalf("kill helper: %v", err)
	}
	_ = cmd.Wait()

	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	release, err := sem.Acquire(ctx)
	if err != nil {
		t.Fatalf("Acquire after helper SIGKILL failed: %v", err)
	}
	release()
}

func TestHostCLISemaphoreHelperProcess(t *testing.T) {
	if os.Getenv("VRN_TEST_HOST_SEM_HELPER") != "1" {
		if got := DefaultHostCLIMaxParallel(8); got != 4 {
			t.Fatalf("DefaultHostCLIMaxParallel(8)=%d, want 4", got)
		}
		return
	}
	sem := NewHostCLISemaphore(os.Getenv(hostCLISemDirEnvKey), 1)
	if sem.Limit() != 1 {
		t.Fatalf("helper limit=%d, want 1", sem.Limit())
	}
	release, err := sem.Acquire(context.Background())
	if err != nil {
		t.Fatalf("helper acquire failed: %v", err)
	}
	defer release()
	fmt.Println("LOCKED")
	time.Sleep(30 * time.Second)
}

func TestHostCLISemaphoreStartProcessEnforcesGlobalLimitAcrossProviders(t *testing.T) {
	semDir := t.TempDir()
	t.Setenv(hostCLISemDirEnvKey, semDir)
	t.Setenv(hostCLIMaxParallelEnvKey, "2")

	binDir := t.TempDir()
	script := "#!/bin/sh\necho STARTED\nsleep 0.12\necho DONE\n"
	providers := []string{"agy", "claude", "codex", "agy"}
	for _, name := range []string{"agy", "claude", "codex"} {
		p := filepath.Join(binDir, name)
		if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
			t.Fatalf("write fake %s: %v", name, err)
		}
	}

	var inFlight, peak atomic.Int32
	var wg sync.WaitGroup
	for _, name := range providers {
		binPath := filepath.Join(binDir, name)
		wg.Go(func() {
			var counted atomic.Bool
			proc, err := StartProcess(t.Context(), StartProcessOptions{
				Binary: binPath,
				Profile: RunnerProfile{
					Binary:     binPath,
					Parser:     ParserText,
					PromptMode: PromptModeStdin,
				},
				WorkDir: t.TempDir(),
				OnRawLine: func(stream StreamKind, line string) {
					if stream == StreamStdout && strings.TrimSpace(line) == "STARTED" && counted.CompareAndSwap(false, true) {
						cur := inFlight.Add(1)
						for {
							prev := peak.Load()
							if cur <= prev || peak.CompareAndSwap(prev, cur) {
								break
							}
						}
					}
				},
			})
			if err != nil {
				t.Errorf("StartProcess(%s): %v", name, err)
				return
			}
			res := proc.Wait()
			if counted.Load() {
				inFlight.Add(-1)
			}
			if res.ExitCode != 0 || res.Err != nil {
				t.Errorf("Wait(%s): %+v", name, res)
			}
		})
	}
	wg.Wait()

	if got := peak.Load(); got == 0 || got > 2 {
		t.Fatalf("peak concurrent provider spawns=%d, want 1..2", got)
	}
}

func TestHostCLISemaphoreStartProcessReleasesOnErrorStopAndTimeout(t *testing.T) {
	semDir := t.TempDir()
	tmpBase := t.TempDir()
	t.Setenv("TMPDIR", tmpBase)
	t.Setenv(hostCLISemDirEnvKey, semDir)
	t.Setenv(hostCLIMaxParallelEnvKey, "1")
	t.Setenv(hostCLISemWaitEnvKey, "80ms")

	sem := NewHostCLISemaphore(semDir, 1)

	// 1. Start error for missing provider binary must release the slot and GOTMPDIR.
	if _, err := StartProcess(t.Context(), StartProcessOptions{
		Binary:  "/nonexistent/agy",
		Profile: RunnerProfile{Binary: "/nonexistent/agy", Parser: ParserText, PromptMode: PromptModeStdin},
		WorkDir: t.TempDir(),
	}); err == nil {
		t.Fatal("expected error for missing agy binary")
	}
	assertNoLeakedWorkerGoTmpDirs(t, tmpBase)
	if rel, ok, err := sem.TryAcquire(); err != nil || !ok {
		t.Fatalf("slot leaked after start error: ok=%v err=%v", ok, err)
	} else {
		rel()
	}

	// 2. Running provider holds the single host slot; another provider times out without leaking GOTMPDIR,
	// while a non-agent binary (/bin/sh) is not blocked.
	binDir := t.TempDir()
	fakeClaude := filepath.Join(binDir, "claude")
	if err := os.WriteFile(fakeClaude, []byte("#!/bin/sh\necho READY\nexec sleep 30\n"), 0o755); err != nil {
		t.Fatalf("write fake claude: %v", err)
	}
	fakeCodex := filepath.Join(binDir, "codex")
	if err := os.WriteFile(fakeCodex, []byte("#!/bin/sh\necho CODEX\n"), 0o755); err != nil {
		t.Fatalf("write fake codex: %v", err)
	}

	readyCh := make(chan string, 1)
	proc, err := StartProcess(t.Context(), StartProcessOptions{
		Binary:    fakeClaude,
		Profile:   RunnerProfile{Binary: fakeClaude, Parser: ParserText, PromptMode: PromptModeStdin},
		WorkDir:   t.TempDir(),
		StopGrace: 200 * time.Millisecond,
		OnRawLine: func(stream StreamKind, line string) {
			if stream == StreamStdout && strings.TrimSpace(line) == "READY" {
				select {
				case readyCh <- "READY":
				default:
				}
			}
		},
	})
	if err != nil {
		t.Fatalf("StartProcess(claude): %v", err)
	}
	waitForLineValue(t, readyCh, 5*time.Second)

	if _, err := StartProcess(t.Context(), StartProcessOptions{
		Binary:  fakeCodex,
		Profile: RunnerProfile{Binary: fakeCodex, Parser: ParserText, PromptMode: PromptModeStdin},
		WorkDir: t.TempDir(),
	}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("second provider expected DeadlineExceeded, got %v", err)
	}

	shProc, err := StartProcess(t.Context(), StartProcessOptions{
		Binary:  "/bin/sh",
		Profile: RunnerProfile{Binary: "/bin/sh", Args: []string{"-c", "true"}, Parser: ParserText, PromptMode: PromptModeStdin},
		WorkDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("non-agent /bin/sh should not be blocked: %v", err)
	}
	if res := shProc.Wait(); res.ExitCode != 0 || res.Err != nil {
		t.Fatalf("non-agent /bin/sh failed: %+v", res)
	}

	if err := proc.Stop(t.Context(), 200*time.Millisecond); err != nil {
		t.Fatalf("Stop(claude): %v", err)
	}
	_ = proc.Wait()

	if rel, ok, err := sem.TryAcquire(); err != nil || !ok {
		t.Fatalf("slot leaked after Stop: ok=%v err=%v", ok, err)
	} else {
		rel()
	}
	assertNoLeakedWorkerGoTmpDirs(t, tmpBase)
}
