package pluginapi

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Capability identifies a typed functional contract exposed by a plugin.
type Capability string

const (
	// CapabilityDocumentExtract extracts normalized Markdown from binary documents (PDF, DOCX, XLSX, PPTX).
	CapabilityDocumentExtract Capability = "document.extract"
	// CapabilityResearchSearch queries external scientific literature providers (arXiv, OpenAlex, etc.).
	CapabilityResearchSearch Capability = "research.search"
	// CapabilityCommentPublish publishes an approved comment to an external issue tracker (e.g. Jira).
	CapabilityCommentPublish Capability = "comment.publish"
	// CapabilityMemoryIndex indexes and ranks public shared-context records by document ID (ADR-0054 / ADR-0064).
	CapabilityMemoryIndex Capability = "memory.index"

	// Capability JSON-RPC method names.
	MethodDocumentExtract  = "document/extract"
	MethodResearchSearch   = "research/search"
	MethodResearchFetch    = "research/fetch"
	MethodCommentPublish   = "comment/publish"
	MethodMemoryRank       = "memory/rank"
	MethodMemoryRetain     = "memory/retain"
	MethodMemoryInvalidate = "memory/invalidate"

	// DefaultMaxFileRefBytes caps FileRef reads when no explicit limit is given (64 MiB).
	DefaultMaxFileRefBytes int64 = 64 << 20
)

var (
	capabilityRe = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}\.[a-z][a-z0-9_-]{0,31}$`)
	extensionRe  = regexp.MustCompile(`^\.[a-z0-9]{1,15}$`)
)

// IsKnownCapability reports whether c is one of Vernier's built-in core capabilities.
func IsKnownCapability(c Capability) bool {
	switch c {
	case CapabilityDocumentExtract, CapabilityResearchSearch, CapabilityCommentPublish, CapabilityMemoryIndex:
		return true
	default:
		return false
	}
}

// ValidateCapability verifies that c is a well-formed "<domain>.<action>" capability name.
func ValidateCapability(c Capability) error {
	if !capabilityRe.MatchString(string(c)) {
		return fmt.Errorf("%w: %q must match <domain>.<action>", ErrInvalidCapability, c)
	}
	return nil
}

// FileRef passes a host-staged, read-only local file to a plugin without
// inlining large binary payloads into NDJSON JSON-RPC frames.
type FileRef struct {
	Path      string `json:"path"`
	SHA256    string `json:"sha256"`
	SizeBytes int64  `json:"size_bytes"`
	MIMEType  string `json:"mime_type,omitempty"`
	Filename  string `json:"filename,omitempty"`
	Extension string `json:"extension,omitempty"`
}

// NewFileRef creates a content-addressed FileRef for an existing regular file.
func NewFileRef(path, mimeType string) (FileRef, error) {
	cleaned := strings.TrimSpace(path)
	if cleaned == "" || strings.ContainsAny(cleaned, "\r\n\x00") {
		return FileRef{}, fmt.Errorf("%w: empty or malformed path", ErrInvalidFileRef)
	}
	abs, err := filepath.Abs(cleaned)
	if err != nil {
		return FileRef{}, fmt.Errorf("%w: resolve path: %w", ErrInvalidFileRef, err)
	}
	f, err := os.Open(abs)
	if err != nil {
		return FileRef{}, fmt.Errorf("%w: open file: %w", ErrInvalidFileRef, err)
	}
	defer f.Close()

	fi, err := f.Stat()
	if err != nil {
		return FileRef{}, fmt.Errorf("%w: stat file: %w", ErrInvalidFileRef, err)
	}
	if !fi.Mode().IsRegular() {
		return FileRef{}, fmt.Errorf("%w: path is not a regular file", ErrInvalidFileRef)
	}
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return FileRef{}, fmt.Errorf("%w: hash file: %w", ErrInvalidFileRef, err)
	}
	ext := strings.ToLower(filepath.Ext(abs))
	if !extensionRe.MatchString(ext) {
		ext = ""
	}
	ref := FileRef{
		Path:      abs,
		SHA256:    hex.EncodeToString(h.Sum(nil)),
		SizeBytes: n,
		MIMEType:  strings.TrimSpace(mimeType),
		Filename:  filepath.Base(abs),
		Extension: ext,
	}
	if err := ref.Validate(); err != nil {
		return FileRef{}, err
	}
	return ref, nil
}

// Validate checks structural and security invariants of a FileRef without touching disk.
func (f FileRef) Validate() error {
	if f.Path == "" || strings.ContainsAny(f.Path, "\r\n\x00") || !filepath.IsAbs(f.Path) {
		return fmt.Errorf("%w: path must be a clean absolute path", ErrInvalidFileRef)
	}
	if filepath.Clean(f.Path) != f.Path {
		return fmt.Errorf("%w: path must be normalized", ErrInvalidFileRef)
	}
	if len(f.SHA256) != 64 || strings.ToLower(f.SHA256) != f.SHA256 {
		return fmt.Errorf("%w: sha256 must be 64 lowercase hex characters", ErrInvalidFileRef)
	}
	if _, err := hex.DecodeString(f.SHA256); err != nil {
		return fmt.Errorf("%w: invalid sha256 hex", ErrInvalidFileRef)
	}
	if f.SizeBytes < 0 {
		return fmt.Errorf("%w: size_bytes must be non-negative", ErrInvalidFileRef)
	}
	if f.Filename != "" {
		if strings.ContainsAny(f.Filename, "/\\\r\n\x00") || f.Filename == "." || f.Filename == ".." {
			return fmt.Errorf("%w: invalid filename %q", ErrInvalidFileRef, f.Filename)
		}
	}
	if f.Extension != "" && !extensionRe.MatchString(f.Extension) {
		return fmt.Errorf("%w: invalid extension %q", ErrInvalidFileRef, f.Extension)
	}
	if strings.ContainsAny(f.MIMEType, " \t\r\n\x00") {
		return fmt.Errorf("%w: invalid mime_type", ErrInvalidFileRef)
	}
	return nil
}

// OpenVerified opens the referenced file read-only, enforcing optional allowedRoot
// containment (symlink-safe via os.OpenRoot), size cap, regular file check, and SHA-256 verification.
// The returned *os.File is rewound to offset 0.
func (f FileRef) OpenVerified(allowedRoot string, maxBytes int64) (*os.File, error) {
	if err := f.Validate(); err != nil {
		return nil, err
	}
	if maxBytes <= 0 {
		maxBytes = DefaultMaxFileRefBytes
	}
	if f.SizeBytes > maxBytes {
		return nil, fmt.Errorf("%w: size %d exceeds max %d", ErrInvalidFileRef, f.SizeBytes, maxBytes)
	}
	file, err := openFileRefHandle(f.Path, allowedRoot)
	if err != nil {
		return nil, err
	}
	if err := verifyOpenedFile(file, f, maxBytes); err != nil {
		_ = file.Close()
		return nil, err
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("%w: rewind file: %w", ErrInvalidFileRef, err)
	}
	return file, nil
}

// ReadAllVerified verifies and reads the entire FileRef payload within maxBytes.
func (f FileRef) ReadAllVerified(allowedRoot string, maxBytes int64) ([]byte, error) {
	file, err := f.OpenVerified(allowedRoot, maxBytes)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	if maxBytes <= 0 {
		maxBytes = DefaultMaxFileRefBytes
	}
	data, err := io.ReadAll(io.LimitReader(file, maxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("%w: read file: %w", ErrInvalidFileRef, err)
	}
	if int64(len(data)) != f.SizeBytes || int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("%w: size mismatch on read", ErrInvalidFileRef)
	}
	return data, nil
}

func openFileRefHandle(targetPath, allowedRoot string) (*os.File, error) {
	rootPath := strings.TrimSpace(allowedRoot)
	if rootPath == "" {
		file, err := os.Open(targetPath)
		if err != nil {
			return nil, fmt.Errorf("%w: open: %w", ErrInvalidFileRef, err)
		}
		return file, nil
	}
	absRoot, err := filepath.Abs(rootPath)
	if err != nil {
		return nil, fmt.Errorf("%w: resolve allowed root: %w", ErrInvalidFileRef, err)
	}
	rel, err := filepath.Rel(absRoot, targetPath)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) || filepath.IsAbs(rel) {
		return nil, fmt.Errorf("%w: path escapes allowed root", ErrInvalidFileRef)
	}
	root, err := os.OpenRoot(absRoot)
	if err != nil {
		return nil, fmt.Errorf("%w: open allowed root: %w", ErrInvalidFileRef, err)
	}
	defer root.Close()
	file, err := root.Open(rel)
	if err != nil {
		return nil, fmt.Errorf("%w: open in root: %w", ErrInvalidFileRef, err)
	}
	return file, nil
}

func verifyOpenedFile(file *os.File, ref FileRef, maxBytes int64) error {
	fi, err := file.Stat()
	if err != nil {
		return fmt.Errorf("%w: stat: %w", ErrInvalidFileRef, err)
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("%w: target is not a regular file", ErrInvalidFileRef)
	}
	if fi.Size() != ref.SizeBytes || fi.Size() > maxBytes {
		return fmt.Errorf("%w: actual size %d does not match declared %d", ErrInvalidFileRef, fi.Size(), ref.SizeBytes)
	}
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(file, maxBytes+1))
	if err != nil {
		return fmt.Errorf("%w: hash: %w", ErrInvalidFileRef, err)
	}
	if n != ref.SizeBytes {
		return fmt.Errorf("%w: read %d bytes, expected %d", ErrInvalidFileRef, n, ref.SizeBytes)
	}
	gotHash := hex.EncodeToString(h.Sum(nil))
	if subtle.ConstantTimeCompare([]byte(gotHash), []byte(ref.SHA256)) != 1 {
		return fmt.Errorf("%w: sha256 mismatch", ErrInvalidFileRef)
	}
	return nil
}

// DocumentExtractParams is the request payload for document/extract.
type DocumentExtractParams struct {
	File     FileRef `json:"file"`
	MaxBytes int64   `json:"max_bytes,omitempty"`
}

// DocumentSection represents one heading-delimited section in an extracted document.
type DocumentSection struct {
	Level       int    `json:"level"`
	Heading     string `json:"heading"`
	SectionPath string `json:"section_path"`
	Content     string `json:"content"`
	ByteOffset  int    `json:"byte_offset"`
	ByteLen     int    `json:"byte_len"`
}

// DocumentTOCEntry represents one table-of-contents heading in an extracted document.
type DocumentTOCEntry struct {
	Level       int    `json:"level"`
	Heading     string `json:"heading"`
	SectionPath string `json:"section_path"`
	ByteOffset  int    `json:"byte_offset"`
	ByteLen     int    `json:"byte_len"`
}

// DocumentExtractResult is the normalized Markdown response for document/extract.
type DocumentExtractResult struct {
	Title    string             `json:"title"`
	Markdown string             `json:"markdown"`
	Sections []DocumentSection  `json:"sections,omitempty"`
	TOC      []DocumentTOCEntry `json:"toc,omitempty"`
	Warnings []string           `json:"warnings,omitempty"`
}

// ResearchSearchParams is the request payload for research/search.
type ResearchSearchParams struct {
	Query   string   `json:"query"`
	Sources []string `json:"sources,omitempty"`
	Limit   int      `json:"limit,omitempty"`
	Offline bool     `json:"offline,omitempty"`
	Refresh bool     `json:"refresh,omitempty"`
}

// ResearchFetchParams is the request payload for research/fetch.
type ResearchFetchParams struct {
	PaperID string `json:"paper_id"`
	Offline bool   `json:"offline,omitempty"`
	Refresh bool   `json:"refresh,omitempty"`
}

// ResearchPaper represents one scientific publication returned by research plugins.
type ResearchPaper struct {
	PaperID   string   `json:"paper_id"`
	Source    string   `json:"source"`
	DOI       string   `json:"doi,omitempty"`
	Title     string   `json:"title"`
	Authors   []string `json:"authors,omitempty"`
	Year      int      `json:"year,omitempty"`
	Venue     string   `json:"venue,omitempty"`
	Citations int      `json:"citations"`
	URL       string   `json:"url"`
	Abstract  string   `json:"abstract"`
}

// ResearchSearchResult is the response payload for research/search.
type ResearchSearchResult struct {
	Query           string          `json:"query"`
	Sources         []string        `json:"sources,omitempty"`
	Papers          []ResearchPaper `json:"papers"`
	Cached          bool            `json:"cached,omitempty"`
	OfflineFallback bool            `json:"offline_fallback,omitempty"`
	Warnings        []string        `json:"warnings,omitempty"`
}

// ResearchFetchResult is the response payload for research/fetch.
type ResearchFetchResult struct {
	Paper           ResearchPaper `json:"paper"`
	Cached          bool          `json:"cached,omitempty"`
	OfflineFallback bool          `json:"offline_fallback,omitempty"`
	Warnings        []string      `json:"warnings,omitempty"`
}

// CommentPublishParams is the request payload for comment/publish.
type CommentPublishParams struct {
	IssueKey       string `json:"issue_key"`
	Body           string `json:"body"`
	IdempotencyKey string `json:"idempotency_key,omitempty"`
}

// CommentPublishResult is the response payload for comment/publish.
type CommentPublishResult struct {
	CommentID string `json:"comment_id"`
	URL       string `json:"url,omitempty"`
}
