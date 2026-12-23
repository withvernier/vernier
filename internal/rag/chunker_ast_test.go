package rag

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"pgregory.net/rapid"
)

func tocHeadings(toc []TOCEntry) []string {
	out := make([]string, len(toc))
	for i, e := range toc {
		out[i] = e.Heading
	}
	return out
}

func tocPaths(toc []TOCEntry) []string {
	out := make([]string, len(toc))
	for i, e := range toc {
		out[i] = e.SectionPath
	}
	return out
}

func TestScanHeadingsASTNestedCodeFences(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		md        string
		wantPaths []string
	}{
		{
			name:      "4 backticks enclosing 3 backticks",
			md:        "# Root\n\n````markdown\n```go\n## Fake Inside Backticks\n```\n````\n\n## Real\nBody\n",
			wantPaths: []string{"Root", "Root > Real"},
		},
		{
			name:      "4 tildes enclosing 3 tildes",
			md:        "# Root\n\n~~~~md\n~~~\n### Fake Inside Tildes\n~~~\n~~~~\n\n## After\n",
			wantPaths: []string{"Root", "Root > After"},
		},
		{
			name:      "backticks enclosing tildes and vice versa",
			md:        "# Top\n```md\n~~~\n## Fake1\n~~~\n```\n~~~\n```\n## Fake2\n```\n~~~\n## End\n",
			wantPaths: []string{"Top", "Top > End"},
		},
		{
			name:      "unclosed fence suppresses trailing headings",
			md:        "# Intro\n\n```md\n## Swallowed 1\n### Swallowed 2\n",
			wantPaths: []string{"Intro"},
		},
		{
			name:      "backtick info string with backtick is paragraph not fence",
			md:        "# Top\n\n```a`b\n## Real After NonFence\n",
			wantPaths: []string{"Top", "Top > Real After NonFence"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sections, toc := BuildSectionsAndTOC(tc.md)
			assertSectionsAndTOCInvariants(t, tc.md, sections, toc)
			if got := tocPaths(toc); !slices.Equal(got, tc.wantPaths) {
				t.Fatalf("TOC paths = %q, want %q", got, tc.wantPaths)
			}
		})
	}
}

func TestScanHeadingsASTIndentedBlocksAndContainers(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		md        string
		wantPaths []string
	}{
		{
			name:      "4-space and tab indented blocks ignored while 3-space allowed",
			md:        "# Intro\n\n    ## Indented4\n\n\t## IndentedTab\n\n  \t## MixedIndent4\n\n   ## Indented3\n\n## End\n",
			wantPaths: []string{"Intro", "Intro > Indented3", "Intro > End"},
		},
		{
			name:      "4-space indented line immediately after heading is code block",
			md:        "# Intro\n    ## CodeAfterHeading\n## Next\n",
			wantPaths: []string{"Intro", "Intro > Next"},
		},
		{
			name:      "blockquote and list item headings do not leak into top-level TOC",
			md:        "# Doc\n\n> ## Quoted Heading\n\n- ### List Heading\n\n1. #### Ordered Heading\n\n## Real\n",
			wantPaths: []string{"Doc", "Doc > Real"},
		},
		{
			name:      "YAML frontmatter and setext underlines are not ATX headings",
			md:        "---\ntitle: Spec\nstatus: active\n---\n\n# Overview\n\nParagraph\n---\n\nAnother\n===\n\n## Details\n",
			wantPaths: []string{"Overview", "Overview > Details"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sections, toc := BuildSectionsAndTOC(tc.md)
			assertSectionsAndTOCInvariants(t, tc.md, sections, toc)
			if got := tocPaths(toc); !slices.Equal(got, tc.wantPaths) {
				t.Fatalf("TOC paths = %q, want %q", got, tc.wantPaths)
			}
		})
	}
}

func TestScanHeadingsASTHTMLComments(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		md        string
		wantPaths []string
	}{
		{
			name:      "multiline and single-line HTML comments ignored",
			md:        "# Intro\n\n<!--\n## Draft 1\n### Draft 2\n-->\n\n<!-- ## Draft 3 -->\n\n## Live\n",
			wantPaths: []string{"Intro", "Intro > Live"},
		},
		{
			name:      "abrupt close and inline/fenced comment markers do not swallow headings",
			md:        "# Intro\n\n<!-->\n\nUse `<!--` in prose.\n\n```html\n<!--\n```\n\n## After\n",
			wantPaths: []string{"Intro", "Intro > After"},
		},
		{
			name:      "unclosed HTML comment swallows following headings",
			md:        "# Intro\n\n<!--\n## Hidden\n### Also Hidden\n",
			wantPaths: []string{"Intro"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sections, toc := BuildSectionsAndTOC(tc.md)
			assertSectionsAndTOCInvariants(t, tc.md, sections, toc)
			if got := tocPaths(toc); !slices.Equal(got, tc.wantPaths) {
				t.Fatalf("TOC paths = %q, want %q", got, tc.wantPaths)
			}
		})
	}
}

func TestScanHeadingsASTBOMAndLineEndings(t *testing.T) {
	t.Parallel()

	bomCRLF := "\ufeff# Заголовок\r\n\r\nВводный абзац.\r\n\r\n## Раздел 1\r\nТекст 1.\r\n\r\n## Раздел 2\r\nТекст 2.\r\n"
	sections, toc := BuildSectionsAndTOC(bomCRLF)
	assertSectionsAndTOCInvariants(t, bomCRLF, sections, toc)

	wantPaths := []string{"Заголовок", "Заголовок > Раздел 1", "Заголовок > Раздел 2"}
	if got := tocPaths(toc); !slices.Equal(got, wantPaths) {
		t.Fatalf("BOM+CRLF TOC paths = %q, want %q", got, wantPaths)
	}
	if len(sections) != 3 {
		t.Fatalf("BOM+CRLF expected 3 sections without phantom BOM preamble, got %d: %+v", len(sections), sections)
	}
	if toc[0].ByteOffset != 0 || toc[0].ByteLen != len(bomCRLF) {
		t.Fatalf("H1 span = [%d:%d], want [0:%d]", toc[0].ByteOffset, toc[0].ByteOffset+toc[0].ByteLen, len(bomCRLF))
	}
	wantSec1Offset := strings.Index(bomCRLF, "## Раздел 1")
	wantSec2Offset := strings.Index(bomCRLF, "## Раздел 2")
	if toc[1].ByteOffset != wantSec1Offset || toc[1].ByteLen != wantSec2Offset-wantSec1Offset {
		t.Fatalf("H2[1] span = offset=%d len=%d, want offset=%d len=%d",
			toc[1].ByteOffset, toc[1].ByteLen, wantSec1Offset, wantSec2Offset-wantSec1Offset)
	}
	if gotSlice := bomCRLF[toc[1].ByteOffset : toc[1].ByteOffset+toc[1].ByteLen]; !strings.HasPrefix(gotSlice, "## Раздел 1\r\n") {
		t.Fatalf("H2[1] slice mismatch: %q", gotSlice)
	}
	if toc[2].ByteOffset != wantSec2Offset || toc[2].ByteLen != len(bomCRLF)-wantSec2Offset {
		t.Fatalf("H2[2] span = offset=%d len=%d, want offset=%d len=%d",
			toc[2].ByteOffset, toc[2].ByteLen, wantSec2Offset, len(bomCRLF)-wantSec2Offset)
	}

	readText, entry, ok := ReadSection(bomCRLF, "Раздел 1", 0)
	if !ok || entry.Heading != "Раздел 1" || readText != "## Раздел 1\r\nТекст 1." {
		t.Fatalf("ReadSection on BOM+CRLF failed: ok=%v entry=%+v text=%q", ok, entry, readText)
	}

	crOnly := "# Alpha\r## Beta\r### Gamma\rbody"
	crSections, crTOC := BuildSectionsAndTOC(crOnly)
	assertSectionsAndTOCInvariants(t, crOnly, crSections, crTOC)
	if got := tocPaths(crTOC); !slices.Equal(got, []string{"Alpha", "Alpha > Beta", "Alpha > Beta > Gamma"}) {
		t.Fatalf("CR-only TOC paths = %q", got)
	}
	if crTOC[1].ByteOffset != strings.Index(crOnly, "## Beta") {
		t.Fatalf("CR-only Beta offset = %d, want %d", crTOC[1].ByteOffset, strings.Index(crOnly, "## Beta"))
	}

	bomBlankFirstLine := "\ufeff\r\n# AfterBOM\r\nbody"
	bSecs, bTOC := BuildSectionsAndTOC(bomBlankFirstLine)
	assertSectionsAndTOCInvariants(t, bomBlankFirstLine, bSecs, bTOC)
	if len(bTOC) != 1 || bTOC[0].Heading != "AfterBOM" || bTOC[0].ByteOffset != strings.Index(bomBlankFirstLine, "# AfterBOM") {
		t.Fatalf("BOM+blank line TOC = %+v", bTOC)
	}
}

func TestScanHeadingsASTEmptyHeadingsAndClosingHashes(t *testing.T) {
	t.Parallel()

	for _, emptyH1 := range []string{"#", "#   ", "#\t", "# ##", "# ###   "} {
		md := "# First\n## Child1\n" + emptyH1 + "\n## Child2\n"
		sections, toc := BuildSectionsAndTOC(md)
		assertSectionsAndTOCInvariants(t, md, sections, toc)
		wantPaths := []string{"First", "First > Child1", "Child2"}
		if got := tocPaths(toc); !slices.Equal(got, wantPaths) {
			t.Fatalf("empty H1 %q: got paths %q, want %q", emptyH1, got, wantPaths)
		}
	}

	eofEmpty := "# Root\n##"
	sections, toc := BuildSectionsAndTOC(eofEmpty)
	assertSectionsAndTOCInvariants(t, eofEmpty, sections, toc)
	if got := tocHeadings(toc); !slices.Equal(got, []string{"Root"}) {
		t.Fatalf("empty EOF heading leaked: %q", got)
	}

	closingHashes := "# Intro ###\n## C# ###  \n### # #\n#### Deep\t###\n"
	cSecs, cTOC := BuildSectionsAndTOC(closingHashes)
	assertSectionsAndTOCInvariants(t, closingHashes, cSecs, cTOC)
	wantHeadings := []string{"Intro", "C#", "#", "Deep"}
	if got := tocHeadings(cTOC); !slices.Equal(got, wantHeadings) {
		t.Fatalf("closing hashes headings = %q, want %q", got, wantHeadings)
	}
}

func TestScanHeadingsASTExactByteOffsetsUTF8(t *testing.T) {
	t.Parallel()

	md := "Преамбула 🚀\n\n# Глава 1\nТекст главы.\n\n   ## Подраздел 日本語\nДетали.\n\n# Глава 2\nФинал.\n"
	sections, toc := BuildSectionsAndTOC(md)
	assertSectionsAndTOCInvariants(t, md, sections, toc)

	if len(sections) != 4 {
		t.Fatalf("expected preamble + 3 heading sections, got %d: %+v", len(sections), sections)
	}
	if len(toc) != 3 {
		t.Fatalf("expected 3 TOC entries, got %d: %+v", len(toc), toc)
	}

	off1 := strings.Index(md, "# Глава 1")
	offSub := strings.Index(md, "   ## Подраздел 日本語")
	off2 := strings.Index(md, "# Глава 2")

	if sections[0].ByteOffset != 0 || sections[0].ByteLen != off1 {
		t.Fatalf("preamble span = [%d,%d), want [0,%d)", sections[0].ByteOffset, sections[0].ByteOffset+sections[0].ByteLen, off1)
	}
	if toc[0].ByteOffset != off1 || toc[0].ByteLen != off2-off1 {
		t.Fatalf("toc[0] hierarchical span = offset=%d len=%d, want offset=%d len=%d",
			toc[0].ByteOffset, toc[0].ByteLen, off1, off2-off1)
	}
	if sections[1].ByteOffset != off1 || sections[1].ByteLen != offSub-off1 {
		t.Fatalf("sections[1] contiguous span = offset=%d len=%d, want offset=%d len=%d",
			sections[1].ByteOffset, sections[1].ByteLen, off1, offSub-off1)
	}
	if toc[1].ByteOffset != offSub || toc[1].ByteLen != off2-offSub {
		t.Fatalf("toc[1] span = offset=%d len=%d, want offset=%d len=%d",
			toc[1].ByteOffset, toc[1].ByteLen, offSub, off2-offSub)
	}
	if toc[2].ByteOffset != off2 || toc[2].ByteLen != len(md)-off2 {
		t.Fatalf("toc[2] span = offset=%d len=%d, want offset=%d len=%d",
			toc[2].ByteOffset, toc[2].ByteLen, off2, len(md)-off2)
	}
}

func TestScanHeadingsASTRapidCodeBlockHeadingsNeverLeak(t *testing.T) {
	t.Parallel()
	runs := 0
	rapid.Check(t, func(rt *rapid.T) {
		runs++
		eol := rapid.SampledFrom([]string{"\n", "\r\n", "\r"}).Draw(rt, "eol")
		withBOM := rapid.Bool().Draw(rt, "withBOM")
		nBlocks := rapid.IntRange(1, 10).Draw(rt, "nBlocks")

		var b strings.Builder
		if withBOM {
			b.WriteString("\ufeff")
		}
		var wantHeadings []string
		var wantLevels []int

		for i := range nBlocks {
			kind := rapid.IntRange(0, 6).Draw(rt, fmt.Sprintf("kind%d", i))
			lvl := rapid.IntRange(1, 6).Draw(rt, fmt.Sprintf("lvl%d", i))
			hashes := strings.Repeat("#", lvl)

			switch kind {
			case 0: // Real ATX heading with 0..3 leading spaces
				indent := strings.Repeat(" ", rapid.IntRange(0, 3).Draw(rt, fmt.Sprintf("indent%d", i)))
				title := fmt.Sprintf("REAL_%d_%s", i, genSafeHeadingTitle(rt, fmt.Sprintf("real%d", i)))
				wantHeadings = append(wantHeadings, title)
				wantLevels = append(wantLevels, lvl)
				b.WriteString(indent + hashes + " " + title + eol + "Body line." + eol + eol)
			case 1: // Backtick fenced code block (possibly nested)
				fenceLen := rapid.IntRange(3, 5).Draw(rt, fmt.Sprintf("btLen%d", i))
				fence := strings.Repeat("`", fenceLen)
				b.WriteString(fence + "md" + eol)
				if fenceLen >= 4 {
					b.WriteString("```go" + eol)
				}
				b.WriteString(hashes + fmt.Sprintf(" DECOY_BT_%d", i) + eol)
				if fenceLen >= 4 {
					b.WriteString("```" + eol)
				}
				b.WriteString(fence + eol + eol)
			case 2: // Tilde fenced code block (possibly nested)
				fenceLen := rapid.IntRange(3, 5).Draw(rt, fmt.Sprintf("tdLen%d", i))
				fence := strings.Repeat("~", fenceLen)
				b.WriteString(fence + "markdown" + eol)
				if fenceLen >= 4 {
					b.WriteString("~~~" + eol)
				}
				b.WriteString(hashes + fmt.Sprintf(" DECOY_TD_%d", i) + eol)
				if fenceLen >= 4 {
					b.WriteString("~~~" + eol)
				}
				b.WriteString(fence + eol + eol)
			case 3: // 4-space indented code block
				b.WriteString("    " + hashes + fmt.Sprintf(" DECOY_SP4_%d", i) + eol + eol)
			case 4: // Tab-indented code block
				b.WriteString("\t" + hashes + fmt.Sprintf(" DECOY_TAB_%d", i) + eol + eol)
			case 5: // Multiline HTML comment
				b.WriteString("<!--" + eol + hashes + fmt.Sprintf(" DECOY_HTML_%d", i) + eol + "-->" + eol + eol)
			case 6: // Blockquote
				b.WriteString("> " + hashes + fmt.Sprintf(" DECOY_QUOTE_%d", i) + eol + eol)
			}
		}

		raw := b.String()
		sections, toc := BuildSectionsAndTOC(raw)
		assertSectionsAndTOCInvariants(rt, raw, sections, toc)

		gotHeadings := tocHeadings(toc)
		if !slices.Equal(gotHeadings, wantHeadings) {
			rt.Fatalf("TOC headings mismatch:\ngot:  %q\nwant: %q\ndoc:\n%q", gotHeadings, wantHeadings, raw)
		}
		for i, e := range toc {
			if e.Level != wantLevels[i] {
				rt.Fatalf("toc[%d] level=%d want=%d", i, e.Level, wantLevels[i])
			}
			if strings.Contains(e.Heading, "DECOY_") || strings.Contains(e.SectionPath, "DECOY_") {
				rt.Fatalf("decoy heading leaked into TOC: %+v", e)
			}
			lineEnd := strings.IndexAny(raw[e.ByteOffset:], "\r\n")
			line := raw[e.ByteOffset:]
			if lineEnd >= 0 {
				line = raw[e.ByteOffset : e.ByteOffset+lineEnd]
			}
			if !strings.Contains(line, e.Heading) {
				rt.Fatalf("toc[%d] offset %d points to line %q without heading %q", i, e.ByteOffset, line, e.Heading)
			}
		}
		for i, s := range sections {
			if strings.Contains(s.Heading, "DECOY_") || strings.Contains(s.SectionPath, "DECOY_") {
				rt.Fatalf("decoy heading leaked into section[%d]: %+v", i, s)
			}
		}
	})
	if runs == 0 {
		t.Fatal("expected rapid property checks to execute")
	}
}
