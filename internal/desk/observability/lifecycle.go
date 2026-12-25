package observability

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

// L4Codes maps the host's merge diagnostics to report columns.
type L4Codes struct {
	MissingCmd, CheckFailed, DirtyEval string
}

// ReviewReturn identifies ordinary review requests outside the merge checks.
const ReviewReturn = "review_return"

// Classify accepts both the structured codes and reasons recorded by older versions.
func (codes L4Codes) Classify(reason string) string {
	// An absent marker would match every reason via strings.Contains.
	if codes.MissingCmd == "" || codes.DirtyEval == "" || codes.CheckFailed == "" {
		return ReviewReturn
	}
	lower := strings.ToLower(strings.TrimSpace(reason))
	switch {
	case strings.Contains(lower, codes.MissingCmd):
		return codes.MissingCmd
	case strings.Contains(lower, codes.DirtyEval):
		return codes.DirtyEval
	case strings.Contains(lower, codes.CheckFailed):
		return codes.CheckFailed
	case strings.Contains(lower, "dirty_after_eval") || strings.Contains(lower, "изменила файлы"):
		return codes.DirtyEval
	case strings.Contains(lower, "нужна команда в файле проекта") ||
		strings.Contains(lower, "для кода нужна проверка проекта") ||
		strings.Contains(lower, "настройте vrn_merge_checks"):
		return codes.MissingCmd
	case strings.Contains(lower, "не прошла (код ") ||
		(strings.Contains(lower, "проверка l4") && (strings.Contains(lower, "не прошла") || strings.Contains(lower, "exit_code="))):
		return codes.CheckFailed
	default:
		return ReviewReturn
	}
}

func (codes L4Codes) addCode(b *ReturnCodeBreakdown, code string) {
	b.Total++
	switch code {
	case codes.MissingCmd:
		b.L4MissingCmd++
	case codes.CheckFailed:
		b.L4CheckFailed++
	case codes.DirtyEval:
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

// Lifecycle counts returns and computes stage latency percentiles from task history.
func (reports Reports) Lifecycle(ctx context.Context, since time.Time) (ReturnCodeBreakdown, StageLatencyBreakdown, error) {
	if reports.q == nil {
		return ReturnCodeBreakdown{}, StageLatencyBreakdown{}, nil
	}
	tasks, err := reports.loadLifecycleTasks(ctx)
	if err != nil {
		return ReturnCodeBreakdown{}, StageLatencyBreakdown{}, err
	}
	q := reports.q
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
	returns, latencies, countedReqs := reports.codes.aggregateDeskLifecycleStats(tasks, mergeByCommit, mergeByPart, since)
	if a4Rows, a4Err := q.AutonomyListRecentA4(ctx, 500); a4Err == nil {
		reports.codes.appendAutonomyL4Failures(&returns, a4Rows, countedReqs, since)
	}
	return returns, latencies, nil
}

func (reports Reports) loadLifecycleTasks(ctx context.Context) ([]deskStateLifecycleTask, error) {
	if reports.db != nil {
		rows, err := reports.q.DayListLifecycleRequests(ctx)
		if err != nil {
			return nil, err
		}
		return buildLifecycleTasksFromRows(rows), nil
	}
	if reports.readState == nil {
		return nil, nil
	}
	raw, err := reports.readState(ctx)
	if err != nil {
		return nil, err
	}
	var snap deskStateLifecycleSnap
	if err := json.Unmarshal(raw, &snap); err != nil {
		return nil, err
	}
	return snap.Tasks, nil
}

func buildLifecycleTasksFromRows(rows []dbgen.DayListLifecycleRequestsRow) []deskStateLifecycleTask {
	if len(rows) == 0 {
		return nil
	}
	tasks := make([]deskStateLifecycleTask, 0)
	byNumber := make(map[int]int)
	for _, r := range rows {
		num := int(r.Number)
		idx, ok := byNumber[num]
		if !ok {
			idx = len(tasks)
			byNumber[num] = idx
			tasks = append(tasks, deskStateLifecycleTask{Number: num})
		}
		at := r.RequestedAt.UTC()
		var commits map[string]string
		if strings.TrimSpace(r.Part) != "" && len(r.Commits) > 2 {
			_ = json.Unmarshal(r.Commits, &commits)
		}
		tasks[idx].History = append(tasks[idx].History, deskStateLifecycleEntry{
			ID:       r.ID,
			Plan:     int(r.PlanRev),
			Key:      r.Part,
			At:       &at,
			Decision: r.Verdict,
			Reason:   r.Reason,
			When:     r.DecidedAt,
			Commits:  commits,
		})
	}
	return tasks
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

func (codes L4Codes) aggregateDeskLifecycleStats(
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
				codes.addCode(&returns, codes.Classify(h.Reason))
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

func (codes L4Codes) appendAutonomyL4Failures(returns *ReturnCodeBreakdown, rows []dbgen.AutonomyAuditLog, countedReqs map[int64]bool, since time.Time) {
	for _, r := range rows {
		if r.Status != "failed" || !withinStatsWindow(r.CreatedAt, since) || (r.RequestID > 0 && countedReqs[r.RequestID]) {
			continue
		}
		if code := codes.Classify(r.Reason); code != ReviewReturn {
			codes.addCode(returns, code)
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
