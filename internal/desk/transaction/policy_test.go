package transaction_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"vernier/internal/desk/reviewpolicy"
	"vernier/internal/desk/transaction"
	"vernier/internal/gitcheck"
)

func TestParsePolicyYAMLStrictAndFailClosed(t *testing.T) {
	t.Parallel()

	t.Run("strict profile tightens thresholds", func(t *testing.T) {
		raw := []byte(`
version: 1
profile: strict
thresholds:
  pair_max_lines: 120
rules:
  - name: billing-core
    paths:
      - "internal/billing/**"
    risk: high
    level: L4
    escalate_pair: true
    reason: "Критичный биллинговый контур"
`)
		p, err := reviewpolicy.ParsePolicyYAML(raw)
		if err != nil {
			t.Fatalf("ParsePolicyYAML: %v", err)
		}
		if p.Profile != reviewpolicy.StrictPolicyProfile || p.Invalid {
			t.Fatalf("unexpected policy: %+v", p)
		}
		if p.Thresholds.PairMaxLines != 120 || p.Thresholds.HighMinLines != 250 {
			t.Fatalf("unexpected thresholds: %+v", p.Thresholds)
		}
		risk := reviewpolicy.AssessRiskWithPolicy([]string{"internal/billing/ledger.go"}, 10, p)
		if risk.Tier != reviewpolicy.RiskHigh || risk.Route != reviewpolicy.RouteStrict || risk.PolicyProfile != reviewpolicy.StrictPolicyProfile || risk.PolicyLevel != "A4" {
			t.Fatalf("unexpected risk profile: %+v", risk)
		}
		if !strings.Contains(strings.Join(risk.Reasons, " "), "Критичный биллинговый контур") {
			t.Fatalf("expected custom rule reason, got %v", risk.Reasons)
		}
	})

	t.Run("unknown key rejected and LoadRepoPolicy fails closed", func(t *testing.T) {
		dir := t.TempDir()
		policyDir := filepath.Join(dir, ".vernier")
		if err := os.MkdirAll(policyDir, 0o755); err != nil {
			t.Fatal(err)
		}
		bad := []byte("version: 1\nprofile: standard\nunknown_knob: true\n")
		if err := os.WriteFile(filepath.Join(policyDir, "policy.yaml"), bad, 0o600); err != nil {
			t.Fatal(err)
		}
		p := reviewpolicy.LoadRepoPolicy(dir)
		if !p.Invalid || p.Profile != reviewpolicy.FailClosedPolicyProfile || p.ParseError == "" {
			t.Fatalf("expected fail-closed invalid policy, got %+v", p)
		}
		risk := reviewpolicy.AssessRiskWithPolicy([]string{"docs/readme.md"}, 5, p)
		if risk.Tier != reviewpolicy.RiskHigh || risk.Route != reviewpolicy.RouteStrict || risk.LightweightEligible || risk.PolicyProfile != reviewpolicy.FailClosedPolicyProfile || risk.PolicyLevel != "A3" {
			t.Fatalf("invalid policy must fail-closed to RiskHigh/RouteStrict, got %+v", risk)
		}
		if !strings.Contains(strings.Join(risk.Reasons, " "), "fail-closed") {
			t.Fatalf("expected fail-closed diagnostic reason, got %v", risk.Reasons)
		}
	})

	t.Run("syntax error, extra YAML doc, and invalid glob fail closed", func(t *testing.T) {
		if _, err := reviewpolicy.ParsePolicyYAML([]byte("version: [broken")); err == nil {
			t.Fatal("expected syntax error")
		}
		if _, err := reviewpolicy.ParsePolicyYAML([]byte("version: 1\nprofile: standard\n---\nprofile: strict\n")); err == nil {
			t.Fatal("expected extra second YAML document error")
		}
		if _, err := reviewpolicy.ParsePolicyYAML([]byte("version: 1\nprofile: standard\n---\n")); err == nil {
			t.Fatal("expected trailing second YAML document error")
		}
		if _, err := reviewpolicy.ParsePolicyYAML([]byte("version: 1\nrules:\n  - name: bad\n    paths: ['[unclosed']\n")); err == nil {
			t.Fatal("expected invalid glob error")
		}
		if _, err := reviewpolicy.ParsePolicyYAML([]byte("version: 2\n")); err == nil {
			t.Fatal("expected unsupported version error")
		}
		if _, err := reviewpolicy.ParsePolicyYAML([]byte("version: 1\nprofile: yolo\n")); err == nil {
			t.Fatal("expected unknown profile error")
		}
	})

	t.Run("strict profile thresholds cannot be weakened back to standard", func(t *testing.T) {
		raw := []byte(`
version: 1
profile: strict
thresholds:
  low_max_files: 5
  low_max_lines: 200
  high_min_files: 10
  high_min_lines: 500
  pair_max_lines: 400
`)
		p, err := reviewpolicy.ParsePolicyYAML(raw)
		if err != nil {
			t.Fatalf("ParsePolicyYAML(strict): %v", err)
		}
		want := reviewpolicy.StrictPolicyThresholds()
		if p.Thresholds != want {
			t.Fatalf("strict thresholds weakened: got %+v, want %+v", p.Thresholds, want)
		}
		eff := (reviewpolicy.RiskPolicy{Profile: reviewpolicy.StrictPolicyProfile, Thresholds: reviewpolicy.StandardPolicyThresholds()}).Effective()
		if eff.Thresholds != want {
			t.Fatalf("effective() weakened strict thresholds: got %+v, want %+v", eff.Thresholds, want)
		}
	})
}

func TestPolicySecurityFloorCannotBeDowngraded(t *testing.T) {
	t.Parallel()

	// Attempt to weaken thresholds above built-in ceilings and downgrade critical zones to L0/low.
	raw := []byte(`
version: 1
profile: standard
thresholds:
  low_max_files: 999
  low_max_lines: 9999
  high_min_files: 999
  high_min_lines: 9999
  pair_max_lines: 9999
rules:
  - name: weaken-all
    paths:
      - "openspec/**"
      - "docs/adr/**"
      - "**/security/**"
      - "internal/security/**"
      - "internal/hook/**"
      - "internal/gitcheck/**"
      - "**/*.sql"
      - "**/migrations/**"
      - "migrations.go"
      - "openspec/architecture.yaml"
    risk: low
    level: L0
    escalate_pair: false
`)
	p, err := reviewpolicy.ParsePolicyYAML(raw)
	if err != nil {
		t.Fatalf("ParsePolicyYAML: %v", err)
	}
	if p.Thresholds.PairMaxLines != reviewpolicy.PairHighRiskLineThreshold || p.Thresholds.HighMinLines != reviewpolicy.RiskHighMinLines {
		t.Fatalf("thresholds must clamp to built-in ceilings, got %+v", p.Thresholds)
	}

	highFloorPaths := []string{
		"internal/security/guard.go",
		"pkg/auth/security/policy.go",
		"internal/hook/pretool.go",
		"internal/gitcheck/scope.go",
		"internal/desk/migrations.go",
		"internal/desk/sql/migrations/001_init.sql",
		"db/migrations/2026_add_idx.go",
		"schema.sql",
		"openspec/architecture.yaml",
		".vernier/policy.yaml",
	}
	for _, target := range highFloorPaths {
		risk := reviewpolicy.AssessRiskWithPolicy([]string{target}, 5, p)
		if risk.Tier != reviewpolicy.RiskHigh || risk.Route != reviewpolicy.RouteStrict || risk.LightweightEligible {
			t.Fatalf("%s: security floor downgraded! got %+v", target, risk)
		}
		esc := transaction.EvaluatePairEscalation("R1", gitcheck.TestWeakeningReport{Passed: true}, gitcheck.DiffStats{
			Paths: []string{target},
			Lines: 5,
		}, nil, transaction.PairFinishRequest{ChecksPassed: true}, p)
		if len(esc.Reasons) == 0 || reviewpolicy.PolicyLevelRank(esc.Level) < reviewpolicy.PolicyLevelRank("A3") {
			t.Fatalf("%s: pair escalation must stay >= A3, got %+v", target, esc)
		}
	}

	contractFloorPaths := []string{
		"openspec/specs/desk/spec.md",
		"docs/adr/ADR-0020-example.md",
	}
	for _, target := range contractFloorPaths {
		esc := transaction.EvaluatePairEscalation("R1", gitcheck.TestWeakeningReport{Passed: true}, gitcheck.DiffStats{
			Paths: []string{target},
			Lines: 5,
		}, nil, transaction.PairFinishRequest{ChecksPassed: true}, p)
		if len(esc.Reasons) == 0 || reviewpolicy.PolicyLevelRank(esc.Level) < reviewpolicy.PolicyLevelRank("A2") {
			t.Fatalf("%s: contract pair escalation must stay >= A2, got %+v", target, esc)
		}
	}
}

func TestWorktreeBootstrapPolicy(t *testing.T) {
	for _, cmd := range []string{"copy-node-modules", "copy-web-node-modules", "none"} {
		if _, err := reviewpolicy.ParsePolicyYAML([]byte("worktree: {bootstrap_cmd: " + cmd + "}")); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := reviewpolicy.ParsePolicyYAML([]byte("worktree: {bootstrap_cmd: 'echo bad'}")); err == nil {
		t.Fatal("accepted shell command")
	}
}
