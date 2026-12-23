package openspec

import (
	"reflect"
	"strings"
	"testing"
)

func TestGoldmarkRequirementsUseDocumentBlocks(t *testing.T) {
	const body = `# Export

Requirements
------------

###	Requirement: Export ###
The service SHALL export records as CSV.

<!--
### Requirement: Commented
TODO
-->

> ### Requirement: Quoted
> #### Scenario: Quoted

    ### Requirement: Indented

####	Scenario: Download ####
- **WHEN**
  the client requests an export
- **THEN** the service returns a CSV file
- Example
  - Test: nested_test.go#TestNested

- Test: export_test.go#TestExport

<!--
- **THEN** TODO
- Test: commented_test.go#TestCommented
-->
`
	file := File{Path: "openspec/specs/export/spec.md", Body: strings.ReplaceAll(body, "\n", "\r\n")}
	got, err := requirements(file, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []Requirement{{
		Name: "Export",
		Scenarios: []Scenario{{
			Name:  "Download",
			Tests: []string{"export_test.go#TestExport"},
		}},
	}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("requirements = %#v, want %#v", got, want)
	}
}

func TestGoldmarkRequirementsRejectExamplesAsDeclarations(t *testing.T) {
	const section = "## Requirements\n\n### Requirement: Export\n"
	const statement = "The service SHALL export CSV files.\n\n"
	const scenario = "#### Scenario: Download\n" +
		"- **WHEN** a client requests an export\n" +
		"- **THEN** the service returns a CSV file\n"
	const binding = "- Test: export_test.go#TestExport\n"

	tests := []struct {
		name string
		body string
	}{
		{"modal in HTML comment", section + "<!-- The service SHALL export CSV files. -->\n\n" + scenario + binding},
		{"scenario in a list", section + statement + "- #### Scenario: Example\n  - **WHEN** an export starts\n  - **THEN** it succeeds\n  " + binding},
		{"clause in a nested list", section + statement + "#### Scenario: Download\n- Example\n  - **WHEN** a client requests an export\n- **THEN** the service returns a CSV file\n" + binding},
		{"test in a nested list", section + statement + scenario + "- Example\n  " + binding},
		{"test in an indented code block", section + statement + scenario + "\nExample:\n\n    " + binding},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got, err := requirements(File{Body: tt.body}, false, nil); err == nil {
				t.Fatalf("accepted non-declarations as %#v", got)
			}
		})
	}
}

func TestGoldmarkRequirementsKeepsEARSLocation(t *testing.T) {
	const body = "## ADDED Requirements ##\r\n" +
		"### Requirement: Export ###\r\n" +
		"The service SHALL export CSV files.\r\n" +
		"#### Scenario: Download ####\r\n" +
		"- **WHEN** a client requests an export\r\n" +
		"- **THEN** the file contains id,\r\n" +
		"  name, etc.\r\n"
	const path = "openspec/changes/export/specs/export/spec.md"
	_, err := requirements(File{Path: path, Body: body}, true, nil)
	if err == nil || !strings.Contains(err.Error(), path+":7:") {
		t.Fatalf("expected EARS error on line 7, got %v", err)
	}
	rem, ok := ExtractRemediation(err)
	if !ok || rem.RuleID != "spec.ears-vague-term" {
		t.Fatalf("expected vague-term remediation, got %+v", rem)
	}
}

func TestGoldmarkInvariantsUseHeadingsAndDirectListItems(t *testing.T) {
	lines := []string{
		"## Invariants",
		"",
		"    ### Invariant: INV-900 Indented example",
		"    - Property: indented example",
		"",
		"<!--",
		"### Invariant: INV-901 Comment example",
		"- Test: commented_test.go#TestCommented",
		"-->",
		"",
		"> ### Invariant: INV-902 Quoted example",
		"> - Test: quoted_test.go#TestQuoted",
		"",
		"###\tInvariant: INV-001 Stable exports ###",
		"- **Property**: identical rows produce identical bytes",
		"",
		"- **Test:** `export_test.go#TestStable`",
		"",
		"- Verification: `go test ./internal/export`",
		"  - Test: nested_test.go#TestNested",
		"",
		"Example:",
		"",
		"    - Test: indented_test.go#TestIndented",
		"",
		"Other section",
		"-------------",
		"- Test: later_test.go#TestLater",
	}
	want := []SpecInvariant{{
		ID:            "INV-001",
		Title:         "Stable exports",
		Spec:          "export",
		Line:          14,
		HasProperty:   true,
		Properties:    []string{"identical rows produce identical bytes"},
		Tests:         []string{"export_test.go#TestStable"},
		Verifications: []string{"`go test ./internal/export`"},
	}}
	if got := ParseSpecInvariants("export", strings.Join(lines, "\r\n")); !reflect.DeepEqual(got, want) {
		t.Fatalf("ParseSpecInvariants = %+v, want %+v", got, want)
	}
}
