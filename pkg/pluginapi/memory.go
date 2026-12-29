package pluginapi

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// MaxMemoryBankBytes bounds the byte length of a memory bank identifier/path.
	MaxMemoryBankBytes = 256
	// MaxMemoryQueryBytes bounds the optional ranking query text in memory/rank.
	MaxMemoryQueryBytes = 4096
	// MaxMemoryContentBytes bounds the retained entry body in memory/retain (256 KiB).
	MaxMemoryContentBytes = 256 << 10
	// MaxMemoryTagBytes bounds the byte length of a single memory tag or source_tag.
	MaxMemoryTagBytes = 128
	// MaxMemoryTags bounds the number of tags attached to a memory/rank or memory/retain request.
	MaxMemoryTags = 64
	// MaxMemoryRankCandidates bounds the number of candidate or ranked document IDs per memory/rank call.
	MaxMemoryRankCandidates = 1024
	// MaxMemoryTokensLimit bounds max_tokens in memory/rank.
	MaxMemoryTokensLimit = 32768
)

var (
	// ErrInvalidMemoryParams indicates a violation of a memory/* request contract.
	ErrInvalidMemoryParams = errors.New("pluginapi: invalid memory request params")
	// ErrInvalidMemoryResult indicates a violation of a memory/* response contract.
	ErrInvalidMemoryResult = errors.New("pluginapi: invalid memory response result")
	// ErrMemorySecretDetected indicates a secret or credential leak was detected in a memory payload.
	ErrMemorySecretDetected = errors.New("pluginapi: secret detected in memory payload")

	memoryTagRe    = regexp.MustCompile(`^[a-z0-9][a-z0-9._:-]{0,127}$`)
	memoryBudgetRe = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

	memorySecretPatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----`),
		regexp.MustCompile(`\b(?:ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{36,}\b`),
		regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9]{22}_[A-Za-z0-9]{59}\b`),
		regexp.MustCompile(`\b(?:A3T[A-Z0-9]|AKIA|ASIA|ABIA|ACCA|AGPA|AIDA|AIPA|ANPA|ANVA|APKA|AROA)[A-Z0-9]{16}\b`),
		regexp.MustCompile(`\bsk-ant-(?:api03|admin01)-[A-Za-z0-9_-]{20,}\b`),
		regexp.MustCompile(`\bsk-(?:proj|svcacct|admin)-[A-Za-z0-9_-]{20,}\b|\bsk-[A-Za-z0-9]{20}T3BlbkFJ[A-Za-z0-9]{20}\b`),
		regexp.MustCompile(`\b(?:glpat|gldt|glrt|glsoat)-[A-Za-z0-9_-]{20,}\b`),
		regexp.MustCompile(`\bxox(?:a|b|p|r|s|e)-[0-9A-Za-z-]{10,}\b`),
		regexp.MustCompile(`https://hooks\.slack\.com/services/T[A-Z0-9]{8,}/B[A-Z0-9]{8,}/[A-Za-z0-9]{20,}`),
		regexp.MustCompile(`\b(?:sk|rk)_live_[0-9A-Za-z]{24,}\b`),
		regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}\b`),
		regexp.MustCompile(`\b[0-9]{8,10}:AA[A-Za-z0-9_-]{33}\b`),
		regexp.MustCompile(`\bhf_[A-Za-z]{34,}\b`),
		regexp.MustCompile(`\bnpm_[A-Za-z0-9]{36}\b`),
		regexp.MustCompile(`\bpypi-AgEIcHlwaS5vcmc[A-Za-z0-9_-]{50,}\b`),
		regexp.MustCompile(`\bSG\.[A-Za-z0-9_-]{22}\.[A-Za-z0-9_-]{43}\b`),
		regexp.MustCompile(`\bhv[sb]\.[A-Za-z0-9_-]{24,}\b`),
		regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{10,}\.eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\b`),
		regexp.MustCompile(`(?i)\bauthorization\s*:\s*bearer\s+\S+`),
		regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9._~+/-]{16,}=*`),
	}
)

// MemoryRankParams is the strict JSON-RPC request payload for memory/rank.
type MemoryRankParams struct {
	Bank        string   `json:"bank"`
	Query       string   `json:"query,omitempty"`
	DocumentIDs []string `json:"document_ids,omitempty"`
	Tags        []string `json:"tags,omitempty"`
	TagsMatch   string   `json:"tags_match,omitempty"`
	Budget      string   `json:"budget,omitempty"`
	MaxTokens   int      `json:"max_tokens,omitempty"`
}

// MemoryRankResult is the strict JSON-RPC response payload for memory/rank.
// Only canonical SHA-256 document IDs may cross the boundary back into Core (ADR-0054).
type MemoryRankResult struct {
	DocumentIDs []string `json:"document_ids"`
}

// MemoryRetainParams is the strict JSON-RPC request payload for memory/retain.
type MemoryRetainParams struct {
	Bank              string   `json:"bank"`
	DocumentID        string   `json:"document_id"`
	Content           string   `json:"content"`
	Tags              []string `json:"tags"`
	ObservationScopes string   `json:"observation_scopes,omitempty"`
	Async             *bool    `json:"async,omitempty"`
}

// MemoryRetainResult is the strict JSON-RPC response payload for memory/retain.
type MemoryRetainResult struct {
	Retained bool `json:"retained"`
}

// MemoryInvalidateParams is the strict JSON-RPC request payload for memory/invalidate.
type MemoryInvalidateParams struct {
	Bank      string `json:"bank"`
	SourceTag string `json:"source_tag"`
}

// MemoryInvalidateResult is the strict JSON-RPC response payload for memory/invalidate.
type MemoryInvalidateResult struct {
	Invalidated int `json:"invalidated"`
}

// ValidateMemoryBank verifies that bank is a non-empty, normalized, single-line
// bank path or identifier free of traversal segments, URL schemes, queries, or control characters.
func ValidateMemoryBank(bank string) error {
	if bank == "" || strings.TrimSpace(bank) != bank || len(bank) > MaxMemoryBankBytes {
		return fmt.Errorf("%w: bank must be non-empty trimmed string <= %d bytes", ErrInvalidMemoryParams, MaxMemoryBankBytes)
	}
	if !utf8.ValidString(bank) || strings.Contains(bank, "://") {
		return fmt.Errorf("%w: bank must be a valid UTF-8 path/identifier without URL scheme", ErrInvalidMemoryParams)
	}
	for _, r := range bank {
		if unicode.IsControl(r) || unicode.IsSpace(r) || isUnsafePathRune(r) ||
			r == '\\' || r == '?' || r == '#' || r == '@' || r == '%' {
			return fmt.Errorf("%w: bank contains forbidden character U+%04X", ErrInvalidMemoryParams, r)
		}
	}
	if strings.Contains(bank, "//") || (len(bank) > 1 && strings.HasSuffix(bank, "/")) {
		return fmt.Errorf("%w: bank path must be normalized", ErrInvalidMemoryParams)
	}
	segs := strings.Split(strings.TrimPrefix(bank, "/"), "/")
	if len(segs) == 0 || (len(segs) == 1 && segs[0] == "") {
		return fmt.Errorf("%w: bank must contain at least one segment", ErrInvalidMemoryParams)
	}
	for _, seg := range segs {
		if seg == "" || seg == "." || seg == ".." {
			return fmt.Errorf("%w: bank contains empty or traversal segment", ErrInvalidMemoryParams)
		}
		for _, r := range seg {
			if !isAllowedBankRune(r) {
				return fmt.Errorf("%w: bank segment %q contains invalid character U+%04X", ErrInvalidMemoryParams, seg, r)
			}
		}
	}
	if cleaned := path.Clean(bank); cleaned != bank {
		return fmt.Errorf("%w: bank must be clean normalized path", ErrInvalidMemoryParams)
	}
	return nil
}

// ValidateMemoryDocumentID verifies that id is a canonical 64-character lowercase hex SHA-256 digest.
func ValidateMemoryDocumentID(id string) error {
	if len(id) != 64 || strings.ToLower(id) != id {
		return fmt.Errorf("document_id must be 64 lowercase hex characters")
	}
	if _, err := hex.DecodeString(id); err != nil {
		return fmt.Errorf("document_id contains non-hex characters")
	}
	return nil
}

// ValidateMemoryTag verifies that tag is a non-empty, safe lowercase identifier within MaxMemoryTagBytes.
func ValidateMemoryTag(tag string) error {
	if tag == "" || len(tag) > MaxMemoryTagBytes || !memoryTagRe.MatchString(tag) {
		return fmt.Errorf("tag %q must match %s (<= %d bytes)", tag, memoryTagRe.String(), MaxMemoryTagBytes)
	}
	return nil
}

// ValidateMemorySourceTag verifies that sourceTag is a valid non-empty source tag
// ("vrn-source-<64-lowercase-hex>").
func ValidateMemorySourceTag(sourceTag string) error {
	const prefix = "vrn-source-"
	if !strings.HasPrefix(sourceTag, prefix) {
		return fmt.Errorf("%w: source_tag must start with %q", ErrInvalidMemoryParams, prefix)
	}
	digest := strings.TrimPrefix(sourceTag, prefix)
	if len(digest) != 64 || strings.ToLower(digest) != digest {
		return fmt.Errorf("%w: source_tag must end with 64 lowercase hex characters", ErrInvalidMemoryParams)
	}
	if _, err := hex.DecodeString(digest); err != nil {
		return fmt.Errorf("%w: source_tag contains invalid hex digest", ErrInvalidMemoryParams)
	}
	return nil
}

// ValidateMemoryNoSecrets scans raw JSON or text (such as responses or RPC error messages)
// and fails closed if any forbidden secret key or credential token is present.
func ValidateMemoryNoSecrets(raw []byte) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil
	}
	if !utf8.Valid(trimmed) {
		return fmt.Errorf("%w: payload is not valid UTF-8", ErrInvalidMemoryResult)
	}
	var doc any
	if err := json.Unmarshal(trimmed, &doc); err == nil {
		if err := scanMemoryJSONForSecrets(doc); err != nil {
			return err
		}
	}
	return scanTextForMemorySecrets(string(trimmed))
}

// Validate checks structural, identifier, and size bounds on MemoryRankParams.
func (p MemoryRankParams) Validate() error {
	if err := ValidateMemoryBank(p.Bank); err != nil {
		return err
	}
	if len(p.Query) > MaxMemoryQueryBytes {
		return fmt.Errorf("%w: query exceeds %d bytes", ErrInvalidMemoryParams, MaxMemoryQueryBytes)
	}
	if !utf8.ValidString(p.Query) || strings.ContainsRune(p.Query, '\x00') {
		return fmt.Errorf("%w: query must be valid UTF-8 without NUL", ErrInvalidMemoryParams)
	}
	if len(p.DocumentIDs) > MaxMemoryRankCandidates {
		return fmt.Errorf("%w: document_ids count %d exceeds max %d", ErrInvalidMemoryParams, len(p.DocumentIDs), MaxMemoryRankCandidates)
	}
	seenDocs := make(map[string]struct{}, len(p.DocumentIDs))
	for i, id := range p.DocumentIDs {
		if err := ValidateMemoryDocumentID(id); err != nil {
			return fmt.Errorf("%w: document_ids[%d]: %w", ErrInvalidMemoryParams, i, err)
		}
		if _, dup := seenDocs[id]; dup {
			return fmt.Errorf("%w: duplicate document_id at index %d", ErrInvalidMemoryParams, i)
		}
		seenDocs[id] = struct{}{}
	}
	if err := validateMemoryTagSlice(p.Tags, false); err != nil {
		return err
	}
	if p.TagsMatch != "" && !memoryBudgetRe.MatchString(p.TagsMatch) {
		return fmt.Errorf("%w: invalid tags_match %q", ErrInvalidMemoryParams, p.TagsMatch)
	}
	if p.Budget != "" && !memoryBudgetRe.MatchString(p.Budget) {
		return fmt.Errorf("%w: invalid budget %q", ErrInvalidMemoryParams, p.Budget)
	}
	if p.MaxTokens < 0 || p.MaxTokens > MaxMemoryTokensLimit {
		return fmt.Errorf("%w: max_tokens %d out of range [0..%d]", ErrInvalidMemoryParams, p.MaxTokens, MaxMemoryTokensLimit)
	}
	return nil
}

// Validate checks structural, identifier, and secret-free invariants on MemoryRankResult.
func (r MemoryRankResult) Validate() error {
	if len(r.DocumentIDs) > MaxMemoryRankCandidates {
		return fmt.Errorf("%w: document_ids count %d exceeds max %d", ErrInvalidMemoryResult, len(r.DocumentIDs), MaxMemoryRankCandidates)
	}
	for i, id := range r.DocumentIDs {
		if err := scanTextForMemorySecrets(id); err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidMemoryResult, err)
		}
		if err := ValidateMemoryDocumentID(id); err != nil {
			return fmt.Errorf("%w: document_ids[%d]: %w", ErrInvalidMemoryResult, i, err)
		}
	}
	return nil
}

// Validate checks structural, identifier, and size bounds on MemoryRetainParams.
func (p MemoryRetainParams) Validate() error {
	if err := ValidateMemoryBank(p.Bank); err != nil {
		return err
	}
	if err := ValidateMemoryDocumentID(p.DocumentID); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidMemoryParams, err)
	}
	if strings.TrimSpace(p.Content) == "" {
		return fmt.Errorf("%w: content must be non-empty", ErrInvalidMemoryParams)
	}
	if len(p.Content) > MaxMemoryContentBytes {
		return fmt.Errorf("%w: content size %d exceeds max %d bytes", ErrInvalidMemoryParams, len(p.Content), MaxMemoryContentBytes)
	}
	if !utf8.ValidString(p.Content) || strings.ContainsRune(p.Content, '\x00') {
		return fmt.Errorf("%w: content must be valid UTF-8 without NUL", ErrInvalidMemoryParams)
	}
	if err := validateMemoryTagSlice(p.Tags, true); err != nil {
		return err
	}
	hasSourceTag := false
	for _, tag := range p.Tags {
		if strings.HasPrefix(tag, "vrn-source-") {
			if err := ValidateMemorySourceTag(tag); err != nil {
				return err
			}
			hasSourceTag = true
		}
	}
	if !hasSourceTag {
		return fmt.Errorf("%w: tags must include at least one valid vrn-source-<sha256> tag", ErrInvalidMemoryParams)
	}
	if p.ObservationScopes != "" && !memoryBudgetRe.MatchString(p.ObservationScopes) {
		return fmt.Errorf("%w: invalid observation_scopes %q", ErrInvalidMemoryParams, p.ObservationScopes)
	}
	return nil
}

// Validate checks invariants on MemoryRetainResult.
func (r MemoryRetainResult) Validate() error {
	if !r.Retained {
		return fmt.Errorf("%w: retain result was not acknowledged (retained=false)", ErrInvalidMemoryResult)
	}
	return nil
}

// Validate checks structural and identifier invariants on MemoryInvalidateParams.
func (p MemoryInvalidateParams) Validate() error {
	if err := ValidateMemoryBank(p.Bank); err != nil {
		return err
	}
	return ValidateMemorySourceTag(p.SourceTag)
}

// Validate checks invariants on MemoryInvalidateResult.
func (r MemoryInvalidateResult) Validate() error {
	if r.Invalidated < 0 {
		return fmt.Errorf("%w: invalidated count %d must be non-negative", ErrInvalidMemoryResult, r.Invalidated)
	}
	return nil
}

// ParseMemoryRankParams strictly decodes and validates a memory/rank request payload.
func ParseMemoryRankParams(data []byte) (MemoryRankParams, error) {
	var p MemoryRankParams
	if err := decodeStrictJSON(data, &p); err != nil {
		return MemoryRankParams{}, fmt.Errorf("%w: %w", ErrInvalidMemoryParams, err)
	}
	if err := p.Validate(); err != nil {
		return MemoryRankParams{}, err
	}
	return p, nil
}

// ParseMemoryRankResult strictly decodes, scans for secrets, and validates a memory/rank response payload.
func ParseMemoryRankResult(data []byte) (MemoryRankResult, error) {
	if err := ValidateMemoryNoSecrets(data); err != nil {
		return MemoryRankResult{}, fmt.Errorf("%w: %w", ErrInvalidMemoryResult, err)
	}
	var r MemoryRankResult
	if err := decodeStrictJSON(data, &r); err != nil {
		return MemoryRankResult{}, fmt.Errorf("%w: %w", ErrInvalidMemoryResult, err)
	}
	if r.DocumentIDs == nil {
		return MemoryRankResult{}, fmt.Errorf("%w: document_ids field is required", ErrInvalidMemoryResult)
	}
	if err := r.Validate(); err != nil {
		return MemoryRankResult{}, err
	}
	return r, nil
}

// ParseMemoryRetainParams strictly decodes and validates a memory/retain request payload.
func ParseMemoryRetainParams(data []byte) (MemoryRetainParams, error) {
	var p MemoryRetainParams
	if err := decodeStrictJSON(data, &p); err != nil {
		return MemoryRetainParams{}, fmt.Errorf("%w: %w", ErrInvalidMemoryParams, err)
	}
	if err := p.Validate(); err != nil {
		return MemoryRetainParams{}, err
	}
	return p, nil
}

// ParseMemoryRetainResult strictly decodes, scans for secrets, and validates a memory/retain response payload.
func ParseMemoryRetainResult(data []byte) (MemoryRetainResult, error) {
	if err := ValidateMemoryNoSecrets(data); err != nil {
		return MemoryRetainResult{}, fmt.Errorf("%w: %w", ErrInvalidMemoryResult, err)
	}
	var r MemoryRetainResult
	if err := decodeStrictJSON(data, &r); err != nil {
		return MemoryRetainResult{}, fmt.Errorf("%w: %w", ErrInvalidMemoryResult, err)
	}
	if err := r.Validate(); err != nil {
		return MemoryRetainResult{}, err
	}
	return r, nil
}

// ParseMemoryInvalidateParams strictly decodes and validates a memory/invalidate request payload.
func ParseMemoryInvalidateParams(data []byte) (MemoryInvalidateParams, error) {
	var p MemoryInvalidateParams
	if err := decodeStrictJSON(data, &p); err != nil {
		return MemoryInvalidateParams{}, fmt.Errorf("%w: %w", ErrInvalidMemoryParams, err)
	}
	if err := p.Validate(); err != nil {
		return MemoryInvalidateParams{}, err
	}
	return p, nil
}

// ParseMemoryInvalidateResult strictly decodes, scans for secrets, and validates a memory/invalidate response payload.
func ParseMemoryInvalidateResult(data []byte) (MemoryInvalidateResult, error) {
	if err := ValidateMemoryNoSecrets(data); err != nil {
		return MemoryInvalidateResult{}, fmt.Errorf("%w: %w", ErrInvalidMemoryResult, err)
	}
	var r MemoryInvalidateResult
	if err := decodeStrictJSON(data, &r); err != nil {
		return MemoryInvalidateResult{}, fmt.Errorf("%w: %w", ErrInvalidMemoryResult, err)
	}
	if err := r.Validate(); err != nil {
		return MemoryInvalidateResult{}, err
	}
	return r, nil
}

func validateMemoryTagSlice(tags []string, requireNonEmpty bool) error {
	if requireNonEmpty && len(tags) == 0 {
		return fmt.Errorf("%w: tags must be non-empty", ErrInvalidMemoryParams)
	}
	if len(tags) > MaxMemoryTags {
		return fmt.Errorf("%w: tags count %d exceeds max %d", ErrInvalidMemoryParams, len(tags), MaxMemoryTags)
	}
	seen := make(map[string]struct{}, len(tags))
	for i, tag := range tags {
		if err := ValidateMemoryTag(tag); err != nil {
			return fmt.Errorf("%w: tags[%d]: %w", ErrInvalidMemoryParams, i, err)
		}
		if _, dup := seen[tag]; dup {
			return fmt.Errorf("%w: duplicate tag %q", ErrInvalidMemoryParams, tag)
		}
		seen[tag] = struct{}{}
	}
	return nil
}

func isAllowedBankRune(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') ||
		(r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.'
}

func scanMemoryJSONForSecrets(v any) error {
	switch typed := v.(type) {
	case map[string]any:
		for k, child := range typed {
			norm := strings.ToLower(strings.TrimSpace(k))
			if _, banned := forbiddenAttributeKeys[norm]; banned || IsForbiddenSurveillanceKey(norm) {
				return fmt.Errorf("%w: forbidden response field %q", ErrMemorySecretDetected, k)
			}
			if strings.Contains(norm, "secret") || strings.Contains(norm, "api_key") ||
				strings.Contains(norm, "apikey") || strings.Contains(norm, "password") ||
				strings.Contains(norm, "authorization") || strings.Contains(norm, "bearer") {
				return fmt.Errorf("%w: forbidden credential key %q", ErrMemorySecretDetected, k)
			}
			if err := scanMemoryJSONForSecrets(child); err != nil {
				return err
			}
		}
	case []any:
		for _, elem := range typed {
			if err := scanMemoryJSONForSecrets(elem); err != nil {
				return err
			}
		}
	case string:
		if err := scanTextForMemorySecrets(typed); err != nil {
			return err
		}
	}
	return nil
}

func scanTextForMemorySecrets(text string) error {
	if text == "" {
		return nil
	}
	for _, pat := range memorySecretPatterns {
		if pat.MatchString(text) {
			return fmt.Errorf("%w: credential pattern detected", ErrMemorySecretDetected)
		}
	}
	return nil
}
