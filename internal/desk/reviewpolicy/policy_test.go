package reviewpolicy

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bmatcuk/doublestar/v4"

	"vernier/internal/desk/riskpath"
)

func TestBareRepoPolicyGitBlobFailClosedAndSizeLimit(t *testing.T) {
	t.Run("oversized policy blob fails closed without unbounded read", func(t *testing.T) {
		t.Parallel()
		tmp := t.TempDir()
		workDir := filepath.Join(tmp, "work")
		bareDir := filepath.Join(tmp, "mirror.git")
		if err := os.MkdirAll(workDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(bareDir, 0o755); err != nil {
			t.Fatal(err)
		}
		runPolicyTestGit(t, bareDir, "init", "--bare", "-b", "main")
		runPolicyTestGit(t, workDir, "init", "-b", "main")
		runPolicyTestGit(t, workDir, "remote", "add", "origin", bareDir)

		huge := "version: 1\n# " + strings.Repeat("a", maxPolicyBlobBytes+256) + "\n"
		writePolicyFile(t, workDir, huge)
		runPolicyTestGit(t, workDir, "add", ".vernier/policy.yaml")
		runPolicyTestGit(t, workDir, "commit", "-m", "chore: oversized policy")
		runPolicyTestGit(t, workDir, "push", "-u", "origin", "main")

		pol := LoadRepoPolicy(bareDir)
		if !pol.Invalid || pol.Profile != FailClosedPolicyProfile || !strings.Contains(pol.ParseError, "превышает") {
			t.Fatalf("LoadRepoPolicy(oversized bare) = %+v, want fail-closed size error", pol)
		}
	})

	t.Run("corrupted bare repo fails closed instead of falling back to default", func(t *testing.T) {
		t.Parallel()
		corruptDir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(corruptDir, "objects"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(corruptDir, "HEAD"), []byte("corrupt-garbage\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		pol := LoadRepoPolicy(corruptDir)
		if !pol.Invalid || pol.Profile != FailClosedPolicyProfile {
			t.Fatalf("LoadRepoPolicy(corrupt bare) = %+v, want fail-closed", pol)
		}
	})

	t.Run("git exec failure fails closed instead of returning default", func(t *testing.T) {
		tmp := t.TempDir()
		bareDir := filepath.Join(tmp, "mirror.git")
		if err := os.MkdirAll(bareDir, 0o755); err != nil {
			t.Fatal(err)
		}
		runPolicyTestGit(t, bareDir, "init", "--bare", "-b", "main")

		t.Setenv("PATH", t.TempDir())
		pol := LoadRepoPolicy(bareDir)
		if !pol.Invalid || pol.Profile != FailClosedPolicyProfile {
			t.Fatalf("LoadRepoPolicy(missing git binary) = %+v, want fail-closed", pol)
		}
	})

	t.Run("valid bare repo without policy file still returns default", func(t *testing.T) {
		t.Parallel()
		tmp := t.TempDir()
		workDir := filepath.Join(tmp, "work")
		bareDir := filepath.Join(tmp, "mirror.git")
		if err := os.MkdirAll(workDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(bareDir, 0o755); err != nil {
			t.Fatal(err)
		}
		runPolicyTestGit(t, bareDir, "init", "--bare", "-b", "main")
		runPolicyTestGit(t, workDir, "init", "-b", "main")
		runPolicyTestGit(t, workDir, "remote", "add", "origin", bareDir)
		runPolicyTestGit(t, workDir, "commit", "--allow-empty", "-m", "init without policy")
		runPolicyTestGit(t, workDir, "push", "-u", "origin", "main")

		pol := LoadRepoPolicy(bareDir)
		if pol.Invalid || pol.Profile != DefaultPolicyProfile {
			t.Fatalf("LoadRepoPolicy(commit without policy) = %+v, want default", pol)
		}
	})
}

func TestProtectedPerimeterParityWithRiskPath(t *testing.T) {
	t.Parallel()

	pol := DefaultRiskPolicy()
	for _, rule := range riskpath.ProtectedPerimeterRules() {
		for _, pat := range rule.Patterns {
			if !doublestar.ValidatePattern(pat) {
				t.Fatalf("invalid doublestar pattern %q in rule %q", pat, rule.Name)
			}
		}
	}

	keyHighRiskPaths := []string{
		".vernier/policy.yaml",
		"internal/hook/policy.go",
		"internal/security/lease.go",
		"internal/gitcheck/repo.go",
		"skills/vernier/SKILL.md",
		".agents/rules.md",
		".codex/config.toml",
		".git/hooks/pre-push",
		"openspec/architecture.yaml",
		"db/migrations/001.sql",
		"pkg/auth/security/policy.go",
		"internal/desk/migrations.go",
		"sub/.vernier/policy.yaml",
		"schema.sql",
	}
	for _, p := range keyHighRiskPaths {
		if !riskpath.Protected(p) {
			t.Errorf("riskpath.Protected(%q) = false, want true", p)
		}
		if riskpath.LowRisk(p) {
			t.Errorf("riskpath.LowRisk(%q) = true, want false", p)
		}
		risk := AssessRiskWithPolicy([]string{p}, 5, pol)
		if risk.Tier != RiskHigh || risk.Route != RouteStrict || risk.LightweightEligible {
			t.Errorf("AssessRiskWithPolicy(%q) = %+v, want RiskHigh/RouteStrict/!LightweightEligible", p, risk)
		}
		if PolicyLevelRank(risk.PolicyLevel) < PolicyLevelRank("A3") {
			t.Errorf("AssessRiskWithPolicy(%q).PolicyLevel = %q, want >= A3", p, risk.PolicyLevel)
		}
		if len(risk.MatchedRules) == 0 {
			t.Errorf("AssessRiskWithPolicy(%q) matched no floor rules", p)
		}
	}

	// docs/adr/ is protected in riskpath and matched by floor:adr (A2), never low-risk.
	adrPath := "docs/adr/ADR-0001.md"
	if !riskpath.Protected(adrPath) || riskpath.LowRisk(adrPath) {
		t.Fatalf("expected %q to be protected and non-low-risk", adrPath)
	}
	adrRisk := AssessRiskWithPolicy([]string{adrPath}, 5, pol)
	if adrRisk.Tier == RiskLow || adrRisk.LightweightEligible || len(adrRisk.MatchedRules) == 0 {
		t.Fatalf("AssessRiskWithPolicy(%q) = %+v, want non-low risk with matched floor:adr", adrPath, adrRisk)
	}

	// Non-protected low-risk paths remain low-risk in both classifiers.
	for _, p := range []string{"docs/guide.md", "README.md", "openspec/changes/foo/proposal.md"} {
		if riskpath.Protected(p) {
			t.Errorf("riskpath.Protected(%q) = true, want false", p)
		}
		risk := AssessRiskWithPolicy([]string{p}, 5, pol)
		if risk.Tier != RiskLow || !risk.LightweightEligible {
			t.Errorf("AssessRiskWithPolicy(%q) = %+v, want RiskLow/LightweightEligible", p, risk)
		}
	}

	// Custom .vernier/policy.yaml cannot downgrade skills/.agents/.codex/.git/hooks floor.
	weakenYAML := []byte(`
version: 1
profile: standard
rules:
  - name: weaken-agent-perimeter
    paths:
      - "skills/**"
      - ".agents/**"
      - ".codex/**"
      - ".git/hooks/**"
      - ".vernier/policy.yaml"
    risk: low
    level: A0
    escalate_pair: false
`)
	weakened, err := ParsePolicyYAML(weakenYAML)
	if err != nil {
		t.Fatalf("ParsePolicyYAML: %v", err)
	}
	for _, p := range []string{"skills/vernier/SKILL.md", ".agents/rules.md", ".codex/config.toml", ".git/hooks/pre-push", ".vernier/policy.yaml"} {
		risk := AssessRiskWithPolicy([]string{p}, 5, weakened)
		if risk.Tier != RiskHigh || risk.Route != RouteStrict || risk.LightweightEligible {
			t.Errorf("custom rule downgraded floor for %q: %+v", p, risk)
		}
	}
}
