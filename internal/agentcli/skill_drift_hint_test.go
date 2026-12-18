package agentcli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"vernier/skills"
)

func writeSkillFile(t *testing.T, home, rel string, data []byte) string {
	t.Helper()
	full := filepath.Join(home, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", rel, err)
	}
	if err := os.WriteFile(full, data, 0o644); err != nil {
		t.Fatalf("write %s: %v", rel, err)
	}
	if resolved, err := filepath.EvalSymlinks(full); err == nil {
		return resolved
	}
	return full
}

func withSkillDriftHome(t *testing.T, home string) {
	t.Helper()
	prevHome := skillDriftHomeDir
	prevCollector := briefDoctorWarningsCollector
	skillDriftHomeDir = func() (string, error) { return home, nil }
	briefDoctorWarningsCollector = defaultCollectBriefDoctorWarnings
	t.Cleanup(func() {
		skillDriftHomeDir = prevHome
		briefDoctorWarningsCollector = prevCollector
	})
}

func TestCollectSkillDriftWarningsForHomeCleanAndMissing(t *testing.T) {
	embedded, err := skills.ReadFile("vernier/SKILL.md")
	if err != nil {
		t.Fatalf("read embedded SKILL.md: %v", err)
	}

	// Empty home (no SKILL.md installed) produces no warning.
	emptyHome := t.TempDir()
	if got := collectSkillDriftWarningsForHome(emptyHome); got != nil {
		t.Fatalf("expected nil warnings for empty home, got %+v", got)
	}

	// Up-to-date SKILL.md in both ~/.gemini and ~/.codex produces no warning.
	cleanHome := t.TempDir()
	writeSkillFile(t, cleanHome, ".gemini/config/skills/vernier/SKILL.md", embedded)
	writeSkillFile(t, cleanHome, ".codex/skills/vernier/SKILL.md", embedded)
	if got := collectSkillDriftWarningsForHome(cleanHome); got != nil {
		t.Fatalf("expected nil warnings for clean home, got %+v", got)
	}

	// Only one environment installed and up-to-date (other missing) produces no warning.
	agyOnlyHome := t.TempDir()
	writeSkillFile(t, agyOnlyHome, ".gemini/config/skills/vernier/SKILL.md", embedded)
	if got := collectSkillDriftWarningsForHome(agyOnlyHome); got != nil {
		t.Fatalf("expected nil warnings when only agy SKILL.md is installed and up-to-date, got %+v", got)
	}
}

func TestCollectSkillDriftWarningsForHomeDrifted(t *testing.T) {
	embedded, err := skills.ReadFile("vernier/SKILL.md")
	if err != nil {
		t.Fatalf("read embedded SKILL.md: %v", err)
	}

	t.Run("agy_only_drifted", func(t *testing.T) {
		home := t.TempDir()
		driftedPath := writeSkillFile(t, home, ".gemini/config/skills/vernier/SKILL.md", []byte("# outdated agy skill\n"))
		writeSkillFile(t, home, ".codex/skills/vernier/SKILL.md", embedded)

		got := collectSkillDriftWarningsForHome(home)
		if len(got) != 1 {
			t.Fatalf("expected 1 warning, got %+v", got)
		}
		if got[0]["code"] != "skill_drifted" || got[0]["next_cmd"] != "vrn setup" {
			t.Fatalf("unexpected warning metadata: %+v", got[0])
		}
		paths, _ := got[0]["paths"].([]string)
		if !slices.Equal(paths, []string{driftedPath}) {
			t.Fatalf("paths=%v, want [%s]", paths, driftedPath)
		}
	})

	t.Run("both_drifted", func(t *testing.T) {
		home := t.TempDir()
		agyPath := writeSkillFile(t, home, ".gemini/config/skills/vernier/SKILL.md", []byte("# outdated agy\n"))
		codexPath := writeSkillFile(t, home, ".codex/skills/vernier/SKILL.md", []byte("# outdated codex\n"))

		got := collectSkillDriftWarningsForHome(home)
		if len(got) != 1 {
			t.Fatalf("expected 1 compact warning, got %+v", got)
		}
		paths, _ := got[0]["paths"].([]string)
		want := []string{agyPath, codexPath}
		slices.Sort(want)
		if !slices.Equal(paths, want) {
			t.Fatalf("paths=%v, want %v", paths, want)
		}
	})
}

func TestBriefDoctorWarningsOmittedWhenCleanAndIncludedOnDrift(t *testing.T) {
	t.Setenv(skipSkillDriftEnv, "")
	embedded, err := skills.ReadFile("vernier/SKILL.md")
	if err != nil {
		t.Fatalf("read embedded SKILL.md: %v", err)
	}
	s := state{Project: "demo"}
	s.Data.Rev = 12
	c := local(8791)

	cleanHome := t.TempDir()
	writeSkillFile(t, cleanHome, ".gemini/config/skills/vernier/SKILL.md", embedded)
	writeSkillFile(t, cleanHome, ".codex/skills/vernier/SKILL.md", embedded)
	withSkillDriftHome(t, cleanHome)

	cleanBrief := c.brief(s)
	if _, exists := cleanBrief["doctor_warnings"]; exists {
		t.Fatalf("clean brief must omit doctor_warnings, got %+v", cleanBrief["doctor_warnings"])
	}
	cleanJSON, err := json.Marshal(cleanBrief)
	if err != nil {
		t.Fatalf("marshal clean brief: %v", err)
	}

	driftedHome := t.TempDir()
	driftedPath := writeSkillFile(t, driftedHome, ".codex/skills/vernier/SKILL.md", []byte("# old codex skill\n"))
	withSkillDriftHome(t, driftedHome)

	driftedBrief := c.brief(s)
	warnings, ok := driftedBrief["doctor_warnings"].([]object)
	if !ok || len(warnings) != 1 {
		t.Fatalf("expected 1 doctor_warning in drifted brief, got %#v", driftedBrief["doctor_warnings"])
	}
	if warnings[0]["code"] != "skill_drifted" || warnings[0]["next_cmd"] != "vrn setup" {
		t.Fatalf("unexpected doctor_warning entry: %+v", warnings[0])
	}
	paths, _ := warnings[0]["paths"].([]string)
	if !slices.Equal(paths, []string{driftedPath}) {
		t.Fatalf("drifted paths=%v, want [%s]", paths, driftedPath)
	}

	// Compact brief preserves doctor_warnings when drifted.
	compactDrifted := compactBriefOutput(driftedBrief)
	if _, hasWarn := compactDrifted["doctor_warnings"]; !hasWarn {
		t.Fatalf("compact brief lost doctor_warnings: %+v", compactDrifted)
	}

	// Env opt-out suppresses doctor_warnings and restores clean brief byte size.
	t.Setenv(skipSkillDriftEnv, "1")
	skippedBrief := c.brief(s)
	if _, exists := skippedBrief["doctor_warnings"]; exists {
		t.Fatalf("brief with %s=1 must omit doctor_warnings", skipSkillDriftEnv)
	}
	skippedJSON, err := json.Marshal(skippedBrief)
	if err != nil {
		t.Fatalf("marshal skipped brief: %v", err)
	}
	if len(skippedJSON) != len(cleanJSON) {
		t.Fatalf("clean brief size changed: clean=%d skipped=%d", len(cleanJSON), len(skippedJSON))
	}
}

func TestCollectBriefDoctorWarningsInjectableHook(t *testing.T) {
	t.Setenv(skipSkillDriftEnv, "")
	prev := briefDoctorWarningsCollector
	t.Cleanup(func() { briefDoctorWarningsCollector = prev })

	briefDoctorWarningsCollector = func() []object {
		return []object{{"code": "skill_drifted", "paths": []string{"~/.codex/skills/vernier/SKILL.md"}, "next_cmd": "vrn setup"}}
	}
	got := collectBriefDoctorWarnings()
	if len(got) != 1 || got[0]["code"] != "skill_drifted" {
		t.Fatalf("expected injected warning, got %+v", got)
	}
}
