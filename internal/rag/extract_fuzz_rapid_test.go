package rag

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"pgregory.net/rapid"
)

type testFailer interface {
	Helper()
	Fatalf(format string, args ...any)
}

func assertSectionsAndTOCInvariants(t testFailer, md string, sections []Section, toc []TOCEntry) {
	t.Helper()
	prevSecEnd := 0
	for i, s := range sections {
		if s.ByteOffset < 0 || s.ByteLen <= 0 || s.ByteOffset+s.ByteLen > len(md) {
			t.Fatalf("section[%d] out of bounds: offset=%d len=%d total=%d", i, s.ByteOffset, s.ByteLen, len(md))
		}
		if i > 0 && s.ByteOffset < prevSecEnd {
			t.Fatalf("section[%d] overlaps previous: offset=%d prevEnd=%d", i, s.ByteOffset, prevSecEnd)
		}
		want := strings.TrimSpace(md[s.ByteOffset : s.ByteOffset+s.ByteLen])
		if s.Content != want {
			t.Fatalf("section[%d] content mismatch: got=%q want=%q", i, s.Content, want)
		}
		prevSecEnd = s.ByteOffset + s.ByteLen
	}

	prevTOCOffset := -1
	for i, e := range toc {
		if e.Level < 1 || e.Level > 6 {
			t.Fatalf("toc[%d] invalid level %d", i, e.Level)
		}
		if e.Heading == "" || e.SectionPath == "" {
			t.Fatalf("toc[%d] empty heading/path: %+v", i, e)
		}
		if e.ByteOffset < 0 || e.ByteLen <= 0 || e.ByteOffset+e.ByteLen > len(md) {
			t.Fatalf("toc[%d] out of bounds: offset=%d len=%d total=%d", i, e.ByteOffset, e.ByteLen, len(md))
		}
		if e.ByteOffset <= prevTOCOffset {
			t.Fatalf("toc[%d] non-monotonic offset: got=%d prev=%d", i, e.ByteOffset, prevTOCOffset)
		}
		prevTOCOffset = e.ByteOffset
	}
}

func assertChunkInvariants(t testFailer, md string, chunks []Chunk) {
	t.Helper()
	prevOffset := 0
	for i, c := range chunks {
		if c.Index != i {
			t.Fatalf("chunk[%d] index=%d", i, c.Index)
		}
		if c.ByteOffset < 0 || c.ByteLen <= 0 || c.ByteOffset+c.ByteLen > len(md) {
			t.Fatalf("chunk[%d] out of bounds: offset=%d len=%d total=%d", i, c.ByteOffset, c.ByteLen, len(md))
		}
		if i > 0 && c.ByteOffset < prevOffset {
			t.Fatalf("chunk[%d] non-monotonic offset: got=%d prev=%d", i, c.ByteOffset, prevOffset)
		}
		if c.Content == "" {
			t.Fatalf("chunk[%d] has empty content", i)
		}
		if c.RuneCount != utf8.RuneCountInString(c.Content) {
			t.Fatalf("chunk[%d] rune_count=%d want=%d", i, c.RuneCount, utf8.RuneCountInString(c.Content))
		}
		if !strings.HasSuffix(c.EmbedText, c.Content) {
			t.Fatalf("chunk[%d] embed_text missing content suffix", i)
		}
		prevOffset = c.ByteOffset
	}
}

func FuzzMarkdownExtractAndChunk(f *testing.F) {
	seeds := []struct {
		raw     string
		target  int
		overlap int
	}{
		{"", 120, 20},
		{"\ufeff# Заголовок\r\n\r\n## Раздел 1\r\nТекст с кириллицей и UTF-8.\r\n", 80, 15},
		{"# Root\n````md\n```go\n# Fake Inside Fence\n```\n````\n## Real\nBody\n", 100, 10},
		{"# Root\n~~~\n## Hidden\n~~~\n<!--\n# Comment Heading\n-->\n## Visible\nText\n", 90, 20},
		{"# Table Doc\n| col1 | col2 |\n| --- | --- |\n| a\\|b | c |\n| d | e |\n", 45, 5},
		{"\ufeffname,desc,val\r\n\"a,b\",\"line1\r\nline2\",42\r\n\"x|y\",z,99\r\n", 64, 8},
		{"    ## Indented 4 spaces\n\t## Indented tab\n   ### 3 spaces\n", 60, 10},
		{"# A\r## B\r### C\r#### D\r##### E\r###### F\rbody", 32, -1},
		{"\xef\xbb\xbf# BOM\n<!-- inline --> ## After\n`<!--` # NotComment\n", 50, 50},
		{"\xff\xfe# InvalidUTF8\nbody\x00null", 40, 0},
	}
	for _, s := range seeds {
		f.Add(s.raw, s.target, s.overlap)
	}

	f.Fuzz(func(t *testing.T, raw string, target, overlap int) {
		if len(raw) > 16<<10 {
			return
		}
		if target > 2048 {
			target = target%2048 + 1
		}
		if target < -16 {
			target = -1
		}
		if overlap > 512 {
			overlap = overlap % 512
		}
		if overlap < -16 {
			overlap = -1
		}

		md := normalizeText(raw)
		sections, toc := BuildSectionsAndTOC(md)
		assertSectionsAndTOCInvariants(t, md, sections, toc)

		chunks := ChunkMarkdown(raw, ChunkOptions{
			SourceKey:      "fuzz",
			AuthorityLabel: "test",
			RelPath:        "docs/fuzz.md",
			TargetRunes:    target,
			OverlapRunes:   overlap,
		})
		assertChunkInvariants(t, md, chunks)

		ctx := context.Background()
		for _, name := range []string{"doc.md", "table.csv", "spec.yaml", "data.json", "page.html"} {
			doc, err := Extract(ctx, name, []byte(raw), ExtractOptions{})
			if err != nil || doc == nil {
				t.Fatalf("Extract(%q) failed: doc=%v err=%v", name, doc, err)
			}
			assertSectionsAndTOCInvariants(t, doc.Markdown, doc.Sections, doc.TOC)
		}

		docChunks := ChunkDocument(Document{Path: "docs/fuzz.md", Body: raw})
		for i, c := range docChunks {
			if c.ChunkIndex != i {
				t.Fatalf("docChunk[%d] index=%d", i, c.ChunkIndex)
			}
			if c.Body == "" || c.ContentSHA256 == "" {
				t.Fatalf("docChunk[%d] empty body or hash: %+v", i, c)
			}
		}
	})
}

func genSafeHeadingTitle(t *rapid.T, label string) string {
	return rapid.StringMatching(`[A-Za-z0-9][A-Za-z0-9 _-]{0,20}[A-Za-z0-9]`).Draw(t, label)
}

func genProseLine(t *rapid.T, label string) string {
	return rapid.StringMatching(`[A-Za-z0-9,.;: ]{1,40}`).Draw(t, label)
}

func TestRagRapidByteSpansMonotonicAndBounded(t *testing.T) {
	t.Parallel()
	runs := 0
	rapid.Check(t, func(rt *rapid.T) {
		runs++
		nBlocks := rapid.IntRange(1, 10).Draw(rt, "nBlocks")
		var b strings.Builder
		for i := range nBlocks {
			kind := rapid.IntRange(0, 4).Draw(rt, fmt.Sprintf("kind%d", i))
			switch kind {
			case 0:
				lvl := rapid.IntRange(1, 6).Draw(rt, fmt.Sprintf("lvl%d", i))
				title := genSafeHeadingTitle(rt, fmt.Sprintf("h%d", i))
				b.WriteString(strings.Repeat("#", lvl) + " " + title + "\n")
			case 1:
				b.WriteString("````md\n```go\n# Decoy Inside Fence\n```\n````\n")
			case 2:
				b.WriteString("<!--\n## Hidden Comment Heading\n-->\n")
			case 3:
				b.WriteString("| k | v |\n| --- | --- |\n| a | b |\n")
			default:
				b.WriteString(genProseLine(rt, fmt.Sprintf("p%d", i)) + "\n")
			}
			b.WriteByte('\n')
		}

		raw := b.String()
		md := normalizeText(raw)
		sections, toc := BuildSectionsAndTOC(md)
		assertSectionsAndTOCInvariants(rt, md, sections, toc)

		target := rapid.IntRange(20, 400).Draw(rt, "target")
		overlap := rapid.IntRange(-5, 80).Draw(rt, "overlap")
		chunks := ChunkMarkdown(raw, ChunkOptions{
			SourceKey:      "repo",
			AuthorityLabel: "confirmed",
			RelPath:        "docs/spec.md",
			TargetRunes:    target,
			OverlapRunes:   overlap,
		})
		assertChunkInvariants(rt, md, chunks)
	})
	if runs == 0 {
		t.Fatal("expected rapid checks to execute")
	}
}

func TestRagRapidNoNonEmptyHeadingLost(t *testing.T) {
	t.Parallel()
	runs := 0
	rapid.Check(t, func(rt *rapid.T) {
		runs++
		nHeadings := rapid.IntRange(1, 8).Draw(rt, "nHeadings")
		var b strings.Builder
		wantHeadings := make([]string, 0, nHeadings)
		wantChunkHeadings := make([]string, 0, nHeadings)

		for i := range nHeadings {
			lvl := rapid.IntRange(1, 6).Draw(rt, fmt.Sprintf("lvl%d", i))
			title := fmt.Sprintf("Sec%d %s", i, genSafeHeadingTitle(rt, fmt.Sprintf("t%d", i)))
			wantHeadings = append(wantHeadings, title)
			if lvl <= 3 {
				wantChunkHeadings = append(wantChunkHeadings, title)
			}
			b.WriteString(strings.Repeat("#", lvl) + " " + title + "\n")
			b.WriteString(genProseLine(rt, fmt.Sprintf("body%d", i)) + "\n")
			if rapid.Bool().Draw(rt, fmt.Sprintf("fence%d", i)) {
				b.WriteString("~~~\n# FakeInFence\n~~~\n")
			}
			if rapid.Bool().Draw(rt, fmt.Sprintf("comment%d", i)) {
				b.WriteString("<!-- ## FakeInComment -->\n")
			}
			b.WriteByte('\n')
		}

		raw := b.String()
		doc, err := Extract(context.Background(), "spec.md", []byte(raw), ExtractOptions{})
		if err != nil {
			rt.Fatalf("Extract failed: %v", err)
		}
		gotHeadings := make([]string, len(doc.TOC))
		for i, entry := range doc.TOC {
			gotHeadings[i] = entry.Heading
		}
		if !slices.Equal(gotHeadings, wantHeadings) {
			rt.Fatalf("TOC headings mismatch:\ngot:  %q\nwant: %q", gotHeadings, wantHeadings)
		}
		if len(doc.Sections) < len(wantHeadings) {
			rt.Fatalf("sections=%d < headings=%d", len(doc.Sections), len(wantHeadings))
		}

		chunks := ChunkMarkdown(raw, ChunkOptions{RelPath: "spec.md", TargetRunes: 180})
		for _, want := range wantChunkHeadings {
			found := false
			for _, c := range chunks {
				if c.Heading == want || strings.Contains(c.Content, want) {
					found = true
					break
				}
			}
			if !found {
				rt.Fatalf("H1..H3 heading %q lost in chunks", want)
			}
		}
	})
	if runs == 0 {
		t.Fatal("expected rapid checks to execute")
	}
}

func TestRagRapidCRLFAndBOMStability(t *testing.T) {
	t.Parallel()
	runs := 0
	rapid.Check(t, func(rt *rapid.T) {
		runs++
		nSec := rapid.IntRange(1, 5).Draw(rt, "nSec")
		var mdBuf strings.Builder
		for i := range nSec {
			lvl := rapid.IntRange(1, 4).Draw(rt, fmt.Sprintf("lvl%d", i))
			title := genSafeHeadingTitle(rt, fmt.Sprintf("title%d", i))
			body := genProseLine(rt, fmt.Sprintf("line%d", i))
			fmt.Fprintf(&mdBuf, "%s %s\n\n%s\n\n", strings.Repeat("#", lvl), title, body)
		}
		lfMD := mdBuf.String()
		crlfBOMMD := "\ufeff" + strings.ReplaceAll(lfMD, "\n", "\r\n")

		ctx := context.Background()
		docLF, err := Extract(ctx, "guide.md", []byte(lfMD), ExtractOptions{})
		if err != nil {
			rt.Fatalf("Extract LF: %v", err)
		}
		docCRLF, err := Extract(ctx, "guide.md", []byte(crlfBOMMD), ExtractOptions{})
		if err != nil {
			rt.Fatalf("Extract CRLF+BOM: %v", err)
		}
		if docLF.Title != docCRLF.Title || docLF.Markdown != docCRLF.Markdown ||
			!slices.Equal(docLF.Sections, docCRLF.Sections) || !slices.Equal(docLF.TOC, docCRLF.TOC) {
			rt.Fatalf("Markdown Extract diverged on CRLF+BOM:\nLF:   %+v\nCRLF: %+v", docLF, docCRLF)
		}

		opts := ChunkOptions{SourceKey: "s", AuthorityLabel: "a", RelPath: "guide.md", TargetRunes: 90, OverlapRunes: 10}
		if !slices.Equal(ChunkMarkdown(lfMD, opts), ChunkMarkdown(crlfBOMMD, opts)) {
			rt.Fatalf("ChunkMarkdown diverged on CRLF+BOM")
		}

		dcLF := ChunkDocument(Document{Path: "docs/guide.md", Body: lfMD})
		dcCRLF := ChunkDocument(Document{Path: "docs/guide.md", Body: crlfBOMMD})
		if !slices.Equal(dcLF, dcCRLF) {
			rt.Fatalf("ChunkDocument diverged on CRLF+BOM")
		}

		nRows := rapid.IntRange(1, 5).Draw(rt, "nRows")
		var csvBuf strings.Builder
		csvBuf.WriteString("colA,colB\n")
		for i := range nRows {
			c1 := rapid.StringMatching(`[A-Za-z0-9]{1,8}`).Draw(rt, fmt.Sprintf("c1_%d", i))
			c2 := rapid.StringMatching(`[A-Za-z0-9]{1,8}`).Draw(rt, fmt.Sprintf("c2_%d", i))
			fmt.Fprintf(&csvBuf, "%s,%s\n", c1, c2)
		}
		lfCSV := csvBuf.String()
		crlfBOMCSV := "\ufeff" + strings.ReplaceAll(lfCSV, "\n", "\r\n")
		csvDocLF, err := Extract(ctx, "data.csv", []byte(lfCSV), ExtractOptions{})
		if err != nil {
			rt.Fatalf("Extract CSV LF: %v", err)
		}
		csvDocCRLF, err := Extract(ctx, "data.csv", []byte(crlfBOMCSV), ExtractOptions{})
		if err != nil {
			rt.Fatalf("Extract CSV CRLF+BOM: %v", err)
		}
		if csvDocLF.Markdown != csvDocCRLF.Markdown || !slices.Equal(csvDocLF.Sections, csvDocCRLF.Sections) {
			rt.Fatalf("CSV Extract diverged on CRLF+BOM")
		}
	})
	if runs == 0 {
		t.Fatal("expected rapid checks to execute")
	}
}
