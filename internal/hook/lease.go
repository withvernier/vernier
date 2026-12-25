package hook

import (
	"time"

	"vernier/internal/security"
)

const (
	// DefaultPolicyLeaseTTL is the standard lifetime issued by vrn-desk for remote hook leases.
	DefaultPolicyLeaseTTL = security.DefaultPolicyLeaseTTL
	// MaxPolicyLeaseTTL is the hard upper bound enforced when verifying a signed policy lease.
	MaxPolicyLeaseTTL = security.MaxPolicyLeaseTTL
)

var (
	ErrPolicyLeaseInvalid     = security.ErrPolicyLeaseInvalid
	ErrPolicyLeaseSignature   = security.ErrPolicyLeaseSignature
	ErrPolicyLeaseExpired     = security.ErrPolicyLeaseExpired
	ErrPolicyLeaseTainted     = security.ErrPolicyLeaseTainted
	ErrPolicyLeaseHeld        = security.ErrPolicyLeaseHeld
	ErrPolicyLeaseCritical    = security.ErrPolicyLeaseCritical
	ErrPolicyLeaseFingerprint = security.ErrPolicyLeaseFingerprint
	ErrPolicyLeaseTTL         = security.ErrPolicyLeaseTTL
)

// PolicyLease aliases security.PolicyLease so lease signing and canonicalization live in one package.
type PolicyLease = security.PolicyLease

// StructuralLeaseTuple aliases security.StructuralLeaseTuple for structural lease fingerprinting.
type StructuralLeaseTuple = security.StructuralLeaseTuple

// IsCriticalGateBlocked reports whether a critical_gate status forbids active writes.
func IsCriticalGateBlocked(criticalStatus string) bool {
	return security.IsCriticalGateBlocked(criticalStatus)
}

// CanonicalizeStructuralLeaseTuple normalizes a StructuralLeaseTuple before hashing.
func CanonicalizeStructuralLeaseTuple(tuple StructuralLeaseTuple) StructuralLeaseTuple {
	return security.CanonicalizeStructuralLeaseTuple(tuple)
}

// ComputeLeaseFingerprint returns the SHA-256 fingerprint of a StructuralLeaseTuple.
func ComputeLeaseFingerprint(tuple StructuralLeaseTuple) (string, error) {
	return security.ComputeLeaseFingerprint(tuple)
}

// DeriveBearerLeaseSecret derives a domain-separated HMAC signing key from a bearer token.
func DeriveBearerLeaseSecret(token string) []byte {
	return security.DeriveBearerLeaseSecret(token)
}

// PolicyLeaseKeyID returns a stable short identifier for a lease signing secret.
func PolicyLeaseKeyID(secret []byte) string {
	return security.PolicyLeaseKeyID(secret)
}

// SignPolicyLease computes the lowercase hex HMAC-SHA256 signature over canonical lease JSON.
func SignPolicyLease(lease PolicyLease, secret []byte) (string, error) {
	return security.SignPolicyLease(lease, secret)
}

// VerifyPolicyLease validates the HMAC-SHA256 signature, Phase, TTL bounds, expiry, and taint status.
func VerifyPolicyLease(lease PolicyLease, sig string, secret []byte, now time.Time) error {
	return security.VerifyPolicyLease(lease, sig, secret, now)
}
