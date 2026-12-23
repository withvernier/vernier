package openspec

import (
	"sort"
	"strings"
	"testing"
)

func TestChallengeR1NestedFenceDoesNotCountAsScenario(t *testing.T) {
	const deltaPath = "openspec/changes/demo/specs/units/spec.md"
	const basePath = "openspec/specs/units/spec.md"
	const scenarioBlock = "#### Scenario: Example\n- **WHEN** a file is selected\n- **THEN** the rows are exported\n- Test: `units_test.go#TestExport`\n"

	cases := []struct {
		name      string
		delta     bool
		body      string
		wantValid bool
	}{
		{
			name:  "four backticks with nested three backticks in delta",
			delta: true,
			body: "## ADDED Requirements\n### Requirement: Export\nThe system SHALL export rows.\n\n" +
				"````markdown\n```\n" + scenarioBlock + "```\n````\n",
			wantValid: false,
		},
		{
			name:  "four backticks with info string on inner three backticks",
			delta: false,
			body: "# Capability: units\n\n## Requirements\n\n### Requirement: Export\nThe system SHALL export rows.\n\n" +
				"````markdown\n```go\n" + scenarioBlock + "```\n````\n",
			wantValid: false,
		},
		{
			name:  "four tildes with nested three tildes",
			delta: true,
			body: "## ADDED Requirements\n### Requirement: Export\nThe system SHALL export rows.\n\n" +
				"~~~~markdown\n~~~\n" + scenarioBlock + "~~~\n~~~~\n",
			wantValid: false,
		},
		{
			name:  "four backticks with trailing text on inner four backticks",
			delta: true,
			body: "## ADDED Requirements\n### Requirement: Export\nThe system SHALL export rows.\n\n" +
				"````markdown\n````not-close\n" + scenarioBlock + "````\n",
			wantValid: false,
		},
		{
			name:  "unclosed four tilde fence rejected",
			delta: false,
			body: "# Capability: units\n\n## Requirements\n\n### Requirement: Export\nThe system SHALL export rows.\n\n" +
				scenarioBlock + "\n~~~~markdown\n~~~\nexample\n~~~\n",
			wantValid: false,
		},
		{
			name:  "real scenario outside four backtick block with nested three backticks passes",
			delta: false,
			body: "# Capability: units\n\n## Requirements\n\n### Requirement: Export\nThe system SHALL export rows.\n\n" +
				"````markdown\n```\n" + scenarioBlock + "```\n````\n\n" + scenarioBlock,
			wantValid: true,
		},
		{
			name:  "real scenario outside four tilde block with nested three tildes passes",
			delta: true,
			body: "## ADDED Requirements\n### Requirement: Export\nThe system SHALL export rows.\n\n" +
				"~~~~markdown\n~~~\n" + scenarioBlock + "~~~\n~~~~\n\n" + scenarioBlock,
			wantValid: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := basePath
			if tc.delta {
				p = deltaPath
			}
			issues := ValidateSpecMarkdown(p, tc.body, tc.delta)
			if (len(issues) == 0) != tc.wantValid {
				t.Fatalf("ValidateSpecMarkdown valid=%v (issues=%v), want %v", len(issues) == 0, issues, tc.wantValid)
			}
		})
	}
}

func TestChallengeR1BundleValidateRejectsNestedFenceOnlyScenario(t *testing.T) {
	before, body, ok := strings.Cut(deltaBody, "#### Scenario:")
	if !ok {
		t.Fatal("deltaBody missing scenario marker")
	}
	const prefix = "openspec/changes/add-export/"
	cases := []struct {
		name      string
		specText  string
		wantValid bool
	}{
		{
			name:      "ordinary scenario outside fence",
			specText:  deltaBody,
			wantValid: true,
		},
		{
			name:      "scenario only inside four tildes",
			specText:  before + "~~~~markdown\n#### Scenario:" + body + "~~~~\n",
			wantValid: false,
		},
		{
			name:      "scenario only inside four tildes with nested three tildes",
			specText:  before + "~~~~markdown\n~~~\n#### Scenario:" + body + "~~~\n~~~~\n",
			wantValid: false,
		},
		{
			name:      "scenario only inside four backticks with nested three backticks",
			specText:  before + "````markdown\n```\n#### Scenario:" + body + "```\n````\n",
			wantValid: false,
		},
		{
			name:      "real scenario after nested fence example passes",
			specText:  before + "~~~~markdown\n~~~\n#### Scenario:" + body + "~~~\n~~~~\n\n#### Scenario:" + body,
			wantValid: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			b := Bundle{
				Change: "add-export",
				Files: []File{
					{Path: manifest, Body: "components:\n  - {id: desk, capabilities: [mail]}\n"},
					{Path: "docs/adr/ADR-0001-export.md", Body: "---\nstatus: proposed\naffects_c4: [desk]\ncapabilities: [mail]\n---\n# ADR-0001: Export\n"},
					{Path: prefix + "proposal.md", Body: proposalBody},
					{Path: prefix + "specs/mail/spec.md", Body: tc.specText},
				},
			}
			sort.Slice(b.Files, func(i, j int) bool { return b.Files[i].Path < b.Files[j].Path })
			err := b.Validate("VRN-101")
			if (err == nil) != tc.wantValid {
				t.Fatalf("Bundle.Validate err=%v, wantValid=%v", err, tc.wantValid)
			}
		})
	}
}

func TestChallengeR1MergePreservesCaseAndSpaceDistinctRequirements(t *testing.T) {
	reqMB := makeReq("MB", "The converter SHALL print megabytes.", "Bytes", "the user requests megabytes", "the result uses bytes", "units_test.go#TestBytes")
	reqLower := makeReq("mb", "The converter SHALL print millibits.", "Millibits", "the user requests millibits", "the result uses millibits", "units_test.go#TestMillibits")
	reqMiB := makeReq("MiB", "The converter SHALL print mebibytes.", "Mebibytes", "the user requests mebibytes", "the result uses mebibytes", "units_test.go#TestMebibytes")
	reqSingleSpace := makeReq("Paint panel", "The panel SHALL display red.", "Red", "the user clicks red", "the panel turns red", "paint_test.go#TestRed")
	reqDoubleSpace := makeReq("Paint  panel", "The panel SHALL display blue.", "Blue", "the user clicks blue", "the panel turns blue", "paint_test.go#TestBlue")

	cases := []struct {
		name     string
		capName  string
		first    string
		second   string
		wantRefs []string
	}{
		{
			name:     "control distinct names",
			capName:  "units",
			first:    reqMB,
			second:   reqMiB,
			wantRefs: []string{"units_test.go#TestBytes", "units_test.go#TestMebibytes"},
		},
		{
			name:     "case distinct MB then mb",
			capName:  "units",
			first:    reqMB,
			second:   reqLower,
			wantRefs: []string{"units_test.go#TestBytes", "units_test.go#TestMillibits"},
		},
		{
			name:     "case distinct mb then MB",
			capName:  "units",
			first:    reqLower,
			second:   reqMB,
			wantRefs: []string{"units_test.go#TestMillibits", "units_test.go#TestBytes"},
		},
		{
			name:     "internal spaces distinct",
			capName:  "paint",
			first:    reqSingleSpace,
			second:   reqDoubleSpace,
			wantRefs: []string{"paint_test.go#TestRed", "paint_test.go#TestBlue"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc := makeBaselineSpec("# Capability: "+tc.capName, "", tc.first, tc.second)
			specPath := "openspec/specs/" + tc.capName + "/spec.md"
			if issues := ValidateSpecMarkdown(specPath, doc, false); len(issues) != 0 {
				t.Fatalf("expected valid baseline spec, got %v", issues)
			}
			res, err := MergeBaselineSpec3Way(doc, doc, doc, tc.capName)
			if err != nil {
				t.Fatalf("MergeBaselineSpec3Way: %v", err)
			}
			if !res.Clean || len(res.Conflicts) != 0 {
				t.Fatalf("expected clean self-merge, got Clean=%v Conflicts=%v", res.Clean, res.Conflicts)
			}
			if got := strings.Count(res.Merged, "### Requirement:"); got != 2 {
				t.Fatalf("expected 2 requirement blocks in merged spec, got %d:\n%s", got, res.Merged)
			}
			for _, ref := range tc.wantRefs {
				if !strings.Contains(res.Merged, ref) {
					t.Fatalf("merged spec lost requirement ref %q:\n%s", ref, res.Merged)
				}
			}
			if issues := ValidateSpecMarkdown(specPath, res.Merged, false); len(issues) != 0 {
				t.Fatalf("merged spec failed validation: %v", issues)
			}
		})
	}
}

func TestChallengeR1MergeRejectsExactDuplicateRequirements(t *testing.T) {
	reqFirst := makeReq("Paint panel", "The panel SHALL display red.", "Red", "the user clicks red", "the panel turns red", "paint_test.go#TestRed")
	reqSecond := makeReq("Paint panel", "The panel SHALL display blue.", "Blue", "the user clicks blue", "the panel turns blue", "paint_test.go#TestBlue")
	dupDoc := makeBaselineSpec("# Capability: paint", "", reqFirst, reqSecond)
	cleanDoc := makeBaselineSpec("# Capability: paint", "", reqFirst)

	if issues := ValidateSpecMarkdown("openspec/specs/paint/spec.md", dupDoc, false); len(issues) == 0 {
		t.Fatal("expected ValidateSpecMarkdown to reject exact duplicate requirement names")
	}

	for _, tc := range []struct {
		name               string
		base, ours, theirs string
	}{
		{"all inputs duplicate", dupDoc, dupDoc, dupDoc},
		{"ours duplicate", cleanDoc, dupDoc, cleanDoc},
		{"theirs duplicate", cleanDoc, cleanDoc, dupDoc},
		{"base duplicate", dupDoc, cleanDoc, cleanDoc},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res, err := MergeBaselineSpec3Way(tc.base, tc.ours, tc.theirs, "paint")
			if err != nil {
				t.Fatalf("MergeBaselineSpec3Way: %v", err)
			}
			if res.Clean || len(res.Conflicts) == 0 {
				t.Fatalf("expected duplicate requirement conflict (Clean=false), got Clean=%v Conflicts=%v Merged=\n%s", res.Clean, res.Conflicts, res.Merged)
			}
		})
	}
}
