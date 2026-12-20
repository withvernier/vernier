package agentcli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"vernier/internal/gitcheck"
)

func TestSpecListCompactAndFull(t *testing.T) {
	t.Chdir("../..")

	var compactOut bytes.Buffer
	if err := RunAgent(t.Context(), "vrn", []string{"agent", "spec", "list"}, strings.NewReader(""), &compactOut); err != nil {
		t.Fatalf("spec list compact failed: %v", err)
	}
	var compactPayload struct {
		Compact bool          `json:"compact"`
		Changes []string      `json:"changes"`
		Specs   []compactSpec `json:"specs"`
	}
	if err := json.Unmarshal(compactOut.Bytes(), &compactPayload); err != nil {
		t.Fatalf("unmarshal compact spec list: %v", err)
	}
	if !compactPayload.Compact || len(compactPayload.Specs) == 0 {
		t.Fatalf("expected compact=true and non-empty specs, got %+v", compactPayload)
	}
	if strings.Contains(compactOut.String(), `"scenarios":`) || strings.Contains(compactOut.String(), `"tests":`) {
		t.Fatalf("compact spec list must not dump scenario/test bodies: %s", compactOut.String()[:min(300, compactOut.Len())])
	}
	foundGov := false
	for _, s := range compactPayload.Specs {
		if s.Name == "spec-governance" {
			foundGov = true
			if s.RequirementsCount == 0 || s.ScenariosCount == 0 || len(s.Requirements) != s.RequirementsCount || s.Path == "" {
				t.Fatalf("invalid compact spec summary: %+v", s)
			}
		}
	}
	if !foundGov {
		t.Fatal("expected spec-governance in compact spec list")
	}

	for _, flag := range []string{"-full", "--full", "--full=true"} {
		var fullOut bytes.Buffer
		if err := RunAgent(t.Context(), "vrn", []string{"agent", "spec", "list", flag}, strings.NewReader(""), &fullOut); err != nil {
			t.Fatalf("spec list %s failed: %v", flag, err)
		}
		if !strings.Contains(fullOut.String(), `"scenarios":`) || !strings.Contains(fullOut.String(), `"tests":`) {
			t.Fatalf("spec list %s must include full scenarios and tests", flag)
		}
		if compactOut.Len()*3 >= fullOut.Len() {
			t.Fatalf("expected compact spec list (%d bytes) to be at least 3x smaller than full (%d bytes)", compactOut.Len(), fullOut.Len())
		}
	}

	var falseOut bytes.Buffer
	if err := RunAgent(t.Context(), "vrn", []string{"agent", "spec", "list", "-full=false"}, strings.NewReader(""), &falseOut); err != nil {
		t.Fatalf("spec list -full=false failed: %v", err)
	}
	if !strings.Contains(falseOut.String(), `"compact":true`) {
		t.Fatalf("expected compact output for -full=false")
	}

	for _, bad := range [][]string{{"agent", "spec", "list", "extra"}, {"agent", "spec", "list", "-unknown"}} {
		var errOut bytes.Buffer
		if err := RunAgent(t.Context(), "vrn", bad, strings.NewReader(""), &errOut); err == nil {
			t.Fatalf("expected error for %v", bad)
		}
	}
}

func TestArchTraceCompactAndFull(t *testing.T) {
	t.Chdir("../..")

	// 1. Unfiltered `arch trace`: compact omits full relations/traces arrays; -full restores them.
	var compactOut, fullOut bytes.Buffer
	if err := RunAgent(t.Context(), "vrn", []string{"agent", "arch", "trace"}, strings.NewReader(""), &compactOut); err != nil {
		t.Fatalf("arch trace compact failed: %v", err)
	}
	var compactArch struct {
		Compact      bool                `json:"compact"`
		Architecture compactArchitecture `json:"architecture"`
	}
	if err := json.Unmarshal(compactOut.Bytes(), &compactArch); err != nil {
		t.Fatalf("unmarshal compact arch trace: %v", err)
	}
	if !compactArch.Compact || compactArch.Architecture.RelationsCount == 0 || compactArch.Architecture.TracesCount == 0 || len(compactArch.Architecture.Components) == 0 || len(compactArch.Architecture.People) == 0 {
		t.Fatalf("unexpected compact arch summary: %+v", compactArch)
	}
	if strings.Contains(compactOut.String(), `"relations":[`) || strings.Contains(compactOut.String(), `"traces":[`) {
		t.Fatalf("compact arch trace must not dump full relations/traces arrays")
	}

	if err := RunAgent(t.Context(), "vrn", []string{"agent", "arch", "trace", "-full"}, strings.NewReader(""), &fullOut); err != nil {
		t.Fatalf("arch trace -full failed: %v", err)
	}
	if !strings.Contains(fullOut.String(), `"relations":[`) || !strings.Contains(fullOut.String(), `"traces":[`) {
		t.Fatalf("arch trace -full must include full relations and traces")
	}
	if compactOut.Len()*2 >= fullOut.Len() {
		t.Fatalf("expected compact arch trace (%d bytes) to be at least 2x smaller than full (%d bytes)", compactOut.Len(), fullOut.Len())
	}

	// 2. Filtered `arch trace desk`: compact keeps component_traces & adrs while compacting specs.
	var deskCompact, deskFullBefore, deskFullAfter bytes.Buffer
	if err := RunAgent(t.Context(), "vrn", []string{"agent", "arch", "trace", "desk"}, strings.NewReader(""), &deskCompact); err != nil {
		t.Fatalf("arch trace desk compact failed: %v", err)
	}
	if !strings.Contains(deskCompact.String(), `"compact":true`) || !strings.Contains(deskCompact.String(), `"component_traces":[`) {
		t.Fatalf("expected compact=true and component_traces in arch trace desk")
	}
	if strings.Contains(deskCompact.String(), `"scenarios":`) || strings.Contains(deskCompact.String(), `"tests":`) ||
		strings.Contains(deskCompact.String(), `"requirements":[`) || strings.Contains(deskCompact.String(), `"affects_c4":`) {
		t.Fatalf("compact arch trace desk must omit full spec requirements/scenarios and verbose ADR arrays")
	}

	if err := RunAgent(t.Context(), "vrn", []string{"agent", "arch", "trace", "-full", "desk"}, strings.NewReader(""), &deskFullBefore); err != nil {
		t.Fatalf("arch trace -full desk failed: %v", err)
	}
	if err := RunAgent(t.Context(), "vrn", []string{"agent", "arch", "trace", "desk", "--full"}, strings.NewReader(""), &deskFullAfter); err != nil {
		t.Fatalf("arch trace desk --full failed: %v", err)
	}
	if deskFullBefore.String() != deskFullAfter.String() || !strings.Contains(deskFullBefore.String(), `"scenarios":`) || !strings.Contains(deskFullBefore.String(), `"affects_c4":`) {
		t.Fatalf("expected identical full output with scenarios and affects_c4 for -full before/after key")
	}
	if deskCompact.Len()*3 >= deskFullBefore.Len() {
		t.Fatalf("expected compact arch trace desk (%d bytes) to be at least 3x smaller than full (%d bytes)", deskCompact.Len(), deskFullBefore.Len())
	}

	for _, bad := range [][]string{{"agent", "arch", "trace", "-unknown"}, {"agent", "arch", "trace", "desk", "extra"}} {
		var errOut bytes.Buffer
		if err := RunAgent(t.Context(), "vrn", bad, strings.NewReader(""), &errOut); err == nil {
			t.Fatalf("expected error for %v", bad)
		}
	}
}

func TestVikingCLIBrowseRejectsRemoteAndUnsafeURIs(t *testing.T) {
	const testScope = "viking://resources/project/"
	docURI := testScope + "docs/adr/ADR-0004.md"

	badArgs := [][]string{
		{"agent", "search", "-read", testScope},
		{"agent", "search", "-overview", testScope + "../secret.md"},
		{"agent", "search", "-read", testScope + "%2e%2e/secret.md"},
		{"agent", "search", "-read", testScope + "%252e%252e/secret.md"},
		{"agent", "search", "-overview", testScope + "a%2fb.md"},
		{"agent", "search", "-read", "viking://user/private/doc.md"},
		{"agent", "search", "-read", docURI + "?all=1"},
		{"agent", "search", "-read", docURI + "#frag"},
		{"agent", "search", "-overview", docURI, "-read", docURI},
		{"agent", "search", "-overview"},
		{"agent", "search", "-overview", docURI},
		{"agent", "spec", "browse"},
		{"agent", "spec", "browse", "-ls"},
		{"agent", "spec", "browse", "-ls", testScope, "-tree", testScope},
		{"agent", "spec", "ls", testScope + "../secret.md"},
		{"agent", "spec", "tree", testScope + "%2e%2e/secret.md"},
		{"agent", "spec", "abstract", "viking://resources/other/doc.md"},
		{"agent", "spec", "relations", docURI},
		{"agent", "spec", "browse", "-read", testScope},
		{"agent", "spec", "ls", testScope},
	}
	for _, args := range badArgs {
		var errOut bytes.Buffer
		if err := RunAgent(t.Context(), "vrn", args, strings.NewReader(""), &errOut); err == nil {
			t.Fatalf("expected error for remote/unsafe/invalid args %v", args)
		}
	}
}

func seedLocalVikingRepo(t *testing.T) (repoDir, scope string) {
	t.Helper()
	outer := t.TempDir()
	outsideFile := filepath.Join(outer, "outside-secret.txt")
	if err := os.WriteFile(outsideFile, []byte("OUTSIDE_SECRET_PAYLOAD"), 0o600); err != nil {
		t.Fatal(err)
	}
	repoDir = filepath.Join(outer, "repo")
	write := func(rel, body string) {
		p := filepath.Join(repoDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	syntheticSecret := "ghp_" + "9xK2mPqR7vN4wL8sT3bF6hJ1cD5zA0yE2uW4"
	write("docs/guide.md", "---\nstatus: accepted\n---\n# Local Viking Guide\n\nOverview intro paragraph.\n\n## Details\nBody line 1.\nToken: "+syntheticSecret+"\n")
	write(".env", "DB_PASS=supersecret\n")
	write(".worktrees/wt1/leak.md", "# Worktree leak\n")
	write("operator.token", "tok_operator_secret\n")
	if err := os.Symlink(outsideFile, filepath.Join(repoDir, "escape.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(repoDir, ".env"), filepath.Join(repoDir, "envlink.md")); err != nil {
		t.Fatal(err)
	}
	runGit := func(args ...string) {
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", repoDir, "-c", "user.name=T", "-c", "user.email=t@e.invalid", "-c", "core.hooksPath=/dev/null"}, args...)...)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s", args, out)
		}
	}
	runGit("init", "-b", "main", "--template=")
	runGit("add", "docs/guide.md")
	runGit("commit", "-m", "init")
	repo, err := gitcheck.Open(t.Context(), repoDir, "main")
	if err != nil {
		t.Fatal(err)
	}
	return repoDir, "vernier://resources/git/" + repo.Key + "/"
}

func TestLocalVikingFallbackModesAndSecurity(t *testing.T) {
	repoDir, scope := seedLocalVikingRepo(t)
	t.Chdir(repoDir)
	t.Setenv("VRN_OV_URL", "")
	t.Setenv("VRN_OV_SCOPE", "")
	docURI := scope + "docs/guide.md"

	var ovOut, readOut, absOut, lsOut, treeOut bytes.Buffer
	if err := RunAgent(t.Context(), "vrn", []string{"agent", "search", "-overview", docURI}, strings.NewReader(""), &ovOut); err != nil {
		t.Fatalf("local search -overview failed: %v", err)
	}
	if !strings.Contains(ovOut.String(), `"level":"L1"`) || !strings.Contains(ovOut.String(), `"source":"local"`) || !strings.Contains(ovOut.String(), "## Details") {
		t.Fatalf("unexpected local overview: %s", ovOut.String())
	}
	if err := RunAgent(t.Context(), "vrn", []string{"agent", "search", "-read", docURI}, strings.NewReader(""), &readOut); err != nil {
		t.Fatalf("local search -read failed: %v", err)
	}
	if !strings.Contains(readOut.String(), `"level":"L2"`) || !strings.Contains(readOut.String(), "Body line 1.") ||
		strings.Contains(readOut.String(), "9xK2mPqR7vN4wL8sT3bF6hJ1cD5zA0yE2uW4") || !strings.Contains(readOut.String(), "[REDACTED:") {
		t.Fatalf("unexpected local read (or unredacted secret): %s", readOut.String())
	}
	if err := RunAgent(t.Context(), "vrn", []string{"agent", "spec", "abstract", docURI}, strings.NewReader(""), &absOut); err != nil {
		t.Fatalf("local spec abstract failed: %v", err)
	}
	if !strings.Contains(absOut.String(), `"level":"L0"`) || !strings.Contains(absOut.String(), "Local Viking Guide") {
		t.Fatalf("unexpected local abstract: %s", absOut.String())
	}
	if err := RunAgent(t.Context(), "vrn", []string{"agent", "spec", "ls", scope}, strings.NewReader(""), &lsOut); err != nil {
		t.Fatalf("local spec ls failed: %v", err)
	}
	if !strings.Contains(lsOut.String(), scope+"docs/") || strings.Contains(lsOut.String(), ".env") || strings.Contains(lsOut.String(), ".worktrees") || strings.Contains(lsOut.String(), "escape.md") || strings.Contains(lsOut.String(), "operator.token") {
		t.Fatalf("local ls leaked sensitive/unsafe entry: %s", lsOut.String())
	}
	if err := RunAgent(t.Context(), "vrn", []string{"agent", "spec", "tree", scope}, strings.NewReader(""), &treeOut); err != nil {
		t.Fatalf("local spec tree failed: %v", err)
	}
	if !strings.Contains(treeOut.String(), docURI) || strings.Contains(treeOut.String(), ".env") || strings.Contains(treeOut.String(), "escape.md") {
		t.Fatalf("local tree unexpected output: %s", treeOut.String())
	}

	blocked := [][]string{
		{"agent", "search", "-read", "viking://resources/git/local-0000000000000000000000000000000000000000000000000000000000000000/docs/guide.md"},
		{"agent", "search", "-read", scope + "../outside-secret.txt"},
		{"agent", "search", "-read", scope + "escape.md"},
		{"agent", "search", "-read", scope + "envlink.md"},
		{"agent", "search", "-read", scope + ".env"},
		{"agent", "search", "-read", scope + ".git/config"},
		{"agent", "search", "-read", scope + ".worktrees/wt1/leak.md"},
		{"agent", "search", "-read", scope + "operator.token"},
		{"agent", "spec", "overview", scope + ".env"},
		{"agent", "search", "-read", scope + "docs"},
	}
	for _, args := range blocked {
		var out bytes.Buffer
		if err := RunAgent(t.Context(), "vrn", args, strings.NewReader(""), &out); err == nil {
			t.Fatalf("expected security rejection for %v, got output: %s", args, out.String())
		}
	}
}

func TestPolyglotErosionTreeAndCompactCLIOutputs(t *testing.T) {
	for _, wantTrue := range []string{".ctxignore", "src/App.java", "app/Main.swift", "ml/run.py", "svc/Main.kt", "src/lib.rs", "web/app.tsx", "web/util.js"} {
		if !includeInErosionTree(wantTrue) {
			t.Fatalf("includeInErosionTree(%q) = false, want true", wantTrue)
		}
	}
	for _, wantFalse := range []string{"", "web/types.d.ts", "node_modules/a.js", "build/Gen.java", "target/App.java", ".gradle/x.kt", ".worktrees/wt/a.go", "README.md"} {
		if includeInErosionTree(wantFalse) {
			t.Fatalf("includeInErosionTree(%q) = true, want false", wantFalse)
		}
	}

	// End-to-end polyglot erosion -base on Java/Swift/Python repo: 0 phantoms, <=1KB on pass.
	repo := t.TempDir()
	write := func(rel, body string) {
		p := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var longJava, longSwift, longPy strings.Builder
	longJava.WriteString("class Svc {\n  int run() {\n    int x = 0;\n")
	longSwift.WriteString("func render() -> Int {\n  var x = 0\n")
	longPy.WriteString("def compute():\n    x = 0\n")
	for i := range 22 {
		fmt.Fprintf(&longJava, "    x += %d;\n", i)
		fmt.Fprintf(&longSwift, "  x += %d\n", i)
		fmt.Fprintf(&longPy, "    x += %d\n", i)
	}
	longJava.WriteString("    return x;\n  }\n}\n")
	longSwift.WriteString("  return x\n}\n")
	longPy.WriteString("    return x\n")
	write("src/Svc.java", longJava.String())
	write("macos/Icon.swift", longSwift.String())
	write("scripts/calc.py", longPy.String())
	runGit := func(args ...string) {
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", repo, "-c", "user.name=T", "-c", "user.email=t@e.invalid", "-c", "core.hooksPath=/dev/null"}, args...)...)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s", args, out)
		}
	}
	runGit("init", "-b", "main", "--template=")
	runGit("add", ".")
	runGit("commit", "-m", "polyglot base")

	var passOut, fullOut bytes.Buffer
	if err := RunAgent(t.Context(), "vrn", []string{"agent", "arch", "check", "-erosion", "-dir", repo, "-base", "main", "-max-func-lines", "15"}, strings.NewReader(""), &passOut); err != nil {
		t.Fatalf("polyglot erosion -base main failed: %v\nout=%s", err, passOut.String())
	}
	if passOut.Len() > 1024 || !strings.Contains(passOut.String(), `"ok":true`) || !strings.Contains(passOut.String(), `"base_files_checked":3`) || strings.Contains(passOut.String(), `"baseline_violations":[`) {
		t.Fatalf("expected compact <=1KB pass with 3 polyglot base files, got (%dB): %s", passOut.Len(), passOut.String())
	}
	if err := RunAgent(t.Context(), "vrn", []string{"agent", "arch", "check", "-erosion", "-dir", repo, "-base", "main", "-max-func-lines", "15", "-include-baseline"}, strings.NewReader(""), &fullOut); err != nil {
		t.Fatalf("polyglot erosion -include-baseline failed: %v", err)
	}
	if !strings.Contains(fullOut.String(), `"baseline_violations":[`) {
		t.Fatalf("expected baseline_violations with -include-baseline, got: %s", fullOut.String())
	}

	// Real repo checks: arch trace <=5KB, arch check -reflexion -strict compact, context --tier l0 strips vrn-plan & cursor.
	t.Chdir("../..")
	var traceOut, reflOut bytes.Buffer
	if err := RunAgent(t.Context(), "vrn", []string{"agent", "arch", "trace", "internal/desk/"}, strings.NewReader(""), &traceOut); err != nil {
		t.Fatalf("arch trace internal/desk/ failed: %v", err)
	}
	if traceOut.Len() > 5120 || !strings.Contains(traceOut.String(), `"request_trace_summary"`) || strings.Contains(traceOut.String(), `"request_trace":`) {
		t.Fatalf("expected arch trace internal/desk/ <=5KB with summary only, got %d bytes", traceOut.Len())
	}
	if err := RunAgent(t.Context(), "vrn", []string{"agent", "arch", "check", "-reflexion", "-strict"}, strings.NewReader(""), &reflOut); err != nil {
		t.Fatalf("arch check -reflexion -strict failed: %v", err)
	}
	if reflOut.Len() > 512 || !strings.Contains(reflOut.String(), `"convergences_count"`) || strings.Contains(reflOut.String(), `"convergences":[`) {
		t.Fatalf("expected compact strict reflexion output, got (%dB): %s", reflOut.Len(), reflOut.String())
	}
	stripped := stripVRNPlanBlock("Intro\n```vrn-plan\n[{\"text\":\"dup\"}]\n```\nTail")
	if strings.Contains(stripped, "vrn-plan") || !strings.Contains(stripped, "Intro") || !strings.Contains(stripped, "Tail") {
		t.Fatalf("stripVRNPlanBlock unexpected: %q", stripped)
	}
}
