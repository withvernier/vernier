package main

import (
	"bytes"
	"context"
	"encoding/json"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestCmdCtxDoesNotImportInternalDesk(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	fset := token.NewFileSet()
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		for _, imp := range f.Imports {
			path, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				t.Fatalf("parse import in %s: %v", name, err)
			}
			if name == "runner_replay.go" && path == "vernier/internal/desk/orchestration/reports" {
				continue
			}
			if strings.Contains(path, "internal/desk") {
				t.Fatalf("cmd/vrn/%s must not import internal/desk (found %s)", name, imp.Path.Value)
			}
		}
	}
}

func TestCtxHelpShowsOperatorAndAgentHidesHook(t *testing.T) {
	var out, errOut bytes.Buffer
	if err := runWithProgram(t.Context(), "vrn", []string{"--help"}, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("vrn --help failed: %v", err)
	}
	help := out.String()
	for _, want := range []string{"setup", "init", "doctor", "status", "open", "desk", "backup", "worktree", "close", "agent"} {
		if !strings.Contains(help, want) {
			t.Fatalf("expected %q in vrn --help:\n%s", want, help)
		}
	}
	if strings.Contains(help, "\n  hook ") {
		t.Fatalf("expected hook to be hidden from vrn --help:\n%s", help)
	}
}

func TestCtxAgentAndAliasRejectOperatorCommands(t *testing.T) {
	cases := []struct {
		prog string
		args []string
	}{
		{"vrn", []string{"agent", "setup"}},
		{"vrn", []string{"agent", "setup", "--force"}},
		{"vrn", []string{"agent", "init"}},
		{"vrn", []string{"agent", "hook", "-harness", "agy", "-event", "session_start"}},
		{"vrn", []string{"agent", "desk", "status"}},
		{"vrn", []string{"agent", "backup", "verify", "/tmp"}},
		{"vrn", []string{"agent", "open", "inbox"}},
		{"vrn", []string{"agent", "status"}},
		{"vrn", []string{"agent", "worktree", "prune"}},
		{"vrn", []string{"agent", "worktree", "audit", "-prune"}},
		{"vrn-agent", []string{"setup"}},
		{"vrn-agent", []string{"init"}},
		{"vrn-agent", []string{"hook", "-harness", "agy", "-event", "session_start"}},
		{"vrn-agent", []string{"worktree", "prune"}},
		{"vrn-agent", []string{"worktree", "audit", "-prune"}},
	}

	for _, tc := range cases {
		var out, errOut bytes.Buffer
		err := runWithProgram(t.Context(), tc.prog, tc.args, strings.NewReader(""), &out, &errOut)
		if err == nil {
			t.Fatalf("%s %v: expected error, got nil (out=%q)", tc.prog, tc.args, out.String())
		}
		if !strings.Contains(err.Error(), "только оператору") {
			t.Fatalf("%s %v: expected operator-only error, got %q", tc.prog, tc.args, err.Error())
		}
	}
}

func TestCtxAgentSendsAgentActorHeaderAndStatusSendsOperatorHeader(t *testing.T) {
	var seenActors []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/revision":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte("42"))
		case "/api/state":
			seenActors = append(seenActors, r.Header.Get("X-VRN-Actor"))
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"project":"demo","data":{"rev":42,"tasks":[],"letters":[]},"merges":[],"repos":{}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	port := strings.TrimPrefix(srv.URL, "http://127.0.0.1:")

	// 1. vrn agent brief -> X-VRN-Actor: agent
	var out, errOut bytes.Buffer
	if err := runWithProgram(t.Context(), "vrn", []string{"-port", port, "agent", "brief"}, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("vrn agent brief: %v", err)
	}
	if !strings.Contains(out.String(), `"rev":42`) {
		t.Fatalf("unexpected brief output: %s", out.String())
	}

	// 2. vrn-agent alias brief -> X-VRN-Actor: agent
	out.Reset()
	if err := runWithProgram(t.Context(), "vrn-agent", []string{"-port", port, "brief"}, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("vrn-agent brief: %v", err)
	}

	// 3. vrn status -> X-VRN-Actor: operator + human-readable output
	out.Reset()
	if err := runWithProgram(t.Context(), "vrn", []string{"-port", port, "status"}, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("vrn status: %v", err)
	}
	if !strings.Contains(out.String(), "http://127.0.0.1:"+port+"/#inbox") || !strings.Contains(out.String(), "rev 42") {
		t.Fatalf("unexpected vrn status output: %s", out.String())
	}

	// 4. vrn desk status -> hits /api/revision
	out.Reset()
	if err := runWithProgram(t.Context(), "vrn", []string{"-port", port, "desk", "status"}, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("vrn desk status: %v", err)
	}
	var deskStatus struct {
		OK      bool  `json:"ok"`
		Running bool  `json:"running"`
		Rev     int64 `json:"rev"`
	}
	if err := json.Unmarshal(out.Bytes(), &deskStatus); err != nil || !deskStatus.OK || !deskStatus.Running || deskStatus.Rev != 42 {
		t.Fatalf("unexpected vrn desk status output: err=%v out=%s", err, out.String())
	}

	wantActors := []string{"agent", "agent", "operator"}
	if len(seenActors) != len(wantActors) {
		t.Fatalf("actors=%v want %v", seenActors, wantActors)
	}
	for i := range wantActors {
		if seenActors[i] != wantActors[i] {
			t.Fatalf("actor[%d]=%q want %q", i, seenActors[i], wantActors[i])
		}
	}
}

func TestCtxSetupInstallBinAndRulesNoBareCtx(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	var out, errOut bytes.Buffer
	if err := runWithProgram(t.Context(), "vrn", []string{"setup", "--install-bin"}, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("vrn setup --install-bin: %v", err)
	}
	if !strings.Contains(out.String(), `"install_bin":true`) || !strings.Contains(out.String(), `"name":"vrn"`) {
		t.Fatalf("unexpected setup --install-bin output: %s", out.String())
	}

	// Verify ~/.local/bin/vrn symlink was created.
	linkPath := filepath.Join(home, ".local", "bin", "vrn")
	if fi, err := os.Lstat(linkPath); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("expected symlink at %s, err=%v mode=%v", linkPath, err, fi)
	}

	// Verify vrn.rules contains real $HOME/.local/bin/vrn agent rule and never bare ctx.
	rulesRaw, err := os.ReadFile(filepath.Join(home, ".codex/rules/vrn.rules"))
	if err != nil {
		t.Fatal(err)
	}
	rules := string(rulesRaw)
	resolvedHome, _ := filepath.EvalSymlinks(home)
	wantLocal := filepath.ToSlash(filepath.Join(resolvedHome, ".local/bin/vrn"))
	if !strings.Contains(rules, wantLocal) || !strings.Contains(rules, `pattern=["vrn", "agent"]`) {
		t.Fatalf("vrn.rules missing real HOME/.local/bin/vrn or vrn agent rule:\n%s", rules)
	}
	if strings.Contains(rules, `pattern=["vrn"]`) {
		t.Fatalf("vrn.rules must not allow bare ctx:\n%s", rules)
	}

	// Verify SKILL.md uses canonical `vrn agent`.
	skillRaw, err := os.ReadFile(filepath.Join(home, ".codex/skills/vernier/SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(skillRaw), "vrn agent") {
		t.Fatalf("SKILL.md must reference canonical `vrn agent`")
	}
}

func TestCtxInitFiveLifecycleEventsAndDoctorChecks(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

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

	var out, errOut bytes.Buffer
	if err := runWithProgram(t.Context(), "vrn", []string{"init"}, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("vrn init: %v", err)
	}
	if err := runWithProgram(t.Context(), "vrn", []string{"setup"}, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("vrn setup: %v", err)
	}

	// Verify both .agents/hooks.json and .codex/hooks.json contain all 5 lifecycle events and no pi-go.
	for _, tc := range []struct {
		rel           string
		harness       string
		beforeTurnKey string
	}{
		{".agents/hooks.json", "agy", "PreInvocation"},
		{".codex/hooks.json", "codex", "UserPromptSubmit"},
	} {
		raw, err := os.ReadFile(filepath.Join(repo, tc.rel))
		if err != nil {
			t.Fatalf("read %s: %v", tc.rel, err)
		}
		text := string(raw)
		if strings.Contains(strings.ToLower(text), "pi-go") {
			t.Fatalf("%s must not mention pi-go: %s", tc.rel, text)
		}
		for _, want := range []string{
			"SessionStart", tc.beforeTurnKey, "PreToolUse", "PostToolUse", "Stop",
			"vrn hook --harness " + tc.harness + " --event session_start",
			"vrn hook --harness " + tc.harness + " --event before_turn",
			"vrn hook --harness " + tc.harness + " --event pre_tool",
			"vrn hook --harness " + tc.harness + " --event post_tool",
			"vrn hook --harness " + tc.harness + " --event stop",
		} {
			if !strings.Contains(text, want) {
				t.Fatalf("%s missing %q:\n%s", tc.rel, want, text)
			}
		}
	}

	// Verify vrn doctor reports hooks ok, full_lifecycle, cli_path, and rejects bare ctx allow rule.
	out.Reset()
	if err := runWithProgram(t.Context(), "vrn", []string{"-port", "1", "doctor"}, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("vrn doctor: %v", err)
	}
	if !strings.Contains(out.String(), `"full_lifecycle":true`) || !strings.Contains(out.String(), `"allows_bare_ctx":false`) || !strings.Contains(out.String(), `"cli_path"`) {
		t.Fatalf("unexpected doctor output: %s", out.String())
	}

	// Inject bare `prefix_rule(pattern=["vrn"], decision="allow")` -> doctor MUST fail codex_rules with allows_bare_ctx.
	rulesPath := filepath.Join(home, ".codex/rules/vrn.rules")
	origRules, _ := os.ReadFile(rulesPath)
	badRules := append(origRules, []byte("\nprefix_rule(pattern=[\"vrn\"], decision=\"allow\")\n")...)
	if err := os.WriteFile(rulesPath, badRules, 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := runWithProgram(t.Context(), "vrn", []string{"-port", "1", "doctor"}, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("vrn doctor with bare ctx rule: %v", err)
	}
	if !strings.Contains(out.String(), `"allows_bare_ctx":true`) || !strings.Contains(out.String(), `"status":"allows_bare_ctx"`) {
		t.Fatalf("doctor must flag allows_bare_ctx=true, got: %s", out.String())
	}

	// Truncate .codex/hooks.json to SessionStart only -> doctor MUST flag incomplete_lifecycle.
	if err := os.WriteFile(filepath.Join(repo, ".codex/hooks.json"), []byte(`{"hooks":{"SessionStart":[{"matcher":"","hooks":[{"type":"command","command":"vrn hook --harness codex --event session_start"}]}]}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := runWithProgram(t.Context(), "vrn", []string{"-port", "1", "doctor"}, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("vrn doctor with incomplete hooks: %v", err)
	}
	if !strings.Contains(out.String(), `"status":"incomplete_lifecycle"`) {
		t.Fatalf("doctor must flag incomplete_lifecycle, got: %s", out.String())
	}
}

func TestCtxInitPrunesLegacyBriefHookAndPreservesUserHooks(t *testing.T) {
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

	legacy := `{
  "hooks": {
    "SessionStart": [
      {"matcher": "", "hooks": [{"type": "command", "command": "vrn-agent brief"}]},
      {"matcher": "", "hooks": [{"type": "command", "command": "echo keep-user-hook"}]}
    ]
  }
}
`
	for _, rel := range []string{".agents/hooks.json", ".codex/hooks.json"} {
		full := filepath.Join(repo, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(legacy), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	var out, errOut bytes.Buffer
	if err := runWithProgram(t.Context(), "vrn", []string{"init"}, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("vrn init: %v", err)
	}

	for _, rel := range []string{".agents/hooks.json", ".codex/hooks.json"} {
		raw, err := os.ReadFile(filepath.Join(repo, rel))
		if err != nil {
			t.Fatal(err)
		}
		text := string(raw)
		if strings.Contains(text, "vrn-agent brief") {
			t.Fatalf("%s still contains legacy vrn-agent brief:\n%s", rel, text)
		}
		if !strings.Contains(text, "echo keep-user-hook") || !strings.Contains(text, "--event session_start") || !strings.Contains(text, "--event stop") {
			t.Fatalf("%s missing user hook or lifecycle hooks:\n%s", rel, text)
		}
	}

	// Second run must be idempotent (unchanged).
	out.Reset()
	if err := runWithProgram(t.Context(), "vrn", []string{"init"}, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("second vrn init: %v", err)
	}
	if !strings.Contains(out.String(), `"path":".agents/hooks.json","action":"unchanged"`) ||
		!strings.Contains(out.String(), `"path":".codex/hooks.json","action":"unchanged"`) {
		t.Fatalf("expected second vrn init unchanged, got: %s", out.String())
	}
}

func TestCtxCloseOperatorCommandAndSetupDiff(t *testing.T) {
	// 1. vrn close delegates to RunOperatorClose with X-VRN-Actor: operator.
	var gotActor string
	var gotPayload map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/state":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"project": "demo",
				"data": map[string]any{
					"rev": 7,
					"tasks": []map[string]any{
						{"id": "uuid-162", "number": 162, "title": "Dup"},
						{"id": "uuid-216", "number": 216, "title": "Main"},
					},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/action":
			gotActor = r.Header.Get("X-VRN-Actor")
			_ = json.NewDecoder(r.Body).Decode(&gotPayload)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	port := strings.TrimPrefix(srv.URL, "http://127.0.0.1:")

	var out, errOut bytes.Buffer
	if err := runWithProgram(t.Context(), "vrn", []string{
		"-port", port, "close", "-status", "superseded", "-by", "VRN-216", "-reason", "Объединено", "VRN-162",
	}, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("vrn close failed: %v", err)
	}
	if gotActor != "operator" {
		t.Fatalf("expected X-VRN-Actor=operator, got %q", gotActor)
	}
	if gotPayload["action"] != "close_task" || gotPayload["task"] != "uuid-162" ||
		gotPayload["status"] != "superseded" || gotPayload["superseded_by"] != "VRN-216" || gotPayload["reason"] != "Объединено" {
		t.Fatalf("unexpected close_task payload: %+v", gotPayload)
	}
	if !strings.Contains(out.String(), `"ok":true`) || !strings.Contains(out.String(), `"VRN-162"`) {
		t.Fatalf("unexpected vrn close output: %s", out.String())
	}

	// 2. vrn setup --diff includes diff preview for locally edited SKILL.md without overwriting it.
	home := t.TempDir()
	t.Setenv("HOME", home)
	out.Reset()
	if err := runWithProgram(t.Context(), "vrn", []string{"setup"}, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("initial vrn setup failed: %v", err)
	}
	agySkill := filepath.Join(home, ".gemini/config/skills/vernier/SKILL.md")
	edited := "# local override line\n"
	if err := os.WriteFile(agySkill, []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := runWithProgram(t.Context(), "vrn", []string{"setup", "--diff"}, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("vrn setup --diff failed: %v", err)
	}
	if !strings.Contains(out.String(), `"diff":true`) ||
		!strings.Contains(out.String(), `"local_conflict":true`) ||
		!strings.Contains(out.String(), "-# local override line") {
		t.Fatalf("expected diff preview in vrn setup --diff output, got: %s", out.String())
	}
	if got, _ := os.ReadFile(agySkill); string(got) != edited {
		t.Fatalf("vrn setup --diff must not overwrite local edit")
	}
}

func TestCtxErgonomicsOpenVersionCompletionAndEnvPort(t *testing.T) {
	// 1. Extended `vrn open` targets: mail, day, activity, VRN-N, task-N, review-N, msg-N.
	openCases := []struct {
		target string
		want   string
	}{
		{"mail", "http://127.0.0.1:8795/#mail"},
		{"day", "http://127.0.0.1:8795/#day"},
		{"activity", "http://127.0.0.1:8795/#tasks/activity"},
		{"VRN-267", "http://127.0.0.1:8795/#task-267"},
		{"vrn-42", "http://127.0.0.1:8795/#task-42"},
		{"review-397", "http://127.0.0.1:8795/#review-397"},
		{"msg-328", "http://127.0.0.1:8795/#msg-328"},
	}
	for _, tc := range openCases {
		var out, errOut bytes.Buffer
		if err := runWithProgram(t.Context(), "vrn", []string{"-port", "8795", "open", tc.target, "--print"}, strings.NewReader(""), &out, &errOut); err != nil {
			t.Fatalf("vrn open %s --print failed: %v", tc.target, err)
		}
		if got := strings.TrimSpace(out.String()); got != tc.want {
			t.Fatalf("vrn open %s: got %q, want %q", tc.target, got, tc.want)
		}
	}

	// 2. `vrn --version`, `vrn -V`, `vrn version`, and `vrn version --json`.
	for _, args := range [][]string{{"--version"}, {"-V"}, {"version"}} {
		var out, errOut bytes.Buffer
		if err := runWithProgram(t.Context(), "vrn", args, strings.NewReader(""), &out, &errOut); err != nil {
			t.Fatalf("vrn %v failed: %v", args, err)
		}
		if !strings.HasPrefix(out.String(), "vrn ") || !strings.Contains(out.String(), "go") {
			t.Fatalf("vrn %v unexpected output: %q", args, out.String())
		}
	}
	var verJSON, errOut bytes.Buffer
	if err := runWithProgram(t.Context(), "vrn", []string{"version", "--json"}, strings.NewReader(""), &verJSON, &errOut); err != nil {
		t.Fatalf("vrn version --json failed: %v", err)
	}
	var info buildInfo
	if err := json.Unmarshal(verJSON.Bytes(), &info); err != nil {
		t.Fatalf("decode version json: %v (raw=%s)", err, verJSON.String())
	}
	if info.Version == "" || info.GoVersion == "" || info.OS == "" || info.Arch == "" {
		t.Fatalf("incomplete version info: %+v", info)
	}

	// 3. `vrn completion bash|zsh|fish` and invalid shell rejection.
	for _, tc := range []struct {
		shell string
		want  string
	}{
		{"bash", "_vrn_completions"},
		{"zsh", "#compdef vrn"},
		{"fish", "complete -c vrn"},
	} {
		var out bytes.Buffer
		if err := runWithProgram(t.Context(), "vrn", []string{"completion", tc.shell}, strings.NewReader(""), &out, &errOut); err != nil {
			t.Fatalf("vrn completion %s failed: %v", tc.shell, err)
		}
		if !strings.Contains(out.String(), tc.want) || !strings.Contains(out.String(), "brief") {
			t.Fatalf("vrn completion %s missing expected content:\n%s", tc.shell, out.String())
		}
	}
	var badShellOut bytes.Buffer
	if err := runWithProgram(t.Context(), "vrn", []string{"completion", "tcsh"}, strings.NewReader(""), &badShellOut, &errOut); err == nil {
		t.Fatal("expected error for unsupported completion shell")
	}

	// 4. VRN_PORT applies to both `vrn` and `vrn agent`, and explicit --port overrides VRN_PORT.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/state" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"project":"env-demo","data":{"rev":77,"tasks":[],"letters":[]},"merges":[],"repos":{}}`))
	}))
	defer srv.Close()
	port := strings.TrimPrefix(srv.URL, "http://127.0.0.1:")
	t.Setenv("VRN_PORT", port)

	var statusOut bytes.Buffer
	if err := runWithProgram(t.Context(), "vrn", []string{"status"}, strings.NewReader(""), &statusOut, &errOut); err != nil {
		t.Fatalf("vrn status with VRN_PORT failed: %v", err)
	}
	if !strings.Contains(statusOut.String(), "rev 77") || !strings.Contains(statusOut.String(), "127.0.0.1:"+port) {
		t.Fatalf("unexpected vrn status with VRN_PORT:\n%s", statusOut.String())
	}

	var agentOut bytes.Buffer
	if err := runWithProgram(t.Context(), "vrn", []string{"agent", "--pretty", "brief"}, strings.NewReader(""), &agentOut, &errOut); err != nil {
		t.Fatalf("vrn agent --pretty brief with VRN_PORT failed: %v", err)
	}
	if !strings.Contains(agentOut.String(), "\n  \"rev\": 77") {
		t.Fatalf("expected pretty JSON rev 77 via VRN_PORT:\n%s", agentOut.String())
	}

	// Explicit --port overrides VRN_PORT.
	var openOverride bytes.Buffer
	if err := runWithProgram(t.Context(), "vrn", []string{"--port", "8791", "open", "inbox", "--print"}, strings.NewReader(""), &openOverride, &errOut); err != nil {
		t.Fatalf("vrn --port 8791 open failed: %v", err)
	}
	if got := strings.TrimSpace(openOverride.String()); got != "http://127.0.0.1:8791/#inbox" {
		t.Fatalf("explicit --port must override VRN_PORT, got %q", got)
	}
}

func TestCtxPassthroughHelpTypoAndCloseBoundary(t *testing.T) {
	// 1. Passthrough operator commands return exit 0 help on -h / --help.
	for _, cmd := range []string{"desk", "backup", "worktree", "init", "doctor"} {
		for _, flag := range []string{"-h", "--help"} {
			var out, errOut bytes.Buffer
			if err := runWithProgram(t.Context(), "vrn", []string{cmd, flag}, strings.NewReader(""), &out, &errOut); err != nil {
				t.Fatalf("ctx %s %s failed: %v", cmd, flag, err)
			}
			if !strings.Contains(out.String(), "Использование:") {
				t.Fatalf("ctx %s %s unexpected help:\n%s", cmd, flag, out.String())
			}
		}
	}

	// 2. Typo on root `vrn` command suggests the closest visible command (never hidden hook).
	var out, errOut bytes.Buffer
	err := runWithProgram(t.Context(), "vrn", []string{"statu"}, strings.NewReader(""), &out, &errOut)
	if err == nil || !strings.Contains(err.Error(), `"status"`) {
		t.Fatalf("expected typo suggestion for statu -> status, got %v", err)
	}
	err = runWithProgram(t.Context(), "vrn", []string{"hoo"}, strings.NewReader(""), &out, &errOut)
	if err == nil || strings.Contains(err.Error(), `"hook"`) {
		t.Fatalf("hidden hook must not be suggested, got %v", err)
	}

	// 3. `vrn agent close` and `vrn-agent close` give explicit operator-only refusal.
	for _, tc := range []struct {
		prog string
		args []string
	}{
		{"vrn", []string{"agent", "close", "VRN-1"}},
		{"vrn-agent", []string{"close", "VRN-1"}},
	} {
		out.Reset()
		err := runWithProgram(t.Context(), tc.prog, tc.args, strings.NewReader(""), &out, &errOut)
		if err == nil || !strings.Contains(err.Error(), "только оператору") || !strings.Contains(err.Error(), "vrn close") {
			t.Fatalf("%s %v: expected operator-only refusal for close, got %v", tc.prog, tc.args, err)
		}
	}
}
