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

func TestChiefDefaultTimeouts(t *testing.T) {
	t.Parallel()
	if DefaultChiefResumeFirstEventTimeout != 35*time.Second {
		t.Fatalf("DefaultChiefResumeFirstEventTimeout = %s, want 35s", DefaultChiefResumeFirstEventTimeout)
	}
	if DefaultChiefDeepAnalysisTimeout != 2*time.Minute {
		t.Fatalf("DefaultChiefDeepAnalysisTimeout = %s, want 2m", DefaultChiefDeepAnalysisTimeout)
	}
	if got := ChiefTurnTimeout(CoalescedBatch{HasOperatorMsg: true}, "status"); got != 2*time.Minute {
		t.Fatalf("interactive ChiefTurnTimeout = %s, want 2m", got)
	}
	if got := ChiefTurnTimeout(CoalescedBatch{}, ""); got != 90*time.Second {
		t.Fatalf("background ChiefTurnTimeout = %s, want 90s", got)
	}
}

func writeWatchdogStubScript(t *testing.T, body string) (string, RunnerProfile) {
	t.Helper()
	t.Setenv(hostCLISemDirEnvKey, t.TempDir())
	dir := t.TempDir()
	scriptPath := filepath.Join(dir, "claude")
	if err := os.WriteFile(scriptPath, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	prof := RunnerProfile{
		Binary:     scriptPath,
		Args:       []string{"-p", "--output-format", "stream-json"},
		Parser:     ParserClaudeJSONL,
		PromptMode: PromptModeStdin,
		EnvAllow:   []string{"PATH"},
	}
	return dir, prof
}

func TestChiefResumeFirstEventWatchdogTriggersOnHang(t *testing.T) {
	dir, prof := writeWatchdogStubScript(t, `#!/bin/sh
echo "stderr startup noise" >&2
sleep 30
`)
	exec := ChiefCLIExecutor{
		StopGrace:               100 * time.Millisecond,
		ResumeFirstEventTimeout: 150 * time.Millisecond,
	}
	start := time.Now()
	res, err := exec.ExecuteTurn(context.Background(), ChiefExecRequest{
		ProfileID:       "claude",
		Profile:         prof,
		WorkDir:         dir,
		Prompt:          "resume me",
		ResumeSessionID: "hung-sess-1",
		Timeout:         5 * time.Second,
	})
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("expected watchdog error on hung --resume, got nil")
	}
	if !res.ResumeFailed {
		t.Fatalf("expected ResumeFailed=true on watchdog trip, got res=%+v err=%v", res, err)
	}
	if res.TimedOut {
		t.Fatalf("expected TimedOut=false on watchdog trip (so caller falls back cleanly), got res=%+v", res)
	}
	if errors.Is(err, context.Canceled) {
		t.Fatalf("watchdog error must not wrap context.Canceled (caller would skip fallback): %v", err)
	}
	if !strings.Contains(err.Error(), "no first event") {
		t.Fatalf("unexpected watchdog error message: %v", err)
	}
	if elapsed > 3*time.Second {
		t.Fatalf("watchdog took too long (%s), expected prompt termination", elapsed)
	}
}

func TestChiefResumeFirstEventWatchdogDisarmedByStdoutEvent(t *testing.T) {
	dir, prof := writeWatchdogStubScript(t, `#!/bin/sh
printf '%s\n' '{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"{\"turn_summary\":\"ok\"}"}}}'
sleep 2.0
printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"session_id":"resumed-ok","result":"{\"turn_summary\":\"ok\",\"silent\":true,\"action_cards\":[]}"}'
`)
	exec := ChiefCLIExecutor{
		StopGrace:               100 * time.Millisecond,
		ResumeFirstEventTimeout: 1500 * time.Millisecond,
	}
	res, err := exec.ExecuteTurn(context.Background(), ChiefExecRequest{
		ProfileID:       "claude",
		Profile:         prof,
		WorkDir:         dir,
		Prompt:          "resume me",
		ResumeSessionID: "healthy-sess",
		Timeout:         5 * time.Second,
	})
	if err != nil {
		t.Fatalf("healthy --resume should complete after first stdout event disarms watchdog: %v", err)
	}
	if res.ResumeFailed || res.SessionID != "resumed-ok" {
		t.Fatalf("unexpected result: %+v", res)
	}
}

func TestChiefResumeFirstEventWatchdogInactiveForFreshSession(t *testing.T) {
	dir, prof := writeWatchdogStubScript(t, `#!/bin/sh
sleep 0.3
printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"session_id":"fresh-sess","result":"{\"turn_summary\":\"fresh\",\"silent\":true,\"action_cards\":[]}"}'
`)
	exec := ChiefCLIExecutor{
		StopGrace:               100 * time.Millisecond,
		ResumeFirstEventTimeout: 100 * time.Millisecond,
	}
	res, err := exec.ExecuteTurn(context.Background(), ChiefExecRequest{
		ProfileID:       "claude",
		Profile:         prof,
		WorkDir:         dir,
		Prompt:          "fresh turn",
		ResumeSessionID: "",
		Timeout:         5 * time.Second,
	})
	if err != nil {
		t.Fatalf("fresh session must not trigger --resume watchdog: %v", err)
	}
	if res.SessionID != "fresh-sess" {
		t.Fatalf("SessionID = %q, want fresh-sess", res.SessionID)
	}
}

func TestChiefResumeWatchdogRespectsParentCancel(t *testing.T) {
	dir, prof := writeWatchdogStubScript(t, `#!/bin/sh
sleep 30
`)
	exec := ChiefCLIExecutor{
		StopGrace:               100 * time.Millisecond,
		ResumeFirstEventTimeout: 5 * time.Second,
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(100 * time.Millisecond)
		cancel()
	}()
	res, err := exec.ExecuteTurn(ctx, ChiefExecRequest{
		ProfileID:       "claude",
		Profile:         prof,
		WorkDir:         dir,
		Prompt:          "resume cancelled",
		ResumeSessionID: "cancel-sess",
		Timeout:         10 * time.Second,
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got err=%v res=%+v", err, res)
	}
	if res.ResumeFailed {
		t.Fatalf("parent cancellation must not set ResumeFailed=true: %+v", res)
	}
}

func TestChiefExecuteTurnKillsGrandchildHoldingPipesOnCancel(t *testing.T) {
	// Fake CLI spawns a background grandchild holding inherited stdout/stderr open
	// while ignoring SIGTERM and ignoring stdin/wait. Without mp.Stop(-pgid),
	// readWG.Wait() in ManagedProcess.await would hang for the full 30s.
	const grandchildScript = `#!/bin/sh
trap '' TERM
sleep 30 &
`

	t.Run("watchdog", func(t *testing.T) {
		dir, prof := writeWatchdogStubScript(t, grandchildScript)
		exec := ChiefCLIExecutor{
			StopGrace:               100 * time.Millisecond,
			ResumeFirstEventTimeout: 150 * time.Millisecond,
		}
		start := time.Now()
		res, err := exec.ExecuteTurn(context.Background(), ChiefExecRequest{
			ProfileID:       "claude",
			Profile:         prof,
			WorkDir:         dir,
			Prompt:          "grandchild pipe leak watchdog",
			ResumeSessionID: "stale-grandchild-sess",
			Timeout:         5 * time.Second,
		})
		elapsed := time.Since(start)
		if err == nil || !res.ResumeFailed || res.TimedOut {
			t.Fatalf("expected ResumeFailed=true TimedOut=false on watchdog trip, got res=%+v err=%v", res, err)
		}
		if elapsed >= 3*time.Second {
			t.Fatalf("ExecuteTurn hung %s waiting on grandchild stdout/stderr pipe", elapsed)
		}
	})

	t.Run("timeout", func(t *testing.T) {
		dir, prof := writeWatchdogStubScript(t, grandchildScript)
		exec := ChiefCLIExecutor{
			StopGrace: 100 * time.Millisecond,
		}
		start := time.Now()
		res, err := exec.ExecuteTurn(context.Background(), ChiefExecRequest{
			ProfileID: "claude",
			Profile:   prof,
			WorkDir:   dir,
			Prompt:    "grandchild pipe leak timeout",
			Timeout:   150 * time.Millisecond,
		})
		elapsed := time.Since(start)
		if err == nil || !res.TimedOut {
			t.Fatalf("expected TimedOut=true on turn timeout, got res=%+v err=%v", res, err)
		}
		if elapsed >= 3*time.Second {
			t.Fatalf("ExecuteTurn hung %s waiting on grandchild stdout/stderr pipe", elapsed)
		}
	})

	t.Run("cancel", func(t *testing.T) {
		dir, prof := writeWatchdogStubScript(t, grandchildScript)
		exec := ChiefCLIExecutor{
			StopGrace: 100 * time.Millisecond,
		}
		ctx, cancel := context.WithCancel(context.Background())
		go func() {
			time.Sleep(150 * time.Millisecond)
			cancel()
		}()
		start := time.Now()
		res, err := exec.ExecuteTurn(ctx, ChiefExecRequest{
			ProfileID: "claude",
			Profile:   prof,
			WorkDir:   dir,
			Prompt:    "grandchild pipe leak cancel",
			Timeout:   10 * time.Second,
		})
		elapsed := time.Since(start)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got err=%v res=%+v", err, res)
		}
		if elapsed >= 3*time.Second {
			t.Fatalf("ExecuteTurn hung %s waiting on grandchild stdout/stderr pipe", elapsed)
		}
	})
}
