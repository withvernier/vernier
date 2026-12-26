package runtime

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/security"
)

const (
	defaultHookPolicyLeaseTTL       = security.DefaultPolicyLeaseTTL
	maxHookPolicyLeaseTTL           = security.MaxPolicyLeaseTTL
	bearerDerivedLeaseKeyID         = "bearer-derived"
	maxPendingAttentionTitleRunes   = 160
	maxPendingAttentionExcerptRunes = 320
	maxPendingAttentionPerRun       = 20

	HeaderPolicyLeaseFingerprint            = "X-VRN-Lease-Fingerprint"
	EventKindPolicyLeaseInvalidated         = deskkit.EventKindPolicyLeaseInvalidated
	LeaseInvalidationReasonHoldActive       = "hold_active"
	LeaseInvalidationReasonHoldReleased     = "hold_released"
	LeaseInvalidationReasonCriticalStatus   = "critical_status"
	LeaseInvalidationReasonTaintBlocked     = "taint_blocked"
	LeaseInvalidationReasonAllowedPaths     = "allowed_paths"
	LeaseInvalidationReasonPhase            = "phase"
	LeaseInvalidationReasonPlanVersion      = "plan_version"
	LeaseInvalidationReasonRunInactive      = "run_inactive"
	LeaseInvalidationReasonStructuralChange = "structural_change"
)

// HookPolicyLease aliases security.PolicyLease so server and hook share one canonical contract.
type HookPolicyLease = security.PolicyLease

// HookLeaseConfig controls optional HMAC-SHA256 signing of PolicyLease on /api/hook/binding.
type HookLeaseConfig struct {
	Secret []byte
	KeyID  string
	TTL    time.Duration
	Now    func() time.Time
}

type hookLeaseConfigCtxKey struct{}

// WithHookLeaseConfig attaches HookLeaseConfig to ctx for RegisterHookAPI handlers.
func WithHookLeaseConfig(ctx context.Context, cfg HookLeaseConfig) context.Context {
	return context.WithValue(ctx, hookLeaseConfigCtxKey{}, cfg)
}

func hookLeaseConfigFromContext(ctx context.Context) (HookLeaseConfig, bool) {
	if ctx == nil {
		return HookLeaseConfig{}, false
	}
	cfg, ok := ctx.Value(hookLeaseConfigCtxKey{}).(HookLeaseConfig)
	return cfg, ok
}

type HookBindingFilter struct {
	Task     string
	Part     string
	Worktree string
	RunID    int64
}

type HookPendingAttention struct {
	AttentionID    int64     `json:"attention_id"`
	SourceLetterID int64     `json:"source_letter_id"`
	SourceURI      string    `json:"source_uri"`
	Title          string    `json:"title"`
	Excerpt        string    `json:"excerpt"`
	Truncated      bool      `json:"truncated,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
}

type HookBindingItem struct {
	RunID            int64                  `json:"run_id"`
	TaskID           string                 `json:"task_id"`
	TaskKey          string                 `json:"task_key"`
	TaskNumber       int64                  `json:"task_number"`
	Part             string                 `json:"part"`
	Plan             int64                  `json:"plan"`
	Phase            string                 `json:"phase"`
	Verdict          string                 `json:"verdict,omitempty"`
	PartState        string                 `json:"part_state,omitempty"`
	CriticalStatus   string                 `json:"critical_status,omitempty"`
	HoldActive       bool                   `json:"hold_active,omitempty"`
	LeaseFingerprint string                 `json:"lease_fingerprint,omitempty"`
	AllowedPaths     []string               `json:"allowed_paths"`
	Tainted          bool                   `json:"tainted"`
	TaintSource      string                 `json:"taint_source,omitempty"`
	TaintedAt        *time.Time             `json:"tainted_at,omitempty"`
	TaintEndorsedAt  *time.Time             `json:"taint_endorsed_at,omitempty"`
	TaintEndorsedBy  string                 `json:"taint_endorsed_by,omitempty"`
	WorktreePath     string                 `json:"worktree_path"`
	Branch           string                 `json:"branch"`
	BaseSHA          string                 `json:"base_sha"`
	Holder           string                 `json:"holder,omitempty"`
	SessionMode      string                 `json:"session_mode"`
	WaveID           string                 `json:"wave_id,omitempty"`
	ParentRunID      *int64                 `json:"parent_run_id,omitempty"`
	PendingAttention []HookPendingAttention `json:"pending_attention,omitempty"`
}

type HookBindingResponse struct {
	Rev              int64             `json:"rev"`
	Project          string            `json:"project"`
	RepoRoot         string            `json:"repo_root,omitempty"`
	Binding          *HookBindingItem  `json:"binding,omitempty"`
	Bindings         []HookBindingItem `json:"bindings"`
	LeaseFingerprint string            `json:"lease_fingerprint,omitempty"`
	LeaseUnchanged   bool              `json:"lease_unchanged,omitempty"`
	PolicyLease      *HookPolicyLease  `json:"policy_lease,omitempty"`
	PolicyLeaseSig   string            `json:"policy_lease_sig,omitempty"`
	LeaseKeyID       string            `json:"lease_key_id,omitempty"`
}

func hookLeaseKeyID(secret []byte, explicit string) string {
	if id := strings.TrimSpace(explicit); id != "" {
		return id
	}
	return security.PolicyLeaseKeyID(secret)
}

func extractBearerToken(authHeader string) string {
	trimmed := strings.TrimSpace(authHeader)
	const prefix = "Bearer "
	if len(trimmed) < len(prefix) || !strings.EqualFold(trimmed[:len(prefix)], prefix) {
		return ""
	}
	return strings.TrimSpace(trimmed[len(prefix):])
}

func resolveEffectiveHookLeaseConfig(ctx context.Context, explicit HookLeaseConfig, bearerToken string) HookLeaseConfig {
	cfg := explicit
	if ctxCfg, ok := hookLeaseConfigFromContext(ctx); ok && len(ctxCfg.Secret) > 0 {
		cfg = ctxCfg
	}
	if len(cfg.Secret) == 0 {
		if raw := strings.TrimSpace(os.Getenv("VRN_HOOK_LEASE_SECRET")); raw != "" {
			cfg.Secret = []byte(raw)
		} else if tok := strings.TrimSpace(bearerToken); tok != "" {
			cfg.Secret = security.DeriveBearerLeaseSecret(tok)
			if strings.TrimSpace(cfg.KeyID) == "" {
				cfg.KeyID = bearerDerivedLeaseKeyID
			}
		} else if tok := strings.TrimSpace(os.Getenv("VRN_AGENT_TOKEN")); tok != "" {
			cfg.Secret = security.DeriveBearerLeaseSecret(tok)
		}
	}
	if strings.TrimSpace(cfg.KeyID) == "" {
		cfg.KeyID = strings.TrimSpace(os.Getenv("VRN_HOOK_LEASE_KEY_ID"))
	}
	if cfg.TTL <= 0 {
		cfg.TTL = defaultHookPolicyLeaseTTL
	}
	if cfg.TTL > maxHookPolicyLeaseTTL {
		cfg.TTL = maxHookPolicyLeaseTTL
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return cfg
}

// AttachPolicyLease signs and attaches a short-lived PolicyLease to resp when a signing secret
// is configured and resp has an active primary binding.
func AttachPolicyLease(resp *HookBindingResponse, cfg HookLeaseConfig) {
	if resp == nil || resp.Binding == nil || len(cfg.Secret) == 0 {
		return
	}
	ttl := cfg.TTL
	if ttl <= 0 {
		ttl = defaultHookPolicyLeaseTTL
	}
	if ttl > maxHookPolicyLeaseTTL {
		ttl = maxHookPolicyLeaseTTL
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	now := nowFn().UTC()
	b := resp.Binding
	taint := bindingTaintState(*b)
	paths := make([]string, len(b.AllowedPaths))
	copy(paths, b.AllowedPaths)
	phase := effectiveBindingPhase(*b)
	lease := HookPolicyLease{
		RunID:          b.RunID,
		TaskID:         strings.TrimSpace(b.TaskID),
		TaskKey:        b.TaskKey,
		PartKey:        b.Part,
		PlanVersion:    int(b.Plan),
		Phase:          phase,
		CriticalStatus: strings.TrimSpace(b.CriticalStatus),
		HoldActive:     b.HoldActive,
		AllowedPaths:   paths,
		Rev:            resp.Rev,
		TaintBlocked:   taint.IsActiveTaint(),
		IssuedAt:       now.Unix(),
		ExpiresAt:      now.Add(ttl).Unix(),
	}
	if fp, err := lease.ComputeFingerprint(); err == nil {
		lease.LeaseFingerprint = fp
		b.LeaseFingerprint = fp
		resp.LeaseFingerprint = fp
	}
	sig, err := security.SignPolicyLease(lease, cfg.Secret)
	if err != nil {
		return
	}
	resp.PolicyLease = &lease
	resp.PolicyLeaseSig = sig
	resp.LeaseKeyID = hookLeaseKeyID(cfg.Secret, cfg.KeyID)
}

func bindingTaintState(b HookBindingItem) security.TaintState {
	return security.TaintState{
		Tainted: b.Tainted, Source: b.TaintSource, TaintedAt: b.TaintedAt,
		EndorsedAt: b.TaintEndorsedAt, EndorsedBy: b.TaintEndorsedBy,
	}
}

func effectiveBindingPhase(b HookBindingItem) string {
	phase := strings.TrimSpace(b.Phase)
	if phase == "" {
		return hookBindingPhase(b.Verdict, b.PartState, b.CriticalStatus)
	}
	if phase == "implement" && security.IsCriticalGateBlocked(b.CriticalStatus) {
		if b.Verdict != "" && b.Verdict != "approve" {
			return "spec"
		}
		return "review"
	}
	return phase
}

// StructuralLeaseTupleFromBinding builds the canonical StructuralLeaseTuple for a HookBindingItem.
func StructuralLeaseTupleFromBinding(b HookBindingItem, runActive bool) security.StructuralLeaseTuple {
	taskID := strings.TrimSpace(b.TaskID)
	if taskID == "" {
		taskID = strings.TrimSpace(b.TaskKey)
	}
	return security.CanonicalizeStructuralLeaseTuple(security.StructuralLeaseTuple{
		RunID: b.RunID, TaskID: taskID, Part: b.Part, PlanVersion: int(b.Plan),
		Phase: effectiveBindingPhase(b), CriticalStatus: b.CriticalStatus, HoldActive: b.HoldActive,
		AllowedPaths: b.AllowedPaths, TaintBlocked: bindingTaintState(b).IsActiveTaint(), RunActive: runActive,
	})
}

// ComputeBindingLeaseFingerprint computes the SHA-256 structural lease fingerprint for an active binding.
func ComputeBindingLeaseFingerprint(b HookBindingItem) string {
	fp, _ := security.ComputeLeaseFingerprint(StructuralLeaseTupleFromBinding(b, true))
	return fp
}

// PublishPolicyLeaseInvalidation emits an addressed non-private SSE event on structural lease drift.
func PublishPolicyLeaseInvalidation(pub deskkit.EventPublisher, rev int64, task, part string, runID int64, fingerprint, reason string) {
	if pub == nil || runID <= 0 {
		return
	}
	if strings.TrimSpace(reason) == "" {
		reason = LeaseInvalidationReasonStructuralChange
	}
	pub.Publish(deskkit.StreamEvent{
		Rev: rev, Kind: EventKindPolicyLeaseInvalidated, Task: strings.TrimSpace(task),
		Part: strings.TrimSpace(part), Run: runID, LeaseFingerprint: strings.TrimSpace(fingerprint),
		Reason: strings.TrimSpace(reason), Private: false,
	})
}

type trackedRunLease struct {
	task, part, fingerprint string
	tuple                   security.StructuralLeaseTuple
}

// PolicyLeaseInvalidator emits addressed SSE invalidation events only on structural tuple transitions.
type PolicyLeaseInvalidator struct {
	pub  deskkit.EventPublisher
	mu   sync.Mutex
	last map[int64]trackedRunLease
}

func NewPolicyLeaseInvalidator(pub deskkit.EventPublisher) *PolicyLeaseInvalidator {
	return &PolicyLeaseInvalidator{pub: pub, last: map[int64]trackedRunLease{}}
}

func (t *PolicyLeaseInvalidator) ObserveBinding(rev int64, b HookBindingItem) (bool, string) {
	if t == nil || b.RunID <= 0 {
		return false, ""
	}
	tuple := StructuralLeaseTupleFromBinding(b, true)
	fp, err := security.ComputeLeaseFingerprint(tuple)
	if err != nil {
		return false, ""
	}
	task := strings.TrimSpace(b.TaskKey)
	if task == "" {
		task = strings.TrimSpace(b.TaskID)
	}
	next := trackedRunLease{task: task, part: strings.TrimSpace(b.Part), fingerprint: fp, tuple: tuple}
	t.mu.Lock()
	prev, seen := t.last[b.RunID]
	t.last[b.RunID] = next
	t.mu.Unlock()
	if !seen || prev.fingerprint == fp {
		return false, ""
	}
	reason := classifyLeaseTransition(prev.tuple, tuple)
	PublishPolicyLeaseInvalidation(t.pub, rev, task, next.part, b.RunID, fp, reason)
	return true, reason
}

func (t *PolicyLeaseInvalidator) InvalidateRun(rev int64, task, part string, runID int64, tuple security.StructuralLeaseTuple, reason string) string {
	if runID <= 0 {
		return ""
	}
	tuple.RunID = runID
	canon := security.CanonicalizeStructuralLeaseTuple(tuple)
	fp, err := security.ComputeLeaseFingerprint(canon)
	if err != nil {
		return ""
	}
	if t != nil {
		t.mu.Lock()
		if canon.RunActive {
			t.last[runID] = trackedRunLease{task: strings.TrimSpace(task), part: strings.TrimSpace(part), fingerprint: fp, tuple: canon}
		} else {
			delete(t.last, runID)
		}
		t.mu.Unlock()
		PublishPolicyLeaseInvalidation(t.pub, rev, task, part, runID, fp, reason)
	}
	return fp
}

func (t *PolicyLeaseInvalidator) ObserveRunMissing(rev int64, runID int64) bool {
	if t == nil || runID <= 0 {
		return false
	}
	t.mu.Lock()
	prev, seen := t.last[runID]
	if seen {
		delete(t.last, runID)
	}
	t.mu.Unlock()
	if !seen {
		return false
	}
	inactive := prev.tuple
	inactive.RunActive = false
	if fp, err := security.ComputeLeaseFingerprint(inactive); err == nil {
		PublishPolicyLeaseInvalidation(t.pub, rev, prev.task, prev.part, runID, fp, LeaseInvalidationReasonRunInactive)
	}
	return true
}

func classifyLeaseTransition(prev, next security.StructuralLeaseTuple) string {
	switch {
	case prev.RunActive && !next.RunActive:
		return LeaseInvalidationReasonRunInactive
	case !prev.HoldActive && next.HoldActive:
		return LeaseInvalidationReasonHoldActive
	case prev.HoldActive && !next.HoldActive:
		return LeaseInvalidationReasonHoldReleased
	case prev.TaintBlocked != next.TaintBlocked:
		return LeaseInvalidationReasonTaintBlocked
	case prev.CriticalStatus != next.CriticalStatus:
		return LeaseInvalidationReasonCriticalStatus
	case !slices.Equal(prev.AllowedPaths, next.AllowedPaths):
		return LeaseInvalidationReasonAllowedPaths
	case prev.PlanVersion != next.PlanVersion:
		return LeaseInvalidationReasonPlanVersion
	case prev.Phase != next.Phase:
		return LeaseInvalidationReasonPhase
	default:
		return LeaseInvalidationReasonStructuralChange
	}
}

func isCriticalGateBlocked(criticalStatus string) bool {
	return security.IsCriticalGateBlocked(criticalStatus)
}

func hookBindingPhase(verdict, partState, criticalStatus string) string {
	if verdict != "approve" {
		return "spec"
	}
	if partState == "review" || isCriticalGateBlocked(criticalStatus) {
		return "review"
	}
	return "implement"
}

func sameOrChildWorktreePath(base, candidate string) bool {
	if base == "" || candidate == "" {
		return false
	}
	norm := func(p string) string {
		if abs, err := filepath.Abs(p); err == nil {
			p = abs
		}
		if resolved, err := filepath.EvalSymlinks(p); err == nil {
			p = resolved
		}
		return filepath.Clean(p)
	}
	b := norm(base)
	c := norm(candidate)
	if b == c {
		return true
	}
	return strings.HasPrefix(c, b+string(filepath.Separator))
}

// ReadHookBindings queries only desk_meta.rev, active work_run rows, and task/part allowed_paths
// directly from Postgres without loading letters, OpenSpec JSONB blobs, or invoking Git subprocesses.
func ReadHookBindings(ctx context.Context, q *dbgen.Queries, project, repoRoot string, filter HookBindingFilter) (HookBindingResponse, error) {
	qCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	rev, err := q.GetDeskRev(qCtx)
	if err != nil {
		return HookBindingResponse{}, err
	}

	rows, err := q.HookListActiveBindings(qCtx, dbgen.HookListActiveBindingsParams{
		RunID:      filter.RunID,
		Part:       filter.Part,
		TaskFilter: filter.Task,
	})
	if err != nil {
		return HookBindingResponse{}, err
	}

	bindings := make([]HookBindingItem, 0, len(rows))
	for _, row := range rows {
		paths, err := deskkit.DecodeRunPaths(row.AllowedPaths)
		if err != nil {
			return HookBindingResponse{}, err
		}
		if filter.Worktree != "" && !sameOrChildWorktreePath(row.Root, filter.Worktree) {
			continue
		}
		taskNum := int64(deskkit.RunTaskNumber(row.Number))
		if paths == nil {
			paths = []string{}
		}
		item := HookBindingItem{
			RunID:           row.ID,
			TaskID:          row.TaskID,
			TaskKey:         fmt.Sprintf("VRN-%d", taskNum),
			TaskNumber:      taskNum,
			Part:            row.Part,
			Plan:            int64(row.PlanRev),
			Phase:           hookBindingPhase(row.Verdict, row.PartState, row.CriticalStatus),
			Verdict:         row.Verdict,
			PartState:       row.PartState,
			CriticalStatus:  row.CriticalStatus,
			HoldActive:      row.HoldActive,
			AllowedPaths:    paths,
			Tainted:         row.Tainted,
			TaintSource:     row.TaintSource,
			TaintedAt:       row.TaintedAt,
			TaintEndorsedAt: row.TaintEndorsedAt,
			TaintEndorsedBy: row.TaintEndorsedBy,
			WorktreePath:    row.Root,
			Branch:          row.Branch,
			BaseSHA:         row.BaseSha,
			Holder:          row.Holder,
			SessionMode:     row.SessionMode,
			WaveID:          row.WaveID,
			ParentRunID:     row.ParentRunID,
		}
		item.LeaseFingerprint = ComputeBindingLeaseFingerprint(item)
		bindings = append(bindings, item)
	}

	if len(bindings) > 0 {
		if err := attachPendingAttention(qCtx, q, bindings); err != nil {
			return HookBindingResponse{}, err
		}
	}

	resp := HookBindingResponse{
		Rev:      rev,
		Project:  project,
		RepoRoot: repoRoot,
		Bindings: bindings,
	}
	if len(bindings) > 0 {
		first := bindings[0]
		resp.Binding = &first
		resp.LeaseFingerprint = first.LeaseFingerprint
	}
	return resp, nil
}

func attachPendingAttention(ctx context.Context, q *dbgen.Queries, bindings []HookBindingItem) error {
	runIDs := make([]int64, 0, len(bindings))
	for _, b := range bindings {
		runIDs = append(runIDs, b.RunID)
	}
	rows, err := q.HookListPendingAttentionByRuns(ctx, runIDs)
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		return nil
	}
	byRun := make(map[int64][]HookPendingAttention)
	for _, row := range rows {
		if len(byRun[row.AssignedRunID]) >= maxPendingAttentionPerRun {
			continue
		}
		title, titleCut, err := sanitizeAttentionField(ctx, row.Title, maxPendingAttentionTitleRunes, true)
		if err != nil {
			return err
		}
		excerpt, bodyCut, err := sanitizeAttentionField(ctx, row.Body, maxPendingAttentionExcerptRunes, false)
		if err != nil {
			return err
		}
		byRun[row.AssignedRunID] = append(byRun[row.AssignedRunID], HookPendingAttention{
			AttentionID:    row.ID,
			SourceLetterID: row.SourceLetterID,
			SourceURI:      fmt.Sprintf("vernier://self/this/-/letters/%d", row.SourceLetterID),
			Title:          title,
			Excerpt:        excerpt,
			Truncated:      row.Truncated || titleCut || bodyCut,
			CreatedAt:      row.CreatedAt,
		})
	}
	for i := range bindings {
		if items := byRun[bindings[i].RunID]; len(items) > 0 {
			bindings[i].PendingAttention = items
		}
	}
	return nil
}

func sanitizeAttentionField(ctx context.Context, raw string, maxRunes int, singleLine bool) (string, bool, error) {
	cleaned, _ := security.StripIngressUnicode(raw)
	redacted, _, err := security.Redact(ctx, cleaned)
	if err != nil {
		return "", false, err
	}
	redacted = strings.ReplaceAll(redacted, "\r\n", "\n")
	redacted = strings.ReplaceAll(redacted, "\r", "\n")
	if singleLine {
		redacted = strings.Join(strings.Fields(redacted), " ")
	} else {
		redacted = strings.TrimSpace(redacted)
	}
	if utf8.RuneCountInString(redacted) <= maxRunes {
		return redacted, false, nil
	}
	return truncateRunes(redacted, maxRunes), true, nil
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	count := 0
	for idx := range s {
		if count == maxRunes {
			return strings.TrimRight(s[:idx], " \t\n") + "…"
		}
		count++
	}
	return s
}
