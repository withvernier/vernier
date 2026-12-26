package rag

import (
	"context"
	"errors"
	"fmt"
	"path"
	"reflect"
	"strings"
)

// BinaryExtractor abstracts extraction of binary document formats (such as PDF,
// DOCX, XLSX, PPTX) behind a narrow Core seam so callers can swap between
// in-process parsers and an out-of-process plugin (vrn-plugin-office).
type BinaryExtractor interface {
	SupportsExt(ext string) bool
	ExtractBinary(ctx context.Context, relPath string, data []byte, opts ExtractOptions) (*ExtractedDoc, error)
}

// BuiltinBinaryExtractor is the default in-process BinaryExtractor for .xlsx,
// .docx, and .pdf documents.
type BuiltinBinaryExtractor struct{}

var (
	_ BinaryExtractor = BuiltinBinaryExtractor{}
	_ BinaryExtractor = (*BuiltinBinaryExtractor)(nil)
)

// DefaultBinaryExtractor returns the default in-process BinaryExtractor.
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

// ExtractBinary extracts normalized Markdown for .xlsx, .docx, and .pdf bytes.
func (BuiltinBinaryExtractor) ExtractBinary(ctx context.Context, relPath string, data []byte, opts ExtractOptions) (*ExtractedDoc, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ext, stem := normalizeExt(path.Ext(relPath)), fileTitleStem(relPath)
	switch ext {
	case ".xlsx":
		return extractXLSX(stem, data, opts.MaxOfficeEntryBytes)
	case ".docx":
		return extractDOCX(stem, data, opts.MaxOfficeEntryBytes)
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
