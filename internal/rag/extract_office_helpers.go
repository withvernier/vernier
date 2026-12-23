package rag

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/xuri/excelize/v2"
)

const (
	xlsxReadSheetPath = "xl/worksheets/sheet1.xml"
	xlsxNamespace     = "http://schemas.openxmlformats.org/spreadsheetml/2006/main"
)

type xlsxSharedStrings struct {
	XMLName xml.Name       `xml:"sst"`
	XMLNS   string         `xml:"xmlns,attr,omitempty"`
	Items   []xlsxRichText `xml:"si"`
}

type xlsxRichText struct {
	Text *xlsxText `xml:"t"`
	Runs []struct {
		Text xlsxText `xml:"t"`
	} `xml:"r"`
}

type xlsxText string

// Keep each text run's escapes independent and handle UTF-16 surrogate pairs
// before Excelize unescapes the concatenated runs.
func (t xlsxText) MarshalXML(enc *xml.Encoder, start xml.StartElement) error {
	value := string(t)
	if strings.Contains(value, "_") {
		var escaped strings.Builder
		for _, r := range decodeOpenXMLEscapes(value) {
			switch {
			case r == '_', r < 0x20, r == 0xFFFE, r == 0xFFFF:
				fmt.Fprintf(&escaped, "_x%04X_", r)
			default:
				escaped.WriteRune(r)
			}
		}
		value = escaped.String()
	}
	return enc.EncodeElement(value, start)
}

func loadXLSXSharedStrings(book *excelize.File, entry *zip.File, maxBytes int64) (int, error) {
	if entry == nil {
		return 0, nil
	}
	const part = "sharedStrings.xml"
	data, err := readBoundedZipEntry(entry, maxBytes, part)
	if err != nil {
		return 0, err
	}
	for _, err := range officeXML(data, part, "sst") {
		if err != nil {
			return 0, err
		}
	}
	var table xlsxSharedStrings
	if err := xml.Unmarshal(data, &table); err != nil {
		return 0, &officeReadError{part, err}
	}
	table.XMLName.Space = ""
	table.XMLNS = xlsxNamespace
	normalized, err := xml.Marshal(table)
	if err != nil {
		return 0, &officeReadError{part, err}
	}
	book.Pkg.Store("xl/sharedStrings.xml", normalized)
	return len(table.Items), nil
}

type xlsxRow struct {
	XMLName xml.Name   `xml:"row"`
	Cells   []xlsxCell `xml:"c"`
}

type xlsxCell struct {
	Ref    string        `xml:"r,attr,omitempty"`
	Type   string        `xml:"t,attr,omitempty"`
	Value  string        `xml:"v,omitempty"`
	Inline *xlsxRichText `xml:"is,omitempty"`
}

func readXLSXRows(book *excelize.File, data []byte, sharedStringCount int) ([][]string, error) {
	normalized, widths, err := normalizeXLSXWorksheet(data, sharedStringCount)
	if err != nil {
		return nil, err
	}
	book.Pkg.Store(xlsxReadSheetPath, normalized)
	rows, err := book.Rows("Sheet1")
	if err != nil {
		return nil, &officeReadError{"worksheet", err}
	}
	defer rows.Close()
	var result [][]string
	for i := 0; rows.Next(); i++ {
		values, err := rows.Columns()
		if err != nil {
			return nil, &officeReadError{"worksheet", err}
		}
		// Excelize skips trailing blank cells. Keep the explicit width so
		// the Markdown table retains those columns.
		if len(values) > 0 && len(values) < widths[i] {
			values = append(values, make([]string, widths[i]-len(values))...)
		}
		result = append(result, values)
	}
	if err := rows.Error(); err != nil {
		return nil, &officeReadError{"worksheet", err}
	}
	return result, nil
}

func normalizeXLSXWorksheet(data []byte, sharedStringCount int) ([]byte, []int, error) {
	if err := validateXLSXWorksheet(data); err != nil {
		return nil, nil, err
	}
	var buf bytes.Buffer
	buf.WriteString("<worksheet><sheetData>")
	enc := xml.NewEncoder(&buf)
	dec := xml.NewDecoder(bytes.NewReader(data))
	var widths []int
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, nil, &officeReadError{"worksheet", err}
		}
		start, ok := tok.(xml.StartElement)
		if !ok || start.Name.Local != "row" {
			continue
		}
		var row xlsxRow
		if err := dec.DecodeElement(&row, &start); err != nil {
			return nil, nil, &officeReadError{"worksheet", err}
		}
		width, err := row.normalize(len(widths)+1, sharedStringCount)
		if err != nil {
			return nil, nil, err
		}
		if err := enc.Encode(row); err != nil {
			return nil, nil, &officeReadError{"worksheet", err}
		}
		widths = append(widths, width)
	}
	buf.WriteString("</sheetData></worksheet>")
	return buf.Bytes(), widths, nil
}

// Excelize's row iterator ignores some malformed XML, so validate the whole
// worksheet before extracting values.
func validateXLSXWorksheet(data []byte) error {
	var hasSheetData, hasRows, inRow, inCell bool
	for tok, err := range officeXML(data, "worksheet", "worksheet") {
		if err != nil {
			return err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "sheetData":
				hasSheetData = true
			case "row":
				if inRow {
					return fmt.Errorf("%w: nested worksheet rows", ErrInvalidOfficeArchive)
				}
				hasRows, inRow = true, true
			case "c":
				if !inRow || inCell {
					return fmt.Errorf("%w: misplaced worksheet cell", ErrInvalidOfficeArchive)
				}
				inCell = true
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "row":
				inRow = false
			case "c":
				inCell = false
			}
		}
	}
	if !hasSheetData && !hasRows {
		return fmt.Errorf("%w: missing worksheet data", ErrInvalidOfficeArchive)
	}
	return nil
}

func (r *xlsxRow) normalize(row, sharedStringCount int) (int, error) {
	width := 0
	cells := make(map[int]xlsxCell, len(r.Cells))
	for _, cell := range r.Cells {
		col := width + 1
		if cell.Ref != "" {
			if strings.ContainsAny(cell.Ref, "$+") {
				return 0, fmt.Errorf("%w: invalid worksheet cell reference in row %d", ErrInvalidOfficeArchive, row)
			}
			var err error
			col, _, err = excelize.CellNameToCoordinates(cell.Ref)
			if err != nil {
				return 0, &officeReadError{fmt.Sprintf("worksheet cell reference in row %d", row), err}
			}
		}
		var err error
		cell.Ref, err = excelize.CoordinatesToCellName(col, row)
		if err != nil {
			return 0, &officeReadError{fmt.Sprintf("worksheet cell reference in row %d", row), err}
		}
		if err := cell.normalize(sharedStringCount); err != nil {
			return 0, fmt.Errorf("worksheet row %d column %d: %w", row, col, err)
		}
		width = max(width, col)
		cells[col] = cell
	}
	r.XMLName = xml.Name{}
	r.Cells = r.Cells[:0]
	for _, col := range slices.Sorted(maps.Keys(cells)) {
		r.Cells = append(r.Cells, cells[col])
	}
	return width, nil
}

func (c *xlsxCell) normalize(sharedStringCount int) error {
	switch c.Type {
	case "s":
		if c.Value == "" {
			return nil
		}
		idx, err := strconv.Atoi(strings.TrimSpace(c.Value))
		if err != nil {
			return &officeReadError{"worksheet shared string index", err}
		}
		if idx < 0 || idx >= sharedStringCount {
			return fmt.Errorf("%w: invalid shared string reference", ErrInvalidOfficeArchive)
		}
	case "b":
		switch strings.TrimSpace(c.Value) {
		case "true", "1":
			c.Type, c.Value = "str", "TRUE"
		case "false", "0":
			c.Type, c.Value = "str", "FALSE"
		default:
			if c.Value != "" {
				return fmt.Errorf("%w: invalid boolean", ErrInvalidOfficeArchive)
			}
		}
	case "str":
		value := xlsxText(c.Value)
		c.Type, c.Value, c.Inline = "inlineStr", "", &xlsxRichText{Text: &value}
	}
	return nil
}

const maxDOCXGridColumns = 1024

// decodeOpenXMLEscapes decodes OOXML ST_Xstring _xHHHH_ escape sequences
// (including UTF-16 surrogate pairs) in a single left-to-right pass so that
// escaped underscores like _x005F_x000D_ decode to literal _x000D_.
func decodeOpenXMLEscapes(s string) string {
	if !strings.Contains(s, "_x") {
		return s
	}
	var sb strings.Builder
	sb.Grow(len(s))
	for i := 0; i < len(s); {
		r1, ok := parseOpenXMLHexEscape(s[i:])
		if !ok {
			sb.WriteByte(s[i])
			i++
			continue
		}
		if utf16.IsSurrogate(r1) {
			if r2, ok2 := parseOpenXMLHexEscape(s[i+7:]); ok2 && r1 >= 0xD800 && r1 <= 0xDBFF && r2 >= 0xDC00 && r2 <= 0xDFFF {
				sb.WriteRune(utf16.DecodeRune(r1, r2))
				i += 14
				continue
			}
			sb.WriteString(s[i : i+7])
			i += 7
			continue
		}
		sb.WriteRune(r1)
		i += 7
	}
	return sb.String()
}

func parseOpenXMLHexEscape(s string) (rune, bool) {
	if len(s) < 7 || s[0] != '_' || s[1] != 'x' || s[6] != '_' {
		return 0, false
	}
	var val rune
	for j := 2; j < 6; j++ {
		d, ok := hexDigitValue(s[j])
		if !ok {
			return 0, false
		}
		val = (val << 4) | d
	}
	return val, true
}

func hexDigitValue(b byte) (rune, bool) {
	switch {
	case '0' <= b && b <= '9':
		return rune(b - '0'), true
	case 'a' <= b && b <= 'f':
		return rune(b-'a') + 10, true
	case 'A' <= b && b <= 'F':
		return rune(b-'A') + 10, true
	default:
		return 0, false
	}
}

type docxTableState struct {
	rows       [][]string
	curRow     []string
	cellParas  []string
	inRow      bool
	inCell     bool
	gridBefore int
	gridAfter  int
	cellSpan   int
}

type docxParser struct {
	sb, paraBuf            strings.Builder
	tables                 []docxTableState
	paraStyle              string
	inPara, inText, isList bool
}

func parseDOCXDocument(data []byte) (string, error) {
	var p docxParser
	for tok, err := range officeXML(data, "document.xml", "document") {
		if err != nil {
			return "", err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			p.handleStart(t)
		case xml.CharData:
			if p.inPara && p.inText {
				p.paraBuf.Write(t)
			}
		case xml.EndElement:
			p.handleEnd(t.Name.Local)
		}
	}
	return strings.TrimSpace(p.sb.String()) + "\n", nil
}

func (p *docxParser) currentTable() *docxTableState {
	if len(p.tables) == 0 {
		return nil
	}
	return &p.tables[len(p.tables)-1]
}

func (p *docxParser) handleStart(t xml.StartElement) {
	switch t.Name.Local {
	case "tbl":
		p.tables = append(p.tables, docxTableState{})
	case "tr":
		if tbl := p.currentTable(); tbl != nil {
			tbl.inRow, tbl.curRow = true, nil
			tbl.gridBefore, tbl.gridAfter = 0, 0
		}
	case "gridBefore":
		if tbl := p.currentTable(); tbl != nil && tbl.inRow && !tbl.inCell {
			tbl.gridBefore = parseDOCXGridCount(xmlAttr(t.Attr, "val"))
		}
	case "gridAfter":
		if tbl := p.currentTable(); tbl != nil && tbl.inRow && !tbl.inCell {
			tbl.gridAfter = parseDOCXGridCount(xmlAttr(t.Attr, "val"))
		}
	case "tc":
		if tbl := p.currentTable(); tbl != nil && tbl.inRow {
			tbl.inCell, tbl.cellParas, tbl.cellSpan = true, nil, 1
		}
	case "gridSpan":
		if tbl := p.currentTable(); tbl != nil && tbl.inCell && !p.inPara {
			if n := parseDOCXGridCount(xmlAttr(t.Attr, "val")); n > 1 {
				tbl.cellSpan = n
			}
		}
	case "p":
		p.inPara, p.paraStyle, p.isList = true, "", false
		p.paraBuf.Reset()
	case "pStyle":
		if p.inPara {
			p.paraStyle = xmlAttr(t.Attr, "val")
		}
	case "numPr":
		p.isList = p.inPara
	case "t":
		p.inText = p.inPara
	case "tab":
		if p.inPara {
			p.paraBuf.WriteByte(' ')
		}
	case "br", "cr":
		if p.inPara {
			p.paraBuf.WriteByte('\n')
		}
	case "noBreakHyphen":
		if p.inPara {
			p.paraBuf.WriteRune('\u2011')
		}
	}
}

func (p *docxParser) handleEnd(local string) {
	switch local {
	case "t":
		p.inText = false
	case "p":
		if p.inPara {
			p.flushParagraph()
			p.inPara = false
		}
	case "tc":
		p.endCell()
	case "tr":
		p.endRow()
	case "tbl":
		p.endTable()
	}
}

func (p *docxParser) endCell() {
	tbl := p.currentTable()
	if tbl == nil || !tbl.inCell {
		return
	}
	tbl.curRow = append(tbl.curRow, strings.Join(tbl.cellParas, " "))
	for i := 1; i < tbl.cellSpan; i++ {
		tbl.curRow = append(tbl.curRow, "")
	}
	tbl.cellParas, tbl.cellSpan, tbl.inCell = nil, 1, false
}

func (p *docxParser) endRow() {
	tbl := p.currentTable()
	if tbl == nil || !tbl.inRow {
		return
	}
	if len(tbl.curRow) > 0 {
		tbl.rows = append(tbl.rows, padDOCXRow(tbl.gridBefore, tbl.curRow, tbl.gridAfter))
	}
	tbl.curRow, tbl.gridBefore, tbl.gridAfter, tbl.inRow = nil, 0, 0, false
}

func (p *docxParser) endTable() {
	if len(p.tables) == 0 {
		return
	}
	tbl := p.tables[len(p.tables)-1]
	p.tables = p.tables[:len(p.tables)-1]
	rows := trimEmptyRows(tbl.rows)
	if len(rows) == 0 {
		return
	}
	if parent := p.currentTable(); parent != nil && parent.inCell {
		if flat := flattenDOCXTable(rows); flat != "" {
			parent.cellParas = append(parent.cellParas, flat)
		}
		return
	}
	writeMarkdownTable(&p.sb, rows)
	p.sb.WriteByte('\n')
}

func (p *docxParser) flushParagraph() {
	text := strings.TrimSpace(p.paraBuf.String())
	p.paraBuf.Reset()
	if text == "" {
		return
	}
	if tbl := p.currentTable(); tbl != nil && tbl.inCell {
		tbl.cellParas = append(tbl.cellParas, text)
		return
	}
	if level := docxHeadingLevel(p.paraStyle); level > 0 {
		p.sb.WriteString(strings.Repeat("#", level) + " " + text + "\n\n")
	} else if p.isList {
		p.sb.WriteString("- " + text + "\n")
	} else {
		p.sb.WriteString(text + "\n\n")
	}
}

func padDOCXRow(before int, cells []string, after int) []string {
	if before == 0 && after == 0 {
		return cells
	}
	row := make([]string, 0, before+len(cells)+after)
	for range before {
		row = append(row, "")
	}
	row = append(row, cells...)
	for range after {
		row = append(row, "")
	}
	return row
}

func flattenDOCXTable(rows [][]string) string {
	var rowParts []string
	for _, row := range rows {
		var cellParts []string
		for _, cell := range row {
			if trimmed := strings.TrimSpace(cell); trimmed != "" {
				cellParts = append(cellParts, trimmed)
			}
		}
		if len(cellParts) > 0 {
			rowParts = append(rowParts, strings.Join(cellParts, " "))
		}
	}
	return strings.Join(rowParts, "; ")
}

func parseDOCXGridCount(val string) int {
	n, err := strconv.Atoi(strings.TrimSpace(val))
	if err != nil || n <= 0 {
		return 0
	}
	return min(n, maxDOCXGridColumns)
}

func docxHeadingLevel(style string) int {
	switch strings.ToLower(strings.TrimSpace(style)) {
	case "title", "heading1", "heading 1", "1":
		return 1
	case "subtitle", "heading2", "heading 2", "2":
		return 2
	case "heading3", "heading 3", "3":
		return 3
	case "heading4", "heading 4", "4":
		return 4
	case "heading5", "heading 5", "5":
		return 5
	case "heading6", "heading 6", "6":
		return 6
	default:
		return 0
	}
}
