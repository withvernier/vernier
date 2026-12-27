package agentcli

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"vernier/internal/eval"
	"vernier/internal/openspec"
)

func TestEvaluateCmdScenarioKongParsing(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want []string
	}{
		{
			name: "omitted",
			args: []string{"-ref", "HEAD", "-cmd", "true"},
			want: nil,
		},
		{
			name: "single scenario",
			args: []string{"-ref", "HEAD", "-scenario", "Scenario A", "-cmd", "true"},
			want: []string{"Scenario A"},
		},
		{
			name: "repeated scenarios",
			args: []string{"-ref", "HEAD", "-scenario", "A", "-scenario", "B", "-cmd", "true"},
			want: []string{"A", "B"},
		},
		{
			name: "repeated scenarios with double dash and equals",
			args: []string{"--ref", "HEAD", "--scenario=First", "-scenario", "Second", "--scenario", "Third", "-cmd", "true"},
			want: []string{"First", "Second", "Third"},
		},
		{
			name: "commas preserved by sep none",
			args: []string{
				"-ref", "HEAD",
				"-scenario", "CLI-парсинг, запятые, и пробелы",
				"-scenario", "A, B, C",
				"-cmd", "true",
			},
			want: []string{"CLI-парсинг, запятые, и пробелы", "A, B, C"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var cmd EvaluateCmd
			if _, err := parseSubcmdKong(&cmd, tc.args); err != nil {
				t.Fatalf("parseSubcmdKong(%v) failed: %v", tc.args, err)
			}
			if !reflect.DeepEqual(cmd.Scenario, tc.want) {
				t.Fatalf("cmd.Scenario = %#v, want %#v", cmd.Scenario, tc.want)
			}
			opts := cmd.toOpts()
			if opts.Scenario != "" {
				t.Fatalf("opts.Scenario = %q, want empty string", opts.Scenario)
			}
			if !reflect.DeepEqual(opts.Scenarios, tc.want) {
				t.Fatalf("opts.Scenarios = %#v, want %#v", opts.Scenarios, tc.want)
			}
		})
	}
}

func TestAgentCLIEvaluateMultiScenarioEndToEnd(t *testing.T) {
	repoDir, commitSHA, treeSHA := initCLITestGitRepo(t)
	scenarios := []string{
		"Сценарий A, с запятой",
		"Сценарий B",
	}

	var out bytes.Buffer
	err := RunAgent(t.Context(), "vrn", []string{
		"agent", "evaluate",
		"-ref", "HEAD",
		"-dir", repoDir,
		"-timeout", "30s",
		"-scenario", scenarios[0],
		"-scenario", scenarios[1],
		"-cmd", "cat sample.txt",
	}, strings.NewReader(""), &out)
	if err != nil {
		t.Fatalf("vrn agent evaluate multi-scenario failed: %v\nout=%s", err, out.String())
	}

	var rep evalCLIReport
	if decErr := json.Unmarshal(out.Bytes(), &rep); decErr != nil {
		t.Fatalf("decode multi-scenario report: %v\nraw=%s", decErr, out.String())
	}
	if !rep.Passed || rep.DirtyAfterEval {
		t.Fatalf("expected clean passing report, got %+v", rep)
	}
	if rep.ScenarioEvidence != nil {
		t.Fatalf("expected nil scenario_evidence for multiple scenarios, got %+v", rep.ScenarioEvidence)
	}
	if len(rep.Evidence) != len(scenarios) {
		t.Fatalf("len(evidence) = %d, want %d; raw=%s", len(rep.Evidence), len(scenarios), out.String())
	}
	for i, wantName := range scenarios {
		ev := rep.Evidence[i]
		if ev.Scenario != wantName {
			t.Fatalf("evidence[%d].Scenario = %q, want %q", i, ev.Scenario, wantName)
		}
		if !ev.Required || ev.Status != openspec.EvidencePassed || ev.SHA != commitSHA || ev.TreeSHA != treeSHA {
			t.Fatalf("unexpected evidence[%d]: %+v", i, ev)
		}
		if vErr := validateCodeScenarioEvidence(ev, commitSHA, treeSHA); vErr != nil {
			t.Fatalf("validateCodeScenarioEvidence(evidence[%d]): %v", i, vErr)
		}
		if digest, dErr := eval.ValidateIsolatedScenarioReport(ev.Report, commitSHA, treeSHA); dErr != nil || digest != rep.EvidenceSHA256 {
			t.Fatalf("evidence[%d] digest mismatch: (%q, %v) vs %q", i, digest, dErr, rep.EvidenceSHA256)
		}
	}

	evRaw, err := json.Marshal(rep.Evidence)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := readEvidence("-", bytes.NewReader(evRaw))
	if err != nil {
		t.Fatalf("readEvidence rejected multi-scenario evidence: %v", err)
	}
	normalized, err := openspec.NormalizeEvidence(parsed, scenarios, nil, commitSHA)
	if err != nil {
		t.Fatalf("NormalizeEvidence rejected multi-scenario evidence: %v", err)
	}
	summary := openspec.SummarizeEvidence(normalized)
	if !summary.Ready || summary.RequiredPassed != len(scenarios) {
		t.Fatalf("unexpected summary for multi-scenario evidence: %+v", summary)
	}
}

func TestAgentCLIEvaluateSingleScenarioWithCommaAndValidation(t *testing.T) {
	repoDir, commitSHA, treeSHA := initCLITestGitRepo(t)
	scenario := "Одиночный сценарий, с запятой"

	var out bytes.Buffer
	err := RunAgent(t.Context(), "vrn", []string{
		"agent", "evaluate",
		"-ref", "HEAD",
		"-dir", repoDir,
		"-timeout", "30s",
		"-scenario", scenario,
		"-cmd", "cat sample.txt",
	}, strings.NewReader(""), &out)
	if err != nil {
		t.Fatalf("vrn agent evaluate single comma scenario failed: %v\nout=%s", err, out.String())
	}

	var rep evalCLIReport
	if decErr := json.Unmarshal(out.Bytes(), &rep); decErr != nil {
		t.Fatalf("decode report: %v\nraw=%s", decErr, out.String())
	}
	if rep.ScenarioEvidence == nil || rep.ScenarioEvidence.Scenario != scenario {
		t.Fatalf("expected scenario_evidence %q, got %+v", scenario, rep.ScenarioEvidence)
	}
	if len(rep.Evidence) != 1 || rep.Evidence[0].Scenario != scenario {
		t.Fatalf("expected single evidence item %q, got %+v", scenario, rep.Evidence)
	}
	if rep.ScenarioEvidence.SHA != commitSHA || rep.ScenarioEvidence.TreeSHA != treeSHA {
		t.Fatalf("unexpected sha/tree in scenario_evidence: %+v", rep.ScenarioEvidence)
	}

	// Duplicate scenario names must fail before running checks.
	var dupOut bytes.Buffer
	dupErr := RunAgent(t.Context(), "vrn", []string{
		"agent", "evaluate",
		"-ref", "HEAD",
		"-dir", repoDir,
		"-scenario", "Dup",
		"-scenario", "Dup",
		"-cmd", "true",
	}, strings.NewReader(""), &dupOut)
	if dupErr == nil || dupOut.Len() != 0 {
		t.Fatalf("duplicate -scenario must fail without stdout: err=%v out=%q", dupErr, dupOut.String())
	}

	// Empty scenario name must fail before running checks.
	var emptyOut bytes.Buffer
	emptyErr := RunAgent(t.Context(), "vrn", []string{
		"agent", "evaluate",
		"-ref", "HEAD",
		"-dir", repoDir,
		"-scenario", "",
		"-cmd", "true",
	}, strings.NewReader(""), &emptyOut)
	if emptyErr == nil || emptyOut.Len() != 0 {
		t.Fatalf("empty -scenario must fail without stdout: err=%v out=%q", emptyErr, emptyOut.String())
	}
}
