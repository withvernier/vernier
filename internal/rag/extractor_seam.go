package rag

import (
	"context"
	"errors"
	"fmt"
	"path"
	"reflect"
	"strings"
)

const (
	// DefaultMaxOfficeEntryBytes limits uncompressed bytes per ZIP entry (32 MiB).
	DefaultMaxOfficeEntryBytes int64 = 32 * 1024 * 1024
)

var (
	// ErrBinaryExtractorUnavailable indicates binary office extraction requires the out-of-process vrn-plugin-office plugin.
	ErrBinaryExtractorUnavailable = errors.New("rag: binary document extractor plugin unavailable (enable vrn-plugin-office)")
	// ErrOfficeEntryTooLarge guards against zip bombs in .xlsx/.docx archives.
	ErrOfficeEntryTooLarge = errors.New("rag: office archive entry exceeds max uncompressed size")
	// ErrInvalidOfficeArchive indicates malformed or incomplete Office ZIP contents.
	ErrInvalidOfficeArchive = errors.New("rag: invalid office archive")
)

// BinaryExtractor abstracts extraction of binary document formats (such as PDF,
// DOCX, XLSX, PPTX) behind a narrow Core seam so callers route binary formats
// to the out-of-process vrn-plugin-office plugin.
type BinaryExtractor interface {
	SupportsExt(ext string) bool
	ExtractBinary(ctx context.Context, relPath string, data []byte, opts ExtractOptions) (*ExtractedDoc, error)
}

// BuiltinBinaryExtractor is the Core fallback BinaryExtractor after ADR-0064 cutover:
// .pdf delegates to explicit opts.PDFConverter / pdftotext (without dslipak/pdf),
// while .xlsx and .docx fail closed with ErrBinaryExtractorUnavailable until
// vrn-plugin-office is enabled.
type BuiltinBinaryExtractor struct{}

var (
	_ BinaryExtractor = BuiltinBinaryExtractor{}
	_ BinaryExtractor = (*BuiltinBinaryExtractor)(nil)
)

// DefaultBinaryExtractor returns the default Core BinaryExtractor.
func DefaultBinaryExtractor() BinaryExtractor {
	return BuiltinBinaryExtractor{}
}

// IsBinaryExt reports whether ext is one of the built-in binary formats.
func IsBinaryExt(ext string) bool {
	switch normalizeExt(ext) {
	case ".xlsx", ".docx", ".pdf":
		return true
	default:
		return false
	}
}

// SupportsExt reports whether BuiltinBinaryExtractor handles ext.
func (BuiltinBinaryExtractor) SupportsExt(ext string) bool {
	return IsBinaryExt(ext)
}

// ExtractBinary extracts normalized Markdown for .pdf via opts.PDFConverter / pdftotext
// and fails closed for .xlsx and .docx when vrn-plugin-office is not attached.
func (BuiltinBinaryExtractor) ExtractBinary(ctx context.Context, relPath string, data []byte, opts ExtractOptions) (*ExtractedDoc, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ext, stem := normalizeExt(path.Ext(relPath)), fileTitleStem(relPath)
	switch ext {
	case ".xlsx", ".docx":
		return nil, fmt.Errorf("%w: %s (%w)", ErrBinaryExtractorUnavailable, ext, ErrUnsupportedFormat)
	case ".pdf":
		return extractPDFBytes(ctx, stem, data, opts.PDFConverter)
	default:
		return nil, fmt.Errorf("%w: %s", ErrUnsupportedFormat, ext)
	}
}

// NormalizeBinaryExtractor converts a nil interface or typed-nil implementation
// (for example (*BuiltinBinaryExtractor)(nil)) into an untyped nil BinaryExtractor.
func NormalizeBinaryExtractor(e BinaryExtractor) BinaryExtractor {
	if e == nil {
		return nil
	}
	v := reflect.ValueOf(e)
	switch v.Kind() {
	case reflect.Ptr, reflect.Interface, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan:
		if v.IsNil() {
			return nil
		}
	}
	return e
}

// HasBinaryExtractor reports whether e refers to a non-nil BinaryExtractor.
func HasBinaryExtractor(e BinaryExtractor) bool {
	return NormalizeBinaryExtractor(e) != nil
}

func extractBinaryWithSeam(ctx context.Context, relPath, ext string, data []byte, opts ExtractOptions) (*ExtractedDoc, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	extractor := NormalizeBinaryExtractor(opts.BinaryExtractor)
	if extractor == nil {
		extractor = DefaultBinaryExtractor()
	}
	normExt := normalizeExt(ext)
	if !extractor.SupportsExt(normExt) {
		return nil, fmt.Errorf("%w: %s", ErrUnsupportedFormat, ext)
	}
	doc, err := extractor.ExtractBinary(ctx, relPath, data, opts)
	if err != nil {
		return nil, err
	}
	if doc == nil {
		return nil, errors.New("rag: binary extractor returned nil document")
	}
	return doc, nil
}

func normalizeExt(ext string) string {
	return strings.ToLower(strings.TrimSpace(ext))
}
