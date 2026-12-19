package desk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/dbgen/metricsdb"
	"vernier/internal/desk/observability"
	"vernier/internal/security"
)

const (
	FrictionStatusOpen     = "open"
	FrictionStatusTriaged  = "triaged"
	FrictionStatusResolved = "resolved"
	FrictionStatusWontFix  = "wontfix"

	FrictionCorroborated   = observability.FrictionCorroborated
	FrictionUncorroborated = observability.FrictionUncorroborated
	FrictionContradicted   = observability.FrictionContradicted

	defaultFrictionListLimit = 50
	maxFrictionListLimit     = 200
	maxFrictionSummaryRunes  = 1000
	maxFrictionSuggestRunes  = 1000
	maxFrictionCmdRunes      = 300
)

var (
	validFrictionCategories = map[string]bool{
		"skill_unclear":       true,
		"cli_ergonomics":      true,
		"hook_false_positive": true,
		"path_conflict":       true,
		"missing_context":     true,
		"slow_tests":          true,
		"env_tooling":         true,
		"spec_ambiguity":      true,
		"none":                true,
	}
	validFrictionSeverities = map[string]bool{
		"low":  true,
		"med":  true,
		"high": true,
	}
	validFrictionStatuses = map[string]bool{
		FrictionStatusOpen:     true,
		FrictionStatusTriaged:  true,
		FrictionStatusResolved: true,
		FrictionStatusWontFix:  true,
	}
	validCorroborationStatuses = map[string]bool{
		FrictionCorroborated:   true,
		FrictionUncorroborated: true,
		FrictionContradicted:   true,
	}
)

// FrictionSubmitRequest is the payload accepted by POST /api/agent/friction.
type FrictionSubmitRequest struct {
	ProjectKey    string `json:"project_key,omitempty"`
	TaskKey       string `json:"task_key,omitempty"`
	PartKey       string `json:"part_key,omitempty"`
	RunID         int64  `json:"run_id,omitempty"`
	RunnerProfile string `json:"runner_profile,omitempty"`
	SkillSHA      string `json:"skill_sha,omitempty"`
	Category      string `json:"category"`
	Severity      string `json:"severity,omitempty"`
	Summary       string `json:"summary,omitempty"`
	Suggestion    string `json:"suggestion,omitempty"`
	CommandHint   string `json:"command_hint,omitempty"`
}

// AgentFrictionSubmitResponse is returned to callers of POST /api/agent/friction.
// Corroboration fields are intentionally omitted from this contract so agents cannot game telemetry.
type AgentFrictionSubmitResponse struct {
	Accepted  bool      `json:"accepted"`
	ID        int64     `json:"id"`
	CreatedAt time.Time `json:"created_at"`
	TaskKey   string    `json:"task_key,omitempty"`
	PartKey   string    `json:"part_key,omitempty"`
	RunID     int64     `json:"run_id,omitempty"`
	SkillSHA  string    `json:"skill_sha"`
	Category  string    `json:"category"`
	Severity  string    `json:"severity"`
	Status    string    `json:"status"`
}

// AgentFrictionReportView is the agent-safe projection returned by GET /api/coordinator/friction.
// It structurally excludes corroboration_status, corroboration_note, and corroborating_event_ids.
type AgentFrictionReportView struct {
	ID             int64     `json:"id"`
	CreatedAt      time.Time `json:"created_at"`
	ProjectKey     string    `json:"project_key,omitempty"`
	TaskKey        string    `json:"task_key,omitempty"`
	PartKey        string    `json:"part_key,omitempty"`
	RunID          int64     `json:"run_id,omitempty"`
	RunnerProfile  string    `json:"runner_profile,omitempty"`
	SkillSHA       string    `json:"skill_sha"`
	Category       string    `json:"category"`
	Severity       string    `json:"severity"`
	Summary        string    `json:"summary"`
	Suggestion     string    `json:"suggestion,omitempty"`
	CommandHint    string    `json:"command_hint,omitempty"`
	Status         string    `json:"status"`
	ResolvedCardID *int64    `json:"resolved_card_id,omitempty"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// OperatorFrictionReportView is the operator-only projection that includes corroboration telemetry.
type OperatorFrictionReportView struct {
	AgentFrictionReportView
	CorroborationStatus   string  `json:"corroboration_status"`
	CorroborationNote     string  `json:"corroboration_note,omitempty"`
	CorroboratingEventIDs []int64 `json:"corroborating_event_ids"`
}

func (a *App) submitFrictionReport(ctx context.Context, req FrictionSubmitRequest) (AgentFrictionSubmitResponse, error) {
	if a == nil || a.db == nil {
		return AgentFrictionSubmitResponse{}, errors.New("база данных не инициализирована")
	}
	norm, err := normalizeFrictionSubmitRequest(req, a.project)
	if err != nil {
		return AgentFrictionSubmitResponse{}, err
	}
	q := dbgen.New(a.db)
	if err := a.checkFrictionTaint(ctx, q, norm.RunID, norm.TaskKey); err != nil {
		return AgentFrictionSubmitResponse{}, err
	}
	if err := auditFrictionText(ctx, norm.Summary, norm.Suggestion, norm.CommandHint); err != nil {
		return AgentFrictionSubmitResponse{}, err
	}
	corr := a.corroborateFrictionReport(ctx, norm)
	eventIDsJSON, err := json.Marshal(nonNilInt64s(corr.EventIDs))
	if err != nil {
		eventIDsJSON = json.RawMessage(`[]`)
	}
	status := FrictionStatusOpen
	if norm.Category == "none" {
		status = FrictionStatusResolved
	}
	row, err := q.FrictionInsertReport(ctx, dbgen.FrictionInsertReportParams{
		ProjectKey:          norm.ProjectKey,
		TaskKey:             norm.TaskKey,
		PartKey:             norm.PartKey,
		RunID:               norm.RunID,
		RunnerProfile:       norm.RunnerProfile,
		SkillSha:            norm.SkillSHA,
		Category:            norm.Category,
		Severity:            norm.Severity,
		Summary:             norm.Summary,
		Suggestion:          norm.Suggestion,
		CommandHint:         norm.CommandHint,
		CorroborationStatus: corr.Status,
		CorroborationNote:   corr.Note,
		Column14:            eventIDsJSON,
		Status:              status,
	})
	if err != nil {
		return AgentFrictionSubmitResponse{}, err
	}
	if row.Category != "none" {
		rev, _ := q.GetDeskRev(ctx)
		a.publishEvent(StreamEvent{
			Rev:     rev,
			Kind:    frictionStreamEventKind(row.Severity),
			Task:    row.TaskKey,
			Request: row.ID,
		})
	}
	return AgentFrictionSubmitResponse{
		Accepted:  true,
		ID:        row.ID,
		CreatedAt: row.CreatedAt,
		TaskKey:   row.TaskKey,
		PartKey:   row.PartKey,
		RunID:     row.RunID,
		SkillSHA:  row.SkillSha,
		Category:  row.Category,
		Severity:  row.Severity,
		Status:    row.Status,
	}, nil
}

func normalizeFrictionSubmitRequest(req FrictionSubmitRequest, defaultProject string) (FrictionSubmitRequest, error) {
	cat := strings.ToLower(strings.TrimSpace(req.Category))
	if !validFrictionCategories[cat] {
		return FrictionSubmitRequest{}, problem("Недопустимая категория friction (укажите: skill_unclear, cli_ergonomics, hook_false_positive, path_conflict, missing_context, slow_tests, env_tooling, spec_ambiguity, none)")
	}
	sev := strings.ToLower(strings.TrimSpace(req.Severity))
	if sev == "" {
		if cat == "none" {
			sev = "low"
		} else {
			sev = "med"
		}
	}
	if !validFrictionSeverities[sev] {
		return FrictionSubmitRequest{}, problem("Недопустимый severity (разрешены: low, med, high)")
	}
	if req.RunID < 0 {
		return FrictionSubmitRequest{}, problem("Поле run_id не может быть отрицательным")
	}
	summary := strings.TrimSpace(req.Summary)
	if summary == "" && cat == "none" {
		summary = "Ничего не мешало"
	}
	if summary == "" {
		return FrictionSubmitRequest{}, problem("Поле summary обязательно для отчёта о трении")
	}
	summary = clampRuneLen(summary, maxFrictionSummaryRunes)
	suggestion := clampRuneLen(strings.TrimSpace(req.Suggestion), maxFrictionSuggestRunes)
	cmdHint := clampRuneLen(strings.TrimSpace(req.CommandHint), maxFrictionCmdRunes)
	skillSHA := truncateMetricsField(req.SkillSHA, 64)
	if skillSHA == "" {
		skillSHA = currentSkillSHA()
	}
	projectKey := truncateMetricsField(req.ProjectKey, 128)
	if projectKey == "" {
		projectKey = strings.TrimSpace(defaultProject)
	}
	taskKey := strings.ToUpper(truncateMetricsField(req.TaskKey, 64))
	partKey := strings.ToUpper(truncateMetricsField(req.PartKey, 32))
	return FrictionSubmitRequest{
		ProjectKey:    projectKey,
		TaskKey:       taskKey,
		PartKey:       partKey,
		RunID:         req.RunID,
		RunnerProfile: truncateMetricsField(req.RunnerProfile, 64),
		SkillSHA:      skillSHA,
		Category:      cat,
		Severity:      sev,
		Summary:       summary,
		Suggestion:    suggestion,
		CommandHint:   cmdHint,
	}, nil
}

func (a *App) checkFrictionTaint(ctx context.Context, q *dbgen.Queries, runID int64, taskKey string) error {
	var taskID string
	if strings.TrimSpace(taskKey) != "" {
		if resolved, err := resolveChiefTaskID(ctx, q, taskKey); err == nil {
			taskID = resolved
		}
	}
	if runID > 0 {
		st, err := readLineageTaintState(ctx, a.db, runID, taskID)
		if err == nil {
			if st.IsActiveTaint() {
				return taintBlockedError{msg: fmt.Sprintf("IFC taint: отправка отчёта о трении заблокирована для run #%d (источник: %s)", runID, st.Source)}
			}
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return taintBlockedError{msg: "IFC taint: ошибка проверки статуса запуска (fail-closed)"}
		}
	}
	if taskID != "" {
		if hasActiveTaskTaintFailClosed(ctx, q, taskID) {
			return taintBlockedError{msg: fmt.Sprintf("IFC taint: отправка отчёта о трении заблокирована для задачи %s", taskKey)}
		}
		return nil
	}
	if runID == 0 && hasActiveTaintFailClosed(ctx, q) {
		return taintBlockedError{msg: "IFC taint: активен неподтверждённый taint в проекте"}
	}
	return nil
}

func auditFrictionText(ctx context.Context, summary, suggestion, cmdHint string) error {
	combined := strings.Join([]string{summary, suggestion, cmdHint}, "\n")
	rep, err := security.AuditText(ctx, "agent_friction_report", combined)
	if err != nil {
		return problem("Ошибка проверки безопасности AuditText (fail-closed)")
	}
	if !rep.OK || len(rep.Findings) > 0 {
		rules := make([]string, 0, len(rep.Findings))
		for _, f := range rep.Findings {
			id := strings.TrimSpace(f.RuleID)
			if id != "" && !slices.Contains(rules, id) {
				rules = append(rules, id)
			}
		}
		if len(rules) == 0 {
			rules = append(rules, "security_audit")
		}
		return problem(fmt.Sprintf("Отчёт о трении отклонён проверкой безопасности AuditText (%s)", strings.Join(rules, ", ")))
	}
	return nil
}

func (a *App) corroborateFrictionReport(ctx context.Context, req FrictionSubmitRequest) observability.Corroboration {
	a.flushTelemetryEvents(ctx)
	mq := metricsdb.New(a.db)
	now := time.Now().UTC()
	rows, err := mq.MetricsListHarnessEventsWindow(ctx, metricsdb.MetricsListHarnessEventsWindowParams{
		Since:    now.Add(-24 * time.Hour),
		RowLimit: 2000,
	})
	if err != nil {
		return observability.Corroboration{Status: FrictionUncorroborated, Note: "телеметрия harness_event недоступна"}
	}
	if len(rows) == 0 {
		if older, oErr := mq.MetricsListHarnessEventsWindow(ctx, metricsdb.MetricsListHarnessEventsWindowParams{
			Since:    now.Add(-7 * 24 * time.Hour),
			RowLimit: 2000,
		}); oErr == nil {
			rows = older
		}
	}
	return observability.CorroborateFriction(observability.FrictionReport{
		ProjectKey:  req.ProjectKey,
		TaskKey:     req.TaskKey,
		PartKey:     req.PartKey,
		RunID:       req.RunID,
		Category:    req.Category,
		CommandHint: req.CommandHint,
	}, rows, now)
}

func frictionStreamEventKind(severity string) string {
	if strings.EqualFold(strings.TrimSpace(severity), "high") {
		return "friction_reported_high"
	}
	return "friction_reported"
}

func nonNilInt64s(in []int64) []int64 {
	if in == nil {
		return []int64{}
	}
	return in
}

func mapAgentFrictionView(r dbgen.AgentFrictionReport) AgentFrictionReportView {
	return AgentFrictionReportView{
		ID:             r.ID,
		CreatedAt:      r.CreatedAt,
		ProjectKey:     r.ProjectKey,
		TaskKey:        r.TaskKey,
		PartKey:        r.PartKey,
		RunID:          r.RunID,
		RunnerProfile:  r.RunnerProfile,
		SkillSHA:       r.SkillSha,
		Category:       r.Category,
		Severity:       r.Severity,
		Summary:        r.Summary,
		Suggestion:     r.Suggestion,
		CommandHint:    r.CommandHint,
		Status:         r.Status,
		ResolvedCardID: r.ResolvedCardID,
		UpdatedAt:      r.UpdatedAt,
	}
}

func mapOperatorFrictionView(r dbgen.AgentFrictionReport) OperatorFrictionReportView {
	var ids []int64
	if len(r.CorroboratingEventIds) > 0 {
		_ = json.Unmarshal(r.CorroboratingEventIds, &ids)
	}
	return OperatorFrictionReportView{
		AgentFrictionReportView: mapAgentFrictionView(r),
		CorroborationStatus:     r.CorroborationStatus,
		CorroborationNote:       r.CorroborationNote,
		CorroboratingEventIDs:   nonNilInt64s(ids),
	}
}
