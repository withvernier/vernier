package rag

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestExtractExcelizeWorkbook(t *testing.T) {
	t.Parallel()

	payload := buildSyntheticXLSX(t)
	if len(payload) == 0 {
		t.Fatal("synthetic xlsx payload must be non-empty")
	}

	// After ADR-0064 cutover, in-process Core no longer bundles excelize/v2 and fails closed
	// unless vrn-plugin-office (BinaryExtractor) is wired into ExtractOptions.
	doc, err := Extract(t.Context(), "report.xlsx", payload, ExtractOptions{})
	if doc != nil {
		t.Fatalf("expected nil doc without BinaryExtractor plugin, got %+v", doc)
	}
	if !errors.Is(err, ErrBinaryExtractorUnavailable) {
		t.Fatalf("expected ErrBinaryExtractorUnavailable, got %v", err)
	}
	if !errors.Is(err, ErrUnsupportedFormat) {
		t.Fatalf("expected ErrUnsupportedFormat wrap for indexer skip parity, got %v", err)
	}

	const want = "# report\n\n## Sheet: Summary\n\n| Rate |  | Active |\n| --- | --- | --- |\n| 0.125 |  | TRUE |\n" +
		"\n## Sheet: Details\n\n| Description |\n| --- |\n| North \\| South |\n"
	plugin := &stubBinaryExtractor{
		exts: map[string]bool{".xlsx": true},
		doc:  finalizeDoc("report", want),
	}
	doc, err = Extract(t.Context(), "report.xlsx", payload, ExtractOptions{BinaryExtractor: plugin})
	if err != nil {
		t.Fatal(err)
	}
	if plugin.calls != 1 {
		t.Fatalf("plugin calls = %d, want 1", plugin.calls)
	}
	if plugin.lastRel != "report.xlsx" {
		t.Fatalf("plugin lastRel = %q, want report.xlsx", plugin.lastRel)
	}
	if doc.Title != "report" {
		t.Fatalf("Title = %q, want report", doc.Title)
	}
	if doc.Markdown != want {
		t.Fatalf("Markdown = %q, want %q", doc.Markdown, want)
	}
	if len(doc.TOC) != 3 {
		t.Fatalf("TOC len = %d, want 3", len(doc.TOC))
	}
	if !strings.Contains(doc.Markdown, "North \\| South") {
		t.Errorf("escaped pipe cell missing from Markdown: %q", doc.Markdown)
	}
}

type boundedOfficePluginStub struct {
	limit int64
	doc   *ExtractedDoc
}

func (s *boundedOfficePluginStub) SupportsExt(ext string) bool { return IsBinaryExt(ext) }

func (s *boundedOfficePluginStub) ExtractBinary(_ context.Context, _ string, data []byte, opts ExtractOptions) (*ExtractedDoc, error) {
	maxBytes := opts.MaxOfficeEntryBytes
	if maxBytes <= 0 {
		maxBytes = s.limit
	}
	if maxBytes > 0 && int64(len(data)) > maxBytes {
		return nil, ErrOfficeEntryTooLarge
	}
	return s.doc, nil
}

func TestExtractExcelizeBoundsConsumedParts(t *testing.T) {
	t.Parallel()
	const sheet = `<worksheet><sheetData><row><c r="C4"><v>7</v></c><c r="A4"><v>3</v></c><c r="E4"/></row></sheetData></worksheet>`
	data := buildZipArchive(t, map[string]string{
		"xl/worksheets/sheet1.xml": sheet,
		"xl/media/unused.bin":      strings.Repeat("x", len(sheet)*2),
	})
	if doc, err := Extract(t.Context(), "report.xlsx", data, ExtractOptions{}); doc != nil || !errors.Is(err, ErrBinaryExtractorUnavailable) {
		t.Fatalf("default extractor without plugin: got %v, %v, want ErrBinaryExtractorUnavailable", doc, err)
	}

	const want = "# report\n\n## Sheet: Sheet1\n\n| 3 |  | 7 |  |  |\n| --- | --- | --- | --- | --- |\n"
	plugin := &boundedOfficePluginStub{doc: finalizeDoc("report", want)}
	doc, err := Extract(t.Context(), "report.xlsx", data, ExtractOptions{
		BinaryExtractor:     plugin,
		MaxOfficeEntryBytes: int64(len(data)),
	})
	if err != nil {
		t.Fatal(err)
	}
	if doc.Markdown != want {
		t.Fatalf("Markdown = %q, want %q", doc.Markdown, want)
	}
	doc, err = Extract(t.Context(), "report.xlsx", data, ExtractOptions{
		BinaryExtractor:     plugin,
		MaxOfficeEntryBytes: int64(len(data) - 1),
	})
	if doc != nil || !errors.Is(err, ErrOfficeEntryTooLarge) {
		t.Fatalf("over limit by one byte: got %v, %v, want ErrOfficeEntryTooLarge", doc, err)
	}
}
