package openspec

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"pgregory.net/rapid"
)

const (
	demoSpecPath    = "openspec/specs/demo/spec.md"
	demoTestRef     = "internal/openspec/merge_test.go#TestValidateSpecMarkdown"
	demoBaseHeading = "# Capability: demo\n## Requirements\n"
)

func demoExportReq() string {
	return "### Requirement: Export\n" +
		"System SHALL export data.\n" +
		"#### Scenario: Example\n" +
		"- **WHEN** client requests export\n" +
		"- **THEN** export is written\n" +
		"- Test: `" + demoTestRef + "`\n"
}

func TestEmptyThenPreservesEARSDiagnostic(t *testing.T) {
	base := demoBaseHeading + demoExportReq()
	for _, tc := range []struct {
		name    string
		replace string
	}{
		{"bare empty THEN clause", "- **THEN**"},
		{"ellipsis placeholder THEN clause", "- **THEN** ..."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc := strings.Replace(base, "- **THEN** export is written", tc.replace, 1)
			_, err := requirements(File{Path: demoSpecPath, Body: doc}, false, nil)
			if err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
			rem, ok := ExtractRemediation(err)
			if !ok || rem.RuleID != "spec.ears-empty-clause" || strings.TrimSpace(rem.RemediationHint) == "" {
				t.Fatalf("expected spec.ears-empty-clause remediation with hint, got ok=%v rem=%+v err=%v", ok, rem, err)
			}
			if !strings.Contains(err.Error(), demoSpecPath+":7:") {
				t.Fatalf("err %q missing expected line 7 location", err.Error())
			}
		})
	}

	emptyWhen := strings.Replace(base, "- **WHEN** client requests export", "- **WHEN**", 1)
	if _, err := requirements(File{Path: demoSpecPath, Body: emptyWhen}, false, nil); err == nil {
		t.Fatal("expected error for empty WHEN clause")
	} else if rem, ok := ExtractRemediation(err); !ok || rem.RuleID != "spec.ears-empty-clause" {
		t.Fatalf("expected spec.ears-empty-clause remediation for empty WHEN, got ok=%v rem=%+v err=%v", ok, rem, err)
	}

	if issues := ValidateSpecMarkdown(demoSpecPath, base, false); len(issues) != 0 {
		t.Fatalf("expected valid control spec, got %+v", issues)
	}
}

func TestEmptyTestReferenceRejectedLocally(t *testing.T) {
	base := demoBaseHeading + demoExportReq()
	testLine := "- Test: `" + demoTestRef + "`\n"

	for _, tc := range []struct {
		name      string
		line      string
		delta     bool
		wantValid bool
	}{
		{"empty backticks in baseline", "- Test: ``\n", false, false},
		{"whitespace inside backticks in baseline", "- Test: `   `\n", false, false},
		{"bare test marker without ref in baseline", "- Test:\n", false, false},
		{"empty backticks in delta", "- Test: ``\n", true, false},
		{"missing test line in baseline", "", false, false},
		{"named test reference in baseline", testLine, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc := strings.Replace(base, testLine, tc.line, 1)
			path := demoSpecPath
			if tc.delta {
				doc = strings.Replace(doc, "## Requirements\n", "## ADDED Requirements\n", 1)
				path = "openspec/changes/demo/specs/demo/spec.md"
			}
			if gotValid := len(ValidateSpecMarkdown(path, doc, tc.delta)) == 0; gotValid != tc.wantValid {
				t.Fatalf("ValidateSpecMarkdown valid=%v, want %v", gotValid, tc.wantValid)
			}
			if reqs, err := requirements(File{Path: path, Body: doc}, tc.delta, nil); (err == nil) != tc.wantValid {
				t.Fatalf("requirements() err=%v reqs=%+v, wantValid=%v", err, reqs, tc.wantValid)
			}
		})
	}
}

func TestInlineCodeModalVerbIgnoredAsNormative(t *testing.T) {
	base := demoBaseHeading + demoExportReq()
	const orig = "System SHALL export data."

	for _, tc := range []struct {
		name      string
		statement string
		wantValid bool
	}{
		{"MUST only inside single-backtick inline code", "The label says `I MUST export` on screen.", false},
		{"SHALL only inside double-backtick inline code", "The label says ``I SHALL export`` on screen.", false},
		{"MUST only inside multi-line inline code span", "The label says `I\nMUST export` on screen.", false},
		{"control without modal verb", "The label says `I can export` on screen.", false},
		{"control with MUST in prose and inline code literal", "The label MUST display `I can export` on screen.", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc := strings.Replace(base, orig, tc.statement, 1)
			issues := ValidateSpecMarkdown(demoSpecPath, doc, false)
			if gotValid := len(issues) == 0; gotValid != tc.wantValid {
				t.Fatalf("ValidateSpecMarkdown valid=%v (issues=%v), want %v", gotValid, issues, tc.wantValid)
			}
		})
	}
}

func TestMergePreservesRequirementWithoutSpaceAfterColon(t *testing.T) {
	exportReq := demoExportReq()
	importWithSpace := strings.Replace(exportReq, "Requirement: Export", "Requirement: Import", 1)
	importNoSpace := strings.Replace(importWithSpace, ": Import", ":Import", 1)

	for _, tc := range []struct {
		name     string
		firstReq string
	}{
		{"without space after colon", importNoSpace},
		{"control with space after colon", importWithSpace},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc := demoBaseHeading + tc.firstReq + exportReq
			if issues := ValidateSpecMarkdown(demoSpecPath, doc, false); len(issues) != 0 {
				t.Fatalf("ValidateSpecMarkdown failed on input: %+v", issues)
			}
			res, err := MergeBaselineSpec3Way(doc, doc, doc, "demo")
			if err != nil || !res.Clean || len(res.Conflicts) != 0 {
				t.Fatalf("expected clean self-merge, got err=%v res=%+v", err, res)
			}
			if got := strings.Count(res.Merged, "### Requirement:"); got != 2 {
				t.Fatalf("expected 2 requirements after self-merge, got %d:\n%s", got, res.Merged)
			}
			reqs, err := requirements(File{Path: demoSpecPath, Body: res.Merged}, false, nil)
			if err != nil || len(reqs) != 2 || reqs[0].Name != "Import" || reqs[1].Name != "Export" {
				t.Fatalf("unexpected merged requirements: err=%v reqs=%+v", err, reqs)
			}
		})
	}
}

func TestMergePreservesRequirementsSectionIntro(t *testing.T) {
	base := demoBaseHeading + demoExportReq()
	const note = "Only CSV is supported.\n"

	oursAfter := "# Capability: demo\n## Requirements\n" + note + demoExportReq()
	if issues := ValidateSpecMarkdown(demoSpecPath, oursAfter, false); len(issues) != 0 {
		t.Fatalf("ValidateSpecMarkdown failed on oursAfter: %+v", issues)
	}
	resAfter, err := MergeBaselineSpec3Way(base, oursAfter, base, "demo")
	if err != nil || !resAfter.Clean || !strings.Contains(resAfter.Merged, note) {
		t.Fatalf("expected clean merge preserving requirements intro, got err=%v res=%+v", err, resAfter)
	}
	if issues := ValidateSpecMarkdown(demoSpecPath, resAfter.Merged, false); len(issues) != 0 {
		t.Fatalf("merged spec failed validation: %+v", issues)
	}

	oursBefore := "# Capability: demo\n" + note + "## Requirements\n" + demoExportReq()
	resBefore, err := MergeBaselineSpec3Way(base, oursBefore, base, "demo")
	if err != nil || !resBefore.Clean || !strings.Contains(resBefore.Merged, note) {
		t.Fatalf("control preamble edit failed: err=%v res=%+v", err, resBefore)
	}

	theirsAfter := "# Capability: demo\n## Requirements\nOnly JSON is supported.\n" + demoExportReq()
	resConflict, err := MergeBaselineSpec3Way(base, oursAfter, theirsAfter, "demo")
	if err != nil || resConflict.Clean || !slices.Contains(resConflict.Conflicts, "requirements intro") {
		t.Fatalf("expected requirements intro conflict, got err=%v res=%+v", err, resConflict)
	}
}

func TestAdjacentInvariantTestNotAttributedToScenario(t *testing.T) {
	base := demoBaseHeading + demoExportReq()
	testLine := "- Test: `" + demoTestRef + "`\n"
	const invHeading = "### Invariant: INV-001 Export\n"

	for _, tc := range []struct {
		name      string
		doc       string
		wantValid bool
	}{
		{"invariant heading directly before only test ref", strings.Replace(base, testLine, invHeading+testLine, 1), false},
		{"invariants section before invariant test ref", strings.Replace(base, testLine, "## Invariants\n"+invHeading+testLine, 1), false},
		{"control scenario with own test ref followed by invariant", base + "\n" + invHeading + testLine, true},
		{"control scenario with own test ref and no invariant", base, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if gotValid := len(ValidateSpecMarkdown(demoSpecPath, tc.doc, false)) == 0; gotValid != tc.wantValid {
				t.Fatalf("ValidateSpecMarkdown valid=%v, want %v", gotValid, tc.wantValid)
			}
			if reqs, err := requirements(File{Path: demoSpecPath, Body: tc.doc}, false, nil); (err == nil) != tc.wantValid {
				t.Fatalf("requirements() err=%v reqs=%+v, wantValid=%v", err, reqs, tc.wantValid)
			}
		})
	}
}

func TestIndentedCodeBlockScenarioIgnored(t *testing.T) {
	base := demoBaseHeading + demoExportReq()
	head, tail, ok := strings.Cut(base, "#### Scenario:")
	if !ok {
		t.Fatal("missing scenario marker in fixture")
	}
	scenario := "#### Scenario:" + tail
	indented4 := "    " + strings.ReplaceAll(strings.TrimSuffix(scenario, "\n"), "\n", "\n    ") + "\n"
	indentedTab := "\t" + strings.ReplaceAll(strings.TrimSuffix(scenario, "\n"), "\n", "\n\t") + "\n"

	for _, tc := range []struct {
		name      string
		doc       string
		wantValid bool
	}{
		{"scenario only in 4-space indented code block after blank line", head + "\n" + indented4, false},
		{"scenario only in tab-indented code block after blank line", head + "\n" + indentedTab, false},
		{"scenario indented by 4 spaces immediately after paragraph", head + indented4, false},
		{"scenario only inside fenced code block", head + "\n```md\n" + scenario + "```\n", false},
		{"control unindented scenario", head + "\n" + scenario, true},
		{"indented example code block followed by real scenario", head + "\n" + indented4 + "\n" + scenario, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if gotValid := len(ValidateSpecMarkdown(demoSpecPath, tc.doc, false)) == 0; gotValid != tc.wantValid {
				t.Fatalf("ValidateSpecMarkdown valid=%v, want %v", gotValid, tc.wantValid)
			}
			if reqs, err := requirements(File{Path: demoSpecPath, Body: tc.doc}, false, nil); (err == nil) != tc.wantValid {
				t.Fatalf("requirements() err=%v reqs=%+v, wantValid=%v", err, reqs, tc.wantValid)
			}
		})
	}
}

func TestMergeRejectsDuplicateInvariantID(t *testing.T) {
	base := demoBaseHeading + demoExportReq()
	importReq := strings.Replace(demoExportReq(), "Requirement: Export", "Requirement: Import", 1)
	left := base + "\n## Invariants\n### Invariant: INV-001 Export\n- Property: stable order\n"
	rightDup := base + "\n" + importReq + "\n### Invariant: INV-001 Import\n- Property: stable row count\n"

	for label, doc := range map[string]string{"left": left, "rightDup": rightDup} {
		if issues := ValidateSpecMarkdown(demoSpecPath, doc, false); len(issues) != 0 {
			t.Fatalf("%s failed ValidateSpecMarkdown: %+v", label, issues)
		}
		if _, invIssues := ValidateInvariants(map[string]string{"demo": doc}); len(invIssues) != 0 {
			t.Fatalf("%s failed ValidateInvariants: %+v", label, invIssues)
		}
	}

	resDup, err := MergeBaselineSpec3Way(base, left, rightDup, "demo")
	if err != nil || resDup.Clean || !strings.Contains(strings.Join(resDup.Conflicts, "; "), InvariantIssueDuplicateID) {
		t.Fatalf("expected duplicate_invariant_id conflict with Clean=false, got err=%v res=%+v", err, resDup)
	}

	rightDistinct := base + "\n" + importReq + "\n### Invariant: INV-002 Import\n- Property: stable row count\n"
	resDistinct, err := MergeBaselineSpec3Way(base, left, rightDistinct, "demo")
	if err != nil || !resDistinct.Clean || len(resDistinct.Conflicts) != 0 {
		t.Fatalf("expected Clean=true for distinct invariant IDs, got err=%v res=%+v", err, resDistinct)
	}
	if _, invIssues := ValidateInvariants(map[string]string{"demo": resDistinct.Merged}); len(invIssues) != 0 {
		t.Fatalf("merged doc with distinct IDs failed ValidateInvariants: %+v", invIssues)
	}
	if issues := ValidateSpecMarkdown(demoSpecPath, resDistinct.Merged, false); len(issues) != 0 {
		t.Fatalf("merged doc with distinct IDs failed ValidateSpecMarkdown: %+v", issues)
	}
}

func assertParsedRequirementsInvariants(t *testing.T, reqs []Requirement, delta bool) {
	t.Helper()
	if len(reqs) == 0 {
		t.Fatalf("requirements returned empty slice with nil error (delta=%v)", delta)
	}
	for _, r := range reqs {
		if strings.TrimSpace(r.Name) == "" || len(r.Scenarios) == 0 {
			t.Fatalf("invalid requirement accepted: %+v", r)
		}
		for _, sc := range r.Scenarios {
			if strings.TrimSpace(sc.Name) == "" || (!delta && len(sc.Tests) == 0) {
				t.Fatalf("invalid scenario accepted in %q: %+v", r.Name, sc)
			}
			for _, ref := range sc.Tests {
				if strings.TrimSpace(ref) == "" {
					t.Fatalf("empty test reference accepted in scenario %q", sc.Name)
				}
			}
		}
	}
}

func FuzzParseRequirements(f *testing.F) {
	base := demoBaseHeading + demoExportReq()
	seeds := []string{
		base,
		strings.Replace(base, "- **THEN** export is written", "- **THEN**", 1),
		strings.Replace(base, "- Test: `"+demoTestRef+"`\n", "- Test: ``\n", 1),
		strings.Replace(base, "System SHALL export data.", "The label says `I MUST export` on screen.", 1),
		strings.Replace(base, "Requirement: Export", "Requirement:Export", 1),
		strings.Replace(base, "- Test: `"+demoTestRef+"`\n", "### Invariant: INV-001 Export\n- Test: `"+demoTestRef+"`\n", 1),
		"# Capability: demo\n## Requirements\n### Requirement: Export\nSystem SHALL export data.\n\n    #### Scenario: Example\n    - **WHEN** client requests export\n    - **THEN** export is written\n    - Test: `a_test.go#TestA`\n",
		"## ADDED Requirements\n### Requirement: Export\nSystem SHALL export data.\n````md\n```\n#### Scenario: Fake\n- **WHEN** a\n- **THEN** b\n```\n````\n",
		"",
		"### Requirement:\n",
	}
	for _, s := range seeds {
		f.Add(s)
	}

	f.Fuzz(func(t *testing.T, body string) {
		for _, delta := range []bool{false, true} {
			p := demoSpecPath
			if delta {
				p = "openspec/changes/fuzz/specs/demo/spec.md"
			}
			reqs, err := requirements(File{Path: p, Body: body}, delta, nil)
			if err == nil {
				assertParsedRequirementsInvariants(t, reqs, delta)
			}
			if utf8.ValidString(body) && !strings.ContainsRune(body, 0) {
				issues := ValidateSpecMarkdown(p, body, delta)
				if (err == nil) != (len(issues) == 0) {
					t.Fatalf("ValidateSpecMarkdown/requirements mismatch: err=%v issues=%v", err, issues)
				}
			}
		}
	})
}

func FuzzMergeSpecs(f *testing.F) {
	base := demoBaseHeading + demoExportReq()
	importReq := strings.Replace(demoExportReq(), "Requirement: Export", "Requirement: Import", 1)
	importNoSpace := strings.Replace(importReq, ": Import", ":Import", 1)

	f.Add(base, base, base)
	f.Add(base, demoBaseHeading+importNoSpace+demoExportReq(), base)
	f.Add(base, "# Capability: demo\n## Requirements\nOnly CSV is supported.\n"+demoExportReq(), base)
	f.Add(base, base+"\n## Invariants\n### Invariant: INV-001 Export\n- Property: stable order\n", base+"\n"+importReq+"\n### Invariant: INV-001 Import\n- Property: stable row count\n")
	f.Add(base, base+"\n## Invariants\n### Invariant: INV-001 Export\n- Property: stable order\n", base+"\n"+importReq+"\n### Invariant: INV-002 Import\n- Property: stable row count\n")

	f.Fuzz(func(t *testing.T, baseDoc, oursDoc, theirsDoc string) {
		res, err := MergeBaselineSpec3Way(baseDoc, oursDoc, theirsDoc, "fuzzcap")
		if err != nil {
			t.Fatalf("unexpected error for valid capability name: %v", err)
		}
		if !res.Clean {
			return
		}
		const specPath = "openspec/specs/fuzzcap/spec.md"
		if issues := ValidateSpecMarkdown(specPath, res.Merged, false); len(issues) != 0 {
			t.Fatalf("clean merge failed ValidateSpecMarkdown: %+v", issues)
		}
		if _, invIssues := ValidateInvariants(map[string]string{"fuzzcap": res.Merged}); len(invIssues) != 0 {
			t.Fatalf("clean merge failed ValidateInvariants: %+v", invIssues)
		}
		resSelf, err := MergeBaselineSpec3Way(res.Merged, res.Merged, res.Merged, "fuzzcap")
		if err != nil || !resSelf.Clean {
			t.Fatalf("clean merge result is not self-merge idempotent: err=%v conflicts=%v", err, resSelf.Conflicts)
		}
		origReqs, err1 := requirements(File{Path: specPath, Body: res.Merged}, false, nil)
		selfReqs, err2 := requirements(File{Path: specPath, Body: resSelf.Merged}, false, nil)
		if err1 != nil || err2 != nil || len(origReqs) != len(selfReqs) {
			t.Fatalf("self-merge requirement count changed: err1=%v err2=%v len1=%d len2=%d", err1, err2, len(origReqs), len(selfReqs))
		}
	})
}

type rapidMergeFixture struct {
	baseDoc       string
	oursDoc       string
	theirsDoc     string
	expectedNames []string
	expectedIntro string
	collideInvID  bool
}

func buildRapidReqBlock(name, detail string, omitColonSpace, withIndentedCode bool) string {
	sep := ": "
	if omitColonSpace {
		sep = ":"
	}
	var b strings.Builder
	b.WriteString("### Requirement" + sep + name + "\n")
	b.WriteString("The service SHALL enforce " + detail + ".\n")
	if withIndentedCode {
		b.WriteString("\n    #### Scenario: IndentedExample\n    - **WHEN** ignored\n    - **THEN** ignored\n")
	}
	b.WriteString("\n#### Scenario: Verify " + name + "\n")
	b.WriteString("- **WHEN** operator invokes " + detail + "\n")
	b.WriteString("- **THEN** system writes " + detail + " output\n")
	b.WriteString("- Test: `" + demoTestRef + "`\n")
	return b.String()
}

func assembleRapidSpec(intro string, reqs []string, invSection string) string {
	var b strings.Builder
	b.WriteString("# Capability: rapidcap\n\n## Purpose\n\nRapid merge property test.\n\n## Requirements\n")
	if intro != "" {
		b.WriteString("\n" + intro + "\n")
	}
	for _, r := range reqs {
		b.WriteString("\n" + r)
	}
	if invSection != "" {
		b.WriteString("\n" + invSection)
	}
	return b.String()
}

func drawRapidMergeFixture(rt *rapid.T) rapidMergeFixture {
	baseCount := rapid.IntRange(1, 4).Draw(rt, "baseCount")
	oursAddCount := rapid.IntRange(0, 2).Draw(rt, "oursAddCount")
	theirsAddCount := rapid.IntRange(0, 2).Draw(rt, "theirsAddCount")
	introEdit := rapid.IntRange(0, 2).Draw(rt, "introEdit")
	addOursInv := rapid.Bool().Draw(rt, "addOursInv")
	addTheirsInv := rapid.Bool().Draw(rt, "addTheirsInv")
	collideInvID := addOursInv && addTheirsInv && rapid.Bool().Draw(rt, "collideInvID")

	if addOursInv && addTheirsInv && theirsAddCount == 0 {
		theirsAddCount = 1
	}

	baseReqs := make([]string, baseCount)
	oursReqs := make([]string, baseCount)
	theirsReqs := make([]string, baseCount)
	expectedNames := make([]string, 0, baseCount+oursAddCount+theirsAddCount)

	for i := range baseCount {
		name := fmt.Sprintf("BaseReq%d", i+1)
		expectedNames = append(expectedNames, name)
		noSpace := rapid.Bool().Draw(rt, fmt.Sprintf("noSpace_%d", i))
		withCode := rapid.Bool().Draw(rt, fmt.Sprintf("withCode_%d", i))
		body := buildRapidReqBlock(name, fmt.Sprintf("rule%d baseline", i+1), noSpace, withCode)
		baseReqs[i], oursReqs[i], theirsReqs[i] = body, body, body

		switch rapid.IntRange(0, 2).Draw(rt, fmt.Sprintf("modSide_%d", i)) {
		case 1:
			oursReqs[i] = buildRapidReqBlock(name, fmt.Sprintf("rule%d ours update", i+1), noSpace, withCode)
		case 2:
			theirsReqs[i] = buildRapidReqBlock(name, fmt.Sprintf("rule%d theirs update", i+1), noSpace, withCode)
		}
	}

	for i := range oursAddCount {
		name := fmt.Sprintf("OursAdded%d", i+1)
		expectedNames = append(expectedNames, name)
		noSpace := rapid.Bool().Draw(rt, fmt.Sprintf("oursNoSpace_%d", i))
		oursReqs = append(oursReqs, buildRapidReqBlock(name, fmt.Sprintf("ours feature %d", i+1), noSpace, false))
	}
	for i := range theirsAddCount {
		name := fmt.Sprintf("TheirsAdded%d", i+1)
		expectedNames = append(expectedNames, name)
		noSpace := rapid.Bool().Draw(rt, fmt.Sprintf("theirsNoSpace_%d", i))
		theirsReqs = append(theirsReqs, buildRapidReqBlock(name, fmt.Sprintf("theirs feature %d", i+1), noSpace, false))
	}

	const baseInv = "## Invariants\n\n### Invariant: INV-001 Base invariant\n- Property: baseline rows remain ordered\n"
	oursInv, theirsInv := baseInv, baseInv
	if addOursInv {
		oursInv = baseInv + "\n### Invariant: INV-002 Ours invariant\n- Property: ours rows remain deterministic\n"
	}
	if addTheirsInv {
		theirsID := "INV-003"
		if collideInvID {
			theirsID = "INV-002"
		}
		if addOursInv {
			theirsReqs[len(theirsReqs)-1] += "\n### Invariant: " + theirsID + " Theirs invariant\n- Property: theirs count stays positive\n"
		} else {
			theirsInv = baseInv + "\n### Invariant: " + theirsID + " Theirs invariant\n- Property: theirs count stays positive\n"
		}
	}

	oursIntro, theirsIntro, expectedIntro := "", "", ""
	if introEdit == 1 {
		oursIntro, expectedIntro = "Only deterministic CSV records are accepted.", "Only deterministic CSV records are accepted."
	} else if introEdit == 2 {
		theirsIntro, expectedIntro = "Only deterministic JSON records are accepted.", "Only deterministic JSON records are accepted."
	}

	return rapidMergeFixture{
		baseDoc:       assembleRapidSpec("", baseReqs, baseInv),
		oursDoc:       assembleRapidSpec(oursIntro, oursReqs, oursInv),
		theirsDoc:     assembleRapidSpec(theirsIntro, theirsReqs, theirsInv),
		expectedNames: expectedNames,
		expectedIntro: expectedIntro,
		collideInvID:  collideInvID,
	}
}

func assertRapidMergeRoundTrip(rt *rapid.T, fx rapidMergeFixture, merged string) {
	const specPath = "openspec/specs/rapidcap/spec.md"
	if issues := ValidateSpecMarkdown(specPath, merged, false); len(issues) != 0 {
		rt.Fatalf("merged spec failed ValidateSpecMarkdown: %+v", issues)
	}
	invs, invIssues := ValidateInvariants(map[string]string{"rapidcap": merged})
	if len(invIssues) != 0 {
		rt.Fatalf("merged spec failed ValidateInvariants: %+v", invIssues)
	}
	seenInv := make(map[string]bool, len(invs))
	for _, inv := range invs {
		if seenInv[inv.ID] {
			rt.Fatalf("duplicate invariant ID %s in clean merge", inv.ID)
		}
		seenInv[inv.ID] = true
	}

	parsed, err := requirements(File{Path: specPath, Body: merged}, false, nil)
	if err != nil {
		rt.Fatalf("requirements() failed on merged spec: %v", err)
	}
	gotNames := make(map[string]bool, len(parsed))
	for _, r := range parsed {
		gotNames[r.Name] = true
	}
	for _, want := range fx.expectedNames {
		if !gotNames[want] {
			rt.Fatalf("merged spec lost requirement %q; got=%v", want, gotNames)
		}
	}
	if fx.expectedIntro != "" && !strings.Contains(merged, fx.expectedIntro) {
		rt.Fatalf("merged spec lost requirements intro %q", fx.expectedIntro)
	}

	rtRes, err := MergeBaselineSpec3Way(merged, merged, merged, "rapidcap")
	if err != nil || !rtRes.Clean {
		rt.Fatalf("round-trip self-merge failed: err=%v res=%+v", err, rtRes)
	}
	rtReqs, err := requirements(File{Path: specPath, Body: rtRes.Merged}, false, nil)
	if err != nil || len(rtReqs) != len(parsed) {
		rt.Fatalf("round-trip changed requirement count: err=%v got=%d want=%d", err, len(rtReqs), len(parsed))
	}
	if _, rtInvIssues := ValidateInvariants(map[string]string{"rapidcap": rtRes.Merged}); len(rtInvIssues) != 0 {
		rt.Fatalf("round-trip failed ValidateInvariants: %+v", rtInvIssues)
	}
}

func TestMergeSpecsRapidPreservesBaseRequirementsAndUniqueInvariants(t *testing.T) {
	iterations := 0
	rapid.Check(t, func(rt *rapid.T) {
		iterations++
		fx := drawRapidMergeFixture(rt)
		res, err := MergeBaselineSpec3Way(fx.baseDoc, fx.oursDoc, fx.theirsDoc, "rapidcap")
		if err != nil {
			rt.Fatalf("MergeBaselineSpec3Way error: %v", err)
		}
		if fx.collideInvID {
			if res.Clean {
				rt.Fatalf("expected Clean=false for colliding invariant ID, got Merged:\n%s", res.Merged)
			}
			return
		}
		if !res.Clean || len(res.Conflicts) != 0 {
			rt.Fatalf("expected clean merge without removals or conflicts, got Clean=%v Conflicts=%v", res.Clean, res.Conflicts)
		}
		assertRapidMergeRoundTrip(rt, fx, res.Merged)
	})
	if iterations == 0 {
		t.Fatal("expected rapid property check to run at least one iteration")
	}
}
