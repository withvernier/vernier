package transaction_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"vernier/internal/desk/dbgen"
)

func TestBuildSubmitAutonomyInputPassesArchGatesWithCapabilitiesAndCtxIgnore(t *testing.T) {
	f := newProjectFixture(t)
	ctx := t.Context()
	repo := f.app.repos[f.app.project]
	taskID := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Architecture gates"}, 200)

	const largeFile = "demo/legacy.go"
	for path, body := range map[string]string{
		".ctxignore":   largeFile + "\n",
		"go.mod":       "module example.com/archgates\n",
		"demo/demo.go": "package demo\n\nfunc Value() int { return 1 }\n",
		largeFile:      "package demo\n" + strings.Repeat("// Legacy implementation.\n", 601),
		"openspec/architecture.yaml": `system: {id: example, name: Example}
people: [{id: developer, name: Developer}]
external: [{id: repository, name: Repository}]
containers: [{id: server, name: Server}]
components:
  - id: demo
    name: Demo
    container: server
    code: [demo]
    capabilities: [demo-value]
relations: [{from: developer, to: server, label: Uses}]
traces: [{component: demo, file: demo/demo.go, symbol: Value, test: "demo/demo_test.go#TestValue"}]
`,
		"openspec/specs/demo-value/spec.md": `# Demo value

## Requirements

### Requirement: Demo value

The demo SHALL return a value of one.

#### Scenario: Reading the demo value

- **WHEN** a caller reads the demo value
- **THEN** the demo returns one
- Test: ` + "`demo/demo_test.go#TestValue`" + "\n",
	} {
		file := filepath.Join(repo.Path, path)
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	f.git("add", "--", ".")
	f.git("commit", "-m", "Add architecture, capability spec, and erosion exclusion")
	sha := f.git("rev-parse", "HEAD")

	tx, err := f.app.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	sub := dbgen.AutonomyGetSubmitContextRow{TaskID: taskID, Repo: repo.Key, Branch: "main"}
	in, _ := f.app.transactions().NewWork(ctx, tx).BuildSubmitAutonomyInput(taskID, Command{SHA: sha}, sub)
	if in.ReflexionPassed == nil || !*in.ReflexionPassed {
		t.Error("reflexion should pass with the committed architecture and capability spec")
	}
	if in.ErosionPassed == nil || !*in.ErosionPassed {
		t.Error("erosion should pass with the oversized file excluded by the committed .ctxignore")
	}
}
