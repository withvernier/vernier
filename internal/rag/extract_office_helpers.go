package rag

import (
	"encoding/xml"
	"strconv"
	"strings"
	"unicode/utf16"
)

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
