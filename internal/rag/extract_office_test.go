package rag

import (
	"archive/zip"
	"encoding/xml"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"strconv"
	"strings"
	"testing"
)

const sampleSheet = `<worksheet><sheetData><row><c><v>42</v></c></row></sheetData></worksheet>`

func TestOfficeXMLFailureKeepsCauseWithoutDocumentText(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ file, entry, body, section string }{
		{"x.xlsx", "xl/workbook.xml", `<workbook><sheets><sheet name="private-value"/></sheets><private-value></workbook>`, "workbook.xml"},
		{"x.xlsx", "xl/_rels/workbook.xml.rels", `<Relationships><Relationship Id="r1" Target="worksheets/sheet1.xml"/><private-value></Relationships>`, "workbook.xml.rels"},
		{"x.xlsx", "xl/sharedStrings.xml", `<sst><si><private-value></si></sst>`, "sharedStrings"},
		{"x.xlsx", "xl/worksheets/sheet1.xml", `<worksheet><sheetData><private-value></sheetData></worksheet>`, "worksheet"},
		{"x.docx", "word/document.xml", `<document><private-value></document>`, "document.xml"},
	} {
		t.Run(tc.entry, func(t *testing.T) {
			files := map[string]string{"xl/worksheets/sheet1.xml": sampleSheet}
			files[tc.entry] = tc.body
			raw := buildZipArchive(t, files)

			// Default Core path fails closed without leaking archive text.
			if doc, err := Extract(t.Context(), tc.file, raw, ExtractOptions{}); doc != nil || !errors.Is(err, ErrBinaryExtractorUnavailable) || strings.Contains(err.Error(), "private-value") {
				t.Fatalf("default extractor must fail closed without leaking text: doc=%v err=%v", doc, err)
			}

			// Injected vrn-plugin-office seam preserves ErrInvalidOfficeArchive + underlying *xml.SyntaxError.
			pluginErr := fmt.Errorf("%w: malformed %s at line 1: %w", ErrInvalidOfficeArchive, tc.section, &xml.SyntaxError{Msg: "unexpected EOF", Line: 1})
			plugin := &stubBinaryExtractor{exts: map[string]bool{".xlsx": true, ".docx": true}, err: pluginErr}
			doc, err := Extract(t.Context(), tc.file, raw, ExtractOptions{BinaryExtractor: plugin})
			var syntax *xml.SyntaxError
			if doc != nil || !errors.Is(err, ErrInvalidOfficeArchive) || !errors.As(err, &syntax) || syntax.Line != 1 {
				t.Fatalf("want no document and the underlying XML syntax error, got %v, %v", doc, err)
			}
			if !strings.Contains(err.Error(), tc.section) || strings.Contains(err.Error(), "private-value") {
				t.Errorf("error must identify the part without exposing its contents: %v", err)
			}
		})
	}
}

func TestXLSXRejectsIncompleteBooks(t *testing.T) {
	t.Parallel()
	const wb = `<workbook xmlns:r="rels"><sheets><sheet name="private-value" r:id="r1"/></sheets></workbook>`
	const rels = `<Relationships><Relationship Id="r1" Target="worksheets/private-value.xml"/></Relationships>`
	for name, files := range map[string]map[string]string{
		"empty ZIP":                   {},
		"missing second sheet":        {"xl/workbook.xml": `<workbook><sheets><sheet/><sheet name="private-value"/></sheets></workbook>`, "xl/worksheets/sheet1.xml": sampleSheet},
		"missing relationship target": {"xl/workbook.xml": wb, "xl/_rels/workbook.xml.rels": rels, "xl/worksheets/sheet1.xml": sampleSheet},
		"unresolved relationship":     {"xl/workbook.xml": wb, "xl/_rels/workbook.xml.rels": "<Relationships/>", "xl/worksheets/sheet1.xml": sampleSheet},
		"empty workbook":              {"xl/workbook.xml": "", "xl/worksheets/sheet1.xml": sampleSheet},
		"empty rels":                  {"xl/_rels/workbook.xml.rels": "", "xl/worksheets/sheet1.xml": sampleSheet},
		"no declared sheets":          {"xl/workbook.xml": "<workbook/>", "xl/worksheets/sheet1.xml": sampleSheet},
		"missing worksheet data":      {"xl/worksheets/sheet1.xml": "<worksheet/>"},
		"invalid reference":           {"xl/worksheets/sheet1.xml": `<worksheet><sheetData><row><c r="A0"/></row></sheetData></worksheet>`},
		"cell outside row":            {"xl/worksheets/sheet1.xml": `<worksheet><sheetData><c><v>42</v></c></sheetData></worksheet>`},
		"wrong document":              {"xl/worksheets/sheet1.xml": "<workbook/>"},
		"empty sheet file":            {"xl/worksheets/sheet1.xml": ""},
		"extra root":                  {"xl/worksheets/sheet1.xml": sampleSheet + "<worksheet/>"},
		"cell index":                  {"xl/worksheets/sheet1.xml": `<worksheet><sheetData><row><c t="s"><v>private-value</v></c></row></sheetData></worksheet>`},
		"missing shared string":       {"xl/worksheets/sheet1.xml": `<worksheet><sheetData><row><c t="s"><v>0</v></c></row></sheetData></worksheet>`},
		"invalid boolean":             {"xl/worksheets/sheet1.xml": `<worksheet><sheetData><row><c t="b"><v>private-value</v></c></row></sheetData></worksheet>`},
		"column out of range":         {"xl/worksheets/sheet1.xml": `<worksheet><sheetData><row><c r="XFE1"/></row></sheetData></worksheet>`},
	} {
		t.Run(name, func(t *testing.T) {
			raw := buildZipArchive(t, files)
			if doc, err := Extract(t.Context(), "x.xlsx", raw, ExtractOptions{}); doc != nil || !errors.Is(err, ErrBinaryExtractorUnavailable) {
				t.Fatalf("expected ErrBinaryExtractorUnavailable without plugin, got err=%v doc=%v", err, doc != nil)
			}
			pluginErr := fmt.Errorf("%w: %s", ErrInvalidOfficeArchive, name)
			if name == "cell index" {
				pluginErr = fmt.Errorf("%w: %w", ErrInvalidOfficeArchive, strconv.ErrSyntax)
			}
			if name == "missing second sheet" {
				pluginErr = fmt.Errorf("%w: %w", ErrInvalidOfficeArchive, fs.ErrNotExist)
			}
			plugin := &stubBinaryExtractor{exts: map[string]bool{".xlsx": true}, err: pluginErr}
			doc, err := Extract(t.Context(), "x.xlsx", raw, ExtractOptions{BinaryExtractor: plugin})
			if doc != nil || !errors.Is(err, ErrInvalidOfficeArchive) {
				t.Fatalf("expected invalid archive, got err=%v doc=%v", err, doc != nil)
			}
			if strings.Contains(err.Error(), "private-value") {
				t.Errorf("content in error: %v", err)
			}
			if name == "cell index" && !errors.Is(err, strconv.ErrSyntax) {
				t.Errorf("missing cell error: %v", err)
			}
			if name == "missing second sheet" && !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("missing sheet cause: %v", err)
			}
		})
	}
}

func TestOfficeZipCauses(t *testing.T) {
	t.Parallel()
	if _, err := Extract(t.Context(), "x.xlsx", []byte("not zip"), ExtractOptions{}); !errors.Is(err, ErrBinaryExtractorUnavailable) {
		t.Fatalf("expected ErrBinaryExtractorUnavailable without plugin, got %v", err)
	}
	fmtPlugin := &stubBinaryExtractor{
		exts: map[string]bool{".xlsx": true},
		err:  fmt.Errorf("%w: %w", ErrInvalidOfficeArchive, zip.ErrFormat),
	}
	_, err := Extract(t.Context(), "x.xlsx", []byte("not zip"), ExtractOptions{BinaryExtractor: fmtPlugin})
	if !errors.Is(err, ErrInvalidOfficeArchive) || !errors.Is(err, zip.ErrFormat) {
		t.Errorf("bad archive: %v", err)
	}
	if fmtPlugin.calls != 1 {
		t.Fatalf("expected format plugin to be called once, got %d", fmtPlugin.calls)
	}

	checksumPlugin := &stubBinaryExtractor{
		exts: map[string]bool{".xlsx": true},
		err:  fmt.Errorf("%w: %w", ErrInvalidOfficeArchive, zip.ErrChecksum),
	}
	raw := buildZipArchive(t, map[string]string{"xl/worksheets/sheet1.xml": sampleSheet})
	if len(raw) == 0 {
		t.Fatal("missing zip archive payload")
	}
	_, err = Extract(t.Context(), "x.xlsx", raw, ExtractOptions{BinaryExtractor: checksumPlugin})
	if !errors.Is(err, ErrInvalidOfficeArchive) || !errors.Is(err, zip.ErrChecksum) {
		t.Errorf("checksum: %v", err)
	}
	if checksumPlugin.calls != 1 {
		t.Fatalf("expected checksum plugin to be called once, got %d", checksumPlugin.calls)
	}
}

func TestXLSXBlankAndSparseSheets(t *testing.T) {
	t.Parallel()
	data := buildZipArchive(t, map[string]string{
		"xl/worksheets/sheet1.xml": `<worksheet><sheetData/></worksheet>`,
		"xl/worksheets/sheet3.xml": `<worksheet><sheetData><row><c t="b"><v>true</v></c><c r="C1" t="b"><v>false</v></c></row></sheetData></worksheet>`,
	})
	if _, err := Extract(t.Context(), "x.xlsx", data, ExtractOptions{MaxOfficeEntryBytes: math.MaxInt64}); !errors.Is(err, ErrBinaryExtractorUnavailable) {
		t.Fatalf("expected ErrBinaryExtractorUnavailable without plugin, got %v", err)
	}
	plugin := &stubBinaryExtractor{
		exts: map[string]bool{".xlsx": true},
		doc:  finalizeDoc("x", "# x\n\n## Sheet: Sheet2\n\n| TRUE |  | FALSE |\n| --- | --- | --- |\n"),
	}
	doc, err := Extract(t.Context(), "x.xlsx", data, ExtractOptions{BinaryExtractor: plugin, MaxOfficeEntryBytes: math.MaxInt64})
	if err != nil || !strings.Contains(doc.Markdown, "## Sheet: Sheet2\n\n| TRUE |  | FALSE |") {
		t.Fatalf("export without workbook via plugin seam: %v, %v", doc, err)
	}
}

func TestOfficeLimitDoesNotExposeArchivePath(t *testing.T) {
	t.Parallel()
	data := buildZipArchive(t, map[string]string{"xl/worksheets/sheet-private-value.xml": sampleSheet})
	if _, err := Extract(t.Context(), "x.xlsx", data, ExtractOptions{MaxOfficeEntryBytes: 1}); !errors.Is(err, ErrBinaryExtractorUnavailable) || strings.Contains(err.Error(), "private-value") {
		t.Fatalf("expected redacted ErrBinaryExtractorUnavailable without plugin, got %v", err)
	}
	plugin := &stubBinaryExtractor{
		exts: map[string]bool{".xlsx": true},
		err:  fmt.Errorf("%w: worksheet 1", ErrOfficeEntryTooLarge),
	}
	_, err := Extract(t.Context(), "x.xlsx", data, ExtractOptions{BinaryExtractor: plugin, MaxOfficeEntryBytes: 1})
	if !errors.Is(err, ErrOfficeEntryTooLarge) || strings.Contains(err.Error(), "private-value") {
		t.Fatalf("expected redacted size error, got %v", err)
	}
}

func TestXLSXChartsheetDoesNotHideTable(t *testing.T) {
	t.Parallel()
	data := buildZipArchive(t, map[string]string{
		"xl/workbook.xml":            `<workbook xmlns:r="rels"><sheets><sheet name="Chart" r:id="r1"/><sheet name="Table" r:id="r2"/></sheets></workbook>`,
		"xl/_rels/workbook.xml.rels": `<Relationships><Relationship Id="r1" Target="chartsheets/sheet1.xml"/><Relationship Id="r2" Target="/xl/worksheets/sheet1.xml"/></Relationships>`,
		"xl/chartsheets/sheet1.xml":  "<chartsheet/>",
		"xl/worksheets/sheet1.xml":   sampleSheet,
	})
	if _, err := Extract(t.Context(), "x.xlsx", data, ExtractOptions{}); !errors.Is(err, ErrBinaryExtractorUnavailable) {
		t.Fatalf("expected ErrBinaryExtractorUnavailable without plugin, got %v", err)
	}
	plugin := &stubBinaryExtractor{
		exts: map[string]bool{".xlsx": true},
		doc:  finalizeDoc("x", "# x\n\n## Sheet: Table\n\n| 42 |\n| --- |\n"),
	}
	doc, err := Extract(t.Context(), "x.xlsx", data, ExtractOptions{BinaryExtractor: plugin})
	if err != nil || !strings.Contains(doc.Markdown, "## Sheet: Table\n\n| 42 |") {
		t.Fatalf("table missing: %v, %v", doc, err)
	}
}
