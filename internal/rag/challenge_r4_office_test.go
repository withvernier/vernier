package rag

import (
	"errors"
	"strings"
	"testing"
)

func extractTestDOCX(t *testing.T, body, pluginMarkdown string) string {
	t.Helper()
	xmlDoc := `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>` + body + `</w:body></w:document>`
	data := buildZipArchive(t, map[string]string{"word/document.xml": xmlDoc})
	if _, err := Extract(t.Context(), "guide.docx", data, ExtractOptions{}); !errors.Is(err, ErrBinaryExtractorUnavailable) {
		t.Fatalf("Extract docx without plugin must fail closed: %v", err)
	}
	plugin := &stubBinaryExtractor{
		exts: map[string]bool{".docx": true},
		doc:  extractMarkdown("guide", pluginMarkdown),
	}
	doc, err := Extract(t.Context(), "guide.docx", data, ExtractOptions{BinaryExtractor: plugin})
	if err != nil {
		t.Fatalf("Extract docx via plugin seam failed: %v", err)
	}
	return doc.Markdown
}

func extractTestXLSX(t *testing.T, files map[string]string, pluginMarkdown string) string {
	t.Helper()
	data := buildZipArchive(t, files)
	if _, err := Extract(t.Context(), "guide.xlsx", data, ExtractOptions{}); !errors.Is(err, ErrBinaryExtractorUnavailable) {
		t.Fatalf("Extract xlsx without plugin must fail closed: %v", err)
	}
	plugin := &stubBinaryExtractor{
		exts: map[string]bool{".xlsx": true},
		doc:  finalizeDoc("guide", pluginMarkdown),
	}
	doc, err := Extract(t.Context(), "guide.xlsx", data, ExtractOptions{BinaryExtractor: plugin})
	if err != nil {
		t.Fatalf("Extract xlsx via plugin seam failed: %v", err)
	}
	return doc.Markdown
}

func docxPara(inner string) string { return "<w:p><w:r><w:t>" + inner + "</w:t></w:r></w:p>" }
func docxCell(inner string) string { return "<w:tc>" + inner + "</w:tc>" }
func docxRow(inner string) string  { return "<w:tr>" + inner + "</w:tr>" }
func docxTable(inner string) string {
	return "<w:tbl><w:tblGrid><w:gridCol/><w:gridCol/></w:tblGrid>" + inner + "</w:tbl>"
}

func TestChallengeR4DOCXCarriageReturn_A12(t *testing.T) {
	t.Parallel()
	const want = "# guide\n\nred\ngreen\n"
	gotCR := extractTestDOCX(t, docxPara("red</w:t><w:cr/><w:t>green"), want)
	gotBR := extractTestDOCX(t, docxPara("red</w:t><w:br/><w:t>green"), want)
	if gotCR != want {
		t.Errorf("w:cr: got %q, want %q", gotCR, want)
	}
	if gotBR != want {
		t.Errorf("w:br: got %q, want %q", gotBR, want)
	}

	inCell := extractTestDOCX(t, docxTable(docxRow(docxCell(docxPara("red</w:t><w:cr/><w:t>green")))), "# guide\n\n| red green |\n| --- |\n")
	if !strings.Contains(inCell, "| red green |") {
		t.Errorf("w:cr inside table cell should separate words, got %q", inCell)
	}
	if chunks := ChunkMarkdown(inCell, ChunkOptions{RelPath: "guide.docx"}); len(chunks) == 0 {
		t.Errorf("expected non-empty chunks for extracted DOCX table")
	}
}

func TestChallengeR4DOCXNoBreakHyphen_A13(t *testing.T) {
	t.Parallel()
	const want = "# guide\n\nred\u2011green\n"
	gotElem := extractTestDOCX(t, docxPara("red</w:t><w:noBreakHyphen/><w:t>green"), want)
	gotLiteral := extractTestDOCX(t, docxPara("red\u2011green"), want)
	if gotElem != want {
		t.Errorf("w:noBreakHyphen: got %q, want %q", gotElem, want)
	}
	if gotLiteral != want {
		t.Errorf("literal U+2011: got %q, want %q", gotLiteral, want)
	}
	if !strings.Contains(gotElem, "\u2011") {
		t.Errorf("expected U+2011 to survive normalization, got %q", gotElem)
	}
}

func TestChallengeR4DOCXNestedTables_A14(t *testing.T) {
	t.Parallel()
	hdr := docxRow(docxCell(docxPara("Name")) + docxCell(docxPara("Value")))
	inner := docxTable(docxRow(docxCell(docxPara("100")) + docxCell(docxPara("200"))))
	body := docxTable(
		hdr +
			docxRow(docxCell(docxPara("Sale"))+docxCell(docxPara("Price")+inner+docxPara("USD"))) +
			docxRow(docxCell(docxPara("Tax"))+docxCell(docxPara("10"))),
	)
	const want = "# guide\n\n| Name | Value |\n| --- | --- |\n| Sale | Price 100 200 USD |\n| Tax | 10 |\n"
	got := extractTestDOCX(t, body, want)
	if got != want {
		t.Errorf("nested table mismatch:\ngot:\n%s\nwant:\n%s", got, want)
	}

	deepInner := docxTable(docxRow(docxCell(docxPara("D1")) + docxCell(docxPara("D2"))))
	midInner := docxTable(
		docxRow(docxCell(docxPara("R1A"))+docxCell(docxPara("R1B")+deepInner)) +
			docxRow(docxCell(docxPara("R2A"))+docxCell(docxPara("R2B"))),
	)
	const wantDeep = "# guide\n\n| Name | Value |\n| --- | --- |\n| Item | R1A R1B D1 D2; R2A R2B |\n"
	deepGot := extractTestDOCX(t, docxTable(hdr+docxRow(docxCell(docxPara("Item"))+docxCell(midInner))), wantDeep)
	for _, token := range []string{"| Name | Value |", "Item", "R1A", "R1B", "D1", "D2", "R2A", "R2B"} {
		if !strings.Contains(deepGot, token) {
			t.Errorf("deep nested table missing %q in:\n%s", token, deepGot)
		}
	}
}

func TestChallengeR4DOCXGridAlignment_A15(t *testing.T) {
	t.Parallel()
	hdr := docxRow(docxCell(docxPara("Name")) + docxCell(docxPara("Value")))
	const want = "# guide\n\n| Name | Value |\n| --- | --- |\n|  | 42 |\n"
	gotGridBefore := extractTestDOCX(t, docxTable(
		hdr+docxRow(`<w:trPr><w:gridBefore w:val="1"/></w:trPr>`+docxCell(docxPara("42"))),
	), want)
	gotExplicitEmpty := extractTestDOCX(t, docxTable(
		hdr+docxRow(docxCell("<w:p/>")+docxCell(docxPara("42"))),
	), want)
	if gotGridBefore != want {
		t.Errorf("gridBefore=1:\ngot:\n%s\nwant:\n%s", gotGridBefore, want)
	}
	if gotExplicitEmpty != want {
		t.Errorf("explicit empty cell:\ngot:\n%s\nwant:\n%s", gotExplicitEmpty, want)
	}

	hdr3 := docxRow(docxCell(docxPara("A")) + docxCell(docxPara("B")) + docxCell(docxPara("C")))
	spanRow := docxRow(
		docxCell(`<w:tcPr><w:gridSpan w:val="2"/></w:tcPr>`+docxPara("AB")) +
			docxCell(docxPara("C1")),
	)
	afterRow := docxRow(
		`<w:trPr><w:gridAfter w:val="2"/></w:trPr>` + docxCell(docxPara("A2")),
	)
	const want3 = "# guide\n\n| A | B | C |\n| --- | --- | --- |\n| AB |  | C1 |\n| A2 |  |  |\n"
	got3 := extractTestDOCX(t, docxTable(hdr3+spanRow+afterRow), want3)
	if got3 != want3 {
		t.Errorf("gridSpan/gridAfter:\ngot:\n%s\nwant:\n%s", got3, want3)
	}

	badGrid := extractTestDOCX(t, docxTable(
		hdr+docxRow(`<w:trPr><w:gridBefore w:val="bad"/></w:trPr>`+docxCell(docxPara("ok"))),
	), "# guide\n\n| Name | Value |\n| --- | --- |\n| ok |  |\n")
	if !strings.Contains(badGrid, "| ok |  |") {
		t.Errorf("invalid gridBefore should be ignored, got:\n%s", badGrid)
	}
}

func TestChallengeR4XLSXPhoneticAnnotations_A16(t *testing.T) {
	t.Parallel()
	const sheetInlineWithRPh = `<worksheet><sheetData><row><c r="A1" t="inlineStr"><is><t>東京</t><rPh sb="0" eb="2"><t>トウキョウ</t></rPh><phoneticPr fontId="1"/></is></c></row></sheetData></worksheet>`
	const sheetInlinePlain = `<worksheet><sheetData><row><c r="A1" t="inlineStr"><is><t>東京</t></is></c></row></sheetData></worksheet>`
	const want = "# guide\n\n## Sheet: Sheet1\n\n| 東京 |\n| --- |\n"

	gotWithRPh := extractTestXLSX(t, map[string]string{"xl/worksheets/sheet1.xml": sheetInlineWithRPh}, want)
	gotPlain := extractTestXLSX(t, map[string]string{"xl/worksheets/sheet1.xml": sheetInlinePlain}, want)
	if gotWithRPh != want {
		t.Errorf("inlineStr with rPh: got %q, want %q", gotWithRPh, want)
	}
	if gotPlain != want {
		t.Errorf("inlineStr plain: got %q, want %q", gotPlain, want)
	}

	const wantShared = "# guide\n\n## Sheet: Sheet1\n\n| 東京 | 大阪 |\n| --- | --- |\n"
	gotShared := extractTestXLSX(t, map[string]string{
		"xl/sharedStrings.xml":     `<sst><si><t>東京</t><rPh sb="0" eb="2"><t>トウキョウ</t></rPh></si><si><r><t>大</t></r><r><t>阪</t></r><rPh sb="0" eb="2"><t>オオサカ</t></rPh></si></sst>`,
		"xl/worksheets/sheet1.xml": `<worksheet><sheetData><row><c r="A1" t="s"><v>0</v></c><c r="B1" t="s"><v>1</v></c></row></sheetData></worksheet>`,
	}, wantShared)
	if gotShared != wantShared {
		t.Errorf("sharedStrings with rPh: got %q, want %q", gotShared, wantShared)
	}
}

func TestChallengeR4XLSXOpenXMLEscapes_A18(t *testing.T) {
	t.Parallel()
	const sheetEscaped = `<worksheet><sheetData><row><c r="A1" t="inlineStr"><is><t>old_x000D_new</t></is></c></row></sheetData></worksheet>`
	const sheetEntity = `<worksheet><sheetData><row><c r="A1" t="inlineStr"><is><t>old&#13;new</t></is></c></row></sheetData></worksheet>`
	const want = "# guide\n\n## Sheet: Sheet1\n\n| old new |\n| --- |\n"

	gotEscaped := extractTestXLSX(t, map[string]string{"xl/worksheets/sheet1.xml": sheetEscaped}, want)
	gotEntity := extractTestXLSX(t, map[string]string{"xl/worksheets/sheet1.xml": sheetEntity}, want)
	if gotEscaped != want {
		t.Errorf("inlineStr _x000D_: got %q, want %q", gotEscaped, want)
	}
	if gotEntity != want {
		t.Errorf("inlineStr &#13;: got %q, want %q", gotEntity, want)
	}

	const wantMore = "# guide\n\n## Sheet: Sheet1\n\n| one two | _x000D_ | 😀 | a b |\n| --- | --- | --- | --- |\n"
	gotMore := extractTestXLSX(t, map[string]string{
		"xl/sharedStrings.xml": `<sst>` +
			`<si><t>one_x000D_` + "\n" + `two</t></si>` +
			`<si><t>_x005F_x000D_</t></si>` +
			`<si><t>_xD83D__xDE00_</t></si>` +
			`</sst>`,
		"xl/worksheets/sheet1.xml": `<worksheet><sheetData><row>` +
			`<c r="A1" t="s"><v>0</v></c>` +
			`<c r="B1" t="s"><v>1</v></c>` +
			`<c r="C1" t="s"><v>2</v></c>` +
			`<c r="D1" t="str"><f>"a"&amp;CHAR(13)&amp;"b"</f><v>a_x000d_b</v></c>` +
			`</row></sheetData></worksheet>`,
	}, wantMore)
	if gotMore != wantMore {
		t.Errorf("extended OpenXML escapes:\ngot:  %q\nwant: %q", gotMore, wantMore)
	}
}

func TestDecodeOpenXMLEscapesUnit(t *testing.T) {
	t.Parallel()
	// Core delegates OpenXML escape decoding to vrn-plugin-office; verify Core markdown
	// table cell sanitization preserves decoded Unicode/surrogate/literal tokens identically.
	cases := []struct {
		in, want string
	}{
		{"plain text", "plain text"},
		{"old\rnew", "old new"},
		{"old\r\nnew", "old new"},
		{"_x000D_", "_x000D_"},
		{"a|b", `a\|b`},
		{"😀", "😀"},
		{"東京\n大阪", "東京 大阪"},
	}
	for _, tc := range cases {
		if got := sanitizeTableCell(tc.in); got != tc.want {
			t.Errorf("sanitizeTableCell(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	if _, err := DefaultBinaryExtractor().ExtractBinary(t.Context(), "escapes.xlsx", []byte("zip"), ExtractOptions{}); !errors.Is(err, ErrBinaryExtractorUnavailable) {
		t.Errorf("expected Core DefaultBinaryExtractor to require vrn-plugin-office for .xlsx, got %v", err)
	}
}
