package agentcli

import (
	"bytes"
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

func TestDoctorGardenFreshnessReport(t *testing.T) {
	repo := t.TempDir()

	// Changes: two active changes, one archived (must be ignored), one hidden dir (must be ignored).
	writeTestFile(t, repo, "openspec/changes/beta-fix/proposal.md", "# beta\n")
	writeTestFile(t, repo, "openspec/changes/alpha-feature/proposal.md", "# alpha\n")
	writeTestFile(t, repo, "openspec/changes/archive/old-change/proposal.md", "# old\n")
	writeTestFile(t, repo, "openspec/changes/.hidden/proposal.md", "# hidden\n")

	// ADRs: one accepted, two proposed, plus README.md.
	writeTestFile(t, repo, "docs/adr/README.md", "# ADRs\n")
	writeTestFile(t, repo, "docs/adr/ADR-0001-core.md", "---\nstatus: accepted\naffects_c4: [core]\ncapabilities: [mail]\n---\n# ADR-0001: Core\n")
	writeTestFile(t, repo, "docs/adr/ADR-0002-draft.md", "---\nstatus: proposed\naffects_c4: [core]\ncapabilities: [mail]\n---\n# ADR-0002: Draft\n")
	writeTestFile(t, repo, "docs/adr/ADR-0003-next.md", "---\r\nstatus: proposed\r\naffects_c4: [core]\r\ncapabilities: [mail]\r\n---\r\n# ADR-0003: Next\r\n")

	// Architecture mapping covers internal/mapped (dir) and internal/sub (via file inside dir),
	// leaving internal/orphan and internal/untracked unmapped.
	writeTestFile(t, repo, "openspec/architecture.yaml", `system: {id: demo, name: Demo}
components:
  - id: core
    name: Core
    container: server
    code: [internal/mapped, internal/sub/schema.sql]
    capabilities: [mail]
`)
	writeTestFile(t, repo, "internal/mapped/a.go", "package mapped\n")
	writeTestFile(t, repo, "internal/sub/schema.sql", "-- sql\n")
	writeTestFile(t, repo, "internal/orphan/o.go", "package orphan\n")
	writeTestFile(t, repo, "internal/untracked/u.go", "package untracked\n")
	writeTestFile(t, repo, "internal/.cache/x.go", "package cache\n")

	t.Chdir(repo)

	// 1. Default doctor (without -garden) must omit checks.garden.
	var plainOut bytes.Buffer
	if err := RunOperatorDoctor(t.Context(), 1, nil, &plainOut); err != nil {
		t.Fatalf("plain doctor failed: %v", err)
	}
	var plainRep struct {
		Checks map[string]any `json:"checks"`
	}
	if err := json.Unmarshal(plainOut.Bytes(), &plainRep); err != nil {
		t.Fatalf("invalid plain doctor json: %v", err)
	}
	if _, exists := plainRep.Checks["garden"]; exists {
		t.Fatalf("garden section must be omitted without -garden flag, got %+v", plainRep.Checks["garden"])
	}

	// 2. Operator `vrn doctor -garden` returns structured checks.garden report.
	for _, flagArg := range []string{"-garden", "--garden"} {
		var out bytes.Buffer
		if err := RunOperatorDoctor(t.Context(), 1, []string{flagArg}, &out); err != nil {
			t.Fatalf("doctor %s failed: %v", flagArg, err)
		}
		var rep struct {
			OK     bool `json:"ok"`
			Checks struct {
				Garden *gardenReportJSON `json:"garden"`
			} `json:"checks"`
		}
		if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
			t.Fatalf("invalid doctor %s json %q: %v", flagArg, out.String(), err)
		}
		if rep.Checks.Garden == nil {
			t.Fatalf("expected checks.garden section for %s", flagArg)
		}
		g := rep.Checks.Garden
		if g.OK {
			t.Fatalf("expected garden.ok=false when proposed ADRs and unmapped packages exist: %+v", g)
		}
		if !slices.Equal(g.UnarchivedChanges, []string{"alpha-feature", "beta-fix"}) || g.UnarchivedChangesCount != 2 {
			t.Fatalf("unexpected unarchived_changes: %+v", g)
		}
		if !g.NeedsArchiving {
			t.Fatalf("expected needs_archiving=true, got %+v", g)
		}
		if !slices.Equal(g.ProposedADRs, []string{"ADR-0002", "ADR-0003"}) || g.ProposedADRsCount != 2 {
			t.Fatalf("unexpected proposed_adrs: %+v", g)
		}
		if !slices.Equal(g.UnmappedPackages, []string{"internal/orphan", "internal/untracked"}) || g.UnmappedPackagesCount != 2 {
			t.Fatalf("unexpected unmapped_packages: %+v", g)
		}
		if len(g.Recommendations) != 5 || g.Recommendations[2].Source != "docs/adr/ADR-0001-core.md" {
			t.Fatalf("unexpected garden recommendations for %s: %+v", flagArg, g.Recommendations)
		}
		if len(g.Warnings) < 3 {
			t.Fatalf("expected warnings for changes, proposed ADRs, and unmapped packages, got %v", g.Warnings)
		}
	}

	// 3. Unprivileged `vrn agent doctor -garden` works identically.
	var agentOut bytes.Buffer
	if err := RunAgent(t.Context(), "vrn", []string{"agent", "-port", "1", "doctor", "-garden"}, nil, &agentOut); err != nil {
		t.Fatalf("vrn agent doctor -garden failed: %v", err)
	}
	var agentRep struct {
		Checks struct {
			Garden *gardenReportJSON `json:"garden"`
		} `json:"checks"`
	}
	if err := json.Unmarshal(agentOut.Bytes(), &agentRep); err != nil {
		t.Fatalf("invalid agent doctor -garden json: %v", err)
	}
	if agentRep.Checks.Garden == nil || agentRep.Checks.Garden.UnmappedPackagesCount != 2 {
		t.Fatalf("unexpected agent doctor -garden report: %+v", agentRep.Checks.Garden)
	}

	if len(agentRep.Checks.Garden.Recommendations) != 5 {
		t.Fatalf("expected the agent command to expose recommendations: %+v", agentRep.Checks.Garden)
	}

	// 4. Strictly read-only: archive and ADRs were not mutated.
	if _, err := os.Stat(filepath.Join(repo, "openspec/changes/alpha-feature/proposal.md")); err != nil {
		t.Fatalf("doctor -garden must not remove or archive changes: %v", err)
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

func TestDoctorGardenCurrentRepo(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	res, ok := ops.CheckGarden(root)
	raw, err := json.Marshal(res)
	if err != nil {
		t.Fatal(err)
	}
	var g gardenReportJSON
	if err := json.Unmarshal(raw, &g); err != nil {
		t.Fatal(err)
	}
	if len(g.UnmappedPackages) != 0 {
		t.Fatalf("expected 0 unmapped internal/* packages in repo, got %v", g.UnmappedPackages)
	}
	expectedOK := len(g.ProposedADRs) == 0 && len(g.UnmappedPackages) == 0
	if ok != expectedOK || g.OK != expectedOK {
		t.Fatalf("expected garden ok=%v (proposed=%v unmapped=%v), got ok=%v report=%+v", expectedOK, g.ProposedADRs, g.UnmappedPackages, ok, g)
	}
}

func TestDoctorChecksModularReferencesDrift(t *testing.T) {
	home := t.TempDir()
	absHome, err := filepath.EvalSymlinks(home)
	if err != nil {
		absHome = home
	}
	if _, err := ops.RunSetup(absHome, false, false, false, false); err != nil {
		t.Fatalf("ops.RunSetup failed: %v", err)
	}

	resOK, ok := ops.CheckCodexRulesAndSkills(absHome)
	if !ok {
		t.Fatalf("expected ops.CheckCodexRulesAndSkills ok=true after setup, got %+v", resOK)
	}
	skillsList, _ := resOK["skills"].([]object)
	refEntries := 0
	for _, entry := range skillsList {
		if entry["kind"] == "reference" && entry["ok"] == true {
			refEntries++
		}
	}
	if refEntries < 8 {
		t.Fatalf("expected at least 8 reference entries (4 agy + 4 codex), got %d (%+v)", refEntries, skillsList)
	}

	// Mutate one reference file -> doctor must report ok=false and status=drifted without mutating file.
	refPath := filepath.Join(absHome, ".gemini/config/skills/vernier/references/openspec-and-adr.md")
	edited := "# local ref edit\n"
	if err := os.WriteFile(refPath, []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}

	resDrift, okDrift := ops.CheckCodexRulesAndSkills(absHome)
	if okDrift {
		t.Fatalf("expected ops.CheckCodexRulesAndSkills ok=false when reference drifted, got %+v", resDrift)
	}
	found := false
	for _, entry := range resDrift["skills"].([]object) {
		if entry["path"] == refPath && entry["status"] == "drifted" && entry["ok"] == false {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected drifted entry for %s, got %+v", refPath, resDrift["skills"])
	}
	if got, _ := os.ReadFile(refPath); string(got) != edited {
		t.Fatalf("doctor must remain strictly read-only on drifted reference file")
	}
}

func TestDoctorChecksNativeAgySchemaAndGitHooks(t *testing.T) {
	repo := initTestGitRepoBranch(t, "main")

	// 1. Legacy .agents/hooks.json ({"hooks": {...}}) must be flagged as legacy_schema.
	writeTestFile(t, repo, ".agents/hooks.json", `{
		"hooks": {
			"SessionStart": [{"matcher":"","hooks":[{"type":"command","command":"vrn hook --harness agy --event session_start"}]}],
			"UserPromptSubmit": [{"matcher":"","hooks":[{"type":"command","command":"vrn hook --harness agy --event before_turn"}]}],
			"PreToolUse": [{"matcher":"*","hooks":[{"type":"command","command":"vrn hook --harness agy --event pre_tool"}]}],
			"PostToolUse": [{"matcher":"*","hooks":[{"type":"command","command":"vrn hook --harness agy --event post_tool"}]}],
			"Stop": [{"matcher":"","hooks":[{"type":"command","command":"vrn hook --harness agy --event stop"}]}]
		}
	}`)
	agyLegacy, legacyOK := ops.InspectHookFile(repo, ".agents/hooks.json")
	if legacyOK || agyLegacy["status"] != "legacy_schema" {
		t.Fatalf("expected legacy_schema failure for old .agents/hooks.json, got ok=%v obj=%+v", legacyOK, agyLegacy)
	}

	// 2. Native schema missing PreInvocation must be flagged incomplete_lifecycle.
	writeTestFile(t, repo, ".agents/hooks.json", `{
		"vernier": {
			"SessionStart": [{"type":"command","command":"vrn hook --harness agy --event session_start"}],
			"PreToolUse": [{"matcher":"run_command|edit_file|write_file","hooks":[{"type":"command","command":"vrn hook --harness agy --event pre_tool"}]}]
		}
	}`)
	agyPartial, partialOK := ops.InspectHookFile(repo, ".agents/hooks.json")
	if partialOK || agyPartial["status"] != "incomplete_lifecycle" {
		t.Fatalf("expected incomplete_lifecycle, got ok=%v obj=%+v", partialOK, agyPartial)
	}

	// 3. After runInit without --git-hooks: agy + codex hooks ok, but ops.CheckHooks fails closed while git_hooks are missing.
	if _, err := runInit(t.Context(), repo, false, false, false); err != nil {
		t.Fatalf("runInit failed: %v", err)
	}
	hooksRep, hooksOK := ops.CheckHooks(repo)
	if hooksOK {
		t.Fatalf("expected ops.CheckHooks fail-closed ok=false without --git-hooks, got %+v", hooksRep)
	}
	if errMsg, _ := hooksRep["error"].(string); strings.TrimSpace(errMsg) == "" {
		t.Fatalf("expected non-empty error when git_hooks are missing, got %+v", hooksRep)
	}
	filesObj := hooksRep["files"].(object)
	if filesObj["agy"].(object)["ok"] != true || filesObj["agy"].(object)["schema"] != "agy_native" {
		t.Fatalf("expected agy ok=true and schema=agy_native, got %+v", filesObj["agy"])
	}
	if filesObj["codex"].(object)["ok"] != true {
		t.Fatalf("expected codex ok=true, got %+v", filesObj["codex"])
	}
	gitHooksBefore := hooksRep["git_hooks"].(object)
	if gitHooksBefore["ok"] != false || gitHooksBefore["status"] != "missing" {
		t.Fatalf("expected git_hooks missing before --git-hooks, got %+v", gitHooksBefore)
	}

	// 4. After runInit with --git-hooks: git_hooks reports ok=true.
	if _, err := runInit(t.Context(), repo, false, false, true); err != nil {
		t.Fatalf("runInit --git-hooks failed: %v", err)
	}
	hooksRepAfter, hooksOKAfter := ops.CheckHooks(repo)
	if !hooksOKAfter {
		t.Fatalf("expected ops.CheckHooks ok=true after --git-hooks, got %+v", hooksRepAfter)
	}
	gitHooksAfter := hooksRepAfter["git_hooks"].(object)
	if gitHooksAfter["ok"] != true || gitHooksAfter["status"] != "ok" {
		t.Fatalf("expected git_hooks ok after --git-hooks, got %+v", gitHooksAfter)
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
