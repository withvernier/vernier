package mail

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"vernier/pkg/pluginapi"
)

var (
	textAttachmentExts = map[string]struct{}{
		".txt": {}, ".md": {}, ".csv": {}, ".json": {}, ".yaml": {}, ".yml": {},
		".xml": {}, ".log": {}, ".sql": {}, ".diff": {}, ".patch": {}, ".eml": {},
	}
	officeAttachmentExts = map[string]struct{}{
		".pdf": {}, ".docx": {}, ".xlsx": {}, ".pptx": {},
	}
)

// FetchAttachment downloads one verified attachment into scratchDir and returns a FileRef,
// inline sanitized text (for text formats), or an ExtractHint for vernier.office (PDF/Office).
func (c *OWAClient) FetchAttachment(ctx context.Context, itemID, attachmentID, scratchDir string, includeInline bool) (FetchAttachmentResult, error) {
	meta, err := c.lookupAttachmentMeta(ctx, itemID, attachmentID, includeInline)
	if err != nil {
		return FetchAttachmentResult{}, err
	}
	stageDir := strings.TrimSpace(scratchDir)
	if stageDir == "" {
		stageDir = strings.TrimSpace(c.cfg.ScratchDir)
	}
	if stageDir == "" {
		return FetchAttachmentResult{}, &APIError{Kind: ErrorKindValidation, Message: "scratchDir не настроен для загрузки вложения"}
	}
	if err := os.MkdirAll(stageDir, 0o700); err != nil {
		return FetchAttachmentResult{}, fmt.Errorf("prepare scratch dir: %w", err)
	}

	safeName := sanitizeAttachmentFilename(meta.Name)
	stagedName := uniqueScratchFilename(safeName)
	stagedPath := filepath.Join(stageDir, stagedName)
	written, detectedMIME, err := c.downloadAttachmentToFile(ctx, meta.ID, stagedPath)
	if err != nil {
		_ = os.Remove(stagedPath)
		return FetchAttachmentResult{}, err
	}
	mimeType := firstNonEmpty(meta.ContentType, detectedMIME, mime.TypeByExtension(strings.ToLower(filepath.Ext(safeName))))
	ref, err := pluginapi.NewFileRef(stagedPath, mimeType)
	if err != nil {
		_ = os.Remove(stagedPath)
		return FetchAttachmentResult{}, fmt.Errorf("build attachment FileRef: %w", err)
	}
	ref.Filename = safeName
	meta.SizeBytes = written

	res := FetchAttachmentResult{
		ItemID:       strings.TrimSpace(itemID),
		AttachmentID: meta.ID,
		Meta:         meta,
		File:         &ref,
	}
	ext := strings.ToLower(filepath.Ext(safeName))
	if _, isText := textAttachmentExts[ext]; isText {
		if text, truncated, rErr := readBoundedUTF8Text(stagedPath, c.cfg.MaxBodyBytes); rErr == nil {
			res.TextContent = text
			res.TextTruncated = truncated
		}
	} else if _, isOffice := officeAttachmentExts[ext]; isOffice {
		res.ExtractHint = "vernier.office"
	}
	return res, nil
}

// SaveAttachment writes one verified attachment strictly inside Config.AttachmentExportDir
// using os.OpenRoot without path traversal or overwriting existing files.
// Fails closed when AttachmentExportDir is empty.
func (c *OWAClient) SaveAttachment(ctx context.Context, itemID, attachmentID string, includeInline bool) (SaveAttachmentResult, error) {
	exportDir := strings.TrimSpace(c.cfg.AttachmentExportDir)
	if exportDir == "" {
		return SaveAttachmentResult{}, &APIError{Kind: ErrorKindForbidden, Message: "attachment_export_dir не настроен; сохранение вложений на диск отключено"}
	}
	meta, err := c.lookupAttachmentMeta(ctx, itemID, attachmentID, includeInline)
	if err != nil {
		return SaveAttachmentResult{}, err
	}
	if err := os.MkdirAll(exportDir, 0o750); err != nil {
		return SaveAttachmentResult{}, fmt.Errorf("prepare export dir: %w", err)
	}
	root, err := os.OpenRoot(exportDir)
	if err != nil {
		return SaveAttachmentResult{}, fmt.Errorf("open export root: %w", err)
	}
	defer root.Close()

	safeName := sanitizeAttachmentFilename(meta.Name)
	f, finalName, err := createExclusiveInRoot(root, safeName)
	if err != nil {
		return SaveAttachmentResult{}, err
	}
	closed := false
	cleanup := func() {
		if !closed {
			_ = f.Close()
			closed = true
		}
		_ = root.Remove(finalName)
	}

	written, sumHex, detectedMIME, err := c.streamAttachment(ctx, meta.ID, f)
	if err != nil {
		cleanup()
		return SaveAttachmentResult{}, err
	}
	if err := f.Close(); err != nil {
		closed = true
		_ = root.Remove(finalName)
		return SaveAttachmentResult{}, fmt.Errorf("close exported attachment: %w", err)
	}
	closed = true

	mimeType := firstNonEmpty(meta.ContentType, detectedMIME, mime.TypeByExtension(strings.ToLower(filepath.Ext(finalName))))
	absDir, _ := filepath.Abs(exportDir)
	return SaveAttachmentResult{
		ItemID:       strings.TrimSpace(itemID),
		AttachmentID: meta.ID,
		Path:         filepath.Join(absDir, finalName),
		Filename:     finalName,
		SHA256:       sumHex,
		SizeBytes:    written,
		MIMEType:     mimeType,
	}, nil
}

func (c *OWAClient) lookupAttachmentMeta(ctx context.Context, itemID, attachmentID string, includeInline bool) (AttachmentMeta, error) {
	itemID = strings.TrimSpace(itemID)
	attachmentID = strings.TrimSpace(attachmentID)
	if itemID == "" || attachmentID == "" {
		return AttachmentMeta{}, &APIError{Kind: ErrorKindValidation, Message: "необходимо указать item_id и attachment_id"}
	}
	msg, err := c.serviceCall(ctx, "GetItem", map[string]any{
		"__type": "GetItemRequest:#Exchange",
		"ItemShape": map[string]any{
			"__type":               "ItemResponseShape:#Exchange",
			"BaseShape":            "IdOnly",
			"AdditionalProperties": []any{owaProp("Attachments")},
		},
		"ItemIds": []any{map[string]any{"__type": "ItemId:#Exchange", "Id": itemID}},
	})
	if err != nil {
		return AttachmentMeta{}, err
	}
	items := asSlice(msg["Items"])
	if len(items) == 0 {
		return AttachmentMeta{}, &APIError{Kind: ErrorKindNotFound, Message: "письмо не найдено"}
	}
	for _, att := range parseAttachments(asMap(items[0])["Attachments"]) {
		if att.ID != attachmentID {
			continue
		}
		if att.IsInline && !includeInline {
			return AttachmentMeta{}, &APIError{Kind: ErrorKindForbidden, Message: "inline-вложение пропущено (передайте include_inline=true при необходимости)"}
		}
		if att.SizeBytes > 0 && c.cfg.MaxAttachmentBytes > 0 && att.SizeBytes > c.cfg.MaxAttachmentBytes {
			return AttachmentMeta{}, &APIError{Kind: ErrorKindLimit, Message: fmt.Sprintf("размер вложения (%d байт) превышает лимит %d байт", att.SizeBytes, c.cfg.MaxAttachmentBytes)}
		}
		return att, nil
	}
	return AttachmentMeta{}, &APIError{Kind: ErrorKindNotFound, Message: "вложение не найдено в указанном письме"}
}

func (c *OWAClient) downloadAttachmentToFile(ctx context.Context, attachmentID, destPath string) (int64, string, error) {
	f, err := os.OpenFile(destPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return 0, "", fmt.Errorf("create staged attachment: %w", err)
	}
	written, _, mimeType, err := c.streamAttachment(ctx, attachmentID, f)
	closeErr := f.Close()
	if err != nil {
		return 0, "", err
	}
	if closeErr != nil {
		return 0, "", fmt.Errorf("close staged attachment: %w", closeErr)
	}
	return written, mimeType, nil
}

func (c *OWAClient) streamAttachment(ctx context.Context, attachmentID string, dst io.Writer) (int64, string, string, error) {
	return c.streamAttachmentAttempt(ctx, attachmentID, dst, true)
}

func (c *OWAClient) streamAttachmentAttempt(ctx context.Context, attachmentID string, dst io.Writer, retrySession bool) (int64, string, string, error) {
	canary, err := c.ensureCanary(ctx)
	if err != nil {
		return 0, "", "", err
	}
	q := url.Values{"id": {attachmentID}, owaCanaryCookieName: {canary}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.endpointURL("/owa/service.svc/s/GetFileAttachment?"+q.Encode()), nil)
	if err != nil {
		return 0, "", "", &APIError{Kind: ErrorKindUpstream, Message: "не удалось сформировать запрос загрузки вложения"}
	}
	req.Header.Set("User-Agent", c.cfg.UserAgent)
	req.SetBasicAuth(c.cfg.Username, c.cfg.Password)

	resp, err := c.http.Do(req)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return 0, "", "", err
		}
		return 0, "", "", &APIError{Kind: ErrorKindUpstream, Message: "ошибка загрузки вложения OWA"}
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		if retrySession && isSessionExpiredStatus(resp.StatusCode) {
			c.sessionMu.Lock()
			c.resetSessionLocked()
			loginErr := c.loginLocked(ctx)
			c.sessionMu.Unlock()
			if loginErr != nil {
				return 0, "", "", loginErr
			}
			return c.streamAttachmentAttempt(ctx, attachmentID, dst, false)
		}
		kind := ErrorKindUpstream
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			kind = ErrorKindAuth
		} else if resp.StatusCode == http.StatusNotFound {
			kind = ErrorKindNotFound
		}
		return 0, "", "", &APIError{Kind: kind, StatusCode: resp.StatusCode, Message: fmt.Sprintf("загрузка вложения вернула HTTP %d", resp.StatusCode)}
	}

	limit := c.cfg.MaxAttachmentBytes
	if limit <= 0 {
		limit = DefaultMaxAttachmentBytes
	}
	h := sha256.New()
	n, copyErr := io.Copy(io.MultiWriter(dst, h), io.LimitReader(resp.Body, limit+1))
	if copyErr != nil {
		return 0, "", "", fmt.Errorf("stream attachment: %w", copyErr)
	}
	if n > limit {
		return 0, "", "", &APIError{Kind: ErrorKindLimit, Message: fmt.Sprintf("вложение превышает лимит %d байт", limit)}
	}
	ct := strings.TrimSpace(resp.Header.Get("Content-Type"))
	if semi := strings.IndexByte(ct, ';'); semi >= 0 {
		ct = strings.TrimSpace(ct[:semi])
	}
	return n, hex.EncodeToString(h.Sum(nil)), ct, nil
}

func sanitizeAttachmentFilename(raw string) string {
	cleaned := strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/")
	base := filepath.Base(cleaned)
	var b strings.Builder
	for _, r := range base {
		if r < 0x20 || r == 0x7f || r == '/' || r == '\\' || r == 0 {
			continue
		}
		b.WriteRune(r)
	}
	out := strings.TrimSpace(b.String())
	if out == "" || out == "." || out == ".." {
		return "attachment"
	}
	if len(out) > 180 {
		ext := filepath.Ext(out)
		if len(ext) > 16 {
			ext = ""
		}
		out = out[:180-len(ext)] + ext
	}
	return out
}

func uniqueScratchFilename(safeName string) string {
	var rnd [6]byte
	_, _ = rand.Read(rnd[:])
	return hex.EncodeToString(rnd[:]) + "-" + safeName
}

func createExclusiveInRoot(root *os.Root, safeName string) (*os.File, string, error) {
	ext := filepath.Ext(safeName)
	stem := strings.TrimSuffix(safeName, ext)
	if stem == "" {
		stem = "attachment"
	}
	for i := 1; i <= 1000; i++ {
		cand := safeName
		if i > 1 {
			cand = fmt.Sprintf("%s-%d%s", stem, i, ext)
		}
		f, err := root.OpenFile(cand, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			return f, cand, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, "", fmt.Errorf("create attachment %q: %w", cand, err)
		}
	}
	return nil, "", &APIError{Kind: ErrorKindLimit, Message: "не удалось подобрать уникальное имя файла в attachment_export_dir"}
}

func readBoundedUTF8Text(path string, maxBytes int) (string, bool, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxBodyBytes
	}
	f, err := os.Open(path)
	if err != nil {
		return "", false, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, int64(maxBytes)+1))
	if err != nil {
		return "", false, err
	}
	truncated := len(raw) > maxBytes
	if truncated {
		raw = raw[:maxBytes]
	}
	if !utf8.Valid(raw) {
		for len(raw) > 0 && !utf8.Valid(raw) {
			raw = raw[:len(raw)-1]
		}
	}
	return sanitizeBodyText(string(raw)), truncated, nil
}
