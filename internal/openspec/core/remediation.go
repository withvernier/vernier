package core

import "errors"

// Remediation describes a structured, actionable self-correction contract
// attached to sensor failures across arch check, erosion, reflexion, and spec validate.
type Remediation struct {
	Violation       string `json:"violation"`
	RuleID          string `json:"rule_id"`
	AllowedBoundary string `json:"allowed_boundary,omitempty"`
	RemediationHint string `json:"remediation_hint"`
	NextCmd         string `json:"next_cmd,omitempty"`
}

// RemediationError wraps an error with a structured Remediation payload while
// keeping standard error text and errors.Unwrap compatibility.
type RemediationError struct {
	Err         error
	Remediation Remediation
}

func (e *RemediationError) Error() string {
	if e == nil || e.Err == nil {
		return ""
	}
	return e.Err.Error()
}

func (e *RemediationError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// WrapRemediation attaches rem to err via *RemediationError.
func WrapRemediation(err error, rem Remediation) error {
	if err == nil {
		return nil
	}
	if rem.Violation == "" {
		rem.Violation = err.Error()
	}
	return &RemediationError{Err: err, Remediation: rem}
}

// ExtractRemediation extracts a structured Remediation from err if present.
func ExtractRemediation(err error) (*Remediation, bool) {
	var remErr *RemediationError
	if errors.As(err, &remErr) {
		cp := remErr.Remediation
		return &cp, true
	}
	return nil, false
}

// ArchViolation represents a structured architectural boundary violation
// (for example, an undeclared/forbidden component import) with remediation guidance.
type ArchViolation struct {
	From        string       `json:"from"`
	To          string       `json:"to"`
	Samples     []string     `json:"samples,omitempty"`
	Remediation *Remediation `json:"remediation,omitempty"`
}

// IsValidChangeSlug reports whether name is a valid non-reserved OpenSpec change slug.
func IsValidChangeSlug(name string) bool {
	return SlugRegex.MatchString(name) && name != "archive"
}
