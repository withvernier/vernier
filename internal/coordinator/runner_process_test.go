package coordinator

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestChiefDedicatedSlot(t *testing.T) {
	assertRequiresHostCLISemaphoreSkip(t)

	semDir := t.TempDir()
	tmpBase := t.TempDir()
	t.Setenv("TMPDIR", tmpBase)
	t.Setenv(hostCLISemDirEnvKey, semDir)
	t.Setenv(hostCLIMaxParallelEnvKey, "1")
	t.Setenv(hostCLISemWaitEnvKey, "80ms")

	binDir := t.TempDir()
	fakeWorkerAgy := writeFakeAgyScript(t, binDir, "worker", "#!/bin/sh\necho WORKER_READY\nexec sleep 30\n")
	fakeChiefAgy := writeFakeAgyScript(t, binDir, "chief", "#!/bin/sh\necho CHIEF_OK\n")

	// 1. Saturate 100% of the worker HostCLISemaphore (limit=1) with a background worker.
	workerProc := startSaturatedWorkerAgy(t, fakeWorkerAgy)
	defer func() {
		_ = workerProc.Stop(context.Background(), 200*time.Millisecond)
		_ = workerProc.Wait()
	}()

	// 2. Another normal worker must block and hit context.DeadlineExceeded.
	if _, err := StartProcess(t.Context(), StartProcessOptions{
		Binary:  fakeChiefAgy,
		Profile: RunnerProfile{Binary: fakeChiefAgy, Parser: ParserText, PromptMode: PromptModeStdin},
		WorkDir: t.TempDir(),
	}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("saturated worker start expected DeadlineExceeded, got %v", err)
	}

	// 3. Direct Chief StartProcess (SkipHostCLISemaphore=true) and ChiefCLIExecutor.ExecuteTurn
	// (main turn + ephemeral Fast Chat / Attention Draft) must launch immediately.
	assertChiefBypassesSaturatedWorkers(t, fakeChiefAgy)

	// 4. Failed Chief start must not leak GOTMPDIR or perturb the worker semaphore.
	if _, err := StartProcess(t.Context(), StartProcessOptions{
		Binary:               "/nonexistent/agy",
		Profile:              RunnerProfile{Binary: "/nonexistent/agy", Parser: ParserText, PromptMode: PromptModeStdin},
		WorkDir:              t.TempDir(),
		SkipHostCLISemaphore: true,
	}); err == nil {
		t.Fatal("expected error for missing /nonexistent/agy binary")
	}

	sem := NewHostCLISemaphore(semDir, 1)
	if _, ok, err := sem.TryAcquire(); err != nil || ok {
		t.Fatalf("worker semaphore slot should remain held by background worker: ok=%v err=%v", ok, err)
	}

	if err := workerProc.Stop(t.Context(), 200*time.Millisecond); err != nil {
		t.Fatalf("Stop(worker agy): %v", err)
	}
	_ = workerProc.Wait()

	if rel, ok, err := sem.TryAcquire(); err != nil || !ok {
		t.Fatalf("worker semaphore slot leaked after worker stop: ok=%v err=%v", ok, err)
	} else {
		rel()
	}
	assertNoLeakedWorkerGoTmpDirs(t, tmpBase)
}

func assertRequiresHostCLISemaphoreSkip(t *testing.T) {
	t.Helper()
	if requiresHostCLISemaphore(StartProcessOptions{Binary: "agy", SkipHostCLISemaphore: true}) {
		t.Fatal("expected SkipHostCLISemaphore=true to bypass worker HostCLISemaphore for agy")
	}
	if requiresHostCLISemaphore(StartProcessOptions{
		Isolation:            &Isolation{},
		Binary:               "/usr/bin/docker",
		Profile:              RunnerProfile{Binary: "codex"},
		SkipHostCLISemaphore: true,
	}) {
		t.Fatal("expected SkipHostCLISemaphore=true to bypass worker HostCLISemaphore for isolated profile")
	}
	if !requiresHostCLISemaphore(StartProcessOptions{Binary: "agy"}) {
		t.Fatal("expected normal worker agy process to require worker HostCLISemaphore")
	}
}

func startSaturatedWorkerAgy(t *testing.T, fakeWorkerAgy string) *ManagedProcess {
	t.Helper()
	readyCh := make(chan string, 1)
	workerProc, err := StartProcess(t.Context(), StartProcessOptions{
		Binary:    fakeWorkerAgy,
		Profile:   RunnerProfile{Binary: fakeWorkerAgy, Parser: ParserText, PromptMode: PromptModeStdin},
		WorkDir:   t.TempDir(),
		StopGrace: 200 * time.Millisecond,
		OnRawLine: func(stream StreamKind, line string) {
			if stream == StreamStdout && strings.TrimSpace(line) == "WORKER_READY" {
				select {
				case readyCh <- "WORKER_READY":
				default:
				}
			}
		},
	})
	if err != nil {
		t.Fatalf("StartProcess(worker agy): %v", err)
	}
	waitForLineValue(t, readyCh, 5*time.Second)
	return workerProc
}

func assertChiefBypassesSaturatedWorkers(t *testing.T, fakeChiefAgy string) {
	t.Helper()
	chiefOut := make(chan string, 1)
	chiefProc, err := StartProcess(t.Context(), StartProcessOptions{
		Binary:               fakeChiefAgy,
		Profile:              RunnerProfile{Binary: fakeChiefAgy, Parser: ParserText, PromptMode: PromptModeStdin},
		WorkDir:              t.TempDir(),
		SkipHostCLISemaphore: true,
		OnRawLine: func(stream StreamKind, line string) {
			if stream == StreamStdout && strings.TrimSpace(line) == "CHIEF_OK" {
				select {
				case chiefOut <- "CHIEF_OK":
				default:
				}
			}
		},
	})
	if err != nil {
		t.Fatalf("StartProcess(chief SkipHostCLISemaphore=true) blocked by worker slots: %v", err)
	}
	if res := chiefProc.Wait(); res.ExitCode != 0 || res.Err != nil {
		t.Fatalf("chief process failed: %+v", res)
	}
	waitForLineValue(t, chiefOut, 2*time.Second)

	chiefExec := ChiefCLIExecutor{StopGrace: 200 * time.Millisecond}
	for _, ephemeral := range []bool{false, true} {
		res, err := chiefExec.ExecuteTurn(t.Context(), ChiefExecRequest{
			Profile:   RunnerProfile{Binary: fakeChiefAgy, Parser: ParserText, PromptMode: PromptModeStdin},
			WorkDir:   t.TempDir(),
			Prompt:    "ping",
			Ephemeral: ephemeral,
			Timeout:   2 * time.Second,
		})
		if err != nil {
			t.Fatalf("ChiefCLIExecutor.ExecuteTurn(ephemeral=%v) failed while worker semaphore saturated: %v", ephemeral, err)
		}
		if strings.TrimSpace(res.Output) != "CHIEF_OK" {
			t.Fatalf("ChiefCLIExecutor.ExecuteTurn(ephemeral=%v) output=%q, want CHIEF_OK", ephemeral, res.Output)
		}
	}
}

func writeFakeAgyScript(t *testing.T, parentDir, subDir, script string) string {
	t.Helper()
	dir := filepath.Join(parentDir, subDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	binPath := filepath.Join(dir, "agy")
	if err := os.WriteFile(binPath, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake agy %s: %v", binPath, err)
	}
	return binPath
}
