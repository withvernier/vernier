package agentcli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"vernier/internal/agentcli/ops"
	"vernier/skills"
)

func TestSetupThreeWayAutoUpgradeAndLocalConflict(t *testing.T) {
	home := t.TempDir()
	absHome, err := filepath.EvalSymlinks(home)
	if err != nil {
		absHome = home
	}

	// 1. Initial install installs SKILL.md, openai.yaml, all references/*.md, vrn.rules, and writes setup-state.json manifest.
	res1, err := ops.RunSetup(absHome, false, false, false, false)
	if err != nil {
		t.Fatalf("initial ops.RunSetup failed: %v", err)
	}
	if res1["ok"] != true || res1["drifted"] != 0 {
		t.Fatalf("unexpected initial setup result: %+v", res1)
	}

	manifestPath := filepath.Join(absHome, ".vernier", "setup-state.json")
	manifest, err := ops.LoadSetupManifest(manifestPath)
	if err != nil {
		t.Fatalf("ops.LoadSetupManifest failed: %v", err)
	}
	skillFiles, err := skills.ListSkillFiles()
	if err != nil {
		t.Fatalf("ListSkillFiles failed: %v", err)
	}
	refCount := 0
	for _, rel := range skillFiles {
		if strings.HasPrefix(rel, "references/") && strings.HasSuffix(rel, ".md") {
			refCount++
			for _, prefix := range []string{".gemini/config/skills/vernier/", ".codex/skills/vernier/"} {
				full := filepath.Join(absHome, filepath.FromSlash(prefix+rel))
				if _, statErr := os.Stat(full); statErr != nil {
					t.Fatalf("expected installed reference %s: %v", full, statErr)
				}
				if manifest[prefix+rel] == "" {
					t.Fatalf("manifest missing entry for %s", prefix+rel)
				}
			}
		}
	}
	if refCount < 4 {
		t.Fatalf("expected at least 4 embedded references/*.md, got %d", refCount)
	}

	// 2. Untouched auto-upgrade WITHOUT --force: simulate a newer binary embedding updated SKILL.md and a reference.
	targetsV2, err := ops.LoadSetupTargets(absHome)
	if err != nil {
		t.Fatalf("ops.LoadSetupTargets failed: %v", err)
	}
	upgradedSkillBody := []byte("# Vernier v2 (upgraded binary)\n")
	upgradedRefBody := []byte("# OpenSpec v2 (upgraded binary)\n")
	for i := range targetsV2 {
		switch targetsV2[i].RelPath {
		case ".gemini/config/skills/vernier/SKILL.md", ".codex/skills/vernier/SKILL.md":
			targetsV2[i].Content = upgradedSkillBody
		case ".gemini/config/skills/vernier/references/openspec-and-adr.md":
			targetsV2[i].Content = upgradedRefBody
		}
	}

	resUpgrade, err := ops.RunSetupWithTargets(absHome, targetsV2, false, false, false, false)
	if err != nil {
		t.Fatalf("auto-upgrade ops.RunSetupWithTargets failed: %v", err)
	}
	if resUpgrade["ok"] != true || resUpgrade["drifted"] != 0 {
		t.Fatalf("expected ok=true drifted=0 on untouched auto-upgrade, got %+v", resUpgrade)
	}
	if resUpgrade["upgraded"] != 3 {
		t.Fatalf("expected 3 upgraded files without --force, got %+v", resUpgrade["upgraded"])
	}
	reportsV2, _ := resUpgrade["files"].([]ops.SetupFileReport)
	upgradedPaths := map[string]bool{}
	for _, rep := range reportsV2 {
		if rep.Status == "upgraded" {
			upgradedPaths[rep.Path] = true
		}
	}
	agySkillFull := filepath.Join(absHome, ".gemini/config/skills/vernier/SKILL.md")
	codexSkillFull := filepath.Join(absHome, ".codex/skills/vernier/SKILL.md")
	agyRefFull := filepath.Join(absHome, ".gemini/config/skills/vernier/references/openspec-and-adr.md")
	for _, p := range []string{agySkillFull, codexSkillFull, agyRefFull} {
		if !upgradedPaths[p] {
			t.Fatalf("expected %s to have status=upgraded, got reports=%+v", p, reportsV2)
		}
	}
	if got, _ := os.ReadFile(agySkillFull); !bytes.Equal(got, upgradedSkillBody) {
		t.Fatalf("agy SKILL.md not upgraded on disk: %q", string(got))
	}
	if got, _ := os.ReadFile(agyRefFull); !bytes.Equal(got, upgradedRefBody) {
		t.Fatalf("agy reference not upgraded on disk: %q", string(got))
	}

	// 3. Locally edited file: MUST report drifted + local_conflict=true + --diff output and NOT overwrite without --force.
	assertSetupPreservesConflictUntilForced(t, agySkillFull, absHome, codexSkillFull, upgradedSkillBody)
}

func assertSetupPreservesConflictUntilForced(t *testing.T, agySkillFull string, absHome string, codexSkillFull string, upgradedSkillBody []byte) {
	t.Helper()
	localEdit := "# My custom local skill edit\nkeep-this-line\n"
	if err := os.WriteFile(agySkillFull, []byte(localEdit), 0o644); err != nil {
		t.Fatal(err)
	}

	resConflict, err := ops.RunSetup(absHome, false, false, false, true)
	if err != nil {
		t.Fatalf("conflict ops.RunSetup failed: %v", err)
	}
	if resConflict["ok"] != false || resConflict["drifted"] != 1 || resConflict["diff"] != true {
		t.Fatalf("expected ok=false drifted=1 diff=true, got %+v", resConflict)
	}
	conflictReports, _ := resConflict["files"].([]ops.SetupFileReport)
	var agyRep *ops.SetupFileReport
	for i := range conflictReports {
		if conflictReports[i].Path == agySkillFull {
			agyRep = &conflictReports[i]
		}
	}
	if agyRep == nil || agyRep.Status != "drifted" || !agyRep.LocalConflict {
		t.Fatalf("expected drifted + local_conflict=true for agy SKILL.md, got %+v", agyRep)
	}
	if !strings.Contains(agyRep.Diff, "--- local/.gemini/config/skills/vernier/SKILL.md") ||
		!strings.Contains(agyRep.Diff, "-keep-this-line") {
		t.Fatalf("expected compact diff preview for drifted file, got:\n%s", agyRep.Diff)
	}
	if got, _ := os.ReadFile(agySkillFull); string(got) != localEdit {
		t.Fatalf("locally edited SKILL.md was overwritten without --force: %q", string(got))
	}
	// Note: codex SKILL.md and agy openspec-and-adr.md were untouched since v2 -> automatically upgraded back to embedded v1 without --force!
	if got, _ := os.ReadFile(codexSkillFull); bytes.Equal(got, upgradedSkillBody) {
		t.Fatalf("expected untouched codex SKILL.md to auto-upgrade back to embedded asset without --force")
	}

	// 4. --force overwrites the locally modified file and reports status=updated.
	resForce, err := ops.RunSetup(absHome, false, true, false, false)
	if err != nil {
		t.Fatalf("force ops.RunSetup failed: %v", err)
	}
	if resForce["ok"] != true || resForce["drifted"] != 0 {
		t.Fatalf("expected ok=true drifted=0 after --force, got %+v", resForce)
	}
	wantEmbedded, _ := skills.ReadFile(skills.SkillPath)
	if got, _ := os.ReadFile(agySkillFull); !bytes.Equal(got, wantEmbedded) {
		t.Fatalf("--force did not overwrite locally edited SKILL.md")
	}
}

func TestSetupPrunesStaleReferencesSafely(t *testing.T) {
	home := t.TempDir()
	absHome, err := filepath.EvalSymlinks(home)
	if err != nil {
		absHome = home
	}

	if _, err := ops.RunSetup(absHome, false, false, false, false); err != nil {
		t.Fatalf("initial ops.RunSetup failed: %v", err)
	}

	// Inject two stale managed references into disk + manifest: one untouched, one locally modified.
	untouchedRel := ".gemini/config/skills/vernier/references/obsolete-clean.md"
	editedRel := ".codex/skills/vernier/references/obsolete-edited.md"
	untouchedFull := filepath.Join(absHome, filepath.FromSlash(untouchedRel))
	editedFull := filepath.Join(absHome, filepath.FromSlash(editedRel))
	if err := os.WriteFile(untouchedFull, []byte("# old ref\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(editedFull, []byte("# user customized old ref\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	manifestPath := filepath.Join(absHome, ".vernier", "setup-state.json")
	m, err := ops.LoadSetupManifest(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	m[untouchedRel] = ops.SHA256Hex([]byte("# old ref\n"))
	m[editedRel] = ops.SHA256Hex([]byte("# original old ref before user edit\n"))
	if err := ops.SaveSetupManifest(manifestPath, m); err != nil {
		t.Fatal(err)
	}

	// Re-run without --force: untouched stale ref is pruned, edited stale ref is kept as drifted local_conflict.
	res, err := ops.RunSetup(absHome, false, false, false, false)
	if err != nil {
		t.Fatalf("prune ops.RunSetup failed: %v", err)
	}
	if res["ok"] != false || res["drifted"] != 1 {
		t.Fatalf("expected ok=false drifted=1 for edited stale ref, got %+v", res)
	}
	if _, statErr := os.Stat(untouchedFull); !os.IsNotExist(statErr) {
		t.Fatalf("expected untouched stale reference to be pruned, statErr=%v", statErr)
	}
	if _, statErr := os.Stat(editedFull); statErr != nil {
		t.Fatalf("locally edited stale reference must NOT be deleted without --force: %v", statErr)
	}

	// Re-run with --force: edited stale ref is pruned cleanly.
	var out bytes.Buffer
	t.Setenv("HOME", absHome)
	if err := RunOperatorSetup([]string{"-force"}, &out); err != nil {
		t.Fatalf("RunOperatorSetup -force failed: %v", err)
	}
	var parsed struct {
		OK      bool `json:"ok"`
		Drifted int  `json:"drifted"`
	}
	if err := json.Unmarshal(out.Bytes(), &parsed); err != nil || !parsed.OK || parsed.Drifted != 0 {
		t.Fatalf("unexpected -force JSON output: err=%v out=%s", err, out.String())
	}
	if _, statErr := os.Stat(editedFull); !os.IsNotExist(statErr) {
		t.Fatalf("expected edited stale reference to be pruned with --force, statErr=%v", statErr)
	}
}

func TestSetupIncludesAgyRecipesDryRunAndWrite(t *testing.T) {
	if !ops.IncludeAgySkillAsset("recipes/plan-l2.md") {
		t.Fatalf("expected ops.IncludeAgySkillAsset to accept recipes/*.md")
	}
	if ops.IncludeAgySkillAsset("recipes/notes.txt") || ops.IncludeAgySkillAsset("agents/openai.yaml") {
		t.Fatalf("expected ops.IncludeAgySkillAsset to reject non-markdown recipes and openai.yaml")
	}
	if got := ops.SkillAssetKind("recipes/plan-l2.md"); got != "recipe" {
		t.Fatalf("expected ops.SkillAssetKind for recipes/ to be recipe, got %q", got)
	}

	skillFiles, err := skills.ListSkillFiles()
	if err != nil {
		t.Fatalf("ListSkillFiles failed: %v", err)
	}
	embeddedRecipes := make(map[string][]byte)
	for _, rel := range skillFiles {
		if strings.HasPrefix(rel, "recipes/") && strings.HasSuffix(rel, ".md") {
			raw, rerr := skills.ReadFile("vernier/" + rel)
			if rerr != nil {
				t.Fatalf("ReadFile(%s) failed: %v", rel, rerr)
			}
			embeddedRecipes[rel] = raw
		}
	}
	if len(embeddedRecipes) < 4 {
		t.Fatalf("expected at least 4 embedded recipes/*.md, got %d", len(embeddedRecipes))
	}

	home := t.TempDir()
	absHome, err := filepath.EvalSymlinks(home)
	if err != nil {
		absHome = home
	}

	// 1. Dry-run reports every embedded recipe for agy without creating files on disk.
	resDry, err := ops.RunSetup(absHome, true, false, false, false)
	if err != nil {
		t.Fatalf("dry-run ops.RunSetup failed: %v", err)
	}
	if resDry["ok"] != true || resDry["drifted"] != 0 || resDry["dry_run"] != true {
		t.Fatalf("unexpected dry-run setup result: %+v", resDry)
	}
	assertAgyRecipeReports(t, absHome, resDry, embeddedRecipes, "installed")
	for rel := range embeddedRecipes {
		full := filepath.Join(absHome, filepath.FromSlash(".gemini/config/skills/vernier/"+rel))
		if _, statErr := os.Stat(full); !os.IsNotExist(statErr) {
			t.Fatalf("dry-run must not write %s, statErr=%v", full, statErr)
		}
	}

	// 2. Actual write installs every embedded recipe under .gemini/config/skills/vernier/ byte-for-byte.
	resWrite, err := ops.RunSetup(absHome, false, false, false, false)
	if err != nil {
		t.Fatalf("write ops.RunSetup failed: %v", err)
	}
	if resWrite["ok"] != true || resWrite["drifted"] != 0 || resWrite["dry_run"] != false {
		t.Fatalf("unexpected write setup result: %+v", resWrite)
	}
	assertAgyRecipeReports(t, absHome, resWrite, embeddedRecipes, "installed")

	manifest, err := ops.LoadSetupManifest(filepath.Join(absHome, ".vernier", "setup-state.json"))
	if err != nil {
		t.Fatalf("ops.LoadSetupManifest failed: %v", err)
	}
	for rel, want := range embeddedRecipes {
		relPath := ".gemini/config/skills/vernier/" + rel
		full := filepath.Join(absHome, filepath.FromSlash(relPath))
		got, readErr := os.ReadFile(full)
		if readErr != nil {
			t.Fatalf("expected installed agy recipe %s: %v", full, readErr)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("agy recipe %s content mismatch", rel)
		}
		if manifest[relPath] != ops.SHA256Hex(want) {
			t.Fatalf("manifest SHA mismatch for %s: got %q want %q", relPath, manifest[relPath], ops.SHA256Hex(want))
		}
	}

	// 3. Subsequent run reports all installed agy recipes as up_to_date.
	resUpToDate, err := ops.RunSetup(absHome, false, false, false, false)
	if err != nil {
		t.Fatalf("second ops.RunSetup failed: %v", err)
	}
	if resUpToDate["ok"] != true || resUpToDate["drifted"] != 0 {
		t.Fatalf("unexpected second setup result: %+v", resUpToDate)
	}
	assertAgyRecipeReports(t, absHome, resUpToDate, embeddedRecipes, "up_to_date")
}

func assertAgyRecipeReports(t *testing.T, absHome string, res object, embeddedRecipes map[string][]byte, wantStatus string) {
	t.Helper()
	reports, ok := res["files"].([]ops.SetupFileReport)
	if !ok {
		t.Fatalf("expected []ops.SetupFileReport in result, got %T", res["files"])
	}
	byPath := make(map[string]ops.SetupFileReport, len(reports))
	for _, rep := range reports {
		byPath[rep.Path] = rep
	}
	for rel, want := range embeddedRecipes {
		full := filepath.Join(absHome, filepath.FromSlash(".gemini/config/skills/vernier/"+rel))
		rep, found := byPath[full]
		if !found {
			t.Fatalf("setup report missing agy recipe %s", full)
		}
		if rep.Env != "agy" || rep.Kind != "recipe" || rep.Status != wantStatus {
			t.Fatalf("unexpected report for %s: got env=%q kind=%q status=%q, want env=agy kind=recipe status=%q",
				rel, rep.Env, rep.Kind, rep.Status, wantStatus)
		}
		if rep.ExpectedSHA256 != ops.SHA256Hex(want) {
			t.Fatalf("unexpected expected_sha256 for %s: got %q want %q", rel, rep.ExpectedSHA256, ops.SHA256Hex(want))
		}
	}
}
