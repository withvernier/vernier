// Package office implements the official out-of-process vrn-plugin-office
// document extractor for XLSX, DOCX, and PDF files over pkg/pluginapi.
package office

import (
	"archive/zip"
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"iter"
	"math"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"vernier/pkg/pluginapi"
)

//go:embed manifest.json
var manifestJSON []byte

const (
	// DefaultMaxOfficeEntryBytes caps uncompressed bytes per Office ZIP entry (32 MiB).
	DefaultMaxOfficeEntryBytes int64 = 32 * 1024 * 1024
	// DefaultPDFTimeout bounds external pdftotext execution.
	DefaultPDFTimeout = 15 * time.Second
	// DefaultPDFMaxOutputBytes caps extracted PDF text size (4 MiB).
	DefaultPDFMaxOutputBytes = 4 * 1024 * 1024

	// Typed JSON-RPC 2.0 application error codes for document/extract.
	ErrCodeUnsupportedFormat       = -32101
	ErrCodeOfficeEntryTooLarge     = -32102
	ErrCodeInvalidOfficeArchive    = -32103
	ErrCodePDFConverterUnavailable = -32104
	ErrCodePDFOutputTooLarge       = -32105
)

var (
	// ErrUnsupportedFormat indicates the file extension is not supported by this plugin.
	ErrUnsupportedFormat = errors.New("office: unsupported document format")
	// ErrOfficeEntryTooLarge guards against zip bombs in .xlsx/.docx archives.
	ErrOfficeEntryTooLarge = errors.New("office: archive entry exceeds max uncompressed size")
	// ErrInvalidOfficeArchive indicates malformed or incomplete Office ZIP/XML contents.
	ErrInvalidOfficeArchive = errors.New("office: invalid office archive")
	// ErrPDFConverterUnavailable indicates pdftotext is unavailable and fallback failed.
	ErrPDFConverterUnavailable = errors.New("office: pdf converter unavailable")
	// ErrPDFOutputTooLarge indicates extracted PDF text exceeded the configured cap.
	ErrPDFOutputTooLarge = errors.New("office: pdf output exceeds max size")
)

// LoadManifest parses and validates the embedded Manifest v1 JSON.
func LoadManifest() (pluginapi.Manifest, error) { return pluginapi.ParseManifest(manifestJSON) }

// Config holds runtime settings for Office and PDF extraction.
type Config struct {
	MaxEntryBytes     int64
	PDFTimeout        time.Duration
	PDFMaxOutputBytes int
	PDFToTextBinary   string
	TempDir           string
	AllowedRoot       string
}

// DefaultConfig returns safe default extraction limits.
func DefaultConfig() Config {
	return Config{
		MaxEntryBytes: DefaultMaxOfficeEntryBytes, PDFTimeout: DefaultPDFTimeout,
		PDFMaxOutputBytes: DefaultPDFMaxOutputBytes, PDFToTextBinary: "pdftotext",
	}
}

// Extractor handles document/extract RPC calls for .xlsx, .docx, and .pdf files.
type Extractor struct {
	mu           sync.RWMutex
	cfg          Config
	pdfConverter PDFConverter
}

// NewExtractor constructs an Extractor with DefaultConfig.
func NewExtractor() *Extractor { return &Extractor{cfg: DefaultConfig()} }

// SetConfig replaces the active extraction configuration.
func (e *Extractor) SetConfig(cfg Config) { e.mu.Lock(); e.cfg = normalizeConfig(cfg); e.mu.Unlock() }

// SetPDFConverter overrides the PDF converter backend (primarily for tests).
func (e *Extractor) SetPDFConverter(conv PDFConverter) { e.mu.Lock(); e.pdfConverter = conv; e.mu.Unlock() }

// Configure applies validated plugin/initialize settings to the extractor.
func (e *Extractor) Configure(_ context.Context, init pluginapi.InitContext) error {
	cfg := DefaultConfig()
	if n, ok := int64FromConfig(init.Config, "max_entry_bytes"); ok && n > 0 {
		cfg.MaxEntryBytes = n
	}
	if n, ok := int64FromConfig(init.Config, "pdf_timeout_seconds"); ok && n > 0 {
		cfg.PDFTimeout = time.Duration(n) * time.Second
	}
	if n, ok := int64FromConfig(init.Config, "pdf_max_output_bytes"); ok && n > 0 {
		cfg.PDFMaxOutputBytes = int(n)
	}
	if s, ok := init.Config["pdftotext_binary"].(string); ok && strings.TrimSpace(s) != "" {
		cfg.PDFToTextBinary = strings.TrimSpace(s)
	}
	if td := strings.TrimSpace(init.TempDir); td != "" {
		cfg.TempDir = td
	}
	e.SetConfig(cfg)
	return nil
}

// Health reports plugin readiness and whether external pdftotext is discoverable.
func (e *Extractor) Health(_ context.Context) (pluginapi.HealthResult, error) {
	cfg, _ := e.snapshot()
	_, err := exec.LookPath(cfg.PDFToTextBinary)
	return pluginapi.HealthResult{
		Status:  pluginapi.HealthStatusOK,
		Details: map[string]any{"formats": []string{".xlsx", ".docx", ".pdf"}, "pdftotext_available": err == nil},
	}, nil
}

// NewServer constructs a pluginapi.Server wired with manifest.json and document/extract.
func NewServer(ext *Extractor, opts ...pluginapi.ServerOptions) (*pluginapi.Server, error) {
	if ext == nil {
		ext = NewExtractor()
	}
	manifest, err := LoadManifest()
	if err != nil {
		return nil, err
	}
	var srvOpts pluginapi.ServerOptions
	if len(opts) > 0 {
		srvOpts = opts[0]
	}
	if srvOpts.OnInitialize == nil {
		srvOpts.OnInitialize = ext.Configure
	}
	if srvOpts.OnHealth == nil {
		srvOpts.OnHealth = ext.Health
	}
	srv, err := pluginapi.NewServer(manifest, srvOpts)
	if err != nil {
		return nil, err
	}
	if err := srv.Handle(pluginapi.MethodDocumentExtract, ext.HandleExtract); err != nil {
		return nil, err
	}
	return srv, nil
}

// HandleExtract implements the JSON-RPC 2.0 "document/extract" handler.
func (e *Extractor) HandleExtract(ctx context.Context, raw json.RawMessage) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var params pluginapi.DocumentExtractParams
	if err := decodeStrictParams(raw, &params); err != nil {
		return nil, pluginapi.NewRPCError(pluginapi.ErrCodeInvalidParams, fmt.Sprintf("invalid document/extract params: %v", err))
	}
	cfg, customConv := e.snapshot()
	maxBytes := params.MaxBytes
	if maxBytes <= 0 {
		maxBytes = pluginapi.DefaultMaxFileRefBytes
	}
	data, err := params.File.ReadAllVerified(cfg.AllowedRoot, maxBytes)
	if err != nil {
		return nil, err
	}
	name, ext := resolveFileNameAndExt(params.File)
	res, err := extractByExtension(ctx, name, ext, data, cfg, customConv)
	if err != nil {
		return nil, mapExtractError(err)
	}
	return res, nil
}

func extractByExtension(ctx context.Context, name, ext string, data []byte, cfg Config, customConv PDFConverter) (pluginapi.DocumentExtractResult, error) {
	if err := ctx.Err(); err != nil {
		return pluginapi.DocumentExtractResult{}, err
	}
	stem := fileTitleStem(name)
	switch ext {
	case ".xlsx":
		return extractXLSX(stem, data, cfg.MaxEntryBytes)
	case ".docx":
		return extractDOCX(stem, data, cfg.MaxEntryBytes)
	case ".pdf":
		conv := customConv
		if conv == nil {
			conv = &PDFToTextConverter{Binary: cfg.PDFToTextBinary, Timeout: cfg.PDFTimeout, MaxOutputBytes: cfg.PDFMaxOutputBytes}
		}
		return extractPDFBytes(ctx, stem, data, conv, cfg.TempDir, cfg.PDFMaxOutputBytes)
	default:
		return pluginapi.DocumentExtractResult{}, fmt.Errorf("%w: %s", ErrUnsupportedFormat, ext)
	}
}

func mapExtractError(err error) error {
	switch {
	case err == nil, errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return err
	case errors.Is(err, ErrUnsupportedFormat):
		return pluginapi.NewRPCError(ErrCodeUnsupportedFormat, err.Error())
	case errors.Is(err, ErrOfficeEntryTooLarge):
		return pluginapi.NewRPCError(ErrCodeOfficeEntryTooLarge, err.Error())
	case errors.Is(err, ErrInvalidOfficeArchive):
		return pluginapi.NewRPCError(ErrCodeInvalidOfficeArchive, err.Error())
	case errors.Is(err, ErrPDFOutputTooLarge):
		return pluginapi.NewRPCError(ErrCodePDFOutputTooLarge, err.Error())
	case errors.Is(err, ErrPDFConverterUnavailable):
		return pluginapi.NewRPCError(ErrCodePDFConverterUnavailable, err.Error())
	default:
		return err
	}
}

func (e *Extractor) snapshot() (Config, PDFConverter) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return normalizeConfig(e.cfg), e.pdfConverter
}

func normalizeConfig(cfg Config) Config {
	if cfg.MaxEntryBytes <= 0 {
		cfg.MaxEntryBytes = DefaultMaxOfficeEntryBytes
	}
	if cfg.PDFTimeout <= 0 {
		cfg.PDFTimeout = DefaultPDFTimeout
	}
	if cfg.PDFMaxOutputBytes <= 0 {
		cfg.PDFMaxOutputBytes = DefaultPDFMaxOutputBytes
	}
	if strings.TrimSpace(cfg.PDFToTextBinary) == "" {
		cfg.PDFToTextBinary = "pdftotext"
	}
	return cfg
}

func int64FromConfig(cfg map[string]any, key string) (int64, bool) {
	switch v := cfg[key].(type) {
	case float64:
		return int64(v), true
	case int:
		return int64(v), true
	case int64:
		return v, true
	case json.Number:
		n, err := v.Int64()
		return n, err == nil
	default:
		return 0, false
	}
}

func decodeStrictParams(raw json.RawMessage, dst any) error {
	if len(bytes.TrimSpace(raw)) == 0 {
		return errors.New("empty params")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return errors.New("trailing data in params")
	}
	return nil
}

func resolveFileNameAndExt(ref pluginapi.FileRef) (string, string) {
	name := strings.TrimSpace(ref.Filename)
	if name == "" {
		name = filepath.Base(ref.Path)
	}
	ext := strings.ToLower(strings.TrimSpace(ref.Extension))
	if ext == "" {
		ext = strings.ToLower(path.Ext(filepath.ToSlash(name)))
	}
	return name, ext
}

// officeReadError exposes a stable archive part label without leaking document text.
type officeReadError struct {
	part  string
	cause error
}

func (e *officeReadError) Error() string {
	var syntax *xml.SyntaxError
	if errors.As(e.cause, &syntax) {
		return fmt.Sprintf("%s: malformed %s at line %d", ErrInvalidOfficeArchive, e.part, syntax.Line)
	}
	if errors.Is(e.cause, zip.ErrChecksum) {
		return fmt.Sprintf("%s: checksum mismatch in %s", ErrInvalidOfficeArchive, e.part)
	}
	if errors.Is(e.cause, io.ErrUnexpectedEOF) {
		return fmt.Sprintf("%s: empty or truncated %s", ErrInvalidOfficeArchive, e.part)
	}
	return fmt.Sprintf("%s: cannot read %s", ErrInvalidOfficeArchive, e.part)
}

func (e *officeReadError) Unwrap() []error { return []error{ErrInvalidOfficeArchive, e.cause} }

// officeXML streams XML tokens while enforcing a single root element matching root.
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
				seen, depth = true, depth+1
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

func xmlAttr(attrs []xml.Attr, local string) string {
	for _, a := range attrs {
		if a.Name.Local == local {
			return a.Value
		}
	}
	return ""
}

// decodeOpenXMLEscapes decodes OOXML ST_Xstring _xHHHH_ escapes (including UTF-16 surrogates).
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
	v, err := strconv.ParseUint(s[2:6], 16, 16)
	return rune(v), err == nil
}

func normalizeText(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(strings.TrimPrefix(s, "\ufeff"), "\r\n", "\n"), "\r", "\n")
}

func fileTitleStem(relPath string) string {
	base := path.Base(filepath.ToSlash(relPath))
	if stem := strings.TrimSuffix(base, path.Ext(base)); stem != "" {
		return stem
	}
	return base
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

func writeMarkdownTable(sb *strings.Builder, rows [][]string) {
	cols := 0
	for _, row := range rows {
		cols = max(cols, len(row))
	}
	if len(rows) == 0 || cols == 0 {
		return
	}
	writeRow := func(cells []string) {
		sb.WriteByte('|')
		for i := range cols {
			val := ""
			if i < len(cells) {
				val = sanitizeTableCell(cells[i])
			}
			sb.WriteString(" " + val + " |")
		}
		sb.WriteByte('\n')
	}
	writeRow(rows[0])
	sb.WriteString("|" + strings.Repeat(" --- |", cols) + "\n")
	for _, row := range rows[1:] {
		writeRow(row)
	}
}

func sanitizeTableCell(cell string) string {
	cell = strings.ReplaceAll(strings.ReplaceAll(cell, "\r\n", " "), "\n", " ")
	return strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(cell, "\r", " "), "|", `\|`))
}

func finalizeResult(defaultTitle, markdown string, preferH1 bool, warnings []string) pluginapi.DocumentExtractResult {
	md := strings.TrimSpace(normalizeText(markdown)) + "\n"
	sections, toc := buildSectionsAndTOC(md)
	title := defaultTitle
	if preferH1 {
		for _, entry := range toc {
			if entry.Level == 1 && entry.Heading != "" {
				title = entry.Heading
				break
			}
		}
	}
	return pluginapi.DocumentExtractResult{Title: title, Markdown: md, Sections: sections, TOC: toc, Warnings: warnings}
}

type headingHit struct {
	level, offset        int
	heading, sectionPath string
}

func buildSectionsAndTOC(md string) ([]pluginapi.DocumentSection, []pluginapi.DocumentTOCEntry) {
	hits, total := scanATXHeadings(md), len(md)
	toc := make([]pluginapi.DocumentTOCEntry, len(hits))
	for i, h := range hits {
		end := total
		for j := i + 1; j < len(hits); j++ {
			if hits[j].level <= h.level {
				end = hits[j].offset
				break
			}
		}
		toc[i] = pluginapi.DocumentTOCEntry{Level: h.level, Heading: h.heading, SectionPath: h.sectionPath, ByteOffset: h.offset, ByteLen: end - h.offset}
	}
	if len(hits) == 0 {
		if c := strings.TrimSpace(md); c != "" {
			return []pluginapi.DocumentSection{{Content: c, ByteLen: total}}, toc
		}
		return nil, toc
	}
	var sections []pluginapi.DocumentSection
	if pre := strings.TrimSpace(md[:hits[0].offset]); pre != "" {
		sections = append(sections, pluginapi.DocumentSection{Content: pre, ByteLen: hits[0].offset})
	}
	for i, h := range hits {
		end := total
		if i+1 < len(hits) {
			end = hits[i+1].offset
		}
		sections = append(sections, pluginapi.DocumentSection{
			Level: h.level, Heading: h.heading, SectionPath: h.sectionPath,
			Content: strings.TrimSpace(md[h.offset:end]), ByteOffset: h.offset, ByteLen: end - h.offset,
		})
	}
	return sections, toc
}

func scanATXHeadings(md string) []headingHit {
	var hits []headingHit
	var stack [6]string
	var fence byte
	offset := 0
	for line := range strings.SplitSeq(md, "\n") {
		trimmed := strings.TrimLeft(line, " ")
		if len(line)-len(trimmed) <= 3 && (strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~")) {
			if fence == 0 {
				fence = trimmed[0]
			} else if trimmed[0] == fence {
				fence = 0
			}
		} else if fence == 0 {
			if level, heading, ok := parseATXHeadingLine(trimmed); ok {
				stack[level-1] = heading
				clear(stack[level:])
				hits = append(hits, headingHit{level, offset, heading, joinNonEmpty(stack[:level])})
			}
		}
		offset += len(line) + 1
	}
	return hits
}

func parseATXHeadingLine(line string) (int, string, bool) {
	level := 0
	for level < len(line) && level < 6 && line[level] == '#' {
		level++
	}
	if level == 0 || level >= len(line) || (line[level] != ' ' && line[level] != '\t') {
		return 0, "", false
	}
	heading := strings.TrimSpace(strings.TrimRight(strings.TrimSpace(line[level:]), "#"))
	return level, heading, heading != ""
}

func joinNonEmpty(items []string) string {
	parts := make([]string, 0, len(items))
	for _, s := range items {
		if s != "" {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, " > ")
}
