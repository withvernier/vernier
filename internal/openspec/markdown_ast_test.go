package openspec

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"pgregory.net/rapid"
)

func TestScanCodeBlockLinesASTFencedAndNested(t *testing.T) {
	cases := []struct {
		name     string
		doc      string
		wantMask []bool
		unclosed bool
	}{
		{
			name:     "backtick fenced block",
			doc:      "# Title\n```go\nfmt.Println(1)\n```\nParagraph",
			wantMask: []bool{false, true, true, true, false},
		},
		{
			name:     "tilde fenced block",
			doc:      "Intro\n~~~md\n### Requirement: Fake\n~~~\nOutro",
			wantMask: []bool{false, true, true, true, false},
		},
		{
			name:     "nested backtick fences 4 enclosing 3",
			doc:      "## Requirements\n````md\n```\n### Requirement: Fake\n```\n````\n### Requirement: Real",
			wantMask: []bool{false, true, true, true, true, true, false},
		},
		{
			name:     "nested tilde fences 4 enclosing 3",
			doc:      "Intro\n~~~~markdown\n~~~\nTODO\n~~~\n~~~~\nDone",
			wantMask: []bool{false, true, true, true, true, true, false},
		},
		{
			name:     "empty closed fence without info string",
			doc:      "Before\n```\n```\nAfter",
			wantMask: []bool{false, true, true, false},
		},
		{
			name:     "longer closing fence closes shorter opening fence",
			doc:      "```\ncode\n````\nafter",
			wantMask: []bool{true, true, true, false},
		},
		{
			name:     "backtick info string containing backtick is paragraph",
			doc:      "```a`b\nplain",
			wantMask: []bool{false, false},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mask := newMarkdownBlockMask(tc.doc)
			if !slices.Equal(mask.CodeLines, tc.wantMask) {
				t.Fatalf("CodeLines = %v, want %v", mask.CodeLines, tc.wantMask)
			}
			if mask.UnclosedFence != tc.unclosed {
				t.Fatalf("UnclosedFence = %v, want %v", mask.UnclosedFence, tc.unclosed)
			}
			if got := scanCodeBlockLinesAST(tc.doc); !slices.Equal(got, tc.wantMask) {
				t.Fatalf("scanCodeBlockLinesAST = %v, want %v", got, tc.wantMask)
			}
		})
	}
}

func TestScanCodeBlockLinesASTIndentedAndLists(t *testing.T) {
	cases := []struct {
		name     string
		doc      string
		wantMask []bool
	}{
		{
			name:     "4-space indented code block after blank line",
			doc:      "Paragraph\n\n    code1\n    code2\n\nAfter",
			wantMask: []bool{false, false, true, true, false, false},
		},
		{
			name:     "tab-indented code block after blank line",
			doc:      "Paragraph\n\n\t#### Scenario: Fake\n\t- **WHEN** ignored\n",
			wantMask: []bool{false, false, true, true, false},
		},
		{
			name:     "indented code block immediately after ATX heading",
			doc:      "### Requirement: Export\n    code line\nAfter",
			wantMask: []bool{false, true, false},
		},
		{
			name:     "4-space indented continuation immediately after paragraph is not code block",
			doc:      "System SHALL export data.\n    #### Scenario: Fake",
			wantMask: []bool{false, false},
		},
		{
			name:     "interior blank line between indented lines stays in code block",
			doc:      "Intro\n\n    line1\n\n    line2\n\nOutro",
			wantMask: []bool{false, false, true, true, true, false, false},
		},
		{
			name:     "list item 4-space continuation is prose while 6-space is code block",
			doc:      "- item\n\n    continuation prose\n\n      indented code in list\n",
			wantMask: []bool{false, false, false, false, true, false},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := scanCodeBlockLinesAST(tc.doc)
			if !slices.Equal(got, tc.wantMask) {
				t.Fatalf("scanCodeBlockLinesAST = %v, want %v", got, tc.wantMask)
			}
		})
	}
}

func TestScanCodeBlockLinesASTCRLFAndUnclosedFences(t *testing.T) {
	lfDoc := "# Capability: demo\n## Requirements\n```md\n### Requirement: Fake\n```\n\n    indented\n\n### Requirement: Real\n"
	crlfDoc := strings.ReplaceAll(lfDoc, "\n", "\r\n")

	lfMask := newMarkdownBlockMask(lfDoc)
	crlfMask := newMarkdownBlockMask(crlfDoc)
	if !slices.Equal(lfMask.CodeLines, crlfMask.CodeLines) {
		t.Fatalf("CRLF CodeLines mismatch: lf=%v crlf=%v", lfMask.CodeLines, crlfMask.CodeLines)
	}
	if lfMask.UnclosedFence != crlfMask.UnclosedFence {
		t.Fatalf("CRLF UnclosedFence mismatch: lf=%v crlf=%v", lfMask.UnclosedFence, crlfMask.UnclosedFence)
	}
	if !slices.Equal(lfMask.Headings, crlfMask.Headings) {
		t.Fatalf("CRLF Headings mismatch: lf=%+v crlf=%+v", lfMask.Headings, crlfMask.Headings)
	}

	unclosedCases := []struct {
		name         string
		doc          string
		wantMask     []bool
		wantHeadings int
	}{
		{
			name:         "unclosed top-level fence extends to EOF",
			doc:          "# Title\n```go\n### Requirement: Fake\nfmt.Println(1)",
			wantMask:     []bool{false, true, true, true},
			wantHeadings: 1,
		},
		{
			name:         "empty unclosed fence at EOF with trailing newline",
			doc:          "text\n```go\n",
			wantMask:     []bool{false, true, true},
			wantHeadings: 0,
		},
		{
			name:         "unclosed fence inside blockquote does not leak past blockquote",
			doc:          "> ```go\n> x := 1\n\n### Requirement: Real",
			wantMask:     []bool{true, true, false, false},
			wantHeadings: 1,
		},
	}

	for _, tc := range unclosedCases {
		t.Run(tc.name, func(t *testing.T) {
			mask := newMarkdownBlockMask(tc.doc)
			if !mask.UnclosedFence {
				t.Fatalf("expected UnclosedFence=true for %q", tc.doc)
			}
			if !slices.Equal(mask.CodeLines, tc.wantMask) {
				t.Fatalf("CodeLines = %v, want %v", mask.CodeLines, tc.wantMask)
			}
			if len(mask.Headings) != tc.wantHeadings {
				t.Fatalf("Headings = %+v, want count %d", mask.Headings, tc.wantHeadings)
			}
		})
	}
}

func TestExtractMarkdownHeadingsAST(t *testing.T) {
	doc := strings.Join([]string{
		"# Top",
		"## Requirements",
		"### Requirement: Export ###",
		"### Requirement:Import",
		"###",
		"```md",
		"### Requirement: Fenced",
		"```",
		"",
		"    ### Requirement: Indented",
		"",
		"Setext Title",
		"============",
		"###### Level 6",
		"####### Not A Heading",
	}, "\n")

	got := extractMarkdownHeadingsAST(doc)
	want := []markdownHeadingAST{
		{Level: 1, Line: 0, Text: "Top"},
		{Level: 2, Line: 1, Text: "Requirements"},
		{Level: 3, Line: 2, Text: "Requirement: Export"},
		{Level: 3, Line: 3, Text: "Requirement:Import"},
		{Level: 3, Line: 4, Text: ""},
		{Level: 1, Line: 11, Text: "Setext Title"},
		{Level: 6, Line: 13, Text: "Level 6"},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("extractMarkdownHeadingsAST = %+v, want %+v", got, want)
	}

	if !isATXHeading("### Requirement: Export") || !isATXHeading("#") || isATXHeading("####### Too Deep") || isATXHeading("#NoSpace") {
		t.Fatal("isATXHeading did not match CommonMark ATX heading rules")
	}
	if ch, n, ok := parseFenceOpen("````md"); !ok || ch != '`' || n != 4 {
		t.Fatalf("parseFenceOpen(````md) = (%q, %d, %v), want (` 4 true)", ch, n, ok)
	}
	if _, _, ok := parseFenceOpen("```a`b"); ok {
		t.Fatal("parseFenceOpen accepted backtick in backtick info string")
	}
	if !isFenceClose("~~~~  ", '~', 3) || isFenceClose("~~", '~', 3) {
		t.Fatal("isFenceClose mismatch")
	}
	if name, ok := parseRequirementHeading("### Requirement:Import"); !ok || name != "Import" {
		t.Fatalf("parseRequirementHeading = (%q, %v), want (Import, true)", name, ok)
	}
}

func TestExtractMarkdownCodeSpansASTAndStrip(t *testing.T) {
	doc := strings.Join([]string{
		"### Requirement: Handle `alpha`",
		"Use ``I SHALL export`` and `` `TODO` `` and ```triple```.",
		"Multi-line `first",
		"second` end.",
		"Unclosed ``literal MUST stay.",
		"```go",
		"ignored := `not inline`",
		"```",
	}, "\n")

	spans := extractMarkdownCodeSpansAST(doc)
	wantTexts := []string{"alpha", "I SHALL export", "`TODO`", "triple", "first\nsecond"}
	if len(spans) != len(wantTexts) {
		t.Fatalf("got %d spans (%+v), want %d", len(spans), spans, len(wantTexts))
	}
	for i, sp := range spans {
		if sp.Text != wantTexts[i] {
			t.Fatalf("span[%d].Text = %q, want %q", i, sp.Text, wantTexts[i])
		}
		raw := doc[sp.Start:sp.Stop]
		if !strings.HasPrefix(raw, "`") || !strings.HasSuffix(raw, "`") {
			t.Fatalf("span[%d] raw %q missing backtick delimiters", i, raw)
		}
	}

	stripCases := []struct {
		name      string
		in        string
		wantHas   string
		wantNoStr string
	}{
		{"single backtick", "The label says `I MUST export` on screen.", "label", "MUST"},
		{"double backticks", "The label says ``I SHALL export`` on screen.", "label", "SHALL"},
		{"nested backtick inside double", "Show `` `MUST` `` literally.", "Show", "MUST"},
		{"multi-line CRLF span", "The label says `I\r\nMUST export` on screen.", "label", "MUST"},
		{"leading spaces still stripped", "    `MUST` prose", "prose", "MUST"},
		{"unclosed backticks kept", "The label says ``MUST export.", "MUST", ""},
	}
	for _, tc := range stripCases {
		t.Run(tc.name, func(t *testing.T) {
			got := stripMarkdownInlineCode(tc.in)
			if tc.wantHas != "" && !strings.Contains(got, tc.wantHas) {
				t.Fatalf("stripMarkdownInlineCode(%q) = %q, missing %q", tc.in, got, tc.wantHas)
			}
			if tc.wantNoStr != "" && strings.Contains(got, tc.wantNoStr) {
				t.Fatalf("stripMarkdownInlineCode(%q) = %q, unexpectedly contains %q", tc.in, got, tc.wantNoStr)
			}
		})
	}
}

func TestMarkdownBlocksASTRapidEquivalence(t *testing.T) {
	runs := 0
	rapid.Check(t, func(rt *rapid.T) {
		runs++
		blockCount := rapid.IntRange(1, 8).Draw(rt, "blockCount")
		var lines []string
		for i := range blockCount {
			kind := rapid.IntRange(0, 4).Draw(rt, fmt.Sprintf("kind_%d", i))
			switch kind {
			case 0:
				lvl := rapid.IntRange(1, 6).Draw(rt, fmt.Sprintf("lvl_%d", i))
				lines = append(lines, strings.Repeat("#", lvl)+fmt.Sprintf(" Heading %d", i))
			case 1:
				lines = append(lines, fmt.Sprintf("System SHALL handle `code_%d` and ``nested_%d``.", i, i), "")
			case 2:
				ch := "`"
				if rapid.Bool().Draw(rt, fmt.Sprintf("tilde_%d", i)) {
					ch = "~"
				}
				flen := rapid.IntRange(3, 5).Draw(rt, fmt.Sprintf("flen_%d", i))
				fence := strings.Repeat(ch, flen)
				lines = append(lines, fence+"md")
				if flen > 3 {
					inner := strings.Repeat(ch, flen-1)
					lines = append(lines, inner, "### Requirement: Fake", inner)
				} else {
					lines = append(lines, "### Requirement: Fake")
				}
				lines = append(lines, fence, "")
			case 3:
				indent := "    "
				if rapid.Bool().Draw(rt, fmt.Sprintf("tab_%d", i)) {
					indent = "\t"
				}
				lines = append(lines, "", indent+"#### Scenario: Fake", indent+"code line", "")
			case 4:
				lines = append(lines, "Paragraph line.", "    continuation line", "")
			}
		}
		if rapid.Bool().Draw(rt, "unclosedTail") {
			lines = append(lines, "```txt", "### Requirement: Unclosed")
		}

		lfDoc := strings.Join(lines, "\n")
		crlfDoc := strings.Join(lines, "\r\n")
		maskLF := newMarkdownBlockMask(lfDoc)
		maskCRLF := newMarkdownBlockMask(crlfDoc)

		if len(maskLF.CodeLines) != len(lines) {
			rt.Fatalf("CodeLines len=%d, want %d", len(maskLF.CodeLines), len(lines))
		}
		if !slices.Equal(maskLF.CodeLines, maskCRLF.CodeLines) || maskLF.UnclosedFence != maskCRLF.UnclosedFence {
			rt.Fatalf("CRLF divergence: lf=(%v,%v) crlf=(%v,%v)", maskLF.CodeLines, maskLF.UnclosedFence, maskCRLF.CodeLines, maskCRLF.UnclosedFence)
		}
		if !slices.Equal(maskLF.Headings, maskCRLF.Headings) || !slices.Equal(maskLF.CodeSpans, maskCRLF.CodeSpans) {
			rt.Fatalf("CRLF AST nodes diverged: headings lf=%+v crlf=%+v", maskLF.Headings, maskCRLF.Headings)
		}

		var scanner markdownBlockScanner
		for idx, raw := range lines {
			inBlock := scanner.step(raw)
			if strings.TrimSpace(raw) != "" && inBlock != maskLF.CodeLines[idx] {
				rt.Fatalf("scanner vs AST mismatch on line %d (%q): scanner=%v ast=%v\ndoc:\n%s", idx, raw, inBlock, maskLF.CodeLines[idx], lfDoc)
			}
		}
		if scanner.inFence != maskLF.UnclosedFence {
			rt.Fatalf("unclosed fence mismatch: scanner=%v ast=%v", scanner.inFence, maskLF.UnclosedFence)
		}
		for _, h := range maskLF.Headings {
			if h.Line < 0 || h.Line >= len(maskLF.CodeLines) || maskLF.CodeLines[h.Line] {
				rt.Fatalf("heading %+v reported on code-block line", h)
			}
		}
	})
	if runs == 0 {
		t.Fatal("expected rapid property check to execute at least one iteration")
	}
}

func FuzzMarkdownBlocksAST(f *testing.F) {
	seeds := []string{
		"",
		"# Title\n```go\ncode\n```\n",
		"````md\n```\n### Requirement: Fake\n```\n````\n",
		"~~~~\n~~~\nTODO\n~~~\n~~~~\n",
		"Paragraph\n\n    indented\n\n    more\n",
		"Paragraph\n    continuation\n",
		"- item\n\n    para\n\n      code\n",
		"> ```go\n> x\n\n### Real\n",
		"# H1\r\n```md\r\n### Fake\r\n```\r\nText `MUST` `` `SHALL` ``\r\n",
		"```unclosed\nline1\n",
		"`` `a` `` `b\nc` ```d``` ``unclosed",
		"\x00\xff```\n`",
	}
	for _, s := range seeds {
		f.Add(s)
	}

	f.Fuzz(func(t *testing.T, body string) {
		mask := newMarkdownBlockMask(body)
		wantLines := strings.Count(body, "\n") + 1
		if len(mask.CodeLines) != wantLines {
			t.Fatalf("len(CodeLines)=%d, want %d", len(mask.CodeLines), wantLines)
		}
		for _, h := range mask.Headings {
			if h.Level < 1 || h.Level > 6 {
				t.Fatalf("invalid heading level %d", h.Level)
			}
			if h.Line < 0 || h.Line >= len(mask.CodeLines) {
				t.Fatalf("heading line %d out of range [0,%d)", h.Line, len(mask.CodeLines))
			}
			if mask.CodeLines[h.Line] {
				t.Fatalf("heading %+v overlaps code block line", h)
			}
		}
		norm := strings.TrimSuffix(strings.ReplaceAll(body, "\r\n", "\n"), "\r")
		prevStop := 0
		for _, sp := range mask.CodeSpans {
			if sp.Start < prevStop || sp.Start >= sp.Stop || sp.Stop > len(norm) {
				t.Fatalf("invalid code span range [%d,%d) after %d for len %d", sp.Start, sp.Stop, prevStop, len(norm))
			}
			prevStop = sp.Stop
		}
		_ = stripMarkdownInlineCode(body)

		var scanner markdownBlockScanner
		for line := range strings.SplitSeq(body, "\n") {
			_ = scanner.step(line)
		}
		if !strings.ContainsRune(body, '\r') {
			crlfMask := newMarkdownBlockMask(strings.ReplaceAll(body, "\n", "\r\n"))
			if !slices.Equal(mask.CodeLines, crlfMask.CodeLines) || mask.UnclosedFence != crlfMask.UnclosedFence {
				t.Fatalf("CRLF mismatch for %q", body)
			}
		}
	})
}
