package knowledge

import (
	"cmp"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"vernier/internal/desk/deskkit"
)

const (
	// RAGPluginIngestMaxBody is the byte limit for POST /api/rag/ingest/plugin request bodies.
	RAGPluginIngestMaxBody = 64 << 10

	ragPluginCacheDir        = "rag-plugins"
	ragPluginManifestFile    = "manifest.json"
	ragPluginDefaultMaxItems = 500
	ragPluginHardMaxItems    = 5000
	ragPluginListPageSize    = 100
	ragPluginMaxPages        = 100
	ragPluginMaxItemBytes    = 1 << 20
	ragPluginDefaultMaxBytes = int64(ragIngestMaxTotal)
	ragPluginHardMaxBytes    = int64(ragIngestMaxTotal)
	ragPluginMaxURIBytes     = 2048
	ragPluginMaxCursorBytes  = 512
)

var (
	ragPluginIDRE     = regexp.MustCompile(`^[a-z][a-z0-9._-]{1,63}$`)
	ragPluginSHA256RE = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// PluginSourceError carries an HTTP status classification from PluginSourceProvider
// across the C4 boundary without importing internal/plugins.
type PluginSourceError struct {
	Status  int
	Message string
	Cause   error
}

func (e *PluginSourceError) Error() string {
	if e == nil {
		return ""
	}
	if msg := strings.TrimSpace(e.Message); msg != "" {
		return msg
	}
	if e.Cause != nil {
		return e.Cause.Error()
	}
	return http.StatusText(e.Status)
}

func (e *PluginSourceError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// PluginSourceItem describes one addressable document exposed by a source.provide plugin.
type PluginSourceItem struct {
	URI       string `json:"uri"`
	Title     string `json:"title,omitempty"`
	MIMEType  string `json:"mime_type,omitempty"`
	UpdatedAt string `json:"updated_at,omitempty"`
	Digest    string `json:"digest,omitempty"`
	SizeBytes int64  `json:"size_bytes,omitempty"`
}

// PluginSourceListResult is one paginated page from ListSources.
type PluginSourceListResult struct {
	Items      []PluginSourceItem `json:"items"`
	NextCursor string             `json:"next_cursor,omitempty"`
	Warnings   []string           `json:"warnings,omitempty"`
}

// PluginSourceFileRef points to a host-verified local file returned by FetchSource.
type PluginSourceFileRef struct {
	Path      string `json:"path"`
	SHA256    string `json:"sha256"`
	SizeBytes int64  `json:"size_bytes"`
	MIMEType  string `json:"mime_type,omitempty"`
	Filename  string `json:"filename,omitempty"`
	Extension string `json:"extension,omitempty"`
}

// PluginSourceFetchResult holds the fetched text or file reference for one plugin source item.
type PluginSourceFetchResult struct {
	Item      PluginSourceItem     `json:"item"`
	Content   string               `json:"content,omitempty"`
	File      *PluginSourceFileRef `json:"file,omitempty"`
	Truncated bool                 `json:"truncated,omitempty"`
	Warnings  []string             `json:"warnings,omitempty"`
}

// PluginSourceProvider bridges Desk's ToolsBridge (capability "source.provide")
// into internal/desk/knowledge without importing internal/plugins or pkg/pluginapi.
type PluginSourceProvider interface {
	ListSources(ctx context.Context, pluginID, prefix, cursor string, limit int) (PluginSourceListResult, error)
	FetchSource(ctx context.Context, pluginID, uri string, maxBytes int64) (PluginSourceFetchResult, error)
}

// RAGPluginIngestRequest is the JSON body for POST /api/rag/ingest/plugin.
type RAGPluginIngestRequest struct {
	PluginID string `json:"plugin_id"`
	Prefix   string `json:"prefix,omitempty"`
	MaxItems int    `json:"max_items,omitempty"`
	MaxBytes int64  `json:"max_bytes,omitempty"`
	Title    string `json:"title,omitempty"`
	Trust    string `json:"trust,omitempty"`
}

// RAGPluginIngestResponse is returned by POST /api/rag/ingest/plugin.
type RAGPluginIngestResponse struct {
	PluginID     string         `json:"plugin_id"`
	Source       *RAGSourceItem `json:"source,omitempty"`
	FetchedItems int            `json:"fetched_items"`
	SkippedItems int            `json:"skipped_items"`
	RAGReindexResponse
}

type pluginIngestManifest struct {
	PluginID string                             `json:"plugin_id"`
	Prefix   string                             `json:"prefix,omitempty"`
	Items    map[string]pluginIngestCachedEntry `json:"items"`
}

type pluginIngestCachedEntry struct {
	File          string `json:"file"`
	ListDigest    string `json:"list_digest,omitempty"`
	ContentDigest string `json:"content_digest,omitempty"`
	FileSHA256    string `json:"file_sha256"`
	SizeBytes     int64  `json:"size_bytes"`
	Title         string `json:"title,omitempty"`
	UpdatedAt     string `json:"updated_at,omitempty"`
}

type pluginIngestStats struct {
	FetchedItems int
	SkippedItems int
}

type normalizedPluginIngestReq struct {
	pluginID string
	prefix   string
	maxItems int
	maxBytes int64
	title    string
}

// IngestPlugin materializes items from a source.provide plugin into
// <data_dir>/rag-plugins/<plugin-id> and indexes them into RAG with trust=untrusted.
func (h *RAGIngestHandler) IngestPlugin(w http.ResponseWriter, r *http.Request) {
	var raw RAGPluginIngestRequest
	if err := decodeRAGIngest(w, r, &raw, RAGPluginIngestMaxBody); err != nil {
		writeRAGIngestError(w, r, err)
		return
	}
	req, err := validatePluginIngestRequest(raw)
	if err != nil {
		writeRAGIngestError(w, r, err)
		return
	}
	if h.PluginSources == nil {
		writeRAGIngestError(w, r, ragIngestError{http.StatusServiceUnavailable, "Plugin source provider is unavailable."})
		return
	}
	cache, dest, err := h.pluginStagingPaths(req.pluginID)
	if err != nil {
		writeRAGIngestError(w, r, err)
		return
	}

	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(ragReindexWriteTimeout))
	ctx, cancel := context.WithTimeout(r.Context(), ragReindexWriteTimeout)
	defer cancel()

	var summary pluginIngestStats
	globs := json.RawMessage(`["*.md"]`)
	src, stats, err := h.ingestSourceAt(ctx, cache, dest, "plugin-"+req.pluginID, req.title, false, globs, false, func(stageCtx context.Context, stage string) error {
		var popErr error
		summary, popErr = h.populatePluginStage(stageCtx, dest, stage, req)
		return popErr
	})
	if err != nil {
		writeRAGIngestError(w, r, err)
		return
	}
	deskkit.WriteJSON(w, http.StatusOK, struct {
		PluginID     string         `json:"plugin_id"`
		Source       map[string]any `json:"source"`
		FetchedItems int            `json:"fetched_items"`
		SkippedItems int            `json:"skipped_items"`
		RAGReindexResponse
	}{
		PluginID: req.pluginID, Source: ragSourceToMap(src),
		FetchedItems: summary.FetchedItems, SkippedItems: summary.SkippedItems, RAGReindexResponse: stats,
	})
}

func validatePluginIngestRequest(raw RAGPluginIngestRequest) (normalizedPluginIngestReq, error) {
	var out normalizedPluginIngestReq
	if raw.Trust != "" && raw.Trust != "untrusted" {
		return out, ragIngestError{http.StatusBadRequest, "Plugin sources require untrusted indexing."}
	}
	pluginID := strings.TrimSpace(raw.PluginID)
	if !ragPluginIDRE.MatchString(pluginID) || strings.Contains(pluginID, "..") {
		return out, ragIngestError{http.StatusBadRequest, "Provide a valid plugin_id matching [a-z][a-z0-9._-]{1,63} without '..'."}
	}
	prefix := strings.TrimSpace(raw.Prefix)
	if prefix != "" && validatePluginSourceURI(prefix) != nil {
		return out, ragIngestError{http.StatusBadRequest, "Provide a valid source URI prefix without path traversal."}
	}
	if raw.MaxItems < 0 || raw.MaxItems > ragPluginHardMaxItems {
		return out, ragIngestError{http.StatusBadRequest, fmt.Sprintf("max_items must be between 1 and %d.", ragPluginHardMaxItems)}
	}
	if raw.MaxBytes < 0 || raw.MaxBytes > ragPluginHardMaxBytes {
		return out, ragIngestError{http.StatusBadRequest, fmt.Sprintf("max_bytes must be between 1 and %d.", ragPluginHardMaxBytes)}
	}
	title := cmp.Or(strings.TrimSpace(raw.Title), "Plugin: "+pluginID)
	if len(title) > 512 || strings.ContainsRune(title, 0) {
		return out, ragIngestError{http.StatusBadRequest, "Invalid source title."}
	}
	return normalizedPluginIngestReq{
		pluginID: pluginID, prefix: prefix, title: title,
		maxItems: cmp.Or(raw.MaxItems, ragPluginDefaultMaxItems),
		maxBytes: cmp.Or(raw.MaxBytes, ragPluginDefaultMaxBytes),
	}, nil
}

func (h *RAGIngestHandler) pluginStagingPaths(pluginID string) (string, string, error) {
	if !filepath.IsAbs(h.DataDir) {
		return "", "", errors.New("RAG ingest storage is unavailable")
	}
	cache := filepath.Join(filepath.Clean(h.DataDir), ragPluginCacheDir)
	dest := filepath.Join(cache, pluginID)
	if filepath.Dir(dest) != cache || filepath.Base(dest) != pluginID {
		return "", "", ragIngestError{http.StatusBadRequest, "Invalid plugin staging path."}
	}
	return cache, dest, nil
}

func (h *RAGIngestHandler) populatePluginStage(ctx context.Context, prevDir, stage string, req normalizedPluginIngestReq) (pluginIngestStats, error) {
	items, err := h.collectPluginSourceItems(ctx, req)
	if err != nil {
		return pluginIngestStats{}, err
	}
	prevRoot, prevManifest := openPreviousPluginStage(prevDir)
	if prevRoot != nil {
		defer prevRoot.Close()
	}
	stageRoot, err := os.OpenRoot(stage)
	if err != nil {
		return pluginIngestStats{}, err
	}
	defer stageRoot.Close()

	nextManifest := pluginIngestManifest{PluginID: req.pluginID, Prefix: req.prefix, Items: make(map[string]pluginIngestCachedEntry, len(items))}
	var stats pluginIngestStats
	var totalBytes int64
	for i, item := range items {
		if err := ctx.Err(); err != nil {
			return stats, err
		}
		remaining := req.maxBytes - totalBytes
		if remaining <= 0 {
			stats.SkippedItems += len(items) - i
			break
		}
		entry, ok, err := h.stagePluginItem(ctx, stageRoot, prevRoot, prevManifest, req.pluginID, item, remaining, &stats)
		if err != nil {
			return stats, err
		}
		if ok {
			totalBytes += entry.SizeBytes
			nextManifest.Items[item.URI] = entry
		}
	}
	manifestBytes, err := json.MarshalIndent(nextManifest, "", "  ")
	if err != nil {
		return stats, err
	}
	return stats, writeRAGSnapshotFile(stageRoot, ragPluginManifestFile, manifestBytes)
}

func (h *RAGIngestHandler) collectPluginSourceItems(ctx context.Context, req normalizedPluginIngestReq) ([]PluginSourceItem, error) {
	capHint := min(req.maxItems, ragPluginListPageSize)
	collected := make([]PluginSourceItem, 0, capHint)
	seenURIs, seenCursors := make(map[string]struct{}, capHint), make(map[string]struct{})
	cursor := ""
	for pageNum := 0; pageNum < ragPluginMaxPages && len(collected) < req.maxItems; pageNum++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		page, err := h.PluginSources.ListSources(ctx, req.pluginID, req.prefix, cursor, min(req.maxItems-len(collected), ragPluginListPageSize))
		if err != nil {
			return nil, mapPluginSourceError(err)
		}
		for _, item := range page.Items {
			if len(collected) >= req.maxItems {
				break
			}
			item.URI = strings.TrimSpace(item.URI)
			if validatePluginSourceURI(item.URI) != nil {
				return nil, ragIngestError{http.StatusBadGateway, "Plugin returned an invalid source URI."}
			}
			if _, dup := seenURIs[item.URI]; dup {
				continue
			}
			seenURIs[item.URI] = struct{}{}
			collected = append(collected, item)
		}
		next := strings.TrimSpace(page.NextCursor)
		if next == "" || len(collected) >= req.maxItems || next == cursor {
			break
		}
		if len(next) > ragPluginMaxCursorBytes || !utf8.ValidString(next) || strings.ContainsFunc(next, unicode.IsControl) {
			return nil, ragIngestError{http.StatusBadGateway, "Plugin returned an invalid pagination cursor."}
		}
		if _, repeated := seenCursors[next]; repeated {
			break
		}
		seenCursors[next] = struct{}{}
		cursor = next
	}
	return collected, nil
}

func (h *RAGIngestHandler) stagePluginItem(ctx context.Context, stageRoot, prevRoot *os.Root, prevManifest pluginIngestManifest, pluginID string, item PluginSourceItem, remainingBytes int64, stats *pluginIngestStats) (pluginIngestCachedEntry, bool, error) {
	fileName := pluginItemFilename(item.URI)
	listDigest, hasListDigest := normalizeSHA256Digest(item.Digest)
	if hasListDigest && prevRoot != nil {
		if cached, ok := prevManifest.Items[item.URI]; ok && (cached.ListDigest == listDigest || cached.ContentDigest == listDigest) {
			reused, ok, err := reuseCachedPluginItem(stageRoot, prevRoot, fileName, cached, remainingBytes)
			if err != nil || ok {
				if ok {
					stats.SkippedItems++
				}
				return reused, ok, err
			}
		}
	}
	if item.SizeBytes > ragPluginMaxItemBytes || item.SizeBytes > remainingBytes {
		stats.SkippedItems++
		return pluginIngestCachedEntry{}, false, nil
	}
	fetchLimit := min(int64(ragPluginMaxItemBytes), remainingBytes)
	fetched, err := h.PluginSources.FetchSource(ctx, pluginID, item.URI, fetchLimit)
	if err != nil {
		return pluginIngestCachedEntry{}, false, mapPluginSourceError(err)
	}
	body, ok, err := extractPluginFetchedText(fetched, fetchLimit)
	if err != nil || !ok {
		if err == nil {
			stats.SkippedItems++
		}
		return pluginIngestCachedEntry{}, false, err
	}
	merged := mergePluginSourceItem(item, fetched.Item)
	md := renderPluginItemMarkdown(pluginID, merged, body)
	if int64(len(md)) > ragPluginMaxItemBytes || int64(len(md)) > remainingBytes {
		stats.SkippedItems++
		return pluginIngestCachedEntry{}, false, nil
	}
	if err := writeRAGSnapshotFile(stageRoot, fileName, md); err != nil {
		return pluginIngestCachedEntry{}, false, err
	}
	stats.FetchedItems++
	fileSum := sha256.Sum256(md)
	fileHex := hex.EncodeToString(fileSum[:])
	contentDigest := "sha256:" + fileHex
	if fetchDigest, ok := normalizeSHA256Digest(fetched.Item.Digest); ok {
		contentDigest = fetchDigest
	}
	return pluginIngestCachedEntry{
		File: fileName, ListDigest: cmp.Or(listDigest, contentDigest), ContentDigest: contentDigest,
		FileSHA256: fileHex, SizeBytes: int64(len(md)), Title: merged.Title, UpdatedAt: merged.UpdatedAt,
	}, true, nil
}

func openPreviousPluginStage(prevDir string) (*os.Root, pluginIngestManifest) {
	empty := pluginIngestManifest{Items: map[string]pluginIngestCachedEntry{}}
	if info, err := os.Lstat(prevDir); err != nil || !info.IsDir() {
		return nil, empty
	}
	root, err := os.OpenRoot(prevDir)
	if err != nil {
		return nil, empty
	}
	data, err := root.ReadFile(ragPluginManifestFile)
	var manifest pluginIngestManifest
	if err != nil || json.Unmarshal(data, &manifest) != nil || manifest.Items == nil {
		return root, empty
	}
	return root, manifest
}

func reuseCachedPluginItem(stageRoot, prevRoot *os.Root, expectedFile string, cached pluginIngestCachedEntry, remainingBytes int64) (pluginIngestCachedEntry, bool, error) {
	if cached.File != expectedFile || !ragPluginSHA256RE.MatchString(cached.FileSHA256) {
		return pluginIngestCachedEntry{}, false, nil
	}
	info, err := prevRoot.Stat(expectedFile)
	if err != nil || !info.Mode().IsRegular() || info.Size() > ragPluginMaxItemBytes || info.Size() > remainingBytes {
		return pluginIngestCachedEntry{}, false, nil
	}
	data, err := prevRoot.ReadFile(expectedFile)
	if err != nil || int64(len(data)) > ragPluginMaxItemBytes || int64(len(data)) > remainingBytes {
		return pluginIngestCachedEntry{}, false, nil
	}
	sum := sha256.Sum256(data)
	if subtle.ConstantTimeCompare([]byte(hex.EncodeToString(sum[:])), []byte(cached.FileSHA256)) != 1 {
		return pluginIngestCachedEntry{}, false, nil
	}
	if err := writeRAGSnapshotFile(stageRoot, expectedFile, data); err != nil {
		return pluginIngestCachedEntry{}, false, err
	}
	cached.SizeBytes = int64(len(data))
	return cached, true, nil
}

func extractPluginFetchedText(fetched PluginSourceFetchResult, maxBytes int64) (string, bool, error) {
	if strings.TrimSpace(fetched.Content) != "" {
		return fetched.Content, true, nil
	}
	if fetched.File == nil {
		return "", false, nil
	}
	ref := fetched.File
	pathStr := strings.TrimSpace(ref.Path)
	if pathStr == "" || !filepath.IsAbs(pathStr) || strings.ContainsAny(pathStr, "\r\n\x00") {
		return "", false, ragIngestError{http.StatusBadGateway, "Plugin returned an invalid file reference."}
	}
	if ref.SizeBytes < 0 || ref.SizeBytes > maxBytes {
		return "", false, nil
	}
	root, err := os.OpenRoot(filepath.Dir(pathStr))
	if err != nil {
		return "", false, ragIngestError{http.StatusBadGateway, "Plugin file reference is unreadable."}
	}
	defer root.Close()
	f, err := root.Open(filepath.Base(pathStr))
	if err != nil {
		return "", false, ragIngestError{http.StatusBadGateway, "Plugin file reference is unreadable."}
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return "", false, ragIngestError{http.StatusBadGateway, "Plugin file reference is not a regular file."}
	}
	if info.Size() > maxBytes {
		return "", false, nil
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil || int64(len(data)) > maxBytes {
		return "", false, err
	}
	if expected, ok := normalizeSHA256Digest(ref.SHA256); ok {
		sum := sha256.Sum256(data)
		if subtle.ConstantTimeCompare([]byte("sha256:"+hex.EncodeToString(sum[:])), []byte(expected)) != 1 {
			return "", false, ragIngestError{http.StatusBadGateway, "Plugin file reference digest mismatch."}
		}
	}
	if !utf8.Valid(data) || strings.ContainsRune(string(data), 0) || strings.TrimSpace(string(data)) == "" {
		return "", false, nil
	}
	return string(data), true, nil
}

func mergePluginSourceItem(listed, fetched PluginSourceItem) PluginSourceItem {
	listed.Title = cmp.Or(strings.TrimSpace(fetched.Title), listed.Title)
	listed.MIMEType = cmp.Or(strings.TrimSpace(fetched.MIMEType), listed.MIMEType)
	listed.UpdatedAt = cmp.Or(strings.TrimSpace(fetched.UpdatedAt), listed.UpdatedAt)
	listed.Digest = cmp.Or(strings.TrimSpace(fetched.Digest), listed.Digest)
	return listed
}

func renderPluginItemMarkdown(pluginID string, item PluginSourceItem, body string) []byte {
	title := sanitizePluginSingleLine(cmp.Or(strings.TrimSpace(item.Title), item.URI))
	var sb strings.Builder
	fmt.Fprintf(&sb, "---\ntitle: %q\nsource_uri: %q\nplugin_id: %q\n", title, sanitizePluginSingleLine(item.URI), pluginID)
	if item.UpdatedAt != "" {
		fmt.Fprintf(&sb, "updated_at: %q\n", sanitizePluginSingleLine(item.UpdatedAt))
	}
	if item.MIMEType != "" {
		fmt.Fprintf(&sb, "mime_type: %q\n", sanitizePluginSingleLine(item.MIMEType))
	}
	sb.WriteString("trust: \"untrusted\"\n---\n\n")
	if trimmedBody := strings.TrimSpace(body); trimmedBody != "" {
		if !strings.HasPrefix(trimmedBody, "# ") {
			fmt.Fprintf(&sb, "# %s\n\n", title)
		}
		sb.WriteString(trimmedBody)
		sb.WriteByte('\n')
	}
	return []byte(sb.String())
}

func sanitizePluginSingleLine(raw string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if r == '\r' || r == '\n' || r == '\t' {
			return ' '
		}
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, raw))
}

func pluginItemFilename(uri string) string {
	sum := sha256.Sum256([]byte(uri))
	return hex.EncodeToString(sum[:]) + ".md"
}

func normalizeSHA256Digest(raw string) (string, bool) {
	s := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(raw)), "sha256:")
	if !ragPluginSHA256RE.MatchString(s) {
		return "", false
	}
	return "sha256:" + s, true
}

func validatePluginSourceURI(uri string) error {
	if strings.TrimSpace(uri) == "" || len(uri) > ragPluginMaxURIBytes || !utf8.ValidString(uri) || isUnsafePluginURI(uri) {
		return errors.New("invalid source uri")
	}
	if decoded, err := url.PathUnescape(uri); err == nil && decoded != uri && isUnsafePluginURI(decoded) {
		return errors.New("encoded path traversal forbidden")
	}
	if u, err := url.Parse(uri); err == nil && u.Opaque != "" && hasPluginTraversalSegment(u.Opaque) {
		return errors.New("opaque path traversal forbidden")
	}
	return nil
}

func isUnsafePluginURI(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool {
		return r == '\\' || unicode.IsControl(r) || unicode.IsSpace(r) || unicode.Is(unicode.Cf, r)
	}) || hasPluginTraversalSegment(s)
}

func hasPluginTraversalSegment(raw string) bool {
	if raw == ".." {
		return true
	}
	for _, part := range strings.FieldsFunc(raw, func(r rune) bool { return r == '/' || r == '?' || r == '#' }) {
		if part == ".." {
			return true
		}
	}
	return false
}

func mapPluginSourceError(err error) error {
	var ingestErr ragIngestError
	if errors.As(err, &ingestErr) {
		return ingestErr
	}
	var srcErr *PluginSourceError
	if errors.As(err, &srcErr) && srcErr != nil && srcErr.Status >= http.StatusBadRequest && srcErr.Status < 600 {
		return ragIngestError{srcErr.Status, cmp.Or(strings.TrimSpace(srcErr.Message), http.StatusText(srcErr.Status))}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return ragIngestError{http.StatusGatewayTimeout, deskkit.GatewayTimeoutAPIErrorMessage}
	}
	return ragIngestError{http.StatusBadGateway, "Plugin source fetch failed. Check plugin state and configuration."}
}
