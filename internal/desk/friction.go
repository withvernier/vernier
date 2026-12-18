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
	"vernier/internal/security"
)

const (
	FrictionStatusOpen     = "open"
	FrictionStatusTriaged  = "triaged"
	FrictionStatusResolved = "resolved"
	FrictionStatusWontFix  = "wontfix"

	FrictionCorroborated   = "corroborated"
	FrictionUncorroborated = "uncorroborated"
	FrictionContradicted   = "contradicted"

	defaultFrictionListLimit = 50
	maxFrictionListLimit     = 200
	maxFrictionSummaryRunes  = 1000
	maxFrictionSuggestRunes  = 1000
	maxFrictionCmdRunes      = 300
	slowTestCorroborateMs    = 5000
	fastTestContradictMs     = 2000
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

type frictionCorroboration struct {
	status   string
	note     string
	eventIDs []int64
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
	eventIDsJSON, err := json.Marshal(nonNilInt64s(corr.eventIDs))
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
		CorroborationStatus: corr.status,
		CorroborationNote:   corr.note,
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

func (a *App) corroborateFrictionReport(ctx context.Context, req FrictionSubmitRequest) frictionCorroboration {
	a.flushTelemetryEvents(ctx)
	mq := metricsdb.New(a.db)
	now := time.Now().UTC()
	rows, err := mq.MetricsListHarnessEventsWindow(ctx, metricsdb.MetricsListHarnessEventsWindowParams{
		Since:    now.Add(-24 * time.Hour),
		RowLimit: 2000,
	})
	if err != nil {
		return frictionCorroboration{status: FrictionUncorroborated, note: "телеметрия harness_event недоступна"}
	}
	if len(rows) == 0 {
		if older, oErr := mq.MetricsListHarnessEventsWindow(ctx, metricsdb.MetricsListHarnessEventsWindowParams{
			Since:    now.Add(-7 * 24 * time.Hour),
			RowLimit: 2000,
		}); oErr == nil {
			rows = older
		}
	}
	scoped := filterScopedHarnessEvents(rows, req, now)
	return evaluateFrictionCorroboration(req, scoped)
}

func filterScopedHarnessEvents(rows []metricsdb.HarnessEvent, req FrictionSubmitRequest, now time.Time) []metricsdb.HarnessEvent {
	out := make([]metricsdb.HarnessEvent, 0, 16)
	for _, ev := range rows {
		if req.RunID > 0 {
			if ev.RunID == req.RunID {
				out = append(out, ev)
				continue
			}
			if ev.RunID == 0 && req.TaskKey != "" && strings.EqualFold(ev.TaskKey, req.TaskKey) && partMatches(ev.PartKey, req.PartKey) {
				out = append(out, ev)
			}
			continue
		}
		if req.TaskKey != "" {
			if strings.EqualFold(ev.TaskKey, req.TaskKey) && partMatches(ev.PartKey, req.PartKey) {
				out = append(out, ev)
			}
			continue
		}
		if req.ProjectKey != "" && ev.ProjectKey == req.ProjectKey && ev.OccurredAt.After(now.Add(-time.Hour)) {
			out = append(out, ev)
		}
	}
	return out
}

func partMatches(evPart, reqPart string) bool {
	ep, rp := strings.TrimSpace(evPart), strings.TrimSpace(reqPart)
	return ep == "" || rp == "" || strings.EqualFold(ep, rp)
}

func evaluateFrictionCorroboration(req FrictionSubmitRequest, scoped []metricsdb.HarnessEvent) frictionCorroboration {
	if len(scoped) == 0 {
		return frictionCorroboration{status: FrictionUncorroborated, note: "нет событий harness_event в окне запуска/задачи"}
	}
	if req.Category == "none" {
		errIDs := make([]int64, 0, 8)
		allIDs := make([]int64, 0, min(len(scoped), 5))
		for _, ev := range scoped {
			if isHarnessErrorEvent(ev) {
				errIDs = append(errIDs, ev.ID)
			}
			if len(allIDs) < 5 {
				allIDs = append(allIDs, ev.ID)
			}
		}
		if len(errIDs) > 0 {
			return frictionCorroboration{
				status:   FrictionContradicted,
				note:     fmt.Sprintf("harness_event зафиксировал %d ошибок/блокировок при category=none", len(errIDs)),
				eventIDs: clampIDs(errIDs, 10),
			}
		}
		return frictionCorroboration{
			status:   FrictionCorroborated,
			note:     fmt.Sprintf("чистая телеметрия harness_event (%d событий без ошибок)", len(scoped)),
			eventIDs: allIDs,
		}
	}
	matched := make([]int64, 0, 8)
	for _, ev := range scoped {
		if harnessEventMatchesCategory(req.Category, req.CommandHint, ev) {
			matched = append(matched, ev.ID)
		}
	}
	if len(matched) > 0 {
		return frictionCorroboration{
			status:   FrictionCorroborated,
			note:     fmt.Sprintf("подтверждено %d событиями harness_event", len(matched)),
			eventIDs: clampIDs(matched, 10),
		}
	}
	if note, ids, contradicted := detectFrictionContradiction(req.Category, scoped); contradicted {
		return frictionCorroboration{status: FrictionContradicted, note: note, eventIDs: clampIDs(ids, 10)}
	}
	return frictionCorroboration{status: FrictionUncorroborated, note: "события harness_event не содержат совпадения для категории"}
}

func harnessEventMatchesCategory(cat, cmdHint string, ev metricsdb.HarnessEvent) bool {
	kind := strings.ToLower(strings.TrimSpace(ev.Kind))
	code := strings.ToLower(strings.TrimSpace(ev.Code))
	target := strings.ToLower(strings.TrimSpace(ev.Target))
	if hint := strings.ToLower(strings.TrimSpace(cmdHint)); hint != "" && target != "" && isHarnessErrorEvent(ev) {
		if strings.Contains(hint, target) || strings.Contains(target, hint) {
			return true
		}
	}
	switch cat {
	case "hook_false_positive":
		return (strings.Contains(kind, "hook") && kind != "hook_allow") ||
			strings.Contains(code, "hook") || strings.Contains(code, "allowed_paths") || strings.Contains(code, "policy")
	case "cli_ergonomics":
		return kind == "cli_error" || kind == "cli_retry" || kind == "cmd_error" || ev.IsFirstError
	case "path_conflict":
		return kind == "path_conflict" || kind == "write_check_denied" || kind == "scope_block" || kind == "hook_block" ||
			strings.Contains(code, "path") || strings.Contains(code, "scope") || strings.Contains(code, "conflict") || strings.Contains(code, "409")
	case "missing_context":
		return kind == "context_fetch" || kind == "search_query" || kind == "rag_search" || ev.IsFirstError
	case "slow_tests":
		return (kind == "eval_run" || kind == "test_run" || kind == "slow_test") &&
			(ev.DurationMs >= slowTestCorroborateMs || ev.IsFirstError || strings.Contains(code, "slow") || strings.Contains(code, "timeout"))
	case "env_tooling":
		return kind == "env_error" || kind == "tool_error" || kind == "cli_error" || kind == "eval_run" || ev.IsFirstError
	case "skill_unclear", "spec_ambiguity":
		return isHarnessErrorEvent(ev) || kind == "context_fetch"
	default:
		return false
	}
}

func detectFrictionContradiction(cat string, scoped []metricsdb.HarnessEvent) (string, []int64, bool) {
	switch cat {
	case "slow_tests":
		evalIDs := make([]int64, 0, 5)
		allFast := true
		for _, ev := range scoped {
			kind := strings.ToLower(strings.TrimSpace(ev.Kind))
			if kind != "eval_run" && kind != "test_run" {
				continue
			}
			evalIDs = append(evalIDs, ev.ID)
			if ev.DurationMs <= 0 || ev.DurationMs >= fastTestContradictMs || ev.IsFirstError {
				allFast = false
			}
		}
		if len(evalIDs) > 0 && allFast {
			return fmt.Sprintf("eval_run в harness_event завершились быстро (<%dms)", fastTestContradictMs), evalIDs, true
		}
	case "hook_false_positive":
		ids := collectEventIDs(scoped, 5)
		return "в harness_event есть телеметрия запуска, но нет блокировок хуков", ids, true
	case "cli_ergonomics":
		ids := collectEventIDs(scoped, 5)
		return "в harness_event есть телеметрия запуска, но нет ошибок или повторов CLI", ids, true
	}
	return "", nil, false
}

func isHarnessErrorEvent(ev metricsdb.HarnessEvent) bool {
	if ev.IsFirstError {
		return true
	}
	kind := strings.ToLower(strings.TrimSpace(ev.Kind))
	code := strings.ToLower(strings.TrimSpace(ev.Code))
	switch kind {
	case "hook_block", "hook_deny", "cli_error", "cli_retry", "eval_fail", "write_check_denied", "scope_block", "path_conflict", "env_error", "tool_error":
		return true
	}
	return strings.Contains(code, "error") || strings.Contains(code, "denied") || strings.Contains(code, "block") || strings.Contains(code, "fail")
}

func frictionStreamEventKind(severity string) string {
	if strings.EqualFold(strings.TrimSpace(severity), "high") {
		return "friction_reported_high"
	}
	return "friction_reported"
}

func collectEventIDs(rows []metricsdb.HarnessEvent, limit int) []int64 {
	out := make([]int64, 0, min(len(rows), limit))
	for _, ev := range rows {
		out = append(out, ev.ID)
		if len(out) >= limit {
			break
		}
	}
	return out
}

func clampIDs(ids []int64, limit int) []int64 {
	if len(ids) <= limit {
		return ids
	}
	return ids[:limit]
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
