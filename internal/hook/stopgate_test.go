package hook

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStopGatePassingAndFailingChecks(t *testing.T) {
	root := t.TempDir()
	ctxDir := filepath.Join(root, ".vrn")
	if err := os.MkdirAll(ctxDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Passing required check + failing optional check + passing arch_check => Passed == true.
	cfgJSON := `{
		"checks": [
			{"id": "ok-check", "argv": ["sh", "-c", "printf 'all green\\n'"], "timeout_sec": 10, "required": true},
			{"id": "opt-warn", "argv": ["sh", "-c", "printf 'optional warn\\n'; exit 1"], "timeout_sec": 10, "required": false}
		]
	}`
	if err := os.WriteFile(filepath.Join(ctxDir, "checks.json"), []byte(cfgJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	report := RunStopGate(context.Background(), StopGateConfig{
		WorkRoot: root,
		ArchCheck: func(context.Context, string) (string, error) {
			return "C4 ok", nil
		},
	})
	if !report.Passed {
		t.Fatalf("expected Passed=true, got %+v", report)
	}
	if len(report.Checks) != 3 {
		t.Fatalf("expected 3 check results, got %d", len(report.Checks))
	}
	if report.Checks[0].ID != "ok-check" || !report.Checks[0].Passed || report.Checks[0].ExitCode != 0 || !strings.HasPrefix(report.Checks[0].EvidenceRef, "sha256:") {
		t.Fatalf("unexpected ok-check result: %+v", report.Checks[0])
	}
	if report.Checks[1].ID != "opt-warn" || report.Checks[1].Passed || report.Checks[1].Required || report.Checks[1].ExitCode != 1 {
		t.Fatalf("unexpected opt-warn result: %+v", report.Checks[1])
	}
	if report.Checks[2].ID != "arch_check" || !report.Checks[2].Passed {
		t.Fatalf("unexpected arch_check result: %+v", report.Checks[2])
	}

	// Failing required check => Passed == false.
	failJSON := `{
		"checks": [
			{"id": "unit", "argv": ["sh", "-c", "echo 'FAIL TestBroken' >&2; exit 3"], "timeout_sec": 10, "required": true}
		]
	}`
	if err := os.WriteFile(filepath.Join(ctxDir, "checks.json"), []byte(failJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	failReport := RunStopGate(context.Background(), StopGateConfig{
		WorkRoot: root,
		ArchCheck: func(context.Context, string) (string, error) {
			return "C4 ok", nil
		},
	})
	if failReport.Passed {
		t.Fatalf("expected Passed=false, got %+v", failReport)
	}
	if failReport.Checks[0].ExitCode != 3 || !strings.Contains(failReport.Checks[0].OutputExcerpt, "FAIL TestBroken") {
		t.Fatalf("unexpected failing unit check: %+v", failReport.Checks[0])
	}
	reason, details := FormatStopFailure(failReport)
	if !strings.Contains(reason, "unit") || !strings.Contains(details, "FAIL TestBroken") {
		t.Fatalf("unexpected failure summary: %q / %q", reason, details)
	}
}

func TestStopGateMissingConfigStillRunsArchCheck(t *testing.T) {
	root := t.TempDir()

	passReport := RunStopGate(context.Background(), StopGateConfig{
		WorkRoot: root,
		ArchCheck: func(context.Context, string) (string, error) {
			return "C4 ok", nil
		},
	})
	if !passReport.Passed || len(passReport.Checks) != 1 || passReport.Checks[0].ID != "arch_check" {
		t.Fatalf("unexpected report without checks.json: %+v", passReport)
	}

	failArch := RunStopGate(context.Background(), StopGateConfig{
		WorkRoot: root,
		ArchCheck: func(context.Context, string) (string, error) {
			return "", errors.New("C4 trace missing")
		},
	})
	if failArch.Passed || len(failArch.Checks) != 1 || failArch.Checks[0].ID != "arch_check" || failArch.Checks[0].Passed {
		t.Fatalf("expected arch_check failure, got %+v", failArch)
	}
}

func TestStopGateInvalidConfigFailClosed(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"corrupt_json", `{not valid json`},
		{"unknown_field", `{"checks":[],"extra":1}`},
		{"bad_id", `{"checks":[{"id":"BAD ID","argv":["true"]}]}`},
		{"reserved_id", `{"checks":[{"id":"arch_check","argv":["true"]}]}`},
		{"duplicate_id", `{"checks":[{"id":"a","argv":["true"]},{"id":"a","argv":["true"]}]}`},
		{"empty_argv", `{"checks":[{"id":"a","argv":[]}]}`},
		{"timeout_too_large", `{"checks":[{"id":"a","argv":["true"],"timeout_sec":999}]}`},
		{"dir_escape", `{"checks":[{"id":"a","argv":["true"],"dir":"../outside"}]}`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			if err := os.MkdirAll(filepath.Join(root, ".vrn"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, ".vrn", "checks.json"), []byte(tc.body), 0o600); err != nil {
				t.Fatal(err)
			}
			report := RunStopGate(context.Background(), StopGateConfig{
				WorkRoot: root,
				ArchCheck: func(context.Context, string) (string, error) {
					return "ok", nil
				},
			})
			if report.Passed || len(report.Checks) != 1 || report.Checks[0].ID != "config_invalid" || report.Checks[0].Passed {
				t.Fatalf("%s: expected fail-closed config_invalid, got %+v", tc.name, report)
			}
		})
	}
}

func TestStopGateTimeoutFailClosed(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".vrn"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfgJSON := `{"checks":[{"id":"slow","argv":["sleep","5"],"timeout_sec":1,"required":true}]}`
	if err := os.WriteFile(filepath.Join(root, ".vrn", "checks.json"), []byte(cfgJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	report := RunStopGate(context.Background(), StopGateConfig{
		WorkRoot: root,
		ArchCheck: func(context.Context, string) (string, error) {
			return "ok", nil
		},
	})
	if report.Passed {
		t.Fatalf("expected timeout failure, got %+v", report)
	}
	if report.Checks[0].ID != "slow" || report.Checks[0].ExitCode != 124 || !strings.Contains(report.Checks[0].OutputExcerpt, "timeout") {
		t.Fatalf("unexpected timeout check result: %+v", report.Checks[0])
	}
}

func TestDefaultArchCheckRunsReflexion(t *testing.T) {
	root := t.TempDir()
	write := func(rel, body string) {
		t.Helper()
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	write("go.mod", "module example.com/demo\n\ngo 1.24\n")
	write("pkg/a/a.go", "package a\n\nimport _ \"example.com/demo/pkg/b\"\n\nfunc A() {}\n")
	write("pkg/a/a_test.go", "package a\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) {}\n")
	write("pkg/b/b.go", "package b\n\nfunc B() {}\n")
	write("openspec/specs/demo/spec.md", "## Requirements\n\n### Requirement: Demo\n\nSystem SHALL work.\n\n#### Scenario: Works\n\n- **WHEN** called\n- **THEN** ok\n- Test: `pkg/a/a_test.go#TestA`\n")
	write("docs/adr/ADR-0001-demo.md", "---\nstatus: accepted\naffects_c4: [comp-a]\ncapabilities: [demo]\n---\n# ADR-0001: Demo\n")
	archYAML := `system: {id: demo, name: Demo}
people:
  - {id: dev, name: Dev}
external:
  - {id: ext, name: Ext}
containers:
  - {id: app, name: App}
components:
  - id: comp-a
    name: Comp A
    container: app
    code: [pkg/a]
    capabilities: [demo]
  - id: comp-b
    name: Comp B
    container: app
    code: [pkg/b]
    capabilities: [demo]
relations:
  - {from: dev, to: comp-a, label: Uses}
traces:
  - {component: comp-a, file: pkg/a/a.go, symbol: A, test: pkg/a/a_test.go#TestA}
`
	write("openspec/architecture.yaml", archYAML)

	// Undeclared import comp-a -> comp-b must fail DefaultArchCheck via Reflexion.
	if _, err := DefaultArchCheck(context.Background(), root); err == nil || !strings.Contains(err.Error(), "reflexion") {
		t.Fatalf("expected reflexion divergence error, got %v", err)
	}

	// Declaring the relation makes DefaultArchCheck pass.
	write("openspec/architecture.yaml", strings.Replace(
		archYAML,
		"  - {from: dev, to: comp-a, label: Uses}\n",
		"  - {from: dev, to: comp-a, label: Uses}\n  - {from: comp-a, to: comp-b, label: Imports}\n",
		1,
	))
	summary, err := DefaultArchCheck(context.Background(), root)
	if err != nil || !strings.Contains(summary, "reflexion ok") {
		t.Fatalf("expected DefaultArchCheck pass with reflexion ok, got summary=%q err=%v", summary, err)
	}
}
