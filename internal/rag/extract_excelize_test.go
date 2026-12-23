package rag

import (
	"errors"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"
)

func TestExtractExcelizeWorkbook(t *testing.T) {
	t.Parallel()

	book := excelize.NewFile()
	t.Cleanup(func() {
		if err := book.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := book.SetSheetName("Sheet1", "Summary"); err != nil {
		t.Fatal(err)
	}
	for _, sheet := range []string{"Empty", "Details"} {
		if _, err := book.NewSheet(sheet); err != nil {
			t.Fatal(err)
		}
	}
	if err := book.SetSheetVisible("Details", false); err != nil {
		t.Fatal(err)
	}
	for _, cell := range []struct {
		sheet, ref string
		value      any
	}{
		{"Summary", "A1", "Rate"},
		{"Summary", "C1", "Active"},
		{"Summary", "A10", 0.125},
		{"Summary", "C10", true},
		{"Details", "A1", "Description"},
	} {
		if err := book.SetCellValue(cell.sheet, cell.ref, cell.value); err != nil {
			t.Fatal(err)
		}
	}
	percent, err := book.NewStyle(&excelize.Style{NumFmt: 9})
	if err != nil {
		t.Fatal(err)
	}
	if err := book.SetCellStyle("Summary", "A10", "A10", percent); err != nil {
		t.Fatal(err)
	}
	if err := book.SetCellRichText("Details", "A2", []excelize.RichTextRun{
		{Text: "North", Font: &excelize.Font{Bold: true}},
		{Text: " | South"},
	}); err != nil {
		t.Fatal(err)
	}
	data, err := book.WriteToBuffer()
	if err != nil {
		t.Fatal(err)
	}
	doc, err := Extract(t.Context(), "report.xlsx", data.Bytes(), ExtractOptions{})
	if err != nil {
		t.Fatal(err)
	}
	const want = "# report\n\n## Sheet: Summary\n\n| Rate |  | Active |\n| --- | --- | --- |\n| 0.125 |  | TRUE |\n" +
		"\n## Sheet: Details\n\n| Description |\n| --- |\n| North \\| South |\n"
	if doc.Markdown != want {
		t.Fatalf("Markdown = %q, want %q", doc.Markdown, want)
	}
}

func TestExtractExcelizeBoundsConsumedParts(t *testing.T) {
	t.Parallel()
	const sheet = `<worksheet><sheetData><row><c r="C4"><v>7</v></c><c r="A4"><v>3</v></c><c r="E4"/></row></sheetData></worksheet>`
	data := buildZipArchive(t, map[string]string{
		"xl/worksheets/sheet1.xml": sheet,
		"xl/media/unused.bin":      strings.Repeat("x", len(sheet)*2),
	})
	doc, err := Extract(t.Context(), "report.xlsx", data, ExtractOptions{MaxOfficeEntryBytes: int64(len(sheet))})
	if err != nil {
		t.Fatal(err)
	}
	const want = "# report\n\n## Sheet: Sheet1\n\n| 3 |  | 7 |  |  |\n| --- | --- | --- | --- | --- |\n"
	if doc.Markdown != want {
		t.Fatalf("Markdown = %q, want %q", doc.Markdown, want)
	}
	doc, err = Extract(t.Context(), "report.xlsx", data, ExtractOptions{MaxOfficeEntryBytes: int64(len(sheet) - 1)})
	if doc != nil || !errors.Is(err, ErrOfficeEntryTooLarge) {
		t.Fatalf("over limit by one byte: got %v, %v, want ErrOfficeEntryTooLarge", doc, err)
	}
}
