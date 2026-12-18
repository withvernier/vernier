package desk

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"vernier/internal/desk/dbgen"
)

const returnCodeReview = "review_return"

type dayPriorityItem struct {
	Level string `json:"level"`
	Kind  string `json:"kind"`
	Task  string `json:"task,omitempty"`
	Part  string `json:"part,omitempty"`
	Title string `json:"title"`
	URL   string `json:"url"`
}

type dayActiveRunItem struct {
	RunID      int64   `json:"run_id"`
	Task       string  `json:"task"`
	Part       string  `json:"part"`
	Branch     string  `json:"branch"`
	Holder     string  `json:"holder"`
	TokensIn   int64   `json:"tokens_in"`
	TokensOut  int64   `json:"tokens_out"`
	DurationMS int64   `json:"duration_ms"`
	CostUSD    float64 `json:"cost_usd"`
}

type dayMergeItem struct {
	Task       string `json:"task"`
	SHA        string `json:"sha"`
	Branch     string `json:"branch"`
	RecordedAt string `json:"recorded_at"`
}

type dayMergesSummary struct {
	CompletedCount int            `json:"completed_count"`
	Recent         []dayMergeItem `json:"recent"`
}

type dayZoneCounts struct {
	Confirmed  int `json:"confirmed"`
	Private    int `json:"private"`
	Derived    int `json:"derived"`
	TotalBlobs int `json:"total_blobs"`
}

type dayOOBCommit struct {
	ID                 int64            `json:"id"`
	Repo               string           `json:"repo"`
	Branch             string           `json:"branch"`
	CommitSHA          string           `json:"commit_sha"`
	Author             string           `json:"author"`
	Subject            string           `json:"subject"`
	Files              []string         `json:"files,omitempty"`
	AffectedC4         []string         `json:"affected_c4,omitempty"`
	AffectedSpecs      []string         `json:"affected_specs,omitempty"`
	AffectedADRs       []string         `json:"affected_adrs,omitempty"`
	ActiveTaskOverlaps []oobTaskOverlap `json:"active_task_overlaps,omitempty"`
	ReflexionOK        *bool            `json:"reflexion_ok,omitempty"`
	LetterID           *int64           `json:"letter_id,omitempty"`
	Status             string           `json:"status"`
	DetectedAt         string           `json:"detected_at"`
}

type daySummaryResponse struct {
	Date           string                `json:"date"`
	Rev            int64                 `json:"rev"`
	Priorities     []dayPriorityItem     `json:"priorities"`
	ActiveRuns     []dayActiveRunItem    `json:"active_runs"`
	Telemetry      telemetryTotals       `json:"telemetry"`
	Merges         dayMergesSummary      `json:"merges"`
	Zones          dayZoneCounts         `json:"zones"`
	OutOfBand      []dayOOBCommit        `json:"out_of_band,omitempty"`
	OutOfBandCount int                   `json:"out_of_band_count,omitempty"`
	ReturnCodes    ReturnCodeBreakdown   `json:"return_codes"`
	StageLatencies StageLatencyBreakdown `json:"stage_latencies"`
}

func (a *App) buildDaySummary(ctx context.Context) (daySummaryResponse, error) {
	rev, err := dbgen.New(a.db).GetDeskRev(ctx)
	if err != nil {
		return daySummaryResponse{}, err
	}

	priorities, err := a.dayPriorities(ctx)
	if err != nil {
		return daySummaryResponse{}, err
	}
	activeRuns, err := a.dayActiveRuns(ctx)
	if err != nil {
		return daySummaryResponse{}, err
	}
	telTotals, err := a.dayTelemetryTotals(ctx)
	if err != nil {
		return daySummaryResponse{}, err
	}
	merges, err := a.dayMerges(ctx)
	if err != nil {
		return daySummaryResponse{}, err
	}
	zones, err := a.dayZones(ctx)
	if err != nil {
		return daySummaryResponse{}, err
	}
	oob, oobCount, err := a.dayOutOfBand(ctx)
	if err != nil {
		return daySummaryResponse{}, err
	}
	returnCodes, stageLatencies, err := a.loadDeskReturnAndStageStats(ctx, time.Time{})
	if err != nil {
		return daySummaryResponse{}, err
	}

	return daySummaryResponse{
		Date:           time.Now().UTC().Format("2006-01-02"),
		Rev:            rev,
		Priorities:     priorities,
		ActiveRuns:     activeRuns,
		Telemetry:      telTotals,
		Merges:         merges,
		Zones:          zones,
		OutOfBand:      oob,
		OutOfBandCount: oobCount,
		ReturnCodes:    returnCodes,
		StageLatencies: stageLatencies,
	}, nil
}

func (a *App) dayPriorities(ctx context.Context) ([]dayPriorityItem, error) {
	priorities := make([]dayPriorityItem, 0)
	var err error
	if priorities, err = a.appendDayCriticalPriorities(ctx, priorities); err != nil {
		return nil, err
	}
	if priorities, err = a.appendDayReviewPriorities(ctx, priorities); err != nil {
		return nil, err
	}
	return a.appendDayQuestionPriorities(ctx, priorities)
}

func (a *App) appendDayCriticalPriorities(ctx context.Context, priorities []dayPriorityItem) ([]dayPriorityItem, error) {
	rows, err := dbgen.New(a.db).DayListCriticalPriorities(ctx)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		priorities = append(priorities, dayPriorityItem{
			Level: "L3",
			Kind:  "critical",
			Task:  fmt.Sprintf("VRN-%d", r.Number),
			Part:  r.Part,
			Title: r.ChangeText,
			URL:   fmt.Sprintf("#msg-%d", r.LetterID),
		})
	}
	return priorities, nil
}

func (a *App) appendDayReviewPriorities(ctx context.Context, priorities []dayPriorityItem) ([]dayPriorityItem, error) {
	rows, err := dbgen.New(a.db).DayListReviewPriorities(ctx)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		priorities = append(priorities, dayPriorityItem{
			Level: "L2",
			Kind:  r.Kind,
			Task:  fmt.Sprintf("VRN-%d", r.Number),
			Part:  r.Part,
			Title: r.Title,
			URL:   fmt.Sprintf("#review-%d", r.ID),
		})
	}
	return priorities, nil
}

func (a *App) appendDayQuestionPriorities(ctx context.Context, priorities []dayPriorityItem) ([]dayPriorityItem, error) {
	excludePrivate := !principalFromContext(ctx).IsOperator()
	rows, err := dbgen.New(a.db).DayListQuestionPriorities(ctx, excludePrivate)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		priorities = append(priorities, dayPriorityItem{
			Level: "L1",
			Kind:  "question",
			Task:  fmt.Sprintf("VRN-%d", r.Number),
			Title: r.Title,
			URL:   fmt.Sprintf("#msg-%d", r.LetterID),
		})
	}
	return priorities, nil
}

func (a *App) dayActiveRuns(ctx context.Context) ([]dayActiveRunItem, error) {
	rows, err := dbgen.New(a.db).DayListActiveRuns(ctx)
	if err != nil {
		return nil, err
	}
	activeRuns := make([]dayActiveRunItem, 0, len(rows))
	for _, r := range rows {
		activeRuns = append(activeRuns, dayActiveRunItem{
			RunID:      r.ID,
			Task:       fmt.Sprintf("VRN-%d", r.Number),
			Part:       r.Part,
			Branch:     r.Branch,
			Holder:     r.Holder,
			TokensIn:   r.TokensIn,
			TokensOut:  r.TokensOut,
			DurationMS: r.DurationMs,
			CostUSD:    roundUSD(r.CostUsd),
		})
	}
	return activeRuns, nil
}

func (a *App) dayTelemetryTotals(ctx context.Context) (telemetryTotals, error) {
	row, err := dbgen.New(a.db).DayGetTelemetryTotals(ctx)
	if err != nil {
		return telemetryTotals{}, err
	}
	return telemetryTotals{
		Records:    int(row.Records),
		TokensIn:   row.TokensIn,
		TokensOut:  row.TokensOut,
		DurationMS: row.DurationMs,
		CostUSD:    roundUSD(row.CostUsd),
	}, nil
}

func (a *App) dayMerges(ctx context.Context) (dayMergesSummary, error) {
	q := dbgen.New(a.db)
	count, err := q.DayCountGitProofs(ctx)
	if err != nil {
		return dayMergesSummary{}, err
	}
	rows, err := q.DayListRecentMerges(ctx)
	if err != nil {
		return dayMergesSummary{}, err
	}
	merges := dayMergesSummary{
		CompletedCount: int(count),
		Recent:         make([]dayMergeItem, 0, len(rows)),
	}
	for _, r := range rows {
		merges.Recent = append(merges.Recent, dayMergeItem{
			Task:       fmt.Sprintf("VRN-%d", r.Number),
			SHA:        r.ReviewedCommit,
			Branch:     r.Branch,
			RecordedAt: r.ObservedAt.UTC().Format(time.RFC3339),
		})
	}
	return merges, nil
}

func (a *App) dayZones(ctx context.Context) (dayZoneCounts, error) {
	q := dbgen.New(a.db)
	isOperator := principalFromContext(ctx).IsOperator()
	zc, err := q.DayGetZoneCounts(ctx)
	if err != nil {
		return dayZoneCounts{}, err
	}
	zones := dayZoneCounts{
		Confirmed: int(zc.Confirmed),
		Private:   int(zc.Private),
		Derived:   int(zc.Derived),
	}
	if !isOperator {
		zones.Private = 0
		total, err := q.DayCountVisibleBlobs(ctx)
		if err != nil {
			return dayZoneCounts{}, err
		}
		zones.TotalBlobs = int(total)
		return zones, nil
	}
	total, err := q.DayCountAllBlobs(ctx)
	if err != nil {
		return dayZoneCounts{}, err
	}
	zones.TotalBlobs = int(total)
	return zones, nil
}

func (a *App) dayOutOfBand(ctx context.Context) ([]dayOOBCommit, int, error) {
	q := dbgen.New(a.db)
	total64, err := q.DayCountPendingOOBCommits(ctx)
	if err != nil {
		return nil, 0, err
	}
	total := int(total64)
	if total == 0 {
		return nil, 0, nil
	}
	rows, err := q.DayListPendingOOBCommits(ctx)
	if err != nil {
		return nil, 0, err
	}
	items := make([]dayOOBCommit, 0, len(rows))
	for _, r := range rows {
		item := dayOOBCommit{
			ID:          r.ID,
			Repo:        r.Repo,
			Branch:      r.Branch,
			CommitSHA:   r.CommitSha,
			Author:      r.Author,
			Subject:     r.Subject,
			ReflexionOK: r.ReflexionOk,
			LetterID:    r.LetterID,
			Status:      r.Status,
			DetectedAt:  r.DetectedAt.UTC().Format(time.RFC3339),
		}
		_ = json.Unmarshal(r.Files, &item.Files)
		_ = json.Unmarshal(r.AffectedC4, &item.AffectedC4)
		_ = json.Unmarshal(r.AffectedSpecs, &item.AffectedSpecs)
		_ = json.Unmarshal(r.AffectedAdrs, &item.AffectedADRs)
		_ = json.Unmarshal(r.ActiveTaskOverlaps, &item.ActiveTaskOverlaps)
		items = append(items, item)
	}
	return items, total, nil
}

func classifyReturnCode(reason string) string {
	lower := strings.ToLower(strings.TrimSpace(reason))
	switch {
	case strings.Contains(lower, l4CodeMissingCmd):
		return l4CodeMissingCmd
	case strings.Contains(lower, l4CodeDirtyEval):
		return l4CodeDirtyEval
	case strings.Contains(lower, l4CodeCheckFailed):
		return l4CodeCheckFailed
	case strings.Contains(lower, "dirty_after_eval") || strings.Contains(lower, "изменила файлы"):
		return l4CodeDirtyEval
	case strings.Contains(lower, "нужна команда в файле проекта") ||
		strings.Contains(lower, "для кода нужна проверка проекта") ||
		strings.Contains(lower, "настройте vrn_merge_checks"):
		return l4CodeMissingCmd
	case strings.Contains(lower, "не прошла (код ") ||
		(strings.Contains(lower, "проверка l4") && (strings.Contains(lower, "не прошла") || strings.Contains(lower, "exit_code="))):
		return l4CodeCheckFailed
	default:
		return returnCodeReview
	}
}

func (b *ReturnCodeBreakdown) addCode(code string) {
	b.Total++
	switch code {
	case l4CodeMissingCmd:
		b.L4MissingCmd++
	case l4CodeCheckFailed:
		b.L4CheckFailed++
	case l4CodeDirtyEval:
		b.L4DirtyEval++
	default:
		b.ReviewReturn++
	}
}

func computeStageLatencyStats(samples []int64) StageLatencyStats {
	valid := make([]int64, 0, len(samples))
	for _, v := range samples {
		if v >= 0 {
			valid = append(valid, v)
		}
	}
	if len(valid) == 0 {
		return StageLatencyStats{}
	}
	slices.Sort(valid)
	return StageLatencyStats{
		Samples: int64(len(valid)),
		P50MS:   percentileMS(valid, 0.50),
		P90MS:   percentileMS(valid, 0.90),
	}
}

func percentileMS(sorted []int64, p float64) int64 {
	n := len(sorted)
	if n == 0 {
		return 0
	}
	if n == 1 || p <= 0 {
		return sorted[0]
	}
	if p >= 1 {
		return sorted[n-1]
	}
	pos := p * float64(n-1)
	lo := int(math.Floor(pos))
	hi := int(math.Ceil(pos))
	if lo == hi {
		return sorted[lo]
	}
	frac := pos - float64(lo)
	return int64(math.Round(float64(sorted[lo]) + frac*float64(sorted[hi]-sorted[lo])))
}

type deskStateLifecycleSnap struct {
	Tasks []deskStateLifecycleTask `json:"tasks"`
}

type deskStateLifecycleTask struct {
	Number  int                       `json:"number"`
	History []deskStateLifecycleEntry `json:"history"`
}

type deskStateLifecycleEntry struct {
	ID       int64             `json:"id"`
	Plan     int               `json:"plan"`
	Key      string            `json:"key"`
	At       *time.Time        `json:"at"`
	Decision string            `json:"decision"`
	Reason   string            `json:"reason"`
	When     *time.Time        `json:"when"`
	Commits  map[string]string `json:"commits"`
}

type mergeCommitKey struct {
	number int
	part   string
	sha    string
}

type mergePartKey struct {
	number int
	part   string
}

func (a *App) loadDeskReturnAndStageStats(ctx context.Context, since time.Time) (ReturnCodeBreakdown, StageLatencyBreakdown, error) {
	if a == nil || a.db == nil {
		return ReturnCodeBreakdown{}, StageLatencyBreakdown{}, nil
	}
	var raw json.RawMessage
	if err := a.db.QueryRow(ctx, stateQuery).Scan(&raw); err != nil {
		return ReturnCodeBreakdown{}, StageLatencyBreakdown{}, err
	}
	var snap deskStateLifecycleSnap
	if err := json.Unmarshal(raw, &snap); err != nil {
		return ReturnCodeBreakdown{}, StageLatencyBreakdown{}, err
	}
	q := dbgen.New(a.db)
	mergeStart := time.Unix(0, 0).UTC()
	if !since.IsZero() {
		mergeStart = since.UTC()
	}
	mergeRows, err := q.CoordinatorJournalFactsMerges(ctx, dbgen.CoordinatorJournalFactsMergesParams{
		DayStart: mergeStart, DayEnd: time.Now().UTC().Add(24 * time.Hour),
	})
	if err != nil {
		return ReturnCodeBreakdown{}, StageLatencyBreakdown{}, err
	}
	mergeByCommit, mergeByPart := indexDeskMergeTimestamps(mergeRows)
	returns, latencies, countedReqs := aggregateDeskLifecycleStats(snap.Tasks, mergeByCommit, mergeByPart, since)
	if l4Rows, l4Err := q.AutonomyListRecentL4(ctx, 500); l4Err == nil {
		appendAutonomyL4Failures(&returns, l4Rows, countedReqs, since)
	}
	return returns, latencies, nil
}

func indexDeskMergeTimestamps(rows []dbgen.CoordinatorJournalFactsMergesRow) (map[mergeCommitKey]time.Time, map[mergePartKey]time.Time) {
	byCommit := make(map[mergeCommitKey]time.Time, len(rows))
	byPart := make(map[mergePartKey]time.Time, len(rows))
	for _, r := range rows {
		ts, part, sha := r.ObservedAt.UTC(), strings.TrimSpace(r.Part), strings.TrimSpace(r.ReviewedCommit)
		if sha != "" {
			byCommit[mergeCommitKey{number: int(r.Number), part: part, sha: sha}] = ts
		}
		pk := mergePartKey{number: int(r.Number), part: part}
		if prev, ok := byPart[pk]; !ok || ts.After(prev) {
			byPart[pk] = ts
		}
	}
	return byCommit, byPart
}

func aggregateDeskLifecycleStats(
	tasks []deskStateLifecycleTask,
	mergeByCommit map[mergeCommitKey]time.Time,
	mergeByPart map[mergePartKey]time.Time,
	since time.Time,
) (ReturnCodeBreakdown, StageLatencyBreakdown, map[int64]bool) {
	var returns ReturnCodeBreakdown
	var createdToApproved, approvedToSubmitted, submittedToDecided, decidedToMerged []int64
	countedReqs := make(map[int64]bool)
	for _, task := range tasks {
		entries := slices.Clone(task.History)
		slices.SortFunc(entries, func(a, b deskStateLifecycleEntry) int { return int(a.ID - b.ID) })
		planApproved := make(map[int]time.Time)
		firstPartSubmit := make(map[string]bool)
		for _, h := range entries {
			key := strings.TrimSpace(h.Key)
			if key == "" {
				if h.Decision == "approve" && h.At != nil && h.When != nil && !h.When.Before(*h.At) {
					if _, exists := planApproved[h.Plan]; !exists {
						planApproved[h.Plan] = h.When.UTC()
					}
					if withinStatsWindow(*h.When, since) {
						createdToApproved = append(createdToApproved, h.When.Sub(*h.At).Milliseconds())
					}
				}
				continue
			}
			partPlanID := fmt.Sprintf("%d:%s", h.Plan, key)
			if approvedAt, ok := planApproved[h.Plan]; ok && h.At != nil && !firstPartSubmit[partPlanID] && !h.At.Before(approvedAt) {
				firstPartSubmit[partPlanID] = true
				if withinStatsWindow(*h.At, since) {
					approvedToSubmitted = append(approvedToSubmitted, h.At.Sub(approvedAt).Milliseconds())
				}
			}
			if h.At != nil && h.When != nil && !h.When.Before(*h.At) && withinStatsWindow(*h.When, since) {
				submittedToDecided = append(submittedToDecided, h.When.Sub(*h.At).Milliseconds())
			}
			if h.Decision == "return" && (h.When == nil || withinStatsWindow(*h.When, since)) {
				returns.addCode(classifyReturnCode(h.Reason))
				countedReqs[h.ID] = true
			}
			if h.Decision == "approve" && h.When != nil {
				if mergedAt, ok := lookupMergeTimestamp(task.Number, key, h.Commits, mergeByCommit, mergeByPart); ok && !mergedAt.Before(*h.When) && withinStatsWindow(mergedAt, since) {
					decidedToMerged = append(decidedToMerged, mergedAt.Sub(*h.When).Milliseconds())
				}
			}
		}
	}
	return returns, StageLatencyBreakdown{
		CreatedToApproved:   computeStageLatencyStats(createdToApproved),
		ApprovedToSubmitted: computeStageLatencyStats(approvedToSubmitted),
		SubmittedToDecided:  computeStageLatencyStats(submittedToDecided),
		DecidedToMerged:     computeStageLatencyStats(decidedToMerged),
	}, countedReqs
}

func appendAutonomyL4Failures(returns *ReturnCodeBreakdown, rows []dbgen.AutonomyAuditLog, countedReqs map[int64]bool, since time.Time) {
	for _, r := range rows {
		if r.Status != "failed" || !withinStatsWindow(r.CreatedAt, since) || (r.RequestID > 0 && countedReqs[r.RequestID]) {
			continue
		}
		if code := classifyReturnCode(r.Reason); code != returnCodeReview {
			returns.addCode(code)
			if r.RequestID > 0 {
				countedReqs[r.RequestID] = true
			}
		}
	}
}

func lookupMergeTimestamp(number int, part string, commits map[string]string, byCommit map[mergeCommitKey]time.Time, byPart map[mergePartKey]time.Time) (time.Time, bool) {
	for _, sha := range commits {
		if ts, ok := byCommit[mergeCommitKey{number: number, part: part, sha: strings.TrimSpace(sha)}]; ok {
			return ts, true
		}
	}
	ts, ok := byPart[mergePartKey{number: number, part: part}]
	return ts, ok
}

func withinStatsWindow(ts, since time.Time) bool {
	return since.IsZero() || !ts.UTC().Before(since.UTC())
}
