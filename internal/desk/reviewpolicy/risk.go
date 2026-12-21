package reviewpolicy

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/riskpath"
	"vernier/internal/gitcheck"
)

type RiskTier = deskkit.RiskTier

const (
	RiskLow    = deskkit.RiskLow
	RiskMedium = deskkit.RiskMedium
	RiskHigh   = deskkit.RiskHigh
)

// ReviewRoute indicates the recommended review rigor corresponding to a RiskTier.
type ReviewRoute string

const (
	RouteLightweight ReviewRoute = "lightweight"
	RouteStandard    ReviewRoute = "standard"
	RouteStrict      ReviewRoute = "strict"
)

const (
	riskLowMaxFiles  = 5
	riskLowMaxLines  = 200
	riskHighMinFiles = 10
	RiskHighMinLines = 500
)

// RiskProfile describes the deterministic risk classification and review routing metadata
// for a set of changed paths and line count.
type RiskProfile struct {
	MeasuredFiles       int         `json:"measured_files,omitempty"`
	Added               int         `json:"added,omitempty"`
	Removed             int         `json:"removed,omitempty"`
	BuiltPaths          []string    `json:"built_paths,omitempty"`
	UnmeasuredPaths     []string    `json:"unmeasured_paths,omitempty"`
	Source              string      `json:"source"`
	Tier                RiskTier    `json:"tier"`
	Route               ReviewRoute `json:"route"`
	LightweightEligible bool        `json:"lightweight_eligible"`
	FileCount           int         `json:"file_count"`
	ChangedLines        int         `json:"changed_lines"`
	Reasons             []string    `json:"reasons"`
	PolicyProfile       string      `json:"policy_profile,omitempty"`
	PolicyLevel         string      `json:"policy_level,omitempty"`
	MatchedRules        []string    `json:"matched_rules,omitempty"`
}

// AssessRisk deterministically classifies a change into low/medium/high risk and
// lightweight/standard/strict review route without bypassing mandatory A2/A4 gates.
func AssessRisk(paths []string, changedLines int) RiskProfile {
	return AssessRiskWithPolicy(paths, changedLines, DefaultRiskPolicy())
}

// AssessRiskWithPolicy evaluates paths and changed lines under the given RiskPolicy,
// enforcing built-in security floor rules and fail-closed escalation on invalid policies.
func AssessRiskWithPolicy(paths []string, changedLines int, policy RiskPolicy) RiskProfile {
	if changedLines < 0 {
		changedLines = 0
	}
	eff := policy.Effective()
	norm := riskpath.Normalize(paths)
	profile := RiskProfile{
		Source:        "plan",
		FileCount:     len(norm),
		ChangedLines:  changedLines,
		PolicyProfile: eff.Profile,
		PolicyLevel:   "A2",
	}

	if eff.Invalid {
		profile.Tier = RiskHigh
		profile.Route = RouteStrict
		profile.PolicyProfile = FailClosedPolicyProfile
		profile.PolicyLevel = "A3"
		profile.MatchedRules = []string{"policy:invalid"}
		profile.Reasons = []string{
			fmt.Sprintf("Ошибка политики %s (fail-closed эскалация): %s", RepoPolicyRelPath, eff.ParseError),
		}
		return profile
	}

	if len(norm) == 0 {
		if changedLines > eff.Thresholds.HighMinLines {
			profile.Tier = RiskHigh
			profile.Route = RouteStrict
			profile.PolicyLevel = "A3"
			profile.Reasons = []string{
				fmt.Sprintf("Объём изменений превышает порог строгого ревью (%d > %d %s).", changedLines, eff.Thresholds.HighMinLines, pluralRu(eff.Thresholds.HighMinLines, "строки", "строк", "строк")),
			}
			return profile
		}
		profile.Tier = RiskMedium
		profile.Route = RouteStandard
		profile.Reasons = []string{
			"Список затронутых путей пуст; выбран стандартный маршрут ревью.",
		}
		return profile
	}

	return assessNormalizedPathsWithPolicy(profile, norm, eff)
}

func assessNormalizedPathsWithPolicy(profile RiskProfile, norm []string, eff RiskPolicy) RiskProfile {
	matches := eff.matchRules(norm)
	var highReasons []string
	var mediumReasons []string
	var matchedRuleNames []string
	minTier := RiskLow
	level := "A2"

	for _, m := range matches {
		matchedRuleNames = append(matchedRuleNames, m.Rule.Name)
		if m.Rule.Level != "" {
			level = MaxPolicyLevel(level, m.Rule.Level)
		}
		reasonText := m.Rule.Reason
		if reasonText == "" {
			reasonText = fmt.Sprintf("Сработало правило политики %s", m.Rule.Name)
		}
		fullReason := fmt.Sprintf("%s (%s).", reasonText, strings.Join(m.Paths, ", "))
		switch m.Rule.Tier {
		case RiskHigh:
			minTier = RiskHigh
			highReasons = append(highReasons, fullReason)
		case RiskMedium:
			if minTier != RiskHigh {
				minTier = RiskMedium
			}
			mediumReasons = append(mediumReasons, fullReason)
		}
	}

	if profile.FileCount > eff.Thresholds.HighMinFiles {
		highReasons = append(highReasons, fmt.Sprintf("Затронуто более %d %s (%d).", eff.Thresholds.HighMinFiles, pluralRu(eff.Thresholds.HighMinFiles, "файла", "файлов", "файлов"), profile.FileCount))
	}
	if profile.ChangedLines > eff.Thresholds.HighMinLines {
		highReasons = append(highReasons, fmt.Sprintf("Объём изменений превышает %d %s (%d).", eff.Thresholds.HighMinLines, pluralRu(eff.Thresholds.HighMinLines, "строку", "строки", "строк"), profile.ChangedLines))
	}

	profile.MatchedRules = matchedRuleNames
	if len(highReasons) > 0 || minTier == RiskHigh {
		profile.Tier = RiskHigh
		profile.Route = RouteStrict
		profile.PolicyLevel = MaxPolicyLevel(level, "A3")
		profile.Reasons = highReasons
		return profile
	}

	allLow := minTier == RiskLow
	for _, p := range norm {
		if !riskpath.LowRisk(p) {
			allLow = false
			break
		}
	}

	if allLow && profile.FileCount <= eff.Thresholds.LowMaxFiles && profile.ChangedLines <= eff.Thresholds.LowMaxLines {
		profile.Tier = RiskLow
		profile.Route = RouteLightweight
		profile.LightweightEligible = true
		profile.PolicyLevel = level
		profile.Reasons = []string{
			fmt.Sprintf("Затронуты только документация, тесты или текстовые артефакты OpenSpec в пределах порога (файлов: %d/%d, строк: %d/%d); допустим облегчённый маршрут ревью.", profile.FileCount, eff.Thresholds.LowMaxFiles, profile.ChangedLines, eff.Thresholds.LowMaxLines),
		}
		return profile
	}

	profile.Tier = RiskMedium
	profile.Route = RouteStandard
	profile.PolicyLevel = level
	if len(mediumReasons) > 0 {
		profile.Reasons = mediumReasons
	} else if allLow {
		profile.Reasons = []string{
			fmt.Sprintf("Документация/тесты/OpenSpec выходят за порог облегчённого маршрута (%d %s, %d %s при лимите %d/%d); выбран стандартный маршрут ревью.", profile.FileCount, pluralRu(profile.FileCount, "файл", "файла", "файлов"), profile.ChangedLines, pluralRu(profile.ChangedLines, "строка", "строки", "строк"), eff.Thresholds.LowMaxFiles, eff.Thresholds.LowMaxLines),
		}
	} else {
		profile.Reasons = []string{
			fmt.Sprintf("Затронут рабочий код вне критичных контуров (%d %s, %d %s); выбран стандартный маршрут ревью.", profile.FileCount, pluralRu(profile.FileCount, "файл", "файла", "файлов"), profile.ChangedLines, pluralRu(profile.ChangedLines, "строка", "строки", "строк")),
		}
	}
	return profile
}

type riskSnapshot struct {
	Tasks []riskTask `json:"tasks"`
}

type riskTask struct {
	ID           string       `json:"id"`
	State        string       `json:"state"`
	ClosedStatus string       `json:"closed_status"`
	Plan         int          `json:"plan"`
	Request      int64        `json:"request"`
	Parts        []riskPart   `json:"parts"`
	History      []riskReview `json:"history"`
}

type riskPart struct {
	Key     string   `json:"key"`
	Paths   []string `json:"paths"`
	Request int64    `json:"request"`
}

type riskReview struct {
	Profile *RiskProfile      `json:"result_risk"`
	Commits map[string]string `json:"commits"`
	ID      int64             `json:"id"`
	Plan    int               `json:"plan"`
	Key     string            `json:"key"`
	Body    string            `json:"body"`
	Paths   []string          `json:"paths"`
}

type riskPlanRow struct {
	Paths []string `json:"Paths"`
}

// ComputeRisks parses desk state JSON and deterministically computes RiskProfile
// entries keyed by "task:<id>" and "review:<id>" using DefaultRiskPolicy.
// Invalid or empty state JSON yields an empty map and never fails /api/state.
func ComputeRisks(data json.RawMessage) map[string]RiskProfile {
	return ComputeRisksWithPolicy(data, DefaultRiskPolicy())
}

// ComputeRisksWithPolicy computes task and review RiskProfile entries for active tasks using the given RiskPolicy.
func ComputeRisksWithPolicy(data json.RawMessage, policy RiskPolicy) map[string]RiskProfile {
	out := map[string]RiskProfile{}
	var snap riskSnapshot
	if len(data) == 0 || json.Unmarshal(data, &snap) != nil {
		return out
	}
	eff := policy.Effective()

	for _, t := range snap.Tasks {
		if isClosedRiskTask(t.State, t.ClosedStatus) {
			continue
		}
		computeTaskRisks(out, t, eff)
	}

	return out
}

// ComputeSingleTaskRisksWithPolicy computes task and review RiskProfile entries for a single task JSON object,
// including closed tasks when requested via a dedicated detail endpoint.
func ComputeSingleTaskRisksWithPolicy(taskData json.RawMessage, policy RiskPolicy) map[string]RiskProfile {
	out := map[string]RiskProfile{}
	var task riskTask
	if len(taskData) == 0 || json.Unmarshal(taskData, &task) != nil {
		return out
	}
	computeTaskRisks(out, task, policy.Effective())
	return out
}

func isClosedRiskTask(state, closedStatus string) bool {
	if strings.TrimSpace(closedStatus) != "" {
		return true
	}
	switch strings.TrimSpace(state) {
	case "evidence_complete", "cancelled", "superseded", "closed", "done", "merged":
		return true
	default:
		return false
	}
}

func computeTaskRisks(out map[string]RiskProfile, t riskTask, eff RiskPolicy) {
	partPaths := make(map[string][]string, len(t.Parts))
	var taskPaths []string
	for _, p := range t.Parts {
		norm := riskpath.Normalize(p.Paths)
		if len(norm) == 0 {
			continue
		}
		if p.Key != "" {
			partPaths[p.Key] = norm
		}
		taskPaths = append(taskPaths, norm...)
	}
	taskPaths = riskpath.Normalize(taskPaths)

	if t.ID != "" && (len(taskPaths) > 0 || eff.Invalid) {
		out["task:"+t.ID] = AssessRiskWithPolicy(taskPaths, 0, eff)
	}
	if t.Request > 0 && (len(taskPaths) > 0 || eff.Invalid) {
		out["review:"+strconv.FormatInt(t.Request, 10)] = AssessRiskWithPolicy(taskPaths, 0, eff)
	}
	for _, p := range t.Parts {
		if p.Request > 0 {
			if paths := partPaths[p.Key]; len(paths) > 0 || eff.Invalid {
				out["review:"+strconv.FormatInt(p.Request, 10)] = AssessRiskWithPolicy(paths, 0, eff)
			}
		}
	}

	planRowPaths := make(map[int][][]string)
	for _, r := range t.History {
		if r.Key != "" || strings.TrimSpace(r.Body) == "" {
			continue
		}
		if rows := parsePlanBodyPaths(r.Body); len(rows) > 0 {
			planRowPaths[r.Plan] = rows
		}
	}

	for _, r := range t.History {
		if r.ID <= 0 {
			continue
		}
		paths := resolveReviewRiskPaths(t, r, taskPaths, partPaths, planRowPaths)
		key := "review:" + strconv.FormatInt(r.ID, 10)
		switch {
		case r.Key != "" && r.Profile != nil:
			out[key] = ReconcileCachedResultRisk(*r.Profile, paths, eff)
		case r.Key != "" && len(r.Commits) > 0:
			out[key] = ResultRiskWithPolicy(gitcheck.DiffStats{Paths: paths, Unknown: true}, eff)
		case len(paths) > 0 || eff.Invalid:
			out[key] = AssessRiskWithPolicy(paths, 0, eff)
		}
	}
	// The task keeps the strictest current assessment, never an obsolete version.
	for _, part := range t.Parts {
		if t.ID == "" || part.Request <= 0 {
			continue
		}
		current, ok := out["review:"+strconv.FormatInt(part.Request, 10)]
		if !ok || current.Source == "plan" {
			continue
		}
		key := "task:" + t.ID
		prior := out[key]
		if current.Tier == RiskHigh || prior.Tier != RiskHigh && (current.Tier == RiskMedium || prior.Tier != RiskMedium) {
			out[key] = current
		}
	}
}

func resolveReviewRiskPaths(t riskTask, r riskReview, taskPaths []string, partPaths map[string][]string, planRowPaths map[int][][]string) []string {
	var paths []string
	switch {
	case len(r.Paths) > 0:
		paths = r.Paths
	case r.Key == "":
		if rows, ok := planRowPaths[r.Plan]; ok {
			for _, row := range rows {
				paths = append(paths, row...)
			}
		}
		if len(paths) == 0 && (r.Plan == t.Plan || r.ID == t.Request) {
			paths = taskPaths
		}
	default:
		if r.Plan == t.Plan && len(partPaths[r.Key]) > 0 {
			paths = partPaths[r.Key]
		} else if idx, ok := parsePartIndex(r.Key); ok {
			if rows, ok := planRowPaths[r.Plan]; ok && idx >= 0 && idx < len(rows) {
				paths = rows[idx]
			}
		}
	}
	return riskpath.Normalize(paths)
}

func parsePlanBodyPaths(body string) [][]string {
	trimmed := strings.TrimSpace(body)
	if !strings.HasPrefix(trimmed, "[") {
		return nil
	}
	var rows []riskPlanRow
	if err := json.Unmarshal([]byte(trimmed), &rows); err != nil || len(rows) == 0 {
		return nil
	}
	out := make([][]string, len(rows))
	anyPaths := false
	for i, r := range rows {
		norm := riskpath.Normalize(r.Paths)
		if len(norm) > 0 {
			anyPaths = true
			out[i] = norm
		}
	}
	if !anyPaths {
		return nil
	}
	return out
}

func parsePartIndex(key string) (int, bool) {
	if len(key) < 2 || (key[0] != 'R' && key[0] != 'r') {
		return 0, false
	}
	n, err := strconv.Atoi(key[1:])
	if err != nil || n <= 0 {
		return 0, false
	}
	return n - 1, true
}

func riskTierRank(tier RiskTier) int {
	switch tier {
	case RiskLow:
		return 1
	case RiskMedium:
		return 2
	case RiskHigh:
		return 3
	default:
		return 0
	}
}

func mergeUniqueStrings(a, b []string) []string {
	if len(a) == 0 && len(b) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(a)+len(b))
	out := make([]string, 0, len(a)+len(b))
	for _, list := range [][]string{a, b} {
		for _, s := range list {
			if s == "" {
				continue
			}
			if _, ok := seen[s]; !ok {
				seen[s] = struct{}{}
				out = append(out, s)
			}
		}
	}
	return out
}

func ReconcileCachedResultRisk(cached RiskProfile, paths []string, eff RiskPolicy) RiskProfile {
	evalPaths := make([]string, 0, len(paths)+len(cached.BuiltPaths)+len(cached.UnmeasuredPaths))
	evalPaths = append(evalPaths, paths...)
	evalPaths = append(evalPaths, cached.BuiltPaths...)
	evalPaths = append(evalPaths, cached.UnmeasuredPaths...)
	evalPaths = riskpath.Normalize(evalPaths)

	reassessed := AssessRiskWithPolicy(evalPaths, cached.ChangedLines, eff)
	actualFiles := max(cached.FileCount, cached.MeasuredFiles, reassessed.FileCount)
	if !eff.Invalid {
		if actualFiles > eff.Thresholds.HighMinFiles && reassessed.Tier != RiskHigh {
			reassessed.Tier = RiskHigh
			reassessed.Route = RouteStrict
			reassessed.LightweightEligible = false
			reassessed.PolicyLevel = MaxPolicyLevel(reassessed.PolicyLevel, "A3")
			reassessed.Reasons = append(reassessed.Reasons, fmt.Sprintf("Затронуто более %d %s (%d).", eff.Thresholds.HighMinFiles, pluralRu(eff.Thresholds.HighMinFiles, "файла", "файлов", "файлов"), actualFiles))
		} else if actualFiles > eff.Thresholds.LowMaxFiles && reassessed.Tier == RiskLow {
			reassessed.Tier = RiskMedium
			reassessed.Route = RouteStandard
			reassessed.LightweightEligible = false
			reassessed.Reasons = []string{
				fmt.Sprintf("Документация/тесты/OpenSpec выходят за порог облегчённого маршрута (%d %s, %d %s при лимите %d/%d); выбран стандартный маршрут ревью.", actualFiles, pluralRu(actualFiles, "файл", "файла", "файлов"), cached.ChangedLines, pluralRu(cached.ChangedLines, "строка", "строки", "строк"), eff.Thresholds.LowMaxFiles, eff.Thresholds.LowMaxLines),
			}
		}
	}

	out := cached
	out.FileCount = actualFiles
	out.PolicyLevel = MaxPolicyLevel(cached.PolicyLevel, reassessed.PolicyLevel)
	out.MatchedRules = mergeUniqueStrings(cached.MatchedRules, reassessed.MatchedRules)

	if eff.Invalid || riskTierRank(reassessed.Tier) > riskTierRank(cached.Tier) {
		out.Tier = reassessed.Tier
		out.Route = reassessed.Route
		out.LightweightEligible = reassessed.LightweightEligible
		out.PolicyProfile = reassessed.PolicyProfile
		out.Reasons = reassessed.Reasons
		return out
	}
	if riskTierRank(reassessed.Tier) == riskTierRank(cached.Tier) {
		if reassessed.PolicyProfile != "" {
			out.PolicyProfile = reassessed.PolicyProfile
		}
		if !reassessed.LightweightEligible {
			out.LightweightEligible = false
		}
		if len(out.Reasons) == 0 {
			out.Reasons = reassessed.Reasons
		}
	} else if out.PolicyProfile == "" {
		out.PolicyProfile = reassessed.PolicyProfile
	}
	return out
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
