package openspec

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"
	"pgregory.net/rapid"
)

func hardeningADRDoc(body string) File {
	return File{
		Path: "docs/adr/ADR-0001-demo.md",
		Body: "---\nstatus: accepted\naffects_c4: [x]\ncapabilities: [alpha]\n---\n# ADR-0001: Demo\n\n" + body,
	}
}

func hardeningMaterialsFixture(t *testing.T) Library {
	t.Helper()
	adrFile := hardeningADRDoc("Accepted decision body.\n")
	a, err := parseADR(adrFile)
	if err != nil {
		t.Fatalf("parseADR: %v", err)
	}
	return Library{
		Architecture: Architecture{
			System:     Entity{ID: "sys", Name: "Sys"},
			People:     []Entity{{ID: "user", Name: "User"}},
			External:   []Entity{{ID: "ext", Name: "Ext"}},
			Containers: []Entity{{ID: "app", Name: "App"}},
			Components: []Component{
				{ID: "x", Name: "X", Container: "app", Code: []string{"src/x"}, Capabilities: []string{"alpha"}},
				{ID: "y", Name: "Y", Container: "app", Code: []string{"src/y"}, Capabilities: []string{"beta"}},
			},
			Relations: []Relation{{From: "x", To: "y", Label: "calls", Via: "import"}},
			Traces:    []Trace{{Component: "x", File: "src/x/f.go", Symbol: "F", Test: "src/x/f_test.go#TestF"}},
		},
		Specs: []SpecDocument{
			{
				Spec: Spec{Name: "alpha", Path: "openspec/specs/alpha/spec.md"},
				Body: "# alpha\n\nAlpha behavior.\n",
			},
		},
		ADRs: []DecisionDocument{{ADR: a, Body: adrFile.Body}},
	}
}

func hardeningWriteFile(t *testing.T, dir, rel, content string) {
	t.Helper()
	full := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func hardeningMaterialIDs(sel MaterialSelection) []string {
	out := make([]string, 0, len(sel.Items))
	for _, it := range sel.Items {
		out = append(out, it.ID)
	}
	return out
}

func TestValidateADRReferencesBrokenLinkSyntaxVariants(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	cases := []struct {
		name string
		body string
	}{
		{name: "inline link with title", body: `[doc](missing.md "title")`},
		{name: "reference link definition", body: "[doc][ref]\n\n[ref]: missing.md\n"},
		{name: "link path with balanced parentheses", body: `[doc](missing(v1).md)`},
		{name: "angle bracket destination", body: `[doc](<missing.md>)`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ValidateADRReferences(root, hardeningADRDoc(tc.body))
			if err == nil || !strings.Contains(err.Error(), "мёртвая ссылка") {
				t.Fatalf("expected broken link error for %s, got %v", tc.name, err)
			}
		})
	}
}

func TestValidateADRReferencesIgnoresCodeBlocksAndHTMLComments(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	cases := []struct {
		name string
		body string
	}{
		{name: "indented code block", body: "Example:\n\n    [doc](missing.md)\n"},
		{name: "four-tilde fence containing three tildes", body: "~~~~\n~~~\n[doc](missing.md)\n~~~~\n"},
		{name: "multiline HTML comment", body: "<!--\n[doc](missing.md)\n-->\n"},
		{name: "inline HTML comment", body: "Note <!-- [doc](missing.md) --> ok.\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			warnings, err := ValidateADRReferences(root, hardeningADRDoc(tc.body))
			if err != nil || len(warnings) != 0 {
				t.Fatalf("expected non-prose %s to be ignored, got warnings=%+v err=%v", tc.name, warnings, err)
			}
		})
	}
}

func TestValidateADRReferencesDecodesPercentEncodedSpaces(t *testing.T) {
	dir := t.TempDir()
	hardeningWriteFile(t, dir, "docs/adr/a b.md", "# Space file\n")
	hardeningWriteFile(t, dir, "docs/adr/ab.md", "# Plain file\n")
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	warnings, err := ValidateADRReferences(root, hardeningADRDoc(`[doc](a%20b.md) and [plain](ab.md)`))
	if err != nil || len(warnings) != 0 {
		t.Fatalf("expected percent-encoded space link to resolve, got warnings=%+v err=%v", warnings, err)
	}
	if _, err := ValidateADRReferences(root, hardeningADRDoc(`[doc](missing%20file.md)`)); err == nil || !strings.Contains(err.Error(), "мёртвая ссылка") {
		t.Fatalf("expected missing percent-encoded file to fail, got %v", err)
	}
}

func TestExtractDeterministicTiersCodeBlocksNegativeNumbersAndHashes(t *testing.T) {
	t.Run("indented code heading is ignored", func(t *testing.T) {
		l0, l1 := ExtractDeterministicTiers("", "    # Example\n\nActual")
		if l0 != "Actual" || l1 != "Actual" {
			t.Fatalf("indented code leaked into tiers: l0=%q l1=%q", l0, l1)
		}
	})

	t.Run("long tilde fence heading is ignored", func(t *testing.T) {
		body := "~~~~\n~~~\n# Example\n~~~~\nActual"
		l0, l1 := ExtractDeterministicTiers("", body)
		if l0 != "Actual" || l1 != "Actual" {
			t.Fatalf("fenced code leaked into tiers: l0=%q l1=%q", l0, l1)
		}
	})

	t.Run("negative number keeps minus sign in L0 and L1", func(t *testing.T) {
		l0, l1 := ExtractDeterministicTiers("", "-10 degrees")
		if l0 != "-10 degrees" || l1 != "-10 degrees" {
			t.Fatalf("minus sign stripped from negative number: l0=%q l1=%q", l0, l1)
		}
		bulletL0, _ := ExtractDeterministicTiers("", "- bullet item")
		if bulletL0 != "bullet item" {
			t.Fatalf("expected list bullet to be stripped, got %q", bulletL0)
		}
	})

	t.Run("hash issue number at paragraph start stays in summary", func(t *testing.T) {
		body := "# Demo\n\n#123 ships"
		l0, l1 := ExtractDeterministicTiers("Demo", body)
		if l0 != "Demo: #123 ships" {
			t.Fatalf("expected #123 paragraph in L0, got %q", l0)
		}
		if strings.Contains(l1, "## Разделы") || l1 != "# Demo\n\nDemo: #123 ships" {
			t.Fatalf("expected #123 not to become a heading in L1, got %q", l1)
		}
	})
}

func TestApplyMaterialTiersAccountingStaleDatesAndIndentedL2(t *testing.T) {
	t.Run("unbounded budget still counts used bytes", func(t *testing.T) {
		items, used := ApplyMaterialTiers([]Material{{Body: "abc"}}, MaterialTierOptions{})
		if len(items) != 1 || len(items[0].Content) != 3 || used != 3 {
			t.Fatalf("expected used=3 len=3 without budget, got used=%d items=%+v", used, items)
		}
	})

	t.Run("missing timestamp in UpdatedAt map yields stale freshness", func(t *testing.T) {
		now := time.Unix(1700000000, 0).UTC()
		dates := map[string]time.Time{"b.md": now}
		items, _ := ApplyMaterialTiers([]Material{{Path: "a.md", Body: "abc"}}, MaterialTierOptions{
			UpdatedAt: dates,
			Now:       now,
		})
		if len(items) != 1 || items[0].Freshness != FreshnessStale {
			t.Fatalf("expected stale freshness for missing date, got %+v", items)
		}
	})

	t.Run("full L2 preserves significant leading code indentation", func(t *testing.T) {
		indented, _ := ApplyMaterialTiers([]Material{{Body: "    example"}}, MaterialTierOptions{Tier: TierL2})
		plain, _ := ApplyMaterialTiers([]Material{{Body: "example"}}, MaterialTierOptions{Tier: TierL2})
		if len(indented) != 1 || indented[0].Content != "    example" || indented[0].Truncated {
			t.Fatalf("expected preserved indentation in L2, got %+v", indented)
		}
		if len(plain) != 1 || plain[0].Content != "example" || plain[0].Truncated {
			t.Fatalf("unexpected plain L2 result: %+v", plain)
		}
	})
}

func TestSelectMaterialsDirectSpecRetainedWithSecondPath(t *testing.T) {
	lib := hardeningMaterialsFixture(t)
	lib.Specs[0].Requirements = []Requirement{{
		Name:      "Save",
		Scenarios: []Scenario{{Name: "Write", Tests: []string{"src/x/f_test.go#TestF"}}},
	}}

	implSel := lib.SelectMaterials(MaterialQuery{
		Stage: StageImplementation,
		Paths: []string{"openspec/specs/alpha/spec.md", "src/y/f.go"},
	})
	if !slices.Equal(implSel.Components, []string{"x", "y"}) {
		t.Fatalf("expected both spec owner x and code owner y, got %v", implSel.Components)
	}

	lib.Architecture.Traces = nil
	revSel := lib.SelectMaterials(MaterialQuery{
		Stage: StageReview,
		Paths: []string{"openspec/specs/alpha/spec.md", "src/y/f.go"},
	})
	if got := hardeningMaterialIDs(revSel); !slices.Equal(got, []string{"src/x/f_test.go#TestF"}) {
		t.Fatalf("expected direct spec test to remain when second code path is added, got %v", got)
	}
}

func TestSelectMaterialsSymbolDedupRelationViaAndTestProvenance(t *testing.T) {
	t.Run("multiple traces for same symbol emit one symbol item", func(t *testing.T) {
		lib := hardeningMaterialsFixture(t)
		lib.Architecture.Traces = append(lib.Architecture.Traces, Trace{
			Component: "x",
			File:      "src/x/f.go",
			Symbol:    "F",
			Test:      "src/x/f_test.go#TestG",
		})
		sel := lib.SelectMaterials(MaterialQuery{Stage: StageImplementation, Paths: []string{"src/x/f.go"}})
		if got := hardeningMaterialIDs(sel); !slices.Equal(got, []string{"x", "src/x/f.go#F"}) {
			t.Fatalf("expected deduplicated symbol material, got %v", got)
		}
	})

	t.Run("component relations keep distinct interaction via types", func(t *testing.T) {
		lib := hardeningMaterialsFixture(t)
		lib.Architecture.Relations = append(lib.Architecture.Relations, Relation{
			From: "x", To: "y", Label: "calls", Via: "runtime",
		})
		sel := lib.SelectMaterials(MaterialQuery{Stage: StageImplementation, Paths: []string{"src/x/f.go"}})
		if len(sel.Items) == 0 || len(sel.Items[0].Relations) != 2 {
			t.Fatalf("expected two relations on component x, got %+v", sel.Items)
		}
		rels := sel.Items[0].Relations
		if rels[0] == rels[1] || !strings.Contains(rels[0], "import") || !strings.Contains(rels[1], "runtime") {
			t.Fatalf("expected distinct via representations, got %q", rels)
		}
	})

	t.Run("review test keeps requirement and scenario metadata when also traced", func(t *testing.T) {
		lib := hardeningMaterialsFixture(t)
		lib.Specs[0].Requirements = []Requirement{{
			Name:      "Save",
			Scenarios: []Scenario{{Name: "Write", Tests: []string{"src/x/f_test.go#TestF"}}},
		}}
		sel := lib.SelectMaterials(MaterialQuery{Stage: StageReview, Paths: []string{"openspec/specs/alpha/spec.md"}})
		if len(sel.Items) != 1 {
			t.Fatalf("expected single deduplicated test, got %+v", sel.Items)
		}
		it := sel.Items[0]
		if it.ID != "src/x/f_test.go#TestF" || it.Requirement != "Save" || it.Scenario != "Write" || it.Component != "x" {
			t.Fatalf("expected merged trace and scenario metadata, got %+v", it)
		}
	})
}

func TestSelectMaterialsUShapedBudgetAndExactTraceMatching(t *testing.T) {
	t.Run("UShaped reports applied default budget when tier is omitted", func(t *testing.T) {
		lib := hardeningMaterialsFixture(t)
		lib.ADRs = nil
		lib.Specs[0].Body = strings.Repeat("a", 18000)

		uOnly := lib.SelectMaterials(MaterialQuery{UShaped: true})
		withAuto := lib.SelectMaterials(MaterialQuery{UShaped: true, Tier: TierAuto})
		if uOnly.BudgetBytes != DefaultMaterialBudgetBytes || uOnly.BudgetBytes != withAuto.BudgetBytes {
			t.Fatalf("expected default budget %d for UShaped, got uOnly=%d withAuto=%d", DefaultMaterialBudgetBytes, uOnly.BudgetBytes, withAuto.BudgetBytes)
		}
		if uOnly.UsedBytes != withAuto.UsedBytes || len(uOnly.Items[0].Content) != uOnly.UsedBytes {
			t.Fatalf("unexpected UShaped usage: uOnly=%+v withAuto=%+v", uOnly, withAuto)
		}
	})

	t.Run("exact trace test file outside component root selects component and test", func(t *testing.T) {
		lib := hardeningMaterialsFixture(t)
		lib.Architecture.Traces[0].Test = "tests/f_test.go#TestF"
		sel := lib.SelectMaterials(MaterialQuery{Stage: StageReview, Paths: []string{"tests/f_test.go"}})
		if !slices.Equal(sel.Components, []string{"x"}) {
			t.Fatalf("expected component x via exact trace test path, got %v", sel.Components)
		}
		if got := hardeningMaterialIDs(sel); !slices.Equal(got, []string{"tests/f_test.go#TestF"}) {
			t.Fatalf("expected requested trace test in review materials, got %v", got)
		}
	})

	t.Run("exact trace source file takes precedence over nested sibling root", func(t *testing.T) {
		lib := hardeningMaterialsFixture(t)
		lib.Architecture.Components[0].Code = []string{"src"}
		lib.Architecture.Components[1].Code = []string{"src/x"}

		traced := lib.SelectMaterials(MaterialQuery{Stage: StageImplementation, Paths: []string{"src/x/f.go"}})
		if !slices.Equal(traced.Components, []string{"x"}) {
			t.Fatalf("expected traced component x to win over nested y, got %v", traced.Components)
		}
		untraced := lib.SelectMaterials(MaterialQuery{Stage: StageImplementation, Paths: []string{"src/x/g.go"}})
		if !slices.Equal(untraced.Components, []string{"y"}) {
			t.Fatalf("expected nested component y for untraced file, got %v", untraced.Components)
		}
	})
}

func TestBundleLibraryPreservesStructuredInvariants(t *testing.T) {
	lib := hardeningMaterialsFixture(t)
	archRaw, err := yaml.Marshal(lib.Architecture)
	if err != nil {
		t.Fatal(err)
	}
	specBody := strings.Join([]string{
		"## ADDED Requirements",
		"### Requirement: Save",
		"The system SHALL save the record.",
		"",
		"#### Scenario: Write",
		"- **WHEN** a record arrives",
		"- **THEN** the system stores it",
		"",
		"### Invariant: INV-001 Demo",
		"System ALWAYS remains stable.",
		"- Property: stable",
		"",
	}, "\n")
	b := Bundle{
		Change: "demo",
		Files: []File{
			{Path: manifest, Body: string(archRaw)},
			{Path: "openspec/changes/demo/proposal.md", Body: "---\ntask: VRN-1\nadrs: []\n---\n# Demo\n"},
			{Path: "openspec/changes/demo/specs/alpha/spec.md", Body: specBody},
		},
	}
	report, err := b.ValidateFS("VRN-1", nil)
	if err != nil {
		t.Fatalf("ValidateFS: %v", err)
	}
	built, err := b.Library()
	if err != nil {
		t.Fatalf("Bundle.Library: %v", err)
	}
	if len(built.Specs) != 1 || len(built.Specs[0].Invariants) != report.Invariants || report.Invariants != 1 {
		t.Fatalf("expected 1 structured invariant in Bundle.Library matching ValidateFS (%d), got %+v", report.Invariants, built.Specs)
	}
	if built.Specs[0].Invariants[0].ID != "INV-001" {
		t.Fatalf("unexpected invariant parsed in Bundle.Library: %+v", built.Specs[0].Invariants[0])
	}
}

func TestHardeningTiersAndADRPropertiesRapid(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		n := rapid.IntRange(1, 9999).Draw(rt, "negNum")
		word := rapid.StringMatching(`[a-z]{3,10}`).Draw(rt, "word")

		negLine := fmt.Sprintf("-%d %s", n, word)
		l0, _ := ExtractDeterministicTiers("", negLine)
		if l0 != negLine {
			rt.Fatalf("negative number mutated: got %q, want %q", l0, negLine)
		}

		hashLine := fmt.Sprintf("#%d %s", n, word)
		hl0, hl1 := ExtractDeterministicTiers("Demo", "# Demo\n\n"+hashLine)
		if !strings.Contains(hl0, hashLine) || strings.Contains(hl1, "## Разделы") {
			rt.Fatalf("hash prefix treated as heading: l0=%q l1=%q", hl0, hl1)
		}

		indented := "    " + word
		out, used := ApplyMaterialTiers([]Material{{Body: indented}}, MaterialTierOptions{Tier: TierL2})
		if len(out) != 1 || out[0].Content != indented || used != len(indented) {
			rt.Fatalf("L2 lost indentation or byte count: out=%+v used=%d", out, used)
		}
	})
}

func FuzzBundleAndTiersHardening(f *testing.F) {
	f.Add("Demo", "[x](missing.md \"title\")")
	f.Add("Demo", "Text\n\n    [x](missing.md)\n")
	f.Add("Demo", "~~~~\n~~~\n# Heading\n[x](missing.md)\n~~~~\nActual")
	f.Add("Demo", "<!--\n[x](missing.md)\n-->\n-10 degrees")
	f.Add("Demo", "# Demo\n\n#123 ships")
	f.Add("", "    indented code")

	dir := f.TempDir()
	spaceFile := filepath.Join(dir, "docs", "adr", "a b.md")
	if err := os.MkdirAll(filepath.Dir(spaceFile), 0o755); err != nil {
		f.Fatal(err)
	}
	if err := os.WriteFile(spaceFile, []byte("# Space\n"), 0o600); err != nil {
		f.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		f.Fatal(err)
	}
	f.Cleanup(func() { _ = root.Close() })

	f.Fuzz(func(t *testing.T, title, body string) {
		if !utf8.ValidString(title) || !utf8.ValidString(body) {
			return
		}
		l0, l1 := ExtractDeterministicTiers(title, body)
		if !utf8.ValidString(l0) || !utf8.ValidString(l1) {
			t.Fatalf("invalid UTF-8 from ExtractDeterministicTiers: l0=%q l1=%q", l0, l1)
		}
		if utf8.RuneCountInString(l0) > maxAbstractL0Runes {
			t.Fatalf("L0 exceeded %d runes: %d", maxAbstractL0Runes, utf8.RuneCountInString(l0))
		}
		if utf8.RuneCountInString(l1) > maxOverviewL1Runes {
			t.Fatalf("L1 exceeded %d runes: %d", maxOverviewL1Runes, utf8.RuneCountInString(l1))
		}

		items, used := ApplyMaterialTiers([]Material{{Title: title, Body: body}}, MaterialTierOptions{})
		total := 0
		for _, it := range items {
			total += len(it.Content)
		}
		if used != total {
			t.Fatalf("usedBytes mismatch: got %d want %d", used, total)
		}

		_, _ = ValidateADRReferences(root, hardeningADRDoc(body))
	})
}
