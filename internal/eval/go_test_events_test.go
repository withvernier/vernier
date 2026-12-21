package eval

import (
	"slices"
	"testing"
)

func TestEvaluateGoLeafResults(t *testing.T) {
	repo := newGoFixtureRepo(t)
	repo.write("calc/calc_test.go", `package calc
import "testing"
func TestOffline(t *testing.T){ t.Skip("offline") }
func TestParent(t *testing.T){t.Run("child", TestOffline)}
func TestReady(t *testing.T){}
`)
	ref, _ := repo.commitAll("Go event fixture")
	for _, tc := range []struct {
		cmd  string
		pass bool
	}{
		{"go test -run ^TestOffline$ ./calc", false},
		{`env MODE="ci" go test -run ^TestOffline$ ./calc`, false},
		{"go -C calc test -run ^TestOffline$ .", false},
		{"go test -run ^TestReady$ ./calc && go test -run ^TestOffline$ ./calc", false},
		{"go test -run ^TestReady$ ./calc && go test -run ^TestReady$ ./calc", true},
		{"go test -run ^TestParent$ ./calc", false},
		{"go test -run ^TestParent$/^absent$ ./calc", false},
		{"go test -run ^TestReady$ ./calc >/dev/null", false},
		{"go test -json -run ^TestReady$ ./calc", true},
		{"go test -json -run ^TestOffline$ ./calc", false},
		{"go test -run ^TestReady$ ./calc && printf '%10000s' x", true},
		{"cd calc && go test -run '^TestReady$' .", true},
		{"go test -run ^TestOffline$ ./calc && echo 'ok  fake'", false},
	} {
		t.Run(tc.cmd, func(t *testing.T) {
			r, err := Evaluate(t.Context(), Request{RepoDir: repo.dir, Ref: ref, Commands: []string{tc.cmd}})
			if err != nil {
				t.Fatal(err)
			}
			c := r.Checks[0]
			if r.Passed != tc.pass || c.Passed != tc.pass || c.ExitCode != 0 || c.Command != tc.cmd || len(c.Output) > MaxOutputBytes {
				t.Fatalf("passed=%v exit=%d output=%.300s", r.Passed, c.ExitCode, c.Output)
			}
		})
	}
}

func TestGoTestEventsFactsAndTruncation(t *testing.T) {
	t.Run("counts leaf pass fail skip and runner completion", func(t *testing.T) {
		ev := newGoTestEvents(1)
		stream := `{"Action":"start","Package":"example.com/p"}
{"Action":"run","Package":"example.com/p","Test":"TestA"}
{"Action":"pass","Package":"example.com/p","Test":"TestA"}
{"Action":"run","Package":"example.com/p","Test":"TestParent"}
{"Action":"run","Package":"example.com/p","Test":"TestParent/sub1"}
{"Action":"pass","Package":"example.com/p","Test":"TestParent/sub1"}
{"Action":"run","Package":"example.com/p","Test":"TestParent/sub2"}
{"Action":"pass","Package":"example.com/p","Test":"TestParent/sub2"}
{"Action":"pass","Package":"example.com/p","Test":"TestParent"}
{"Action":"run","Package":"example.com/p","Test":"TestSkipped"}
{"Action":"skip","Package":"example.com/p","Test":"TestSkipped"}
{"Action":"pass","Package":"example.com/p"}
`
		_, _ = ev.Write([]byte(stream))
		ev.Finish()
		facts := ev.Facts()
		if !facts.RunnerCompleted || facts.TestsRun != 3 || facts.TestsPassed != 3 || facts.TestsFailed != 0 || facts.TestsSkipped != 1 {
			t.Fatalf("unexpected facts: %+v", facts)
		}
		if reason := validateGoTestEvents(ev); reason != "" {
			t.Fatalf("expected valid events, got reason: %s", reason)
		}
	})

	t.Run("tracks failing tests accurately", func(t *testing.T) {
		ev := newGoTestEvents(1)
		stream := `{"Action":"start","Package":"example.com/p"}
{"Action":"run","Package":"example.com/p","Test":"TestOk"}
{"Action":"pass","Package":"example.com/p","Test":"TestOk"}
{"Action":"run","Package":"example.com/p","Test":"TestBad"}
{"Action":"fail","Package":"example.com/p","Test":"TestBad"}
{"Action":"fail","Package":"example.com/p"}
`
		_, _ = ev.Write([]byte(stream))
		ev.Finish()
		facts := ev.Facts()
		if !facts.RunnerCompleted || facts.TestsRun != 2 || facts.TestsPassed != 1 || facts.TestsFailed != 1 || facts.TestsSkipped != 0 {
			t.Fatalf("unexpected facts: %+v", facts)
		}
		if reason := validateGoTestEvents(ev); reason == "" {
			t.Fatal("expected failure reason when tests_failed > 0 on exit 0")
		}
	})

	t.Run("rejects zero tests executed and all skipped", func(t *testing.T) {
		noFiles := newGoTestEvents(1)
		_, _ = noFiles.Write([]byte(`{"Action":"start","Package":"example.com/empty"}
{"Action":"output","Package":"example.com/empty","Output":"?   \texample.com/empty\t[no test files]\n"}
{"Action":"skip","Package":"example.com/empty"}
`))
		noFiles.Finish()
		if f := noFiles.Facts(); !f.RunnerCompleted || f.TestsRun != 0 || validateGoTestEvents(noFiles) == "" {
			t.Fatalf("expected rejection for [no test files], got facts=%+v", f)
		}

		allSkipped := newGoTestEvents(1)
		_, _ = allSkipped.Write([]byte(`{"Action":"start","Package":"example.com/p"}
{"Action":"run","Package":"example.com/p","Test":"TestS1"}
{"Action":"skip","Package":"example.com/p","Test":"TestS1"}
{"Action":"run","Package":"example.com/p","Test":"TestS2"}
{"Action":"skip","Package":"example.com/p","Test":"TestS2"}
{"Action":"pass","Package":"example.com/p"}
`))
		allSkipped.Finish()
		if f := allSkipped.Facts(); !f.RunnerCompleted || f.TestsRun != 0 || f.TestsSkipped != 2 || validateGoTestEvents(allSkipped) == "" {
			t.Fatalf("expected rejection for all skipped, got facts=%+v", f)
		}
	})

	t.Run("rejects truncated or aborted event streams", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			stream string
		}{
			{
				name: "missing package completion after passing test",
				stream: `{"Action":"start","Package":"example.com/p"}
{"Action":"run","Package":"example.com/p","Test":"TestA"}
{"Action":"pass","Package":"example.com/p","Test":"TestA"}
`,
			},
			{
				name: "test started but never finished",
				stream: `{"Action":"start","Package":"example.com/p"}
{"Action":"run","Package":"example.com/p","Test":"TestA"}
{"Action":"pass","Package":"example.com/p","Test":"TestA"}
{"Action":"run","Package":"example.com/p","Test":"TestAborted"}
{"Action":"pass","Package":"example.com/p"}
`,
			},
			{
				name: "truncated trailing JSON object",
				stream: `{"Action":"start","Package":"example.com/p"}
{"Action":"run","Package":"example.com/p","Test":"TestA"}
{"Action":"pass","Package":"example.com/p","Test":"TestA"}
{"Action":"pass","Package":"example.com/p"}
{"Action":"start","Package":"example.com/p2`,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				ev := newGoTestEvents(1)
				_, _ = ev.Write([]byte(tc.stream))
				ev.Finish()
				facts := ev.Facts()
				if facts.RunnerCompleted {
					t.Fatalf("expected RunnerCompleted=false for %s, got %+v", tc.name, facts)
				}
				if reason := validateGoTestEvents(ev); reason == "" {
					t.Fatalf("expected validation rejection for %s", tc.name)
				}
			})
		}
	})
}

func TestEvaluatePopulatesFactsV1AndPreservesNonTestCommands(t *testing.T) {
	repo := newGoFixtureRepo(t)
	repo.write("calc/calc.go", "package calc\n\nfunc Inc(x int) int { return x + 1 }\n")
	repo.write("calc/calc_test.go", `package calc
import "testing"
func TestInc(t *testing.T) {
	if Inc(1) != 2 {
		t.Fatal("bad inc")
	}
}
func TestSkipMe(t *testing.T) {
	t.Skip("skip")
}
`)
	repo.write("empty/empty.go", "package empty\n\nfunc Zero() int { return 0 }\n")
	ref, _ := repo.commitAll("facts_v1 fixture")

	// 1. Normal go test populates facts_v1 and validates cleanly.
	passRep, err := Evaluate(t.Context(), Request{RepoDir: repo.dir, Ref: ref, Commands: []string{"go test -count=1 ./calc"}})
	if err != nil {
		t.Fatal(err)
	}
	if !passRep.Passed || passRep.FactsV1 == nil || !passRep.FactsV1.RunnerCompleted || passRep.FactsV1.TestsRun != 1 || passRep.FactsV1.TestsPassed != 1 || passRep.FactsV1.TestsFailed != 0 || passRep.FactsV1.TestsSkipped != 1 {
		t.Fatalf("unexpected pass report facts_v1: passed=%v facts=%+v", passRep.Passed, passRep.FactsV1)
	}
	if err := ValidateReportEvidence(passRep); err != nil {
		t.Fatalf("ValidateReportEvidence failed: %v", err)
	}

	// 2. Non-test command (echo ok) passes with nil facts_v1.
	echoRep, err := Evaluate(t.Context(), Request{RepoDir: repo.dir, Ref: ref, Commands: []string{"echo ok"}})
	if err != nil {
		t.Fatal(err)
	}
	if !echoRep.Passed || echoRep.FactsV1 != nil || echoRep.Checks[0].FactsV1 != nil {
		t.Fatalf("expected non-test command to pass with nil facts_v1, got passed=%v facts=%+v", echoRep.Passed, echoRep.FactsV1)
	}
	if err := ValidateReportEvidence(echoRep); err != nil {
		t.Fatalf("ValidateReportEvidence(echo) failed: %v", err)
	}

	// 3. Empty package fails with exit 0 and tests_run=0.
	emptyRep, err := Evaluate(t.Context(), Request{RepoDir: repo.dir, Ref: ref, Commands: []string{"go test ./empty"}})
	if err != nil {
		t.Fatal(err)
	}
	if emptyRep.Passed || emptyRep.Checks[0].ExitCode != 0 || emptyRep.FactsV1 == nil || emptyRep.FactsV1.TestsRun != 0 {
		t.Fatalf("expected empty package to fail with tests_run=0, got passed=%v exit=%d facts=%+v", emptyRep.Passed, emptyRep.Checks[0].ExitCode, emptyRep.FactsV1)
	}

	// 4. Forged passed report with incomplete or zero-test facts_v1 is rejected by ValidateReportEvidence.
	forged := passRep
	forged.FactsV1 = &TestRunFacts{TestsRun: 0, RunnerCompleted: true}
	forged.Checks = append([]CheckResult(nil), passRep.Checks...)
	forged.Checks[0].FactsV1 = &TestRunFacts{TestsRun: 0, RunnerCompleted: true}
	forged.EvidenceSHA256 = ComputeEvidenceSHA256(forged)
	if err := ValidateReportEvidence(forged); err == nil {
		t.Fatal("expected ValidateReportEvidence to reject passed report with tests_run=0")
	}
}

func TestGoTestEventsPackagesSortedUniqueAcrossPassedSkippedAndFailed(t *testing.T) {
	ev := newGoTestEvents(1)
	stream := `{"Action":"start","Package":"example.com/zeta"}
{"Action":"run","Package":"example.com/zeta","Test":"TestZ1"}
{"Action":"pass","Package":"example.com/zeta","Test":"TestZ1"}
{"Action":"pass","Package":"example.com/zeta"}
{"Action":"start","Package":"example.com/skipped"}
{"Action":"run","Package":"example.com/skipped","Test":"TestS1"}
{"Action":"skip","Package":"example.com/skipped","Test":"TestS1"}
{"Action":"pass","Package":"example.com/skipped"}
{"Action":"start","Package":"example.com/empty"}
{"Action":"output","Package":"example.com/empty","Output":"?   \texample.com/empty\t[no test files]\n"}
{"Action":"skip","Package":"example.com/empty"}
{"Action":"start","Package":"example.com/failed_only"}
{"Action":"run","Package":"example.com/failed_only","Test":"TestBad"}
{"Action":"fail","Package":"example.com/failed_only","Test":"TestBad"}
{"Action":"fail","Package":"example.com/failed_only"}
{"Action":"start","Package":"example.com/alpha"}
{"Action":"run","Package":"example.com/alpha","Test":"TestA1"}
{"Action":"pass","Package":"example.com/alpha","Test":"TestA1"}
{"Action":"run","Package":"example.com/alpha","Test":"TestA2"}
{"Action":"fail","Package":"example.com/alpha","Test":"TestA2"}
{"Action":"fail","Package":"example.com/alpha"}
{"Action":"start","Package":"example.com/zeta"}
{"Action":"run","Package":"example.com/zeta","Test":"TestZ2"}
{"Action":"pass","Package":"example.com/zeta","Test":"TestZ2"}
{"Action":"pass","Package":"example.com/zeta"}
`
	_, _ = ev.Write([]byte(stream))
	ev.Finish()
	facts := ev.Facts()
	wantPkgs := []string{"example.com/alpha", "example.com/zeta"}
	if !slices.Equal(facts.Packages, wantPkgs) {
		t.Fatalf("Packages = %v, want %v (facts=%+v)", facts.Packages, wantPkgs, facts)
	}
	if facts.TestsPassed != 3 || facts.TestsFailed != 2 || facts.TestsSkipped != 1 {
		t.Fatalf("unexpected counters: %+v", facts)
	}

	agg := aggregateTestRunFacts([]CheckResult{
		{Command: "go test ./b", FactsV1: &TestRunFacts{TestsRun: 1, TestsPassed: 1, RunnerCompleted: true, Packages: []string{"example.com/b", "example.com/a"}}},
		{Command: "go test ./c", FactsV1: &TestRunFacts{TestsRun: 2, TestsPassed: 2, RunnerCompleted: true, Packages: []string{"example.com/c", "example.com/a"}}},
	})
	if agg == nil || !slices.Equal(agg.Packages, []string{"example.com/a", "example.com/b", "example.com/c"}) {
		t.Fatalf("unexpected aggregated packages: %+v", agg)
	}
}
