package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"vernier/internal/desk"
	"vernier/internal/openspec"
)

func TestCatalogCommands(t *testing.T) {
	t.Chdir("../..")
	for _, tc := range []struct{ args, want string }{
		{"spec validate", "scenarios"}, {"spec list", "spec-governance"}, {"spec show worktree-git", "## Requirements"},
		{"adr list", "ADR-0005"}, {"adr show ADR-0003", "affects_c4"},
		{"arch trace ADR-0005", "TestBundle"}, {"arch trace internal/openspec/bundle.go", "spec-governance"},
		{"arch trace internal/openspec/", "spec-governance"},
		{"arch trace spec-governance", "CheckPinnedFiles"}, {"arch trace", "people"},
	} {
		var out bytes.Buffer
		if err := run(t.Context(), strings.Fields(tc.args), nil, &out); err != nil || !strings.Contains(out.String(), tc.want) {
			t.Fatalf("%s: %v, missing %s", tc.args, err, tc.want)
		}
	}
	for _, args := range []string{"spec show ../x", "adr show mail", "arch trace internal/desk/missing.go", "spec validate archive"} {
		var out bytes.Buffer
		if run(t.Context(), strings.Fields(args), nil, &out) == nil || out.Len() != 0 {
			t.Fatal(args)
		}
	}
}

func TestAgentOpenSpecDraft(t *testing.T) {
	original, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	srv, repo := workflowDesk(t)
	port := srv.Listener.Addr().(*net.TCPAddr).Port
	cli := func(args ...string) workflowReply {
		t.Helper()
		var buf bytes.Buffer
		if err := run(t.Context(), append([]string{"-port", strconv.Itoa(port)}, args...), nil, &buf); err != nil {
			t.Fatal(args, err)
		}
		var r workflowReply
		if err := json.Unmarshal(buf.Bytes(), &r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	user := localOperator(port)
	t.Cleanup(user.http.CloseIdleConnections)
	brief := cli("brief")
	raw, _ := json.Marshal(desk.Command{Action: "create", Rev: brief.Rev, Title: "Check export", Repo: brief.Project})
	if err := user.exchange(t.Context(), raw, &struct{}{}); err != nil {
		t.Fatal(err)
	}
	task := cli("inbox").change(t, "task", 0, "needs_plan").Task
	draft := t.TempDir()
	const source = "openspec/changes/archive/2026-12-13-guard-worktree-writes/"
	const target = "openspec/changes/check-export/"
	files := map[string]string{"openspec/architecture.yaml": "openspec/architecture.yaml", "docs/adr/ADR-0003-worktree-boundary.md": "docs/adr/ADR-0003-worktree-boundary.md"}
	for _, name := range []string{"proposal.md", "design.md", "tasks.md", "specs/worktree-git/spec.md"} {
		files[target+name] = source + name
	}
	for dest, from := range files {
		data, err := os.ReadFile(filepath.Join(original, from))
		if err != nil {
			t.Fatal(err)
		}
		name := filepath.Join(draft, dest)
		if err = os.MkdirAll(filepath.Dir(name), 0700); err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(name, bytes.ReplaceAll(data, []byte("CTX-110"), []byte(task)), 0600); err != nil {
			t.Fatal(err)
		}
	}
	plan := cli("plan", task, "-rev", fmt.Sprint(cli("next", task).Rev), "-change", "check-export", "-draft", draft, "-row", "Verify", "-path", "openspec/", "-path", "docs/adr/")
	if _, err := os.Stat(filepath.Join(repo, "openspec")); !os.IsNotExist(err) {
		t.Fatal("plan wrote into worktree")
	}
	if err := os.WriteFile(filepath.Join(draft, target+"proposal.md"), []byte("modified"), 0600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := run(t.Context(), []string{"-port", strconv.Itoa(port), "review", fmt.Sprint(plan.Request)}, nil, &out); err != nil {
		t.Fatal(err)
	}
	var result struct {
		OpenSpec *openspec.Bundle
		Spec     string
	}
	if err := json.Unmarshal(out.Bytes(), &result); err != nil || result.OpenSpec == nil || result.OpenSpec.Validate(task) != nil || result.OpenSpec.Markdown() != result.Spec || len(result.OpenSpec.Files) != 4 {
		t.Fatalf("invalid archived input: %v", err)
	}
}

func TestArchCheckErosionAndCtxIgnore(t *testing.T) {
	dir := t.TempDir()
	write := func(rel, body string) {
		t.Helper()
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}

	write("ok.go", "package demo\n\nfunc Small() int { return 42 }\n")

	var big strings.Builder
	big.WriteString("package gen\n\nfunc VeryLong(v int) int {\n")
	for i := 0; i < 25; i++ {
		fmt.Fprintf(&big, "\tv += %d\n", i+1)
	}
	big.WriteString("\treturn v\n}\n")
	write("gen/long.go", big.String())

	dup := `package dup

func Work%s(x int) int {
	a := x + 1
	b := a * 2
	c := b + 3
	d := c * 4
	e := d + 5
	f := e * 6
	g := f + 7
	return g
}
`
	write("dup/one.go", fmt.Sprintf(dup, "One"))
	write("dup/two.go", fmt.Sprintf(dup, "Two"))

	t.Chdir(dir)

	// Without .ctxignore: arch check -erosion must fail with non-nil error AND emit structured JSON report.
	var failOut bytes.Buffer
	err := run(t.Context(), []string{"arch", "check", "-erosion", "-max-func-lines", "15", "-max-file-lines", "20", "-max-clone-ratio", "0.15"}, nil, &failOut)
	if err == nil {
		t.Fatalf("expected erosion budget failure, got nil; out=%s", failOut.String())
	}
	var report openspec.ErosionReport
	if decErr := json.Unmarshal(failOut.Bytes(), &report); decErr != nil {
		t.Fatalf("failed to parse erosion JSON report: %v\nraw=%s", decErr, failOut.String())
	}
	if report.OK || len(report.Violations) < 3 {
		t.Fatalf("expected >=3 violations (func_lines, file_lines, clone_ratio), got %+v", report)
	}

	// Add .ctxignore excluding gen/ and dup/: arch check -erosion must pass.
	write(".ctxignore", "gen/\ndup/\n")
	var passOut bytes.Buffer
	if err := run(t.Context(), []string{"arch", "check", "-erosion", "-max-func-lines", "15", "-max-file-lines", "20", "-max-clone-ratio", "0.15"}, nil, &passOut); err != nil {
		t.Fatalf("expected erosion check to pass after .ctxignore, got %v\nout=%s", err, passOut.String())
	}
	var passReport openspec.ErosionReport
	if decErr := json.Unmarshal(passOut.Bytes(), &passReport); decErr != nil {
		t.Fatalf("failed to parse passing erosion JSON report: %v", decErr)
	}
	if !passReport.OK || len(passReport.Violations) != 0 || passReport.Metrics.FilesChecked != 1 {
		t.Fatalf("unexpected passing erosion report: %+v", passReport)
	}
}

func seedReflexionCatalog(t *testing.T, dir string) {
	t.Helper()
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

	write("go.mod", "module example.com/reflex\n\ngo 1.26\n")
	write("docs/adr/ADR-0001-demo.md", `---
status: accepted
affects_c4: [comp-a]
capabilities: [demo]
---

# ADR-0001: Demo

## Context

Demo ADR.
`)
	write("openspec/specs/demo/spec.md", "# Demo\n\n## Purpose\n\nDemo spec.\n\n## Requirements\n\n### Requirement: Demo behavior\n\nSystem SHALL work.\n\n#### Scenario: Basic run\n\n- **WHEN** invoked\n- **THEN** returns value\n- Test: `internal/a/a_test.go#TestRun`\n")
	write("openspec/architecture.yaml", `system: {id: demo-sys, name: Demo System}
people:
  - {id: dev, name: Developer}
external:
  - {id: ext, name: External}
containers:
  - {id: app, name: App}
components:
  - id: comp-a
    name: Comp A
    container: app
    code: [internal/a]
    capabilities: [demo]
  - id: comp-b
    name: Comp B
    container: app
    code: [internal/b]
    capabilities: [demo]
  - id: comp-c
    name: Comp C
    container: app
    code: [internal/c]
    capabilities: [demo]
relations:
  - {from: dev, to: app, label: Uses app}
  - {from: comp-a, to: comp-b, label: Calls B}
  - {from: comp-b, to: comp-c, label: Calls C}
  - {from: comp-c, to: ext, label: Calls external}
traces:
  - {component: comp-a, file: internal/a/a.go, symbol: Run, test: internal/a/a_test.go#TestRun}
`)
	write("internal/a/a.go", `package a

import (
	"example.com/reflex/internal/b"
	"example.com/reflex/internal/c"
)

func Run() int { return b.Val() + c.Val() }
`)
	write("internal/a/a_test.go", `package a

import "testing"

func TestRun(t *testing.T) {}
`)
	write("internal/b/b.go", "package b\n\nfunc Val() int { return 1 }\n")
	write("internal/c/c.go", "package c\n\nfunc Val() int { return 2 }\n")
}

func TestArchCheckReflexion(t *testing.T) {
	dir := t.TempDir()
	seedReflexionCatalog(t, dir)

	// Report-only mode succeeds and reports convergence, divergence, and absence.
	assertReflexionReportsDivergence(t, dir)

	// Remove undeclared import: strict mode passes.
	if err := os.WriteFile(filepath.Join(dir, "internal/a/a.go"), []byte(`package a

import "example.com/reflex/internal/b"

func Run() int { return b.Val() }
`), 0o600); err != nil {
		t.Fatal(err)
	}
	var cleanOut bytes.Buffer
	if err := run(t.Context(), []string{"arch", "check", "-reflexion", "-strict", "--full", "-dir", dir}, nil, &cleanOut); err != nil {
		t.Fatalf("expected clean strict reflexion check to pass, got %v\nout=%s", err, cleanOut.String())
	}
	var cleanReport openspec.ReflexionReport
	if err := json.Unmarshal(cleanOut.Bytes(), &cleanReport); err != nil {
		t.Fatalf("unmarshal clean reflexion report: %v", err)
	}
	if !cleanReport.OK || len(cleanReport.Divergences) != 0 || len(cleanReport.Convergences) != 1 {
		t.Fatalf("unexpected clean report: %+v", cleanReport)
	}
}

func assertReflexionReportsDivergence(t *testing.T, dir string) {
	t.Helper()
	var out bytes.Buffer
	if err := run(t.Context(), []string{"arch", "check", "-reflexion", "--report-only", "-dir", dir}, nil, &out); err != nil {
		t.Fatalf("arch check -reflexion failed: %v\nout=%s", err, out.String())
	}
	var report openspec.ReflexionReport
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatalf("unmarshal reflexion report: %v\nraw=%s", err, out.String())
	}
	if report.OK || report.ObservedEdges != 2 || len(report.Convergences) != 1 || len(report.Divergences) != 1 || len(report.Absences) != 1 {
		t.Fatalf("unexpected reflexion report: %+v", report)
	}
	if report.Divergences[0].From != "comp-a" || report.Divergences[0].To != "comp-c" {
		t.Fatalf("unexpected divergence: %+v", report.Divergences[0])
	}

	// Strict mode with divergence: returns error AND outputs JSON report.
	var strictOut bytes.Buffer
	err := run(t.Context(), []string{"arch", "check", "-reflexion", "-strict", "-dir", dir}, nil, &strictOut)
	if err == nil || !strings.Contains(err.Error(), "divergences") {
		t.Fatalf("expected strict divergence error, got %v; out=%s", err, strictOut.String())
	}
	var strictReport openspec.ReflexionReport
	if decErr := json.Unmarshal(strictOut.Bytes(), &strictReport); decErr != nil {
		t.Fatalf("unmarshal strict reflexion report: %v\nraw=%s", decErr, strictOut.String())
	}
	if strictReport.OK || len(strictReport.Divergences) != 1 {
		t.Fatalf("unexpected strict report: %+v", strictReport)
	}
}

func TestArchCheckErosionBaseComparison(t *testing.T) {
	repo := t.TempDir()
	write := func(rel, body string) {
		t.Helper()
		full := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	gitRun := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", repo}, args...)...)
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
	tsLines := func(n int) string {
		var b strings.Builder
		for i := range n {
			fmt.Fprintf(&b, "export const v_%d = %d;\n", i, i)
		}
		return b.String()
	}

	gitRun("init", "-b", "main")
	write("pkg/ok.go", "package pkg\n\nfunc Ok() int { return 1 }\n")
	write("web/src/legacy.tsx", tsLines(30))
	write("web/test/legacy.test.ts", tsLines(28))
	write("internal/desk/dbgen/q.sql.go", "// Code generated by sqlc. DO NOT EDIT.\npackage dbgen\n"+strings.Repeat("// line\n", 40))
	write("web/src/api/generated/desk.ts", "/**\n * Generated by orval v7.21.0\n * Do not edit manually.\n */\n"+tsLines(50))
	gitRun("add", ".")
	gitRun("commit", "-m", "base")
	baseSHA := gitRun("rev-parse", "HEAD")

	runErosion := func(extra ...string) (openspec.ErosionReport, error) {
		t.Helper()
		args := append([]string{"arch", "check", "-erosion", "--full", "-dir", repo, "-max-func-lines", "15", "-max-file-lines", "20", "-max-clone-ratio", "0.5"}, extra...)
		var out bytes.Buffer
		err := run(t.Context(), args, nil, &out)
		var rep openspec.ErosionReport
		if out.Len() > 0 {
			if decErr := json.Unmarshal(out.Bytes(), &rep); decErr != nil {
				t.Fatalf("decode erosion report: %v\nraw=%s", decErr, out.String())
			}
		}
		return rep, err
	}

	// 1) New violation blocks with file name and metric.
	write("web/src/new_big.ts", tsLines(24))
	rep, err := runErosion("-base", baseSHA)
	if err == nil || !strings.Contains(err.Error(), "web/src/new_big.ts") || !strings.Contains(err.Error(), "file_lines") {
		t.Fatalf("expected new violation error with file & metric, got err=%v rep=%+v", err, rep)
	}
	if rep.OK || len(rep.Violations) != 1 || rep.Violations[0].Status != "new" || rep.Metrics.FilesGenerated != 2 {
		t.Fatalf("unexpected new-violation report: %+v", rep)
	}
	_ = os.Remove(filepath.Join(repo, "web/src/new_big.ts"))

	// 2) Growth of existing violation blocks with file name and metric.
	write("web/src/legacy.tsx", tsLines(35))
	rep, err = runErosion("-base", baseSHA)
	if err == nil || !strings.Contains(err.Error(), "web/src/legacy.tsx") || !strings.Contains(err.Error(), "file_lines") {
		t.Fatalf("expected grown violation error with file & metric, got err=%v rep=%+v", err, rep)
	}
	if rep.OK || len(rep.Violations) != 1 || rep.Violations[0].Status != "grown" {
		t.Fatalf("unexpected grown report: %+v", rep)
	}

	// 3) Reduction of existing violation passes in -base mode; full mode still shows remainder.
	write("web/src/legacy.tsx", tsLines(25))
	rep, err = runErosion("-base", baseSHA)
	if err != nil || !rep.OK || len(rep.Violations) != 0 || len(rep.BaselineViolations) != 2 {
		t.Fatalf("expected pass on reduction with 2 baseline violations, got err=%v rep=%+v", err, rep)
	}
	if rep.Breakdown.Main.ReducedViolations != 1 || rep.Breakdown.Test.ExistingViolations != 1 {
		t.Fatalf("expected separate main/test breakdown, got %+v", rep.Breakdown)
	}
	fullRep, fullErr := runErosion()
	if fullErr == nil || fullRep.OK || len(fullRep.Violations) != 2 {
		t.Fatalf("full check must still report 2 remaining violations, got err=%v rep=%+v", fullErr, fullRep)
	}
}

func TestArchCheckErosionBaseErrorsAndQualityScript(t *testing.T) {
	repo := t.TempDir()
	gitRun := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", repo}, args...)...)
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
	gitRun("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("only readme\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitRun("add", "README.md")
	gitRun("commit", "-m", "empty source commit")
	emptyBase := gitRun("rev-parse", "HEAD")

	if err := os.WriteFile(filepath.Join(repo, "main.go"), []byte("package main\nfunc main() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"unavailable ref", []string{"arch", "check", "-erosion", "-dir", repo, "-base", "refs/heads/missing"}, "недоступен"},
		{"zero sha", []string{"arch", "check", "-erosion", "-dir", repo, "-base", strings.Repeat("0", 40)}, "нулевой SHA"},
		{"empty base comparison", []string{"arch", "check", "-erosion", "-dir", repo, "-base", emptyBase}, "empty file set"},
		{"base without erosion", []string{"arch", "check", "-dir", repo, "-base", emptyBase}, "только вместе с -erosion"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			err := run(t.Context(), tc.args, nil, &out)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("%s: got err=%v, want substring %q", tc.name, err, tc.want)
			}
		})
	}

	rootDir, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	scriptPath := filepath.Join(rootDir, "scripts", "check-quality.sh")
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"missing base flag", []string{scriptPath, "--skip-arch", "--skip-sync"}, "базовый коммит не указан"},
		{"unavailable base ref", []string{scriptPath, "--skip-arch", "--skip-sync", "--base", "refs/heads/definitely-missing"}, "недоступен"},
	} {
		t.Run("script_"+tc.name, func(t *testing.T) {
			cmd := exec.CommandContext(t.Context(), "sh", tc.args...)
			cmd.Env = append(os.Environ(), "VRN_QUALITY_BASE=")
			out, err := cmd.CombinedOutput()
			if err == nil || !strings.Contains(string(out), tc.want) {
				t.Fatalf("%s: err=%v out=%s, want substring %q", tc.name, err, string(out), tc.want)
			}
		})
	}
}

func TestCheckUIBuildDetectsEachStaleArtifactIndividually(t *testing.T) {
	rootDir, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	scriptBody, err := os.ReadFile(filepath.Join(rootDir, "scripts", "check-ui-build.sh"))
	if err != nil {
		t.Fatal(err)
	}
	fixture := t.TempDir()
	fakeBin := t.TempDir()
	writeFile := func(dir, rel, body string, mode os.FileMode) {
		t.Helper()
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(fixture, "scripts/check-ui-build.sh", string(scriptBody), 0o755)
	writeFile(fixture, "web/openapi.json", "{\"v\":1}\n", 0o600)
	writeFile(fixture, "web/src/api/generated/desk.ts", "// generated v1\n", 0o600)
	writeFile(fixture, "internal/desk/ui/placeholder.txt", "placeholder\n", 0o600)

	writeFile(fakeBin, "go", "#!/bin/sh\nif [ \"$1\" = \"run\" ] && [ \"$2\" = \"scripts/gen_openapi.go\" ] && [ \"$3\" = \"-out\" ]; then\n  printf '{\"v\":1}\\n' > \"$4\"\n  exit 0\nfi\nexit 1\n", 0o755)
	writeFile(fakeBin, "bun", `#!/bin/sh
if [ "$1" = "install" ]; then exit 0; fi
if [ "$1" = "x" ] && [ "$2" = "tsc" ]; then
  if [ -f src/broken.ts ]; then echo "tsc error" >&2; exit 1; fi
  exit 0
fi
if [ "$1" = "x" ] && [ "$2" = "vite" ] && [ "$3" = "build" ] && [ "$4" = "--outDir" ]; then
  out="$5"
  mkdir -p "$out"
  printf '<!doctype html>\n' > "$out/index.html"
  if [ ! -f src/missing-app.ts ]; then printf "console.log('v1');\n" > "$out/app.js"; fi
  printf 'body{}\n' > "$out/style.css"
  exit 0
fi
if [ "$1" = "run" ] && [ "$2" = "generate:api" ]; then
  mkdir -p src/api/generated
  printf '// generated v1\n' > src/api/generated/desk.ts
  exit 0
fi
exit 1
`, 0o755)

	runCheck := func() (string, error) {
		cmd := exec.CommandContext(t.Context(), "sh", filepath.Join(fixture, "scripts", "check-ui-build.sh"), "--all")
		cmd.Env = append(os.Environ(), "PATH="+fakeBin+string(os.PathListSeparator)+os.Getenv("PATH"))
		out, err := cmd.CombinedOutput()
		return string(out), err
	}

	if out, err := runCheck(); err != nil {
		t.Fatalf("clean fixture without internal/desk/ui/dist failed: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(fixture, "internal", "desk", "ui", "dist")); !os.IsNotExist(err) {
		t.Fatalf("check-ui-build.sh must build into temp outDir without creating internal/desk/ui/dist")
	}

	for _, tc := range []struct {
		name, file, stale, fresh, want string
		removeAfter                    bool
	}{
		{"stale openapi", "web/openapi.json", "{\"v\":0}\n", "{\"v\":1}\n", "OpenAPI", false},
		{"stale orval", "web/src/api/generated/desk.ts", "// stale client\n", "// generated v1\n", "Orval", false},
		{"broken ui tsc", "web/src/broken.ts", "const x: number = 'bad';\n", "", "UI", true},
		{"missing ui asset", "web/src/missing-app.ts", "// omit app.js\n", "", "UI", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writeFile(fixture, tc.file, tc.stale, 0o600)
			defer func() {
				if tc.removeAfter {
					_ = os.Remove(filepath.Join(fixture, filepath.FromSlash(tc.file)))
				} else {
					writeFile(fixture, tc.file, tc.fresh, 0o600)
				}
			}()
			out, err := runCheck()
			if err == nil || !strings.Contains(out, tc.want) {
				t.Fatalf("%s: expected error mentioning %q, got err=%v out=%s", tc.name, tc.want, err, out)
			}
			got, readErr := os.ReadFile(filepath.Join(fixture, filepath.FromSlash(tc.file)))
			if readErr != nil || string(got) != tc.stale {
				t.Fatalf("%s: check-ui-build.sh must not overwrite checkout file %s", tc.name, tc.file)
			}
		})
	}
}

func TestArchCheckStructuralDiagnosticsAndMaxNesting(t *testing.T) {
	dir := t.TempDir()
	seedReflexionCatalog(t, dir)
	if err := os.MkdirAll(filepath.Join(dir, "internal/b/sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "internal/b/sub/sub.go"), []byte("package sub\n\nfunc Val() int { return 1 }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "internal/a/a.go"), []byte("package a\n\nimport \"example.com/reflex/internal/b/sub\"\n\nfunc Run(x int) int {\n\tif x > 0 {\n\t\tif x > 1 { return sub.Val() }\n\t}\n\treturn 0\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var reflOut, fullOut, erosOut, failOut bytes.Buffer
	if err := run(t.Context(), []string{"arch", "check", "-reflexion", "-strict", "-dir", dir}, nil, &reflOut); err != nil || !strings.Contains(reflOut.String(), `"structural_diagnostics_count":1`) {
		t.Fatalf("expected structural_diagnostics_count in compact strict reflexion output: err=%v out=%s", err, reflOut.String())
	}
	if err := run(t.Context(), []string{"arch", "check", "-reflexion", "-strict", "--full", "-dir", dir}, nil, &fullOut); err != nil || !strings.Contains(fullOut.String(), `"structural_diagnostics"`) || !strings.Contains(fullOut.String(), `"internal_leak"`) {
		t.Fatalf("expected structural_diagnostics in full reflexion output: err=%v out=%s", err, fullOut.String())
	}
	if err := run(t.Context(), []string{"arch", "check", "-erosion", "-dir", dir}, nil, &erosOut); err != nil || !strings.Contains(erosOut.String(), `"max_nesting":2`) {
		t.Fatalf("expected max_nesting:2 in compact erosion metrics: err=%v out=%s", err, erosOut.String())
	}
	if err := run(t.Context(), []string{"arch", "check", "-erosion", "-max-nesting", "1", "-dir", dir}, nil, &failOut); err == nil || !strings.Contains(err.Error(), "func_nesting") {
		t.Fatalf("expected func_nesting error with -max-nesting 1: err=%v out=%s", err, failOut.String())
	}
}
