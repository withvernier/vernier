package security

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

const (
	// DefaultPolicyLeaseTTL is the standard lifetime issued by vrn-desk for remote hook leases.
	DefaultPolicyLeaseTTL = 45 * time.Second
	// MaxPolicyLeaseTTL is the hard upper bound enforced when verifying a signed policy lease.
	MaxPolicyLeaseTTL = 60 * time.Second
)

var (
	ErrPolicyLeaseInvalid     = errors.New("invalid policy lease")
	ErrPolicyLeaseSignature   = errors.New("invalid policy lease signature")
	ErrPolicyLeaseExpired     = errors.New("policy lease expired")
	ErrPolicyLeaseTainted     = errors.New("policy lease blocked by active taint")
	ErrPolicyLeaseHeld        = errors.New("policy lease blocked by active hold")
	ErrPolicyLeaseCritical    = errors.New("policy lease blocked by critical gate")
	ErrPolicyLeaseFingerprint = errors.New("policy lease fingerprint mismatch")
	ErrPolicyLeaseTTL         = errors.New("policy lease TTL exceeds 60s limit")
)

// StructuralLeaseTuple is the canonical structural policy state of a run used to derive
// LeaseFingerprint (ADR-0062 §2.2). Global desk_meta.rev bumps from unrelated tasks do not
// alter this tuple.
type StructuralLeaseTuple struct {
	RunID          int64    `json:"run_id"`
	TaskID         string   `json:"task_id"`
	Part           string   `json:"part"`
	PlanVersion    int      `json:"plan_version"`
	Phase          string   `json:"phase"`
	CriticalStatus string   `json:"critical_status"`
	HoldActive     bool     `json:"hold_active"`
	AllowedPaths   []string `json:"allowed_paths"`
	TaintBlocked   bool     `json:"taint_blocked"`
	RunActive      bool     `json:"run_active"`
}

// IsCriticalGateBlocked reports whether a critical_gate status forbids active writes.
func IsCriticalGateBlocked(criticalStatus string) bool {
	status := strings.TrimSpace(criticalStatus)
	return status != "" && status != "approved"
}

// CanonicalizeStructuralLeaseTuple trims string fields and sorts a cloned non-nil AllowedPaths slice.
func CanonicalizeStructuralLeaseTuple(tuple StructuralLeaseTuple) StructuralLeaseTuple {
	paths := make([]string, len(tuple.AllowedPaths))
	copy(paths, tuple.AllowedPaths)
	slices.Sort(paths)
	return StructuralLeaseTuple{
		RunID:          tuple.RunID,
		TaskID:         strings.TrimSpace(tuple.TaskID),
		Part:           strings.TrimSpace(tuple.Part),
		PlanVersion:    tuple.PlanVersion,
		Phase:          strings.TrimSpace(tuple.Phase),
		CriticalStatus: strings.TrimSpace(tuple.CriticalStatus),
		HoldActive:     tuple.HoldActive,
		AllowedPaths:   paths,
		TaintBlocked:   tuple.TaintBlocked,
		RunActive:      tuple.RunActive,
	}
}

// ComputeLeaseFingerprint computes the lowercase hex SHA-256 of the canonical JSON
// representation of StructuralLeaseTuple.
func ComputeLeaseFingerprint(tuple StructuralLeaseTuple) (string, error) {
	raw, err := json.Marshal(CanonicalizeStructuralLeaseTuple(tuple))
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrPolicyLeaseInvalid, err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

// PolicyLease binds an active run's write-scope, lifecycle phase, critical gate, hold state,
// structural fingerprint, and taint state to a short-lived HMAC token so remote vrn hook
// invocations can authorize local writes without a per-tool WAN RTT.
type PolicyLease struct {
	RunID            int64    `json:"run_id"`
	TaskID           string   `json:"task_id,omitempty"`
	TaskKey          string   `json:"task_key"`
	PartKey          string   `json:"part_key"`
	PlanVersion      int      `json:"plan_version"`
	Phase            string   `json:"phase"`
	CriticalStatus   string   `json:"critical_status,omitempty"`
	HoldActive       bool     `json:"hold_active,omitempty"`
	LeaseFingerprint string   `json:"lease_fingerprint,omitempty"`
	AllowedPaths     []string `json:"allowed_paths"`
	Rev              int64    `json:"rev"`
	TaintBlocked     bool     `json:"taint_blocked"`
	IssuedAt         int64    `json:"issued_at"`
	ExpiresAt        int64    `json:"expires_at"`
}

// StructuralTuple projects the canonical StructuralLeaseTuple from a PolicyLease.
// When TaskID is empty, TaskKey is used so callers with legacy bindings remain deterministic.
func (l PolicyLease) StructuralTuple(runActive bool) StructuralLeaseTuple {
	taskID := strings.TrimSpace(l.TaskID)
	if taskID == "" {
		taskID = strings.TrimSpace(l.TaskKey)
	}
	return CanonicalizeStructuralLeaseTuple(StructuralLeaseTuple{
		RunID:          l.RunID,
		TaskID:         taskID,
		Part:           l.PartKey,
		PlanVersion:    l.PlanVersion,
		Phase:          l.Phase,
		CriticalStatus: l.CriticalStatus,
		HoldActive:     l.HoldActive,
		AllowedPaths:   l.AllowedPaths,
		TaintBlocked:   l.TaintBlocked,
		RunActive:      runActive,
	})
}

// ComputeFingerprint returns the SHA-256 structural lease fingerprint for an active run lease.
func (l PolicyLease) ComputeFingerprint() (string, error) {
	return ComputeLeaseFingerprint(l.StructuralTuple(true))
}

// DeriveBearerLeaseSecret derives a domain-separated HMAC signing key from a bearer token.
func DeriveBearerLeaseSecret(token string) []byte {
	trimmed := strings.TrimSpace(token)
	if trimmed == "" {
		return nil
	}
	sum := sha256.Sum256([]byte("vernier:policy-lease:v1:" + trimmed))
	return sum[:]
}

// PolicyLeaseKeyID returns a stable short identifier for a lease signing secret.
func PolicyLeaseKeyID(secret []byte) string {
	if len(secret) == 0 {
		return ""
	}
	sum := sha256.Sum256(secret)
	return "hmac-" + hex.EncodeToString(sum[:6])
}

func validPolicyLeasePhase(phase string) bool {
	switch strings.TrimSpace(phase) {
	case "spec", "review", "implement":
		return true
	default:
		return false
	}
}

func canonicalPolicyLeaseBytes(lease PolicyLease) ([]byte, error) {
	paths := make([]string, len(lease.AllowedPaths))
	copy(paths, lease.AllowedPaths)
	slices.Sort(paths)
	canon := PolicyLease{
		RunID:            lease.RunID,
		TaskID:           strings.TrimSpace(lease.TaskID),
		TaskKey:          strings.TrimSpace(lease.TaskKey),
		PartKey:          strings.TrimSpace(lease.PartKey),
		PlanVersion:      lease.PlanVersion,
		Phase:            strings.TrimSpace(lease.Phase),
		CriticalStatus:   strings.TrimSpace(lease.CriticalStatus),
		HoldActive:       lease.HoldActive,
		LeaseFingerprint: strings.ToLower(strings.TrimSpace(lease.LeaseFingerprint)),
		AllowedPaths:     paths,
		Rev:              lease.Rev,
		TaintBlocked:     lease.TaintBlocked,
		IssuedAt:         lease.IssuedAt,
		ExpiresAt:        lease.ExpiresAt,
	}
	return json.Marshal(canon)
}

// SignPolicyLease computes the lowercase hex HMAC-SHA256 signature over canonical lease JSON.
func SignPolicyLease(lease PolicyLease, secret []byte) (string, error) {
	if len(secret) == 0 {
		return "", fmt.Errorf("%w: empty signing secret", ErrPolicyLeaseInvalid)
	}
	payload, err := canonicalPolicyLeaseBytes(lease)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrPolicyLeaseInvalid, err)
	}
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write(payload)
	return hex.EncodeToString(mac.Sum(nil)), nil
}

// VerifyPolicyLease validates the HMAC-SHA256 signature, required binding fields including Phase,
// structural lease_fingerprint consistency (when present), TTL bounds (<= 60s), expiry
// (ExpiresAt > now), taint status (!TaintBlocked), hold status (!HoldActive), and critical gate
// invariants for implement phase.
func VerifyPolicyLease(lease PolicyLease, sig string, secret []byte, now time.Time) error {
	if len(secret) == 0 {
		return fmt.Errorf("%w: empty verification secret", ErrPolicyLeaseSignature)
	}
	sig = strings.TrimSpace(sig)
	gotSig, err := hex.DecodeString(sig)
	if err != nil || len(gotSig) != sha256.Size {
		return fmt.Errorf("%w: malformed hex signature", ErrPolicyLeaseSignature)
	}
	payload, err := canonicalPolicyLeaseBytes(lease)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrPolicyLeaseInvalid, err)
	}
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write(payload)
	expectedSig := mac.Sum(nil)
	if !hmac.Equal(gotSig, expectedSig) {
		return ErrPolicyLeaseSignature
	}
	if lease.RunID <= 0 || lease.Rev < 1 || lease.PlanVersion < 1 ||
		strings.TrimSpace(lease.TaskKey) == "" || strings.TrimSpace(lease.PartKey) == "" {
		return fmt.Errorf("%w: missing required binding fields", ErrPolicyLeaseInvalid)
	}
	if !validPolicyLeasePhase(lease.Phase) {
		return fmt.Errorf("%w: invalid phase %q", ErrPolicyLeaseInvalid, lease.Phase)
	}
	if lease.IssuedAt <= 0 || lease.ExpiresAt <= lease.IssuedAt {
		return fmt.Errorf("%w: invalid timestamps", ErrPolicyLeaseInvalid)
	}
	if lease.ExpiresAt-lease.IssuedAt > int64(MaxPolicyLeaseTTL/time.Second) {
		return ErrPolicyLeaseTTL
	}
	if lease.ExpiresAt <= now.Unix() {
		return ErrPolicyLeaseExpired
	}
	if fp := strings.TrimSpace(lease.LeaseFingerprint); fp != "" {
		expectedFP, err := lease.ComputeFingerprint()
		if err != nil || !strings.EqualFold(fp, expectedFP) {
			return ErrPolicyLeaseFingerprint
		}
	}
	if lease.TaintBlocked {
		return ErrPolicyLeaseTainted
	}
	if lease.HoldActive {
		return ErrPolicyLeaseHeld
	}
	if strings.TrimSpace(lease.Phase) == "implement" && IsCriticalGateBlocked(lease.CriticalStatus) {
		return ErrPolicyLeaseCritical
	}
	return nil
}
