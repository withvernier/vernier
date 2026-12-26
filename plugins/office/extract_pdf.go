package office

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/dslipak/pdf"
	"vernier/pkg/pluginapi"
)

// PDFConverter abstracts PDF-to-text conversion for pdftotext or custom backends.
type PDFConverter interface {
	ConvertPDF(ctx context.Context, filePath string) (string, error)
}

// PDFToTextConverter executes local pdftotext with strict timeout and output limits.
type PDFToTextConverter struct {
	Binary         string
	Timeout        time.Duration
	MaxOutputBytes int
}

// DefaultPDFToTextConverter returns a PDFToTextConverter with safe defaults.
func DefaultPDFToTextConverter() *PDFToTextConverter {
	return &PDFToTextConverter{
		Binary:         "pdftotext",
		Timeout:        DefaultPDFTimeout,
		MaxOutputBytes: DefaultPDFMaxOutputBytes,
	}
}

// ConvertPDF runs `pdftotext -layout -enc UTF-8 <filePath> -` within timeout and size caps.
func (c *PDFToTextConverter) ConvertPDF(ctx context.Context, filePath string) (string, error) {
	bin := strings.TrimSpace(c.Binary)
	if bin == "" {
		bin = "pdftotext"
	}
	resolved, err := exec.LookPath(bin)
	if err != nil {
		return "", fmt.Errorf("%w: %s not found on PATH", ErrPDFConverterUnavailable, bin)
	}
	timeout, maxBytes := c.Timeout, c.MaxOutputBytes
	if timeout <= 0 {
		timeout = DefaultPDFTimeout
	}
	if maxBytes <= 0 {
		maxBytes = DefaultPDFMaxOutputBytes
	}

	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, resolved, "-layout", "-enc", "UTF-8", filePath, "-")
	stdout := boundedBuffer{limit: maxBytes}
	var stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if stdout.exceeded {
			return "", ErrPDFOutputTooLarge
		}
		if runCtx.Err() != nil {
			return "", fmt.Errorf("office: pdftotext timed out: %w", runCtx.Err())
		}
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return "", fmt.Errorf("office: pdftotext failed: %s (%w)", msg, err)
		}
		return "", fmt.Errorf("office: pdftotext failed: %w", err)
	}
	return stdout.buf.String(), nil
}

type boundedBuffer struct {
	buf      bytes.Buffer
	limit    int
	exceeded bool
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	if b.buf.Len()+len(p) > b.limit {
		b.exceeded = true
		return 0, ErrPDFOutputTooLarge
	}
	return b.buf.Write(p)
}

func extractPDFBytes(ctx context.Context, stem string, data []byte, conv PDFConverter, tempDir string, maxOutputBytes int) (pluginapi.DocumentExtractResult, error) {
	if conv == nil {
		conv = DefaultPDFToTextConverter()
	}
	tmp, err := os.CreateTemp(tempDir, "vrn-office-*.pdf")
	if err != nil {
		return pluginapi.DocumentExtractResult{}, err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return pluginapi.DocumentExtractResult{}, err
	}
	if err := tmp.Close(); err != nil {
		return pluginapi.DocumentExtractResult{}, err
	}

	var warnings []string
	rawText, err := conv.ConvertPDF(ctx, tmpPath)
	if ctx.Err() != nil {
		return pluginapi.DocumentExtractResult{}, ctx.Err()
	}
	if errors.Is(err, ErrPDFConverterUnavailable) {
		limit := maxOutputBytes
		if c, ok := conv.(*PDFToTextConverter); ok && c.MaxOutputBytes > 0 {
			limit = c.MaxOutputBytes
		}
		text, fallbackErr := readPDFText(ctx, data, limit)
		if fallbackErr != nil {
			return pluginapi.DocumentExtractResult{}, errors.Join(err, fallbackErr)
		}
		rawText, err = text, nil
		warnings = append(warnings, "pdftotext unavailable; extracted with pure-Go PDF fallback")
	}
	if err != nil {
		return pluginapi.DocumentExtractResult{}, err
	}

	var sb strings.Builder
	sb.WriteString("# " + stem + "\n")
	for i, page := range strings.Split(normalizeText(rawText), "\f") {
		if trimmed := strings.TrimSpace(page); trimmed != "" {
			fmt.Fprintf(&sb, "\n## Page %d\n\n%s\n", i+1, trimmed)
		}
	}
	return finalizeResult(stem, sb.String(), false, warnings), nil
}

// readPDFText extracts page-separated UTF-8 text via github.com/dslipak/pdf
// with panic recovery and strict output byte capping.
func readPDFText(ctx context.Context, data []byte, maxBytes int) (out string, err error) {
	if maxBytes <= 0 {
		maxBytes = DefaultPDFMaxOutputBytes
	}
	defer func() {
		if recovered := recover(); recovered != nil {
			out, err = "", fmt.Errorf("office: read PDF: %v", recovered)
		}
	}()
	reader, err := pdf.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", fmt.Errorf("office: read PDF: %w", err)
	}
	var text strings.Builder
	for i, pages := 1, reader.NumPage(); i <= pages; i++ {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		page := reader.Page(i)
		if page.V.IsNull() {
			return "", fmt.Errorf("office: PDF page %d missing", i)
		}
		pageText, err := pdfPageText(page)
		if err != nil {
			return "", fmt.Errorf("office: read PDF page %d: %w", i, err)
		}
		sepBytes := 0
		if i > 1 {
			sepBytes = 1
		}
		if len(pageText) > maxBytes-text.Len()-sepBytes {
			return "", ErrPDFOutputTooLarge
		}
		if i > 1 {
			text.WriteByte('\f')
		}
		text.WriteString(pageText)
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return text.String(), nil
}

func pdfPageText(page pdf.Page) (string, error) {
	switch page.V.Key("Contents").Kind() {
	case pdf.Null:
		return "", nil
	case pdf.Array:
		var text strings.Builder
		var y float64
		for i, glyph := range page.Content().Text {
			if i > 0 && glyph.Y != y {
				text.WriteByte('\n')
			}
			text.WriteString(glyph.S)
			y = glyph.Y
		}
		return text.String(), nil
	default:
		return page.GetPlainText(nil)
	}
}
