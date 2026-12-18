package agentcli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"vernier/internal/openspec"
)

func writeSpecValidateFixture(t *testing.T, adrBody string) string {
	t.Helper()
	dir := t.TempDir()
	write := func(rel, body string) {
		t.Helper()
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("openspec/architecture.yaml", `system: {id: vernier, name: Vernier}
people: [{id: dev, name: Dev}]
external: [{id: ext, name: Ext}]
containers: [{id: cli, name: CLI}]
components:
  - {id: agent, name: Agent, container: cli, capabilities: [mail], code: [cmd/vrn]}
relations:
  - {from: dev, to: cli, label: Uses}
traces:
  - {component: agent, file: cmd/vrn/main.go, symbol: Run, test: cmd/vrn/main_test.go#TestMail}
`)
	write("openspec/specs/mail/spec.md", "## Requirements\n\n### Requirement: Mail\nSystem SHALL deliver mail.\n#### Scenario: Basic\n- **WHEN** sent\n- **THEN** delivered\n- Test: `cmd/vrn/main_test.go#TestMail`\n")
	write("cmd/vrn/main.go", "package main\n\nfunc Run() {}\n")
	write("cmd/vrn/main_test.go", "package main\n\nimport \"testing\"\n\nfunc TestMail(t *testing.T) {}\n")
	write("docs/adr/ADR-0001-base.md", "---\nstatus: accepted\naffects_c4: [agent]\ncapabilities: [mail]\n---\n# ADR-0001: Base\n")
	write("docs/adr/ADR-0002-test.md", adrBody)
	return dir
}

func TestSpecValidateHistoricalADRWarnings(t *testing.T) {
	dir := writeSpecValidateFixture(t,
		"---\nstatus: accepted\naffects_c4: [agent]\ncapabilities: [mail]\n---\n# ADR-0002: Historical\n\n"+
			"Links [Base](ADR-0001-base.md) and references `cmd/vrn/main.go`, `cmd/ctx`, and `cmd/ctx-agent/hook_test.go`.\n",
	)
	out, err := specValidateCommand(dir, "")
	if err != nil {
		t.Fatalf("specValidateCommand returned error on historical backtick paths: %v", err)
	}
	if valid, _ := out["valid"].(bool); !valid {
		t.Fatalf("expected valid=true, got %+v", out)
	}
	warnings, ok := out["warnings"].([]openspec.ADRReferenceWarning)
	if !ok || len(warnings) != 2 {
		t.Fatalf("expected 2 structured warnings, got %#v", out["warnings"])
	}
	if warnings[0].Code != "adr.missing-path" || warnings[0].ADR != "ADR-0002" || warnings[0].Path != "cmd/ctx" ||
		warnings[1].Path != "cmd/ctx-agent/hook_test.go" {
		t.Fatalf("unexpected warnings: %+v", warnings)
	}
}

func TestSpecValidateCleanADRHasNoWarnings(t *testing.T) {
	dir := writeSpecValidateFixture(t,
		"---\nstatus: accepted\naffects_c4: [agent]\ncapabilities: [mail]\n---\n# ADR-0002: Clean\n\n"+
			"Links [Base](ADR-0001-base.md) and references `cmd/vrn/main.go`.\n",
	)
	out, err := specValidateCommand(dir, "")
	if err != nil {
		t.Fatalf("specValidateCommand failed on clean ADR: %v", err)
	}
	if _, hasWarnings := out["warnings"]; hasWarnings {
		t.Fatalf("expected no warnings key on clean ADR, got %+v", out["warnings"])
	}
}

func TestSpecValidateRejectsBrokenLinksAndTraversal(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{
			name: "broken relative md link",
			body: "---\nstatus: accepted\naffects_c4: [agent]\ncapabilities: [mail]\n---\n# ADR-0002: Broken Link\n\nSee [Missing](ADR-9999-missing.md).\n",
		},
		{
			name: "backtick traversal",
			body: "---\nstatus: accepted\naffects_c4: [agent]\ncapabilities: [mail]\n---\n# ADR-0002: Backtick Traversal\n\nSee `docs/../../etc/passwd`.\n",
		},
		{
			name: "relative link traversal",
			body: "---\nstatus: accepted\naffects_c4: [agent]\ncapabilities: [mail]\n---\n# ADR-0002: Link Traversal\n\nSee [Escape](../../../escape.md).\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := writeSpecValidateFixture(t, tc.body)
			out, err := specValidateCommand(dir, "")
			if err == nil {
				t.Fatalf("expected error for %s, got out=%+v", tc.name, out)
			}
			if valid, _ := out["valid"].(bool); valid {
				t.Fatalf("expected valid=false for %s, got %+v", tc.name, out)
			}
			if errMsg, _ := out["error"].(string); !strings.Contains(errMsg, "ADR-0002") {
				t.Fatalf("expected ADR-0002 in error message, got %q", errMsg)
			}
		})
	}
}
