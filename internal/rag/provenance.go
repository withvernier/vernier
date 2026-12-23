package rag

import (
	"errors"
	"fmt"
	"strings"
)

// TrustLevel classifies the provenance trust boundary of data before any write.
type TrustLevel string

const (
	// TrustTrustedLocal marks data originating directly from the local repository or developer.
	TrustTrustedLocal TrustLevel = "trusted_local"
	// TrustEndorsed marks data explicitly endorsed by a human reviewer.
	TrustEndorsed TrustLevel = "endorsed"
	// TrustUntrustedExternal marks data from external/unverified sources subject to no-write-up.
	TrustUntrustedExternal TrustLevel = "untrusted_external"
)

// ErrProvenanceDenied is returned when no-write-up blocks writing unendorsed external data.
var ErrProvenanceDenied = errors.New("запись отклонена политикой provenance (no-write-up): источник untrusted_external требует явного подтверждения Endorsed")

// Confidentiality classifies which subjects may read a record.
type Confidentiality string

const (
	ConfidentialityPublic  Confidentiality = "public"
	ConfidentialityPrivate Confidentiality = "private"
)

// ReadClearance grants access to the two IFC axes independently.
// The zero value allows public records with trusted or endorsed integrity.
type ReadClearance struct {
	AllowPrivate   bool
	AllowUntrusted bool
}

// Provenance carries integrity, confidentiality, origin, and delivery metadata.
// TrustLevel and Endorsed represent the integrity axis.
type Provenance struct {
	Source          string          `json:"source,omitempty"`
	TrustLevel      TrustLevel      `json:"trust_level"`
	Endorsed        bool            `json:"endorsed"`
	EndorsedBy      string          `json:"endorsed_by,omitempty"`
	Confidentiality Confidentiality `json:"confidentiality,omitempty"`
	Origin          Origin          `json:"origin,omitempty"`
	DeliveredBy     string          `json:"delivered_by,omitempty"`
}

// CanRead requires an explicit label on each axis. A legacy record can still
// pass CheckWriteProvenance and needs a confidentiality label for ranked reads.
func (p Provenance) CanRead(clearance ReadClearance) bool {
	switch p.Confidentiality {
	case ConfidentialityPublic:
	case ConfidentialityPrivate:
		if !clearance.AllowPrivate {
			return false
		}
	default:
		return false
	}
	switch p.TrustLevel {
	case TrustTrustedLocal, TrustEndorsed:
		return true
	case TrustUntrustedExternal:
		return p.Endorsed || clearance.AllowUntrusted
	default:
		return false
	}
}

// ParseTrustLevel validates and normalizes a string representation of TrustLevel.
func ParseTrustLevel(raw string) (TrustLevel, error) {
	switch TrustLevel(strings.ToLower(strings.TrimSpace(raw))) {
	case TrustTrustedLocal:
		return TrustTrustedLocal, nil
	case TrustEndorsed:
		return TrustEndorsed, nil
	case TrustUntrustedExternal:
		return TrustUntrustedExternal, nil
	default:
		return "", fmt.Errorf("%w: неизвестный уровень доверия %q", ErrProvenanceDenied, raw)
	}
}

// CheckWriteProvenance enforces the no-write-up provenance barrier.
// Any write with untrusted_external without Endorsed==true (or an unknown/empty trust level) is denied.
func CheckWriteProvenance(p Provenance) error {
	switch p.TrustLevel {
	case TrustTrustedLocal:
		return nil
	case TrustEndorsed:
		return nil
	case TrustUntrustedExternal:
		if !p.Endorsed {
			return ErrProvenanceDenied
		}
		return nil
	default:
		return fmt.Errorf("%w: уровень доверия не указан или не поддерживается", ErrProvenanceDenied)
	}
}
