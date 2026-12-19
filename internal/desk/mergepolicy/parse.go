// Package mergepolicy parses project merge checks and derived artifact rules.
package mergepolicy

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"vernier/internal/gitcheck"
)

type Check struct {
	Command        string `json:"command"`
	AcceptVerified bool   `json:"accept_verified_scenarios"`
}

// DerivedArtifactRule declares an operator-owned build step run at L4
// whenever merged changes intersect Triggers. Only files inside Outputs may change.
type DerivedArtifactRule struct {
	VerifyOnly VerifyOnly `json:"verify_only,omitempty"`
	TimeoutSec Seconds    `json:"timeout_sec,omitempty"`
	Triggers   []string   `json:"triggers"`
	Outputs    []string   `json:"outputs"`
	Command    string     `json:"command"`
}

// VerifyOnly rejects explicit null instead of silently enabling materialization.
type VerifyOnly bool

func (v *VerifyOnly) UnmarshalJSON(raw []byte) error {
	switch string(raw) {
	case "true", "false":
		*v = string(raw) == "true"
		return nil
	default:
		return errInvalid
	}
}

// Seconds distinguishes an omitted timeout from an invalid explicit zero.
type Seconds int

func (s *Seconds) UnmarshalJSON(raw []byte) error {
	var v int
	if json.Unmarshal(raw, &v) != nil || v < 1 || v > 3600 {
		return errInvalid
	}
	*s = Seconds(v)
	return nil
}

func (s Seconds) Duration() time.Duration { return time.Duration(s) * time.Second }

type Policy struct {
	ChecksTimeout    Seconds
	Checks           map[string]Check
	DerivedArtifacts []DerivedArtifactRule
}

var errInvalid = errors.New("invalid merge policy")

// Parse validates a complete policy and normalizes its commands and paths.
func Parse(raw []byte) (Policy, error) {
	var entries map[string]json.RawMessage
	if json.Unmarshal(raw, &entries) != nil {
		return Policy{}, errInvalid
	}
	policy := Policy{Checks: make(map[string]Check, len(entries))}
	for name, value := range entries {
		if name == "$limits" && value[0] == '{' {
			var limits struct {
				Checks Seconds `json:"checks_sec"`
			}
			if decodeStrict(value, &limits) != nil || limits.Checks == 0 {
				return Policy{}, errInvalid
			}
			policy.ChecksTimeout = limits.Checks
			continue
		}
		if name == "derived_artifacts" {
			rules, err := parseDerivedArtifactRules(value)
			if err != nil {
				return Policy{}, err
			}
			policy.DerivedArtifacts = rules
			continue
		}
		var check Check
		if name == "*" && value[0] == '{' {
			if decodeStrict(value, &check) != nil {
				return Policy{}, errInvalid
			}
		} else if json.Unmarshal(value, &check.Command) != nil {
			return Policy{}, errInvalid
		}
		check.Command = strings.TrimSpace(check.Command)
		if strings.TrimSpace(name) == "" || !validCommand(check.Command) {
			return Policy{}, errInvalid
		}
		policy.Checks[name] = check
	}
	if len(policy.Checks) == 0 && len(policy.DerivedArtifacts) == 0 {
		return Policy{}, errInvalid
	}
	return policy, nil
}

func parseDerivedArtifactRules(raw json.RawMessage) ([]DerivedArtifactRule, error) {
	var rules []DerivedArtifactRule
	if decodeStrict(raw, &rules) != nil || rules == nil {
		return nil, errInvalid
	}
	for i := range rules {
		rule := &rules[i]
		rule.Command = strings.TrimSpace(rule.Command)
		if !validCommand(rule.Command) {
			return nil, errInvalid
		}
		var err error
		rule.Triggers, err = gitcheck.NormalizeScope(rule.Triggers)
		if err != nil || len(rule.Triggers) == 0 {
			return nil, errInvalid
		}
		rule.Outputs, err = gitcheck.NormalizeScope(rule.Outputs)
		if err != nil || len(rule.Outputs) == 0 {
			return nil, errInvalid
		}
	}
	return rules, nil
}

func validCommand(command string) bool {
	return command != "" && strings.IndexByte(command, 0) < 0
}

// The outer Unmarshal already guarantees exactly one JSON value per entry.
func decodeStrict(raw json.RawMessage, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	return dec.Decode(dst)
}
