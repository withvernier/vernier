package openspec

import (
	"slices"
	"strings"
	"testing"
)

func TestParseSpecInvariantsValidAndFenced(t *testing.T) {
	md := strings.Join([]string{
		"# Billing",
		"",
		"## Requirements",
		"",
		"### Requirement: Ledger",
		"System SHALL record every entry.",
		"",
		"```markdown",
		"### Invariant: INV-999 Ignored inside code fence",
		"System MUST ignore fenced examples.",
		"- Property: ignored",
		"```",
		"",
		"## Invariants",
		"",
		"### Invariant: INV-001 Monotonic ledger sequence",
		"System ALWAYS assigns strictly increasing sequence numbers.",
		"- Test: `internal/ledger/seq_test.go#TestMonotonicSeq`",
		"- Test: internal/ledger/seq_fuzz_test.go#FuzzSeq",
		"",
		"### Invariant: INV-002 Non-negative balance",
		"Account balance NEVER becomes negative after settlement.",
		"- Property: balance >= 0 across arbitrary valid transfers",
		"",
		"### Invariant: INV-1000 Idempotent replay",
		"Replaying the same event MUST produce identical state.",
		"- **Property**: apply(apply(s, e), e) == apply(s, e)",
		"- **Test**: `internal/ledger/replay_test.go#TestIdempotentReplay`",
		"",
		"### Requirement: Trailing section",
		"System SHALL stop invariant parsing at next heading.",
		"- Test: `internal/ledger/other_test.go#TestNotPartOfInvariant`",
	}, "\r\n")

	invs := ParseSpecInvariants("billing", md)
	if len(invs) != 3 {
		t.Fatalf("got %d invariants, want 3: %+v", len(invs), invs)
	}

	if invs[0].ID != "INV-001" || invs[0].Title != "Monotonic ledger sequence" || invs[0].Spec != "billing" || invs[0].Line != 16 {
		t.Fatalf("unexpected inv[0]: %+v", invs[0])
	}
	if invs[0].HasProperty {
		t.Fatalf("inv[0] should not have HasProperty=true: %+v", invs[0])
	}
	wantTests0 := []string{"internal/ledger/seq_test.go#TestMonotonicSeq", "internal/ledger/seq_fuzz_test.go#FuzzSeq"}
	if !slices.Equal(invs[0].Tests, wantTests0) {
		t.Fatalf("inv[0].Tests = %v, want %v", invs[0].Tests, wantTests0)
	}

	if invs[1].ID != "INV-002" || !invs[1].HasProperty || len(invs[1].Tests) != 0 || invs[1].Line != 21 {
		t.Fatalf("unexpected inv[1]: %+v", invs[1])
	}

	if invs[2].ID != "INV-1000" || !invs[2].HasProperty || !slices.Equal(invs[2].Tests, []string{"internal/ledger/replay_test.go#TestIdempotentReplay"}) {
		t.Fatalf("unexpected inv[2]: %+v", invs[2])
	}
}

func TestValidateInvariantsBackwardCompatibility(t *testing.T) {
	invs, issues := ValidateInvariants(nil)
	if len(invs) != 0 || len(issues) != 0 {
		t.Fatalf("nil specs must return empty result: invs=%+v issues=%+v", invs, issues)
	}

	specs := map[string]string{
		"empty":   "",
		"regular": "## Requirements\n\n### Requirement: Export\nSystem SHALL export data.\n#### Scenario: Basic\n- **WHEN** called\n- **THEN** returns data\n",
	}
	invs, issues = ValidateInvariants(specs)
	if len(invs) != 0 || len(issues) != 0 {
		t.Fatalf("specs without invariants must return empty result: invs=%+v issues=%+v", invs, issues)
	}
}

func TestValidateInvariantsDuplicateIDAndMissingVerification(t *testing.T) {
	specs := map[string]string{
		"alpha": strings.Join([]string{
			"## Invariants",
			"### Invariant: INV-001 Unique state transitions",
			"System MUST never skip states.",
			"- Test: `internal/alpha/state_test.go#TestUnique`",
			"",
			"### Invariant: INV-002 Unverified property",
			"System ALWAYS stays consistent.",
			"- Test: ``",
			"- Property:   ",
		}, "\n"),
		"beta": strings.Join([]string{
			"## Invariants",
			"### Invariant: INV-001 Colliding identifier",
			"System NEVER leaks secrets.",
			"- Property: zero secret tokens in logs",
		}, "\n"),
	}

	invs, issues := ValidateInvariants(specs)
	if len(invs) != 3 {
		t.Fatalf("got %d invariants, want 3: %+v", len(invs), invs)
	}
	if len(issues) != 2 {
		t.Fatalf("got %d issues, want 2: %+v", len(issues), issues)
	}

	if issues[0].Code != InvariantIssueMissingVerification || issues[0].ID != "INV-002" || issues[0].Spec != "alpha" || issues[0].Line != 6 {
		t.Fatalf("unexpected issues[0]: %+v", issues[0])
	}
	if issues[1].Code != InvariantIssueDuplicateID || issues[1].ID != "INV-001" || issues[1].Spec != "beta" || issues[1].Line != 2 {
		t.Fatalf("unexpected issues[1]: %+v", issues[1])
	}
	if !strings.Contains(issues[1].Message, "alpha:2") {
		t.Fatalf("duplicate issue should reference first declaration alpha:2, got %q", issues[1].Message)
	}
}

func TestBundleValidateChecksInvariants(t *testing.T) {
	makeBundle := func(mailSpec string, extraSpecs map[string]string) Bundle {
		files := []File{
			{
				Path: "docs/adr/ADR-0001-export.md",
				Body: "---\nstatus: proposed\naffects_c4: [desk]\ncapabilities: [mail, audit]\n---\n# ADR-0001: Export\n",
			},
			{
				Path: manifest,
				Body: "components:\n  - {id: desk, capabilities: [mail, audit]}\n",
			},
			{
				Path: "openspec/changes/add-export/proposal.md",
				Body: proposalBody,
			},
			{
				Path: "openspec/changes/add-export/specs/mail/spec.md",
				Body: mailSpec,
			},
		}
		for capName, body := range extraSpecs {
			files = append(files, File{
				Path: "openspec/changes/add-export/specs/" + capName + "/spec.md",
				Body: body,
			})
		}
		slices.SortFunc(files, func(a, b File) int { return strings.Compare(a.Path, b.Path) })
		return Bundle{Change: "add-export", Files: files}
	}

	validSpec := deltaBody + "\n## Invariants\n\n### Invariant: INV-001 Export determinism\nSystem ALWAYS produces identical bytes for identical inputs.\n- Property: export(x) == export(x)\n"
	validBundle := makeBundle(validSpec, nil)
	if err := validBundle.Validate("VRN-101"); err != nil {
		t.Fatalf("valid bundle with INV-001 failed validation: %v", err)
	}

	missingBindingSpec := deltaBody + "\n## Invariants\n\n### Invariant: INV-001 Missing binding\nSystem MUST preserve ordering.\n"
	missingBundle := makeBundle(missingBindingSpec, nil)
	err := missingBundle.Validate("VRN-101")
	if err == nil || !strings.Contains(err.Error(), InvariantIssueMissingVerification) {
		t.Fatalf("expected %s error, got %v", InvariantIssueMissingVerification, err)
	}

	dupBundle := makeBundle(validSpec, map[string]string{
		"audit": deltaBody + "\n## Invariants\n\n### Invariant: INV-001 Duplicate across specs\nSystem NEVER drops audit records.\n- Test: `internal/audit/audit_test.go#TestNeverDrops`\n",
	})
	err = dupBundle.Validate("VRN-101")
	if err == nil || !strings.Contains(err.Error(), InvariantIssueDuplicateID) {
		t.Fatalf("expected %s error, got %v", InvariantIssueDuplicateID, err)
	}
}
