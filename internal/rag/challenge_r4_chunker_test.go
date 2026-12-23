package rag

import (
	"strings"
	"testing"
)

func tocHeadingPath(t *testing.T, markdown string) string {
	t.Helper()
	doc, err := Extract(t.Context(), "guide.md", []byte(markdown), ExtractOptions{})
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	var out []string
	for _, entry := range doc.TOC {
		out = append(out, entry.Heading)
	}
	return strings.Join(out, "/")
}

func TestChallengeR4A3IndentedCodeHeadingIgnored(t *testing.T) {
	t.Parallel()

	indented4 := "# Intro\n\n    ## Example\n\n## End"
	if got := tocHeadingPath(t, indented4); got != "Intro/End" {
		t.Fatalf("4-space indented code heading leaked into TOC: got %q, want %q", got, "Intro/End")
	}

	indentedTab := "# Intro\n\n\t## Example\n\n## End"
	if got := tocHeadingPath(t, indentedTab); got != "Intro/End" {
		t.Fatalf("tab-indented code heading leaked into TOC: got %q, want %q", got, "Intro/End")
	}

	control3 := "# Intro\n\n   ## Example\n\n## End"
	if got := tocHeadingPath(t, control3); got != "Intro/Example/End" {
		t.Fatalf("3-space indented heading control failed: got %q, want %q", got, "Intro/Example/End")
	}

	docChunks4 := ChunkDocument(Document{Path: "guide.md", Body: indented4})
	if len(docChunks4) != 2 {
		t.Fatalf("ChunkDocument should not split on 4-space indented code heading: got %d chunks (%+v)", len(docChunks4), docChunks4)
	}
	docChunks3 := ChunkDocument(Document{Path: "guide.md", Body: control3})
	if len(docChunks3) != 3 {
		t.Fatalf("ChunkDocument control should split on 3-space indented heading: got %d chunks (%+v)", len(docChunks3), docChunks3)
	}
}

func TestChallengeR4A6TabAfterHeadingMarker(t *testing.T) {
	t.Parallel()

	tabChunks := ChunkDocument(Document{Path: "guide.md", Body: "# Root\n##\tItem\nbody"})
	spaceChunks := ChunkDocument(Document{Path: "guide.md", Body: "# Root\n## Item\nbody"})

	if len(tabChunks) != 2 || len(spaceChunks) != 2 {
		t.Fatalf("expected 2 chunks for both tab and space markers, got tab=%d space=%d", len(tabChunks), len(spaceChunks))
	}
	if tabChunks[0].Body != "# Root" || spaceChunks[0].Body != "# Root" {
		t.Fatalf("first chunk body mismatch: tab=%q space=%q", tabChunks[0].Body, spaceChunks[0].Body)
	}
	for i := range tabChunks {
		if tabChunks[i].Title != spaceChunks[i].Title ||
			tabChunks[i].Heading != spaceChunks[i].Heading ||
			tabChunks[i].SectionAnchor != spaceChunks[i].SectionAnchor {
			t.Fatalf("chunk %d hierarchy mismatch: tab=%+v space=%+v", i, tabChunks[i], spaceChunks[i])
		}
	}
	if tabChunks[1].Heading != "Root > Item" {
		t.Fatalf("unexpected second chunk heading: %q", tabChunks[1].Heading)
	}

	nested := ChunkDocument(Document{Path: "guide.md", Body: "# Root\n##\tSec\n###\tSub\n####\tLeaf\ntext"})
	if len(nested) != 4 || nested[3].Heading != "Root > Sec > Sub > Leaf" {
		t.Fatalf("tab headings failed for H2..H4: len=%d last=%+v", len(nested), nested[len(nested)-1])
	}
}

func TestChallengeR4A7BOMStrippedInChunkDocument(t *testing.T) {
	t.Parallel()

	bomChunks := ChunkDocument(Document{Path: "guide.md", Body: "\ufeff# Title\n## Part\nbody"})
	plainChunks := ChunkDocument(Document{Path: "guide.md", Body: "# Title\n## Part\nbody"})

	if len(bomChunks) != 2 || len(plainChunks) != 2 {
		t.Fatalf("expected 2 chunks for BOM and plain docs, got bom=%d plain=%d", len(bomChunks), len(plainChunks))
	}
	for i := range bomChunks {
		if bomChunks[i].Title != "Title" {
			t.Fatalf("chunk %d title with BOM: got %q, want %q", i, bomChunks[i].Title, "Title")
		}
		if bomChunks[i].Heading != plainChunks[i].Heading ||
			bomChunks[i].Body != plainChunks[i].Body ||
			bomChunks[i].SectionAnchor != plainChunks[i].SectionAnchor ||
			bomChunks[i].ContentSHA256 != plainChunks[i].ContentSHA256 {
			t.Fatalf("chunk %d mismatch between BOM and plain: bom=%+v plain=%+v", i, bomChunks[i], plainChunks[i])
		}
	}

	fromFiles := ChunkFiles(map[string]string{"docs/guide.md": "\ufeff# Title\n## Part\nbody"}, "", "v1")
	if len(fromFiles) != 2 || fromFiles[0].Title != "Title" || fromFiles[1].Heading != "Title > Part" {
		t.Fatalf("ChunkFiles with BOM failed: %+v", fromFiles)
	}
	if got := ChunkDocument(Document{Path: "empty.md", Body: "\ufeff"}); len(got) != 0 {
		t.Fatalf("BOM-only document should produce no chunks, got %+v", got)
	}
}

func TestChallengeR4A30BorderlessTableContinuationKeepsHeader(t *testing.T) {
	t.Parallel()

	opts := ChunkOptions{TargetRunes: 32, OverlapRunes: -1}
	borderless := ChunkMarkdown("id | val\n---|---\n1 | 001\n2 | 002\n3 | 003", opts)
	if len(borderless) < 2 {
		t.Fatalf("expected borderless table to split, got %d chunk(s)", len(borderless))
	}
	for i, ch := range borderless {
		if !strings.Contains(ch.Content, "id | val\n---|---") {
			t.Fatalf("borderless table chunk %d missing header/separator:\n%s", i, ch.Content)
		}
	}
	if got, want := borderless[len(borderless)-1].Content, "id | val\n---|---\n3 | 003"; got != want {
		t.Fatalf("borderless last chunk = %q, want %q", got, want)
	}

	bordered := ChunkMarkdown("|id | val|\n|---|---|\n|1 | 001|\n|2 | 002|\n|3 | 003|", opts)
	if len(bordered) < 2 {
		t.Fatalf("expected bordered table to split, got %d chunk(s)", len(bordered))
	}
	for i, ch := range bordered {
		if !strings.Contains(ch.Content, "|id | val|\n|---|---|") {
			t.Fatalf("bordered table chunk %d missing header/separator:\n%s", i, ch.Content)
		}
	}
	if got, want := bordered[len(bordered)-1].Content, "|id | val|\n|---|---|\n|3 | 003|"; got != want {
		t.Fatalf("bordered last chunk = %q, want %q", got, want)
	}

	aligned := ChunkMarkdown("id | val\n:---|---:\n1 | 001\n2 | 002\n3 | 003", opts)
	if len(aligned) < 2 || !strings.Contains(aligned[len(aligned)-1].Content, "id | val\n:---|---:") {
		t.Fatalf("aligned borderless table lost header on continuation: %+v", aligned)
	}

	if isTableSep("---") {
		t.Fatalf("Setext underline '---' must not be treated as a table separator")
	}
}

func TestChallengeR4A31TableInsideCodeFenceNotDuplicated(t *testing.T) {
	t.Parallel()

	countHeader := func(md, needle string) int {
		chunks := ChunkMarkdown(md, ChunkOptions{TargetRunes: 32, OverlapRunes: -1})
		total := 0
		for _, ch := range chunks {
			total += strings.Count(ch.Content, needle)
		}
		return total
	}

	tildeFence := "~~~\n|id | val|\n|---|---|\n|1 | 001|\n|2 | 002|\n|3 | 003|\n~~~"
	if got := countHeader(tildeFence, "|id | val|"); got != 1 {
		t.Fatalf("tilde-fenced table header duplicated: count=%d, want 1", got)
	}

	tildeControl := "~~~\n|id | val|\n|===|===|\n|1 | 001|\n|2 | 002|\n|3 | 003|\n~~~"
	if got := countHeader(tildeControl, "|id | val|"); got != 1 {
		t.Fatalf("tilde-fenced non-table control failed: count=%d, want 1", got)
	}

	backtickFence := "```markdown\n|id | val|\n|---|---|\n|1 | 001|\n|2 | 002|\n|3 | 003|\n```"
	if got := countHeader(backtickFence, "|id | val|"); got != 1 {
		t.Fatalf("backtick-fenced table header duplicated: count=%d, want 1", got)
	}

	borderlessFence := "~~~\nid | val\n---|---\n1 | 001\n2 | 002\n3 | 003\n~~~"
	if got := countHeader(borderlessFence, "id | val"); got != 1 {
		t.Fatalf("borderless table inside fence duplicated: count=%d, want 1", got)
	}

	realTable := "|id | val|\n|---|---|\n|1 | 001|\n|2 | 002|\n|3 | 003|"
	if got := countHeader(realTable, "|id | val|"); got < 2 {
		t.Fatalf("real table outside fence must still repeat header: count=%d", got)
	}
}

func TestChallengeR4A33HTMLCommentHeadingExcludedFromTOC(t *testing.T) {
	t.Parallel()

	multiline := "# Intro\n\n<!--\n## Draft\n-->\n\n## End"
	if got := tocHeadingPath(t, multiline); got != "Intro/End" {
		t.Fatalf("multiline HTML comment heading leaked into TOC: got %q, want %q", got, "Intro/End")
	}

	singleLine := "# Intro\n\n<!-- ## Draft -->\n\n## End"
	if got := tocHeadingPath(t, singleLine); got != "Intro/End" {
		t.Fatalf("single-line HTML comment control failed: got %q, want %q", got, "Intro/End")
	}

	inlineCode := "# Intro\n\nUse `<!--` to open a comment.\n\n## End"
	if got := tocHeadingPath(t, inlineCode); got != "Intro/End" {
		t.Fatalf("inline code backticks containing <!-- broke TOC: got %q, want %q", got, "Intro/End")
	}

	fencedComment := "# Intro\n\n```html\n<!--\n```\n\n## End"
	if got := tocHeadingPath(t, fencedComment); got != "Intro/End" {
		t.Fatalf("fenced <!-- broke TOC: got %q, want %q", got, "Intro/End")
	}

	abruptClose := "# Intro\n\n<!-->\n\n## End"
	if got := tocHeadingPath(t, abruptClose); got != "Intro/End" {
		t.Fatalf("abruptly closed <!--> broke TOC: got %q, want %q", got, "Intro/End")
	}

	docChunks := ChunkDocument(Document{Path: "guide.md", Body: multiline})
	if len(docChunks) != 2 || docChunks[1].Heading != "Intro > End" {
		t.Fatalf("ChunkDocument should ignore heading inside multiline HTML comment: %+v", docChunks)
	}
}

func TestChallengeR4A34EmptyH1ResetsParentStack(t *testing.T) {
	t.Parallel()

	lastPath := func(h1Line string) string {
		doc, err := Extract(t.Context(), "guide.md", []byte("# Start\n## One\n"+h1Line+"\n## Two"), ExtractOptions{})
		if err != nil {
			t.Fatalf("Extract: %v", err)
		}
		if len(doc.TOC) == 0 {
			t.Fatal("expected non-empty TOC")
		}
		return doc.TOC[len(doc.TOC)-1].SectionPath
	}

	for _, emptyH1 := range []string{"#", "#   ", "#\t", "# ##"} {
		if got := lastPath(emptyH1); got != "Two" {
			t.Fatalf("empty H1 %q kept previous parent: got %q, want %q", emptyH1, got, "Two")
		}
	}

	if got := lastPath("# New"); got != "New > Two" {
		t.Fatalf("named H1 control failed: got %q, want %q", got, "New > Two")
	}

	doc, err := Extract(t.Context(), "guide.md", []byte("# Start\n## One\n### Sub1\n##\n### Sub2"), ExtractOptions{})
	if err != nil {
		t.Fatalf("Extract empty H2: %v", err)
	}
	if got := doc.TOC[len(doc.TOC)-1].SectionPath; got != "Start > Sub2" {
		t.Fatalf("empty H2 kept previous H2 parent: got %q, want %q", got, "Start > Sub2")
	}
}
