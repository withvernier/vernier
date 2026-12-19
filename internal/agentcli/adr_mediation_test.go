package agentcli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"vernier/internal/agentcli/ops"
	"vernier/internal/openspec"
)

func writeADRFixtureRepo(t *testing.T, includeLegacyADR bool) string {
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
	write("go.mod", "module example.com/adrmed\n\ngo 1.24\n")
	write("openspec/architecture.yaml", `system: {id: demo, name: Demo}
people: [{id: dev, name: Dev}]
external: [{id: ext, name: Ext}]
containers: [{id: app, name: App}]
components:
  - {id: core, name: Core, container: app, code: [internal/core], capabilities: [mail]}
  - {id: legacy, name: Legacy, container: app, code: [internal/legacy], capabilities: [mail]}
relations:
  - {from: dev, to: app, label: Uses}
traces:
  - {component: core, file: internal/core/core.go, symbol: Run, test: internal/core/core_test.go#TestCore}
`)
	write("openspec/specs/mail/spec.md", "## Requirements\n\n### Requirement: Mail\nSystem SHALL send mail.\n#### Scenario: Basic\n- **WHEN** invoked\n- **THEN** sends\n- Test: `internal/core/core_test.go#TestCore`\n")
	write("internal/core/core.go", "package core\n\nfunc Run() {}\n")
	write("internal/core/core_test.go", "package core\n\nimport \"testing\"\n\nfunc TestCore(t *testing.T) {}\n")
	write("internal/legacy/legacy.go", "package legacy\n\nfunc Old() {}\n")
	affects := "[core]"
	if includeLegacyADR {
		affects = "[core, legacy]"
	}
	write("docs/adr/ADR-0001-core.md", "---\nstatus: accepted\naffects_c4: "+affects+"\ncapabilities: [mail]\n---\n# ADR-0001: Core\n")
	return dir
}

func runGitFixture(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.invalid",
		"GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.invalid",
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestSpecValidateADRMediationJSONAndText(t *testing.T) {
	dir := writeADRFixtureRepo(t, false)
	t.Chdir(dir)

	// 1. JSON mode via RunAgent surfaces adr_mediation while remaining valid=true for brownfield.
	var jsonOut bytes.Buffer
	if err := RunAgent(t.Context(), "vrn", []string{"agent", "spec", "validate"}, nil, &jsonOut); err != nil {
		t.Fatalf("spec validate JSON failed: %v\nout=%s", err, jsonOut.String())
	}
	var parsed struct {
		Valid        bool                        `json:"valid"`
		ADRMediation openspec.ADRMediationReport `json:"adr_mediation"`
	}
	if err := json.Unmarshal(jsonOut.Bytes(), &parsed); err != nil {
		t.Fatalf("unmarshal spec validate output: %v\n%s", err, jsonOut.String())
	}
	if !parsed.Valid || parsed.ADRMediation.OK || parsed.ADRMediation.ComponentsUnmediated != 1 || parsed.ADRMediation.PairsUnmediated != 1 {
		t.Fatalf("unexpected spec validate adr_mediation payload: %+v", parsed)
	}

	// 2. Text mode via --text surfaces summary and findings.
	var textOut bytes.Buffer
	if err := RunAgent(t.Context(), "vrn", []string{"agent", "spec", "validate", "--text"}, nil, &textOut); err != nil {
		t.Fatalf("spec validate --text failed: %v\nout=%s", err, textOut.String())
	}
	txt := textOut.String()
	for _, needle := range []string{"spec validate: valid=true", "adr_mediation: WARN", openspec.RuleC4MissingADR, openspec.RuleC4UnmediatedCapability} {
		if !strings.Contains(txt, needle) {
			t.Fatalf("expected %q in text output:\n%s", needle, txt)
		}
	}
}

func TestDoctorADRMediationCheck(t *testing.T) {
	// 1. Unmediated component -> warning status.
	warnRepo := writeADRFixtureRepo(t, false)
	warnCheck := ops.CheckADRMediation(warnRepo)
	if ok, _ := warnCheck["ok"].(bool); ok {
		t.Fatalf("expected adr_mediation ok=false with unmediated component, got %+v", warnCheck)
	}
	if warnCheck["status"] != "warning" || warnCheck["warning"] != true {
		t.Fatalf("expected warning status in doctor adr_mediation, got %+v", warnCheck)
	}
	if warnCheck["components_unmediated"] != 1 || warnCheck["pairs_unmediated"] != 1 {
		t.Fatalf("unexpected counts in doctor adr_mediation: %+v", warnCheck)
	}

	// 2. 100% mediated -> clear/ok status.
	cleanRepo := writeADRFixtureRepo(t, true)
	cleanCheck := ops.CheckADRMediation(cleanRepo)
	if ok, _ := cleanCheck["ok"].(bool); !ok || cleanCheck["status"] != "ok" || cleanCheck["warning"] != false {
		t.Fatalf("expected clean adr_mediation ok=true, got %+v", cleanCheck)
	}

	// 3. Wired into `vrn agent doctor` JSON output.
	t.Chdir(cleanRepo)
	var out bytes.Buffer
	if err := RunAgent(t.Context(), "vrn", []string{"agent", "-port", "1", "doctor"}, nil, &out); err != nil {
		t.Fatalf("doctor command failed: %v", err)
	}
	var rep struct {
		Checks struct {
			ADRMediation struct {
				OK                   bool   `json:"ok"`
				Status               string `json:"status"`
				ComponentsTotal      int    `json:"components_total"`
				ComponentsUnmediated int    `json:"components_unmediated"`
			} `json:"adr_mediation"`
		} `json:"checks"`
	}
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("unmarshal doctor JSON: %v\n%s", err, out.String())
	}
	if !rep.Checks.ADRMediation.OK || rep.Checks.ADRMediation.Status != "ok" || rep.Checks.ADRMediation.ComponentsTotal != 2 || rep.Checks.ADRMediation.ComponentsUnmediated != 0 {
		t.Fatalf("unexpected doctor checks.adr_mediation: %+v", rep.Checks.ADRMediation)
	}
}

func TestArchCheckReflexionStrictBrownfieldRatchet(t *testing.T) {
	repo := writeADRFixtureRepo(t, false)
	runGitFixture(t, repo, "init", "-b", "main")
	runGitFixture(t, repo, "add", ".")
	runGitFixture(t, repo, "commit", "-m", "baseline brownfield with legacy unmediated component")
	baseSHA := runGitFixture(t, repo, "rev-parse", "HEAD")

	// 1. Existing unmediated component `legacy` already in base -> strict reflexion PASSES.
	if _, err := archCheckCommand([]string{"-reflexion", "-strict", "-dir", repo}); err != nil {
		t.Fatalf("expected strict reflexion to allow existing brownfield component, got %v", err)
	}

	// 2. Add a NEW C4 component `billing` on a feature branch without any active ADR -> strict reflexion FAILS.
	runGitFixture(t, repo, "checkout", "-b", "feat/add-billing")
	writeTestFile(t, repo, "internal/billing/billing.go", "package billing\n\nfunc Charge() {}\n")
	writeTestFile(t, repo, "openspec/architecture.yaml", `system: {id: demo, name: Demo}
people: [{id: dev, name: Dev}]
external: [{id: ext, name: Ext}]
containers: [{id: app, name: App}]
components:
  - {id: core, name: Core, container: app, code: [internal/core], capabilities: [mail]}
  - {id: legacy, name: Legacy, container: app, code: [internal/legacy], capabilities: [mail]}
  - {id: billing, name: Billing, container: app, code: [internal/billing], capabilities: [mail]}
relations:
  - {from: dev, to: app, label: Uses}
traces:
  - {component: core, file: internal/core/core.go, symbol: Run, test: internal/core/core_test.go#TestCore}
`)

	// Uncommitted addition fails strict reflexion.
	outFail, err := archCheckCommand([]string{"-reflexion", "-strict", "-dir", repo})
	if err == nil || !strings.Contains(err.Error(), "billing") {
		t.Fatalf("expected brownfield ratchet failure for new unmediated component billing, got err=%v out=%+v", err, outFail)
	}
	if ok, _ := outFail["ok"].(bool); ok {
		t.Fatalf("expected ok=false in reflexion output, got %+v", outFail)
	}

	// Report-only mode surfaces ratchet report without failing.
	outReportOnly, err := archCheckCommand([]string{"-reflexion", "-report-only", "-dir", repo})
	if err != nil {
		t.Fatalf("expected --report-only not to fail, got %v", err)
	}
	if _, hasRatchet := outReportOnly["adr_mediation_ratchet"]; !hasRatchet {
		t.Fatalf("expected adr_mediation_ratchet in report-only output, got %+v", outReportOnly)
	}

	// Commit on feature branch: merge-base against main STILL catches new unmediated `billing`.
	runGitFixture(t, repo, "add", ".")
	runGitFixture(t, repo, "commit", "-m", "add billing without ADR")
	if _, err := archCheckCommand([]string{"-reflexion", "-strict", "-dir", repo}); err == nil || !strings.Contains(err.Error(), "billing") {
		t.Fatalf("expected committed feature branch without ADR to fail strict reflexion, got %v", err)
	}

	// Explicit -base also catches it.
	if _, err := archCheckCommand([]string{"-reflexion", "-strict", "-base", baseSHA, "-dir", repo}); err == nil || !strings.Contains(err.Error(), "billing") {
		t.Fatalf("expected explicit -base strict reflexion to fail, got %v", err)
	}

	// Superseded ADR must NOT satisfy the ratchet.
	writeTestFile(t, repo, "docs/adr/ADR-0002-billing.md", "---\nstatus: superseded\naffects_c4: [billing]\ncapabilities: [mail]\n---\n# ADR-0002: Billing\n")
	if _, err := archCheckCommand([]string{"-reflexion", "-strict", "-dir", repo}); err == nil || !strings.Contains(err.Error(), "billing") {
		t.Fatalf("expected superseded ADR to fail ratchet, got %v", err)
	}

	// Active (proposed) ADR covering billing satisfies the ratchet while legacy remains unmediated!
	writeTestFile(t, repo, "docs/adr/ADR-0002-billing.md", "---\nstatus: proposed\naffects_c4: [billing]\ncapabilities: [mail]\n---\n# ADR-0002: Billing\n")
	if _, err := archCheckCommand([]string{"-reflexion", "-strict", "-dir", repo}); err != nil {
		t.Fatalf("expected strict reflexion to pass once billing is covered by active ADR, got %v", err)
	}
}

func TestPlanPreflightArchitectureRatchet(t *testing.T) {
	repo := writeADRFixtureRepo(t, false)
	runGitFixture(t, repo, "init", "-b", "main")
	runGitFixture(t, repo, "add", ".")
	runGitFixture(t, repo, "commit", "-m", "base")

	// Add a new unmediated component in working tree.
	writeTestFile(t, repo, "internal/billing/billing.go", "package billing\n\nfunc Charge() {}\n")
	writeTestFile(t, repo, "openspec/architecture.yaml", `system: {id: demo, name: Demo}
people: [{id: dev, name: Dev}]
external: [{id: ext, name: Ext}]
containers: [{id: app, name: App}]
components:
  - {id: core, name: Core, container: app, code: [internal/core], capabilities: [mail]}
  - {id: legacy, name: Legacy, container: app, code: [internal/legacy], capabilities: [mail]}
  - {id: billing, name: Billing, container: app, code: [internal/billing], capabilities: [mail]}
relations:
  - {from: dev, to: app, label: Uses}
traces:
  - {component: core, file: internal/core/core.go, symbol: Run, test: internal/core/core_test.go#TestCore}
`)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet && r.URL.Path == "/api/state" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"project": "demo",
				"repos":   map[string]any{"demo": map[string]any{"path": repo}},
				"data": map[string]any{
					"rev": 5,
					"tasks": []map[string]any{
						{"id": "t-1", "number": 10, "kind": "work", "state": "new", "title": "Add billing", "repo": "demo", "branch": "main"},
					},
				},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"request": 12})
	}))
	defer srv.Close()
	port := strings.TrimPrefix(srv.URL, "http://127.0.0.1:")

	// 1. Plan touching openspec/architecture.yaml with new unmediated `billing` fails preflight.
	var out bytes.Buffer
	err := RunAgent(t.Context(), "vrn", []string{
		"agent", "-port", port, "plan", "VRN-10", "-rev", "5",
		"-row", "Add billing component",
		"-path", "openspec/architecture.yaml",
		"-path", "internal/billing/billing.go",
	}, strings.NewReader(""), &out)
	if err == nil || !strings.Contains(err.Error(), "billing") {
		t.Fatalf("expected plan preflight ratchet failure for billing, got err=%v out=%s", err, out.String())
	}

	// 2. Add active ADR covering billing -> plan succeeds!
	writeTestFile(t, repo, "docs/adr/ADR-0002-billing.md", "---\nstatus: accepted\naffects_c4: [billing]\ncapabilities: [mail]\n---\n# ADR-0002: Billing\n")
	out.Reset()
	err = RunAgent(t.Context(), "vrn", []string{
		"agent", "-port", port, "plan", "VRN-10", "-rev", "5",
		"-row", "Add billing component",
		"-path", "openspec/architecture.yaml",
		"-path", "internal/billing/billing.go",
		"-path", "docs/adr/ADR-0002-billing.md",
	}, strings.NewReader(""), &out)
	if err != nil {
		t.Fatalf("expected plan to succeed once billing has active ADR, got %v\nout=%s", err, out.String())
	}
}
