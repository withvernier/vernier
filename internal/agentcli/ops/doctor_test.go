package ops_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"vernier/internal/agentcli/ops"
)

type gardenReportJSON struct {
	OK                     bool                       `json:"ok"`
	UnarchivedChanges      []string                   `json:"unarchived_changes"`
	UnarchivedChangesCount int                        `json:"unarchived_changes_count"`
	ProposedADRs           []string                   `json:"proposed_adrs"`
	ProposedADRsCount      int                        `json:"proposed_adrs_count"`
	UnmappedPackages       []string                   `json:"unmapped_packages"`
	UnmappedPackagesCount  int                        `json:"unmapped_packages_count"`
	NeedsArchiving         bool                       `json:"needs_archiving"`
	Recommendations        []ops.GardenRecommendation `json:"recommendations"`
	Warnings               []string                   `json:"warnings"`
}

func writeTestFile(t *testing.T, root, rel, content string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestDoctorGardenCleanAndNeedsArchiving(t *testing.T) {
	repo := t.TempDir()
	writeTestFile(t, repo, "openspec/changes/pending-change/proposal.md", "# pending\n")
	writeTestFile(t, repo, "docs/adr/ADR-0001-core.md", "---\nstatus: accepted\naffects_c4: [core]\ncapabilities: [mail]\n---\n# ADR-0001: Core\n")
	writeTestFile(t, repo, "openspec/architecture.yaml", `system: {id: demo, name: Demo}
components:
  - id: core
    name: Core
    container: server
    code: [internal/core]
    capabilities: [mail]
`)
	writeTestFile(t, repo, "internal/core/core.go", "package core\n")

	// With unarchived changes only: ok=true, needs_archiving=true, warning emitted.
	res, ok := ops.CheckGarden(repo)
	if !ok {
		t.Fatalf("expected ok=true when only unarchived changes remain, got %+v", res)
	}
	raw, err := json.Marshal(res)
	if err != nil {
		t.Fatal(err)
	}
	var g gardenReportJSON
	if err := json.Unmarshal(raw, &g); err != nil {
		t.Fatal(err)
	}
	if !g.OK || !g.NeedsArchiving || g.UnarchivedChangesCount != 1 || len(g.ProposedADRs) != 0 || len(g.UnmappedPackages) != 0 || len(g.Warnings) != 1 {
		t.Fatalf("unexpected garden state with unarchived change: %+v", g)
	}

	// After archiving all changes: ok=true, needs_archiving=false, warnings empty.
	if err := os.RemoveAll(filepath.Join(repo, "openspec/changes/pending-change")); err != nil {
		t.Fatal(err)
	}
	res2, ok2 := ops.CheckGarden(repo)
	if !ok2 {
		t.Fatalf("expected ok=true for completely clean garden, got %+v", res2)
	}
	raw2, err := json.Marshal(res2)
	if err != nil {
		t.Fatal(err)
	}
	var g2 gardenReportJSON
	if err := json.Unmarshal(raw2, &g2); err != nil {
		t.Fatal(err)
	}
	if !g2.OK || g2.NeedsArchiving || g2.UnarchivedChangesCount != 0 || len(g2.Warnings) != 0 {
		t.Fatalf("unexpected clean garden state: %+v", g2)
	}
}

func TestDoctorHookLifecycleWithLegacyEntries(t *testing.T) {
	repo := t.TempDir()
	const group = `{"SessionStart":[{"type":"command","command":"vrn hook --harness agy --event session_start"}]}`
	for _, tc := range []struct {
		path, doc, status, missing string
	}{
		{".agents/hooks.json", `"vernier":` + group, "incomplete_lifecycle", "PreInvocation"},
		{".codex/hooks.json", `"hooks":` + strings.Replace(group, "agy", "codex", 1), "incomplete_lifecycle", "UserPromptSubmit"},
		{".agents/hooks.json", `"hooks":` + group, "legacy_schema", ""},
		{".agents/hooks.json", `"vernier":{}`, "missing_vrn_hook", ""},
		{".agents/hooks.json", `"hooks":{}`, "legacy_hooks", ""},
		{".codex/hooks.json", `"hooks":{}`, "legacy_hooks", ""},
	} {
		t.Run(tc.path+"/"+tc.status, func(t *testing.T) {
			writeTestFile(t, repo, tc.path, `{"ctx-next":{},`+tc.doc+`}`)
			rep, ok := ops.InspectHookFile(repo, tc.path)
			if ok || rep["ok"] != false || rep["status"] != tc.status {
				t.Fatalf("unexpected hook diagnostics: %+v", rep)
			}
			legacy, _ := rep["legacy_hooks"].([]string)
			if rep["hint"] != ops.LegacyHooksRemediationHint || !slices.Equal(legacy, []string{"ctx-next"}) {
				t.Fatalf("missing legacy diagnostics: %+v", rep)
			}
			if tc.missing == "" {
				if rep["schema"] != nil || rep["events"] != nil {
					t.Fatalf("reported a lifecycle without commands: %+v", rep)
				}
				return
			}
			want := []string{tc.missing, "PreToolUse", "PostToolUse", "Stop"}
			missing, _ := rep["missing_events"].([]string)
			if !slices.Equal(missing, want) || rep["full_lifecycle"] != nil {
				t.Fatalf("wrong lifecycle fields: %+v", rep)
			}
			if tc.path == ".agents/hooks.json" && rep["schema"] != "agy_native" || tc.path == ".codex/hooks.json" && rep["schema"] != nil {
				t.Fatalf("wrong hook schema: %+v", rep)
			}
		})
	}
}

func TestDoctorDetectsLegacyCtxHooksAndPassesAfterInit(t *testing.T) {
	repo := initTestGitRepoBranch(t, "main")
	if _, err := runInit(t.Context(), repo, false, false, true); err != nil {
		t.Fatalf("initial runInit failed: %v", err)
	}

	// 1. Inject legacy top-level "ctx-next" key alongside valid "vernier" in .agents/hooks.json.
	agyPath := filepath.Join(repo, ".agents/hooks.json")
	agyRaw, err := os.ReadFile(agyPath)
	if err != nil {
		t.Fatal(err)
	}
	var agyDoc map[string]any
	if err := json.Unmarshal(agyRaw, &agyDoc); err != nil {
		t.Fatal(err)
	}
	agyDoc["ctx-next"] = map[string]any{
		"SessionStart": []any{map[string]any{"type": "command", "command": "ctx hook --harness agy --event session_start"}},
	}
	agyDoc["custom-user"] = map[string]any{
		"Stop": []any{map[string]any{"type": "command", "command": "echo keep-doctor-test"}},
	}
	agyDirty, _ := json.MarshalIndent(agyDoc, "", "  ")
	if err := os.WriteFile(agyPath, agyDirty, 0o644); err != nil {
		t.Fatal(err)
	}

	// 2. Inject legacy `ctx hook` command alongside valid `vrn hook` entries in .codex/hooks.json.
	codexPath := filepath.Join(repo, ".codex/hooks.json")
	codexRaw, err := os.ReadFile(codexPath)
	if err != nil {
		t.Fatal(err)
	}
	var codexDoc map[string]any
	if err := json.Unmarshal(codexRaw, &codexDoc); err != nil {
		t.Fatal(err)
	}
	hooksMap := codexDoc["hooks"].(map[string]any)
	hooksMap["SessionStart"] = append(hooksMap["SessionStart"].([]any), map[string]any{
		"matcher": "",
		"hooks":   []any{map[string]any{"type": "command", "command": "ctx hook --harness codex --event session_start"}},
	})
	codexDirty, _ := json.MarshalIndent(codexDoc, "", "  ")
	if err := os.WriteFile(codexPath, codexDirty, 0o644); err != nil {
		t.Fatal(err)
	}

	// 3. Doctor must detect legacy hooks in both files, report legacy_hooks and hint `vrn init --git-hooks`, and mark ok=false.
	hooksRep, hooksOK := ops.CheckHooks(repo)
	if hooksOK {
		t.Fatalf("expected ops.CheckHooks ok=false with legacy hooks, got %+v", hooksRep)
	}
	filesObj := hooksRep["files"].(object)
	agyRep := filesObj["agy"].(object)
	codexRep := filesObj["codex"].(object)

	if agyRep["ok"] != false || agyRep["status"] != "legacy_hooks" {
		t.Fatalf("expected agy legacy_hooks failure, got %+v", agyRep)
	}
	agyLegacy, _ := agyRep["legacy_hooks"].([]string)
	if !slices.Contains(agyLegacy, "ctx-next") || !slices.Contains(agyLegacy, "ctx hook --harness agy --event session_start") {
		t.Fatalf("expected agy legacy_hooks to include ctx-next and ctx hook, got %v", agyLegacy)
	}
	if hint, _ := agyRep["hint"].(string); !strings.Contains(hint, "vrn init --git-hooks") {
		t.Fatalf("expected agy remediation hint with vrn init --git-hooks, got %q", hint)
	}

	if codexRep["ok"] != false || codexRep["status"] != "legacy_hooks" {
		t.Fatalf("expected codex legacy_hooks failure, got %+v", codexRep)
	}
	codexLegacy, _ := codexRep["legacy_hooks"].([]string)
	if !slices.Contains(codexLegacy, "ctx hook --harness codex --event session_start") {
		t.Fatalf("expected codex legacy_hooks to include ctx hook, got %v", codexLegacy)
	}
	if hint, _ := codexRep["hint"].(string); !strings.Contains(hint, "vrn init --git-hooks") {
		t.Fatalf("expected codex remediation hint with vrn init --git-hooks, got %q", hint)
	}

	// 4. Running `vrn init --git-hooks` cleans legacy hooks while preserving custom-user, and doctor passes!
	if _, err := runInit(t.Context(), repo, false, false, true); err != nil {
		t.Fatalf("remediation runInit failed: %v", err)
	}
	cleanRep, cleanOK := ops.CheckHooks(repo)
	if !cleanOK {
		t.Fatalf("expected ops.CheckHooks ok=true after remediation init, got %+v", cleanRep)
	}
	afterAgy, _ := os.ReadFile(agyPath)
	if !strings.Contains(string(afterAgy), "echo keep-doctor-test") {
		t.Fatalf("remediation init must preserve custom-user hook: %s", afterAgy)
	}
}

func TestDoctorBinaryFreshnessCoversDeskAndWebSrc(t *testing.T) {
	repo := t.TempDir()
	deskSrc := filepath.Join(repo, "cmd", "vrn-desk", "main.go")
	webSrc := filepath.Join(repo, "web", "src", "App.tsx")
	writeTestFile(t, repo, "cmd/vrn-desk/main.go", "package main\n")
	writeTestFile(t, repo, "web/src/App.tsx", "export const App = () => null;\n")

	binPath := filepath.Join(t.TempDir(), "vrn-desk")
	if err := os.WriteFile(binPath, []byte("bin"), 0o755); err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC().Truncate(time.Second)
	older := now.Add(-10 * time.Minute)
	newer := now.Add(10 * time.Minute)
	if err := os.Chtimes(binPath, now, now); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(deskSrc, older, older); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(webSrc, older, older); err != nil {
		t.Fatal(err)
	}

	freshRes, freshOK := ops.CheckBinaryFreshness(t.Context(), repo, false, binPath)
	if !freshOK || freshRes["stale"] != false || freshRes["status"] != "fresh" {
		t.Fatalf("expected fresh binary when cmd/vrn-desk and web/src are older, got ok=%v res=%+v", freshOK, freshRes)
	}

	if err := os.Chtimes(deskSrc, newer, newer); err != nil {
		t.Fatal(err)
	}
	deskRes, deskOK := ops.CheckBinaryFreshness(t.Context(), repo, false, binPath)
	if deskOK || deskRes["stale"] != true || deskRes["newest_source"] != "cmd/vrn-desk/main.go" {
		t.Fatalf("expected stale binary for newer cmd/vrn-desk/main.go, got ok=%v res=%+v", deskOK, deskRes)
	}

	if err := os.Chtimes(deskSrc, older, older); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(webSrc, newer, newer); err != nil {
		t.Fatal(err)
	}
	webRes, webOK := ops.CheckBinaryFreshness(t.Context(), repo, false, binPath)
	if webOK || webRes["stale"] != true || webRes["newest_source"] != "web/src/App.tsx" {
		t.Fatalf("expected stale binary for newer web/src/App.tsx, got ok=%v res=%+v", webOK, webRes)
	}
}

func writePrivateDoctorConfig(t *testing.T, content string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "runtime.yaml")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestDoctorCheckConfigEnvUnknownDeprecatedAndInvalid(t *testing.T) {
	validCfg := writePrivateDoctorConfig(t, "logging:\n  level: info\n")

	// 1. Clean environment with valid IPC and CLI VRN_* keys reports status=ok without warnings.
	cleanEnv := []string{
		"PATH=/usr/bin",
		"VRN_PORT=8791",
		"VRN_DISPATCH_ID=disp-1",
		"VRN_AGENT_STATE_DIR=/tmp/state",
		"VRN_REPO=vernier",
		"VRN_PROFILE=local",
		"VRN_LOG_LEVEL=debug",
	}
	cleanRes, cleanOK := ops.CheckConfigEnv(validCfg, cleanEnv)
	if !cleanOK || cleanRes["ok"] != true || cleanRes["status"] != "ok" || cleanRes["warning"] != false {
		t.Fatalf("expected clean config check ok, got ok=%v res=%+v", cleanOK, cleanRes)
	}
	if cleanRes["unknown_count"] != 0 || cleanRes["deprecated_count"] != 0 {
		t.Fatalf("expected zero unknown/deprecated counts, got %+v", cleanRes)
	}

	// 2. Unknown and deprecated VRN_* emit status=warning without leaking secret values.
	warnEnv := []string{
		"VRN_UNKNOWN_TYPO=1",
		"VRN_EMBED_KEY=sk-doctor-secret-leak-check",
		"DATABASE_URL=postgres://user:pg-doctor-secret@db.local:5432/vrn",
	}
	warnRes, warnOK := ops.CheckConfigEnv(validCfg, warnEnv)
	if !warnOK || warnRes["status"] != "warning" || warnRes["warning"] != true {
		t.Fatalf("expected warning status for unknown/deprecated env, got ok=%v res=%+v", warnOK, warnRes)
	}
	rawWarn, err := json.Marshal(warnRes)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawWarn), "sk-doctor-secret-leak-check") || strings.Contains(string(rawWarn), "pg-doctor-secret") {
		t.Fatalf("doctor config check leaked secret values: %s", rawWarn)
	}
	unknown, _ := warnRes["unknown_env"].([]string)
	if !slices.Equal(unknown, []string{"VRN_UNKNOWN_TYPO"}) {
		t.Fatalf("unexpected unknown_env: %+v", warnRes["unknown_env"])
	}
	if warnRes["deprecated_count"] != 2 {
		t.Fatalf("expected deprecated_count=2 (DATABASE_URL, VRN_EMBED_KEY), got %+v", warnRes)
	}

	// 3. Invalid runtime.yaml fails closed (ok=false, status=error).
	invalidCfg := writePrivateDoctorConfig(t, "not_a_known_field: 123\n")
	errRes, errOK := ops.CheckConfigEnv(invalidCfg, cleanEnv)
	if errOK || errRes["ok"] != false || errRes["status"] != "error" || errRes["config_valid"] != false {
		t.Fatalf("expected error status for invalid config, got ok=%v res=%+v", errOK, errRes)
	}
	if hint, _ := errRes["hint"].(string); !strings.Contains(hint, "vrn config validate") {
		t.Fatalf("expected hint with vrn config validate, got %q", hint)
	}
}

func TestDoctorReportIncludesConfigCheck(t *testing.T) {
	invalidCfg := writePrivateDoctorConfig(t, "logging:\n  level: bogus_level\n")
	report := ops.Doctor(t.Context(), func(_ context.Context) (object, bool) {
		return object{"ok": true}, true
	}, ops.DoctorOptions{
		WorkDir:    t.TempDir(),
		HomeDir:    t.TempDir(),
		ConfigPath: invalidCfg,
		Environ:    []string{"VRN_UNKNOWN_DOCTOR_VAR=1"},
		HookProbe:  func(_ context.Context) error { return nil },
	})
	checks, _ := report["checks"].(object)
	cfgCheck, exists := checks["config"].(object)
	if !exists {
		t.Fatalf("expected checks.config in doctor report, got keys=%v", checks)
	}
	if report["ok"] != false || cfgCheck["ok"] != false || cfgCheck["status"] != "error" {
		t.Fatalf("expected invalid config to fail doctor report: ok=%v config=%+v", report["ok"], cfgCheck)
	}
	unknown, _ := cfgCheck["unknown_env"].([]string)
	if !slices.Equal(unknown, []string{"VRN_UNKNOWN_DOCTOR_VAR"}) {
		t.Fatalf("expected unknown_env in checks.config, got %+v", cfgCheck)
	}
}

func TestDoctorParallelPerCheckTimeoutsIsolateHookLatency(t *testing.T) {
	hookStarted := make(chan struct{})
	deskRelease := make(chan struct{})

	report := ops.Doctor(t.Context(), func(ctx context.Context) (object, bool) {
		select {
		case <-hookStarted:
		case <-ctx.Done():
			return object{"ok": false, "error": ctx.Err().Error()}, false
		}
		close(deskRelease)
		return object{"ok": true}, true
	}, ops.DoctorOptions{
		WorkDir: t.TempDir(),
		HomeDir: t.TempDir(),
		HookProbe: func(ctx context.Context) error {
			close(hookStarted)
			if dl, ok := ctx.Deadline(); !ok || time.Until(dl) <= 0 {
				t.Errorf("expected fresh positive deadline for hook_latency check")
			}
			select {
			case <-deskRelease:
			case <-ctx.Done():
				return ctx.Err()
			}
			return nil
		},
	})

	checks, _ := report["checks"].(object)
	deskCheck, _ := checks["desk"].(object)
	latencyCheck, _ := checks["hook_latency"].(object)
	if deskCheck["ok"] != true {
		t.Fatalf("expected desk check ok=true when running concurrently with hook_latency, got %+v", deskCheck)
	}
	if latencyCheck["ok"] != true {
		t.Fatalf("expected hook_latency ok=true with isolated per-check timeout, got %+v", latencyCheck)
	}
}
