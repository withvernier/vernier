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
	"strings"

	"github.com/xuri/excelize/v2"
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
	book := excelize.NewFile(excelize.Options{RawCellValue: true})
	defer book.Close()
	// Use a single worksheet slot for the validated parts. Excelize otherwise
	// opens unrelated ZIP entries and requires metadata that some exports omit.
	book.Sheet.Delete(xlsxReadSheetPath)
	sharedStringCount, err := loadXLSXSharedStrings(book, entries["xl/sharedStrings.xml"], maxEntryBytes)
	if err != nil {
		return nil, err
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
		rows, err := readXLSXRows(book, sheetBytes, sharedStringCount)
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
