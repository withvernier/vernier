package rag

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"iter"
	"math"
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

// XML errors can quote arbitrary document text. Expose a stable part label
// and location while keeping the original cause available to errors.Is/As.
type officeReadError struct {
	part  string
	cause error
}

func (e *officeReadError) Error() string {
	var syntax *xml.SyntaxError
	if errors.As(e.cause, &syntax) {
		return fmt.Sprintf("%s: malformed %s at line %d", ErrInvalidOfficeArchive, e.part, syntax.Line)
	}
	switch {
	case errors.Is(e.cause, zip.ErrChecksum):
		return fmt.Sprintf("%s: checksum mismatch in %s", ErrInvalidOfficeArchive, e.part)
	case errors.Is(e.cause, io.ErrUnexpectedEOF):
		return fmt.Sprintf("%s: empty or truncated %s", ErrInvalidOfficeArchive, e.part)
	}
	return fmt.Sprintf("%s: cannot read %s", ErrInvalidOfficeArchive, e.part)
}

func (e *officeReadError) Unwrap() []error { return []error{ErrInvalidOfficeArchive, e.cause} }

// Token streams can contain zero or multiple roots. Office parts require one.
func officeXML(data []byte, part, root string) iter.Seq2[xml.Token, error] {
	return func(yield func(xml.Token, error) bool) {
		dec := xml.NewDecoder(bytes.NewReader(bytes.TrimPrefix(data, []byte("\uFEFF"))))
		seen, depth := false, 0
		for {
			tok, err := dec.Token()
			if err == io.EOF {
				if !seen {
					yield(nil, &officeReadError{part, io.ErrUnexpectedEOF})
				}
				return
			}
			if err != nil {
				yield(nil, &officeReadError{part, err})
				return
			}
			switch t := tok.(type) {
			case xml.StartElement:
				if depth == 0 && (seen || t.Name.Local != root) {
					yield(nil, fmt.Errorf("%w: unexpected root in %s", ErrInvalidOfficeArchive, part))
					return
				}
				seen = true
				depth++
			case xml.EndElement:
				depth--
			case xml.CharData:
				if depth == 0 && len(bytes.TrimSpace(t)) > 0 {
					yield(nil, fmt.Errorf("%w: stray text in %s", ErrInvalidOfficeArchive, part))
					return
				}
			}
			if !yield(tok, nil) {
				return
			}
		}
	}
}

func openOfficeZip(data []byte) (map[string]*zip.File, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, &officeReadError{"ZIP directory", err}
	}
	entries := make(map[string]*zip.File, len(zr.File))
	for _, f := range zr.File {
		entries[strings.TrimPrefix(path.Clean(strings.ReplaceAll(f.Name, "\\", "/")), "/")] = f
	}
	return entries, nil
}

func readBoundedZipEntry(f *zip.File, maxBytes int64, part string) ([]byte, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxOfficeEntryBytes
	}
	if f.UncompressedSize64 > uint64(maxBytes) {
		return nil, fmt.Errorf("%w: %s", ErrOfficeEntryTooLarge, part)
	}
	rc, err := f.Open()
	if err != nil {
		return nil, &officeReadError{part, err}
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, min(maxBytes, math.MaxInt64-1)+1))
	if err != nil {
		return nil, &officeReadError{part, err}
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("%w: %s", ErrOfficeEntryTooLarge, part)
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
		ssBytes, err := readBoundedZipEntry(ssFile, maxEntryBytes, "sharedStrings.xml")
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
	for i, sheet := range sheets {
		sf, ok := entries[sheet.Target]
		if !ok {
			return nil, fmt.Errorf("%w: missing worksheet %d: %w", ErrInvalidOfficeArchive, i+1, fs.ErrNotExist)
		}
		sheetBytes, err := readBoundedZipEntry(sf, maxEntryBytes, fmt.Sprintf("worksheet %d", i+1))
		if err != nil {
			return nil, err
		}
		// A chart sheet can coexist with tabular worksheets and has no sheetData.
		if strings.HasPrefix(sheet.Target, "xl/chartsheets/") {
			for _, err := range officeXML(sheetBytes, "chartsheet", "chartsheet") {
				if err != nil {
					return nil, err
				}
			}
			continue
		}
		rows, err := parseWorksheetRows(sheetBytes, sharedStrings)
		if err != nil {
			return nil, fmt.Errorf("sheet %d: %w", i+1, err)
		}
		if rows = trimEmptyRows(rows); len(rows) > 0 {
			sb.WriteString("\n## Sheet: " + sheet.Name + "\n\n")
			writeMarkdownTable(&sb, rows)
		}
	}
	return finalizeDoc(stem, sb.String()), nil
}

func resolveXLSXSheets(entries map[string]*zip.File, maxEntryBytes int64) ([]xlsxSheetRef, error) {
	var rels map[string]string
	if relFile, ok := entries["xl/_rels/workbook.xml.rels"]; ok {
		b, err := readBoundedZipEntry(relFile, maxEntryBytes, "workbook.xml.rels")
		if err != nil {
			return nil, err
		}
		rels, err = parseWorkbookRels(b)
		if err != nil {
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
	sort.Strings(fallback)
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
			target = strings.TrimPrefix(path.Clean(target), "/")
		} else {
			target = strings.TrimPrefix(path.Clean("xl/"+target), "/")
		}
		rels[id] = target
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

func parseSharedStrings(data []byte) ([]string, error) {
	var out []string
	var inSI, inT bool
	var rPhDepth int
	var cur, tBuf strings.Builder
	for tok, err := range officeXML(data, "sharedStrings.xml", "sst") {
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "si":
				inSI, rPhDepth = true, 0
				cur.Reset()
			case "rPh":
				if inSI {
					rPhDepth++
				}
			case "t":
				if inSI && rPhDepth == 0 {
					inT = true
					tBuf.Reset()
				}
			}
		case xml.CharData:
			if inSI && inT {
				tBuf.Write(t)
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "t":
				if inT {
					cur.WriteString(decodeOpenXMLEscapes(tBuf.String()))
					inT = false
				}
			case "rPh":
				if rPhDepth > 0 {
					rPhDepth--
				}
			case "si":
				out, inSI, rPhDepth = append(out, cur.String()), false, 0
			}
		}
	}
	return out, nil
}

type worksheetParser struct {
	sharedStrings               []string
	rows                        [][]string
	curRow                      []string
	hasSheetData, inRow, inCell bool
	inVal, inInlineT            bool
	cellType                    string
	cellCol, rPhDepth           int
	valBuf, tBuf                strings.Builder
}

func parseWorksheetRows(data []byte, sharedStrings []string) ([][]string, error) {
	p := worksheetParser{sharedStrings: sharedStrings}
	for tok, err := range officeXML(data, "worksheet", "worksheet") {
		if err != nil {
			return nil, err
		}
		if err := p.step(tok); err != nil {
			return nil, err
		}
	}
	if !p.hasSheetData && len(p.rows) == 0 {
		return nil, fmt.Errorf("%w: missing worksheet data", ErrInvalidOfficeArchive)
	}
	return p.rows, nil
}

func (p *worksheetParser) step(tok xml.Token) error {
	switch t := tok.(type) {
	case xml.StartElement:
		return p.handleStart(t)
	case xml.CharData:
		if p.inVal {
			p.valBuf.Write(t)
		} else if p.inInlineT {
			p.tBuf.Write(t)
		}
	case xml.EndElement:
		return p.handleEnd(t.Name.Local)
	}
	return nil
}

func (p *worksheetParser) handleStart(t xml.StartElement) error {
	switch t.Name.Local {
	case "sheetData":
		p.hasSheetData = true
	case "row":
		if p.inRow {
			return fmt.Errorf("%w: nested worksheet rows", ErrInvalidOfficeArchive)
		}
		p.inRow, p.curRow = true, nil
	case "c":
		return p.startCell(t.Attr)
	case "v":
		p.inVal = p.inCell
	case "rPh":
		if p.inCell && p.cellType == "inlineStr" {
			p.rPhDepth++
		}
	case "t":
		if p.inCell && p.cellType == "inlineStr" && p.rPhDepth == 0 {
			p.inInlineT = true
			p.tBuf.Reset()
		}
	}
	return nil
}

func (p *worksheetParser) startCell(attrs []xml.Attr) error {
	if !p.inRow || p.inCell {
		return fmt.Errorf("%w: misplaced worksheet cell", ErrInvalidOfficeArchive)
	}
	p.inCell, p.cellType, p.rPhDepth = true, xmlAttr(attrs, "t"), 0
	p.cellCol = parseCellColIndex(xmlAttr(attrs, "r"), len(p.curRow))
	if p.cellCol < 0 || p.cellCol >= maxSheetColumns {
		return fmt.Errorf("%w: invalid worksheet cell reference in row %d", ErrInvalidOfficeArchive, len(p.rows)+1)
	}
	p.valBuf.Reset()
	p.tBuf.Reset()
	return nil
}

func (p *worksheetParser) handleEnd(local string) error {
	switch local {
	case "v":
		p.inVal = false
	case "t":
		if p.inInlineT {
			p.valBuf.WriteString(decodeOpenXMLEscapes(p.tBuf.String()))
			p.inInlineT = false
		}
	case "rPh":
		if p.rPhDepth > 0 {
			p.rPhDepth--
		}
	case "c":
		return p.finishCell()
	case "row":
		if p.inRow {
			p.rows, p.inRow = append(p.rows, p.curRow), false
		}
	}
	return nil
}

func (p *worksheetParser) finishCell() error {
	if !p.inCell {
		return nil
	}
	for len(p.curRow) <= p.cellCol {
		p.curRow = append(p.curRow, "")
	}
	value, err := decodeCellValue(p.cellType, p.valBuf.String(), p.sharedStrings)
	if err != nil {
		return fmt.Errorf("worksheet row %d column %d: %w", len(p.rows)+1, p.cellCol+1, err)
	}
	p.curRow[p.cellCol], p.inCell, p.rPhDepth = value, false, 0
	return nil
}

func decodeCellValue(cellType, raw string, sharedStrings []string) (string, error) {
	// A styled blank cell may carry a type but no cached value.
	if raw == "" {
		return "", nil
	}
	switch cellType {
	case "s":
		idx, err := strconv.Atoi(strings.TrimSpace(raw))
		if err != nil {
			return "", &officeReadError{"worksheet shared string index", err}
		}
		if idx < 0 || idx >= len(sharedStrings) {
			return "", fmt.Errorf("%w: invalid shared string reference", ErrInvalidOfficeArchive)
		}
		return sharedStrings[idx], nil
	case "b":
		switch strings.TrimSpace(raw) {
		case "true", "1":
			return "TRUE", nil
		case "false", "0":
			return "FALSE", nil
		default:
			return "", fmt.Errorf("%w: invalid boolean", ErrInvalidOfficeArchive)
		}
	case "str":
		return decodeOpenXMLEscapes(raw), nil
	}
	return raw, nil
}

const maxSheetColumns = 16384 // XLSX column XFD.

func parseCellColIndex(ref string, fallback int) int {
	if ref == "" {
		return fallback
	}
	col := 0
	for i := 0; i < len(ref); i++ {
		ch := ref[i]
		switch {
		case 'A' <= ch && ch <= 'Z':
			col = col*26 + int(ch-'A'+1)
		case 'a' <= ch && ch <= 'z':
			col = col*26 + int(ch-'a'+1)
		default:
			row, err := strconv.ParseUint(ref[i:], 10, 32)
			if err != nil || row == 0 || row > 1048576 {
				return -1
			}
			return col - 1
		}
		if col > maxSheetColumns {
			return -1
		}
	}
	return -1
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
		return nil, fmt.Errorf("%w: missing word/document.xml: %w", ErrInvalidOfficeArchive, fs.ErrNotExist)
	}
	docBytes, err := readBoundedZipEntry(docFile, maxEntryBytes, "word/document.xml")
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
