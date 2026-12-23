package openspec

import (
	"slices"
	"strings"
	"testing"
)

func TestGoldmarkDriftUsesTopLevelMarkdownHeadings(t *testing.T) {
	const before = `---
# Metadata comment
summary: example
---
Export
======

### Requirement: CSV ###

<!--
### Requirement: Comment
-->

- List item
  ### Requirement: Nested

> #### Scenario: Quoted

~~~
# Fenced heading
~~~

Old behavior.
`
	after := strings.Replace(before, "Old behavior.", "New behavior.", 1)
	want := []string{"### Requirement: CSV", "- Old behavior.", "+ New behavior."}
	if got := DiffSummary(strings.ReplaceAll(before, "\n", "\r\n"), after); !slices.Equal(got, want) {
		t.Fatalf("DiffSummary = %q, want %q", got, want)
	}
	if got, want := markdownHeadings(after), []string{"# Export", "### Requirement: CSV"}; !slices.Equal(got, want) {
		t.Fatalf("markdownHeadings = %q, want %q", got, want)
	}
}

func TestGoldmarkADRDriftUsesYAMLAndASTTitle(t *testing.T) {
	dir, bundle, parts := setupDriftFixture(t)
	const adrPath = "docs/adr/ADR-0001-excel.md"
	const current = `---
"status": accepted
affects_c4:
  - csv-export
capabilities: [export-csv]
---
ADR-0001: Export precision
==========================
`
	writeFixtureFile(t, dir, adrPath, strings.ReplaceAll(current, "\n", "\r\n"))
	drift, err := bundle.CompareWorktree(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(drift.Differences) != 1 || drift.Differences[0].Path != adrPath ||
		drift.AllParts || !slices.Equal(drift.Components, []string{"csv-export", "excel-export"}) ||
		!slices.Equal(drift.Capabilities, []string{"export-csv", "export-excel"}) ||
		!slices.Equal(drift.AffectedParts(parts), []string{"R1", "R2"}) {
		t.Fatalf("unexpected ADR drift: %+v", drift)
	}

	for name, invalid := range map[string]string{
		"unknown YAML field": strings.Replace(current, "affects_c4:", "unknown: true\naffects_c4:", 1),
		"unclosed YAML":      strings.Replace(current, "\n---\n", "\n", 1),
		"YAML inside fence":  "~~~markdown\n" + current + "~~~\n",
		"wrong title ID":     strings.Replace(current, "ADR-0001", "ADR-0002", 1),
	} {
		t.Run(name, func(t *testing.T) {
			impact := FileDrift{Path: adrPath}
			mapADRImpact(&impact, "", invalid, nil)
			if !impact.AllParts || len(impact.Capabilities) != 0 {
				t.Fatalf("unexpected ADR impact: %+v", impact)
			}
		})
	}
}

func TestGoldmarkMergePreservesFrontmatterAndLiteralHeadings(t *testing.T) {
	const metadata = "---\n# Metadata comment\nowner: one\n---\n"
	const example = "\n<!--\n### Requirement: Export\n## Hidden section\n-->\n"
	const preamble = "    ### Requirement: Indented example\n"
	base := metadata + "\nDemo\n====\n\n" + preamble + "\nRequirements\n------------\n\n" +
		demoExportReq() + example
	ours := strings.Replace(base, "owner: one", "owner: two", 1)
	theirs := strings.Replace(demoExportReq(), "Requirement: Export", "Requirement: Import ###", 1)
	theirs = strings.ReplaceAll(base+"\n"+theirs, "\n", "\r\n")

	res, err := MergeBaselineSpec3Way(base, ours, theirs, "demo")
	if err != nil || !res.Clean {
		t.Fatalf("merge = %+v, err = %v", res, err)
	}
	if !slices.Equal(res.AddedFromTheirs, []string{"Import"}) ||
		!strings.HasPrefix(res.Merged, "---\n# Metadata comment\nowner: two\n---\n\nDemo\n====\n") ||
		!strings.Contains(res.Merged, preamble) ||
		!strings.Contains(res.Merged, example) ||
		!strings.Contains(res.Merged, "### Requirement: Import ###\n") {
		t.Fatalf("unexpected merged spec: %+v", res)
	}

	otherMetadata := strings.Replace(base, "owner: one", "owner: three", 1)
	res, err = MergeBaselineSpec3Way(base, ours, otherMetadata, "demo")
	if err != nil || res.Clean || !slices.Equal(res.Conflicts, []string{"frontmatter"}) {
		t.Fatalf("expected a frontmatter conflict, got %+v, err = %v", res, err)
	}

	invalid := strings.Replace(base, "owner: one", "owner: \x00", 1)
	res, err = MergeBaselineSpec3Way(base, invalid, base, "demo")
	if err != nil || res.Clean || len(res.Conflicts) != 1 || !strings.HasPrefix(res.Conflicts[0], "openspec validation:") {
		t.Fatalf("expected a validation conflict for NUL in metadata, got %+v, err = %v", res, err)
	}
}

func TestGoldmarkBundleDriftPreservesOpaqueBodies(t *testing.T) {
	bundle := Bundle{Change: "demo", Files: []File{
		{Path: "openspec/changes/demo/proposal.md", Body: "# First\r\n\r\n~~~markdown\r\nunfinished fence"},
		{Path: "openspec/changes/demo/specs/alpha/spec.md", Body: "---\n# YAML comment\nowner: alpha\n---\n# Second\n"},
	}}
	parsed, err := ParseBundleMarkdown(bundle.Markdown())
	if err != nil || parsed.Change != bundle.Change || !slices.Equal(parsed.Files, bundle.Files) {
		t.Fatalf("bundle round trip = %+v, err = %v", parsed, err)
	}
}
