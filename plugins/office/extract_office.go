package office

import (
	"archive/zip"
	"encoding/xml"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/xuri/excelize/v2"
	"vernier/pkg/pluginapi"
)

const maxDOCXGridColumns = 1024

var docxHeadingStyles = map[string]int{
	"title": 1, "heading1": 1, "heading 1": 1, "1": 1,
	"subtitle": 2, "heading2": 2, "heading 2": 2, "2": 2,
	"heading3": 3, "heading 3": 3, "3": 3, "heading4": 4, "heading 4": 4, "4": 4,
	"heading5": 5, "heading 5": 5, "5": 5, "heading6": 6, "heading 6": 6, "6": 6,
}

type xlsxSheetRef struct{ Name, Target string }

type xlsxSharedStrings struct {
	Items []struct {
		Text *string `xml:"t"`
		Runs []struct {
			Text string `xml:"t"`
		} `xml:"r"`
	} `xml:"si"`
}

func extractXLSX(stem string, data []byte, maxEntryBytes int64) (pluginapi.DocumentExtractResult, error) {
	entries, err := openOfficeZip(data)
	if err != nil {
		return pluginapi.DocumentExtractResult{}, err
	}
	sharedStrings, err := loadXLSXSharedStrings(entries["xl/sharedStrings.xml"], maxEntryBytes)
	if err != nil {
		return pluginapi.DocumentExtractResult{}, err
	}
	sheets, err := resolveXLSXSheets(entries, maxEntryBytes)
	if err != nil {
		return pluginapi.DocumentExtractResult{}, err
	}
	var sb strings.Builder
	sb.WriteString("# " + stem + "\n")
	for i, sheet := range sheets {
		sf, ok := entries[sheet.Target]
		if !ok {
			return pluginapi.DocumentExtractResult{}, fmt.Errorf("%w: missing worksheet %d: %w", ErrInvalidOfficeArchive, i+1, fs.ErrNotExist)
		}
		sheetBytes, err := readBoundedZipEntry(sf, maxEntryBytes, fmt.Sprintf("worksheet %d", i+1))
		if err != nil {
			return pluginapi.DocumentExtractResult{}, err
		}
		if strings.HasPrefix(sheet.Target, "xl/chartsheets/") {
			for _, err := range officeXML(sheetBytes, "chartsheet", "chartsheet") {
				if err != nil {
					return pluginapi.DocumentExtractResult{}, err
				}
			}
			continue
		}
		rows, err := readXLSXRows(sheetBytes, sharedStrings)
		if err != nil {
			return pluginapi.DocumentExtractResult{}, fmt.Errorf("sheet %d: %w", i+1, err)
		}
		if rows = trimEmptyRows(rows); len(rows) > 0 {
			sb.WriteString("\n## Sheet: " + sheet.Name + "\n\n")
			writeMarkdownTable(&sb, rows)
		}
	}
	return finalizeResult(stem, sb.String(), false, nil), nil
}

func loadXLSXSharedStrings(entry *zip.File, maxBytes int64) ([]string, error) {
	if entry == nil {
		return nil, nil
	}
	const part = "sharedStrings.xml"
	data, err := readBoundedZipEntry(entry, maxBytes, part)
	if err != nil {
		return nil, err
	}
	for _, err := range officeXML(data, part, "sst") {
		if err != nil {
			return nil, err
		}
	}
	var table xlsxSharedStrings
	if err := xml.Unmarshal(data, &table); err != nil {
		return nil, &officeReadError{part, err}
	}
	out := make([]string, len(table.Items))
	for i, item := range table.Items {
		if item.Text != nil {
			out[i] = decodeOpenXMLEscapes(*item.Text)
			continue
		}
		var sb strings.Builder
		for _, r := range item.Runs {
			sb.WriteString(decodeOpenXMLEscapes(r.Text))
		}
		out[i] = sb.String()
	}
	return out, nil
}

func resolveXLSXSheets(entries map[string]*zip.File, maxEntryBytes int64) ([]xlsxSheetRef, error) {
	var rels map[string]string
	if relFile, ok := entries["xl/_rels/workbook.xml.rels"]; ok {
		b, err := readBoundedZipEntry(relFile, maxEntryBytes, "workbook.xml.rels")
		if err != nil {
			return nil, err
		}
		if rels, err = parseWorkbookRels(b); err != nil {
			return nil, err
		}
	}
	if wbFile, ok := entries["xl/workbook.xml"]; ok {
		b, err := readBoundedZipEntry(wbFile, maxEntryBytes, "workbook.xml")
		if err != nil {
			return nil, err
		}
		return parseWorkbookSheets(b, rels)
	}
	var fallback []string
	for name := range entries {
		if strings.HasPrefix(name, "xl/worksheets/sheet") && strings.HasSuffix(name, ".xml") {
			fallback = append(fallback, name)
		}
	}
	if len(fallback) == 0 {
		return nil, fmt.Errorf("%w: no worksheets: %w", ErrInvalidOfficeArchive, fs.ErrNotExist)
	}
	slices.Sort(fallback)
	sheets := make([]xlsxSheetRef, len(fallback))
	for i, target := range fallback {
		sheets[i] = xlsxSheetRef{Name: fmt.Sprintf("Sheet%d", i+1), Target: target}
	}
	return sheets, nil
}

func parseWorkbookRels(data []byte) (map[string]string, error) {
	rels := map[string]string{}
	for tok, err := range officeXML(data, "workbook.xml.rels", "Relationships") {
		if err != nil {
			return nil, err
		}
		se, ok := tok.(xml.StartElement)
		if !ok || se.Name.Local != "Relationship" {
			continue
		}
		id, target := xmlAttr(se.Attr, "Id"), strings.ReplaceAll(xmlAttr(se.Attr, "Target"), "\\", "/")
		if id == "" || target == "" || rels[id] != "" {
			return nil, fmt.Errorf("%w: incomplete or duplicate relationship in workbook.xml.rels", ErrInvalidOfficeArchive)
		}
		if strings.HasPrefix(target, "/") {
			rels[id] = strings.TrimPrefix(path.Clean(target), "/")
		} else {
			rels[id] = strings.TrimPrefix(path.Clean("xl/"+target), "/")
		}
	}
	return rels, nil
}

func parseWorkbookSheets(data []byte, rels map[string]string) ([]xlsxSheetRef, error) {
	var sheets []xlsxSheetRef
	for tok, err := range officeXML(data, "workbook.xml", "workbook") {
		if err != nil {
			return nil, err
		}
		se, ok := tok.(xml.StartElement)
		if !ok || se.Name.Local != "sheet" {
			continue
		}
		idx := len(sheets) + 1
		id := xmlAttr(se.Attr, "id")
		name, target := xmlAttr(se.Attr, "name"), rels[id]
		if rels != nil && id != "" && target == "" {
			return nil, fmt.Errorf("%w: unresolved relationship for sheet %d in workbook.xml", ErrInvalidOfficeArchive, idx)
		}
		if name == "" {
			name = fmt.Sprintf("Sheet%d", idx)
		}
		if target == "" {
			target = fmt.Sprintf("xl/worksheets/sheet%d.xml", idx)
		}
		sheets = append(sheets, xlsxSheetRef{Name: name, Target: target})
	}
	if len(sheets) == 0 {
		return nil, fmt.Errorf("%w: no sheets in workbook.xml", ErrInvalidOfficeArchive)
	}
	return sheets, nil
}

type xlsxSheetReader struct {
	shared                                            []string
	rows                                              [][]string
	cells                                             map[int]string
	valBuf, inlineBuf                                 strings.Builder
	cellRef, cellType                                 string
	rowNum, width                                     int
	hasSheetData, hasRows, inRow, inCell, inV, inI, inT bool
}

func readXLSXRows(data []byte, sharedStrings []string) ([][]string, error) {
	r := xlsxSheetReader{shared: sharedStrings}
	for tok, err := range officeXML(data, "worksheet", "worksheet") {
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if err := r.onStart(t); err != nil {
				return nil, err
			}
		case xml.CharData:
			if r.inV || r.inT {
				r.valBuf.Write(t)
			}
		case xml.EndElement:
			if err := r.onEnd(t.Name.Local); err != nil {
				return nil, err
			}
		}
	}
	if !r.hasSheetData && !r.hasRows {
		return nil, fmt.Errorf("%w: missing worksheet data", ErrInvalidOfficeArchive)
	}
	return r.rows, nil
}

func (r *xlsxSheetReader) onStart(t xml.StartElement) error {
	switch t.Name.Local {
	case "sheetData":
		r.hasSheetData = true
	case "row":
		if r.inRow {
			return fmt.Errorf("%w: nested worksheet rows", ErrInvalidOfficeArchive)
		}
		r.hasRows, r.inRow, r.rowNum, r.width, r.cells = true, true, len(r.rows)+1, 0, make(map[int]string)
	case "c":
		if !r.inRow || r.inCell {
			return fmt.Errorf("%w: misplaced worksheet cell", ErrInvalidOfficeArchive)
		}
		r.inCell, r.cellRef, r.cellType = true, xmlAttr(t.Attr, "r"), xmlAttr(t.Attr, "t")
		r.valBuf.Reset()
		r.inlineBuf.Reset()
	case "v":
		r.inV = r.inCell
	case "is":
		r.inI = r.inCell
	case "t":
		if r.inCell && r.inI {
			r.inT = true
			r.valBuf.Reset()
		}
	}
	return nil
}

func (r *xlsxSheetReader) onEnd(local string) error {
	switch local {
	case "t":
		if r.inT {
			r.inlineBuf.WriteString(decodeOpenXMLEscapes(r.valBuf.String()))
			r.valBuf.Reset()
			r.inT = false
		}
	case "is":
		r.inI = false
	case "v":
		r.inV = false
	case "c":
		return r.finishCell()
	case "row":
		out := make([]string, r.width)
		for col, val := range r.cells {
			out[col-1] = val
		}
		r.rows = append(r.rows, out)
		r.inRow = false
	}
	return nil
}

func (r *xlsxSheetReader) finishCell() error {
	r.inCell = false
	col := r.width + 1
	if r.cellRef != "" {
		if strings.ContainsAny(r.cellRef, "$+") {
			return fmt.Errorf("%w: invalid worksheet cell reference in row %d", ErrInvalidOfficeArchive, r.rowNum)
		}
		var err error
		if col, _, err = excelize.CellNameToCoordinates(r.cellRef); err != nil {
			return &officeReadError{fmt.Sprintf("worksheet cell reference in row %d", r.rowNum), err}
		}
	}
	if _, err := excelize.CoordinatesToCellName(col, r.rowNum); err != nil {
		return &officeReadError{fmt.Sprintf("worksheet cell reference in row %d", r.rowNum), err}
	}
	val, err := resolveXLSXCellValue(r.cellType, r.valBuf.String(), r.inlineBuf.String(), r.shared)
	if err != nil {
		return fmt.Errorf("worksheet row %d column %d: %w", r.rowNum, col, err)
	}
	r.width = max(r.width, col)
	r.cells[col] = val
	return nil
}

func resolveXLSXCellValue(cellType, rawVal, inlineVal string, shared []string) (string, error) {
	switch cellType {
	case "s":
		if rawVal == "" {
			return "", nil
		}
		idx, err := strconv.Atoi(strings.TrimSpace(rawVal))
		if err != nil {
			return "", &officeReadError{"worksheet shared string index", err}
		}
		if idx < 0 || idx >= len(shared) {
			return "", fmt.Errorf("%w: invalid shared string reference", ErrInvalidOfficeArchive)
		}
		return shared[idx], nil
	case "b":
		switch strings.TrimSpace(rawVal) {
		case "true", "1":
			return "TRUE", nil
		case "false", "0":
			return "FALSE", nil
		case "":
			return "", nil
		default:
			return "", fmt.Errorf("%w: invalid boolean", ErrInvalidOfficeArchive)
		}
	case "inlineStr":
		return inlineVal, nil
	case "str":
		return decodeOpenXMLEscapes(rawVal), nil
	default:
		return rawVal, nil
	}
}

func extractDOCX(stem string, data []byte, maxEntryBytes int64) (pluginapi.DocumentExtractResult, error) {
	entries, err := openOfficeZip(data)
	if err != nil {
		return pluginapi.DocumentExtractResult{}, err
	}
	docFile, ok := entries["word/document.xml"]
	if !ok {
		return pluginapi.DocumentExtractResult{}, fmt.Errorf("%w: missing word/document.xml: %w", ErrInvalidOfficeArchive, fs.ErrNotExist)
	}
	docBytes, err := readBoundedZipEntry(docFile, maxEntryBytes, "word/document.xml")
	if err != nil {
		return pluginapi.DocumentExtractResult{}, err
	}
	md, err := parseDOCXDocument(docBytes)
	if err != nil {
		return pluginapi.DocumentExtractResult{}, err
	}
	if !strings.HasPrefix(strings.TrimSpace(md), "#") {
		md = "# " + stem + "\n\n" + md
	}
	return finalizeResult(stem, md, true, nil), nil
}

type docxTableState struct {
	rows                          [][]string
	curRow, cellParas             []string
	inRow, inCell                 bool
	gridBefore, gridAfter, spCols int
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

func (p *docxParser) handleStart(t xml.StartElement) {
	var tbl *docxTableState
	if len(p.tables) > 0 {
		tbl = &p.tables[len(p.tables)-1]
	}
	switch t.Name.Local {
	case "tbl":
		p.tables = append(p.tables, docxTableState{})
	case "tr":
		if tbl != nil {
			tbl.inRow, tbl.curRow, tbl.gridBefore, tbl.gridAfter = true, nil, 0, 0
		}
	case "gridBefore":
		if tbl != nil && tbl.inRow && !tbl.inCell {
			tbl.gridBefore = parseDOCXGridCount(xmlAttr(t.Attr, "val"))
		}
	case "gridAfter":
		if tbl != nil && tbl.inRow && !tbl.inCell {
			tbl.gridAfter = parseDOCXGridCount(xmlAttr(t.Attr, "val"))
		}
	case "tc":
		if tbl != nil && tbl.inRow {
			tbl.inCell, tbl.cellParas, tbl.spCols = true, nil, 1
		}
	case "gridSpan":
		if tbl != nil && tbl.inCell && !p.inPara {
			if n := parseDOCXGridCount(xmlAttr(t.Attr, "val")); n > 1 {
				tbl.spCols = n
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
	if len(p.tables) == 0 || !p.tables[len(p.tables)-1].inCell {
		return
	}
	tbl := &p.tables[len(p.tables)-1]
	tbl.curRow = append(tbl.curRow, strings.Join(tbl.cellParas, " "))
	for range tbl.spCols - 1 {
		tbl.curRow = append(tbl.curRow, "")
	}
	tbl.cellParas, tbl.spCols, tbl.inCell = nil, 1, false
}

func (p *docxParser) endRow() {
	if len(p.tables) == 0 || !p.tables[len(p.tables)-1].inRow {
		return
	}
	tbl := &p.tables[len(p.tables)-1]
	if len(tbl.curRow) > 0 {
		row := tbl.curRow
		if tbl.gridBefore > 0 || tbl.gridAfter > 0 {
			padded := make([]string, tbl.gridBefore+len(row)+tbl.gridAfter)
			copy(padded[tbl.gridBefore:], row)
			row = padded
		}
		tbl.rows = append(tbl.rows, row)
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
	if len(p.tables) > 0 && p.tables[len(p.tables)-1].inCell {
		if flat := flattenDOCXTable(rows); flat != "" {
			p.tables[len(p.tables)-1].cellParas = append(p.tables[len(p.tables)-1].cellParas, flat)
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
	if len(p.tables) > 0 && p.tables[len(p.tables)-1].inCell {
		p.tables[len(p.tables)-1].cellParas = append(p.tables[len(p.tables)-1].cellParas, text)
		return
	}
	if level := docxHeadingStyles[strings.ToLower(strings.TrimSpace(p.paraStyle))]; level > 0 {
		p.sb.WriteString(strings.Repeat("#", level) + " " + text + "\n\n")
	} else if p.isList {
		p.sb.WriteString("- " + text + "\n")
	} else {
		p.sb.WriteString(text + "\n\n")
	}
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
