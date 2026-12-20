package ops_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"vernier/internal/agentcli/ops"
	"vernier/skills"
)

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
