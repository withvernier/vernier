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

	"vernier/internal/eval"
	"vernier/internal/gitcheck"
	"vernier/internal/openspec"
)

func runCLITestGit(t *testing.T, repoDir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", append([]string{
		"-C", repoDir,
		"-c", "user.name=CLI Tester",
		"-c", "user.email=cli@example.invalid",
		"-c", "core.hooksPath=/dev/null",
		"-c", "commit.gpgSign=false",
	}, args...)...)
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + os.Getenv("HOME"),
		"LC_ALL=C",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func writeCLITestFile(t *testing.T, dir, rel, body string) {
	t.Helper()
	full := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func initCLITestGitRepo(t *testing.T) (repoDir, commitSHA, treeSHA string) {
	t.Helper()
	repoDir = t.TempDir()
	if resolved, err := filepath.EvalSymlinks(repoDir); err == nil {
		repoDir = resolved
	}
	runCLITestGit(t, repoDir, "init", "-b", "main", "--template=")
	if err := os.WriteFile(filepath.Join(repoDir, "sample.txt"), []byte("baseline\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runCLITestGit(t, repoDir, "add", "--", "sample.txt")
	runCLITestGit(t, repoDir, "commit", "-m", "baseline")
	commitSHA = runCLITestGit(t, repoDir, "rev-parse", "--verify", "HEAD^{commit}")
	treeSHA = runCLITestGit(t, repoDir, "rev-parse", "--verify", "HEAD^{tree}")
	return repoDir, commitSHA, treeSHA
}

func TestAgentCLIEvaluateReadOnlySuccess(t *testing.T) {
	repoDir, commitSHA, treeSHA := initCLITestGitRepo(t)

	var out bytes.Buffer
	err := RunAgent(t.Context(), "vrn", []string{
		"agent", "evaluate",
		"-ref", "HEAD",
		"-dir", repoDir,
		"-timeout", "30s",
		"-cmd", "cat sample.txt",
		"-cmd", "test -f sample.txt",
	}, strings.NewReader(""), &out)
	if err != nil {
		t.Fatalf("vrn agent evaluate failed: %v\nout=%s", err, out.String())
	}

	var report eval.Report
	if decErr := json.Unmarshal(out.Bytes(), &report); decErr != nil {
		t.Fatalf("decode evaluate report: %v\nraw=%s", decErr, out.String())
	}
	if !report.Passed || report.DirtyAfterEval {
		t.Fatalf("expected clean passing report, got %+v", report)
	}
	if report.CommitSHA != commitSHA || report.TreeSHA != treeSHA {
		t.Fatalf("unexpected commit/tree SHA: got (%s, %s), want (%s, %s)", report.CommitSHA, report.TreeSHA, commitSHA, treeSHA)
	}
	if len(report.EvidenceSHA256) != 64 || report.EvidenceSHA256 != eval.ComputeEvidenceSHA256(report) {
		t.Fatalf("invalid evidence_sha256: %+v", report)
	}
}

func TestAgentCLIEvaluateFailingCommandAndTreeMutation(t *testing.T) {
	repoDir, _, treeSHA := initCLITestGitRepo(t)

	// 1. Failing command returns error and still prints JSON report.
	var failOut bytes.Buffer
	err := RunAgent(t.Context(), "vrn-agent", []string{
		"evaluate", "-dir", repoDir, "-cmd", "echo boom && exit 3",
	}, strings.NewReader(""), &failOut)
	if err == nil {
		t.Fatalf("expected error on failing eval command, got nil; out=%s", failOut.String())
	}
	var failReport eval.Report
	if decErr := json.Unmarshal(failOut.Bytes(), &failReport); decErr != nil {
		t.Fatalf("decode failing report: %v\nraw=%s", decErr, failOut.String())
	}
	if failReport.Passed || failReport.DirtyAfterEval || failReport.Checks[0].ExitCode != 3 {
		t.Fatalf("unexpected failing report: %+v", failReport)
	}

	// 2. Tree mutation during eval marks dirty_after_eval=true and passed=false.
	var mutOut bytes.Buffer
	err = RunAgent(t.Context(), "vrn", []string{
		"agent", "evaluate", "-ref", "HEAD", "-dir", repoDir, "-cmd", "echo hack > dirty.txt",
	}, strings.NewReader(""), &mutOut)
	if err == nil {
		t.Fatalf("expected error on tree mutation, got nil; out=%s", mutOut.String())
	}
	var mutReport eval.Report
	if decErr := json.Unmarshal(mutOut.Bytes(), &mutReport); decErr != nil {
		t.Fatalf("decode mutation report: %v\nraw=%s", decErr, mutOut.String())
	}
	if mutReport.Passed || !mutReport.DirtyAfterEval || mutReport.TreeSHA != treeSHA || len(mutReport.DirtyFiles) == 0 {
		t.Fatalf("unexpected mutation report: %+v", mutReport)
	}

	// 3. Missing -cmd fails without writing JSON.
	var badOut bytes.Buffer
	if err := RunAgent(t.Context(), "vrn-agent", []string{"evaluate", "-dir", repoDir}, strings.NewReader(""), &badOut); err == nil || badOut.Len() != 0 {
		t.Fatalf("expected empty stdout error when -cmd missing, got err=%v out=%q", err, badOut.String())
	}
}

func initCLIGoRegressionRepo(t *testing.T) (repoDir, baseSHA, headSHA string) {
	t.Helper()
	repoDir = t.TempDir()
	if resolved, err := filepath.EvalSymlinks(repoDir); err == nil {
		repoDir = resolved
	}
	git := func(args ...string) string { return runCLITestGit(t, repoDir, args...) }
	write := func(rel, body string) { writeCLITestFile(t, repoDir, rel, body) }

	git("init", "-b", "main", "--template=")
	write("go.mod", "module example.com/cliregress\n\ngo 1.24\n")
	write("calc/calc.go", "package calc\n\nfunc ClampZero(n int) int { return n }\n")
	git("add", "-A")
	git("commit", "-m", "base buggy clamp")
	baseSHA = git("rev-parse", "--verify", "HEAD^{commit}")

	write("calc/calc.go", "package calc\n\nfunc ClampZero(n int) int {\n\tif n < 0 {\n\t\treturn 0\n\t}\n\treturn n\n}\n")
	write("calc/calc_test.go", `package calc

import "testing"

func TestClampZeroNegative(t *testing.T) {
	if got := ClampZero(-5); got != 0 {
		t.Fatalf("ClampZero(-5) = %d, want 0", got)
	}
}

func TestClampZeroPositive(t *testing.T) {
	if got := ClampZero(5); got != 5 {
		t.Fatalf("ClampZero(5) = %d, want 5", got)
	}
}
`)
	git("add", "-A")
	git("commit", "-m", "fix ClampZero and add tests")
	headSHA = git("rev-parse", "--verify", "HEAD^{commit}")
	return repoDir, baseSHA, headSHA
}

func TestAgentCLIEvaluateRegressionConfirmedAndScenarioEvidence(t *testing.T) {
	repoDir, baseSHA, headSHA := initCLIGoRegressionRepo(t)
	scenarioName := "Отрицательное значение обрезается до нуля"

	var out bytes.Buffer
	err := RunAgent(t.Context(), "vrn", []string{
		"agent", "evaluate",
		"-dir", repoDir,
		"-base", baseSHA,
		"-ref", headSHA,
		"-pkg", "./calc",
		"-test", "TestClampZeroNegative",
		"-scenario", scenarioName,
		"-timeout", "30s",
	}, strings.NewReader(""), &out)
	if err != nil {
		t.Fatalf("vrn agent evaluate regression failed: %v\nout=%s", err, out.String())
	}

	var rep regressionCLIReport
	if decErr := json.Unmarshal(out.Bytes(), &rep); decErr != nil {
		t.Fatalf("decode regression CLI report: %v\nraw=%s", decErr, out.String())
	}
	if !rep.Passed || rep.Verdict != eval.VerdictConfirmed {
		t.Fatalf("expected confirmed regression report, got %+v", rep)
	}
	if rep.Base.CommitSHA != baseSHA || rep.Head.CommitSHA != headSHA {
		t.Fatalf("unexpected versions: base=%+v head=%+v", rep.Base, rep.Head)
	}
	if rep.TestID != "./calc#TestClampZeroNegative" || len(rep.TestSHA256) != 64 || len(rep.EvidenceSHA256) != 64 {
		t.Fatalf("missing test id or hashes: %+v", rep)
	}
	if rep.ScenarioEvidence == nil {
		t.Fatalf("expected scenario_evidence when -scenario is set")
	}

	// Verify emitted scenario_evidence is directly compatible with submit -evidence format.
	evRaw, err := json.Marshal([]openspec.ScenarioEvidence{*rep.ScenarioEvidence})
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := readEvidence("-", bytes.NewReader(evRaw))
	if err != nil {
		t.Fatalf("emitted scenario_evidence rejected by readEvidence: %v\nraw=%s", err, string(evRaw))
	}
	normalized, err := openspec.NormalizeEvidence(parsed, []string{scenarioName}, nil, headSHA)
	if err != nil {
		t.Fatalf("emitted scenario_evidence rejected by NormalizeEvidence: %v", err)
	}
	summary := openspec.SummarizeEvidence(normalized)
	if !summary.Ready || summary.RequiredPassed != 1 || normalized[0].TreeSHA != rep.Head.TreeSHA {
		t.Fatalf("unexpected normalized scenario evidence: summary=%+v item=%+v", summary, normalized[0])
	}
}

func TestAgentCLIEvaluateRegressionFailuresAndValidation(t *testing.T) {
	repoDir, baseSHA, headSHA := initCLIGoRegressionRepo(t)

	// 1. Two passing runs fail with distinguishable verdict both_passed and still print JSON report.
	var bothOut bytes.Buffer
	err := RunAgent(t.Context(), "vrn", []string{
		"agent", "evaluate",
		"-dir", repoDir,
		"-base", baseSHA,
		"-ref", headSHA,
		"-pkg", "./calc",
		"-test", "TestClampZeroPositive",
		"-scenario", "Положительное число не меняется",
	}, strings.NewReader(""), &bothOut)
	if err == nil {
		t.Fatalf("expected error for both_passed regression test, got nil; out=%s", bothOut.String())
	}
	var bothRep regressionCLIReport
	if decErr := json.Unmarshal(bothOut.Bytes(), &bothRep); decErr != nil {
		t.Fatalf("decode both_passed report: %v\nraw=%s", decErr, bothOut.String())
	}
	if bothRep.Passed || bothRep.Verdict != eval.VerdictBothPassed || bothRep.ScenarioEvidence == nil || bothRep.ScenarioEvidence.Status != openspec.EvidenceFailed {
		t.Fatalf("unexpected both_passed CLI report: %+v", bothRep)
	}

	// 2. Mixing -cmd with regression flags fails cleanly without stdout JSON.
	var mixOut bytes.Buffer
	err = RunAgent(t.Context(), "vrn", []string{
		"agent", "evaluate",
		"-dir", repoDir,
		"-base", baseSHA,
		"-pkg", "./calc",
		"-test", "TestClampZeroNegative",
		"-cmd", "true",
	}, strings.NewReader(""), &mixOut)
	if err == nil || mixOut.Len() != 0 {
		t.Fatalf("expected error without stdout when mixing -cmd and -base, got err=%v out=%q", err, mixOut.String())
	}

	// 3. Partial regression flags fail cleanly without stdout JSON.
	var partOut bytes.Buffer
	err = RunAgent(t.Context(), "vrn", []string{
		"agent", "evaluate",
		"-dir", repoDir,
		"-base", baseSHA,
		"-pkg", "./calc",
	}, strings.NewReader(""), &partOut)
	if err == nil || partOut.Len() != 0 {
		t.Fatalf("expected error without stdout when -test missing, got err=%v out=%q", err, partOut.String())
	}
}

func TestAgentCLISensorRemediationPayloads(t *testing.T) {
	t.Run("test-guard violation includes remediation", func(t *testing.T) {
		repoDir, _, _ := initCLITestGitRepo(t)
		testFile := filepath.Join(repoDir, "calc_test.go")
		baseSrc := "package calc\n\nimport \"testing\"\n\nfunc TestKeep(t *testing.T) {\n\tt.Fatal(\"boom\")\n}\n"
		writeCLITestFile(t, repoDir, "calc_test.go", baseSrc)
		runCLITestGit(t, repoDir, "add", "--", "calc_test.go")
		runCLITestGit(t, repoDir, "commit", "-m", "add test")

		// Introduce t.Skip in worktree.
		weakSrc := "package calc\n\nimport \"testing\"\n\nfunc TestKeep(t *testing.T) {\n\tt.Skip(\"later\")\n\tt.Fatal(\"boom\")\n}\n"
		if err := os.WriteFile(testFile, []byte(weakSrc), 0o600); err != nil {
			t.Fatal(err)
		}

		var out bytes.Buffer
		err := RunAgent(t.Context(), "vrn", []string{"agent", "test-guard", "-dir", repoDir, "-worktree"}, strings.NewReader(""), &out)
		if err == nil {
			t.Fatalf("expected test-guard failure, got nil; out=%s", out.String())
		}
		var rep gitcheck.TestWeakeningReport
		if decErr := json.Unmarshal(out.Bytes(), &rep); decErr != nil {
			t.Fatalf("decode test-guard JSON: %v\nraw=%s", decErr, out.String())
		}
		if rep.Passed || rep.Remediation == nil || rep.Remediation.RuleID != "test-guard.skipped-test" || rep.Remediation.RemediationHint == "" || rep.Remediation.NextCmd != "vrn agent test-guard -worktree" {
			t.Fatalf("expected actionable remediation in test-guard report, got %+v", rep)
		}
		if len(rep.Findings) != 1 || rep.Findings[0].Remediation == nil || rep.Findings[0].Remediation.RuleID != "test-guard.skipped-test" {
			t.Fatalf("expected per-finding remediation in test-guard report, got %+v", rep.Findings)
		}
	})

	t.Run("arch check erosion violation includes remediation", func(t *testing.T) {
		dir := t.TempDir()
		var buf strings.Builder
		buf.WriteString("package demo\n\nfunc TooLong(x int) int {\n")
		for i := range 22 {
			fmt.Fprintf(&buf, "\tx += %d\n", i)
		}
		buf.WriteString("\treturn x\n}\n")
		if err := os.WriteFile(filepath.Join(dir, "long.go"), []byte(buf.String()), 0o600); err != nil {
			t.Fatal(err)
		}

		var out bytes.Buffer
		err := RunAgent(t.Context(), "vrn", []string{
			"agent", "arch", "check", "-erosion", "-dir", dir, "-max-func-lines", "12", "-max-file-lines", "100",
		}, strings.NewReader(""), &out)
		if err == nil {
			t.Fatalf("expected erosion failure, got nil; out=%s", out.String())
		}
		var rep openspec.ErosionReport
		if decErr := json.Unmarshal(out.Bytes(), &rep); decErr != nil {
			t.Fatalf("decode erosion report: %v\nraw=%s", decErr, out.String())
		}
		if rep.OK || rep.Remediation == nil || rep.Remediation.RuleID != "arch.func-too-long" || rep.Remediation.RemediationHint == "" || !strings.HasPrefix(rep.Remediation.NextCmd, "vrn agent arch check") {
			t.Fatalf("expected actionable remediation in arch check -erosion report, got %+v", rep)
		}
	})

	assertCatalogSensorRemediation(t)
}

func assertCatalogSensorRemediation(t *testing.T) {
	t.Helper()
	t.Run("arch check reflexion divergence includes remediation", func(t *testing.T) {
		dir := t.TempDir()
		write := func(rel, body string) { writeCLITestFile(t, dir, rel, body) }
		write("go.mod", "module example.com/rem\n\ngo 1.26\n")
		write("docs/adr/ADR-0001-demo.md", "---\nstatus: accepted\naffects_c4: [comp-a]\ncapabilities: [demo]\n---\n\n# ADR-0001: Demo\n")
		write("openspec/specs/demo/spec.md", "# Demo\n\n## Purpose\n\nDemo.\n\n## Requirements\n\n### Requirement: Demo\n\nSystem SHALL work.\n\n#### Scenario: Basic\n\n- **WHEN** run\n- **THEN** ok\n- Test: `internal/a/a_test.go#TestRun`\n")
		write("openspec/architecture.yaml", `system: {id: demo-sys, name: Demo System}
people: [{id: dev, name: Dev}]
external: [{id: ext, name: Ext}]
containers: [{id: app, name: App}]
components:
  - {id: comp-a, name: Comp A, container: app, code: [internal/a], capabilities: [demo]}
  - {id: comp-b, name: Comp B, container: app, code: [internal/b], capabilities: [demo]}
relations:
  - {from: dev, to: app, label: Uses}
traces:
  - {component: comp-a, file: internal/a/a.go, symbol: Run, test: internal/a/a_test.go#TestRun}
`)
		write("internal/a/a.go", "package a\n\nimport \"example.com/rem/internal/b\"\n\nfunc Run() int { return b.Val() }\n")
		write("internal/a/a_test.go", "package a\n\nimport \"testing\"\n\nfunc TestRun(t *testing.T) {}\n")
		write("internal/b/b.go", "package b\n\nfunc Val() int { return 1 }\n")

		var out bytes.Buffer
		err := RunAgent(t.Context(), "vrn", []string{"agent", "arch", "check", "-reflexion", "-strict", "-dir", dir}, strings.NewReader(""), &out)
		if err == nil {
			t.Fatalf("expected reflexion strict failure, got nil; out=%s", out.String())
		}
		var payload struct {
			OK          bool                     `json:"ok"`
			Remediation *openspec.Remediation    `json:"remediation"`
			Violations  []openspec.ArchViolation `json:"violations"`
		}
		if decErr := json.Unmarshal(out.Bytes(), &payload); decErr != nil {
			t.Fatalf("decode reflexion payload: %v\nraw=%s", decErr, out.String())
		}
		if payload.OK || payload.Remediation == nil || payload.Remediation.RuleID != "arch.forbidden-import" || payload.Remediation.NextCmd != "vrn agent arch check" {
			t.Fatalf("expected arch.forbidden-import remediation, got %+v", payload)
		}
		if len(payload.Violations) != 1 || payload.Violations[0].Remediation == nil {
			t.Fatalf("expected structured violations, got %+v", payload.Violations)
		}
	})

	t.Run("spec validate failure includes remediation", func(t *testing.T) {
		dir := t.TempDir()
		write := func(rel, body string) { writeCLITestFile(t, dir, rel, body) }
		write("docs/adr/ADR-0001-demo.md", "---\nstatus: accepted\naffects_c4: [comp-a]\ncapabilities: [demo]\n---\n\n# ADR-0001: Demo\n")
		write("openspec/specs/demo/spec.md", "# Demo\n\n## Purpose\n\nDemo.\n\n## Requirements\n\n### Requirement: Demo\n\nSystem SHALL work.\n\n#### Scenario: Basic\n\n- **WHEN** run\n- **THEN** ok\n- Test: `internal/a/a_test.go#TestRun`\n")
		write("openspec/architecture.yaml", `system: {id: demo-sys, name: Demo System}
people: [{id: dev, name: Dev}]
external: [{id: ext, name: Ext}]
containers: [{id: app, name: App}]
components:
  - {id: comp-a, name: Comp A, container: app, code: [internal/a], capabilities: [demo]}
relations:
  - {from: dev, to: app, label: Uses}
traces:
  - {component: comp-a, file: internal/a/a.go, symbol: Run, test: internal/a/a_test.go#TestRun}
`)
		write("internal/a/a.go", "package a\n\nfunc Run() int { return 1 }\n")
		write("internal/a/a_test.go", "package a\n\nimport \"testing\"\n\nfunc TestRun(t *testing.T) {}\n")
		// Broken change: missing WHEN/THEN in delta spec.
		write("openspec/changes/broken-change/proposal.md", "---\ntask: VRN-99\nadrs: [ADR-0001]\n---\n\n# Broken\n")
		write("openspec/changes/broken-change/design.md", "# Design\n")
		write("openspec/changes/broken-change/tasks.md", "- [ ] task\n")
		write("openspec/changes/broken-change/specs/demo/spec.md", "## ADDED Requirements\n\n### Requirement: Broken\n\nSystem SHALL fail.\n\n#### Scenario: Missing clauses\n\n- nothing here\n")

		t.Chdir(dir)
		var out bytes.Buffer
		err := RunAgent(t.Context(), "vrn", []string{"agent", "spec", "validate", "broken-change"}, strings.NewReader(""), &out)
		if err == nil {
			t.Fatalf("expected spec validate failure, got nil; out=%s", out.String())
		}
		var payload struct {
			Valid       bool                  `json:"valid"`
			Change      string                `json:"change"`
			Remediation *openspec.Remediation `json:"remediation"`
		}
		if decErr := json.Unmarshal(out.Bytes(), &payload); decErr != nil {
			t.Fatalf("decode spec validate failure payload: %v\nraw=%s", decErr, out.String())
		}
		if payload.Valid || payload.Change != "broken-change" || payload.Remediation == nil || payload.Remediation.RuleID != "spec.invalid-requirement-format" || payload.Remediation.NextCmd != "vrn agent spec validate broken-change" {
			t.Fatalf("unexpected spec validate remediation payload: %+v", payload)
		}
	})
}

func TestAgentCLIEvaluateCmdScenarioEvidence(t *testing.T) {
	repoDir, commitSHA, treeSHA := initCLITestGitRepo(t)
	scenario := "Чтение sample.txt в изоляции"
	runEval := func(sc, cmd string) (bytes.Buffer, error) {
		var out bytes.Buffer
		return out, RunAgent(t.Context(), "vrn", []string{"agent", "evaluate", "-ref", "HEAD", "-dir", repoDir, "-timeout", "30s", "-scenario", sc, "-cmd", cmd}, strings.NewReader(""), &out)
	}
	out, err := runEval(scenario, "cat sample.txt")
	var rep evalCLIReport
	if err != nil || json.Unmarshal(out.Bytes(), &rep) != nil || !rep.Passed || rep.ScenarioEvidence == nil {
		t.Fatalf("evaluate -cmd -scenario failed: err=%v rep=%+v raw=%s", err, rep, out.String())
	}
	ev := *rep.ScenarioEvidence
	if ev.Scenario != scenario || ev.Status != openspec.EvidencePassed || ev.SHA != commitSHA || ev.TreeSHA != treeSHA || validateCodeScenarioEvidence(ev, commitSHA, treeSHA) != nil {
		t.Fatalf("unexpected scenario_evidence: %+v", ev)
	}
	if digest, dErr := eval.ValidateIsolatedScenarioReport(ev.Report, commitSHA, treeSHA); dErr != nil || digest != rep.EvidenceSHA256 {
		t.Fatalf("isolated report digest mismatch: (%q, %v) vs %q", digest, dErr, rep.EvidenceSHA256)
	}
	evRaw, _ := json.Marshal([]openspec.ScenarioEvidence{ev})
	parsed, pErr := readEvidence("-", bytes.NewReader(evRaw))
	if pErr != nil {
		t.Fatalf("readEvidence rejected emitted evidence: %v", pErr)
	}
	if norm, nErr := openspec.NormalizeEvidence(parsed, []string{scenario}, nil, commitSHA); nErr != nil || !openspec.SummarizeEvidence(norm).Ready {
		t.Fatalf("NormalizeEvidence/SummarizeEvidence failed: err=%v norm=%+v", nErr, norm)
	}
	for i, cmd := range []string{"exit 2", "echo hack > dirty.txt"} {
		buf, runErr := runEval(scenario, cmd)
		var r evalCLIReport
		if runErr == nil || json.Unmarshal(buf.Bytes(), &r) != nil || r.Passed || r.DirtyAfterEval != (i == 1) || r.ScenarioEvidence == nil || r.ScenarioEvidence.Status != openspec.EvidenceFailed {
			t.Fatalf("cmd %q: unexpected report err=%v r=%+v raw=%s", cmd, runErr, r, buf.String())
		}
		if _, vErr := eval.ValidateIsolatedScenarioReport(r.ScenarioEvidence.Report, commitSHA, treeSHA); vErr == nil {
			t.Fatalf("cmd %q: non-passing report must be rejected: %s", cmd, r.ScenarioEvidence.Report)
		}
	}
	if badOut, badErr := runEval("bad\nname", "true"); badErr == nil || badOut.Len() != 0 {
		t.Fatalf("invalid -scenario must fail without stdout: err=%v out=%q", badErr, badOut.String())
	}
}

func TestAgentCLICodeEvidenceFailClosedValidation(t *testing.T) {
	c, c2, tr, tr2 := strings.Repeat("a", 40), strings.Repeat("b", 40), strings.Repeat("c", 40), strings.Repeat("d", 40)
	h, h2, th := strings.Repeat("1", 64), strings.Repeat("2", 64), strings.Repeat("3", 64)
	evRep := fmt.Sprintf("eval=passed commit=%s tree=%s dirty=false checks=1 evidence_sha256=%s", c, tr, h)
	regRep := fmt.Sprintf("regression=confirmed test=./calc#TestFix test_sha256=%s base=%s(tree:%s,assertion_failed) head=%s(tree:%s,passed) overlay=true evidence_sha256=%s", th, c2, tr2, c, tr, h)
	mk := func(sha, tree, test, rep string) openspec.ScenarioEvidence {
		return openspec.ScenarioEvidence{Scenario: "S", Required: true, Status: openspec.EvidencePassed, Test: test, SHA: sha, TreeSHA: tree, Report: rep}
	}
	for _, valid := range []openspec.ScenarioEvidence{mk(c, tr, "./calc#TestFix", evRep), mk(c, tr, "./calc#TestFix", regRep), {Scenario: "S", Status: openspec.EvidenceFailed}, {Scenario: "S", Status: openspec.EvidenceSkipped}, {Scenario: "S", Status: openspec.EvidenceMissing}} {
		if err := validateCodeScenarioEvidence(valid, c, tr); err != nil {
			t.Fatalf("expected valid evidence to pass: %v (%+v)", err, valid)
		}
	}
	for i, item := range []openspec.ScenarioEvidence{{Scenario: "S", Status: openspec.EvidenceFailed, SHA: c2}, {Scenario: "S", Status: openspec.EvidenceSkipped, TreeSHA: tr2}, mk("", tr, "t#1", evRep), mk(c, "", "t#1", evRep), mk(c2, tr, "t#1", evRep), mk(c, tr2, "t#1", evRep), {Scenario: "S", Status: openspec.EvidencePassed, C4Test: "t#1", SHA: c, TreeSHA: tr, Report: evRep}} {
		if err := validateCodeScenarioEvidence(item, c, tr); err == nil {
			t.Fatalf("structural bad case %d (%+v): expected rejection", i, item)
		}
	}
	for i, rep := range []string{"", "PASS TestFix", "PASS evidence_sha256=" + h, strings.Replace(evRep, h, "", 1), strings.Replace(evRep, h, "deadbeef", 1), strings.Replace(evRep, "evidence_sha256=", "evidence_sha256= evidence_sha256=", 1), evRep + " evidence_sha256=" + h2, strings.Replace(evRep, "dirty=false", "dirty=true", 1), strings.Replace(evRep, "checks=1", "checks=0", 1), strings.Replace(evRep, "eval=passed", "eval=failed", 1), strings.Replace(evRep, c, c2, 1), strings.Replace(evRep, tr, tr2, 1), evRep + "\nextra", strings.Replace(regRep, "regression=confirmed", "regression=both_passed", 1), strings.Replace(regRep, "assertion_failed", "passed", 1), strings.Replace(regRep, "tree:"+tr, "tree:"+tr2, 1), strings.Replace(regRep, th, "bad", 1)} {
		if err := validateCodeScenarioEvidence(mk(c, tr, "t#1", rep), c, tr); err == nil {
			t.Fatalf("bad report case %d (%q): expected rejection", i, rep)
		}
	}
	if validateCodeScenarioEvidence(mk(c, tr, "t#1", evRep), "", tr) == nil || validateCodeScenarioEvidence(mk(c, tr, "t#1", evRep), c, "") == nil {
		t.Fatal("expected rejection when expected commit or tree SHA is empty")
	}
	okCh, failCh := []eval.CheckResult{{Command: "go test ./...", Passed: true}}, []eval.CheckResult{{Command: "go test ./...", ExitCode: 1}}
	mkEval := func(commit, tree string, dirty bool, ch []eval.CheckResult) eval.Report {
		r := eval.Report{Ref: "HEAD", CommitSHA: commit, TreeSHA: tree, Passed: true, DirtyAfterEval: dirty, Checks: ch}
		r.EvidenceSHA256 = eval.ComputeEvidenceSHA256(r)
		return r
	}
	goodEval := mkEval(c, tr, false, okCh)
	if ev, err := buildEvalScenarioEvidence("S", goodEval); err != nil || ev.Status != openspec.EvidencePassed {
		t.Fatalf("valid eval report rejected: (%+v, %v)", ev, err)
	}
	badEvalHash, emptyEvalHash := goodEval, goodEval
	badEvalHash.EvidenceSHA256, emptyEvalHash.EvidenceSHA256 = h, ""
	for i, r := range []eval.Report{mkEval("", tr, false, okCh), mkEval(c, "", false, okCh), mkEval(c, tr, false, nil), mkEval(c, tr, true, okCh), mkEval(c, tr, false, failCh), emptyEvalHash, badEvalHash} {
		if _, err := buildEvalScenarioEvidence("S", r); err == nil {
			t.Fatalf("eval mutation %d unexpectedly accepted", i)
		}
	}
	mkReg := func(hc, ht, bt string, v eval.RegressionVerdict, dirty bool) eval.RegressionReport {
		r := eval.RegressionReport{
			Mode: "regression", Base: eval.VersionRef{Ref: c2, CommitSHA: c2, TreeSHA: bt}, Head: eval.VersionRef{Ref: c, CommitSHA: hc, TreeSHA: ht},
			Package: "./calc", Test: "TestFix", TestID: "./calc#TestFix", TestSHA256: th, Passed: true, Verdict: v,
			BaseRun: eval.RegressionRunResult{Outcome: eval.OutcomeAssertionFailed, ExitCode: 1, TestExecuted: true, TestFailed: true},
			HeadRun: eval.RegressionRunResult{Outcome: eval.OutcomePassed, Passed: true, TestExecuted: true, TestPassed: true, DirtyAfterEval: dirty},
		}
		r.EvidenceSHA256 = eval.ComputeRegressionEvidenceSHA256(r)
		r.ScenarioReport = eval.FormatScenarioReport(r)
		return r
	}
	goodReg := mkReg(c, tr, tr2, eval.VerdictConfirmed, false)
	if ev, err := buildRegressionScenarioEvidence("S", goodReg); err != nil || ev.Status != openspec.EvidencePassed {
		t.Fatalf("valid regression report rejected: (%+v, %v)", ev, err)
	}
	emptyRegHash, badRegHash, badRegRep := goodReg, goodReg, goodReg
	emptyRegHash.EvidenceSHA256, emptyRegHash.ScenarioReport = "", eval.FormatScenarioReport(emptyRegHash)
	badRegHash.EvidenceSHA256, badRegHash.ScenarioReport = h2, eval.FormatScenarioReport(badRegHash)
	badRegRep.ScenarioReport = "PASS TestFix"
	for i, r := range []eval.RegressionReport{mkReg("", tr, tr2, eval.VerdictConfirmed, false), mkReg(c, "", tr2, eval.VerdictConfirmed, false), mkReg(c, tr, "", eval.VerdictConfirmed, false), mkReg(c, tr, tr2, eval.VerdictBothPassed, false), mkReg(c, tr, tr2, eval.VerdictConfirmed, true), emptyRegHash, badRegHash, badRegRep} {
		if _, err := buildRegressionScenarioEvidence("S", r); err == nil {
			t.Fatalf("regression mutation %d unexpectedly accepted", i)
		}
	}
}

func TestAgentCLIEvaluateCompareBase(t *testing.T) {
	repoDir, baseSHA, _ := initCLITestGitRepo(t)
	writeCLITestFile(t, repoDir, "extra.txt", "change\n")
	runCLITestGit(t, repoDir, "add", "--", "extra.txt")
	runCLITestGit(t, repoDir, "commit", "-m", "head commit")

	run := func(extra ...string) (bytes.Buffer, error) {
		var out bytes.Buffer
		args := append([]string{"agent", "evaluate", "-dir", repoDir, "-compare-base"}, extra...)
		return out, RunAgent(t.Context(), "vrn", args, strings.NewReader(""), &out)
	}

	out1, err1 := run("-base", baseSHA, "-cmd", "grep -q '^ok$' sample.txt || exit 2")
	var rep1 evalCLIReport
	if err1 == nil || json.Unmarshal(out1.Bytes(), &rep1) != nil || rep1.Passed || rep1.BaselineCompare == nil {
		t.Fatalf("expected failing report with baseline_compare: err=%v rep=%+v raw=%s", err1, rep1, out1.String())
	}
	if !rep1.BaselineCompare.PreexistingBaseFailure || rep1.BaselineCompare.BaseExitCode != 2 || rep1.BaselineCompare.HeadExitCode != 2 || rep1.BaselineCompare.Cached {
		t.Fatalf("unexpected first compare-base payload: %+v", rep1.BaselineCompare)
	}
	out2, err2 := run("-base", baseSHA, "-cmd", "grep -q '^ok$' sample.txt || exit 2")
	var rep2 evalCLIReport
	if err2 == nil || json.Unmarshal(out2.Bytes(), &rep2) != nil || rep2.Passed || rep2.BaselineCompare == nil || !rep2.BaselineCompare.Cached {
		t.Fatalf("expected cached second compare-base payload: err=%v rep=%+v raw=%s", err2, rep2, out2.String())
	}
	if badOut, badErr := run("-base", baseSHA, "-pkg", "./calc", "-test", "TestX", "-cmd", "true"); badErr == nil || badOut.Len() != 0 {
		t.Fatalf("expected conflict error without stdout, got err=%v out=%q", badErr, badOut.String())
	}
}

func TestAgentCLIEvaluateMutate(t *testing.T) {
	repoDir, baseSHA, _ := initCLIGoRegressionRepo(t)
	run := func(extra ...string) (bytes.Buffer, error) {
		var out bytes.Buffer
		args := append([]string{"agent", "evaluate", "-dir", repoDir, "-timeout", "30s", "-mutate", "-mutate-base", baseSHA, "-mutate-max", "4"}, extra...)
		return out, RunAgent(t.Context(), "vrn", args, strings.NewReader(""), &out)
	}
	out1, err1 := run("-mutate-min-score", "0", "-cmd", "go test ./...")
	var rep1 evalCLIReport
	if err1 != nil || json.Unmarshal(out1.Bytes(), &rep1) != nil || !rep1.Passed || rep1.DirtyAfterEval || rep1.Mutation == nil || !rep1.Mutation.Enabled || rep1.Mutation.MutantsTotal != 1 || rep1.Mutation.BaseRef != baseSHA {
		t.Fatalf("unexpected info mutate report: err=%v rep=%+v raw=%s", err1, rep1, out1.String())
	}
	out2, err2 := run("-mutate-min-score", "0.8", "-cmd", "go test ./...")
	var rep2 evalCLIReport
	if err2 == nil || json.Unmarshal(out2.Bytes(), &rep2) != nil || rep2.Passed || rep2.DirtyAfterEval || rep2.Mutation == nil || rep2.Mutation.MutantsSurvived != 1 {
		t.Fatalf("expected threshold mutate failure: err=%v rep=%+v raw=%s", err2, rep2, out2.String())
	}
}
