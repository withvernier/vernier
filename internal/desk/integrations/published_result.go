package integrations

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"

	"vernier/internal/desk/riskpath"
)

// ChecksStatus represents the machine-verified (T0) checks axis of a PublishedResult.
type ChecksStatus string

const (
	ChecksPassed  ChecksStatus = "passed"
	ChecksFailed  ChecksStatus = "failed"
	ChecksStale   ChecksStatus = "stale"
	ChecksPending ChecksStatus = "pending"
)

// AcceptanceStatus represents the acceptance axis of a PublishedResult.
type AcceptanceStatus string

const (
	AcceptanceAccepted     AcceptanceStatus = "accepted"
	AcceptanceNeedsRecheck AcceptanceStatus = "needs_recheck"
	AcceptanceWithdrawn    AcceptanceStatus = "withdrawn"
)

// AcceptanceOrigin distinguishes direct human acceptance from delegated autopilot acceptance.
type AcceptanceOrigin string

const (
	AcceptanceOriginHumanDirect   AcceptanceOrigin = "human_direct"
	AcceptanceOriginDelegatedAuto AcceptanceOrigin = "delegated_auto"
)

// DeploymentStatus represents the independent deployment confirmation axis.
// It is never inferred from git merge.
type DeploymentStatus string

const (
	DeploymentConfirmed   DeploymentStatus = "confirmed"
	DeploymentUnconfirmed DeploymentStatus = "unconfirmed"
)

// TrustTier mirrors the ADR-0054 trust ladder (T0-T5). Only T0 and T1 tiers
// are eligible for outward PublishedResult projection.
type TrustTier string

const (
	TrustTierT0     TrustTier = "T0"
	TrustTierT1     TrustTier = "T1"
	TrustTierT1Auto TrustTier = "T1-auto"
	TrustTierT2     TrustTier = "T2"
	TrustTierT3     TrustTier = "T3"
	TrustTierT4     TrustTier = "T4"
	TrustTierT5     TrustTier = "T5"
)

var (
	defaultInternalTaskIDPattern = compileInternalTaskIDPattern(riskpath.DefaultTaskPrefix)
	internalTaskIDPatternCache   sync.Map
	sourcePrefixPattern          = regexp.MustCompile(`(?i)(^|[\s(:"'` + "`" + `])(internal|cmd|web|pkg|src|openspec|docs|\.git)/`)
	sourceExtPattern             = regexp.MustCompile(`(?i)\b[\w.-]+\.(go|ts|tsx|js|jsx|sql|yaml|yml|md|sh|swift)\b`)
)

func compileInternalTaskIDPattern(prefix string) *regexp.Regexp {
	return regexp.MustCompile(`(?i)\b` + regexp.QuoteMeta(prefix) + `-[0-9]+\b`)
}

func internalTaskIDPatternForPrefix(prefix string) *regexp.Regexp {
	norm := riskpath.NormalizeTaskPrefix(prefix)
	if norm == riskpath.DefaultTaskPrefix {
		return defaultInternalTaskIDPattern
	}
	if cached, ok := internalTaskIDPatternCache.Load(norm); ok {
		return cached.(*regexp.Regexp)
	}
	compiled := compileInternalTaskIDPattern(norm)
	actual, _ := internalTaskIDPatternCache.LoadOrStore(norm, compiled)
	return actual.(*regexp.Regexp)
}

// PublishedResultScope isolates results and external keys to a specific
// (project_id, audience_id, connection_id) boundary.
type PublishedResultScope struct {
	ProjectID    string `json:"project_id"`
	AudienceID   string `json:"audience_id"`
	ConnectionID string `json:"connection_id,omitempty"`
}

// DeploymentEvidence is a standalone, machine-verified attestation from a
// release system. Git merge events are explicitly rejected as deployment proof.
type DeploymentEvidence struct {
	System       string
	Attestation  string
	Verified     bool
	FromGitMerge bool
	ConfirmedAt  time.Time
}

// PublishedBasisInput describes an internal candidate basis item before
// audience filtering and T0+T1 projection.
type PublishedBasisInput struct {
	Ref            string
	Kind           string
	Tier           TrustTier
	Origin         string
	Title          string
	Private        bool
	Allowed        bool
	InternalTaskID string
	SourcePath     string
	StaleInput     bool
	ObservedAt     time.Time
}

// PublishedBasisRef is an audience-safe reference to a T0/T1 basis fact.
type PublishedBasisRef struct {
	Ref        string    `json:"ref"`
	Kind       string    `json:"kind"`
	Tier       TrustTier `json:"tier"`
	Origin     string    `json:"origin,omitempty"`
	Title      string    `json:"title,omitempty"`
	ObservedAt string    `json:"observed_at,omitempty"`
}

// PublishedResultInput supplies internal facts to ProjectPublishedResult.
type PublishedResultInput struct {
	ResultRef          string
	ExternalKey        string
	TaskPrefix         string
	Revision           int64
	Summary            string
	Checks             ChecksStatus
	Acceptance         AcceptanceStatus
	AcceptanceOrigin   AcceptanceOrigin
	GitMerged          bool
	DeploymentEvidence *DeploymentEvidence
	ObservedAt         time.Time
	LastVerifiedAt     time.Time
	FreshnessWindow    time.Duration
	Now                time.Time
	StaleInput         bool
	Withdrawn          bool
	Basis              []PublishedBasisInput
}

// PublishedResult is the audience-safe, versioned outward projection with three
// independent truth axes (checks, acceptance+acceptance_origin, deployment).
type PublishedResult struct {
	ResultRef        string              `json:"result_ref"`
	ExternalKey      string              `json:"external_key,omitempty"`
	Revision         int64               `json:"revision"`
	Summary          string              `json:"summary"`
	Checks           ChecksStatus        `json:"checks"`
	Acceptance       AcceptanceStatus    `json:"acceptance"`
	AcceptanceOrigin AcceptanceOrigin    `json:"acceptance_origin"`
	Deployment       DeploymentStatus    `json:"deployment"`
	ObservedAt       string              `json:"observed_at"`
	LastVerifiedAt   string              `json:"last_verified_at"`
	FreshnessWindow  string              `json:"freshness_window,omitempty"`
	Aging            bool                `json:"aging"`
	Basis            []PublishedBasisRef `json:"basis"`
}

// ProjectPublishedResult validates internal inputs and constructs a strict
// T0+T1 PublishedResult without leaking code paths, private items, hidden
// counts, or internal task IDs.
func ProjectPublishedResult(in PublishedResultInput) (PublishedResult, error) {
	taskIDPattern := internalTaskIDPatternForPrefix(in.TaskPrefix)
	ref := strings.TrimSpace(in.ResultRef)
	if err := validateExternalIdentifier("result_ref", ref, taskIDPattern); err != nil {
		return PublishedResult{}, err
	}
	extKey := strings.TrimSpace(in.ExternalKey)
	if extKey != "" {
		if err := validateExternalIdentifier("external_key", extKey, taskIDPattern); err != nil {
			return PublishedResult{}, err
		}
	}
	if in.Revision <= 0 {
		return PublishedResult{}, errors.New("published result: revision must be positive")
	}
	if err := validateAxesInput(in.Checks, in.Acceptance, in.AcceptanceOrigin); err != nil {
		return PublishedResult{}, err
	}
	if in.ObservedAt.IsZero() || in.LastVerifiedAt.IsZero() {
		return PublishedResult{}, errors.New("published result: observed_at and last_verified_at are required")
	}

	withdrawn := in.Withdrawn || in.Acceptance == AcceptanceWithdrawn
	summary := strings.TrimSpace(in.Summary)
	if withdrawn {
		summary = ""
	} else {
		if summary == "" {
			return PublishedResult{}, errors.New("published result: summary is required")
		}
		if hasInternalLeak(summary, taskIDPattern) {
			return PublishedResult{}, errors.New("published result: summary must not contain code paths or internal task IDs")
		}
	}

	basis, basisStale := projectPublishedBasis(in.Basis, withdrawn, taskIDPattern)
	acceptance := in.Acceptance
	switch {
	case withdrawn:
		acceptance = AcceptanceWithdrawn
	case in.StaleInput || basisStale:
		acceptance = AcceptanceNeedsRecheck
	}

	res := PublishedResult{
		ResultRef:        ref,
		ExternalKey:      extKey,
		Revision:         in.Revision,
		Summary:          summary,
		Checks:           in.Checks,
		Acceptance:       acceptance,
		AcceptanceOrigin: in.AcceptanceOrigin,
		Deployment:       resolveDeploymentStatus(in.DeploymentEvidence),
		ObservedAt:       in.ObservedAt.UTC().Format(time.RFC3339),
		LastVerifiedAt:   in.LastVerifiedAt.UTC().Format(time.RFC3339),
		Basis:            basis,
	}

	evalNow := in.Now
	if evalNow.IsZero() {
		evalNow = in.ObservedAt
	}
	return res.EvaluateFreshness(in.FreshnessWindow, evalNow), nil
}

// EvaluateFreshness applies an audience freshness window and sets Aging when
// LastVerifiedAt is older than the threshold without altering truth axes.
func (r PublishedResult) EvaluateFreshness(window time.Duration, now time.Time) PublishedResult {
	if window <= 0 {
		r.FreshnessWindow = ""
		r.Aging = false
		return r
	}
	r.FreshnessWindow = window.String()
	verifiedAt, err := time.Parse(time.RFC3339, r.LastVerifiedAt)
	if err != nil || now.IsZero() {
		r.Aging = false
		return r
	}
	r.Aging = now.UTC().Sub(verifiedAt.UTC()) > window
	return r
}

// ApplyStaleInput transitions an active PublishedResult to needs_recheck when
// an underlying basis fact or Signal v1 changes. Withdrawn results stay withdrawn.
func (r PublishedResult) ApplyStaleInput(at time.Time) PublishedResult {
	if !at.IsZero() {
		r.ObservedAt = at.UTC().Format(time.RFC3339)
	}
	if r.Acceptance == AcceptanceWithdrawn {
		return r
	}
	r.Acceptance = AcceptanceNeedsRecheck
	return r
}

// WithdrawnCopy returns a withdrawn revision with summary and basis stripped.
func (r PublishedResult) WithdrawnCopy(revision int64, at time.Time) PublishedResult {
	if revision > r.Revision {
		r.Revision = revision
	}
	if !at.IsZero() {
		r.ObservedAt = at.UTC().Format(time.RFC3339)
	}
	r.Acceptance = AcceptanceWithdrawn
	r.Summary = ""
	r.Basis = []PublishedBasisRef{}
	return r
}

func validateAxesInput(checks ChecksStatus, acceptance AcceptanceStatus, origin AcceptanceOrigin) error {
	switch checks {
	case ChecksPassed, ChecksFailed, ChecksStale, ChecksPending:
	default:
		return fmt.Errorf("published result: unsupported checks status %q", checks)
	}
	switch acceptance {
	case AcceptanceAccepted, AcceptanceNeedsRecheck, AcceptanceWithdrawn:
	default:
		return fmt.Errorf("published result: unsupported acceptance status %q", acceptance)
	}
	switch origin {
	case AcceptanceOriginHumanDirect, AcceptanceOriginDelegatedAuto:
	default:
		return fmt.Errorf("published result: acceptance_origin must be human_direct or delegated_auto, got %q", origin)
	}
	return nil
}

func resolveDeploymentStatus(ev *DeploymentEvidence) DeploymentStatus {
	if ev == nil || !ev.Verified || ev.FromGitMerge || ev.ConfirmedAt.IsZero() {
		return DeploymentUnconfirmed
	}
	sys := strings.ToLower(strings.TrimSpace(ev.System))
	att := strings.TrimSpace(ev.Attestation)
	if sys == "" || att == "" {
		return DeploymentUnconfirmed
	}
	if sys == "git" || sys == "git_merge" || sys == "git-merge" {
		return DeploymentUnconfirmed
	}
	return DeploymentConfirmed
}

func projectPublishedBasis(inputs []PublishedBasisInput, withdrawn bool, taskIDPattern *regexp.Regexp) ([]PublishedBasisRef, bool) {
	stale := false
	for _, item := range inputs {
		if item.StaleInput {
			stale = true
		}
	}
	if withdrawn {
		return []PublishedBasisRef{}, stale
	}
	out := make([]PublishedBasisRef, 0, len(inputs))
	seen := make(map[string]bool, len(inputs))
	for _, item := range inputs {
		ref, ok := projectBasisItem(item, taskIDPattern)
		if !ok {
			continue
		}
		key := string(ref.Tier) + "|" + ref.Kind + "|" + ref.Ref
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, ref)
	}
	return out, stale
}

func projectBasisItem(item PublishedBasisInput, taskIDPattern *regexp.Regexp) (PublishedBasisRef, bool) {
	if item.Private || !item.Allowed {
		return PublishedBasisRef{}, false
	}
	origin, ok := normalizePublishableTierOrigin(item.Tier, item.Origin)
	if !ok {
		return PublishedBasisRef{}, false
	}
	ref := strings.TrimSpace(item.Ref)
	kind := strings.TrimSpace(item.Kind)
	title := strings.TrimSpace(item.Title)
	if ref == "" || kind == "" || hasInternalLeak(ref, taskIDPattern) || hasInternalLeak(title, taskIDPattern) {
		return PublishedBasisRef{}, false
	}
	if hasControlRune(ref) || hasControlRune(kind) || hasControlRune(title) {
		return PublishedBasisRef{}, false
	}
	projected := PublishedBasisRef{
		Ref:    ref,
		Kind:   kind,
		Tier:   item.Tier,
		Origin: origin,
		Title:  title,
	}
	if !item.ObservedAt.IsZero() {
		projected.ObservedAt = item.ObservedAt.UTC().Format(time.RFC3339)
	}
	return projected, true
}

func normalizePublishableTierOrigin(tier TrustTier, rawOrigin string) (string, bool) {
	origin := strings.TrimSpace(rawOrigin)
	switch origin {
	case "", "machine_verified", "human_direct", "delegated_auto":
	default:
		return "", false
	}
	switch tier {
	case TrustTierT0:
		if origin == "" {
			return "machine_verified", true
		}
		return origin, origin == "machine_verified"
	case TrustTierT1:
		if origin == "" {
			return "human_direct", true
		}
		return origin, origin == "human_direct" || origin == "delegated_auto"
	case TrustTierT1Auto:
		if origin == "" {
			return "delegated_auto", true
		}
		return origin, origin == "delegated_auto"
	default:
		return "", false
	}
}

func validateExternalIdentifier(name, value string, taskIDPattern *regexp.Regexp) error {
	if value == "" || hasControlRune(value) || hasInternalLeak(value, taskIDPattern) {
		return fmt.Errorf("published result: invalid %s", name)
	}
	return nil
}

func hasControlRune(s string) bool {
	return strings.ContainsFunc(s, unicode.IsControl)
}

func hasInternalLeak(s string, taskIDPattern *regexp.Regexp) bool {
	if s == "" {
		return false
	}
	if taskIDPattern == nil {
		taskIDPattern = defaultInternalTaskIDPattern
	}
	if taskIDPattern.MatchString(s) || sourcePrefixPattern.MatchString(s) || sourceExtPattern.MatchString(s) {
		return true
	}
	if strings.Contains(s, "../") || strings.Contains(s, `..\`) || strings.ContainsRune(s, '\\') {
		return true
	}
	if strings.HasPrefix(s, "/") {
		return true
	}
	return false
}

const (
	NeutralResultUnavailableCode    = "result_unavailable"
	NeutralResultUnavailableMessage = "Результат недоступен"
)

// PublishedResultRecord pairs a PublishedResult with its owning audience scope.
type PublishedResultRecord struct {
	Scope  PublishedResultScope
	Result PublishedResult
}

// PublishedResultQuery looks up a result by stable result_ref or scoped external_key.
type PublishedResultQuery struct {
	ResultRef   string `json:"result_ref,omitempty"`
	ExternalKey string `json:"external_key,omitempty"`
}

// ResultLookupResponse is returned by sdd_get_result without leaking existence.
type ResultLookupResponse struct {
	Available bool             `json:"available"`
	Result    *PublishedResult `json:"result,omitempty"`
	Code      string           `json:"code,omitempty"`
	Message   string           `json:"message,omitempty"`
}

// NeutralUnavailableResultResponse returns the identical neutral response used
// for unknown, cross-audience, withdrawn, and policy-excluded results.
func NeutralUnavailableResultResponse() ResultLookupResponse {
	return ResultLookupResponse{
		Available: false,
		Code:      NeutralResultUnavailableCode,
		Message:   NeutralResultUnavailableMessage,
	}
}

func canonicalSHA256(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		_, _ = fmt.Fprintf(h, "%d:%s\n", len(p), p)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// ChangeFeedOp identifies whether a feed item publishes or withdraws a result.
type ChangeFeedOp string

const (
	ChangeOpUpsert   ChangeFeedOp = "upsert"
	ChangeOpWithdraw ChangeFeedOp = "withdraw"
)

// ChangeFeedEntry is a deduplicated item returned by sdd_list_changes.
// On withdraw, Result is nil so withdrawn text is never disclosed.
type ChangeFeedEntry struct {
	ResultRef string           `json:"result_ref"`
	Revision  int64            `json:"revision"`
	Op        ChangeFeedOp     `json:"op"`
	Result    *PublishedResult `json:"result,omitempty"`
}

// ChangeFeedPage is a consumer-driven cursor page of changes or a snapshot reset signal.
type ChangeFeedPage struct {
	Mode          string            `json:"mode"`
	ResetRequired bool              `json:"reset_required"`
	ResetReason   string            `json:"reset_reason,omitempty"`
	Entries       []ChangeFeedEntry `json:"entries"`
	NextCursor    string            `json:"next_cursor,omitempty"`
	HasMore       bool              `json:"has_more"`
}

type changeFeedEvent struct {
	seq    int64
	scope  PublishedResultScope
	op     ChangeFeedOp
	result PublishedResult
}

type changeFeedCursor struct {
	Version       int    `json:"v"`
	PermHash      string `json:"p"`
	Seq           int64  `json:"s"`
	SnapshotAfter string `json:"a,omitempty"`
}

func encodeChangeCursor(c changeFeedCursor) string {
	raw, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeChangeCursor(token string) (changeFeedCursor, error) {
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(token))
	if err != nil {
		return changeFeedCursor{}, err
	}
	var c changeFeedCursor
	if err := json.Unmarshal(raw, &c); err != nil || c.Version != 1 || c.PermHash == "" || c.Seq < 0 {
		return changeFeedCursor{}, errors.New("invalid cursor")
	}
	return c, nil
}

// PublishedChangeFeed stores an append-only change log for consumer-owned cursors.
type PublishedChangeFeed struct {
	mu          sync.Mutex
	headSeq     int64
	minRetained int64
	events      []changeFeedEvent
}

// Append records an upsert or withdrawal event and returns its monotonic sequence.
func (f *PublishedChangeFeed) Append(scope PublishedResultScope, op ChangeFeedOp, result PublishedResult) int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.headSeq++
	if f.minRetained == 0 {
		f.minRetained = f.headSeq
	}
	if op == ChangeOpWithdraw || result.Acceptance == AcceptanceWithdrawn {
		op = ChangeOpWithdraw
		result = result.WithdrawnCopy(result.Revision, time.Time{})
	}
	f.events = append(f.events, changeFeedEvent{seq: f.headSeq, scope: scope, op: op, result: result})
	return f.headSeq
}

// TrimBefore drops retained events with sequence < seq, causing older cursors to reset.
func (f *PublishedChangeFeed) TrimBefore(seq int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if seq <= f.minRetained {
		return
	}
	f.minRetained = seq
	kept := f.events[:0]
	for _, ev := range f.events {
		if ev.seq >= seq {
			kept = append(kept, ev)
		}
	}
	f.events = kept
}
