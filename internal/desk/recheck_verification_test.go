package desk

import (
	"slices"
	"testing"

	"vernier/internal/openspec"
)

// Two report tasks exercise input verification independently of Git merge checks.
type inputVerificationFixture struct {
	client
	source, report string
}

func newInputVerificationFixture(t *testing.T) *inputVerificationFixture {
	t.Helper()
	t.Setenv("VRN_OV_HUB_REPO", "")
	f := &inputVerificationFixture{client: client{handler: featureProject(t, "").Handler(testHost)}}
	f.read(t)
	f.source = f.post(t, Command{Action: "create", Title: "CSV", Repo: "none"}, 200)
	f.report = f.post(t, Command{Action: "create", Title: "Report", Repo: "none"}, 200)
	f.approve(t, Command{Action: "plan", Task: f.source, Rows: []Criteria{{Text: "CSV in USD"}}})
	f.approve(t, Command{Action: "plan", Task: f.report, Rows: []Criteria{{
		Text: "Report from CSV", Inputs: []InputRef{{Task: f.source, Part: "R1"}},
	}}})
	return f
}

func (f *inputVerificationFixture) approve(t *testing.T, cmd Command) {
	t.Helper()
	cmd.Rev = f.Rev
	res := acceptedAction(t, postFeature(f.handler, cmd))
	f.read(t)
	f.post(t, Command{Action: "approve", ID: res.Request}, 200)
}

func (f *inputVerificationFixture) checkReport(t *testing.T, state string, due ...string) recheckTask {
	t.Helper()
	report := findRecheckTask(t, readRecheckState(t, f.handler), f.report)
	if report.State != state || len(report.Parts) != 1 || !slices.Equal(report.Parts[0].ChecksDue, due) {
		t.Fatalf("want %s with checks_due=%v, got %+v", state, due, report)
	}
	return report
}

func (f *inputVerificationFixture) verify(t *testing.T, check recheckRecord, status int) {
	t.Helper()
	f.post(t, Command{
		Action: "record_input_check", Task: f.report, ID: check.ID, Digest: check.Digest,
		Passed: boolPtr(true), Body: "Currency matches",
	}, status)
}

func TestRecheckInvalidatedWhenApprovedInputDisappears(t *testing.T) {
	f := newInputVerificationFixture(t)
	f.approve(t, Command{Action: "submit", Task: f.source, Part: "R1", Body: "100 USD"})
	f.approve(t, Command{Action: "submit", Task: f.report, Part: "R1", Body: "Report"})
	initial := f.checkReport(t, "checks_due", inputCheckKey)
	if len(initial.InputChecks) != 1 {
		t.Fatalf("expected a single check, got %+v", initial.InputChecks)
	}
	first := initial.InputChecks[0]
	f.verify(t, first, 200)
	f.checkReport(t, "evidence_complete")

	// Extending the plan without changing R1 keeps its accepted version.
	f.approve(t, Command{Action: "plan", Task: f.source, Rows: []Criteria{{Text: "CSV in USD"}, {Text: "Notes"}}})
	f.checkReport(t, "evidence_complete")
	f.approve(t, Command{Action: "plan", Task: f.source, Rows: []Criteria{{Text: "CSV in EUR"}, {Text: "Notes"}}})
	for _, sync := range []bool{false, true} {
		if sync {
			f.post(t, Command{Action: "sync_input_checks", Task: f.report}, 200)
		}
		report := f.checkReport(t, "checks_due", inputCheckKey)
		part := report.Parts[0]
		if len(part.Inputs) != 1 || part.Inputs[0].RequestID != 0 || part.InputCheck != nil {
			t.Fatalf("stale input still current: %+v", part)
		}
		if len(report.InputChecks) != 1 || report.InputChecks[0].ID != first.ID ||
			report.InputChecks[0].IsLatest || report.InputChecks[0].Status != "superseded_passed" {
			t.Fatalf("lost or active history: %+v", report.InputChecks)
		}
	}
	f.verify(t, first, 400)
	f.approve(t, Command{Action: "submit", Task: f.source, Part: "R1", Body: "95 EUR"})
	next := f.checkReport(t, "checks_due", inputCheckKey)
	current := next.Parts[0].InputCheck
	if current == nil || !current.IsLatest || current.Digest == first.Digest || current.Status != "pending" {
		t.Fatalf("expected new verification, got %+v", current)
	}
	f.verify(t, *current, 200)
	f.checkReport(t, "evidence_complete")
}

func TestRecheckScenarioCannotReplaceInputVerification(t *testing.T) {
	f := newInputVerificationFixture(t)
	submit := func(body string) {
		t.Helper()
		f.approve(t, Command{Action: "submit", Task: f.report, Part: "R1", Body: body,
			Evidence: []openspec.ScenarioEvidence{{Scenario: inputCheckKey, Status: openspec.EvidencePassed, Test: "Verify CSV"}}})
	}
	submit("Missing source")
	if got := f.checkReport(t, "checks_due", inputCheckKey); len(got.InputChecks) != 0 {
		t.Fatalf("unexpected verification without a source: %+v", got.InputChecks)
	}
	f.approve(t, Command{Action: "submit", Task: f.source, Part: "R1", Body: "100 USD"})
	submit("Pending verification")
	pending := f.checkReport(t, "checks_due", inputCheckKey)
	check := pending.Parts[0].InputCheck
	if check == nil || check.Status != "pending" {
		t.Fatalf("expected pending verification, got %+v", check)
	}
	f.post(t, Command{Action: "record_input_check", Task: f.report, ID: check.ID,
		Digest: check.Digest, Passed: boolPtr(false), Body: "Mismatch"}, 200)
	submit("Failed verification")
	f.checkReport(t, "checks_due", inputCheckKey)
	f.verify(t, *check, 200)
	f.checkReport(t, "evidence_complete")
}

func TestRecheckNamesakeWithoutInputsIsOrdinaryScenario(t *testing.T) {
	f := newInputVerificationFixture(t)
	f.approve(t, Command{Action: "plan", Task: f.report, Rows: []Criteria{{
		Text: "Standalone report", RequiredChecks: []string{inputCheckKey},
	}}})
	f.approve(t, Command{Action: "submit", Task: f.report, Part: "R1", Body: "Report",
		Evidence: []openspec.ScenarioEvidence{{Scenario: inputCheckKey, Status: openspec.EvidencePassed, Test: "Verify input file"}}})
	report := f.checkReport(t, "evidence_complete")
	if len(report.InputChecks) != 0 {
		t.Fatalf("standalone scenario created input checks: %+v", report.InputChecks)
	}
}
