package eval

import (
	"os/exec"
	"testing"
	"time"
)

func TestRegressionBun(t *testing.T) {
	for _, ext := range []string{"ts", "js"} {
		t.Run(ext, func(t *testing.T) {
			f := newGoFixtureRepo(t)
			f.write("src/value.js", "export const x=0")
			base, _ := f.commitAll("broken")
			f.write("src/value.js", "export const x=1")
			file := "src/value.test." + ext
			f.write(file, `import {test, expect, describe} from "bun:test"
 import {x} from "./value"
 describe("group",()=>{test("value (1)",()=>expect(x).toBe(1))})
 test("other",()=>expect(0).toBe(1))`)
			head, _ := f.commitAll("fixed")
			req := RegressionRequest{Runner: "bun", RepoDir: f.dir, BaseRef: base, HeadRef: head, Package: file, Test: "group value (1)"}
			got, err := EvaluateRegression(t.Context(), req)
			if _, lookup := exec.LookPath("bun"); lookup != nil {
				if err != nil || got.Passed || got.HeadRun.Outcome != OutcomeSetupFailed || got.BaseRun.Outcome != OutcomeSetupFailed {
					t.Fatalf("missing bun: %v %+v", err, got)
				}
				return
			}
			if err != nil || !got.Passed || !got.TestOverlayApplied || got.Verdict != VerdictConfirmed || ValidateRegressionEvidence(got) != nil {
				t.Fatalf("%v %+v", err, got)
			}
			req.BaseRef = head
			got, err = EvaluateRegression(t.Context(), req)
			if err != nil || got.Passed || got.Verdict != VerdictBothPassed {
				t.Fatalf("%v %+v", err, got)
			}
		})
	}
}

func TestRegressionJUnitProcess(t *testing.T) {
	f := newGoFixtureRepo(t)
	f.write("value", "0")
	base, _ := f.commitAll("broken")
	f.write("value", "1")
	f.write("src/test/ValueTest.java", "class ValueTest {}")
	head, _ := f.commitAll("fixed")
	req := RegressionRequest{Runner: "junit", RepoDir: f.dir, BaseRef: base, HeadRef: head, Package: "src/test/ValueTest.java", Test: "ValueTest#value"}
	const command = `test -s "$VRN_TEST_FILE" && test "$VRN_TEST_NAME" = "ValueTest#value" || exit 2
 failure=''
 if grep -q 0 value; then failure='<failure type="java.lang.AssertionError"/>';fi
 printf '<testsuite><testcase classname="ValueTest" name="value">%s</testcase></testsuite>' "$failure" > "$VRN_JUNIT_XML"
 test -z "$failure"`
	for _, tc := range []struct {
		name, cmd string
		want      RegressionVerdict
	}{
		{"confirmed", command, VerdictConfirmed},
		{"dirty", "echo bad > unexpected; " + command, VerdictDirtyAfterEval},
		{"missing report", "exit 1", VerdictHeadFailed},
		{"timeout", "sleep 2", VerdictHeadTimeout},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := req
			r.Command = tc.cmd
			if tc.name == "timeout" {
				r.Timeout = 100 * time.Millisecond
			}
			got, err := EvaluateRegression(t.Context(), r)
			if err != nil || got.Verdict != tc.want || got.Passed != (tc.want == VerdictConfirmed) {
				t.Fatalf("%v %+v", err, got)
			}
		})
	}
}
