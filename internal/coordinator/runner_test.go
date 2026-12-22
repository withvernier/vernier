package coordinator

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"go.uber.org/goleak"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

func TestBuildAgentEnvStripsOperatorSecretsAndBypassVars(t *testing.T) {
	t.Parallel()
	hostEnv := map[string]string{
		"PATH":                  "/usr/bin:/bin",
		"HOME":                  "/tmp/home",
		"VRN_OPERATOR_TOKEN":    "secret-op",
		"VRN_CONNECTOR_TOKEN":   "secret-conn",
		"CTX_OPERATOR_TOKEN":    "secret-ctx-op",
		"VRN_ALLOW_DIRECT_MAIN": "1",
		"VRN_HOOK_UNBOUND_MAIN": "1",
		"UNLISTED_SECRET":       "should-not-leak",
	}
	prof := RunnerProfile{
		EnvAllow: []string{"PATH", "HOME", "VRN_OPERATOR_TOKEN", "VRN_ALLOW_DIRECT_MAIN"},
		Env: map[string]string{
			"ANTHROPIC_MODEL":       "claude-sonnet-4",
			"VRN_CONNECTOR_TOKEN":   "injected-conn",
			"VRN_HOOK_UNBOUND_MAIN": "1",
		},
	}
	extra := map[string]string{
		"VRN_AGENT_MODE":     "1",
		"VRN_TASK":           "VRN-347",
		"VRN_OPERATOR_TOKEN": "injected-extra",
	}

	env := BuildAgentEnv(prof, extra, func(k string) (string, bool) {
		v, ok := hostEnv[k]
		return v, ok
	})
	joined := strings.Join(env, "\n")
	for _, forbidden := range []string{
		"VRN_OPERATOR_TOKEN", "VRN_CONNECTOR_TOKEN", "CTX_OPERATOR_TOKEN",
		"VRN_ALLOW_DIRECT_MAIN", "VRN_HOOK_UNBOUND_MAIN", "UNLISTED_SECRET",
		"secret-op", "secret-conn", "injected-conn", "injected-extra",
	} {
		if strings.Contains(joined, forbidden) {
			t.Fatalf("agent env leaked forbidden key/value %q:\n%s", forbidden, joined)
		}
	}
	for _, want := range []string{"PATH=/usr/bin:/bin", "HOME=/tmp/home", "ANTHROPIC_MODEL=claude-sonnet-4", "VRN_AGENT_MODE=1", "VRN_TASK=VRN-347"} {
		if !slices.Contains(env, want) {
			t.Fatalf("agent env missing %q: %v", want, env)
		}
	}
}

func TestStartProcessPassesPromptViaStdinWithStrippedEnvAndStreamsEvents(t *testing.T) {
	defer goleak.VerifyNone(t)
	t.Setenv("VRN_OPERATOR_TOKEN", "must-never-reach-child")
	t.Setenv("VRN_ALLOW_DIRECT_MAIN", "1")

	workDir := t.TempDir()
	script := `
prompt=$(cat)
printf '{"type":"item.completed","item":{"type":"agent_message","text":"prompt=%s op=%s bypass=%s task=%s"}}\n' \
  "$prompt" "${VRN_OPERATOR_TOKEN:-}" "${VRN_ALLOW_DIRECT_MAIN:-}" "${VRN_TASK:-}"
printf 'fatal: sample stderr\n' >&2
`
	var mu sync.Mutex
	var events []ParsedEvent
	proc, err := StartProcess(t.Context(), StartProcessOptions{
		Binary: "/bin/sh",
		Profile: RunnerProfile{
			Binary:     "/bin/sh",
			Args:       []string{"-c", script},
			Parser:     ParserCodexJSONL,
			PromptMode: PromptModeStdin,
		},
		WorkDir: workDir,
		Prompt:  "implement-VRN-347",
		ExtraEnv: map[string]string{
			"VRN_TASK": "VRN-347",
		},
		OnEvent: func(ev ParsedEvent) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("StartProcess: %v", err)
	}
	res := proc.Wait()
	if res.ExitCode != 0 || res.Err != nil {
		t.Fatalf("unexpected run result: %+v", res)
	}

	mu.Lock()
	defer mu.Unlock()
	var sawPrompt, sawStderrErr bool
	for _, ev := range events {
		if strings.Contains(ev.Summary, "prompt=implement-VRN-347 op= bypass= task=VRN-347") {
			sawPrompt = true
		}
		if ev.Stream == StreamStderr && ev.Kind == EventError && ev.IsError {
			sawStderrErr = true
		}
	}
	if !sawPrompt {
		t.Fatalf("did not observe stdin prompt and stripped env in stdout events: %+v", events)
	}
	if !sawStderrErr {
		t.Fatalf("did not observe stderr error event: %+v", events)
	}
}

func TestStartProcessStopKillsEntireProcessGroup(t *testing.T) {
	t.Parallel()
	workDir := t.TempDir()
	childPIDFile := filepath.Join(workDir, "child.pid")

	// Parent traps TERM and spawns a background child process in the same process group.
	// Stop must escalate to SIGKILL on -pgid and terminate BOTH parent and background child.
	script := fmt.Sprintf(`
trap '' TERM
sleep 60 &
echo $! > %q
echo "ready"
wait
`, childPIDFile)

	readyCh := make(chan struct{}, 1)
	proc, err := StartProcess(t.Context(), StartProcessOptions{
		Binary: "/bin/sh",
		Profile: RunnerProfile{
			Binary:     "/bin/sh",
			Args:       []string{"-c", script},
			Parser:     ParserText,
			PromptMode: PromptModeStdin,
		},
		WorkDir:   workDir,
		StopGrace: 120 * time.Millisecond,
		OnEvent: func(ev ParsedEvent) {
			if strings.TrimSpace(ev.RawLine) == "ready" {
				select {
				case readyCh <- struct{}{}:
				default:
				}
			}
		},
	})
	if err != nil {
		t.Fatalf("StartProcess: %v", err)
	}

	select {
	case <-readyCh:
	case <-time.After(15 * time.Second):
		_ = proc.Stop(context.Background(), 100*time.Millisecond)
		t.Fatal("timed out waiting for child ready output")
	}

	rawPID, err := os.ReadFile(childPIDFile)
	if err != nil {
		t.Fatalf("read child pid file: %v", err)
	}
	grandchildPID, err := strconv.Atoi(strings.TrimSpace(string(rawPID)))
	if err != nil || grandchildPID <= 0 {
		t.Fatalf("invalid grandchild pid %q: %v", string(rawPID), err)
	}

	if err := proc.Stop(t.Context(), 120*time.Millisecond); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	res := proc.Wait()
	if !res.Stopped {
		t.Fatalf("expected Stopped=true, got %+v", res)
	}

	// Verify grandchild process in the same process group was also terminated.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if err := syscall.Kill(grandchildPID, 0); err == syscall.ESRCH {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	_ = syscall.Kill(grandchildPID, syscall.SIGKILL)
	t.Fatalf("grandchild pid %d survived process group termination (pgid=%d)", grandchildPID, proc.PGID())
}

func TestBuildCommandArgsBuiltinPresets(t *testing.T) {
	t.Parallel()
	presets := BuiltinPresets()

	agyArgs, agyStdin := BuildCommandArgs(presets["agy"], "hello task")
	wantAgy := []string{"--dangerously-skip-permissions", "--output-format", "stream-json", "-p=hello task"}
	if !slices.Equal(agyArgs, wantAgy) || agyStdin != "" {
		t.Fatalf("agy BuildCommandArgs mismatch: args=%v stdin=%q (want args=%v stdin=\"\")", agyArgs, agyStdin, wantAgy)
	}
	if !slices.Equal(presets["agy"].Args, []string{"--dangerously-skip-permissions", "--output-format", "stream-json", "-p={{prompt}}"}) {
		t.Fatalf("BuildCommandArgs mutated agy preset args: %v", presets["agy"].Args)
	}

	claudeArgs, claudeStdin := BuildCommandArgs(presets["claude"], "hello task")
	wantClaude := []string{"--dangerously-skip-permissions", "-p", "--output-format", "stream-json", "--verbose"}
	if !slices.Equal(claudeArgs, wantClaude) || claudeStdin != "hello task" {
		t.Fatalf("claude BuildCommandArgs mismatch: args=%v stdin=%q", claudeArgs, claudeStdin)
	}
	if slices.Index(claudeArgs, "--dangerously-skip-permissions") >= slices.Index(claudeArgs, "-p") {
		t.Fatalf("claude must place --dangerously-skip-permissions before -p, got %v", claudeArgs)
	}

	custom := RunnerProfile{Args: []string{"{{prompt}}"}, PromptMode: PromptModeArg}
	customArgs, customStdin := BuildCommandArgs(custom, "hello task")
	wantCustom := []string{"hello task"}
	if !slices.Equal(customArgs, wantCustom) || customStdin != "" {
		t.Fatalf("custom profile BuildCommandArgs mismatch: args=%v stdin=%q (want args=%v stdin=\"\")", customArgs, customStdin, wantCustom)
	}

	codexArgs, codexStdin := BuildCommandArgs(presets["codex"], "hello task")
	wantCodex := []string{"--sandbox", "workspace-write", "exec", "--json", "-"}
	if !slices.Equal(codexArgs, wantCodex) || codexStdin != "hello task" {
		t.Fatalf("codex BuildCommandArgs mismatch: args=%v stdin=%q", codexArgs, codexStdin)
	}
}

func TestBuildCommandArgsPromptPlaceholderModes(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		profile   RunnerProfile
		prompt    string
		wantArgs  []string
		wantStdin string
	}{
		{
			name: "standalone placeholder",
			profile: RunnerProfile{
				Args:       []string{"--flag", "{{prompt}}"},
				PromptMode: PromptModeArg,
			},
			prompt:    "do work",
			wantArgs:  []string{"--flag", "do work"},
			wantStdin: "",
		},
		{
			name: "inline placeholder",
			profile: RunnerProfile{
				Args:       []string{"--dangerously-skip-permissions", "-p={{prompt}}"},
				PromptMode: PromptModeArg,
			},
			prompt:    "do work",
			wantArgs:  []string{"--dangerously-skip-permissions", "-p=do work"},
			wantStdin: "",
		},
		{
			name: "inline placeholder with empty prompt",
			profile: RunnerProfile{
				Args:       []string{"--dangerously-skip-permissions", "-p={{prompt}}"},
				PromptMode: PromptModeArg,
			},
			prompt:    "",
			wantArgs:  []string{"--dangerously-skip-permissions", "-p="},
			wantStdin: "",
		},
		{
			name: "arg mode without placeholder appends non-empty prompt",
			profile: RunnerProfile{
				Args:       []string{"--flag"},
				PromptMode: PromptModeArg,
			},
			prompt:    "tail prompt",
			wantArgs:  []string{"--flag", "tail prompt"},
			wantStdin: "",
		},
		{
			name: "arg mode without placeholder does not append empty prompt",
			profile: RunnerProfile{
				Args:       []string{"--flag"},
				PromptMode: PromptModeArg,
			},
			prompt:    "",
			wantArgs:  []string{"--flag"},
			wantStdin: "",
		},
		{
			name: "stdin mode keeps args untouched and forwards prompt to stdin",
			profile: RunnerProfile{
				Args:       []string{"-p={{prompt}}"},
				PromptMode: PromptModeStdin,
			},
			prompt:    "stdin payload",
			wantArgs:  []string{"-p={{prompt}}"},
			wantStdin: "stdin payload",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			gotArgs, gotStdin := BuildCommandArgs(tc.profile, tc.prompt)
			if !slices.Equal(gotArgs, tc.wantArgs) || gotStdin != tc.wantStdin {
				t.Fatalf("got args=%v stdin=%q; want args=%v stdin=%q", gotArgs, gotStdin, tc.wantArgs, tc.wantStdin)
			}
		})
	}
}

func TestBuildResumeCommandArgsBuiltinPresetsAndFallback(t *testing.T) {
	t.Parallel()
	presets := BuiltinPresets()

	agyArgs, agyStdin := BuildResumeCommandArgs(presets["agy"], "conv-agy-1", "resume task")
	wantAgy := []string{"--dangerously-skip-permissions", "--output-format", "stream-json", "--conversation", "conv-agy-1", "-p=resume task"}
	if !slices.Equal(agyArgs, wantAgy) || agyStdin != "" {
		t.Fatalf("agy resume args=%v stdin=%q; want args=%v stdin=\"\"", agyArgs, agyStdin, wantAgy)
	}
	if !slices.Equal(presets["agy"].Args, []string{"--dangerously-skip-permissions", "--output-format", "stream-json", "-p={{prompt}}"}) {
		t.Fatalf("BuildResumeCommandArgs mutated agy preset args: %v", presets["agy"].Args)
	}

	claudeArgs, claudeStdin := BuildResumeCommandArgs(presets["claude"], "sess-claude-2", "resume task")
	wantClaude := []string{"--dangerously-skip-permissions", "--resume", "sess-claude-2", "-p", "--output-format", "stream-json", "--verbose"}
	if !slices.Equal(claudeArgs, wantClaude) || claudeStdin != "resume task" {
		t.Fatalf("claude resume args=%v stdin=%q; want args=%v stdin=%q", claudeArgs, claudeStdin, wantClaude, "resume task")
	}
	if slices.Index(claudeArgs, "--dangerously-skip-permissions") >= slices.Index(claudeArgs, "-p") {
		t.Fatalf("claude resume must keep --dangerously-skip-permissions before -p: %v", claudeArgs)
	}

	codexArgs, codexStdin := BuildResumeCommandArgs(presets["codex"], "thr-codex-3", "resume task")
	wantCodex := []string{"--sandbox", "workspace-write", "exec", "resume", "--json", "thr-codex-3", "-"}
	if !slices.Equal(codexArgs, wantCodex) || codexStdin != "resume task" {
		t.Fatalf("codex resume args=%v stdin=%q; want args=%v stdin=%q", codexArgs, codexStdin, wantCodex, "resume task")
	}

	// Empty, invalid, or unsupported profiles fall back cleanly to BuildCommandArgs.
	for _, badID := range []string{"", "   ", "--flag-injection", "bad id"} {
		gotAgy, gotStdin := BuildResumeCommandArgs(presets["agy"], badID, "fresh")
		expAgy, expStdin := BuildCommandArgs(presets["agy"], "fresh")
		if !slices.Equal(gotAgy, expAgy) || gotStdin != expStdin {
			t.Fatalf("bad sessionID %q: got args=%v stdin=%q; want fallback args=%v stdin=%q", badID, gotAgy, gotStdin, expAgy, expStdin)
		}
	}
	custom := RunnerProfile{Binary: "synthetic-runner", Args: []string{"{{prompt}}"}, PromptMode: PromptModeArg}
	customArgs, customStdin := BuildResumeCommandArgs(custom, "sess-ignored", "fresh")
	if !slices.Equal(customArgs, []string{"fresh"}) || customStdin != "" {
		t.Fatalf("custom profile fallback mismatch: args=%v stdin=%q", customArgs, customStdin)
	}
	if !SupportsNativeResume(presets["agy"]) || !SupportsNativeResume(presets["claude"]) || !SupportsNativeResume(presets["codex"]) {
		t.Fatal("expected agy, claude, and codex presets to support native resume")
	}
	if SupportsNativeResume(custom) || SupportsNativeResume(RunnerProfile{Binary: "/bin/sh"}) {
		t.Fatal("expected custom profile and /bin/sh to not report native resume support")
	}
}

func TestCodexResumePreservesGlobalFlags(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		args     []string
		wantArgs []string
	}{
		{
			name:     "builtin sandbox before exec",
			args:     []string{"--sandbox", "workspace-write", "exec", "--json", "-"},
			wantArgs: []string{"--sandbox", "workspace-write", "exec", "resume", "--json", "thr-1", "-"},
		},
		{
			name:     "multiple global flags before exec",
			args:     []string{"--model", "o3", "--sandbox", "workspace-write", "exec", "--json", "-"},
			wantArgs: []string{"--model", "o3", "--sandbox", "workspace-write", "exec", "resume", "--json", "thr-1", "-"},
		},
		{
			name:     "already contains exec resume after global flags",
			args:     []string{"--sandbox", "workspace-write", "exec", "resume", "--json", "-"},
			wantArgs: []string{"--sandbox", "workspace-write", "exec", "resume", "--json", "thr-1", "-"},
		},
		{
			name:     "exec at end of args",
			args:     []string{"--sandbox", "workspace-write", "exec"},
			wantArgs: []string{"--sandbox", "workspace-write", "exec", "resume", "thr-1"},
		},
		{
			name:     "no exec subcommand prepends exec resume",
			args:     []string{"--json", "-"},
			wantArgs: []string{"exec", "resume", "--json", "thr-1", "-"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			origArgs := slices.Clone(tc.args)
			prof := RunnerProfile{Binary: "codex", Args: tc.args, PromptMode: PromptModeStdin}
			gotArgs, gotStdin := BuildResumeCommandArgs(prof, "thr-1", "continue")
			if !slices.Equal(gotArgs, tc.wantArgs) || gotStdin != "continue" {
				t.Fatalf("got args=%v stdin=%q; want args=%v stdin=%q", gotArgs, gotStdin, tc.wantArgs, "continue")
			}
			if !slices.Equal(prof.Args, origArgs) {
				t.Fatalf("BuildResumeCommandArgs mutated profile.Args: got %v, want %v", prof.Args, origArgs)
			}
		})
	}
}

func TestCodexResumeDistinguishesPromptFromSubcommand(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		args     []string
		prompt   string
		wantArgs []string
	}{
		{
			name:     "prompt equal to exec does not match exec subcommand",
			args:     []string{"{{prompt}}"},
			prompt:   "exec",
			wantArgs: []string{"exec", "resume", "thr-2", "exec"},
		},
		{
			name:     "prompt equal to resume after exec placeholder is not treated as resume subcommand",
			args:     []string{"--sandbox", "workspace-write", "exec", "{{prompt}}"},
			prompt:   "resume",
			wantArgs: []string{"--sandbox", "workspace-write", "exec", "resume", "thr-2", "resume"},
		},
		{
			name:     "appended prompt equal to resume after trailing exec is not treated as resume subcommand",
			args:     []string{"--sandbox", "workspace-write", "exec"},
			prompt:   "resume",
			wantArgs: []string{"--sandbox", "workspace-write", "exec", "resume", "thr-2", "resume"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			origArgs := slices.Clone(tc.args)
			prof := RunnerProfile{Binary: "codex", Args: tc.args, PromptMode: PromptModeArg}
			gotArgs, gotStdin := BuildResumeCommandArgs(prof, "thr-2", tc.prompt)
			if !slices.Equal(gotArgs, tc.wantArgs) || gotStdin != "" {
				t.Fatalf("got args=%v stdin=%q; want args=%v stdin=\"\"", gotArgs, gotStdin, tc.wantArgs)
			}
			if !slices.Equal(prof.Args, origArgs) {
				t.Fatalf("BuildResumeCommandArgs mutated profile.Args: got %v, want %v", prof.Args, origArgs)
			}
		})
	}
}

func TestStartProcessPassesResumeArgsToProviderBinary(t *testing.T) {
	t.Parallel()
	workDir := t.TempDir()
	fakeAgy := filepath.Join(workDir, "agy")
	script := "#!/bin/sh\nprintf '{\"type\":\"step_update\",\"conversation_id\":\"conv-live-99\",\"status\":\"%s\"}\\n' \"$*\"\n"
	if err := os.WriteFile(fakeAgy, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake agy: %v", err)
	}

	var mu sync.Mutex
	var events []ParsedEvent
	proc, err := StartProcess(t.Context(), StartProcessOptions{
		Binary: fakeAgy,
		Profile: RunnerProfile{
			Binary:     fakeAgy,
			Args:       []string{"--dangerously-skip-permissions", "--output-format", "stream-json", "-p={{prompt}}"},
			Parser:     ParserClaudeJSONL,
			PromptMode: PromptModeArg,
		},
		WorkDir:         workDir,
		Prompt:          "continue-work",
		ResumeSessionID: "conv-live-99",
		OnEvent: func(ev ParsedEvent) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("StartProcess: %v", err)
	}
	if res := proc.Wait(); res.ExitCode != 0 || res.Err != nil {
		t.Fatalf("unexpected run result: %+v", res)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(events) == 0 || events[0].SessionID != "conv-live-99" || !strings.Contains(events[0].Summary, "--conversation conv-live-99") {
		t.Fatalf("expected resumed agy invocation with --conversation conv-live-99, got events=%+v", events)
	}
}

func TestStartProcessStopNoGoroutineLeak(t *testing.T) {
	defer goleak.VerifyNone(t)

	readyCh := make(chan struct{}, 1)
	proc, err := StartProcess(t.Context(), StartProcessOptions{
		Binary: "/bin/sh",
		Profile: RunnerProfile{
			Binary:     "/bin/sh",
			Args:       []string{"-c", "echo ready; sleep 30"},
			Parser:     ParserText,
			PromptMode: PromptModeStdin,
		},
		WorkDir:   t.TempDir(),
		StopGrace: 100 * time.Millisecond,
		OnEvent: func(ev ParsedEvent) {
			if strings.TrimSpace(ev.RawLine) == "ready" {
				select {
				case readyCh <- struct{}{}:
				default:
				}
			}
		},
	})
	if err != nil {
		t.Fatalf("StartProcess: %v", err)
	}

	select {
	case <-readyCh:
	case <-time.After(15 * time.Second):
		_ = proc.Stop(context.Background(), 100*time.Millisecond)
		t.Fatal("timed out waiting for child ready output")
	}

	if err := proc.Stop(t.Context(), 100*time.Millisecond); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	res := proc.Wait()
	if !res.Stopped {
		t.Fatalf("expected Stopped=true, got %+v", res)
	}
}
