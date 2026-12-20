package agentcli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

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
