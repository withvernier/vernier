package pluginapi

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// CapabilityToolsProvide exposes generic agent tools over JSON-RPC (ADR-0064 Phase 5.2).
	CapabilityToolsProvide Capability = "tools.provide"
	// CapabilitySourceProvide exposes external read-only knowledge sources over JSON-RPC (ADR-0064 Phase 5.2).
	CapabilitySourceProvide Capability = "source.provide"

	// JSON-RPC method names for tools.provide and source.provide capabilities.
	MethodToolsList   = "tools/list"
	MethodToolsCall   = "tools/call"
	MethodSourceList  = "source/list"
	MethodSourceFetch = "source/fetch"

	// MaxPluginTools bounds the number of tools a single plugin may advertise.
	MaxPluginTools = 64
	// MaxToolOutputBytes bounds tool call and source fetch text output (1 MiB).
	MaxToolOutputBytes = 1 << 20
	// MaxSourceItems bounds the number of items returned by a single source/list call.
	MaxSourceItems = 500

	// MaxToolDescriptionRunes bounds a single tool description length.
	MaxToolDescriptionRunes = 2048
	// MaxSourceURIBytes bounds a source URI byte length.
	MaxSourceURIBytes = 2048
	// MaxSourceCursorBytes bounds a pagination cursor byte length.
	MaxSourceCursorBytes = 512
)

var (
	// ErrInvalidToolSpec indicates a PluginToolSpec schema or naming violation.
	ErrInvalidToolSpec = errors.New("pluginapi: invalid tool spec")
	// ErrInvalidToolCall indicates a violation of the tools/call request contract.
	ErrInvalidToolCall = errors.New("pluginapi: invalid tool call")
	// ErrInvalidSourceURI indicates an empty, malformed, control-char, or traversal source URI.
	ErrInvalidSourceURI = errors.New("pluginapi: invalid source uri")
	// ErrInvalidSourceRequest indicates a violation of source/list or source/fetch parameters or payloads.
	ErrInvalidSourceRequest = errors.New("pluginapi: invalid source request")

	toolNameRe = regexp.MustCompile(`^[a-z][a-z0-9._-]{0,63}$`)
)

// PluginToolSpec describes one agent-callable tool exposed by a tools.provide plugin.
type PluginToolSpec struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"input_schema,omitempty"`
	ReadOnly    bool           `json:"read_only"`
}

// ToolsListResult is the response payload for tools/list.
type ToolsListResult struct {
	Tools []PluginToolSpec `json:"tools"`
}

// ToolCallParams is the request payload for tools/call.
type ToolCallParams struct {
	Name                string         `json:"name"`
	Arguments           map[string]any `json:"arguments,omitempty"`
	CallerRole          string         `json:"caller_role,omitempty"`
	BoundApprovalDigest string         `json:"bound_approval_digest,omitempty"`
}

// ToolCallResult is the response payload for tools/call.
type ToolCallResult struct {
	Content    string         `json:"content"`
	Structured map[string]any `json:"structured,omitempty"`
	Truncated  bool           `json:"truncated,omitempty"`
	Warnings   []string       `json:"warnings,omitempty"`
}

// SourceItem describes one addressable document or record exposed by a source.provide plugin.
type SourceItem struct {
	URI       string `json:"uri"`
	Title     string `json:"title,omitempty"`
	MIMEType  string `json:"mime_type,omitempty"`
	UpdatedAt string `json:"updated_at,omitempty"`
	Digest    string `json:"digest,omitempty"`
	SizeBytes int64  `json:"size_bytes,omitempty"`
}

// SourceListParams is the request payload for source/list.
type SourceListParams struct {
	Prefix string `json:"prefix,omitempty"`
	Cursor string `json:"cursor,omitempty"`
	Limit  int    `json:"limit,omitempty"`
}

// SourceListResult is the response payload for source/list.
type SourceListResult struct {
	Items      []SourceItem `json:"items"`
	NextCursor string       `json:"next_cursor,omitempty"`
}

// SourceFetchParams is the request payload for source/fetch.
type SourceFetchParams struct {
	URI      string `json:"uri"`
	MaxBytes int64  `json:"max_bytes,omitempty"`
}

// SourceFetchResult is the response payload for source/fetch.
type SourceFetchResult struct {
	Item     SourceItem `json:"item"`
	Content  string     `json:"content,omitempty"`
	File     *FileRef   `json:"file,omitempty"`
	Warnings []string   `json:"warnings,omitempty"`
}

// ValidateToolName verifies that name matches ^[a-z][a-z0-9._-]{0,63}$.
func ValidateToolName(name string) error {
	if !toolNameRe.MatchString(name) {
		return fmt.Errorf("%w: invalid tool name %q", ErrInvalidToolSpec, name)
	}
	return nil
}

// ValidateToolSpecs checks tool count (<= MaxPluginTools), valid unique names,
// non-empty safe descriptions, and JSON-serializable input schemas.
func ValidateToolSpecs(specs []PluginToolSpec) error {
	if len(specs) > MaxPluginTools {
		return fmt.Errorf("%w: tool count %d exceeds max %d", ErrInvalidToolSpec, len(specs), MaxPluginTools)
	}
	seen := make(map[string]struct{}, len(specs))
	for i, spec := range specs {
		if err := ValidateToolName(spec.Name); err != nil {
			return fmt.Errorf("%w: tools[%d]: %w", ErrInvalidToolSpec, i, err)
		}
		if _, dup := seen[spec.Name]; dup {
			return fmt.Errorf("%w: duplicate tool name %q", ErrInvalidToolSpec, spec.Name)
		}
		seen[spec.Name] = struct{}{}
		if err := validateToolDescription(spec.Name, spec.Description); err != nil {
			return err
		}
		if len(spec.InputSchema) > 0 {
			if _, err := json.Marshal(spec.InputSchema); err != nil {
				return fmt.Errorf("%w: tool %q input_schema: %w", ErrInvalidToolSpec, spec.Name, err)
			}
		}
	}
	return nil
}

func validateToolDescription(name, desc string) error {
	if strings.TrimSpace(desc) == "" {
		return fmt.Errorf("%w: tool %q description is required", ErrInvalidToolSpec, name)
	}
	if !utf8.ValidString(desc) || strings.ContainsRune(desc, '\x00') {
		return fmt.Errorf("%w: tool %q description must be valid UTF-8 without NUL", ErrInvalidToolSpec, name)
	}
	if utf8.RuneCountInString(desc) > MaxToolDescriptionRunes {
		return fmt.Errorf("%w: tool %q description exceeds %d runes", ErrInvalidToolSpec, name, MaxToolDescriptionRunes)
	}
	return nil
}

// CanonicalToolSpecsSHA256 computes a deterministic SHA-256 digest of specs sorted by Name
// in canonical JSON form for rug-pull tool-schema pinning.
func CanonicalToolSpecsSHA256(specs []PluginToolSpec) (string, error) {
	if err := ValidateToolSpecs(specs); err != nil {
		return "", err
	}
	normalized := make([]PluginToolSpec, len(specs))
	for i, spec := range specs {
		norm := PluginToolSpec{
			Name:        spec.Name,
			Description: spec.Description,
			ReadOnly:    spec.ReadOnly,
		}
		if len(spec.InputSchema) > 0 {
			norm.InputSchema = spec.InputSchema
		}
		normalized[i] = norm
	}
	slices.SortFunc(normalized, func(a, b PluginToolSpec) int {
		return cmp.Compare(a.Name, b.Name)
	})
	raw, err := json.Marshal(normalized)
	if err != nil {
		return "", fmt.Errorf("%w: marshal canonical tool specs: %w", ErrInvalidToolSpec, err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

// ValidateSourceURI rejects empty URIs, oversized URIs, control/NUL/invisible Unicode
// characters, whitespace, backslashes, and raw or percent-encoded ".." traversal segments.
func ValidateSourceURI(uri string) error {
	if uri == "" || strings.TrimSpace(uri) == "" || len(uri) > MaxSourceURIBytes {
		return fmt.Errorf("%w: uri must be 1..%d bytes", ErrInvalidSourceURI, MaxSourceURIBytes)
	}
	if !utf8.ValidString(uri) {
		return fmt.Errorf("%w: uri must be valid UTF-8", ErrInvalidSourceURI)
	}
	if err := checkSourceURIRunes(uri); err != nil {
		return err
	}
	if hasTraversalSegment(uri) {
		return fmt.Errorf("%w: path traversal segment forbidden in %q", ErrInvalidSourceURI, uri)
	}
	if decoded, err := url.PathUnescape(uri); err == nil && decoded != uri {
		if err := checkSourceURIRunes(decoded); err != nil {
			return err
		}
		if hasTraversalSegment(decoded) {
			return fmt.Errorf("%w: encoded path traversal segment forbidden in %q", ErrInvalidSourceURI, uri)
		}
	}
	if u, err := url.Parse(uri); err == nil && u.Opaque != "" {
		if hasTraversalSegment(u.Opaque) {
			return fmt.Errorf("%w: opaque path traversal forbidden in %q", ErrInvalidSourceURI, uri)
		}
	}
	return nil
}

func checkSourceURIRunes(s string) error {
	for _, r := range s {
		if r == '\\' {
			return fmt.Errorf("%w: backslash forbidden", ErrInvalidSourceURI)
		}
		if unicode.IsControl(r) || unicode.IsSpace(r) || isUnsafePathRune(r) {
			return fmt.Errorf("%w: unsafe character U+%04X", ErrInvalidSourceURI, r)
		}
	}
	return nil
}

func hasTraversalSegment(raw string) bool {
	if raw == ".." {
		return true
	}
	// Strip query and fragment to inspect path segments cleanly, and also check raw splits.
	for _, part := range strings.FieldsFunc(raw, func(r rune) bool {
		return r == '/' || r == '?' || r == '#'
	}) {
		if part == ".." {
			return true
		}
	}
	return false
}

// Validate checks ToolCallParams structural invariants.
func (p ToolCallParams) Validate() error {
	if err := ValidateToolName(p.Name); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidToolCall, err)
	}
	if strings.ContainsAny(p.CallerRole, "\r\n\x00") {
		return fmt.Errorf("%w: invalid caller_role", ErrInvalidToolCall)
	}
	if strings.ContainsAny(p.BoundApprovalDigest, "\r\n\x00") {
		return fmt.Errorf("%w: invalid bound_approval_digest", ErrInvalidToolCall)
	}
	if len(p.Arguments) > 0 {
		if _, err := json.Marshal(p.Arguments); err != nil {
			return fmt.Errorf("%w: invalid arguments: %w", ErrInvalidToolCall, err)
		}
	}
	return nil
}

// Validate checks SourceListParams structural invariants.
func (p SourceListParams) Validate() error {
	if p.Prefix != "" {
		if err := ValidateSourceURI(p.Prefix); err != nil {
			return fmt.Errorf("%w: prefix: %w", ErrInvalidSourceRequest, err)
		}
	}
	if err := validateCursor(p.Cursor); err != nil {
		return err
	}
	if p.Limit < 0 || p.Limit > MaxSourceItems {
		return fmt.Errorf("%w: limit %d out of range [0..%d]", ErrInvalidSourceRequest, p.Limit, MaxSourceItems)
	}
	return nil
}

// Validate checks SourceFetchParams structural invariants.
func (p SourceFetchParams) Validate() error {
	if err := ValidateSourceURI(p.URI); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidSourceRequest, err)
	}
	if p.MaxBytes < 0 || p.MaxBytes > MaxToolOutputBytes {
		return fmt.Errorf("%w: max_bytes %d out of range [0..%d]", ErrInvalidSourceRequest, p.MaxBytes, MaxToolOutputBytes)
	}
	return nil
}

// Validate checks SourceListResult structural and URI safety invariants.
func (r SourceListResult) Validate() error {
	if len(r.Items) > MaxSourceItems {
		return fmt.Errorf("%w: items count %d exceeds max %d", ErrInvalidSourceRequest, len(r.Items), MaxSourceItems)
	}
	if err := validateCursor(r.NextCursor); err != nil {
		return err
	}
	for i, item := range r.Items {
		if err := item.Validate(); err != nil {
			return fmt.Errorf("%w: items[%d]: %w", ErrInvalidSourceRequest, i, err)
		}
	}
	return nil
}

// Validate checks SourceItem structural and URI safety invariants.
func (i SourceItem) Validate() error {
	if err := ValidateSourceURI(i.URI); err != nil {
		return err
	}
	if i.SizeBytes < 0 {
		return fmt.Errorf("%w: size_bytes must be non-negative", ErrInvalidSourceRequest)
	}
	return nil
}

// Validate checks SourceFetchResult structural, URI, and FileRef invariants.
func (r SourceFetchResult) Validate() error {
	if err := r.Item.Validate(); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidSourceRequest, err)
	}
	if r.File != nil {
		if err := r.File.Validate(); err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidSourceRequest, err)
		}
	}
	return nil
}

func validateCursor(cursor string) error {
	if cursor == "" {
		return nil
	}
	if len(cursor) > MaxSourceCursorBytes || !utf8.ValidString(cursor) {
		return fmt.Errorf("%w: invalid cursor length or UTF-8", ErrInvalidSourceRequest)
	}
	for _, r := range cursor {
		if unicode.IsControl(r) {
			return fmt.Errorf("%w: cursor must not contain control characters", ErrInvalidSourceRequest)
		}
	}
	return nil
}
