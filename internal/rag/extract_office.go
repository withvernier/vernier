package rag

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"path"
	"sort"
	"strconv"
	"strings"
)

const (
	// DefaultMaxOfficeEntryBytes limits uncompressed bytes per ZIP entry (32 MiB).
	DefaultMaxOfficeEntryBytes int64 = 32 * 1024 * 1024
)

var (
	// ErrOfficeEntryTooLarge guards against zip bombs in .xlsx/.docx archives.
	ErrOfficeEntryTooLarge = errors.New("rag: office archive entry exceeds max uncompressed size")
	// ErrInvalidOfficeArchive indicates malformed or incomplete Office ZIP contents.
	ErrInvalidOfficeArchive = errors.New("rag: invalid office archive")
)

func openOfficeZip(data []byte) (map[string]*zip.File, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidOfficeArchive, err)
	}
	entries := make(map[string]*zip.File, len(zr.File))
	for _, f := range zr.File {
		entries[strings.TrimPrefix(path.Clean(strings.ReplaceAll(f.Name, "\\", "/")), "/")] = f
	}
	return entries, nil
}

func readBoundedZipEntry(f *zip.File, maxBytes int64) ([]byte, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxOfficeEntryBytes
	}
	if f.UncompressedSize64 > uint64(maxBytes) {
		return nil, fmt.Errorf("%w: %s", ErrOfficeEntryTooLarge, f.Name)
	}
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("%w: %s", ErrOfficeEntryTooLarge, f.Name)
	}
	return data, nil
}

type xlsxSheetRef struct {
	Name   string
	Target string
}

func extractXLSX(stem string, data []byte, maxEntryBytes int64) (*ExtractedDoc, error) {
	entries, err := openOfficeZip(data)
	if err != nil {
		return nil, err
	}
	var sharedStrings []string
	if ssFile, ok := entries["xl/sharedStrings.xml"]; ok {
		ssBytes, err := readBoundedZipEntry(ssFile, maxEntryBytes)
		if err != nil {
			return nil, err
		}
		if sharedStrings, err = parseSharedStrings(ssBytes); err != nil {
			return nil, err
		}
	}
	sheets, err := resolveXLSXSheets(entries, maxEntryBytes)
	if err != nil {
		return nil, err
	}

	var sb strings.Builder
	sb.WriteString("# " + stem + "\n")
	for _, sheet := range sheets {
		sf, ok := entries[sheet.Target]
		if !ok {
			continue
		}
		sheetBytes, err := readBoundedZipEntry(sf, maxEntryBytes)
		if err != nil {
			return nil, err
		}
		rows, err := parseWorksheetRows(sheetBytes, sharedStrings)
		if err != nil {
			return nil, err
		}
		if rows = trimEmptyRows(rows); len(rows) > 0 {
			sb.WriteString("\n## Sheet: " + sheet.Name + "\n\n")
			writeMarkdownTable(&sb, rows)
		}
	}
	return finalizeDoc(stem, sb.String()), nil
}

func resolveXLSXSheets(entries map[string]*zip.File, maxEntryBytes int64) ([]xlsxSheetRef, error) {
	rels := map[string]string{}
	if relFile, ok := entries["xl/_rels/workbook.xml.rels"]; ok {
		b, err := readBoundedZipEntry(relFile, maxEntryBytes)
		if err != nil {
			return nil, err
		}
		rels = parseWorkbookRels(b)
	}
	if wbFile, ok := entries["xl/workbook.xml"]; ok {
		b, err := readBoundedZipEntry(wbFile, maxEntryBytes)
		if err != nil {
			return nil, err
		}
		if sheets := parseWorkbookSheets(b, rels); len(sheets) > 0 {
			return sheets, nil
		}
	}
	var fallback []string
	for name := range entries {
		if strings.HasPrefix(name, "xl/worksheets/sheet") && strings.HasSuffix(name, ".xml") {
			fallback = append(fallback, name)
		}
	}
	sort.Strings(fallback)
	sheets := make([]xlsxSheetRef, len(fallback))
	for i, target := range fallback {
		sheets[i] = xlsxSheetRef{Name: fmt.Sprintf("Sheet%d", i+1), Target: target}
	}
	return sheets, nil
}

func parseWorkbookRels(data []byte) map[string]string {
	rels := map[string]string{}
	dec := xml.NewDecoder(bytes.NewReader(data))
	for tok, err := dec.Token(); err == nil; tok, err = dec.Token() {
		se, ok := tok.(xml.StartElement)
		if !ok || se.Name.Local != "Relationship" {
			continue
		}
		id, target := xmlAttr(se.Attr, "Id"), strings.ReplaceAll(xmlAttr(se.Attr, "Target"), "\\", "/")
		if id == "" || target == "" {
			continue
		}
		if strings.HasPrefix(target, "/") {
			target = strings.TrimPrefix(path.Clean(target), "/")
		} else {
			target = strings.TrimPrefix(path.Clean("xl/"+target), "/")
		}
		rels[id] = target
	}
	return rels
}

func parseWorkbookSheets(data []byte, rels map[string]string) []xlsxSheetRef {
	var sheets []xlsxSheetRef
	dec := xml.NewDecoder(bytes.NewReader(data))
	for idx := 0; ; {
		tok, err := dec.Token()
		if err != nil {
			return sheets
		}
		se, ok := tok.(xml.StartElement)
		if !ok || se.Name.Local != "sheet" {
			continue
		}
		idx++
		name, target := xmlAttr(se.Attr, "name"), rels[xmlAttr(se.Attr, "id")]
		if name == "" {
			name = fmt.Sprintf("Sheet%d", idx)
		}
		if target == "" {
			target = fmt.Sprintf("xl/worksheets/sheet%d.xml", idx)
		}
		sheets = append(sheets, xlsxSheetRef{Name: name, Target: target})
	}
}

func parseSharedStrings(data []byte) ([]string, error) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	var out []string
	var inSI, inT bool
	var cur strings.Builder
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			return out, nil
		}
		if err != nil {
			return nil, fmt.Errorf("%w: sharedStrings: %v", ErrInvalidOfficeArchive, err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if t.Name.Local == "si" {
				inSI = true
				cur.Reset()
			} else if t.Name.Local == "t" && inSI {
				inT = true
			}
		case xml.CharData:
			if inSI && inT {
				cur.Write(t)
			}
		case xml.EndElement:
			if t.Name.Local == "t" {
				inT = false
			} else if t.Name.Local == "si" {
				out, inSI = append(out, cur.String()), false
			}
		}
	}
}

func parseWorksheetRows(data []byte, sharedStrings []string) ([][]string, error) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	var rows [][]string
	var curRow []string
	var inRow, inCell, inVal, inInlineT bool
	var cellType string
	var cellCol int
	var valBuf strings.Builder
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			return rows, nil
		}
		if err != nil {
			return nil, fmt.Errorf("%w: worksheet: %v", ErrInvalidOfficeArchive, err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "row":
				inRow, curRow = true, nil
			case "c":
				if inRow {
					inCell, cellType = true, xmlAttr(t.Attr, "t")
					cellCol = parseCellColIndex(xmlAttr(t.Attr, "r"), len(curRow))
					valBuf.Reset()
				}
			case "v":
				inVal = inCell
			case "t":
				inInlineT = inCell && cellType == "inlineStr"
			}
		case xml.CharData:
			if inVal || inInlineT {
				valBuf.Write(t)
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "v":
				inVal = false
			case "t":
				inInlineT = false
			case "c":
				if inCell {
					for len(curRow) <= cellCol {
						curRow = append(curRow, "")
					}
					curRow[cellCol], inCell = decodeCellValue(cellType, valBuf.String(), sharedStrings), false
				}
			case "row":
				if inRow {
					rows, inRow = append(rows, curRow), false
				}
			}
		}
	}
}

func decodeCellValue(cellType, raw string, sharedStrings []string) string {
	switch cellType {
	case "s":
		if idx, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil && idx >= 0 && idx < len(sharedStrings) {
			return sharedStrings[idx]
		}
	case "b":
		if strings.TrimSpace(raw) == "1" {
			return "TRUE"
		}
		return "FALSE"
	}
	return raw
}

func parseCellColIndex(ref string, fallback int) int {
	col, found := 0, false
	for i := 0; i < len(ref); i++ {
		ch := ref[i]
		if ch >= 'A' && ch <= 'Z' {
			col, found = col*26+int(ch-'A'+1), true
		} else if ch >= 'a' && ch <= 'z' {
			col, found = col*26+int(ch-'a'+1), true
		} else {
			break
		}
	}
	if !found || col <= 0 {
		return fallback
	}
	return col - 1
}

func trimEmptyRows(rows [][]string) [][]string {
	var out [][]string
	for _, r := range rows {
		for _, cell := range r {
			if strings.TrimSpace(cell) != "" {
				out = append(out, r)
				break
			}
		}
	}
	return out
}

func extractDOCX(stem string, data []byte, maxEntryBytes int64) (*ExtractedDoc, error) {
	entries, err := openOfficeZip(data)
	if err != nil {
		return nil, err
	}
	docFile, ok := entries["word/document.xml"]
	if !ok {
		return nil, fmt.Errorf("%w: missing word/document.xml", ErrInvalidOfficeArchive)
	}
	docBytes, err := readBoundedZipEntry(docFile, maxEntryBytes)
	if err != nil {
		return nil, err
	}
	md, err := parseDOCXDocument(docBytes)
	if err != nil {
		return nil, err
	}
	if !strings.HasPrefix(strings.TrimSpace(md), "#") {
		md = "# " + stem + "\n\n" + md
	}
	return extractMarkdown(stem, md), nil
}

type docxParser struct {
	sb, paraBuf            strings.Builder
	tableRows              [][]string
	curRow, cellParas      []string
	paraStyle              string
	inTable, inCell        bool
	inPara, inText, isList bool
}

func parseDOCXDocument(data []byte) (string, error) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	var p docxParser
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			return strings.TrimSpace(p.sb.String()) + "\n", nil
		}
		if err != nil {
			return "", fmt.Errorf("%w: document.xml: %v", ErrInvalidOfficeArchive, err)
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
}

func (p *docxParser) handleStart(t xml.StartElement) {
	switch t.Name.Local {
	case "tbl":
		p.inTable, p.tableRows = true, nil
	case "tr":
		p.curRow = nil
	case "tc":
		p.inCell, p.cellParas = p.inTable, nil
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
	case "br":
		if p.inPara {
			p.paraBuf.WriteByte('\n')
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
		if p.inCell {
			p.curRow, p.inCell = append(p.curRow, strings.Join(p.cellParas, " ")), false
		}
	case "tr":
		if p.inTable && len(p.curRow) > 0 {
			p.tableRows = append(p.tableRows, p.curRow)
		}
	case "tbl":
		if p.inTable {
			if rows := trimEmptyRows(p.tableRows); len(rows) > 0 {
				writeMarkdownTable(&p.sb, rows)
				p.sb.WriteByte('\n')
			}
			p.inTable = false
		}
	}
}

func (p *docxParser) flushParagraph() {
	text := strings.TrimSpace(p.paraBuf.String())
	p.paraBuf.Reset()
	if text == "" {
		return
	}
	if p.inCell {
		p.cellParas = append(p.cellParas, text)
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
