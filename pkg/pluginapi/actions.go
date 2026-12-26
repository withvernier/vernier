package pluginapi

import (
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	// CapabilityActionExecute identifies plugins that can execute declarative workflow actions (ADR-0064).
	CapabilityActionExecute Capability = "action.execute"

	// MethodActionExecute is the JSON-RPC method invoked on action.execute plugins.
	MethodActionExecute = "action/execute"

	// Action risk tiers enforced by Vernier's workflow approval gate.
	ActionRiskReadOnly      = "read_only"
	ActionRiskNotify        = "notify"
	ActionRiskExternalWrite = "external_write"

	// Action execution outcomes returned by action/execute plugins.
	ActionStatusExecuted       = "executed"
	ActionStatusUncertain      = "uncertain"
	ActionStatusFailedPreWrite = "failed_pre_write"

	// Structural bounds for action/execute wire payloads.
	MaxActionIDRunes             = 128
	MaxActionIdempotencyKeyRunes = 160
	MaxActionExternalIDRunes     = 256
	MaxActionErrorRunes          = 2048
	MaxActionMapKeys             = 64
	MaxActionPayloadDepth        = 8
)

var (
	// ErrInvalidActionParams indicates a violation of the action/execute request contract.
	ErrInvalidActionParams = errors.New("pluginapi: invalid action execute params")
	// ErrInvalidActionResult indicates a violation of the action/execute response contract.
	ErrInvalidActionResult = errors.New("pluginapi: invalid action execute result")

	actionIDRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]{0,127}$`)
)

// ActionExecuteParams is the strict request payload for action/execute.
type ActionExecuteParams struct {
	ActionID       string         `json:"action_id"`
	RiskTier       string         `json:"risk_tier"`
	IdempotencyKey string         `json:"idempotency_key"`
	ApprovalDigest string         `json:"approval_digest,omitempty"`
	Input          map[string]any `json:"input,omitempty"`
}

// ActionExecuteResult is the strict response payload for action/execute.
type ActionExecuteResult struct {
	Status     string         `json:"status"`
	ExternalID string         `json:"external_id,omitempty"`
	Error      string         `json:"error,omitempty"`
	Output     map[string]any `json:"output,omitempty"`
	RetrySafe  bool           `json:"retry_safe,omitempty"`
}

// IsValidActionRiskTier reports whether tier is read_only, notify, or external_write.
func IsValidActionRiskTier(tier string) bool {
	switch tier {
	case ActionRiskReadOnly, ActionRiskNotify, ActionRiskExternalWrite:
		return true
	default:
		return false
	}
}

// IsValidActionStatus reports whether status is executed, uncertain, or failed_pre_write.
func IsValidActionStatus(status string) bool {
	switch status {
	case ActionStatusExecuted, ActionStatusUncertain, ActionStatusFailedPreWrite:
		return true
	default:
		return false
	}
}

// IsValidApprovalDigest reports whether digest is a 64-character lowercase hex SHA-256 digest.
func IsValidApprovalDigest(digest string) bool {
	if len(digest) != 64 || strings.ToLower(digest) != digest {
		return false
	}
	_, err := hex.DecodeString(digest)
	return err == nil
}

// Validate checks all structural and security invariants of ActionExecuteParams.
func (p ActionExecuteParams) Validate() error {
	return ValidateActionParams(p)
}

// Validate checks all structural and security invariants of ActionExecuteResult.
func (r ActionExecuteResult) Validate() error {
	return ValidateActionResult(r)
}

// ValidateActionParams validates an action/execute request payload.
func ValidateActionParams(p ActionExecuteParams) error {
	if !actionIDRe.MatchString(p.ActionID) || utf8.RuneCountInString(p.ActionID) > MaxActionIDRunes {
		return fmt.Errorf("%w: invalid action_id %q", ErrInvalidActionParams, p.ActionID)
	}
	if !IsValidActionRiskTier(p.RiskTier) {
		return fmt.Errorf("%w: unsupported risk_tier %q", ErrInvalidActionParams, p.RiskTier)
	}
	if strings.TrimSpace(p.IdempotencyKey) == "" {
		return fmt.Errorf("%w: idempotency_key is required", ErrInvalidActionParams)
	}
	if err := validateActionLineField(ErrInvalidActionParams, "idempotency_key", p.IdempotencyKey, MaxActionIdempotencyKeyRunes); err != nil {
		return err
	}
	if p.ApprovalDigest != "" && !IsValidApprovalDigest(p.ApprovalDigest) {
		return fmt.Errorf("%w: approval_digest must be 64 lowercase hex characters", ErrInvalidActionParams)
	}
	if err := validateActionMap(ErrInvalidActionParams, "input", p.Input, 0); err != nil {
		return err
	}
	return nil
}

// ValidateActionResult validates an action/execute response payload.
func ValidateActionResult(r ActionExecuteResult) error {
	if !IsValidActionStatus(r.Status) {
		return fmt.Errorf("%w: unsupported status %q", ErrInvalidActionResult, r.Status)
	}
	if r.Status == ActionStatusExecuted && strings.TrimSpace(r.Error) != "" {
		return fmt.Errorf("%w: executed result must not include non-empty error", ErrInvalidActionResult)
	}
	if err := validateActionLineField(ErrInvalidActionResult, "external_id", r.ExternalID, MaxActionExternalIDRunes); err != nil {
		return err
	}
	if r.Error != "" {
		if !utf8.ValidString(r.Error) || strings.ContainsRune(r.Error, '\x00') {
			return fmt.Errorf("%w: error contains invalid UTF-8 or NUL byte", ErrInvalidActionResult)
		}
		if utf8.RuneCountInString(r.Error) > MaxActionErrorRunes {
			return fmt.Errorf("%w: error exceeds %d runes", ErrInvalidActionResult, MaxActionErrorRunes)
		}
	}
	if err := validateActionMap(ErrInvalidActionResult, "output", r.Output, 0); err != nil {
		return err
	}
	return nil
}

// ParseActionExecuteParams strictly decodes and validates action/execute request JSON.
func ParseActionExecuteParams(data []byte) (ActionExecuteParams, error) {
	var p ActionExecuteParams
	if err := decodeStrictJSON(data, &p); err != nil {
		return ActionExecuteParams{}, fmt.Errorf("%w: %w", ErrInvalidActionParams, err)
	}
	if err := ValidateActionParams(p); err != nil {
		return ActionExecuteParams{}, err
	}
	return p, nil
}

// ParseActionExecuteResult strictly decodes and validates action/execute response JSON.
func ParseActionExecuteResult(data []byte) (ActionExecuteResult, error) {
	var r ActionExecuteResult
	if err := decodeStrictJSON(data, &r); err != nil {
		return ActionExecuteResult{}, fmt.Errorf("%w: %w", ErrInvalidActionResult, err)
	}
	if err := ValidateActionResult(r); err != nil {
		return ActionExecuteResult{}, err
	}
	return r, nil
}

func validateActionLineField(sentinel error, name, val string, maxRunes int) error {
	if val == "" {
		return nil
	}
	if !utf8.ValidString(val) || strings.ContainsAny(val, "\r\n\x00") {
		return fmt.Errorf("%w: %s must be valid single-line UTF-8 without control characters", sentinel, name)
	}
	if utf8.RuneCountInString(val) > maxRunes {
		return fmt.Errorf("%w: %s exceeds %d runes", sentinel, name, maxRunes)
	}
	return nil
}

func validateActionMap(sentinel error, field string, m map[string]any, depth int) error {
	if len(m) == 0 {
		return nil
	}
	if depth > MaxActionPayloadDepth {
		return fmt.Errorf("%w: %s exceeds max nesting depth %d", sentinel, field, MaxActionPayloadDepth)
	}
	if len(m) > MaxActionMapKeys {
		return fmt.Errorf("%w: %s exceeds max key count (%d > %d)", sentinel, field, len(m), MaxActionMapKeys)
	}
	for k, v := range m {
		if strings.TrimSpace(k) == "" || !utf8.ValidString(k) || strings.ContainsAny(k, "\r\n\x00") {
			return fmt.Errorf("%w: invalid key %q in %s", sentinel, k, field)
		}
		if err := validateActionValue(sentinel, field+"."+k, v, depth+1); err != nil {
			return err
		}
	}
	return nil
}

func validateActionValue(sentinel error, field string, v any, depth int) error {
	if depth > MaxActionPayloadDepth {
		return fmt.Errorf("%w: %s exceeds max nesting depth %d", sentinel, field, MaxActionPayloadDepth)
	}
	switch typed := v.(type) {
	case nil, bool, int, int32, int64, uint, uint32, uint64, float32, float64:
		return nil
	case string:
		if !utf8.ValidString(typed) || strings.ContainsRune(typed, '\x00') {
			return fmt.Errorf("%w: %s contains invalid UTF-8 or NUL byte", sentinel, field)
		}
		return nil
	case map[string]any:
		return validateActionMap(sentinel, field, typed, depth)
	case []any:
		for i, elem := range typed {
			if err := validateActionValue(sentinel, fmt.Sprintf("%s[%d]", field, i), elem, depth+1); err != nil {
				return err
			}
		}
		return nil
	case []string:
		for i, elem := range typed {
			if !utf8.ValidString(elem) || strings.ContainsRune(elem, '\x00') {
				return fmt.Errorf("%w: %s[%d] contains invalid UTF-8 or NUL byte", sentinel, field, i)
			}
		}
		return nil
	default:
		return nil
	}
}
