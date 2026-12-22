package coordination

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"vernier/internal/coordinator"
	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/transaction"
	"vernier/internal/security"
)

const (
	// ReasonTaintedRunChronicleBlocked is returned fail-closed when IFC taint blocks agent chronicle writes.
	ReasonTaintedRunChronicleBlocked = "tainted_run_chronicle_blocked"
	exitInterviewDefaultTimeout      = 45 * time.Second
)

// ExitInterviewRequest configures an operator-triggered or automated Guided Exit Interview for a run.
type ExitInterviewRequest struct {
	Force          bool                           `json:"force,omitempty"`
	DryRun         bool                           `json:"dry_run,omitempty"`
	ReviewReturned bool                           `json:"review_returned,omitempty"`
	Episode        *coordinator.EpisodeTrace      `json:"episode,omitempty"`
	Ledger         *coordinator.RunLedgerSnapshot `json:"ledger,omitempty"`
}

// ExitInterviewResponse reports trigger eligibility, prompt payload, and optional persisted chronicle entry.
type ExitInterviewResponse struct {
	RunID              int64                     `json:"run_id"`
	TaskKey            string                    `json:"task_key"`
	PartKey            string                    `json:"part_key"`
	Triggered          bool                      `json:"triggered"`
	Reason             string                    `json:"reason"`
	Tainted            bool                      `json:"tainted"`
	BlockedReason      string                    `json:"blocked_reason,omitempty"`
	CLISessionID       string                    `json:"cli_session_id,omitempty"`
	Prompt             string                    `json:"prompt,omitempty"`
	TurningPointsCount int                       `json:"turning_points_count"`
	Executed           bool                      `json:"executed"`
	Entry              *coord.ChronicleEntryView `json:"entry,omitempty"`
}

// ShouldTriggerExitInterview returns true only when friction or pivot signals warrant an exit interview.
func ShouldTriggerExitInterview(ledger coordinator.RunLedgerSnapshot, episode coordinator.EpisodeTrace, reviewReturned bool) (bool, string) {
	var reasons []string
	if len(episode.AbandonedEdits) > 0 {
		reasons = append(reasons, "abandoned_edits")
	}
	if episodeHasFocusShift(episode) {
		reasons = append(reasons, "focus_shift")
	}
	if ledger.EditFailLoops > 0 {
		reasons = append(reasons, "edit_fail_loops")
	}
	if reviewReturned {
		reasons = append(reasons, "review_returned")
	}
	if len(reasons) == 0 {
		return false, "clean_run"
	}
	return true, strings.Join(reasons, ",")
}

func episodeHasFocusShift(ep coordinator.EpisodeTrace) bool {
	for _, arc := range ep.TestArcs {
		if arc.PivotKind == coordinator.PivotFocusShift {
			return true
		}
	}
	for _, tp := range ep.TurningPoints {
		if tp.Kind == coordinator.TPPivot && tp.Subtype == coordinator.PivotFocusShift {
			return true
		}
	}
	return false
}

// BuildExitInterviewPrompt formats the bounded read-only 3-question exit interview prompt anchored on EpisodeTrace.
func BuildExitInterviewPrompt(taskKey, partKey string, runID int64, episode coordinator.EpisodeTrace, reason string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Guided Exit Interview (Read-Only) — %s %s (run #%d)\n\n", strings.TrimSpace(taskKey), strings.TrimSpace(partKey), runID)
	fmt.Fprintf(&b, "Триггер: %s.\n", strings.TrimSpace(reason))
	b.WriteString("Режим: строго read-only (не редактируй файлы, не запускай изменяющие команды).\n")
	fmt.Fprintf(&b, "Ограничения: ответ <= %d байт, без императивов («никогда/всегда/запрещено») без ссылки на ADR-NNNN/INV-NNN, без процентов уверенности LLM.\n\n", coord.MaxChronicleBodyBytes)
	writeExitInterviewAnchors(&b, episode)
	b.WriteString("## 3 вопроса\n")
	b.WriteString("1. Какие альтернативы ты мысленно или на практике отбросил (со ссылкой на якоря TP* / отброшенные правки) и почему?\n")
	b.WriteString("2. Какие скрытые доменные инварианты, хрупкие допущения или неочевидные ограничения кода/тестов обнаружились, которых не видно напрямую из git diff?\n")
	b.WriteString("3. Какие остаточные риски или граничные случаи стоит проверить следующему агенту при работе с этими файлами?\n")
	return b.String()
}

func writeExitInterviewAnchors(b *strings.Builder, episode coordinator.EpisodeTrace) {
	if len(episode.TurningPoints) == 0 && len(episode.AbandonedEdits) == 0 && len(episode.TestArcs) == 0 {
		return
	}
	b.WriteString("## Якоря EpisodeTrace\n")
	for i, tp := range episode.TurningPoints {
		if i >= 8 {
			break
		}
		fmt.Fprintf(b, "- %s [%s", tp.ID, tp.Kind)
		if tp.Subtype != "" {
			fmt.Fprintf(b, "/%s", tp.Subtype)
		}
		b.WriteString("]")
		if len(tp.Paths) > 0 {
			fmt.Fprintf(b, " paths=%s", strings.Join(tp.Paths, ","))
		}
		if tp.Summary != "" {
			fmt.Fprintf(b, ": %s", tp.Summary)
		}
		b.WriteByte('\n')
	}
	for i, ab := range episode.AbandonedEdits {
		if i >= 5 {
			break
		}
		fmt.Fprintf(b, "- abandoned_edit: %s (%s, writes=%d)\n", ab.Path, ab.Kind, ab.WriteOps)
	}
	for i, arc := range episode.TestArcs {
		if i >= 5 {
			break
		}
		fmt.Fprintf(b, "- test_arc: %s -> %s (%s", arc.FailTP, arc.Status, arc.PivotKind)
		if arc.Failure != nil && len(arc.Failure.FailedTests) > 0 {
			fmt.Fprintf(b, ", tests=%s", strings.Join(arc.Failure.FailedTests, ","))
		} else if arc.Failure != nil && arc.Failure.ErrorAnchor != "" {
			fmt.Fprintf(b, ", err=%s", arc.Failure.ErrorAnchor)
		}
		b.WriteString(")\n")
	}
	b.WriteByte('\n')
}

// checkChronicleTaintFailClosed blocks agent chronicle writes whenever IFC taint is active on the run, lineage, or task.
func checkChronicleTaintFailClosed(ctx context.Context, a *Services, q *dbgen.Queries, runID int64, taskKey string) error {
	if a == nil || a.DB == nil || q == nil {
		return transaction.TaintBlockedError{Message: ReasonTaintedRunChronicleBlocked + ": база данных не инициализирована (fail-closed)"}
	}
	var taskID string
	if tk := strings.TrimSpace(taskKey); tk != "" && a.RunnerControl != nil {
		if resolved, _, err := a.ResolveRunnerTask(ctx, tk); err == nil {
			taskID = resolved
		}
	}
	if runID > 0 {
		if err := checkRunAndLineageTaint(ctx, a.DB, q, runID, taskID); err != nil {
			return err
		}
	}
	if taskID != "" {
		if coord.HasActiveTaskTaintFailClosed(ctx, q, taskID) {
			return transaction.TaintBlockedError{Message: fmt.Sprintf("%s: активен IFC taint для задачи %s", ReasonTaintedRunChronicleBlocked, taskKey)}
		}
		return nil
	}
	if runID == 0 && coord.HasActiveTaintFailClosed(ctx, q) {
		return transaction.TaintBlockedError{Message: ReasonTaintedRunChronicleBlocked + ": активен неподтверждённый IFC taint в проекте"}
	}
	return nil
}

func checkRunAndLineageTaint(ctx context.Context, db dbgen.DBTX, q *dbgen.Queries, runID int64, taskID string) error {
	st, err := transaction.ReadLineageTaintState(ctx, db, runID, taskID)
	if err == nil {
		if st.IsActiveTaint() {
			return transaction.TaintBlockedError{Message: fmt.Sprintf("%s: run #%d помечен taint (источник: %s)", ReasonTaintedRunChronicleBlocked, runID, st.Source)}
		}
		return nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return transaction.TaintBlockedError{Message: ReasonTaintedRunChronicleBlocked + ": ошибка проверки lineage taint (fail-closed)"}
	}
	// Run may already be ended; inspect work_run taint columns directly so finished tainted runs stay fail-closed.
	row, rErr := q.CoordinatorJournalGetWorkRunTaint(ctx, runID)
	if errors.Is(rErr, pgx.ErrNoRows) {
		return nil
	}
	if rErr != nil {
		return transaction.TaintBlockedError{Message: ReasonTaintedRunChronicleBlocked + ": ошибка чтения статуса taint запуска (fail-closed)"}
	}
	runSt := security.TaintState{
		Tainted:    row.Tainted,
		Source:     row.TaintSource,
		TaintedAt:  row.TaintedAt,
		EndorsedAt: row.TaintEndorsedAt,
		EndorsedBy: row.TaintEndorsedBy,
	}
	if runSt.IsActiveTaint() {
		return transaction.TaintBlockedError{Message: fmt.Sprintf("%s: run #%d помечен taint (источник: %s)", ReasonTaintedRunChronicleBlocked, runID, runSt.Source)}
	}
	return nil
}

// RunExitInterview evaluates trigger eligibility, enforces fail-closed IFC taint, builds the read-only prompt,
// and optionally executes against a warm cli_session_id when available.
func (a *Services) RunExitInterview(ctx context.Context, runID int64, req ExitInterviewRequest) (ExitInterviewResponse, error) {
	if a == nil || a.DB == nil {
		return ExitInterviewResponse{}, errors.New("база данных не инициализирована")
	}
	if runID <= 0 {
		return ExitInterviewResponse{}, coord.ErrJournalEntryNotFound
	}
	q := dbgen.New(a.DB)
	meta, err := q.CoordinatorJournalGetWorkRunExitMeta(ctx, runID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ExitInterviewResponse{}, coord.ErrJournalEntryNotFound
	}
	if err != nil {
		return ExitInterviewResponse{}, err
	}
	if err := checkExitInterviewRunTaint(ctx, a, q, meta); err != nil {
		return ExitInterviewResponse{}, err
	}
	ledger, episode := a.resolveExitInterviewSignals(meta, req)
	triggered, reason := ShouldTriggerExitInterview(ledger, episode, req.ReviewReturned || meta.ReviewReturned)
	if !triggered && req.Force {
		triggered, reason = true, "operator_forced"
	}
	resp := ExitInterviewResponse{
		RunID:              meta.RunID,
		TaskKey:            meta.TaskKey,
		PartKey:            meta.PartKey,
		Triggered:          triggered,
		Reason:             reason,
		CLISessionID:       strings.TrimSpace(meta.CliSessionID),
		TurningPointsCount: len(episode.TurningPoints),
	}
	if !triggered {
		return resp, nil
	}
	resp.Prompt = BuildExitInterviewPrompt(meta.TaskKey, meta.PartKey, meta.RunID, episode, reason)
	if req.DryRun || resp.CLISessionID == "" {
		return resp, nil
	}
	entry, executed, execErr := a.tryExecuteWarmExitInterview(ctx, meta, episode, resp.Prompt)
	if execErr != nil {
		return ExitInterviewResponse{}, execErr
	}
	resp.Executed = executed
	resp.Entry = entry
	return resp, nil
}

func checkExitInterviewRunTaint(ctx context.Context, a *Services, q *dbgen.Queries, meta dbgen.CoordinatorJournalGetWorkRunExitMetaRow) error {
	st := security.TaintState{
		Tainted:    meta.Tainted,
		Source:     meta.TaintSource,
		TaintedAt:  meta.TaintedAt,
		EndorsedAt: meta.TaintEndorsedAt,
		EndorsedBy: meta.TaintEndorsedBy,
	}
	if st.IsActiveTaint() {
		return transaction.TaintBlockedError{Message: fmt.Sprintf("%s: run #%d помечен taint (источник: %s)", ReasonTaintedRunChronicleBlocked, meta.RunID, st.Source)}
	}
	return checkChronicleTaintFailClosed(ctx, a, q, meta.RunID, meta.TaskKey)
}

func (a *Services) resolveExitInterviewSignals(
	meta dbgen.CoordinatorJournalGetWorkRunExitMetaRow,
	req ExitInterviewRequest,
) (coordinator.RunLedgerSnapshot, coordinator.EpisodeTrace) {
	var ledger coordinator.RunLedgerSnapshot
	if req.Ledger != nil {
		ledger = *req.Ledger
	} else if len(meta.LedgerJson) > 2 {
		_ = json.Unmarshal(meta.LedgerJson, &ledger)
	}
	if req.Episode != nil {
		return ledger, *req.Episode
	}
	if ep, ok := a.lookupSupervisorEpisode(meta.DispatchID); ok {
		return ledger, ep
	}
	return ledger, coordinator.EpisodeTrace{}
}

func (a *Services) lookupSupervisorEpisode(dispatchID int64) (coordinator.EpisodeTrace, bool) {
	if dispatchID <= 0 {
		return coordinator.EpisodeTrace{}, false
	}
	sup, ok := a.CoordinatorEngine().ResolveSupervisor().(*DeskCoordinatorSupervisor)
	if !ok || sup == nil {
		return coordinator.EpisodeTrace{}, false
	}
	sup.mu.Lock()
	ad := sup.active[dispatchID]
	sup.mu.Unlock()
	if ad != nil {
		if ep, found := ad.FinalizedEpisode(); found {
			return ep, true
		}
	}
	return coordinator.EpisodeTrace{}, false
}

func (a *Services) tryExecuteWarmExitInterview(
	ctx context.Context,
	meta dbgen.CoordinatorJournalGetWorkRunExitMetaRow,
	episode coordinator.EpisodeTrace,
	prompt string,
) (*coord.ChronicleEntryView, bool, error) {
	eng := a.ChiefEngine()
	exec := eng.resolveExecutor()
	if exec == nil {
		return nil, false, nil
	}
	profileID, profile, runnable := a.resolveExitInterviewProfile(meta.ProfileID, exec)
	if !runnable {
		return nil, false, nil
	}
	workDir := strings.TrimSpace(meta.WorktreePath)
	if workDir == "" {
		workDir = eng.ProjectWorkDir()
	}
	res, err := exec.ExecuteTurn(ctx, coordinator.ChiefExecRequest{
		ProfileID:       profileID,
		Profile:         profile,
		WorkDir:         workDir,
		Prompt:          prompt,
		ResumeSessionID: strings.TrimSpace(meta.CliSessionID),
		Timeout:         exitInterviewDefaultTimeout,
	})
	if err != nil {
		return nil, false, err
	}
	body := strings.TrimSpace(res.Output)
	if body == "" {
		return nil, false, nil
	}
	entry, err := eng.Journal().CreateChronicleNote(ctx, coord.ChronicleWriteRequest{
		TaskKey:        meta.TaskKey,
		PartKey:        meta.PartKey,
		RunID:          meta.RunID,
		Title:          fmt.Sprintf("Exit interview %s %s (run #%d)", meta.TaskKey, meta.PartKey, meta.RunID),
		BodyMarkdown:   body,
		Paths:          episode.FinalDiffFiles,
		AuthorRole:     coord.AuthorRoleWorker,
		EpistemicClass: coord.EpistemicAgentHypothesis,
	})
	if err != nil {
		return nil, false, err
	}
	return &entry, true, nil
}

func (a *Services) resolveExitInterviewProfile(requested string, exec coordinator.ChiefExecutor) (string, coordinator.RunnerProfile, bool) {
	engine := a.CoordinatorEngine()
	engine.mu.RLock()
	cfg := engine.runnersCfg
	lookPath := engine.lookPath
	engine.mu.RUnlock()

	profileID := strings.TrimSpace(requested)
	if profileID == "" {
		profileID = strings.TrimSpace(cfg.DefaultProfile)
	}
	profile, ok := cfg.Profiles[profileID]
	if !ok {
		// Allow stub executors in tests without a registered profile.
		if _, isCLI := exec.(coordinator.ChiefCLIExecutor); !isCLI {
			return profileID, coordinator.RunnerProfile{}, true
		}
		return "", coordinator.RunnerProfile{}, false
	}
	if _, isCLI := exec.(coordinator.ChiefCLIExecutor); isCLI {
		if lookPath == nil || strings.TrimSpace(profile.Binary) == "" {
			return "", coordinator.RunnerProfile{}, false
		}
		if _, err := lookPath(profile.Binary); err != nil {
			return "", coordinator.RunnerProfile{}, false
		}
	}
	return profileID, profile, true
}
