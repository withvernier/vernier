package coordinator

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	MaxChiefTurnPacketBytes, MaxChiefCompactionBytes, MaxChiefOperatorInstructionBytes = 16 * 1024, 2048, 8192
	MaxChiefCardsPerTurn, MaxChiefCardTitleBytes                                       = 16, 200
	MaxChiefCardSummaryBytes, MaxChiefFoilBytes                                        = 1024, 1024
	DefaultChiefTurnTimeout, DefaultChiefDeepAnalysisTimeout                           = 90 * time.Second, 2 * time.Minute
	DefaultChiefResumeFirstEventTimeout                                                = 35 * time.Second
	DefaultChiefMaxTurns, DefaultChiefMaxTokens                                        = 20, int64(200000)
	DefaultChiefContextCompactPct                                                      = 80
	ChiefRoleEnvKey, ChiefRoleValue, ChiefEphemeralEnv                                 = "VRN_COORDINATOR_ROLE", "chief", "VRN_CHIEF_EPHEMERAL"
	CardKindDispatchBatch, CardKindPlanProposal                                        = "dispatch_batch", "plan_proposal"
	CardKindTriageIntake, CardKindUnblockConflict                                      = "triage_intake", "unblock_conflict"
	CardKindRecoveryAction, CardKindEscalationL3                                       = "recovery_action", "escalation_l3"
	CardStatusPending, CardStatusAccepted, CardStatusRejected                          = "pending", "accepted", "rejected"
	CardStatusEdited, CardStatusExpired                                                = "edited", "expired"
	SessionStatusActive, SessionStatusCompacted                                        = "active", "compacted"
	SessionStatusFailed                                                                = "failed"
	TurnStatusCompleted, TurnStatusFailed                                              = "completed", "failed"
	TurnStatusTimedOut, TurnStatusCancelled                                            = "timed_out", "cancelled"
)

var (
	validRiskLevels    = map[string]bool{RiskLow: true, RiskMedium: true, RiskHigh: true}
	llmConfidencePctRe = regexp.MustCompile(`(?i)(?:\b(?:llm\s+)?confidence\s*[:=]?\s*\d{1,3}(?:\.\d+)?\s*%|\b\d{1,3}(?:\.\d+)?\s*%\s*(?:llm\s+)?confidence\b|уверенност[ьи]\s*(?:llm|модели)?\s*[:=]?\s*\d{1,3}(?:\.\d+)?\s*%|\d{1,3}(?:\.\d+)?\s*%\s*уверенност[ьи]|"confidence"\s*:\s*0?\.\d+)`)
)

type ChiefSchedulePart struct {
	TaskKey     string   `json:"task_key"`
	PartKey     string   `json:"part_key"`
	Title       string   `json:"title,omitempty"`
	Repo        string   `json:"repo,omitempty"`
	PlanVersion int64    `json:"plan_version,omitempty"`
	Priority    int      `json:"priority,omitempty"`
	DispatchID  int64    `json:"dispatch_id,omitempty"`
	Paths       []string `json:"paths,omitempty"`
}
type ChiefWaitingPart struct {
	TaskKey string `json:"task_key"`
	PartKey string `json:"part_key,omitempty"`
	Reason  string `json:"reason"`
}
type ChiefActiveRun struct {
	DispatchID int64  `json:"dispatch_id,omitempty"`
	WorkRunID  int64  `json:"work_run_id,omitempty"`
	TaskKey    string `json:"task_key"`
	PartKey    string `json:"part_key,omitempty"`
	Holder     string `json:"holder,omitempty"`
	Status     string `json:"status"`
	Branch     string `json:"branch,omitempty"`
}
type ChiefScheduleProjection struct {
	Compatible []ChiefSchedulePart `json:"compatible"`
	Waiting    []ChiefWaitingPart  `json:"waiting"`
	Active     []ChiefActiveRun    `json:"active"`
}
type ChiefOpenCard struct {
	ID              int64  `json:"id"`
	Kind            string `json:"kind"`
	Priority        int    `json:"priority"`
	RiskLevel       string `json:"risk_level"`
	DedupeKey       string `json:"dedupe_key"`
	StateDigest     string `json:"state_digest"`
	TaskKey         string `json:"task_key,omitempty"`
	PartKey         string `json:"part_key,omitempty"`
	Title           string `json:"title"`
	Confidentiality string `json:"-"`
}
type ChiefSafetyState struct {
	Mode            string   `json:"mode"`
	ControlLevel    string   `json:"control_level,omitempty"`
	PausedByBreaker bool     `json:"paused_by_breaker"`
	BreakerState    string   `json:"breaker_state,omitempty"`
	PauseReason     string   `json:"pause_reason,omitempty"`
	DiskFreeMB      int64    `json:"disk_free_mb,omitempty"`
	DiskLow         bool     `json:"disk_low,omitempty"`
	ActiveTaints    []string `json:"active_taints,omitempty"`
	WaveUsed        int      `json:"wave_used"`
	WaveBudget      int      `json:"wave_budget"`
	MaxParallel     int      `json:"max_parallel"`
}

// ChiefIntentDriftAdvisory contains only structured historical evidence for a
// pending plan request or a public intake job linked to a current plan.
type ChiefIntentDriftAdvisory struct {
	TaskKey           string   `json:"task_key"`
	PlanVersion       int      `json:"plan_version"`
	RequestID         int64    `json:"request_id,omitempty"`
	IntakeJobID       int64    `json:"intake_job_id,omitempty"`
	Code              string   `json:"code"`
	Part              string   `json:"part"`
	Path              string   `json:"path,omitempty"`
	Components        []string `json:"components,omitempty"`
	Candidates        []string `json:"candidates,omitempty"`
	Factors           []string `json:"factors,omitempty"`
	Score             int      `json:"score"`
	SampleTasks       int      `json:"sample_tasks"`
	AffectedTasks     int      `json:"affected_tasks"`
	TotalSamples      int      `json:"total_samples"`
	RevisionTasks     int      `json:"revision_tasks,omitempty"`
	ResultReworkTasks int      `json:"result_rework_tasks,omitempty"`
	EvalFailureTasks  int      `json:"eval_failure_tasks,omitempty"`
	EvalFailureTotal  int      `json:"eval_failure_total,omitempty"`
	FrictionTasks     int      `json:"friction_tasks,omitempty"`
}

// CoordinatorTurnPacket is the bounded (<= 16 KiB) ephemeral context sent to Chief Coordinator.
// Raw untrusted bodies and private records are structurally excluded.
type CoordinatorTurnPacket struct {
	Batch            CoalescedBatch             `json:"batch"`
	Schedule         ChiefScheduleProjection    `json:"schedule"`
	FailedDispatches []ChiefFailedDispatch      `json:"failed_dispatches,omitempty"`
	OpenCards        []ChiefOpenCard            `json:"open_cards"`
	PendingDecisions []ChiefPendingDecision     `json:"pending_decisions,omitempty"`
	TaskAttention    []ChiefTaskAttention       `json:"task_attention,omitempty"`
	IntakeBriefs     []IntakeBrief              `json:"intake_briefs,omitempty"`
	Journal          []ChiefJournalContext      `json:"journal,omitempty"`
	Friction         []ChiefFrictionGroup       `json:"friction,omitempty"`
	IntentDrift      []ChiefIntentDriftAdvisory `json:"intent_drift_advisories,omitempty"`
	PinnedBrief      string                     `json:"pinned_brief,omitempty"`
	Languages        *ChiefLanguagePolicy       `json:"languages,omitempty"`
	RecentFastChat   []ChiefFastChatTurn        `json:"recent_fast_chat,omitempty"`
	Safety           ChiefSafetyState           `json:"safety"`
	SessionHandoff   string                     `json:"session_handoff,omitempty"`
	Instruction      string                     `json:"instruction,omitempty"`
	Ephemeral        bool                       `json:"ephemeral,omitempty"`
	Trimmed          bool                       `json:"trimmed,omitempty"`
}
type ChiefPacketInput struct {
	Batch                       CoalescedBatch
	Schedule                    ChiefScheduleProjection
	FailedDispatches            []ChiefFailedDispatch
	OpenCards                   []ChiefOpenCard
	PendingDecisions            []ChiefPendingDecision
	TaskAttention               []ChiefTaskAttention
	IntakeBriefs                []IntakeBrief
	Journal                     []ChiefJournalContext
	Friction                    []ChiefFrictionGroup
	IntentDrift                 []ChiefIntentDriftAdvisory
	PinnedBrief                 string
	Languages                   *ChiefLanguagePolicy
	RecentFastChat              []ChiefFastChatTurn
	Safety                      ChiefSafetyState
	SessionHandoff, Instruction string
	EphemeralIntake             bool
	MaxBytes                    int
}
type ActionCardDraft struct {
	Kind             string          `json:"kind"`
	Priority         int             `json:"priority"`
	RiskLevel        string          `json:"risk_level"`
	DedupeKey        string          `json:"dedupe_key"`
	StateDigest      string          `json:"state_digest,omitempty"`
	TaskKey          string          `json:"task_key,omitempty"`
	PartKey          string          `json:"part_key,omitempty"`
	Title            string          `json:"title"`
	Summary          string          `json:"summary,omitempty"`
	Rationale        []string        `json:"rationale"`
	ProposedAction   json.RawMessage `json:"proposed_action,omitempty"`
	Foil             string          `json:"foil,omitempty"`
	ExpiresInSeconds int             `json:"expires_in_seconds,omitempty"`
}
type ChiefTurnOutput struct {
	TurnSummary string            `json:"turn_summary"`
	Silent      bool              `json:"silent,omitempty"`
	ActionCards []ActionCardDraft `json:"action_cards"`
	JournalNote *ChiefJournalNote `json:"journal_note,omitempty"`
}
type ChiefExecRequest struct {
	ProfileID, WorkDir, Prompt, ResumeSessionID, Port string
	Profile                                           RunnerProfile
	Ephemeral                                         bool
	Timeout                                           time.Duration
	LookupEnv                                         func(string) (string, bool)
	OnEvent                                           func(ParsedEvent)
}
type ChiefExecResult struct {
	Output, RawOutput, SessionID string
	Usage                        TokenUsage
	Ledger                       RunLedgerSnapshot
	ExitCode                     int
	TimedOut, ResumeFailed       bool
}

// ChiefRotState captures Chief-specific session health and Context Rot indicators.
type ChiefRotState struct {
	ConsecutiveParseErrors int
	RejectedCards          int
	TotalCards             int
	DeniedActions          int
	IdenticalToolLoops     int
	StepInputTokens        int64
	ContextWindowTokens    int64
}
type ChiefExecutor interface {
	ExecuteTurn(ctx context.Context, req ChiefExecRequest) (ChiefExecResult, error)
}
type ChiefCLIExecutor struct {
	StopGrace               time.Duration
	ResumeFirstEventTimeout time.Duration
	LookupEnv               func(string) (string, bool)
}

func ValidCardKind(kind string) bool {
	return cardKindAllowed(strings.ToLower(strings.TrimSpace(kind)), false)
}

// ChiefTurnTimeout selects 2m for interactive/deep-analysis operator turns vs 90s for background SSE batches.
func ChiefTurnTimeout(batch CoalescedBatch, instruction string) time.Duration {
	return (CoordinatorConfig{}).ChiefTurnTimeout(batch, instruction)
}

func (cfg CoordinatorConfig) ChiefTurnTimeout(batch CoalescedBatch, instruction string) time.Duration {
	if batch.HasOperatorMsg || strings.TrimSpace(instruction) != "" || slices.Contains(batch.TriggerKinds, "operator_message") {
		return cfg.ChiefDeepExecutionTimeout()
	}
	return cfg.ChiefExecutionTimeout()
}
func ExtractVerifiableRefs(lines []string) []string {
	return ExtractVerifiableRefsWithPrefix(lines, "")
}

func ExtractVerifiableRefsWithPrefix(lines []string, taskPrefix string) (out []string) {
	re := verifiableRefRegexp(taskPrefix)
	for _, s := range lines {
		out = append(out, re.FindAllString(s, -1)...)
	}
	return out
}

// ValidateActionCard validates an ActionCardDraft against ADR-0021 and ADR-0012 invariants.
func ValidateActionCard(card ActionCardDraft, defaultStateDigest string) (ActionCardDraft, error) {
	return ValidateActionCardWithPrefix(card, defaultStateDigest, "")
}

// ValidateActionCardWithPrefix validates an ActionCardDraft using taskPrefix for verifiable task refs (defaulting to VRN).
func ValidateActionCardWithPrefix(card ActionCardDraft, defaultStateDigest, taskPrefix string) (ActionCardDraft, error) {
	card.Kind = strings.ToLower(strings.TrimSpace(card.Kind))
	if !ValidCardKind(card.Kind) {
		return ActionCardDraft{}, fmt.Errorf("недопустимый тип карточки %q", card.Kind)
	}
	if card.Priority < int(PriorityP0) || card.Priority > int(PriorityP3) {
		return ActionCardDraft{}, fmt.Errorf("приоритет карточки %d вне диапазона 0..3", card.Priority)
	}
	card.RiskLevel = cmpOr(strings.ToLower(strings.TrimSpace(card.RiskLevel)), RiskMedium)
	if !validRiskLevels[card.RiskLevel] {
		return ActionCardDraft{}, fmt.Errorf("недопустимый risk_level %q", card.RiskLevel)
	}
	card.DedupeKey = strings.TrimSpace(card.DedupeKey)
	card.StateDigest = cmpOr(strings.TrimSpace(card.StateDigest), strings.TrimSpace(defaultStateDigest))
	card.TaskKey, card.PartKey, card.Title = strings.TrimSpace(card.TaskKey), strings.TrimSpace(card.PartKey), strings.TrimSpace(card.Title)
	if card.DedupeKey == "" || card.StateDigest == "" || card.Title == "" || len(card.Title) > MaxChiefCardTitleBytes {
		return ActionCardDraft{}, errors.New("dedupe_key, state_digest и валидный title обязательны для Action Card")
	}
	card.Summary = truncateUTF8Bytes(strings.TrimSpace(card.Summary), MaxChiefCardSummaryBytes)
	card.Foil = truncateUTF8Bytes(strings.TrimSpace(card.Foil), MaxChiefFoilBytes)

	cleanRationale := make([]string, 0, len(card.Rationale))
	for _, r := range card.Rationale {
		if s := strings.TrimSpace(r); s != "" {
			cleanRationale = append(cleanRationale, s)
		}
	}
	card.Rationale = cleanRationale
	if len(bytes.TrimSpace(card.ProposedAction)) == 0 {
		card.ProposedAction = json.RawMessage(`{}`)
	} else {
		var obj map[string]any
		if err := json.Unmarshal(card.ProposedAction, &obj); err != nil || obj == nil {
			return ActionCardDraft{}, errors.New("proposed_action должен быть валидным JSON-объектом")
		}
	}
	corpus := strings.Join(append([]string{card.Title, card.Summary, card.Foil, string(card.ProposedAction)}, card.Rationale...), "\n")
	if llmConfidencePctRe.MatchString(corpus) {
		return ActionCardDraft{}, errors.New("карточка содержит запрещённые проценты уверенности LLM")
	}
	if card.RiskLevel == RiskHigh || IsEscalationA3Kind(card.Kind) {
		if card.Foil == "" {
			return ActionCardDraft{}, errors.New("для high-риска и escalation_a3 обязателен непустой foil")
		}
		if !slices.ContainsFunc(card.Rationale, verifiableRefRegexp(taskPrefix).MatchString) {
			return ActionCardDraft{}, errors.New("для high-риска и escalation_a3 требуется минимум одна проверяемая ссылка в rationale")
		}
	}
	if card.Kind == CardKindGateDecision {
		if err := validateGateDecisionPayload(card.ProposedAction); err != nil {
			return ActionCardDraft{}, err
		}
	}
	return card, nil
}
func ShouldCompactSession(turnCount, maxTurns int, tokensIn, tokensOut, maxTokens int64) (bool, string) {
	if maxTurns <= 0 {
		maxTurns = DefaultChiefMaxTurns
	}
	if turnCount >= maxTurns {
		return true, fmt.Sprintf("достигнут лимит ходов сессии (%d/%d)", turnCount, maxTurns)
	}
	if maxTokens > 0 && tokensIn+tokensOut >= maxTokens {
		return true, fmt.Sprintf("достигнут бюджет токенов сессии (%d/%d)", tokensIn+tokensOut, maxTokens)
	}
	return false, ""
}

// ShouldCompactSessionWithRot combines turn limits, real context-window occupancy
// (StepInputTokens/ContextWindowTokens, falling back to cumulative tokensUsed only
// when per-step telemetry is unavailable), and deterministic Chief Context Rot checks.
func ShouldCompactSessionWithRot(turnCount, maxTurns, tokensUsed, maxTokens int, rot ChiefRotState) (compact bool, reason string) {
	if maxTurns <= 0 {
		maxTurns = DefaultChiefMaxTurns
	}
	if turnCount >= maxTurns {
		return true, fmt.Sprintf("достигнут лимит ходов сессии (%d/%d)", turnCount, maxTurns)
	}
	if rot.StepInputTokens > 0 {
		window := rot.ContextWindowTokens
		if window <= 0 {
			window = int64(maxTokens)
		}
		if pct := contextPct(rot.StepInputTokens, window); pct >= DefaultChiefContextCompactPct {
			return true, fmt.Sprintf("давление контекстного окна Chief (%d%%, %d/%d)", pct, rot.StepInputTokens, window)
		}
	} else if ok, r := ShouldCompactSession(turnCount, maxTurns, int64(tokensUsed), 0, int64(maxTokens)); ok {
		return true, r
	}
	if rot.ConsecutiveParseErrors >= 2 {
		return true, fmt.Sprintf("последовательные ошибки разбора ответа Chief (%d)", rot.ConsecutiveParseErrors)
	}
	if rot.TotalCards >= 3 && rot.RejectedCards*2 >= rot.TotalCards {
		return true, fmt.Sprintf("высокая доля отклонённых карточек Chief (%d/%d)", rot.RejectedCards, rot.TotalCards)
	}
	if rot.DeniedActions >= 5 {
		return true, fmt.Sprintf("повторяющиеся отказы политики инструментов (%d)", rot.DeniedActions)
	}
	if rot.IdenticalToolLoops >= 5 {
		return true, fmt.Sprintf("цикл повторяющихся вызовов инструмента (%d)", rot.IdenticalToolLoops)
	}
	return false, ""
}

// PrepareChiefProfile adjusts a RunnerProfile for Chief turns, enabling partial streaming on claude
// and disabling session persistence for ephemeral one-shot synthesis turns.
func PrepareChiefProfile(profile RunnerProfile, ephemeral bool) RunnerProfile {
	out := profile
	out.Args = slices.Clone(profile.Args)
	isClaude := strings.TrimSuffix(strings.ToLower(filepath.Base(strings.TrimSpace(out.Binary))), ".exe") == "claude"
	if isClaude {
		if ephemeral && !slices.Contains(out.Args, "--no-session-persistence") {
			out.Args = append(out.Args, "--no-session-persistence")
		}
		if hasArgPair(out.Args, "--output-format", "stream-json") && !slices.Contains(out.Args, "--include-partial-messages") {
			out.Args = append(out.Args, "--include-partial-messages")
		}
	}
	return out
}

func hasArgPair(args []string, flag, value string) bool {
	prefix := flag + "="
	for i, arg := range args {
		if arg == flag && i+1 < len(args) && args[i+1] == value {
			return true
		}
		if strings.HasPrefix(arg, prefix) && strings.TrimPrefix(arg, prefix) == value {
			return true
		}
	}
	return false
}

// ExecuteTurn launches one bounded Chief CLI turn via StartProcess with Per-Turn CLI Resume.
// Ephemeral turns never pass ResumeSessionID and never mutate main session state.
func (e ChiefCLIExecutor) ExecuteTurn(ctx context.Context, req ChiefExecRequest) (ChiefExecResult, error) {
	timeout := req.Timeout
	if timeout <= 0 {
		timeout = DefaultChiefTurnTimeout
	}
	if ctx == nil {
		ctx = context.Background()
	}
	timeoutCtx, cancelTimeout := context.WithTimeout(ctx, timeout)
	defer cancelTimeout()
	runCtx, cancelRun := context.WithCancel(timeoutCtx)
	defer cancelRun()
	profile, resumeID := PrepareChiefProfile(req.Profile, req.Ephemeral), strings.TrimSpace(req.ResumeSessionID)
	extraEnv := map[string]string{"VRN_AGENT_MODE": "1", ChiefRoleEnvKey: ChiefRoleValue}
	if port := strings.TrimSpace(req.Port); port != "" {
		extraEnv["VRN_PORT"] = port
	}
	if req.Ephemeral {
		resumeID, extraEnv[ChiefEphemeralEnv] = "", "1"
	}
	if req.LookupEnv == nil {
		req.LookupEnv = e.LookupEnv
	}
	var (
		mu                  sync.Mutex
		sawFirstEvent       atomic.Bool
		resumeWatchdogFired atomic.Bool
		watchdogTimer       *time.Timer
		firstEventTimeout   time.Duration
	)
	stopWatchdog := func() {
		mu.Lock()
		if watchdogTimer != nil {
			watchdogTimer.Stop()
		}
		mu.Unlock()
	}
	response := newResponseAccumulator(profile.Parser, true)
	var capturedSession string
	usageAcc := NewUsageAccumulator(profile.Parser)
	ledgerAcc := NewRunLedgerAccumulator(RunLedgerOptions{Parser: profile.Parser, WorktreeDir: req.WorkDir})
	mp, err := StartProcess(runCtx, StartProcessOptions{
		Profile: profile, WorkDir: req.WorkDir, Prompt: req.Prompt, ResumeSessionID: resumeID,
		ExtraEnv: extraEnv, LookupEnv: req.LookupEnv, StopGrace: e.StopGrace,
		SkipHostCLISemaphore: true,
		OnEvent: func(ev ParsedEvent) {
			if ev.Stream != StreamStderr && sawFirstEvent.CompareAndSwap(false, true) {
				stopWatchdog()
			}
			mu.Lock()
			if sid := strings.TrimSpace(ev.SessionID); sid != "" && !req.Ephemeral {
				capturedSession = sid
			}
			usageAcc.Observe(ev)
			ledgerAcc.Observe(ev)
			response.observe(ev)
			mu.Unlock()
			if req.OnEvent != nil {
				req.OnEvent(ev)
			}
		},
	})
	if err != nil {
		return ChiefExecResult{ResumeFailed: resumeID != "" && !errors.Is(ctx.Err(), context.Canceled)}, err
	}
	if resumeID != "" && !sawFirstEvent.Load() {
		firstEventTimeout = e.ResumeFirstEventTimeout
		if firstEventTimeout <= 0 {
			firstEventTimeout = DefaultChiefResumeFirstEventTimeout
		}
		mu.Lock()
		if !sawFirstEvent.Load() {
			watchdogTimer = time.AfterFunc(firstEventTimeout, func() {
				if sawFirstEvent.CompareAndSwap(false, true) {
					resumeWatchdogFired.Store(true)
					cancelRun()
				}
			})
		}
		mu.Unlock()
		defer stopWatchdog()
	}
	res := waitChiefProcess(runCtx, mp, e.StopGrace)
	stopWatchdog()
	cancelled := errors.Is(ctx.Err(), context.Canceled)
	timedOut := errors.Is(timeoutCtx.Err(), context.DeadlineExceeded)
	watchdogTriggered := resumeWatchdogFired.Load() && !cancelled && !timedOut
	mu.Lock()
	outText, responseErr := response.result()
	out := ChiefExecResult{
		Output: outText, RawOutput: response.raw(), SessionID: capturedSession,
		Usage: usageAcc.TokenUsage(), Ledger: ledgerAcc.Snapshot(), ExitCode: res.ExitCode,
		TimedOut:     timedOut,
		ResumeFailed: resumeID != "" && !cancelled && (watchdogTriggered || (!timedOut && (res.Err != nil || res.ExitCode != 0))),
	}
	mu.Unlock()
	if watchdogTriggered {
		return out, fmt.Errorf("chief --resume stalled: no first event within %s", firstEventTimeout)
	}
	if timedOut {
		return out, fmt.Errorf("chief turn timed out after %s", timeout)
	}
	if cancelled {
		return out, fmt.Errorf("chief turn cancelled: %w", context.Canceled)
	}
	if res.Err != nil || res.ExitCode != 0 {
		return out, fmt.Errorf("chief turn failed (exit=%d): %v", res.ExitCode, res.Err)
	}
	return out, responseErr
}

const (
	defaultChiefStopGrace     = 2 * time.Second
	chiefProcessDrainFallback = 3 * time.Second
)

// ContextMutex is a zero-value-safe, context-aware single-slot semaphore
// compatible with sync.Mutex callers (Lock, Unlock, TryLock) plus LockContext.
type ContextMutex struct {
	once sync.Once
	ch   chan struct{}
}

func (m *ContextMutex) sem() chan struct{} {
	m.once.Do(func() { m.ch = make(chan struct{}, 1) })
	return m.ch
}

func (m *ContextMutex) Lock() { m.sem() <- struct{}{} }

func (m *ContextMutex) Unlock() {
	select {
	case <-m.sem():
	default:
		panic("coordinator: unlock of unlocked ContextMutex")
	}
}

func (m *ContextMutex) TryLock() bool {
	select {
	case m.sem() <- struct{}{}:
		return true
	default:
		return false
	}
}

func (m *ContextMutex) LockContext(ctx context.Context) error {
	if ctx == nil {
		m.Lock()
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case m.sem() <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// waitChiefProcess waits for mp to finish, or on runCtx cancellation/timeout terminates
// the entire child process group (-pgid) and drains mp.Done with a bounded fallback so
// leaked grandchild stdout/stderr pipes cannot deadlock Chief turns.
func waitChiefProcess(runCtx context.Context, mp *ManagedProcess, stopGrace time.Duration) RunResult {
	select {
	case <-mp.Done():
		return mp.Wait()
	case <-runCtx.Done():
		grace := stopGrace
		if grace <= 0 {
			grace = defaultChiefStopGrace
		}
		stopCtx, cancelStop := context.WithTimeout(context.Background(), grace+2*time.Second)
		defer cancelStop()
		_ = mp.Stop(stopCtx, grace)
		select {
		case <-mp.Done():
			return mp.Wait()
		default:
		}
		waitTimer := time.NewTimer(chiefProcessDrainFallback)
		defer waitTimer.Stop()
		select {
		case <-mp.Done():
			return mp.Wait()
		case <-waitTimer.C:
			return RunResult{ExitCode: -1, Err: runCtx.Err(), TimedOut: errors.Is(runCtx.Err(), context.DeadlineExceeded)}
		}
	}
}
