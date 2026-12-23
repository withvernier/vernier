package openspec

import (
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestGoldmarkTiersFrontmatterAndTopLevelSections(t *testing.T) {
	const raw = "\uFEFF---\n" +
		"# Metadata comment\n" +
		"status: accepted\n" +
		"affects_c4: [spec-catalog]\n" +
		"---\n" +
		"ADR-0010: Context Tiers\n" +
		"=======================\n\n" +
		"<!--\n" +
		"## Commented Section\n" +
		"Commented prose that must not appear.\n" +
		"-->\n\n" +
		"> ## Quoted Section\n" +
		"> Quoted prose that must not appear.\n\n" +
		"````markdown\n" +
		"```\n" +
		"## Fenced Section\n" +
		"```\n" +
		"````\n\n" +
		"    ## Indented Section\n" +
		"    Indented code line\n\n" +
		"| Key | Value |\n" +
		"| --- | --- |\n" +
		"| col1 | col2 |\n\n" +
		"***\n\n" +
		"Visible <!-- inline hidden --> summary\n" +
		"with `AST` parsing.\n\n" +
		"Motivation\n" +
		"----------\n" +
		"Secondary details.\n\n" +
		"###\tLimits ###\n" +
		"- Item\n" +
		"  ### Nested List Heading\n"

	body := strings.ReplaceAll(raw, "\n", "\r\n")
	l0, l1 := ExtractDeterministicTiers("ADR-0010: Context Tiers", body)

	wantL0 := "ADR-0010: Context Tiers: Visible summary with AST parsing."
	if l0 != wantL0 {
		t.Fatalf("L0 = %q, want %q", l0, wantL0)
	}
	for _, forbidden := range []string{
		"Metadata comment", "status: accepted", "Commented", "Quoted",
		"Fenced Section", "Indented", "col1", "inline hidden", "Nested List Heading", "===", "---",
	} {
		if strings.Contains(l0, forbidden) || strings.Contains(l1, forbidden) {
			t.Fatalf("tiers leaked %q: l0=%q l1=%q", forbidden, l0, l1)
		}
	}
	wantL1 := "# ADR-0010: Context Tiers\n\n" + wantL0 + "\n\n## Разделы\n- Motivation\n- Limits"
	if l1 != wantL1 {
		t.Fatalf("L1 = %q, want %q", l1, wantL1)
	}
}

func TestGoldmarkTiersFrontmatterEdgeCasesListsAndLargeUTF8(t *testing.T) {
	t.Run("YAML document end marker and leading blank lines", func(t *testing.T) {
		doc := "\n  \n---\nstatus: accepted\n...\n# Title\n\nActual abstract.\n\n## Details\n"
		l0, l1 := ExtractDeterministicTiers("Title", doc)
		if l0 != "Title: Actual abstract." {
			t.Fatalf("L0 = %q, want %q", l0, "Title: Actual abstract.")
		}
		if !strings.Contains(l1, "- Details") || strings.Contains(l1, "status: accepted") {
			t.Fatalf("unexpected L1: %q", l1)
		}
	})

	t.Run("unclosed frontmatter does not swallow markdown body", func(t *testing.T) {
		doc := "---\n# Unclosed Title\n\nBody paragraph.\n\n## Section\n"
		l0, l1 := ExtractDeterministicTiers("Unclosed Title", doc)
		if l0 != "Unclosed Title: Body paragraph." {
			t.Fatalf("L0 = %q, want %q", l0, "Unclosed Title: Body paragraph.")
		}
		if !strings.Contains(l1, "- Section") {
			t.Fatalf("expected Section in L1, got %q", l1)
		}
	})

	t.Run("opening list extracts bullet prose and skips nested code block", func(t *testing.T) {
		doc := "- First item\n  - Nested item\n\n        indented_code_line()\n\n    ```go\n    fenced_code_line()\n    ```\n\n## After\n"
		l0, l1 := ExtractDeterministicTiers("", doc)
		if l0 != "First item Nested item" {
			t.Fatalf("L0 = %q, want %q", l0, "First item Nested item")
		}
		if strings.Contains(l0, "indented_code_line") || strings.Contains(l0, "fenced_code_line") || !strings.Contains(l1, "- After") {
			t.Fatalf("unexpected tiers for opening list: l0=%q l1=%q", l0, l1)
		}
	})

	t.Run("large multibyte document stays bounded and deterministic", func(t *testing.T) {
		var b strings.Builder
		b.WriteString("\uFEFF---\nowner: team\n---\n# Обзор\n\n")
		b.WriteString(strings.Repeat("Проверка многобайтовых границ текста и сущностей &amp; ", 1400))
		b.WriteString("\n\n")
		for i := 0; i < 16; i++ {
			b.WriteString("## Раздел ")
			b.WriteString(strings.Repeat("пример ", 10))
			b.WriteByte('\n')
		}
		if b.Len() <= 64<<10 {
			t.Fatalf("expected >64 KiB test document, got %d bytes", b.Len())
		}
		l0a, l1a := ExtractDeterministicTiers("Обзор", b.String())
		l0b, l1b := ExtractDeterministicTiers("Обзор", b.String())
		if l0a != l0b || l1a != l1b {
			t.Fatal("ExtractDeterministicTiers is not deterministic")
		}
		if !utf8.ValidString(l0a) || !utf8.ValidString(l1a) {
			t.Fatal("invalid UTF-8 after truncation")
		}
		if utf8.RuneCountInString(l0a) > maxAbstractL0Runes || utf8.RuneCountInString(l1a) > maxOverviewL1Runes {
			t.Fatalf("tier limits exceeded: l0=%d l1=%d", utf8.RuneCountInString(l0a), utf8.RuneCountInString(l1a))
		}
		if !strings.Contains(l0a, "&amp;") {
			t.Fatalf("expected single-pass text without entity double-decoding, got %q", l0a)
		}
	})
}

func TestGoldmarkBundleScopeAndLibraryFrontmatterAST(t *testing.T) {
	const validManifest = `system: {id: demo, name: Demo}
people: [{id: dev, name: Dev}]
external: [{id: fs, name: FS}]
containers: [{id: app, name: App}]
components:
  - id: export
    name: Export
    container: app
    code: [internal/export]
    capabilities: [csv-export]
relations:
  - {from: dev, to: app, label: Uses}
  - {from: export, to: fs, label: Writes}
`
	const validProposal = "\uFEFF---\r\n" +
		"# Proposal metadata\r\n" +
		"\"task\": VRN-1040\r\n" +
		"adrs:\r\n" +
		"  - ADR-0001\r\n" +
		"  - ADR-0002\r\n" +
		"---\r\n" +
		"Goldmark Migration\r\n" +
		"==================\r\n"

	const setextADR = "\uFEFF---\r\n" +
		"\"status\": accepted\r\n" +
		"affects_c4: [export]\r\n" +
		"capabilities: [csv-export]\r\n" +
		"---\r\n" +
		"ADR-0001: Export Engine\r\n" +
		"=======================\r\n"

	const atxADR = "---\n" +
		"status: proposed\n" +
		"affects_c4: [export]\n" +
		"capabilities: [csv-export]\n" +
		"---\n" +
		"#\tADR-0002: Cache Policy ###\n"

	const invalidADRWrongID = "---\nstatus: accepted\naffects_c4: [export]\ncapabilities: [csv-export]\n---\n# ADR-0009: Mismatch\n"
	const invalidADRUnknownField = "---\nstatus: accepted\nextra: true\naffects_c4: [export]\ncapabilities: [csv-export]\n---\n# ADR-0003: Unknown\n"
	const invalidADRUnclosed = "---\nstatus: accepted\naffects_c4: [export]\ncapabilities: [csv-export]\n# ADR-0004: Unclosed\n"
	const invalidADRFenced = "~~~markdown\n---\nstatus: accepted\naffects_c4: [export]\ncapabilities: [csv-export]\n---\n# ADR-0005: Fenced\n~~~\n"

	bundle := Bundle{
		Change: "goldmark-materials",
		Files: []File{
			{Path: manifest, Body: validManifest},
			{Path: "openspec/changes/goldmark-materials/proposal.md", Body: validProposal},
			{Path: "docs/adr/ADR-0001-export-engine.md", Body: setextADR},
			{Path: "docs/adr/ADR-0002-cache-policy.md", Body: atxADR},
			{Path: "docs/adr/ADR-0003-unknown.md", Body: invalidADRUnknownField},
			{Path: "docs/adr/ADR-0004-unclosed.md", Body: invalidADRUnclosed},
			{Path: "docs/adr/ADR-0005-fenced.md", Body: invalidADRFenced},
			{Path: "docs/adr/ADR-0006-wrong-id.md", Body: invalidADRWrongID},
		},
	}

	scope := bundle.Scope()
	wantScopeADRs := []string{"ADR-0001", "ADR-0002", "ADR-0003", "ADR-0004", "ADR-0005", "ADR-0006"}
	if !slices.Equal(scope.ADRs, wantScopeADRs) {
		t.Fatalf("scope.ADRs = %v, want %v", scope.ADRs, wantScopeADRs)
	}

	lib, err := bundle.Library()
	if err != nil {
		t.Fatalf("bundle.Library: %v", err)
	}
	if len(lib.ADRs) != 2 {
		t.Fatalf("expected 2 valid ADRs in bundle library, got %+v", lib.ADRs)
	}
	if lib.ADRs[0].ID != "ADR-0001" || lib.ADRs[0].Title != "Export Engine" {
		t.Fatalf("unexpected Setext ADR: %+v", lib.ADRs[0])
	}
	if lib.ADRs[1].ID != "ADR-0002" || lib.ADRs[1].Title != "Cache Policy" {
		t.Fatalf("unexpected ATX ADR: %+v", lib.ADRs[1])
	}

	for name, badProposal := range map[string]string{
		"unknown yaml field": "---\ntask: VRN-1\nunknown: 1\nadrs: [ADR-0001]\n---\n# Title\n",
		"unclosed yaml":      "---\ntask: VRN-1\nadrs: [ADR-0001]\n# Title\n",
		"yaml inside fence":  "```yaml\n---\ntask: VRN-1\nadrs: [ADR-0001]\n---\n# Title\n```\n",
		"h2 instead of h1":   "---\ntask: VRN-1\nadrs: [ADR-0001]\n---\n## Not H1\n",
		"h1 in html comment": "---\ntask: VRN-1\nadrs: [ADR-0001]\n---\n<!-- # Commented -->\n",
	} {
		t.Run("rejects invalid proposal "+name, func(t *testing.T) {
			b := Bundle{
				Change: "demo",
				Files:  []File{{Path: "openspec/changes/demo/proposal.md", Body: badProposal}},
			}
			if got := b.Scope(); len(got.ADRs) != 0 {
				t.Fatalf("expected no ADRs from invalid proposal (%s), got %v", name, got.ADRs)
			}
		})
	}
}

func TestGoldmarkMaterialItemsSelectSpecsAndADRsFromAST(t *testing.T) {
	const specBody = "---\n" +
		"# frontmatter comment\n" +
		"owner: team\n" +
		"---\n" +
		"Export\n" +
		"======\n\n" +
		"Requirements\n" +
		"------------\n\n" +
		"###\tRequirement: Export CSV ###\n" +
		"The system SHALL export CSV.\n\n" +
		"<!--\n### Requirement: Commented\n-->\n\n" +
		"> ### Requirement: Quoted\n\n" +
		"    ### Requirement: Indented\n\n" +
		"````md\n```\n### Requirement: Fenced\n```\n````\n\n" +
		"- List item\n  ### Requirement: Nested\n\n" +
		"### Requirement: Import CSV\n" +
		"The system SHALL import CSV.\n\n" +
		"## Notes\n" +
		"### Requirement: Outside Requirements Section\n"

	const adrBody = "---\r\n" +
		"status: accepted\r\n" +
		"affects_c4: [export]\r\n" +
		"capabilities: [csv-export]\r\n" +
		"---\r\n" +
		"ADR-0001: Delimiter Contract\r\n" +
		"============================\r\n\r\n" +
		"Use semicolon by default.\r\n"

	lib := Library{
		Architecture: Architecture{
			Components: []Component{{
				ID:           "export",
				Name:         "Export",
				Container:    "app",
				Code:         []string{"internal/export"},
				Capabilities: []string{"csv-export"},
			}},
		},
		Specs: []SpecDocument{{
			Spec: Spec{Name: "csv-export", Path: "openspec/specs/csv-export/spec.md"},
			Body: strings.ReplaceAll(specBody, "\n", "\r\n"),
		}},
		ADRs: []DecisionDocument{{
			ADR:  ADR{ID: "ADR-0001", Path: "docs/adr/ADR-0001-delimiter.md"},
			Body: adrBody,
		}},
	}

	sel := lib.SelectMaterials(MaterialQuery{
		Stage:        StagePlanning,
		Capabilities: []string{"csv-export"},
		ADRs:         []string{"ADR-0001"},
		Version:      "git:test",
	})
	if len(sel.Items) != 2 {
		t.Fatalf("expected 2 planning items, got %+v", sel.Items)
	}
	specItem := sel.Items[0]
	if specItem.Kind != "spec" || !slices.Equal(specItem.Requirements, []string{"Export CSV", "Import CSV"}) {
		t.Fatalf("unexpected spec requirements from AST: %+v", specItem)
	}
	adrItem := sel.Items[1]
	if adrItem.Kind != "adr" || adrItem.Title != "ADR-0001: Delimiter Contract" ||
		adrItem.Status != "accepted" || !slices.Equal(adrItem.Capabilities, []string{"csv-export"}) {
		t.Fatalf("unexpected ADR metadata from goldmark frontmatter/AST: %+v", adrItem)
	}
}
