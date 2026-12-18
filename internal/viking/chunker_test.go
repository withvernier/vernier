package viking

import (
	"strings"
	"testing"
)

func TestChunkDocumentSplitsSectionsAndComputesDigests(t *testing.T) {
	body := strings.Join([]string{
		"# context-sources Specification",
		"",
		"## Requirements",
		"",
		"### Requirement: Встроенный гибридный поиск",
		"Desk SHALL выполнять локальный поиск.",
		"",
		"#### Scenario: Поиск словоформ",
		"- **WHEN** пользователь ищет «слияния»",
		"- **THEN** находится раздел со словом «слияние»",
		"",
		"```markdown",
		"## Заголовок внутри блока кода не должен делить чанк",
		"```",
	}, "\n")

	chunks := ChunkDocument(Document{
		Path:    "openspec/specs/context-sources/spec.md",
		URI:     "viking://resources/git/demo/openspec/specs/context-sources/spec.md",
		Body:    body,
		Version: "abc123",
	})
	if len(chunks) != 4 {
		t.Fatalf("expected 4 chunks (intro + Requirements + Requirement + Scenario), got %d: %+v", len(chunks), chunks)
	}
	last := chunks[len(chunks)-1]
	if last.DocTier != TierActiveSpec {
		t.Fatalf("expected active_spec tier, got %q", last.DocTier)
	}
	if last.TrustZone != TrustZoneConfirmed {
		t.Fatalf("expected confirmed trust zone, got %q", last.TrustZone)
	}
	if !strings.Contains(last.Heading, "Scenario: Поиск словоформ") {
		t.Fatalf("expected heading breadcrumb to include scenario, got %q", last.Heading)
	}
	if !strings.Contains(last.Body, "## Заголовок внутри блока кода") {
		t.Fatalf("fenced code heading must stay inside scenario chunk, got %q", last.Body)
	}
	if len(last.ContentSHA256) != 64 {
		t.Fatalf("expected 64-char sha256, got %q", last.ContentSHA256)
	}
	if last.SectionAnchor == "" {
		t.Fatal("expected non-empty section anchor")
	}
}

func TestClassifyDocTierPrioritizesActiveSpecsOverArchive(t *testing.T) {
	cases := []struct {
		path string
		tier string
	}{
		{"openspec/specs/context-sources/spec.md", TierActiveSpec},
		{"openspec/architecture.yaml", TierActiveSpec},
		{"docs/adr/ADR-0010-context-folding.md", TierADR},
		{"docs/docker.md", TierDoc},
		{"openspec/changes/local-hybrid-search/proposal.md", TierChange},
		{"openspec/changes/archive/old-change/specs/context-sources/spec.md", TierArchive},
	}
	for _, tc := range cases {
		if got := ClassifyDocTier(tc.path); got != tc.tier {
			t.Fatalf("ClassifyDocTier(%q) = %q, want %q", tc.path, got, tc.tier)
		}
	}
	if !(TierWeight(TierActiveSpec) > TierWeight(TierADR) &&
		TierWeight(TierADR) > TierWeight(TierDoc) &&
		TierWeight(TierDoc) > TierWeight(TierChange) &&
		TierWeight(TierChange) > TierWeight(TierArchive)) {
		t.Fatal("tier weights must strictly prioritize active specs > ADRs > docs > changes > archives")
	}
}

func TestChunkDocumentRejectsInvalidInputsAndSplitsLargeSections(t *testing.T) {
	if got := ChunkDocument(Document{Path: "a.md", Body: ""}); len(got) != 0 {
		t.Fatalf("expected nil for empty doc, got %d", len(got))
	}
	if got := ChunkDocument(Document{Path: "a.md", Body: "abc\x00def"}); len(got) != 0 {
		t.Fatalf("expected nil for NUL byte doc, got %d", len(got))
	}

	largePara := strings.Repeat("слово ", 400)
	body := "# Doc\n\n## Big\n\n" + largePara + "\n\n" + largePara
	chunks := ChunkDocument(Document{Path: "docs/big.md", Body: body})
	if len(chunks) < 2 {
		t.Fatalf("expected large section to be split into multiple chunks, got %d", len(chunks))
	}
	for i, c := range chunks {
		if c.ChunkIndex != i {
			t.Fatalf("chunk index mismatch: got %d want %d", c.ChunkIndex, i)
		}
	}
}
