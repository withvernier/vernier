package openspec

import (
	"slices"
	"strings"
	"testing"
)

func sampleEvidenceBundle() *Bundle {
	return &Bundle{
		Change: "export-reports",
		Files: []File{
			{
				Path: "docs/adr/ADR-0001-export.md",
				Body: "---\nstatus: accepted\naffects_c4: [desk]\ncapabilities: [mail]\n---\n# ADR-0001: Export\n",
			},
			{
				Path: manifest,
				Body: `components:
  - id: desk
    name: Desk
    container: app
    code: [internal/desk]
    capabilities: [mail]
traces:
  - component: desk
    file: internal/desk/work.go
    symbol: presentResult
    test: internal/desk/evidence_test.go#TestCSVExport
  - component: desk
    file: internal/desk/evidence.go
    symbol: saveScenarioEvidence
    test: internal/desk/evidence_test.go#TestExcelExport
`,
			},
			{
				Path: "openspec/changes/export-reports/proposal.md",
				Body: "---\ntask: VRN-130\nadrs: [ADR-0001]\n---\n# Export\n",
			},
			{
				Path: "openspec/changes/export-reports/specs/mail/spec.md",
				Body: `## ADDED Requirements

### Requirement: Экспорт CSV

Система SHALL выгружать таблицу в CSV.

#### Scenario: Экспорт CSV

- **WHEN** пользователь запускает экспорт CSV
- **THEN** формируется файл CSV
- Test: ` + "`internal/desk/evidence_test.go#TestCSVExport`" + `

### Requirement: Экспорт Excel

Система SHALL выгружать таблицу в Excel.

#### Scenario: Экспорт Excel

- **WHEN** пользователь запускает экспорт Excel
- **THEN** формируется файл XLSX
`,
			},
		},
	}
}

func TestBundleScenariosAndRequirementVersions(t *testing.T) {
	b := sampleEvidenceBundle()
	specs, err := b.Scenarios()
	if err != nil {
		t.Fatalf("Scenarios() error: %v", err)
	}
	if len(specs) != 2 {
		t.Fatalf("got %d scenarios, want 2: %+v", len(specs), specs)
	}
	csv, excel := specs[0], specs[1]
	if csv.Capability != "mail" || csv.Requirement != "Экспорт CSV" || csv.Scenario != "Экспорт CSV" {
		t.Fatalf("unexpected CSV spec: %+v", csv)
	}
	if !strings.HasPrefix(csv.RequirementVersion, "sha256:") || len(csv.RequirementVersion) != 7+64 {
		t.Fatalf("invalid requirement version: %q", csv.RequirementVersion)
	}
	if csv.RequirementVersion == excel.RequirementVersion {
		t.Fatal("distinct requirements produced identical versions")
	}
	if !slices.Equal(csv.SpecTests, []string{"internal/desk/evidence_test.go#TestCSVExport"}) {
		t.Fatalf("unexpected spec tests: %+v", csv.SpecTests)
	}
	wantC4 := []string{
		"internal/desk/evidence_test.go#TestCSVExport",
		"internal/desk/evidence_test.go#TestExcelExport",
	}
	if !slices.Equal(csv.C4Tests, wantC4) || !slices.Equal(excel.C4Tests, wantC4) {
		t.Fatalf("expected C4 tests separated on capability: csv=%+v excel=%+v", csv.C4Tests, excel.C4Tests)
	}

	// Mutating only the Excel requirement changes Excel's version while leaving CSV's version stable.
	b2 := sampleEvidenceBundle()
	b2.Files[3].Body = strings.Replace(b2.Files[3].Body, "файл XLSX", "файл XLSX с округлением", 1)
	specs2, err := b2.Scenarios()
	if err != nil {
		t.Fatalf("Scenarios() after edit: %v", err)
	}
	if specs2[0].RequirementVersion != csv.RequirementVersion {
		t.Fatal("unrelated CSV requirement version changed")
	}
	if specs2[1].RequirementVersion == excel.RequirementVersion {
		t.Fatal("edited Excel requirement version did not change")
	}
}

func TestNormalizeEvidenceAndSummary(t *testing.T) {
	specs, err := sampleEvidenceBundle().Scenarios()
	if err != nil {
		t.Fatal(err)
	}
	sha := strings.Repeat("a", 40)
	treeSHA := strings.Repeat("e", 40)

	// Green build: CSV passed, Excel skipped, optional PDF missing.
	items, err := NormalizeEvidence([]ScenarioEvidence{
		{
			Scenario: "Экспорт CSV",
			C4Test:   "internal/desk/evidence_test.go#TestCSVExport",
			Test:     "internal/desk/evidence_test.go#TestCSVExport",
			Status:   EvidencePassed,
			SHA:      sha,
			TreeSHA:  treeSHA,
			Report:   "go test: PASS TestCSVExport (0.04s)",
		},
		{
			Scenario: "Экспорт Excel",
			C4Test:   "internal/desk/evidence_test.go#TestExcelExport",
			Test:     "internal/desk/evidence_test.go#TestExcelExport",
			Status:   EvidenceSkipped,
			Report:   "go test: SKIP TestExcelExport (excel fixture disabled)",
		},
		{
			Scenario: "Необязательный PDF",
			Required: true, // must be overridden to false because not in plan's requiredChecks
			Status:   EvidenceFailed,
			Test:     "internal/desk/evidence_test.go#TestPDF",
			Report:   "optional failure",
		},
	}, []string{"Экспорт CSV", "Экспорт Excel"}, specs, sha)
	if err != nil {
		t.Fatalf("NormalizeEvidence() error: %v", err)
	}
	if len(items) != 3 {
		t.Fatalf("got %d items, want 3", len(items))
	}
	if !items[0].Required || items[0].Status != EvidencePassed || items[0].SHA != sha || items[0].TreeSHA != treeSHA || items[0].RequirementVersion != specs[0].RequirementVersion {
		t.Fatalf("unexpected CSV item: %+v", items[0])
	}
	if !items[1].Required || items[1].Status != EvidenceSkipped || items[1].SHA != "" || items[1].TreeSHA != "" || items[1].C4Test != "internal/desk/evidence_test.go#TestExcelExport" {
		t.Fatalf("unexpected Excel item: %+v", items[1])
	}
	if items[2].Required || items[2].SHA != "" || items[2].TreeSHA != "" {
		t.Fatalf("optional item must not be forced required or given fabricated SHA: %+v", items[2])
	}

	summary := SummarizeEvidence(items)
	if summary.Label() != "Проверен 1 из 2" {
		t.Fatalf("got label %q, want %q", summary.Label(), "Проверен 1 из 2")
	}
	if summary.Ready || summary.RequiredPassed != 1 || summary.RequiredSkipped != 1 || summary.RequiredTotal != 2 {
		t.Fatalf("unexpected required summary: %+v", summary)
	}
	if summary.OptionalTotal != 1 || summary.OptionalFailed != 1 {
		t.Fatalf("unexpected optional summary: %+v", summary)
	}
}

func TestNormalizeEvidenceSynthesizesMissingAndRejectsInvalid(t *testing.T) {
	specs, err := sampleEvidenceBundle().Scenarios()
	if err != nil {
		t.Fatal(err)
	}
	sha := strings.Repeat("b", 40)
	treeSHA := strings.Repeat("d", 40)

	// Omitted required check becomes missing even when C4 declares a test link.
	items, err := NormalizeEvidence([]ScenarioEvidence{
		{
			Scenario: "Экспорт CSV",
			Test:     "internal/desk/evidence_test.go#TestCSVExport",
			Status:   EvidencePassed,
			SHA:      sha,
			TreeSHA:  treeSHA,
			Report:   "PASS",
		},
		{
			Scenario: "Дополнительный сценарий",
			Status:   EvidenceMissing,
		},
	}, []string{"Экспорт CSV", "Экспорт Excel"}, specs, sha)
	if err != nil {
		t.Fatalf("NormalizeEvidence() error: %v", err)
	}
	if items[1].Scenario != "Экспорт Excel" || !items[1].Required || items[1].Status != EvidenceMissing {
		t.Fatalf("expected synthesized missing required scenario, got: %+v", items[1])
	}
	if items[1].Test != "" || items[1].C4Test == "" {
		t.Fatalf("C4 trace must stay separate from executed test: %+v", items[1])
	}
	if got := SummarizeEvidence(items); got.Label() != "Проверен 1 из 2" || got.Ready || got.RequiredMissing != 1 {
		t.Fatalf("unexpected summary: %+v", got)
	}

	// All required checks passed -> Ready=true even if optional check is skipped/failed/missing.
	allReqPassed, err := NormalizeEvidence([]ScenarioEvidence{
		{Scenario: "Экспорт CSV", Test: "t#CSV", Status: EvidencePassed, SHA: sha, TreeSHA: treeSHA, Report: "PASS"},
		{Scenario: "Экспорт Excel", Test: "t#Excel", Status: EvidencePassed, SHA: sha, TreeSHA: treeSHA, Report: "PASS"},
		{Scenario: "Необязательный", Test: "t#Opt", Status: EvidenceSkipped, Report: "SKIP"},
	}, []string{"Экспорт CSV", "Экспорт Excel"}, specs, sha)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := SummarizeEvidence(allReqPassed); !got.Ready || got.Label() != "Проверен 2 из 2" || got.OptionalSkipped != 1 {
		t.Fatalf("optional check must not block readiness: %+v", got)
	}

	// Rejections:
	// 1. passed without executed test (even with C4Test set)
	if _, err := NormalizeEvidence([]ScenarioEvidence{
		{Scenario: "Экспорт CSV", C4Test: "internal/desk/evidence_test.go#TestCSVExport", Status: EvidencePassed, SHA: sha, TreeSHA: treeSHA},
	}, nil, specs, sha); err == nil {
		t.Fatal("expected rejection for passed without executed test")
	}
	// 2. invalid status
	if _, err := NormalizeEvidence([]ScenarioEvidence{
		{Scenario: "Экспорт CSV", Test: "t#CSV", Status: "green"},
	}, nil, specs, sha); err == nil {
		t.Fatal("expected rejection for invalid status")
	}
	// 3. mismatched SHA
	if _, err := NormalizeEvidence([]ScenarioEvidence{
		{Scenario: "Экспорт CSV", Test: "t#CSV", Status: EvidencePassed, SHA: strings.Repeat("c", 40), TreeSHA: treeSHA},
	}, nil, specs, sha); err == nil {
		t.Fatal("expected rejection for mismatched code SHA")
	}
	// 4. mismatched requirement version
	if _, err := NormalizeEvidence([]ScenarioEvidence{
		{Scenario: "Экспорт CSV", Test: "t#CSV", Status: EvidencePassed, SHA: sha, TreeSHA: treeSHA, RequirementVersion: "sha256:0000"},
	}, nil, specs, sha); err == nil {
		t.Fatal("expected rejection for mismatched requirement version")
	}
	// 5. SHA supplied for report-only task (expectedSHA == "")
	if _, err := NormalizeEvidence([]ScenarioEvidence{
		{Scenario: "Экспорт CSV", Test: "t#CSV", Status: EvidencePassed, SHA: sha},
	}, nil, specs, ""); err == nil {
		t.Fatal("expected rejection for SHA on non-code submission")
	}
	// 6. TreeSHA preserved when valid, rejected when malformed or supplied on non-code submission.
	withTree, err := NormalizeEvidence([]ScenarioEvidence{
		{Scenario: "Экспорт CSV", Test: "t#CSV", Status: EvidencePassed, SHA: " " + sha + " ", TreeSHA: " " + treeSHA + " "},
	}, nil, specs, sha)
	if err != nil || len(withTree) != 1 || withTree[0].SHA != sha || withTree[0].TreeSHA != treeSHA {
		t.Fatalf("expected trimmed SHA and TreeSHA preserved, got items=%+v err=%v", withTree, err)
	}
	if _, err := NormalizeEvidence([]ScenarioEvidence{
		{Scenario: "Экспорт CSV", Test: "t#CSV", Status: EvidencePassed, SHA: sha, TreeSHA: "not-hex"},
	}, nil, specs, sha); err == nil {
		t.Fatal("expected rejection for invalid tree_sha")
	}
	if _, err := NormalizeEvidence([]ScenarioEvidence{
		{Scenario: "Экспорт CSV", Test: "t#CSV", Status: EvidencePassed, TreeSHA: treeSHA},
	}, nil, specs, ""); err == nil {
		t.Fatal("expected rejection for tree_sha on non-code submission")
	}
}

func TestNormalizeEvidenceRejectsEmptySHAAndTreeSHAOnPassed(t *testing.T) {
	specs, err := sampleEvidenceBundle().Scenarios()
	if err != nil {
		t.Fatal(err)
	}
	sha := strings.Repeat("b", 40)
	treeSHA := strings.Repeat("d", 40)

	cases := []struct {
		name string
		ev   ScenarioEvidence
	}{
		{
			name: "empty SHA with valid tree_sha",
			ev:   ScenarioEvidence{Scenario: "Экспорт CSV", Test: "t#CSV", Status: EvidencePassed, TreeSHA: treeSHA},
		},
		{
			name: "whitespace SHA with valid tree_sha",
			ev:   ScenarioEvidence{Scenario: "Экспорт CSV", Test: "t#CSV", Status: EvidencePassed, SHA: "   ", TreeSHA: treeSHA},
		},
		{
			name: "empty tree_sha with valid SHA",
			ev:   ScenarioEvidence{Scenario: "Экспорт CSV", Test: "t#CSV", Status: EvidencePassed, SHA: sha},
		},
		{
			name: "whitespace tree_sha with valid SHA",
			ev:   ScenarioEvidence{Scenario: "Экспорт CSV", Test: "t#CSV", Status: EvidencePassed, SHA: sha, TreeSHA: " \t "},
		},
		{
			name: "both SHA and tree_sha empty",
			ev:   ScenarioEvidence{Scenario: "Экспорт CSV", Test: "t#CSV", Status: EvidencePassed},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := NormalizeEvidence([]ScenarioEvidence{tc.ev}, []string{"Экспорт CSV"}, specs, sha); err == nil {
				t.Fatalf("expected rejection for %s", tc.name)
			}
		})
	}

	// Non-passed statuses allow empty SHA/tree_sha without fabricating them, while still rejecting mismatches.
	nonPassed, err := NormalizeEvidence([]ScenarioEvidence{
		{Scenario: "Экспорт CSV", Test: "t#CSV", Status: EvidenceSkipped},
		{Scenario: "Экспорт Excel", Test: "t#Excel", Status: EvidenceFailed},
	}, []string{"Экспорт CSV", "Экспорт Excel"}, specs, sha)
	if err != nil {
		t.Fatalf("skipped/failed without SHA/tree_sha must be accepted: %v", err)
	}
	for _, item := range nonPassed {
		if item.SHA != "" || item.TreeSHA != "" {
			t.Fatalf("non-passed item must not receive fabricated SHA/tree_sha: %+v", item)
		}
	}
	if _, err := NormalizeEvidence([]ScenarioEvidence{
		{Scenario: "Экспорт CSV", Test: "t#CSV", Status: EvidenceFailed, SHA: strings.Repeat("c", 40)},
	}, nil, specs, sha); err == nil {
		t.Fatal("expected rejection for mismatched SHA on failed evidence")
	}

	// Non-code submission (expectedSHA == "") accepts passed without SHA/tree_sha.
	reportOnly, err := NormalizeEvidence([]ScenarioEvidence{
		{Scenario: "Экспорт CSV", Test: "t#CSV", Status: EvidencePassed, Report: "PASS"},
	}, []string{"Экспорт CSV"}, specs, "")
	if err != nil || len(reportOnly) != 1 || reportOnly[0].SHA != "" || reportOnly[0].TreeSHA != "" {
		t.Fatalf("report-only passed evidence must succeed without SHA/tree_sha: items=%+v err=%v", reportOnly, err)
	}

	// Claimed requirement_version without a pinned spec cannot be verified and must be rejected.
	if _, err := NormalizeEvidence([]ScenarioEvidence{
		{Scenario: "Экспорт CSV", Test: "t#CSV", Status: EvidencePassed, SHA: sha, TreeSHA: treeSHA, RequirementVersion: "sha256:0000"},
	}, nil, nil, sha); err == nil {
		t.Fatal("expected rejection for requirement_version without pinned OpenSpec")
	}
}
