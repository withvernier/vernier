package agentcli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"vernier/internal/openspec"
)

func writeDeskSQLFixtureRepo(t *testing.T, legacySubpkgSQL string) string {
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
	write("go.mod", "module example.com/desksql\n\ngo 1.24\n")
	write("openspec/architecture.yaml", `system: {id: demo, name: Demo}
people: [{id: dev, name: Dev}]
external: [{id: ext, name: Ext}]
containers: [{id: app, name: App}]
components:
  - {id: desk, name: Desk, container: app, code: [internal/desk], capabilities: [desk]}
relations:
  - {from: dev, to: app, label: Uses}
traces:
  - {component: desk, file: internal/desk/api.go, symbol: Serve, test: internal/desk/api_test.go#TestDesk}
`)
	write("openspec/specs/desk/spec.md", "## Requirements\n\n### Requirement: Desk\nSystem SHALL serve desk.\n#### Scenario: Basic\n- **WHEN** invoked\n- **THEN** serves\n- Test: `internal/desk/api_test.go#TestDesk`\n")
	write("docs/adr/ADR-0001-desk.md", "---\nstatus: accepted\naffects_c4: [desk]\ncapabilities: [desk]\n---\n# ADR-0001: Desk\n")
	write("internal/desk/api.go", "package desk\n\nfunc Serve() {}\n")
	write("internal/desk/api_test.go", "package desk\n\nimport \"testing\"\n\nfunc TestDesk(t *testing.T) {}\n")
	if legacySubpkgSQL != "" {
		write("internal/desk/legacy/store.go", legacySubpkgSQL)
	} else {
		write("internal/desk/subpkg/store.go", "package subpkg\n\nfunc Load() string { return \"ok\" }\n")
	}
	return dir
}

func TestArchCheckReflexionStrictFailsOnDeskSubpkgInlineSQL(t *testing.T) {
	repo := writeDeskSQLFixtureRepo(t, "")
	t.Chdir(repo)

	// 1. Clean tree without git passes `vrn agent arch check -reflexion -strict`.
	var cleanOut bytes.Buffer
	if err := RunAgent(t.Context(), "vrn", []string{"agent", "arch", "check", "-reflexion", "-strict"}, nil, &cleanOut); err != nil {
		t.Fatalf("expected clean tree to pass strict reflexion, got err=%v out=%s", err, cleanOut.String())
	}

	// 2. Adding inline SQL in internal/desk/<subpkg>/*.go strictly fails `vrn agent arch check -reflexion -strict`.
	writeTestFile(t, repo, "internal/desk/subpkg/query.go", "package subpkg\n\nconst badQuery = `SELECT id, title FROM tasks WHERE id = $1`\n")

	var failOut bytes.Buffer
	err := RunAgent(t.Context(), "vrn", []string{"agent", "arch", "check", "-reflexion", "-strict"}, nil, &failOut)
	if err == nil {
		t.Fatalf("expected strict reflexion to fail on inline SQL in internal/desk/subpkg/query.go, got nil; out=%s", failOut.String())
	}
	if !strings.Contains(err.Error(), "internal/desk/subpkg/query.go") {
		t.Fatalf("expected error to reference internal/desk/subpkg/query.go, got %v", err)
	}

	var parsed struct {
		OK            bool                         `json:"ok"`
		DeskInlineSQL openspec.DeskInlineSQLReport `json:"desk_inline_sql"`
		Remediation   *openspec.Remediation        `json:"remediation"`
	}
	if uerr := json.Unmarshal(failOut.Bytes(), &parsed); uerr != nil {
		t.Fatalf("unmarshal arch check output: %v\nout=%s", uerr, failOut.String())
	}
	if parsed.OK || parsed.DeskInlineSQL.OK || len(parsed.DeskInlineSQL.Violations) != 1 {
		t.Fatalf("unexpected strict reflexion payload: %+v", parsed)
	}
	if parsed.DeskInlineSQL.Violations[0].File != "internal/desk/subpkg/query.go" {
		t.Fatalf("unexpected violation file: %+v", parsed.DeskInlineSQL.Violations[0])
	}
	if parsed.Remediation == nil || parsed.Remediation.RuleID != openspec.RuleDeskInlineSQL {
		t.Fatalf("expected remediation with rule %q, got %+v", openspec.RuleDeskInlineSQL, parsed.Remediation)
	}

	// 3. Report-only mode surfaces desk_inline_sql without returning an error.
	var reportOut bytes.Buffer
	if err := RunAgent(t.Context(), "vrn", []string{"agent", "arch", "check", "-reflexion", "-report-only"}, nil, &reportOut); err != nil {
		t.Fatalf("expected -report-only not to fail, got %v\nout=%s", err, reportOut.String())
	}
	if !strings.Contains(reportOut.String(), `"desk_inline_sql"`) {
		t.Fatalf("expected desk_inline_sql in -report-only output:\n%s", reportOut.String())
	}
}

func TestArchCheckReflexionStrictDeskInlineSQLGitRatchet(t *testing.T) {
	legacy := "package legacy\n\nconst q1 = `SELECT id FROM tasks WHERE id = $1`\n"
	repo := writeDeskSQLFixtureRepo(t, legacy)
	runGitFixture(t, repo, "init", "-b", "main")
	runGitFixture(t, repo, "add", ".")
	runGitFixture(t, repo, "commit", "-m", "baseline with legacy inline SQL")
	baseSHA := runGitFixture(t, repo, "rev-parse", "HEAD")

	// 1. Existing legacy SQL in base passes strict reflexion under git ratchet.
	if _, err := archCheckCommand([]string{"-reflexion", "-strict", "-dir", repo}); err != nil {
		t.Fatalf("expected strict reflexion to allow baseline inline SQL, got %v", err)
	}

	// 2. Feature branch: line shifts in legacy file and excluded paths still pass.
	runGitFixture(t, repo, "checkout", "-b", "feat/desk-sql")
	writeTestFile(t, repo, "internal/desk/legacy/store.go", "package legacy\n\n// shifted line\nconst q1 = `SELECT id FROM tasks WHERE id = $1`\n")
	writeTestFile(t, repo, "internal/desk/dbgen/queries.sql.go", "package dbgen\n\nconst q = `DELETE FROM tasks WHERE id = $1`\n")
	writeTestFile(t, repo, "internal/desk/pgops/backup_ops.go", "package pgops\n\nconst q = `CREATE TABLE foo (id int)`\n")
	writeTestFile(t, repo, "internal/desk/legacy/store_test.go", "package legacy\n\nconst q = `UPDATE tasks SET state = 'done'`\n")
	if _, err := archCheckCommand([]string{"-reflexion", "-strict", "-dir", repo}); err != nil {
		t.Fatalf("expected shifted baseline and excluded files to pass, got %v", err)
	}

	// 3. New inline SQL in internal/desk/<subpkg>/*.go fails uncommitted.
	writeTestFile(t, repo, "internal/desk/integrations/sync.go", "package integrations\n\nconst bad = `INSERT INTO runs (id) VALUES ($1)`\n")
	outFail, err := archCheckCommand([]string{"-reflexion", "-strict", "-dir", repo})
	if err == nil || !strings.Contains(err.Error(), "internal/desk/integrations/sync.go") {
		t.Fatalf("expected uncommitted subpkg inline SQL to fail, got err=%v out=%+v", err, outFail)
	}
	if ok, _ := outFail["ok"].(bool); ok {
		t.Fatalf("expected ok=false in output, got %+v", outFail)
	}

	// 4. Committed on feature branch: merge-base against main STILL fails.
	runGitFixture(t, repo, "add", ".")
	runGitFixture(t, repo, "commit", "-m", "introduce inline SQL in integrations")
	if _, err := archCheckCommand([]string{"-reflexion", "-strict", "-dir", repo}); err == nil || !strings.Contains(err.Error(), "internal/desk/integrations/sync.go") {
		t.Fatalf("expected committed feature branch inline SQL to fail against main merge-base, got %v", err)
	}

	// 5. Explicit -base also fails.
	if _, err := archCheckCommand([]string{"-reflexion", "-strict", "-base", baseSHA, "-dir", repo}); err == nil || !strings.Contains(err.Error(), "internal/desk/integrations/sync.go") {
		t.Fatalf("expected explicit -base strict reflexion to fail, got %v", err)
	}

	// 6. Removing the new inline SQL restores green strict reflexion.
	writeTestFile(t, repo, "internal/desk/integrations/sync.go", "package integrations\n\nfunc Sync() {}\n")
	if _, err := archCheckCommand([]string{"-reflexion", "-strict", "-dir", repo}); err != nil {
		t.Fatalf("expected strict reflexion to pass after removing new inline SQL, got %v", err)
	}
}
