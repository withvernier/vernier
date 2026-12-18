package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"vernier/skills"
)

type setupReport struct {
	OK           bool              `json:"ok"`
	Home         string            `json:"home"`
	DryRun       bool              `json:"dry_run"`
	Force        bool              `json:"force"`
	Environments []string          `json:"environments"`
	Drifted      int               `json:"drifted"`
	Files        []setupFileReport `json:"files"`
}

func runSetupCLI(t *testing.T, args ...string) (setupReport, error) {
	t.Helper()
	var out bytes.Buffer
	err := runOperator(t.Context(), append([]string{"setup"}, args...), nil, &out)
	if err != nil {
		return setupReport{}, err
	}
	var rep setupReport
	if uerr := json.Unmarshal(out.Bytes(), &rep); uerr != nil {
		t.Fatalf("invalid setup JSON %q: %v", out.String(), uerr)
	}
	return rep, nil
}

func TestSetupFreshHomeOnlyAgyAndCodex(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	rep, err := runSetupCLI(t)
	if err != nil {
		t.Fatalf("setup failed: %v", err)
	}
	if !rep.OK || rep.Drifted != 0 {
		t.Fatalf("unexpected setup report: %+v", rep)
	}
	if !slices.Equal(rep.Environments, []string{"agy", "codex"}) {
		t.Fatalf("setup must support strictly agy and codex, got %v", rep.Environments)
	}
	skillFiles, err := skills.ListSkillFiles()
	if err != nil {
		t.Fatalf("ListSkillFiles failed: %v", err)
	}
	wantAgyFiles := 0
	for _, rel := range skillFiles {
		if rel == "SKILL.md" || ((strings.HasPrefix(rel, "references/") || strings.HasPrefix(rel, "recipes/")) && strings.HasSuffix(rel, ".md")) {
			wantAgyFiles++
		}
	}
	wantTotalFiles := wantAgyFiles + len(skillFiles) + 1 // agy skills + codex skills + vrn.rules
	if len(rep.Files) != wantTotalFiles {
		t.Fatalf("expected %d installed files, got %d: %+v", wantTotalFiles, len(rep.Files), rep.Files)
	}
	for _, f := range rep.Files {
		if f.Status != "installed" {
			t.Fatalf("expected installed status, got %+v", f)
		}
		if f.Env != "agy" && f.Env != "codex" {
			t.Fatalf("unexpected env %q", f.Env)
		}
	}

	// Verify only .codex, .vernier (manifest), and .gemini directories were created in HOME.
	entries, err := os.ReadDir(home)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{".codex", ".gemini", ".vernier"}) {
		t.Fatalf("unexpected top-level entries in HOME: %v", names)
	}

	// Verify embedded SKILL.md matches installed files byte-for-byte.
	wantSkill, err := skills.ReadFile(skills.SkillPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{
		".gemini/config/skills/vernier/SKILL.md",
		".codex/skills/vernier/SKILL.md",
	} {
		got, err := os.ReadFile(filepath.Join(home, rel))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		if !bytes.Equal(got, wantSkill) {
			t.Fatalf("%s content mismatch", rel)
		}
	}

	// Verify openai.yaml matches embedded asset.
	wantOpenAI, err := skills.ReadFile(skills.OpenAIYAMLPath)
	if err != nil {
		t.Fatal(err)
	}
	gotOpenAI, err := os.ReadFile(filepath.Join(home, ".codex/skills/vernier/agents/openai.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(gotOpenAI, wantOpenAI) {
		t.Fatal("openai.yaml content mismatch")
	}

	// Verify vrn.rules allows vrn-agent.
	rulesBytes, err := os.ReadFile(filepath.Join(home, ".codex/rules/vrn.rules"))
	if err != nil {
		t.Fatal(err)
	}
	if !codexRulesAllowsCtxAgent(rulesBytes) {
		t.Fatalf("vrn.rules does not allow vrn-agent: %s", string(rulesBytes))
	}
}

func TestSetupIdempotentAndDriftProtection(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	if _, err := runSetupCLI(t); err != nil {
		t.Fatalf("initial setup failed: %v", err)
	}

	// Second run is up_to_date.
	rep2, err := runSetupCLI(t)
	if err != nil {
		t.Fatalf("second setup failed: %v", err)
	}
	if !rep2.OK || rep2.Drifted != 0 {
		t.Fatalf("expected ok=true drifted=0, got %+v", rep2)
	}
	for _, f := range rep2.Files {
		if f.Status != "up_to_date" {
			t.Fatalf("expected up_to_date, got %+v", f)
		}
	}

	// Mutate SKILL.md locally to trigger SHA-256 drift detection.
	agySkillPath := filepath.Join(home, ".gemini/config/skills/vernier/SKILL.md")
	editedSkill := "# local user customization\n"
	if err := os.WriteFile(agySkillPath, []byte(editedSkill), 0o644); err != nil {
		t.Fatal(err)
	}

	repDrift, err := runSetupCLI(t)
	if err != nil {
		t.Fatalf("drift check failed: %v", err)
	}
	if repDrift.OK || repDrift.Drifted != 1 {
		t.Fatalf("expected ok=false drifted=1, got %+v", repDrift)
	}
	var driftedFile *setupFileReport
	for i := range repDrift.Files {
		if repDrift.Files[i].Env == "agy" && repDrift.Files[i].Kind == "skill" {
			driftedFile = &repDrift.Files[i]
		}
	}
	if driftedFile == nil || driftedFile.Status != "drifted" {
		t.Fatalf("expected agy skill drifted, got %+v", driftedFile)
	}
	if driftedFile.ExpectedSHA256 == "" || driftedFile.ActualSHA256 == "" || driftedFile.ExpectedSHA256 == driftedFile.ActualSHA256 {
		t.Fatalf("expected distinct SHA-256 values, got %+v", driftedFile)
	}
	if driftedFile.Hint == "" {
		t.Fatalf("expected non-empty hint on drift")
	}

	// Ensure local user edit was NOT overwritten without --force.
	if got, _ := os.ReadFile(agySkillPath); string(got) != editedSkill {
		t.Fatalf("drifted file was overwritten without --force: %q", string(got))
	}

	// --dry-run --force plans update without modifying file.
	repDryForce, err := runSetupCLI(t, "--dry-run", "--force")
	if err != nil {
		t.Fatalf("dry-run force failed: %v", err)
	}
	if !repDryForce.DryRun || !repDryForce.Force || !repDryForce.OK {
		t.Fatalf("unexpected dry-run force report: %+v", repDryForce)
	}
	if got, _ := os.ReadFile(agySkillPath); string(got) != editedSkill {
		t.Fatalf("--dry-run --force modified file on disk")
	}

	// --force restores embedded asset.
	repForce, err := runSetupCLI(t, "--force")
	if err != nil {
		t.Fatalf("force setup failed: %v", err)
	}
	if !repForce.OK || repForce.Drifted != 0 {
		t.Fatalf("unexpected force report: %+v", repForce)
	}
	wantSkill, _ := skills.ReadFile(skills.SkillPath)
	if got, _ := os.ReadFile(agySkillPath); !bytes.Equal(got, wantSkill) {
		t.Fatal("--force did not restore embedded SKILL.md")
	}
}

func TestSetupPreservesThirdPartyCodexRules(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	if _, err := runSetupCLI(t); err != nil {
		t.Fatal(err)
	}
	rulesPath := filepath.Join(home, ".codex/rules/vrn.rules")
	orig, err := os.ReadFile(rulesPath)
	if err != nil {
		t.Fatal(err)
	}
	customRule := `prefix_rule(pattern=["go", "test"], decision="allow")` + "\n"
	if err := os.WriteFile(rulesPath, append(orig, []byte("\n"+customRule)...), 0o644); err != nil {
		t.Fatal(err)
	}

	// Managed block is intact, so re-run reports up_to_date and preserves third-party rule.
	rep, err := runSetupCLI(t)
	if err != nil {
		t.Fatal(err)
	}
	if !rep.OK || rep.Drifted != 0 {
		t.Fatalf("expected up_to_date with third-party rules outside markers, got %+v", rep)
	}
	after, _ := os.ReadFile(rulesPath)
	if !strings.Contains(string(after), customRule) {
		t.Fatalf("third-party rule lost: %s", string(after))
	}

	// Edit inside managed block -> drifted without --force, restored with --force while keeping third-party rule.
	mutated := strings.Replace(string(after), `prefix_rule(pattern=["vrn-agent"], decision="allow")`, `# tampered`, 1)
	if err := os.WriteFile(rulesPath, []byte(mutated), 0o644); err != nil {
		t.Fatal(err)
	}
	repDrift, err := runSetupCLI(t)
	if err != nil {
		t.Fatal(err)
	}
	if repDrift.OK || repDrift.Drifted != 1 {
		t.Fatalf("expected drifted managed rules block, got %+v", repDrift)
	}

	repForce, err := runSetupCLI(t, "--force")
	if err != nil {
		t.Fatal(err)
	}
	if !repForce.OK {
		t.Fatalf("expected force update ok, got %+v", repForce)
	}
	restored, _ := os.ReadFile(rulesPath)
	if !codexRulesAllowsCtxAgent(restored) || !strings.Contains(string(restored), customRule) {
		t.Fatalf("expected restored managed rules + preserved custom rule, got:\n%s", string(restored))
	}
}

func TestSetupRejectsSymlinkAndBadArgs(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	outside := filepath.Join(t.TempDir(), "escape.md")
	if err := os.WriteFile(outside, []byte("secret\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	skillDir := filepath.Join(home, ".codex/skills/vernier")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(skillDir, "SKILL.md")); err != nil {
		t.Fatal(err)
	}

	if _, err := runSetupCLI(t); err == nil {
		t.Fatal("expected symlink rejection error")
	}
	if got, _ := os.ReadFile(outside); string(got) != "secret\n" {
		t.Fatalf("symlink target modified: %q", string(got))
	}

	if _, err := runSetupCLI(t, "extra-arg"); err == nil {
		t.Fatal("expected usage error for positional arg")
	}
}

func TestAtomicWriteFileRenameioPreservesPermissionsAndLeavesNoTempFiles(t *testing.T) {
	dir := t.TempDir()
	secretCfg := filepath.Join(dir, "nested", "secret.json")
	if err := atomicWriteFile(secretCfg, []byte("s1\n"), 0o600); err != nil {
		t.Fatalf("atomicWriteFile create 0600: %v", err)
	}
	info, err := os.Stat(secretCfg)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("created 0600 perm = %04o, want 0600", perm)
	}

	target := filepath.Join(dir, "nested", "config.yaml")
	if err := atomicWriteFile(target, []byte("v1\n"), 0o644); err != nil {
		t.Fatalf("atomicWriteFile create 0644: %v", err)
	}
	info, err = os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o644 {
		t.Fatalf("created 0644 perm = %04o, want 0644", perm)
	}

	// Replace atomically with updated content while preserving permissions.
	if err := atomicWriteFile(target, []byte("v2\n"), 0o644); err != nil {
		t.Fatalf("atomicWriteFile replace: %v", err)
	}
	got, err := os.ReadFile(target)
	if err != nil || string(got) != "v2\n" {
		t.Fatalf("replaced content = %q, err=%v", string(got), err)
	}
	info, err = os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o644 {
		t.Fatalf("replaced perm = %04o, want 0644", perm)
	}

	entries, err := os.ReadDir(filepath.Dir(target))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("unexpected leftover files after atomicWriteFile: %v", entries)
	}
}
