// Package observability interprets Desk telemetry without accessing the host
// application or its database.
package observability

import (
	"fmt"
	"strings"
	"time"

	"vernier/internal/desk/dbgen/metricsdb"
)

const (
	FrictionCorroborated   = "corroborated"
	FrictionUncorroborated = "uncorroborated"
	FrictionContradicted   = "contradicted"

	slowTestCorroborateMs = 5000
	fastTestContradictMs  = 2000
)

// FrictionReport carries only the normalized fields used to match events.
type FrictionReport struct {
	ProjectKey  string
	TaskKey     string
	PartKey     string
	RunID       int64
	Category    string
	CommandHint string
}

// Corroboration is operator-only evidence. The agent response excludes it.
type Corroboration struct {
	Status   string
	Note     string
	EventIDs []int64
}

func filterScopedHarnessEvents(rows []metricsdb.HarnessEvent, req FrictionReport, now time.Time) []metricsdb.HarnessEvent {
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
		if req.ProjectKey != "" && ev.ProjectKey == req.ProjectKey && ev.OccurredAt.After(now.Add(-time.Hour)) && !ev.OccurredAt.After(now) {
			out = append(out, ev)
		}
	}
	return out
}

func partMatches(evPart, reqPart string) bool {
	ep, rp := strings.TrimSpace(evPart), strings.TrimSpace(reqPart)
	return ep == "" || rp == "" || strings.EqualFold(ep, rp)
}

// CorroborateFriction compares a report with events in the order supplied by
// the host. A run takes priority over task and project scopes.
func CorroborateFriction(req FrictionReport, rows []metricsdb.HarnessEvent, now time.Time) Corroboration {
	scoped := filterScopedHarnessEvents(rows, req, now)
	if len(scoped) == 0 {
		return Corroboration{Status: FrictionUncorroborated, Note: "нет событий harness_event в окне запуска/задачи"}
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
			return Corroboration{
				Status:   FrictionContradicted,
				Note:     fmt.Sprintf("harness_event зафиксировал %d %s при category=none", len(errIDs), pluralRu(len(errIDs), "ошибку/блокировку", "ошибки/блокировки", "ошибок/блокировок")),
				EventIDs: clampIDs(errIDs, 10),
			}
		}
		return Corroboration{
			Status:   FrictionCorroborated,
			Note:     fmt.Sprintf("чистая телеметрия harness_event (%d %s без ошибок)", len(scoped), pluralRu(len(scoped), "событие", "события", "событий")),
			EventIDs: allIDs,
		}
	}
	matched := make([]int64, 0, 8)
	for _, ev := range scoped {
		if harnessEventMatchesCategory(req.Category, req.CommandHint, ev) {
			matched = append(matched, ev.ID)
		}
	}
	if len(matched) > 0 {
		return Corroboration{
			Status:   FrictionCorroborated,
			Note:     fmt.Sprintf("подтверждено %d %s harness_event", len(matched), pluralRu(len(matched), "событием", "событиями", "событиями")),
			EventIDs: clampIDs(matched, 10),
		}
	}
	if note, ids, contradicted := detectFrictionContradiction(req.Category, scoped); contradicted {
		return Corroboration{Status: FrictionContradicted, Note: note, EventIDs: clampIDs(ids, 10)}
	}
	return Corroboration{Status: FrictionUncorroborated, Note: "события harness_event не содержат совпадения для категории"}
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
	case "skill_unclear", "spec_ambiguity", "spec_test_conflict":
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
	case "hook_block", "hook_deny", "cli_error", "cli_retry", "cmd_error", "eval_fail", "write_check_denied", "scope_block", "path_conflict", "env_error", "tool_error":
		return true
	}
	return strings.Contains(code, "error") || strings.Contains(code, "denied") || strings.Contains(code, "block") || strings.Contains(code, "fail")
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

func pluralRu(n int, one, few, many string) string {
	if n < 0 {
		n = -n
	}
	if mod100 := n % 100; mod100 >= 11 && mod100 <= 14 {
		return many
	}
	switch n % 10 {
	case 1:
		return one
	case 2, 3, 4:
		return few
	default:
		return many
	}
}
