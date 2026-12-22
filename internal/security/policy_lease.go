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
	ErrPolicyLeaseInvalid   = errors.New("invalid policy lease")
	ErrPolicyLeaseSignature = errors.New("invalid policy lease signature")
	ErrPolicyLeaseExpired   = errors.New("policy lease expired")
	ErrPolicyLeaseTainted   = errors.New("policy lease blocked by active taint")
	ErrPolicyLeaseTTL       = errors.New("policy lease TTL exceeds 60s limit")
)

// PolicyLease binds an active run's write-scope, lifecycle phase, and taint state to a short-lived
// HMAC token so remote vrn hook invocations can authorize local writes without a per-tool WAN RTT.
type PolicyLease struct {
	RunID        int64    `json:"run_id"`
	TaskKey      string   `json:"task_key"`
	PartKey      string   `json:"part_key"`
	PlanVersion  int      `json:"plan_version"`
	Phase        string   `json:"phase"`
	AllowedPaths []string `json:"allowed_paths"`
	Rev          int64    `json:"rev"`
	TaintBlocked bool     `json:"taint_blocked"`
	IssuedAt     int64    `json:"issued_at"`
	ExpiresAt    int64    `json:"expires_at"`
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
		RunID:        lease.RunID,
		TaskKey:      strings.TrimSpace(lease.TaskKey),
		PartKey:      strings.TrimSpace(lease.PartKey),
		PlanVersion:  lease.PlanVersion,
		Phase:        strings.TrimSpace(lease.Phase),
		AllowedPaths: paths,
		Rev:          lease.Rev,
		TaintBlocked: lease.TaintBlocked,
		IssuedAt:     lease.IssuedAt,
		ExpiresAt:    lease.ExpiresAt,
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
// TTL bounds (<= 60s), expiry (ExpiresAt > now), and taint status (!TaintBlocked) of a PolicyLease.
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
	if lease.TaintBlocked {
		return ErrPolicyLeaseTainted
	}
	return nil
}
