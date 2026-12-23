package integrations

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// ConsumerKind distinguishes human-assisted consumers from automated services.
type ConsumerKind string

const (
	ConsumerKindHuman   ConsumerKind = "human"
	ConsumerKindService ConsumerKind = "service"
)

// ConsumerScope defines minimal read-only scopes for external_consumer principals.
type ConsumerScope string

const (
	ScopeResultRead    ConsumerScope = "result:read"
	ScopeChangesRead   ConsumerScope = "changes:read"
	MCPToolGetResult                 = "sdd_get_result"
	MCPToolListChanges               = "sdd_list_changes"
)

var (
	ErrExternalConsumerForbidden    = errors.New("external consumer: forbidden")
	ErrHumanDirectRequired          = errors.New("bound publication: human_direct approval is required")
	ErrApprovalInvalidated          = errors.New("bound publication: approval is revoked or does not match request")
	ErrPublicationReconcileRequired = errors.New("bound publication: attempt is in unknown status and requires reconciliation")
)

// ExternalConsumerPolicy binds an external MCP consumer to a single
// (project_id, audience_id) scope and least-privilege tool allowlist.
type ExternalConsumerPolicy struct {
	ProjectID              string          `json:"project_id"`
	AudienceID             string          `json:"audience_id"`
	ConnectionID           string          `json:"connection_id,omitempty"`
	ConsumerKind           ConsumerKind    `json:"consumer_kind"`
	Scopes                 []ConsumerScope `json:"scopes,omitempty"`
	RequireHumanAcceptance bool            `json:"require_human_acceptance"`
	FreshnessWindow        time.Duration   `json:"freshness_window,omitempty"`
	PolicyEpoch            string          `json:"policy_epoch,omitempty"`
	Revoked                bool            `json:"revoked,omitempty"`
}

// Validate checks that the policy has a valid binding, consumer kind, and scopes.
func (p ExternalConsumerPolicy) Validate() error {
	if strings.TrimSpace(p.ProjectID) == "" || strings.TrimSpace(p.AudienceID) == "" {
		return errors.New("external consumer: project_id and audience_id are required")
	}
	if p.ConsumerKind != ConsumerKindHuman && p.ConsumerKind != ConsumerKindService {
		return fmt.Errorf("external consumer: unsupported consumer_kind %q", p.ConsumerKind)
	}
	for _, sc := range p.Scopes {
		if sc != ScopeResultRead && sc != ScopeChangesRead {
			return fmt.Errorf("external consumer: unsupported scope %q", sc)
		}
	}
	return nil
}

func (p ExternalConsumerPolicy) effectiveScopes() []ConsumerScope {
	if len(p.Scopes) == 0 {
		return []ConsumerScope{ScopeResultRead, ScopeChangesRead}
	}
	out := make([]ConsumerScope, 0, len(p.Scopes))
	for _, sc := range p.Scopes {
		if !slices.Contains(out, sc) {
			out = append(out, sc)
		}
	}
	slices.Sort(out)
	return out
}

// AllowsTool enforces a strict allowlist of external consumer tools.
func (p ExternalConsumerPolicy) AllowsTool(name string) bool {
	if p.Revoked || p.Validate() != nil {
		return false
	}
	scopes := p.effectiveScopes()
	switch strings.TrimSpace(name) {
	case MCPToolGetResult:
		return slices.Contains(scopes, ScopeResultRead)
	case MCPToolListChanges:
		return slices.Contains(scopes, ScopeChangesRead)
	default:
		return false
	}
}

// AuthorizeToolCall returns ErrExternalConsumerForbidden if the consumer cannot call the tool.
func (p ExternalConsumerPolicy) AuthorizeToolCall(name string) error {
	if !p.AllowsTool(name) {
		return fmt.Errorf("%w: tool %q", ErrExternalConsumerForbidden, strings.TrimSpace(name))
	}
	return nil
}

// FilterToolNames restricts a tool name list strictly to allowed external tools.
func (p ExternalConsumerPolicy) FilterToolNames(names []string) []string {
	out := make([]string, 0, 2)
	for _, name := range names {
		if p.AllowsTool(name) && !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	return out
}

// FilterMCPTools restricts MCP tools/list descriptors strictly to allowed external tools.
func (p ExternalConsumerPolicy) FilterMCPTools(tools []*mcp.Tool) []*mcp.Tool {
	out := make([]*mcp.Tool, 0, 2)
	seen := make(map[string]bool, 2)
	for _, tool := range tools {
		if tool == nil || !p.AllowsTool(tool.Name) || seen[tool.Name] {
			continue
		}
		seen[tool.Name] = true
		out = append(out, tool)
	}
	return out
}

// PermitsResult evaluates audience visibility rules on a projected PublishedResult.
func (p ExternalConsumerPolicy) PermitsResult(res PublishedResult) bool {
	if p.Revoked || p.Validate() != nil || res.Acceptance == AcceptanceWithdrawn {
		return false
	}
	return !p.RequireHumanAcceptance || res.AcceptanceOrigin == AcceptanceOriginHumanDirect
}

// MatchesScope checks whether a record belongs to the policy's project/audience boundary.
func (p ExternalConsumerPolicy) MatchesScope(scope PublishedResultScope, strictConnection bool) bool {
	if scope.ProjectID != p.ProjectID || scope.AudienceID != p.AudienceID {
		return false
	}
	return (!strictConnection && p.ConnectionID == "") || scope.ConnectionID == p.ConnectionID
}

// PermissionFingerprint hashes effective permissions so cursors invalidate on policy changes.
func (p ExternalConsumerPolicy) PermissionFingerprint() string {
	scopes := p.effectiveScopes()
	parts := make([]string, 0, 7+len(scopes))
	parts = append(parts, p.ProjectID, p.AudienceID, p.ConnectionID, string(p.ConsumerKind),
		fmt.Sprintf("%t", p.RequireHumanAcceptance), p.PolicyEpoch, fmt.Sprintf("%t", p.Revoked))
	for _, sc := range scopes {
		parts = append(parts, string(sc))
	}
	return canonicalSHA256(parts...)
}

// LookupPublishedResult resolves the latest accessible revision for a consumer policy.
// Unknown and unauthorized references yield the exact same neutral response.
func LookupPublishedResult(policy ExternalConsumerPolicy, records []PublishedResultRecord, query PublishedResultQuery, now time.Time) (ResultLookupResponse, error) {
	if err := policy.AuthorizeToolCall(MCPToolGetResult); err != nil {
		return NeutralUnavailableResultResponse(), err
	}
	ref, extKey := strings.TrimSpace(query.ResultRef), strings.TrimSpace(query.ExternalKey)
	if ref == "" && extKey == "" {
		return NeutralUnavailableResultResponse(), nil
	}
	var matched *PublishedResult
	for _, rec := range records {
		if !policy.MatchesScope(rec.Scope, extKey != "") {
			continue
		}
		if (ref != "" && rec.Result.ResultRef != ref) || (extKey != "" && rec.Result.ExternalKey != extKey) {
			continue
		}
		if matched == nil || rec.Result.Revision > matched.Revision {
			copyRes := rec.Result
			matched = &copyRes
		}
	}
	if matched == nil || !policy.PermitsResult(*matched) {
		return NeutralUnavailableResultResponse(), nil
	}
	res := *matched
	if policy.FreshnessWindow > 0 {
		res = res.EvaluateFreshness(policy.FreshnessWindow, now)
	}
	return ResultLookupResponse{Available: true, Result: &res}, nil
}

// ListChanges returns an initial snapshot, an incremental delta page, or a
// reset_required response if permissions changed or the cursor expired.
func (f *PublishedChangeFeed) ListChanges(policy ExternalConsumerPolicy, rawCursor string, limit int, now time.Time) (ChangeFeedPage, error) {
	if err := policy.AuthorizeToolCall(MCPToolListChanges); err != nil {
		return ChangeFeedPage{}, err
	}
	f.mu.Lock()
	events, headSeq, minRetained := slices.Clone(f.events), f.headSeq, f.minRetained
	f.mu.Unlock()

	permHash := policy.PermissionFingerprint()
	if strings.TrimSpace(rawCursor) == "" {
		return buildSnapshotPage(policy, events, headSeq, permHash, "", limit, now), nil
	}
	cur, err := decodeChangeCursor(rawCursor)
	if err != nil {
		return resetRequiredPage("invalid_cursor"), nil
	}
	if subtle.ConstantTimeCompare([]byte(cur.PermHash), []byte(permHash)) != 1 {
		return resetRequiredPage("permissions_changed"), nil
	}
	if cur.SnapshotAfter != "" {
		if cur.Seq != headSeq && cur.Seq < minRetained-1 {
			return resetRequiredPage("cursor_expired"), nil
		}
		return buildSnapshotPage(policy, events, headSeq, permHash, cur.SnapshotAfter, limit, now), nil
	}
	if cur.Seq > headSeq || (minRetained > 1 && cur.Seq < minRetained-1) {
		return resetRequiredPage("cursor_expired"), nil
	}
	return buildDeltaPage(policy, events, cur.Seq, headSeq, permHash, limit, now), nil
}

func resetRequiredPage(reason string) ChangeFeedPage {
	return ChangeFeedPage{Mode: "reset_required", ResetRequired: true, ResetReason: reason, Entries: []ChangeFeedEntry{}}
}

func buildSnapshotPage(policy ExternalConsumerPolicy, events []changeFeedEvent, headSeq int64, permHash, afterRef string, limit int, now time.Time) ChangeFeedPage {
	latest := make(map[string]changeFeedEvent)
	for _, ev := range events {
		if policy.MatchesScope(ev.scope, false) {
			if prev, ok := latest[ev.result.ResultRef]; !ok || ev.seq > prev.seq {
				latest[ev.result.ResultRef] = ev
			}
		}
	}
	refs := make([]string, 0, len(latest))
	for ref, ev := range latest {
		if ev.op != ChangeOpWithdraw && policy.PermitsResult(ev.result) && (afterRef == "" || ref > afterRef) {
			refs = append(refs, ref)
		}
	}
	slices.Sort(refs)
	hasMore := limit > 0 && len(refs) > limit
	if hasMore {
		refs = refs[:limit]
	}
	entries := make([]ChangeFeedEntry, 0, len(refs))
	for _, ref := range refs {
		res := latest[ref].result
		if policy.FreshnessWindow > 0 {
			res = res.EvaluateFreshness(policy.FreshnessWindow, now)
		}
		entries = append(entries, ChangeFeedEntry{ResultRef: res.ResultRef, Revision: res.Revision, Op: ChangeOpUpsert, Result: &res})
	}
	nextCur := changeFeedCursor{Version: 1, PermHash: permHash, Seq: headSeq}
	if hasMore && len(refs) > 0 {
		nextCur.SnapshotAfter = refs[len(refs)-1]
	}
	return ChangeFeedPage{Mode: "snapshot", Entries: entries, NextCursor: encodeChangeCursor(nextCur), HasMore: hasMore}
}

func buildDeltaPage(policy ExternalConsumerPolicy, events []changeFeedEvent, afterSeq, headSeq int64, permHash string, limit int, now time.Time) ChangeFeedPage {
	entries, seen := make([]ChangeFeedEntry, 0), make(map[string]bool)
	nextSeq, hasMore := headSeq, false
	for _, ev := range events {
		if ev.seq <= afterSeq || !policy.MatchesScope(ev.scope, false) {
			continue
		}
		entry, include := buildDeltaEntry(policy, ev, now)
		if !include {
			continue
		}
		dedupKey := fmt.Sprintf("%s|%d|%s", entry.ResultRef, entry.Revision, entry.Op)
		if seen[dedupKey] {
			continue
		}
		if limit > 0 && len(entries) >= limit {
			hasMore = true
			break
		}
		seen[dedupKey] = true
		entries = append(entries, entry)
		if limit > 0 {
			nextSeq = ev.seq
		}
	}
	if !hasMore {
		nextSeq = headSeq
	}
	return ChangeFeedPage{Mode: "delta", Entries: entries, NextCursor: encodeChangeCursor(changeFeedCursor{Version: 1, PermHash: permHash, Seq: nextSeq}), HasMore: hasMore}
}

func buildDeltaEntry(policy ExternalConsumerPolicy, ev changeFeedEvent, now time.Time) (ChangeFeedEntry, bool) {
	if ev.op == ChangeOpWithdraw || ev.result.Acceptance == AcceptanceWithdrawn {
		if policy.RequireHumanAcceptance && ev.result.AcceptanceOrigin != AcceptanceOriginHumanDirect {
			return ChangeFeedEntry{}, false
		}
		return ChangeFeedEntry{ResultRef: ev.result.ResultRef, Revision: ev.result.Revision, Op: ChangeOpWithdraw}, true
	}
	if !policy.PermitsResult(ev.result) {
		return ChangeFeedEntry{}, false
	}
	res := ev.result
	if policy.FreshnessWindow > 0 {
		res = res.EvaluateFreshness(policy.FreshnessWindow, now)
	}
	return ChangeFeedEntry{ResultRef: res.ResultRef, Revision: res.Revision, Op: ChangeOpUpsert, Result: &res}, true
}

// PublicationAttemptStatus tracks the lifecycle of an outbound MCP Action.
type PublicationAttemptStatus string

const (
	PublicationStatusDelivered PublicationAttemptStatus = "delivered"
	PublicationStatusUnknown   PublicationAttemptStatus = "unknown"
	PublicationStatusFailed    PublicationAttemptStatus = "failed"
)

// PublicationRequest is the concrete outbound payload bound to a human approval.
type PublicationRequest struct {
	TargetSystem     string `json:"target_system"`
	RecipientRef     string `json:"recipient_ref"`
	Text             string `json:"text"`
	ResultRef        string `json:"result_ref"`
	ResultRevision   int64  `json:"result_revision"`
	PermissionDigest string `json:"permission_digest,omitempty"`
	ToolSchemaSHA256 string `json:"tool_schema_sha256,omitempty"`
}

// BoundPublicationApproval cryptographically binds a human_direct approval to
// an exact target, recipient, message text digest, result revision, and schema pin.
type BoundPublicationApproval struct {
	ApprovalID       string           `json:"approval_id"`
	Origin           AcceptanceOrigin `json:"origin"`
	ApprovedBy       string           `json:"approved_by"`
	ApprovedAt       string           `json:"approved_at"`
	TargetSystem     string           `json:"target_system"`
	RecipientRef     string           `json:"recipient_ref"`
	TextSHA256       string           `json:"text_sha256"`
	ResultRef        string           `json:"result_ref"`
	ResultRevision   int64            `json:"result_revision"`
	PermissionDigest string           `json:"permission_digest,omitempty"`
	ToolSchemaSHA256 string           `json:"tool_schema_sha256,omitempty"`
	BindingSHA256    string           `json:"binding_sha256"`
	Revoked          bool             `json:"revoked,omitempty"`
}

// NewBoundPublicationApproval creates a bound approval strictly for human_direct origin.
func NewBoundPublicationApproval(origin AcceptanceOrigin, approvedBy string, at time.Time, req PublicationRequest) (BoundPublicationApproval, error) {
	if origin != AcceptanceOriginHumanDirect {
		return BoundPublicationApproval{}, ErrHumanDirectRequired
	}
	approver, target, recipient, resultRef := strings.TrimSpace(approvedBy), strings.TrimSpace(req.TargetSystem), strings.TrimSpace(req.RecipientRef), strings.TrimSpace(req.ResultRef)
	if approver == "" || at.IsZero() || target == "" || recipient == "" || strings.TrimSpace(req.Text) == "" || resultRef == "" || req.ResultRevision <= 0 {
		return BoundPublicationApproval{}, errors.New("bound publication: missing required approval fields")
	}
	schemaPin := strings.ToLower(strings.TrimSpace(req.ToolSchemaSHA256))
	if schemaPin != "" {
		if _, err := hex.DecodeString(schemaPin); len(schemaPin) != 64 || err != nil {
			return BoundPublicationApproval{}, errors.New("bound publication: invalid tool_schema_sha256")
		}
	}
	textHash := PublicationTextSHA256(req.Text)
	binding := computePublicationBinding(target, recipient, textHash, resultRef, req.ResultRevision, req.PermissionDigest, schemaPin)
	return BoundPublicationApproval{
		ApprovalID: "pub-" + binding[:16], Origin: AcceptanceOriginHumanDirect, ApprovedBy: approver,
		ApprovedAt: at.UTC().Format(time.RFC3339), TargetSystem: target, RecipientRef: recipient,
		TextSHA256: textHash, ResultRef: resultRef, ResultRevision: req.ResultRevision,
		PermissionDigest: req.PermissionDigest, ToolSchemaSHA256: schemaPin, BindingSHA256: binding,
	}, nil
}

// Revoke returns a revoked copy of the approval that can no longer be executed.
func (a BoundPublicationApproval) Revoke() BoundPublicationApproval {
	a.Revoked = true
	return a
}

// Verify checks that the approval is active, human_direct, and matches every bound tuple field.
func (a BoundPublicationApproval) Verify(req PublicationRequest) error {
	if a.Origin != AcceptanceOriginHumanDirect {
		return ErrHumanDirectRequired
	}
	if a.Revoked {
		return ErrApprovalInvalidated
	}
	textHash := PublicationTextSHA256(req.Text)
	expected := computePublicationBinding(strings.TrimSpace(req.TargetSystem), strings.TrimSpace(req.RecipientRef),
		textHash, strings.TrimSpace(req.ResultRef), req.ResultRevision, req.PermissionDigest, strings.ToLower(strings.TrimSpace(req.ToolSchemaSHA256)))
	if subtle.ConstantTimeCompare([]byte(a.TextSHA256), []byte(textHash)) != 1 || subtle.ConstantTimeCompare([]byte(a.BindingSHA256), []byte(expected)) != 1 {
		return ErrApprovalInvalidated
	}
	return nil
}

// PublicationTextSHA256 computes the lowercase hex SHA-256 of outbound text.
func PublicationTextSHA256(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

// PublicationDeliverResult models an external MCP publisher's outcome.
type PublicationDeliverResult struct {
	ExternalMessageID string
	Uncertain         bool
}

// PublicationOutcome records the idempotent state of a bound publication attempt.
type PublicationOutcome struct {
	ApprovalID        string                   `json:"approval_id"`
	BindingSHA256     string                   `json:"binding_sha256"`
	Status            PublicationAttemptStatus `json:"status"`
	ExternalMessageID string                   `json:"external_message_id,omitempty"`
	IdempotentReplay  bool                     `json:"idempotent_replay"`
	ReconcileRequired bool                     `json:"reconcile_required"`
	Attempts          int                      `json:"attempts"`
	UpdatedAt         string                   `json:"updated_at"`
}

type publicationRecord struct {
	outcome      PublicationOutcome
	targetSystem string
	recipientRef string
	textSHA256   string
}

// BoundPublicationTracker enforces idempotency, honest unknown handling, and anti-echo correlation.
type BoundPublicationTracker struct {
	mu       sync.Mutex
	records  map[string]publicationRecord
	inflight map[string]chan struct{}
	echoByID map[string]bool
	echoText map[string]bool
}

// Execute runs send at most once per bound approval. Delivered approvals replay
// idempotently; unknown approvals require explicit reconciliation before any retry.
func (t *BoundPublicationTracker) Execute(approval BoundPublicationApproval, req PublicationRequest, now time.Time, send func(BoundPublicationApproval, PublicationRequest) (PublicationDeliverResult, error)) (PublicationOutcome, error) {
	if err := approval.Verify(req); err != nil {
		return PublicationOutcome{}, err
	}
	if send == nil {
		return PublicationOutcome{}, errors.New("bound publication: sender is required")
	}
	key := approval.BindingSHA256
	if existing, done, err := t.acquireOrReplay(key); done {
		return existing, err
	}
	defer t.releaseInflight(key)
	res, sendErr := send(approval, req)
	return t.recordOutcome(approval, res, sendErr, now)
}

func (t *BoundPublicationTracker) acquireOrReplay(key string) (PublicationOutcome, bool, error) {
	for {
		t.mu.Lock()
		if rec, ok := t.records[key]; ok {
			out := rec.outcome
			out.IdempotentReplay = true
			if out.Status == PublicationStatusDelivered {
				t.mu.Unlock()
				return out, true, nil
			}
			if out.Status == PublicationStatusUnknown {
				out.ReconcileRequired = true
				t.mu.Unlock()
				return out, true, ErrPublicationReconcileRequired
			}
		}
		if waitCh, busy := t.inflight[key]; busy {
			t.mu.Unlock()
			<-waitCh
			continue
		}
		if t.inflight == nil {
			t.inflight = make(map[string]chan struct{})
		}
		t.inflight[key] = make(chan struct{})
		t.mu.Unlock()
		return PublicationOutcome{}, false, nil
	}
}

func (t *BoundPublicationTracker) releaseInflight(key string) {
	t.mu.Lock()
	if ch, ok := t.inflight[key]; ok {
		delete(t.inflight, key)
		close(ch)
	}
	t.mu.Unlock()
}

func (t *BoundPublicationTracker) recordOutcome(approval BoundPublicationApproval, res PublicationDeliverResult, sendErr error, now time.Time) (PublicationOutcome, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.records == nil {
		t.records, t.echoByID, t.echoText = make(map[string]publicationRecord), make(map[string]bool), make(map[string]bool)
	}
	out := PublicationOutcome{
		ApprovalID: approval.ApprovalID, BindingSHA256: approval.BindingSHA256,
		ExternalMessageID: strings.TrimSpace(res.ExternalMessageID),
		Attempts:          t.records[approval.BindingSHA256].outcome.Attempts + 1,
		UpdatedAt:         now.UTC().Format(time.RFC3339),
	}
	var retErr error
	switch {
	case res.Uncertain:
		out.Status, out.ReconcileRequired, retErr = PublicationStatusUnknown, true, sendErr
		t.echoText[canonicalSHA256("text", approval.TargetSystem, approval.RecipientRef, approval.TextSHA256)] = true
	case sendErr != nil:
		out.Status, retErr = PublicationStatusFailed, sendErr
	default:
		out.Status = PublicationStatusDelivered
		t.registerEchoLocked(approval.TargetSystem, approval.RecipientRef, out.ExternalMessageID, approval.TextSHA256)
	}
	t.records[approval.BindingSHA256] = publicationRecord{
		outcome: out, targetSystem: approval.TargetSystem, recipientRef: approval.RecipientRef, textSHA256: approval.TextSHA256,
	}
	return out, retErr
}

// ReconcileUnknown resolves an attempt in unknown status after operator verification.
func (t *BoundPublicationTracker) ReconcileUnknown(bindingSHA256 string, delivered bool, externalMessageID string, now time.Time) (PublicationOutcome, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	rec, ok := t.records[bindingSHA256]
	if !ok || rec.outcome.Status != PublicationStatusUnknown {
		return PublicationOutcome{}, errors.New("bound publication: attempt is not in unknown status")
	}
	rec.outcome.ReconcileRequired = false
	rec.outcome.UpdatedAt = now.UTC().Format(time.RFC3339)
	if delivered {
		rec.outcome.Status = PublicationStatusDelivered
		rec.outcome.ExternalMessageID = strings.TrimSpace(externalMessageID)
		t.registerEchoLocked(rec.targetSystem, rec.recipientRef, rec.outcome.ExternalMessageID, rec.textSHA256)
	} else {
		rec.outcome.Status = PublicationStatusFailed
		delete(t.echoText, canonicalSHA256("text", rec.targetSystem, rec.recipientRef, rec.textSHA256))
	}
	t.records[bindingSHA256] = rec
	return rec.outcome, nil
}

// IsEcho reports whether an incoming message matches an outbound publication.
func (t *BoundPublicationTracker) IsEcho(targetSystem, recipientRef, externalMessageID, text string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	target, recipient := strings.TrimSpace(targetSystem), strings.TrimSpace(recipientRef)
	if msgID := strings.TrimSpace(externalMessageID); msgID != "" && t.echoByID[canonicalSHA256("id", target, recipient, msgID)] {
		return true
	}
	return text != "" && t.echoText[canonicalSHA256("text", target, recipient, PublicationTextSHA256(text))]
}

// Status returns the current tracked outcome for a binding digest.
func (t *BoundPublicationTracker) Status(bindingSHA256 string) (PublicationOutcome, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	rec, ok := t.records[bindingSHA256]
	return rec.outcome, ok
}

func (t *BoundPublicationTracker) registerEchoLocked(target, recipient, msgID, textHash string) {
	if msgID != "" {
		t.echoByID[canonicalSHA256("id", target, recipient, msgID)] = true
	}
	t.echoText[canonicalSHA256("text", target, recipient, textHash)] = true
}

func computePublicationBinding(target, recipient, textHash, resultRef string, revision int64, permDigest, schemaPin string) string {
	return canonicalSHA256(target, recipient, textHash, resultRef, fmt.Sprintf("%d", revision), permDigest, schemaPin)
}
