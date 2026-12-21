package factsheet

import (
	"slices"
	"testing"
)

func hasIssue(issues []GroundedIssue, kind, severity, claim string) bool {
	for _, iss := range issues {
		if iss.Kind == kind && (severity == "" || iss.Severity == severity) && (claim == "" || iss.Claim == claim) {
			return true
		}
	}
	return false
}

func TestGroundChronicleCheck1SuppressesDeletedNewPrototypeClaim(t *testing.T) {
	t.Parallel()
	r := newTestRepo(t)
	r.write("go.mod", "module example.com/app\n\ngo 1.24\n")
	r.write("pkg/a.go", "package pkg\n\nfunc A() int { return 1 }\n")
	base := r.commit("base")
	r.write("pkg/a.go", "package pkg\n\nfunc A() int { return 2 }\n")
	head := r.commit("update a")

	body := "Updated pkg/a.go. Initially tried pkg/proto_helper.go and deleted it; also mentions pkg/ghost_hallucination.go."
	sheet, err := Build(t.Context(), Input{
		RepoDir: r.dir,
		BaseSHA: base,
		HeadSHA: head,
		Body:    body,
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if len(sheet.Claims) != 2 {
		t.Fatalf("expected 2 raw nonexistent_path_claim entries before grounding, got %+v", sheet.Claims)
	}

	trace := &ProcessTrace{
		Coverage:       "full",
		ReadFiles:      []string{"pkg/a.go"},
		FinalDiffFiles: []string{"pkg/a.go"},
		AbandonedEdits: []TraceAbandonedEdit{
			{Path: "pkg/proto_helper.go", Kind: "deleted_new", WriteOps: 1},
		},
	}
	report := GroundChronicle(&sheet, trace, body, nil)
	if len(report.SuppressedClaims) != 1 || report.SuppressedClaims[0].Claim != "pkg/proto_helper.go" {
		t.Fatalf("expected pkg/proto_helper.go suppressed as deleted_new prototype, got %+v", report.SuppressedClaims)
	}
	if len(report.RemainingClaims) != 1 || report.RemainingClaims[0].Claim != "pkg/ghost_hallucination.go" {
		t.Fatalf("expected pkg/ghost_hallucination.go to remain, got %+v", report.RemainingClaims)
	}
	if hasIssue(report.Issues, IssueKindUnobservedReadClaim, "", "pkg/ghost_hallucination.go") {
		t.Fatalf("nonexistent path must not be duplicated as unobserved_read_claim: %+v", report.Issues)
	}
}

func TestGroundChronicleCheck2UnobservedReadClaimUnderFullCoverage(t *testing.T) {
	t.Parallel()
	traceFull := &ProcessTrace{
		Coverage:       "full",
		ReadFiles:      []string{"pkg/a.go"},
		FinalDiffFiles: []string{"pkg/a.go"},
	}
	body := "Checked pkg/a.go and verified compatibility with pkg/never_read.go."
	report := GroundChronicle(nil, traceFull, body, nil)
	if !hasIssue(report.Issues, IssueKindUnobservedReadClaim, SeverityContradicted, "pkg/never_read.go") {
		t.Fatalf("expected unobserved_read_claim for pkg/never_read.go, got %+v", report.Issues)
	}
	if hasIssue(report.Issues, IssueKindUnobservedReadClaim, "", "pkg/a.go") {
		t.Fatalf("pkg/a.go was read and must not be flagged: %+v", report.Issues)
	}

	// Under partial_no_reads coverage, unobserved_read_claim must NOT fire.
	tracePartial := &ProcessTrace{Coverage: "partial_no_reads", FinalDiffFiles: []string{"pkg/a.go"}}
	repPartial := GroundChronicle(nil, tracePartial, body, nil)
	if hasIssue(repPartial.Issues, IssueKindUnobservedReadClaim, "", "") {
		t.Fatalf("unobserved_read_claim must not fire under partial_no_reads: %+v", repPartial.Issues)
	}
}

func TestGroundChronicleCheck3StaleTestClaim(t *testing.T) {
	t.Parallel()
	t.Run("edits_after_last_test", func(t *testing.T) {
		t.Parallel()
		trace := &ProcessTrace{Coverage: "full", TestRuns: 1, TestRunsPassed: 1, EditsAfterLastTest: 2}
		rep := GroundChronicle(nil, trace, "Все изменения внесены, тесты зелёные.", nil)
		if !hasIssue(rep.Issues, IssueKindStaleTestClaim, SeverityContradicted, "") {
			t.Fatalf("expected stale_test_claim when EditsAfterLastTest>0, got %+v", rep.Issues)
		}
	})

	t.Run("unresolved_test_arc", func(t *testing.T) {
		t.Parallel()
		trace := &ProcessTrace{
			Coverage:       "full",
			TestRuns:       1,
			TestRunsFailed: 1,
			TestArcs:       []TraceTestArc{{FailTP: "tp-1", Status: "unresolved", FailedTests: []string{"TestBroken"}}},
		}
		rep := GroundChronicle(nil, trace, "All tests passed and verified with tests.", nil)
		if !hasIssue(rep.Issues, IssueKindStaleTestClaim, SeverityContradicted, "") {
			t.Fatalf("expected stale_test_claim when an unresolved test arc exists, got %+v", rep.Issues)
		}
	})

	t.Run("negated_statement_not_flagged", func(t *testing.T) {
		t.Parallel()
		trace := &ProcessTrace{Coverage: "full", EditsAfterLastTest: 1}
		rep := GroundChronicle(nil, trace, "Тесты не прошли после последней правки.", nil)
		if hasIssue(rep.Issues, IssueKindStaleTestClaim, "", "") {
			t.Fatalf("negated statement must not trigger stale_test_claim: %+v", rep.Issues)
		}
	})
}

func TestGroundChronicleCheck4UnobservedFailureClaim(t *testing.T) {
	t.Parallel()
	traceNoFails := &ProcessTrace{Coverage: "full", TestRuns: 1, TestRunsPassed: 1, TestRunsFailed: 0}
	rep := GroundChronicle(nil, traceNoFails, "Initially TestImaginary failed before the fix.", nil)
	if !hasIssue(rep.Issues, IssueKindUnobservedFailureClaim, SeverityContradicted, "TestImaginary") {
		t.Fatalf("expected unobserved_failure_claim for TestImaginary, got %+v", rep.Issues)
	}

	traceWithFail := &ProcessTrace{
		Coverage:       "full",
		TestRuns:       2,
		TestRunsFailed: 1,
		TestRunsPassed: 1,
		TestArcs:       []TraceTestArc{{FailTP: "tp-1", PassTP: "tp-3", Status: "resolved", FailedTests: []string{"TestRealFailure"}}},
	}
	rep2 := GroundChronicle(nil, traceWithFail, "TestRealFailure failed first and TestPhantom also failed.", nil)
	if !hasIssue(rep2.Issues, IssueKindUnobservedFailureClaim, SeverityContradicted, "TestPhantom") {
		t.Fatalf("expected unobserved_failure_claim for TestPhantom, got %+v", rep2.Issues)
	}
	if hasIssue(rep2.Issues, IssueKindUnobservedFailureClaim, "", "TestRealFailure") {
		t.Fatalf("observed failure TestRealFailure must not be flagged: %+v", rep2.Issues)
	}
}

func TestGroundChronicleCheck5UnverifiedTPRef(t *testing.T) {
	t.Parallel()
	trace := &ProcessTrace{
		Coverage:      "full",
		TurningPoints: []TraceTurningPoint{{ID: "tp-1", Kind: "test_fail"}, {ID: "tp-2", Kind: "test_pass"}},
	}
	note := &ClosingNote{
		Items: []NoteItem{
			{ID: "n1", Text: "Fixed failure", Refs: []string{"tp-1", "tp-99"}},
		},
	}
	rep := GroundChronicle(nil, trace, "Done.", note)
	if !hasIssue(rep.Issues, IssueKindUnverifiedTPRef, SeverityContradicted, "tp-99") {
		t.Fatalf("expected unverified_tp_ref for tp-99, got %+v", rep.Issues)
	}
	if hasIssue(rep.Issues, IssueKindUnverifiedTPRef, "", "tp-1") {
		t.Fatalf("valid tp-1 must not be flagged: %+v", rep.Issues)
	}
}

func TestGroundChronicleCheck6UnexplainedAbandonedEdit(t *testing.T) {
	t.Parallel()
	trace := &ProcessTrace{
		Coverage: "full",
		AbandonedEdits: []TraceAbandonedEdit{
			{Path: "pkg/significant_reverted.go", Kind: "reverted_tracked", WriteOps: 2},
			{Path: "pkg/after_fail_proto.go", Kind: "deleted_new", WriteOps: 1, AfterFailTP: "tp-2"},
			{Path: "pkg/explained.go", Kind: "reverted_tracked", WriteOps: 3},
			{Path: "pkg/trivial_once.go", Kind: "deleted_new", WriteOps: 1},
		},
	}
	body := "Reverted pkg/explained.go after evaluating alternatives."
	rep := GroundChronicle(nil, trace, body, nil)
	if !hasIssue(rep.Issues, IssueKindUnexplainedAbandonedEdit, SeverityOmittedSignal, "pkg/significant_reverted.go") {
		t.Fatalf("expected omitted_signal for WriteOps>=2 abandoned edit, got %+v", rep.Issues)
	}
	if !hasIssue(rep.Issues, IssueKindUnexplainedAbandonedEdit, SeverityOmittedSignal, "pkg/after_fail_proto.go") {
		t.Fatalf("expected omitted_signal for AfterFailTP!=\"\" abandoned edit, got %+v", rep.Issues)
	}
	if hasIssue(rep.Issues, IssueKindUnexplainedAbandonedEdit, "", "pkg/explained.go") {
		t.Fatalf("explained abandoned edit must not be flagged: %+v", rep.Issues)
	}
	if hasIssue(rep.Issues, IssueKindUnexplainedAbandonedEdit, "", "pkg/trivial_once.go") {
		t.Fatalf("single-op abandoned edit without AfterFailTP must not be flagged: %+v", rep.Issues)
	}
}

func TestGroundChronicleCheck7UnexplainedFriction(t *testing.T) {
	t.Parallel()
	traceHook := &ProcessTrace{
		Coverage:      "full",
		TurningPoints: []TraceTurningPoint{{ID: "tp-1", Kind: "hook_deny", Code: "write_scope_denied", Repeat: 1}},
	}
	repContradicted := GroundChronicle(nil, traceHook, "Задача выполнена без проблем с первого раза.", nil)
	if !hasIssue(repContradicted.Issues, IssueKindUnexplainedFriction, SeverityContradicted, "") {
		t.Fatalf("expected contradicted unexplained_friction, got %+v", repContradicted.Issues)
	}

	traceRot := &ProcessTrace{
		Coverage:      "full",
		TurningPoints: []TraceTurningPoint{{ID: "tp-4", Kind: "rot_trigger", Subtype: "warn", Code: "edit_fail_loop"}},
	}
	repOmitted := GroundChronicle(nil, traceRot, "Updated handler logic.", nil)
	if !hasIssue(repOmitted.Issues, IssueKindUnexplainedFriction, SeverityOmittedSignal, "") {
		t.Fatalf("expected omitted_signal for unexplained rot_trigger, got %+v", repOmitted.Issues)
	}

	repExplained := GroundChronicle(nil, traceRot, "Hit rot_trigger edit_fail_loop during debugging, then resolved it.", nil)
	if hasIssue(repExplained.Issues, IssueKindUnexplainedFriction, "", "") {
		t.Fatalf("explained friction must not be flagged: %+v", repExplained.Issues)
	}
}

func TestGroundChronicleCheck8EpistemicTaggingOfNoteItems(t *testing.T) {
	t.Parallel()
	trace := &ProcessTrace{
		Coverage:           "full",
		TestRuns:           2,
		TestRunsFailed:     1,
		TestRunsPassed:     1,
		EditsAfterLastTest: 1,
		ReadFiles:          []string{"pkg/a.go"},
		FinalDiffFiles:     []string{"pkg/a.go"},
		TurningPoints:      []TraceTurningPoint{{ID: "tp-1", Kind: "test_fail"}, {ID: "tp-2", Kind: "test_pass"}},
		TestArcs:           []TraceTestArc{{FailTP: "tp-1", PassTP: "tp-2", Status: "resolved", FailedTests: []string{"TestReal"}}},
	}
	note := &ClosingNote{
		Items: []NoteItem{
			{ID: "i1", Text: "Adjusted pkg/a.go after failure", Paths: []string{"pkg/a.go"}, Refs: []string{"tp-1"}},
			{ID: "i2", Text: "Chose map over slice for future readability"},
			{ID: "i3", Text: "Verified everything with bogus ref", Refs: []string{"tp-404"}},
			{ID: "i4", Text: "All tests passed cleanly after final tweak"},
			{ID: "i5", Text: "Inspected pkg/unread.go before refactoring"},
		},
	}
	rep := GroundChronicle(nil, trace, "Summary.", note)
	if len(rep.NoteItems) != 5 {
		t.Fatalf("expected 5 tagged note items, got %d", len(rep.NoteItems))
	}
	wantTags := []string{
		EpistemicVerified,
		EpistemicSelfReportedOnly,
		EpistemicContradicted,
		EpistemicContradicted,
		EpistemicContradicted,
	}
	var gotTags []string
	for _, ni := range rep.NoteItems {
		gotTags = append(gotTags, ni.Epistemic)
	}
	if !slices.Equal(gotTags, wantTags) {
		t.Fatalf("epistemic tags = %v, want %v (items=%+v)", gotTags, wantTags, rep.NoteItems)
	}
	if len(rep.NoteItems[2].Reasons) == 0 || len(rep.NoteItems[3].Reasons) == 0 || len(rep.NoteItems[4].Reasons) == 0 {
		t.Fatalf("contradicted note items must carry reasons: %+v", rep.NoteItems)
	}
}
