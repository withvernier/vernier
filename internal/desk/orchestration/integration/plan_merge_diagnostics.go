package integration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/core/action"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/merge"
	"vernier/internal/desk/mergepolicy"
	"vernier/internal/gitcheck"
	"vernier/internal/openspec"
)

const ProtectedPathConflictCode = "protected_path_conflict"

type PlanMergePart struct {
	Key            string   `json:"key"`
	Paths          []string `json:"paths,omitempty"`
	RequiredChecks []string `json:"required_checks"`
}

type planMergeTask struct {
	ID      string          `json:"id"`
	Repo    string          `json:"repo"`
	State   string          `json:"state"`
	Request int64           `json:"request"`
	Parts   []PlanMergePart `json:"parts"`
}

func HasRequiredPlanChecks(row action.Criteria) bool {
	return len(row.RequiredChecks) > 0
}

type planMergePolicy struct {
	checks map[string]mergepolicy.Check
	err    error
}

func loadPlanMergePolicy(repo gitcheck.Repository) planMergePolicy {
	checks, err := merge.ApprovedChecks(repo)
	return planMergePolicy{checks: checks, err: err}
}

func hasPlanMergeTargets(parts []PlanMergePart) bool {
	return slices.ContainsFunc(parts, func(part PlanMergePart) bool {
		return len(part.RequiredChecks) > 0 || len(part.Paths) > 0
	})
}

func PlanMergeWarnings(repo gitcheck.Repository, parts []PlanMergePart) []openspec.PlanPreflightWarning {
	if !hasPlanMergeTargets(parts) {
		return nil
	}
	return loadPlanMergePolicy(repo).warnings(repo.Key, parts)
}

func (policy planMergePolicy) warnings(repoKey string, parts []PlanMergePart) []openspec.PlanPreflightWarning {
	path := "VRN_MERGE_CHECKS"
	if merge.IsLocalProject(repoKey) {
		path = "~/.vernier/merge-checks/" + repoKey + ".json"
	}
	var registered []string
	if policy.err == nil {
		registered, _, _ = merge.RegisteredCheckNames(policy.checks)
	}
	var warnings []openspec.PlanPreflightWarning
	for _, part := range parts {
		for _, scenario := range part.RequiredChecks {
			if policy.err == nil && merge.MatchCheck(policy.checks, scenario) != merge.CheckMissing {
				continue
			}
			message := fmt.Sprintf("Для сценария «%s» нужна разрешённая команда A4.", scenario)
			suggestion := "Проверьте точное имя сценария через vrn agent merge-checks list или в локальной настройке проекта / VRN_MERGE_CHECKS."
			var candidates []string
			if policy.err != nil {
				message = fmt.Sprintf("Не удалось проверить команду A4 для сценария «%s». %s", scenario, policy.err)
				suggestion = "Проверьте точное имя сценария в локальной настройке проекта или VRN_MERGE_CHECKS."
			} else if len(registered) > 0 {
				candidates = SuggestMergeCheckNames(scenario, registered, 3)
				if len(candidates) > 0 {
					suggestion = fmt.Sprintf("Возможно, имелось в виду: %s. Проверьте точное имя сценария через vrn agent merge-checks list.", strings.Join(candidates, ", "))
				}
			}
			warnings = append(warnings, openspec.PlanPreflightWarning{
				Code: "merge_check_unavailable", Part: part.Key, Path: path, Message: message,
				Suggestion: suggestion, Candidates: candidates,
			})
		}
		if policy.err == nil && len(policy.checks) > 0 && len(part.Paths) > 0 {
			for _, v := range mergepolicy.ValidateNamedHoldoutPlanPaths(policy.checks, part.Paths) {
				warnings = append(warnings, openspec.PlanPreflightWarning{
					Code:       ProtectedPathConflictCode,
					Part:       part.Key,
					Path:       v.ViolatedPath,
					Message:    fmt.Sprintf("Защищённый путь A4: %s-проверка «%s» запрещает изменять %s (совпадение с %s).", v.Kind, v.CheckName, v.ViolatedPath, v.Pattern),
					Suggestion: fmt.Sprintf("Уберите %s из -path плана: защищённые пути %s-проверок нельзя изменять в рамках задачи.", v.ViolatedPath, v.Kind),
				})
			}
		}
	}
	return warnings
}

type scoredMergeCheckName struct {
	name  string
	score int
}

func SuggestMergeCheckNames(scenario string, registered []string, limit int) []string {
	target := strings.ToLower(strings.TrimSpace(scenario))
	if target == "" || len(registered) == 0 || limit <= 0 {
		return nil
	}
	targetTokens := mergeCheckTokens(target)
	targetRunes := []rune(target)
	maxDist := max(2, len(targetRunes)/3)
	var scored []scoredMergeCheckName
	for _, name := range registered {
		cand := strings.ToLower(strings.TrimSpace(name))
		if cand == "" {
			continue
		}
		if score, ok := scoreMergeCheckCandidate(target, targetRunes, targetTokens, cand, maxDist); ok {
			scored = append(scored, scoredMergeCheckName{name: name, score: score})
		}
	}
	if len(scored) == 0 {
		return nil
	}
	slices.SortFunc(scored, func(a, b scoredMergeCheckName) int {
		if a.score != b.score {
			return a.score - b.score
		}
		return strings.Compare(a.name, b.name)
	})
	if len(scored) > limit {
		scored = scored[:limit]
	}
	out := make([]string, len(scored))
	for i, item := range scored {
		out[i] = item.name
	}
	return out
}

func scoreMergeCheckCandidate(target string, targetRunes []rune, targetTokens map[string]struct{}, cand string, maxDist int) (int, bool) {
	if target == cand {
		return 0, true
	}
	if strings.HasPrefix(cand, target) || strings.HasPrefix(target, cand) {
		return 10 + absDiffInt(len(cand), len(target)), true
	}
	if strings.Contains(cand, target) || strings.Contains(target, cand) {
		return 20 + absDiffInt(len(cand), len(target)), true
	}
	candTokens := mergeCheckTokens(cand)
	shared := 0
	for tok := range targetTokens {
		if _, ok := candTokens[tok]; ok {
			shared++
		}
	}
	if shared >= 2 || (shared == 1 && (len(targetTokens) == 1 || len(candTokens) <= 2)) {
		unmatched := (len(targetTokens) - shared) + (len(candTokens) - shared)
		return 40 + unmatched*10 - shared*3, true
	}
	candRunes := []rune(cand)
	if absDiffInt(len(targetRunes), len(candRunes)) <= maxDist {
		if dist := openspec.LevenshteinDistance(targetRunes, candRunes); dist <= maxDist {
			return 100 + dist, true
		}
	}
	return 0, false
}

func mergeCheckTokens(s string) map[string]struct{} {
	parts := strings.FieldsFunc(s, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	out := make(map[string]struct{}, len(parts))
	for _, p := range parts {
		if p != "" {
			out[p] = struct{}{}
		}
	}
	return out
}

func absDiffInt(a, b int) int {
	if a < b {
		return b - a
	}
	return a - b
}

func planMergePartsFromCriteria(rows []action.Criteria) []PlanMergePart {
	parts := make([]PlanMergePart, 0, len(rows))
	for i, row := range rows {
		if len(row.RequiredChecks) == 0 && len(row.Paths) == 0 {
			continue
		}
		var checks []string
		if len(row.RequiredChecks) > 0 {
			var err error
			checks, err = openspec.NormalizeRequiredChecks(row.RequiredChecks)
			if err != nil {
				checks = row.RequiredChecks
			}
		}
		if len(checks) == 0 && len(row.Paths) == 0 {
			continue
		}
		parts = append(parts, PlanMergePart{
			Key:            "R" + strconv.Itoa(i+1),
			Paths:          slices.Clone(row.Paths),
			RequiredChecks: checks,
		})
	}
	return parts
}

func (a *Service) ProposalPlanMergeWarnings(c action.Command) []openspec.PlanPreflightWarning {
	if a == nil || c.Private || c.ID > 0 {
		return nil
	}
	rows := c.Rows
	if len(rows) == 0 && strings.Contains(c.Body, "vrn-plan") {
		extracted, found, err := a.ExtractProposalPlanDraft(c.Body)
		if err == nil && found {
			rows = extracted
		}
	}
	parts := planMergePartsFromCriteria(rows)
	if !hasPlanMergeTargets(parts) {
		return nil
	}
	repoKey := strings.TrimSpace(c.Repo)
	if repoKey == "" {
		repoKey = a.Project
	}
	repo, ok := a.Repos[repoKey]
	if !ok {
		return nil
	}
	return PlanMergeWarnings(repo, parts)
}

func AnnotatePlanMergeWarnings(raw json.RawMessage, repos map[string]gitcheck.Repository) (json.RawMessage, error) {
	doc, tasks, err := planMergeSnapshot(raw)
	if err != nil {
		return nil, err
	}
	policies := make(map[string]planMergePolicy)
	changed := false
	for i, taskRaw := range tasks {
		var task planMergeTask
		if err := json.Unmarshal(taskRaw, &task); err != nil {
			return nil, err
		}
		repo, ok := repos[task.Repo]
		if !ok || task.Request == 0 || task.State == "evidence_complete" || task.State == "cancelled" || task.State == "superseded" || !hasPlanMergeTargets(task.Parts) {
			continue
		}
		policy, cached := policies[task.Repo]
		if !cached {
			policy = loadPlanMergePolicy(repo)
			policies[task.Repo] = policy
		}
		warnings := policy.warnings(repo.Key, task.Parts)
		if len(warnings) == 0 {
			continue
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(taskRaw, &fields); err != nil {
			return nil, err
		}
		encoded, err := json.Marshal(warnings)
		if err != nil {
			return nil, err
		}
		fields["merge_check_warnings"] = encoded
		tasks[i], err = json.Marshal(fields)
		if err != nil {
			return nil, err
		}
		changed = true
	}
	if !changed {
		return raw, nil
	}
	doc["tasks"], err = json.Marshal(tasks)
	if err != nil {
		return nil, err
	}
	return json.Marshal(doc)
}

func planMergeSnapshot(raw json.RawMessage) (map[string]json.RawMessage, []json.RawMessage, error) {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, nil, err
	}
	var tasks []json.RawMessage
	if value := doc["tasks"]; value != nil {
		if err := json.Unmarshal(value, &tasks); err != nil {
			return nil, nil, err
		}
	}
	return doc, tasks, nil
}

func (a *Service) ApprovedPlanMergeWarnings(ctx context.Context, taskID string, request int64) []openspec.PlanPreflightWarning {
	meta, err := dbgen.New(a.DB).ReviewArtifactGetRequestMeta(ctx, request)
	if err != nil {
		slog.WarnContext(ctx, "cannot inspect approved plan request for L4 diagnostics", "request", request, "error", err)
		return nil
	}
	if meta.PartKey != "" {
		return nil
	}
	return a.CurrentPlanMergeWarnings(ctx, taskID, request)
}

func (a *Service) CurrentPlanMergeWarnings(ctx context.Context, taskID string, request int64) []openspec.PlanPreflightWarning {
	if a == nil || a.DB == nil || strings.TrimSpace(taskID) == "" || request <= 0 {
		return nil
	}
	row, err := dbgen.New(a.DB).MailGetTaskDetailJSON(ctx, dbgen.MailGetTaskDetailJSONParams{
		TaskID: taskID,
	})
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			slog.WarnContext(ctx, "cannot read task detail for L4 plan diagnostics", "task", taskID, "request", request, "error", err)
		}
		return nil
	}
	var task planMergeTask
	if err := json.Unmarshal(row.Task, &task); err != nil {
		slog.WarnContext(ctx, "cannot decode task detail for L4 plan diagnostics", "task", taskID, "request", request, "error", err)
		return nil
	}
	if task.ID == taskID && task.Request == request {
		if repo, ok := a.Repos[task.Repo]; ok {
			return PlanMergeWarnings(repo, task.Parts)
		}
	}
	return nil
}
