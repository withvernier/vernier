package rag

// Origin identifies who or what produced a record, independently of its delivery channel.
type Origin string

const (
	OriginMachineVerified   Origin = "machine_verified"
	OriginHumanDirect       Origin = "human_direct"
	OriginHumanViaAssistant Origin = "human_via_assistant"
	OriginDelegatedAuto     Origin = "delegated_auto"
	OriginAgentDerived      Origin = "agent_derived"
	OriginExternalAI        Origin = "external_ai"
	OriginUnknown           Origin = "unknown"
)

// AuthorityTier identifies a record's authority class.
type AuthorityTier string

const (
	T0 AuthorityTier = "T0"
	T1 AuthorityTier = "T1"
	T2 AuthorityTier = "T2"
	T3 AuthorityTier = "T3"
	T4 AuthorityTier = "T4"
	T5 AuthorityTier = "T5"
)

// EpistemicKind describes the role of a record's content.
type EpistemicKind string

const (
	EpistemicDescriptive  EpistemicKind = "descriptive"
	EpistemicNormative    EpistemicKind = "normative"
	EpistemicReference    EpistemicKind = "reference"
	EpistemicExperiential EpistemicKind = "experiential"
)

// Locality describes the scope at which a record applies.
type Locality string

const (
	L0 Locality = "L0"
	L1 Locality = "L1"
	L2 Locality = "L2"
	L3 Locality = "L3"
)

// FreshnessState describes whether a record still applies to its inputs.
type FreshnessState string

const (
	FreshnessValid           FreshnessState = "valid"
	FreshnessAging           FreshnessState = "aging"
	FreshnessStaleInput      FreshnessState = "stale_input"
	FreshnessVersionMismatch FreshnessState = "version_mismatch"
	FreshnessSuperseded      FreshnessState = "superseded"
	FreshnessInvalidated     FreshnessState = "invalidated"
)

// AuthorityCeiling returns the weakest input authority and the origin of the
// derived record. Quarantine propagates through derivation, including when
// other inputs are experiential. Missing or unknown input authority quarantines
// the result as well.
func AuthorityCeiling(inputs ...AuthorityTier) (AuthorityTier, Origin) {
	if len(inputs) == 0 {
		return T4, OriginAgentDerived
	}
	ceiling := T0
	for _, tier := range inputs {
		switch tier {
		case T0, T1, T2, T3, T5:
			ceiling = max(ceiling, tier)
		default:
			return T4, OriginAgentDerived
		}
	}
	return ceiling, OriginAgentDerived
}
