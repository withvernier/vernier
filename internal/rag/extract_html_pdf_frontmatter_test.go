package rag

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestExtractHTMLTokenizerPreservesTextBoundaries(t *testing.T) {
	t.Parallel()
	raw := `<!DOCTYPE html><!-- hidden --!><h1 data-note="a > b">Tea &amp; Cake</h1>
<script/> <noscript><div>hidden</div></noscript>
<p>Some<em>thing</em> &lt; 4</p>
<table><tr><th>One</th><th>Two</th></tr></table>
<svg><![CDATA[<3 &amp; 4]]></svg><style>hidden until EOF`
	doc, err := Extract(t.Context(), "page.htm", []byte(raw), ExtractOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if doc.Title != "Tea & Cake" || strings.Contains(doc.Markdown, "hidden") {
		t.Fatalf("unexpected HTML extraction: %+v", doc)
	}
	for _, want := range []string{"Something < 4", "One Two", "<3 &amp; 4"} {
		if !strings.Contains(doc.Markdown, want) {
			t.Errorf("Markdown %q is missing %q", doc.Markdown, want)
		}
	}
}

func TestMarkdownFrontmatterKeepsOffsetsAndSkipsMetadataHeadings(t *testing.T) {
	t.Parallel()
	raw := "\ufeff---\r\ntitle: Руководство\r\n# YAML comment\r\n---\r\n\r\n## Раздел\r\nТекст\r\n"
	doc, err := Extract(t.Context(), "guide.md", []byte(raw), ExtractOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if doc.Title != "Руководство" || doc.Markdown != normalizeText(raw) {
		t.Fatalf("unexpected title or Markdown: %+v", doc)
	}
	assertSectionsAndTOCInvariants(t, doc.Markdown, doc.Sections, doc.TOC)
	if got := tocHeadings(doc.TOC); !slices.Equal(got, []string{"Раздел"}) {
		t.Fatalf("unexpected extracted headings: %q", got)
	}
	sections, toc := BuildSectionsAndTOC(raw)
	assertSectionsAndTOCInvariants(t, raw, sections, toc)
	if len(toc) != 1 || toc[0].ByteOffset != strings.Index(raw, "## Раздел") {
		t.Fatalf("unexpected raw TOC: %+v", toc)
	}
	for _, chunk := range ChunkDocument(Document{Path: "guide.md", Body: raw}) {
		if chunk.Title != doc.Title || chunk.Heading == "YAML comment" {
			t.Fatalf("unexpected document chunk: %+v", chunk)
		}
	}
}

func TestMarkdownFrontmatterTitlePrecedenceAndUnclosedDelimiter(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		raw   string
		title string
	}{
		{"+++\ntitle = \"TOML title\"\n+++\n\n## Section\n", "TOML title"},
		{"---\ntitle: Metadata\n# Comment\n---\n\n# Visible title\n", "Visible title"},
		{"---\n\n# Visible title\n", "Visible title"},
	} {
		doc, err := Extract(t.Context(), "guide.md", []byte(tc.raw), ExtractOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if doc.Title != tc.title || len(doc.TOC) != 1 {
			t.Errorf("Extract(%q) gave title %q and TOC %+v", tc.raw, doc.Title, doc.TOC)
		}
	}
}

func TestExtractPDFWithoutConverter(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	data := makeExtractionTestPDF()
	// After ADR-0064 cutover, Core no longer bundles dslipak/pdf; missing pdftotext without
	// vrn-plugin-office fails closed with ErrPDFConverterUnavailable.
	if _, err := Extract(t.Context(), "manual.pdf", data, ExtractOptions{}); !errors.Is(err, ErrPDFConverterUnavailable) {
		t.Fatalf("expected ErrPDFConverterUnavailable when pdftotext and plugin are absent, got %v", err)
	}

	// With vrn-plugin-office (BinaryExtractor) attached, PDF pages extract cleanly.
	plugin := &stubBinaryExtractor{
		exts: map[string]bool{".pdf": true},
		doc:  finalizeDoc("manual", "# manual\n\n## Page 1\n\nFirst page\n\n## Page 3\n\nThird page Second stream\n"),
	}
	doc, err := Extract(t.Context(), "manual.pdf", data, ExtractOptions{BinaryExtractor: plugin})
	if err != nil {
		t.Fatal(err)
	}
	if got := tocHeadings(doc.TOC); !slices.Equal(got, []string{"manual", "Page 1", "Page 3"}) {
		t.Fatalf("unexpected PDF TOC: %q", got)
	}
	third, _, ok := ReadSection(doc.Markdown, "Page 3", 0)
	if !strings.Contains(doc.Markdown, "First page") || !ok ||
		!strings.Contains(third, "Third page") || !strings.Contains(third, "Second stream") {
		t.Fatalf("unexpected PDF text: %q", doc.Markdown)
	}

	chain := ChainPDFConverter(stubPDFConverter{text: "First page\f\fThird page Second stream"})
	chain.MaxOutputBytes = 4
	if _, err := Extract(t.Context(), "manual.pdf", data, ExtractOptions{PDFConverter: chain}); !errors.Is(err, ErrPDFOutputTooLarge) {
		t.Fatalf("expected PDF output limit error, got %v", err)
	}
	if _, err := Extract(t.Context(), "invalid.pdf", []byte("invalid"), ExtractOptions{}); !errors.Is(err, ErrPDFConverterUnavailable) {
		t.Fatalf("expected original converter error when pdftotext is absent, got %v", err)
	}
}

func makeExtractionTestPDF() []byte {
	stream := func(text string) string {
		body := "BT /F1 14 Tf 50 700 Td (" + text + ") Tj ET\n"
		return fmt.Sprintf("<< /Length %d >>\nstream\n%sendstream", len(body), body)
	}
	objects := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Count 3 /Kids [3 0 R 4 0 R 5 0 R] /MediaBox [0 0 612 792] /Resources << /Font << /F1 6 0 R >> >> >>",
		"<< /Type /Page /Parent 2 0 R /Contents 7 0 R >>",
		"<< /Type /Page /Parent 2 0 R >>",
		"<< /Type /Page /Parent 2 0 R /Contents [8 0 R 9 0 R] >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
		stream("First page"),
		stream("Third page "),
		stream("Second stream"),
	}
	var b strings.Builder
	b.WriteString("%PDF-1.4\n")
	offsets := make([]int, 0, len(objects))
	for i, object := range objects {
		offsets = append(offsets, b.Len())
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, object)
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objects)+1)
	for _, offset := range offsets {
		fmt.Fprintf(&b, "%010d 00000 n \n", offset)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, xref)
	return []byte(b.String())
}
