package eval

import (
	"strings"
	"testing"
)

func TestObservedEvidenceIntegrity(t *testing.T) {
	r := Report{CommitSHA: strings.Repeat("a", 40), TreeSHA: strings.Repeat("b", 40), Passed: true, Checks: []CheckResult{{Command: "go test", Passed: true}}}
	r.EvidenceSHA256 = ComputeEvidenceSHA256(r)
	legacy := FormatEvalScenarioReport(r)
	if digest, err := ValidateIsolatedScenarioReport(legacy, r.CommitSHA, r.TreeSHA); err != nil || digest != r.EvidenceSHA256 || strings.Contains(legacy, "facts_v1") {
		t.Fatal(legacy, err)
	}
	r.Facts = observeRun([]string{"PGHOST=secret", "OTHER=secret", "MOCK_MODE=secret"}, "go test", "./gradlew test", "private-command")
	r.EvidenceSHA256 = ComputeEvidenceSHA256(r)
	summary := FormatEvalScenarioReport(r)
	if !strings.Contains(summary, "go,gradlew,shell:PGHOST,MOCK_MODE:") || strings.Contains(summary, "secret") || strings.Contains(summary, "private-command") {
		t.Fatal(summary)
	}
	if digest, err := ValidateIsolatedScenarioReport(summary, r.CommitSHA, r.TreeSHA); err != nil || digest != r.EvidenceSHA256 {
		t.Fatal(summary, err)
	}
	for _, bad := range []string{strings.Replace(summary, "PGHOST", "PGPORT", 1), summary + " facts_v1=x", strings.Replace(summary, "MOCK_MODE", "UNKNOWN", 1)} {
		if _, err := ValidateIsolatedScenarioReport(bad, r.CommitSHA, r.TreeSHA); err == nil {
			t.Fatalf("accepted modified summary %s", bad)
		}
	}
	r.Facts.Environment = nil
	if ComputeEvidenceSHA256(r) == r.EvidenceSHA256 {
		t.Fatal("environment not bound to digest")
	}
}
