package openspec

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestRemediationErrorWrapAndExtract(t *testing.T) {
	base := errors.New("C4: invalid boundary")
	wrapped := WrapRemediation(base, Remediation{
		RuleID:          "arch.forbidden-import",
		AllowedBoundary: "comp-a -> comp-b",
		RemediationHint: "Remove the direct import and route through comp-b.",
		NextCmd:         "vrn agent arch check",
	})
	if !errors.Is(wrapped, base) {
		t.Fatalf("expected errors.Is to match base error")
	}
	if wrapped.Error() != base.Error() {
		t.Fatalf("Error() = %q, want %q", wrapped.Error(), base.Error())
	}
	rem, ok := ExtractRemediation(wrapped)
	if !ok || rem == nil {
		t.Fatalf("expected ExtractRemediation to succeed")
	}
	if rem.Violation != base.Error() || rem.RuleID != "arch.forbidden-import" || rem.AllowedBoundary != "comp-a -> comp-b" || rem.NextCmd != "vrn agent arch check" {
		t.Fatalf("unexpected extracted remediation: %+v", rem)
	}

	raw, err := json.Marshal(rem)
	if err != nil {
		t.Fatalf("json.Marshal(remediation): %v", err)
	}
	for _, field := range []string{`"violation"`, `"rule_id"`, `"allowed_boundary"`, `"remediation_hint"`, `"next_cmd"`} {
		if !strings.Contains(string(raw), field) {
			t.Fatalf("marshaled remediation missing %s: %s", field, string(raw))
		}
	}
}

func TestRemediationForForbiddenImportAndReflexion(t *testing.T) {
	arch := Architecture{
		Components: []Component{
			{ID: "agent", Name: "Agent", Container: "cli", Code: []string{"internal/agentcli"}, Capabilities: []string{"worktree-git"}},
			{ID: "gitcheck", Name: "GitCheck", Container: "cli", Code: []string{"internal/gitcheck"}, Capabilities: []string{"worktree-git"}},
			{ID: "desk", Name: "Desk", Container: "srv", Code: []string{"internal/desk"}, Capabilities: []string{"worktree-git"}},
		},
		Relations: []Relation{
			{From: "agent", To: "gitcheck", Label: "Uses gitcheck"},
		},
	}
	report := ReflexionReport{
		OK: false,
		Divergences: []ReflexionEdge{
			{
				From:    "agent",
				To:      "desk",
				Samples: []string{"internal/agentcli/foo.go -> internal/desk"},
			},
		},
	}

	violations := ViolationsFromReflexion(arch, report)
	if len(violations) != 1 {
		t.Fatalf("expected 1 violation, got %d", len(violations))
	}
	rem := violations[0].Remediation
	if rem == nil {
		t.Fatal("expected non-nil Remediation on reflexion violation")
	}
	if rem.RuleID != "arch.forbidden-import" {
		t.Fatalf("RuleID = %q, want arch.forbidden-import", rem.RuleID)
	}
	if !strings.Contains(rem.AllowedBoundary, "gitcheck") {
		t.Fatalf("AllowedBoundary should mention declared target gitcheck, got %q", rem.AllowedBoundary)
	}
	if rem.RemediationHint == "" || rem.NextCmd != "vrn agent arch check" {
		t.Fatalf("unexpected hint/next_cmd: %+v", rem)
	}
}

func TestRemediationForSpecValidateClassification(t *testing.T) {
	cases := []struct {
		name       string
		change     string
		err        error
		wantRuleID string
		wantCmd    string
	}{
		{
			name:       "invalid archive slug",
			change:     "archive",
			err:        errors.New("archive: некорректное имя изменения"),
			wantRuleID: "spec.invalid-change-name",
			wantCmd:    "vrn agent spec list",
		},
		{
			name:       "missing test reference",
			change:     "my-change",
			err:        errors.New("openspec/specs/a/spec.md: тест не найден: \"a_test.go#TestMissing\""),
			wantRuleID: "spec.missing-test-reference",
			wantCmd:    "vrn agent spec validate my-change",
		},
		{
			name:       "missing WHEN/THEN",
			change:     "my-change",
			err:        errors.New("openspec/specs/a/spec.md: проверьте WHEN, THEN и ссылку на тест"),
			wantRuleID: "spec.invalid-requirement-format",
			wantCmd:    "vrn agent spec validate my-change",
		},
		{
			name:       "missing ADR",
			change:     "my-change",
			err:        errors.New("нет ADR или повтор ADR-9999"),
			wantRuleID: "spec.invalid-adr",
			wantCmd:    "vrn agent spec validate my-change",
		},
		{
			name:       "preserves wrapped architecture remediation",
			change:     "",
			err:        archRemediationErr(errors.New("C4: bad"), "arch.unknown-container", "declared containers", "fix container"),
			wantRuleID: "arch.unknown-container",
			wantCmd:    "vrn agent arch check",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rem := RemediationForSpecValidate(tc.change, tc.err)
			if rem.RuleID != tc.wantRuleID {
				t.Fatalf("RuleID = %q, want %q (rem=%+v)", rem.RuleID, tc.wantRuleID, rem)
			}
			if rem.NextCmd != tc.wantCmd {
				t.Fatalf("NextCmd = %q, want %q", rem.NextCmd, tc.wantCmd)
			}
			if rem.Violation == "" || rem.RemediationHint == "" {
				t.Fatalf("expected non-empty violation and hint: %+v", rem)
			}
		})
	}
}

func TestRemediationForErosionParseErrorIsLanguageAware(t *testing.T) {
	rem := RemediationForErosion(ErosionViolation{
		File:     "service/src/main/java/ru/Broken.java",
		Language: "java",
		Metric:   "parse_error",
		Detail:   "unexpected token",
	}, DefaultErosionBudget())
	if rem == nil || !strings.Contains(rem.Violation, "Java parse error") || !strings.Contains(rem.AllowedBoundary, "Java") {
		t.Fatalf("expected Java-specific parse_error remediation, got %+v", rem)
	}
}
