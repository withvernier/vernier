package security

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// TrustLevel classifies the provenance of content read during an agent session.
type TrustLevel string

const (
	TrustTrustedLocal      TrustLevel = "trusted_local"
	TrustUntrustedExternal TrustLevel = "untrusted_external"
)

// ToolClass partitions operations into read-only vs side-effecting.
// Unknown actions default to ToolClassSideEffect (fail-closed).
type ToolClass string

const (
	ToolClassReadOnly   ToolClass = "read_only"
	ToolClassSideEffect ToolClass = "side_effect"
)

// Well-known action names used across Vernier desk and agent commands.
const (
	ActionNext       = "next"
	ActionShow       = "show"
	ActionContext    = "context"
	ActionSearch     = "search"
	ActionResearch   = "research"
	ActionSpec       = "spec"
	ActionBrief      = "brief"
	ActionInbox      = "inbox"
	ActionThread     = "thread"
	ActionReview     = "review"
	ActionState      = "state"
	ActionCheckWrite = "check-write"
	ActionSubmit     = "submit"
	ActionPublish    = "publish"
	ActionMerge      = "merge"
	ActionWrite      = "write"
)

// ErrMissingEndorser is returned when attempting to endorse without a human actor identity.
var ErrMissingEndorser = errors.New("требуется указать подтверждающего для Endorsed")

// readOnlyActions is the explicit allow-list of operations permitted while tainted.
// Everything not in this set is classified as ToolClassSideEffect (fail-closed).
var readOnlyActions = map[string]struct{}{
	"next":          {},
	"show":          {},
	"context":       {},
	"search":         {},
	"research":       {},
	"research search": {},
	"research fetch": {},
	"find":           {},
	"spec":          {},
	"spec list":     {},
	"spec show":     {},
	"spec validate": {},
	"adr":           {},
	"adr list":      {},
	"adr show":      {},
	"arch":          {},
	"arch trace":    {},
	"arch check":    {},
	"brief":         {},
	"inbox":         {},
	"thread":        {},
	"review":        {},
	"doctor":        {},
	"state":         {},
	"revision":      {},
	"knowledge":     {},
	"journal":       {},
	"journal list":  {},
	"journal show":  {},
	"journal search": {},
	"plan-diff":     {},
	"git-status":    {},
	"read":          {},
	"list":          {},
}

// ParseTrustLevel validates a trust level string.
func ParseTrustLevel(raw string) (TrustLevel, bool) {
	switch TrustLevel(strings.ToLower(strings.TrimSpace(raw))) {
	case TrustTrustedLocal:
		return TrustTrustedLocal, true
	case TrustUntrustedExternal:
		return TrustUntrustedExternal, true
	default:
		return "", false
	}
}

// Taints reports whether reading from this trust level taints the session.
// Unknown or empty trust levels fail-closed and return true.
func (l TrustLevel) Taints() bool {
	return TrustLevel(strings.ToLower(strings.TrimSpace(string(l)))) != TrustTrustedLocal
}

// ClassifyAction returns ToolClassReadOnly only for explicitly allow-listed
// read-only operations. Empty or unknown actions are classified as ToolClassSideEffect.
func ClassifyAction(action string) ToolClass {
	norm := strings.ToLower(strings.TrimSpace(action))
	if norm == "" {
		return ToolClassSideEffect
	}
	if _, ok := readOnlyActions[norm]; ok {
		return ToolClassReadOnly
	}
	return ToolClassSideEffect
}

// TaintState captures the IFC taint status of an active work_run.
type TaintState struct {
	Tainted    bool       `json:"tainted"`
	Source     string     `json:"taint_source,omitempty"`
	TaintedAt  *time.Time `json:"tainted_at,omitempty"`
	EndorsedAt *time.Time `json:"taint_endorsed_at,omitempty"`
	EndorsedBy string     `json:"taint_endorsed_by,omitempty"`
	// Corrupted indicates that taint state could not be read or parsed reliably.
	// Evaluate treats corrupted state as fail-closed for all side-effect actions.
	Corrupted bool `json:"corrupted,omitempty"`
}

// IsActiveTaint reports whether side-effect operations must currently be blocked.
func (s TaintState) IsActiveTaint() bool {
	if s.Corrupted {
		return true
	}
	if !s.Tainted {
		return false
	}
	if s.EndorsedAt == nil || strings.TrimSpace(s.EndorsedBy) == "" {
		return true
	}
	if s.TaintedAt != nil && s.EndorsedAt.Before(*s.TaintedAt) {
		return true
	}
	return false
}

// MarkTainted returns an updated TaintState after reading content with the given trust level.
// Reading trusted_local leaves the state unchanged.
// Reading untrusted_external (or any unknown level, fail-closed) marks the run tainted
// and clears any previous human Endorsed approval.
func (s TaintState) MarkTainted(source string, level TrustLevel, at time.Time) TaintState {
	if !level.Taints() {
		return s
	}
	if at.IsZero() {
		at = time.Now().UTC()
	} else {
		at = at.UTC()
	}
	src := strings.TrimSpace(source)
	if src == "" {
		src = string(TrustUntrustedExternal)
	}
	t := at
	return TaintState{
		Tainted:    true,
		Source:     src,
		TaintedAt:  &t,
		EndorsedAt: nil,
		EndorsedBy: "",
		Corrupted:  false,
	}
}

// Endorse records explicit human approval lifting the active taint block until
// the next untrusted_external read.
func (s TaintState) Endorse(actor string, at time.Time) (TaintState, error) {
	actor = strings.TrimSpace(actor)
	if actor == "" {
		return s, ErrMissingEndorser
	}
	if at.IsZero() {
		at = time.Now().UTC()
	} else {
		at = at.UTC()
	}
	t := at
	next := s
	next.EndorsedAt = &t
	next.EndorsedBy = actor
	next.Corrupted = false
	return next, nil
}

// Decision is the result of evaluating IFC taint policy for a single action.
type Decision struct {
	Allowed         bool      `json:"allowed"`
	Class           ToolClass `json:"class"`
	RequiresEndorse bool      `json:"requires_endorse"`
	Reason          string    `json:"reason,omitempty"`
}

// Evaluate applies the fail-closed IFC Taint Policy for an action against a TaintState.
// Read-only actions are always permitted; side-effect actions (including unknown actions)
// are blocked whenever taint is active or the state is corrupted until explicit Endorsed.
func Evaluate(state TaintState, action string) Decision {
	class := ClassifyAction(action)
	if class == ToolClassReadOnly {
		return Decision{
			Allowed: true,
			Class:   ToolClassReadOnly,
		}
	}
	label := strings.TrimSpace(action)
	if label == "" {
		label = "<unknown>"
	}
	if state.Corrupted {
		return Decision{
			Allowed:         false,
			Class:           ToolClassSideEffect,
			RequiresEndorse: true,
			Reason:          fmt.Sprintf("IFC taint (fail-closed): недоступно состояние taint для операции %q; требуется явное подтверждение Endorsed", label),
		}
	}
	if state.IsActiveTaint() {
		src := strings.TrimSpace(state.Source)
		if src == "" {
			src = string(TrustUntrustedExternal)
		}
		return Decision{
			Allowed:         false,
			Class:           ToolClassSideEffect,
			RequiresEndorse: true,
			Reason:          fmt.Sprintf("IFC taint: сессия помечена недоверенным источником %q; операция %q заблокирована до явного подтверждения Endorsed", src, label),
		}
	}
	return Decision{
		Allowed: true,
		Class:   ToolClassSideEffect,
	}
}
