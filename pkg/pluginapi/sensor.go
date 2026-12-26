package pluginapi

import (
	"encoding/hex"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// SensorMode identifies whether a sensor checks the entire tree or a diff against base_sha.
type SensorMode string

// SensorSeverity identifies the severity level of a SensorDiagnostic.
type SensorSeverity string

// SensorEnforcement identifies whether a sensor can block A0 acceptance.
type SensorEnforcement string

// SensorStatus identifies the outcome of running one sensor plugin.
type SensorStatus string

const (
	// CapabilitySensorV1 is the capability name for deterministic A0 sensor plugins (ADR-0064).
	CapabilitySensorV1 Capability = "sensor.v1"

	// MethodSensorCheck is the JSON-RPC method invoked on sensor.v1 plugins.
	MethodSensorCheck = "sensor/check"

	// SensorModeFull inspects the entire read-only snapshot at tree_sha.
	SensorModeFull SensorMode = "full"
	// SensorModeDiff inspects changes between base_sha and tree_sha.
	SensorModeDiff SensorMode = "diff"

	SensorSeverityError   SensorSeverity = "error"
	SensorSeverityWarning SensorSeverity = "warning"
	SensorSeverityInfo    SensorSeverity = "info"

	SensorEnforcementBlocking SensorEnforcement = "blocking"
	SensorEnforcementAdvisory SensorEnforcement = "advisory"

	SensorStatusPass  SensorStatus = "pass"
	SensorStatusFail  SensorStatus = "fail"
	SensorStatusError SensorStatus = "error"

	// MaxSensorDiagnostics bounds diagnostics returned by a single sensor invocation.
	MaxSensorDiagnostics = 500
	// MaxSensorDiagnosticMessageBytes bounds individual diagnostic message/snippet bytes.
	MaxSensorDiagnosticMessageBytes = 4096
	// MaxSensorSummaryBytes bounds SensorCheckResult.Summary bytes.
	MaxSensorSummaryBytes = 4096
	// MaxSensorPathBytes bounds relative file paths in diagnostics and changed_files.
	MaxSensorPathBytes = 1024
	// MaxSensorChangedFiles bounds changed_files passed in SensorCheckParams.
	MaxSensorChangedFiles = 10000
)

var (
	// ErrInvalidSensorParams indicates a violation of the sensor/check request contract.
	ErrInvalidSensorParams = errors.New("pluginapi: invalid sensor check params")
	// ErrInvalidSensorResult indicates a violation of the sensor/check response contract.
	ErrInvalidSensorResult = errors.New("pluginapi: invalid sensor check result")
	// ErrInvalidSensorDiagnostic indicates an invalid or unsafe sensor diagnostic entry.
	ErrInvalidSensorDiagnostic = errors.New("pluginapi: invalid sensor diagnostic")

	sensorRuleIDRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]{0,127}$`)
)

// SensorCheckParams is the strict request payload for sensor/check (sensor.v1).
type SensorCheckParams struct {
	Mode         SensorMode `json:"mode"`
	TreeSHA      string     `json:"tree_sha"`
	BaseSHA      string     `json:"base_sha,omitempty"`
	SnapshotDir  string     `json:"snapshot_dir"`
	ChangedFiles []string   `json:"changed_files,omitempty"`
}

// SensorDiagnostic represents one normalized finding reported by a sensor plugin.
type SensorDiagnostic struct {
	Path      string         `json:"path"`
	Line      int            `json:"line,omitempty"`
	EndLine   int            `json:"end_line,omitempty"`
	Column    int            `json:"column,omitempty"`
	EndColumn int            `json:"end_column,omitempty"`
	Severity  SensorSeverity `json:"severity"`
	RuleID    string         `json:"rule_id"`
	Message   string         `json:"message"`
	Snippet   string         `json:"snippet,omitempty"`
	DocsURL   string         `json:"docs_url,omitempty"`
}

// SensorCheckResult is the strict response payload for sensor/check (sensor.v1).
type SensorCheckResult struct {
	Passed      bool               `json:"passed"`
	Summary     string             `json:"summary,omitempty"`
	Diagnostics []SensorDiagnostic `json:"diagnostics,omitempty"`
	Truncated   bool               `json:"truncated,omitempty"`
	TotalCount  int                `json:"total_count,omitempty"`
	DurationMS  int64              `json:"duration_ms,omitempty"`
}

// ParseSensorCheckParams strictly decodes and validates a sensor/check request payload.
func ParseSensorCheckParams(data []byte) (SensorCheckParams, error) {
	var p SensorCheckParams
	if err := decodeStrictJSON(data, &p); err != nil {
		return SensorCheckParams{}, fmt.Errorf("%w: %w", ErrInvalidSensorParams, err)
	}
	if err := p.Validate(); err != nil {
		return SensorCheckParams{}, err
	}
	return p, nil
}

// ParseSensorCheckResult strictly decodes and validates a sensor/check response payload.
func ParseSensorCheckResult(data []byte) (SensorCheckResult, error) {
	var r SensorCheckResult
	if err := decodeStrictJSON(data, &r); err != nil {
		return SensorCheckResult{}, fmt.Errorf("%w: %w", ErrInvalidSensorResult, err)
	}
	if err := r.Validate(); err != nil {
		return SensorCheckResult{}, err
	}
	return r, nil
}

// ValidateSensorMode checks that mode is either "full" or "diff".
func ValidateSensorMode(mode SensorMode) error {
	switch mode {
	case SensorModeFull, SensorModeDiff:
		return nil
	default:
		return fmt.Errorf("%w: unsupported mode %q", ErrInvalidSensorParams, mode)
	}
}

// ValidateSensorEnforcement checks that enforcement is either "blocking" or "advisory".
func ValidateSensorEnforcement(e SensorEnforcement) error {
	switch e {
	case SensorEnforcementBlocking, SensorEnforcementAdvisory:
		return nil
	default:
		return fmt.Errorf("%w: unsupported enforcement %q", ErrInvalidSensorParams, e)
	}
}

// ValidateSensorSeverity checks that severity is error, warning, or info.
func ValidateSensorSeverity(s SensorSeverity) error {
	switch s {
	case SensorSeverityError, SensorSeverityWarning, SensorSeverityInfo:
		return nil
	default:
		return fmt.Errorf("%w: unsupported severity %q", ErrInvalidSensorDiagnostic, s)
	}
}

// ValidateSensorPath enforces strict relative POSIX paths without traversal,
// drive letters, absolute roots, backslashes, or control/bidi characters.
func ValidateSensorPath(rel string) error {
	if rel == "" || len(rel) > MaxSensorPathBytes {
		return fmt.Errorf("%w: path must be 1..%d bytes", ErrInvalidSensorDiagnostic, MaxSensorPathBytes)
	}
	if !utf8.ValidString(rel) {
		return fmt.Errorf("%w: path must be valid UTF-8", ErrInvalidSensorDiagnostic)
	}
	if strings.ContainsRune(rel, '\\') {
		return fmt.Errorf("%w: path must use '/' separators (%q)", ErrInvalidSensorDiagnostic, rel)
	}
	if strings.HasPrefix(rel, "/") || filepath.IsAbs(rel) {
		return fmt.Errorf("%w: absolute path is forbidden (%q)", ErrInvalidSensorDiagnostic, rel)
	}
	if len(rel) >= 2 && rel[1] == ':' {
		return fmt.Errorf("%w: drive-prefixed path is forbidden (%q)", ErrInvalidSensorDiagnostic, rel)
	}
	for _, r := range rel {
		if unicode.IsControl(r) || isUnsafePathRune(r) {
			return fmt.Errorf("%w: unsafe character U+%04X in path", ErrInvalidSensorDiagnostic, r)
		}
	}
	if strings.HasSuffix(rel, "/") || strings.Contains(rel, "//") {
		return fmt.Errorf("%w: path must be normalized (%q)", ErrInvalidSensorDiagnostic, rel)
	}
	for _, seg := range strings.Split(rel, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return fmt.Errorf("%w: path traversal or dot segment forbidden (%q)", ErrInvalidSensorDiagnostic, rel)
		}
	}
	cleaned := path.Clean(rel)
	if cleaned != rel || cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return fmt.Errorf("%w: path must be clean relative path (%q)", ErrInvalidSensorDiagnostic, rel)
	}
	return nil
}

// Validate checks all structural and security invariants of SensorCheckParams.
func (p SensorCheckParams) Validate() error {
	if err := ValidateSensorMode(p.Mode); err != nil {
		return err
	}
	if !isValidGitSHA(p.TreeSHA) {
		return fmt.Errorf("%w: tree_sha must be 40 or 64 lowercase hex characters", ErrInvalidSensorParams)
	}
	if p.Mode == SensorModeDiff {
		if !isValidGitSHA(p.BaseSHA) {
			return fmt.Errorf("%w: base_sha is required in diff mode and must be 40 or 64 lowercase hex characters", ErrInvalidSensorParams)
		}
	} else if p.BaseSHA != "" && !isValidGitSHA(p.BaseSHA) {
		return fmt.Errorf("%w: base_sha must be 40 or 64 lowercase hex characters", ErrInvalidSensorParams)
	}
	if err := validateSnapshotDir(p.SnapshotDir); err != nil {
		return err
	}
	if len(p.ChangedFiles) > MaxSensorChangedFiles {
		return fmt.Errorf("%w: changed_files exceeds limit (%d > %d)", ErrInvalidSensorParams, len(p.ChangedFiles), MaxSensorChangedFiles)
	}
	for i, f := range p.ChangedFiles {
		if err := ValidateSensorPath(f); err != nil {
			return fmt.Errorf("%w: changed_files[%d]: %w", ErrInvalidSensorParams, i, err)
		}
	}
	return nil
}

// Validate checks path-traversal safety, line/column monotonicity, severity, rule_id, and bounds.
func (d SensorDiagnostic) Validate() error {
	if err := ValidateSensorPath(d.Path); err != nil {
		return err
	}
	if err := validateDiagnosticSpan(d); err != nil {
		return err
	}
	if err := ValidateSensorSeverity(d.Severity); err != nil {
		return err
	}
	if !sensorRuleIDRe.MatchString(d.RuleID) {
		return fmt.Errorf("%w: invalid rule_id %q", ErrInvalidSensorDiagnostic, d.RuleID)
	}
	msg := strings.TrimSpace(d.Message)
	if msg == "" || !utf8.ValidString(d.Message) || strings.ContainsRune(d.Message, '\x00') || len(d.Message) > MaxSensorDiagnosticMessageBytes {
		return fmt.Errorf("%w: invalid diagnostic message", ErrInvalidSensorDiagnostic)
	}
	if d.Snippet != "" {
		if !utf8.ValidString(d.Snippet) || strings.ContainsRune(d.Snippet, '\x00') || len(d.Snippet) > MaxSensorDiagnosticMessageBytes {
			return fmt.Errorf("%w: invalid diagnostic snippet", ErrInvalidSensorDiagnostic)
		}
	}
	if d.DocsURL != "" {
		if err := validateURLValue(d.DocsURL); err != nil {
			return fmt.Errorf("%w: invalid docs_url: %w", ErrInvalidSensorDiagnostic, err)
		}
	}
	return nil
}

// Validate checks diagnostic limits (max 500), per-diagnostic safety, and fail-closed consistency.
func (r SensorCheckResult) Validate() error {
	if len(r.Diagnostics) > MaxSensorDiagnostics {
		return fmt.Errorf("%w: diagnostics count %d exceeds max %d", ErrInvalidSensorResult, len(r.Diagnostics), MaxSensorDiagnostics)
	}
	if r.DurationMS < 0 {
		return fmt.Errorf("%w: duration_ms must be non-negative", ErrInvalidSensorResult)
	}
	if r.Summary != "" {
		if !utf8.ValidString(r.Summary) || strings.ContainsRune(r.Summary, '\x00') || len(r.Summary) > MaxSensorSummaryBytes {
			return fmt.Errorf("%w: invalid summary", ErrInvalidSensorResult)
		}
	}
	if r.TotalCount < 0 {
		return fmt.Errorf("%w: total_count must be non-negative", ErrInvalidSensorResult)
	}
	if r.TotalCount > 0 && r.TotalCount < len(r.Diagnostics) {
		return fmt.Errorf("%w: total_count %d < diagnostics length %d", ErrInvalidSensorResult, r.TotalCount, len(r.Diagnostics))
	}
	if r.Truncated && r.TotalCount > 0 && r.TotalCount <= len(r.Diagnostics) {
		return fmt.Errorf("%w: truncated=true requires total_count > diagnostics length", ErrInvalidSensorResult)
	}
	if !r.Truncated && r.TotalCount > len(r.Diagnostics) {
		return fmt.Errorf("%w: truncated=false with total_count %d > diagnostics length %d", ErrInvalidSensorResult, r.TotalCount, len(r.Diagnostics))
	}

	for i, d := range r.Diagnostics {
		if err := d.Validate(); err != nil {
			return fmt.Errorf("%w: diagnostics[%d]: %w", ErrInvalidSensorResult, i, err)
		}
		if r.Passed && d.Severity == SensorSeverityError {
			return fmt.Errorf("%w: passed=true conflicts with error-severity diagnostic[%d] (%s)", ErrInvalidSensorResult, i, d.RuleID)
		}
	}
	return nil
}

func validateSnapshotDir(dir string) error {
	if dir == "" || !utf8.ValidString(dir) || strings.ContainsAny(dir, "\r\n\x00") || !filepath.IsAbs(dir) {
		return fmt.Errorf("%w: snapshot_dir must be a clean absolute path", ErrInvalidSensorParams)
	}
	if filepath.Clean(dir) != dir {
		return fmt.Errorf("%w: snapshot_dir must be normalized", ErrInvalidSensorParams)
	}
	return nil
}

func validateDiagnosticSpan(d SensorDiagnostic) error {
	if d.Line < 0 || d.EndLine < 0 || d.Column < 0 || d.EndColumn < 0 {
		return fmt.Errorf("%w: negative line/column coordinates", ErrInvalidSensorDiagnostic)
	}
	if d.EndLine > 0 && (d.Line == 0 || d.EndLine < d.Line) {
		return fmt.Errorf("%w: end_line %d invalid for line %d", ErrInvalidSensorDiagnostic, d.EndLine, d.Line)
	}
	if d.Column > 0 && d.Line == 0 {
		return fmt.Errorf("%w: column %d requires line > 0", ErrInvalidSensorDiagnostic, d.Column)
	}
	if d.EndColumn > 0 {
		if d.Column == 0 {
			return fmt.Errorf("%w: end_column %d requires column > 0", ErrInvalidSensorDiagnostic, d.EndColumn)
		}
		if (d.EndLine == 0 || d.EndLine == d.Line) && d.EndColumn < d.Column {
			return fmt.Errorf("%w: end_column %d < column %d on same line", ErrInvalidSensorDiagnostic, d.EndColumn, d.Column)
		}
	}
	return nil
}

func isValidGitSHA(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	if strings.ToLower(s) != s {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func isUnsafePathRune(r rune) bool {
	switch {
	case r == 0x200B || r == 0x200C || r == 0x200D || r == 0x2060 || r == 0xFEFF:
		return true
	case r >= 0x202A && r <= 0x202E:
		return true
	case r >= 0x2066 && r <= 0x2069:
		return true
	case r >= 0xE0000 && r <= 0xE007F:
		return true
	default:
		return false
	}
}
