package reports

import (
	"context"
	"fmt"
	"math"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/projection"
	"vernier/internal/desk/riskpath"
)

const (
	defaultActivityWindow = "12h"
	maxFrictionItems      = 25
)

var commitTaskKeyRE = regexp.MustCompile(`(?i)\bVRN-([1-9][0-9]*)\b`)

// ActivityTimelineOptions configures project-specific task prefix and target branch for timeline reads.
type ActivityTimelineOptions struct {
	TaskPrefix   string
	TargetBranch string
}

// ActivityTimelineRun describes one agent work_run or coordinator dispatch active in the window.
type ActivityTimelineRun struct {
	ID      string `json:"id"`
	Task    string `json:"task"`
	Title   string `json:"title,omitempty"`
	Part    string `json:"part"`
	Holder  string `json:"holder"`
	Status  string `json:"status"`
	StartTS int64  `json:"start_ts"`
	EndTS   *int64 `json:"end_ts,omitempty"`
}

// ActivityTimelineCommit describes one commit on the target branch within the window.
type ActivityTimelineCommit struct {
	SHA      string `json:"sha"`
	ShortSHA string `json:"short_sha"`
	TS       int64  `json:"ts"`
	IsMerge  bool   `json:"is_merge"`
	Subject  string `json:"subject"`
	Task     string `json:"task,omitempty"`
}

// ActivityFrictionItem describes a single shift friction event (return, failure, test-guard, pending review).
type ActivityFrictionItem struct {
	Kind    string `json:"kind"`
	Task    string `json:"task"`
	Part    string `json:"part,omitempty"`
	Summary string `json:"summary"`
	TS      int64  `json:"ts"`
}

// ActivityTimelineFriction aggregates shift friction counts and recent items.
type ActivityTimelineFriction struct {
	Returns        int                    `json:"returns"`
	FailedRuns     int                    `json:"failed_runs"`
	TestGuardFails int                    `json:"test_guard_fails"`
	PendingReviews int                    `json:"pending_reviews"`
	Waivers        int                    `json:"waivers"`
	TotalEvents    int                    `json:"total_events"`
	Items          []ActivityFrictionItem `json:"items"`
}

// ActivityTimelineResponse is the payload of GET /api/reports/activity-timeline.
type ActivityTimelineResponse struct {
	Window   string                   `json:"window"`
	From     int64                    `json:"from"`
	To       int64                    `json:"to"`
	Now      int64                    `json:"now"`
	Runs     []ActivityTimelineRun    `json:"runs"`
	Commits  []ActivityTimelineCommit `json:"commits"`
	Friction ActivityTimelineFriction `json:"friction"`
}

// ParseActivityWindow validates and maps a window query parameter to a duration.
func ParseActivityWindow(raw string) (string, time.Duration, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "12h":
		return defaultActivityWindow, 12 * time.Hour, nil
	case "1h":
		return "1h", time.Hour, nil
	case "6h":
		return "6h", 6 * time.Hour, nil
	case "24h":
		return "24h", 24 * time.Hour, nil
	default:
		return "", 0, deskkit.BadRequest("window must be one of: 1h, 6h, 12h, 24h")
	}
}

// ClampActivityRunInterval trims a run interval to [fromTS, toTS] while preserving open end_ts=nil.
func ClampActivityRunInterval(startTS int64, endTS *int64, fromTS, toTS int64) (int64, *int64, bool) {
	effEnd := toTS
	if endTS != nil {
		effEnd = *endTS
	}
	if effEnd < fromTS || startTS > toTS {
		return 0, nil, false
	}
	clampedStart := max(startTS, fromTS)
	if endTS == nil {
		return clampedStart, nil, true
	}
	clampedEnd := min(*endTS, toTS)
	if clampedEnd < clampedStart {
		clampedEnd = clampedStart
	}
	return clampedStart, &clampedEnd, true
}

// ParseGitLogOutput parses `git log --format=%H%x1f%ct%x1f%P%x1f%s` output within [fromTS, toTS].
func ParseGitLogOutput(raw string, fromTS, toTS int64) []ActivityTimelineCommit {
	return ParseGitLogOutputWithPrefix(raw, fromTS, toTS, "")
}

// ParseGitLogOutputWithPrefix parses git log output within [fromTS, toTS], extracting only taskPrefix keys.
func ParseGitLogOutputWithPrefix(raw string, fromTS, toTS int64, taskPrefix string) []ActivityTimelineCommit {
	prefixRE := commitTaskKeyMatcher(taskPrefix)
	commits := []ActivityTimelineCommit{}
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "\x1f", 4)
		if len(parts) < 4 {
			continue
		}
		sha := strings.TrimSpace(parts[0])
		if sha == "" {
			continue
		}
		ts, err := strconv.ParseInt(strings.TrimSpace(parts[1]), 10, 64)
		if err != nil || ts < fromTS || ts > toTS {
			continue
		}
		parents := strings.Fields(parts[2])
		subject := strings.TrimSpace(parts[3])
		shortSHA := sha
		if len(shortSHA) > 7 {
			shortSHA = shortSHA[:7]
		}
		taskKey := extractCommitTaskKey(subject, prefixRE)
		commits = append(commits, ActivityTimelineCommit{
			SHA:      sha,
			ShortSHA: shortSHA,
			TS:       ts,
			IsMerge:  len(parents) > 1,
			Subject:  subject,
			Task:     taskKey,
		})
	}
	slices.SortFunc(commits, func(a, b ActivityTimelineCommit) int {
		if a.TS != b.TS {
			if a.TS < b.TS {
				return -1
			}
			return 1
		}
		return strings.Compare(a.SHA, b.SHA)
	})
	return commits
}

func commitTaskKeyMatcher(taskPrefix string) *regexp.Regexp {
	prefix := riskpath.NormalizeTaskPrefix(taskPrefix)
	if prefix == riskpath.DefaultTaskPrefix {
		return commitTaskKeyRE
	}
	return regexp.MustCompile(`(?i)\b` + prefix + `-([1-9][0-9]*)\b`)
}

func extractCommitTaskKey(subject string, prefixRE *regexp.Regexp) string {
	if prefixRE == nil {
		return ""
	}
	for _, match := range prefixRE.FindAllStringSubmatch(subject, -1) {
		if len(match) < 2 {
			continue
		}
		if n, err := strconv.ParseInt(match[1], 10, 32); err == nil && n > 0 {
			return strings.ToUpper(match[0])
		}
	}
	return ""
}

func gitLogTargetRefs(target string) []string {
	target = strings.TrimSpace(target)
	if target == "" {
		return []string{"refs/heads/main", "HEAD"}
	}
	if strings.HasPrefix(target, "-") {
		return nil
	}
	if target == "HEAD" || strings.HasPrefix(target, "refs/") || isGitRevExpression(target) {
		return []string{target}
	}
	return []string{"refs/heads/" + target, target}
}

func isGitRevExpression(ref string) bool {
	return strings.Contains(ref, "..") || strings.ContainsAny(ref, "^~:@")
}

// ReadMainGitCommits fetches commits from main (falling back to HEAD) in [from, to].
func ReadMainGitCommits(ctx context.Context, repoPath string, from, to time.Time) []ActivityTimelineCommit {
	return ReadGitCommits(ctx, repoPath, from, to, ActivityTimelineOptions{})
}

// ReadGitCommits fetches commits from opts.TargetBranch (or main falling back to HEAD when empty) in [from, to].
func ReadGitCommits(ctx context.Context, repoPath string, from, to time.Time, opts ActivityTimelineOptions) []ActivityTimelineCommit {
	repoPath = strings.TrimSpace(repoPath)
	if repoPath == "" {
		return []ActivityTimelineCommit{}
	}
	gitCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	refs := gitLogTargetRefs(opts.TargetBranch)
	if len(refs) == 0 {
		return []ActivityTimelineCommit{}
	}

	sinceArg := fmt.Sprintf("--since=%d", from.Unix())
	untilArg := fmt.Sprintf("--until=%d", to.Unix())
	for _, ref := range refs {
		cmd := exec.CommandContext(
			gitCtx,
			"git", "-C", repoPath, "log",
			"--format=%H%x1f%ct%x1f%P%x1f%s",
			sinceArg, untilArg, ref, "--",
		)
		out, err := cmd.Output()
		if err == nil {
			return ParseGitLogOutputWithPrefix(string(out), from.Unix(), to.Unix(), opts.TaskPrefix)
		}
	}
	return []ActivityTimelineCommit{}
}

// ReadActivityTimeline builds the shift activity timeline from Postgres runs/friction and git history.
func ReadActivityTimeline(ctx context.Context, db *pgxpool.Pool, repoPath, windowRaw string) (ActivityTimelineResponse, error) {
	return ReadActivityTimelineWithOptions(ctx, db, repoPath, windowRaw, ActivityTimelineOptions{})
}

// ReadActivityTimelineWithOptions builds the shift activity timeline with explicit task prefix and target branch.
func ReadActivityTimelineWithOptions(ctx context.Context, db *pgxpool.Pool, repoPath, windowRaw string, opts ActivityTimelineOptions) (ActivityTimelineResponse, error) {
	return readActivityTimelineAt(ctx, db, repoPath, windowRaw, time.Now().UTC(), opts)
}

func readActivityTimelineAt(ctx context.Context, db *pgxpool.Pool, repoPath, windowRaw string, now time.Time, opts ActivityTimelineOptions) (ActivityTimelineResponse, error) {
	window, dur, err := ParseActivityWindow(windowRaw)
	if err != nil {
		return ActivityTimelineResponse{}, err
	}
	to := now.UTC()
	from := to.Add(-dur)
	fromTS, toTS := from.Unix(), to.Unix()
	taskPrefix := riskpath.NormalizeTaskPrefix(opts.TaskPrefix)

	resp := ActivityTimelineResponse{
		Window:  window,
		From:    fromTS,
		To:      toTS,
		Now:     toTS,
		Runs:    []ActivityTimelineRun{},
		Commits: ReadGitCommits(ctx, repoPath, from, to, opts),
		Friction: ActivityTimelineFriction{
			Items: []ActivityFrictionItem{},
		},
	}
	if db == nil {
		return resp, nil
	}

	// Review steps and their display metadata must come from the same snapshot.
	err = pgx.BeginTxFunc(ctx, db, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		runs, stoppedRuns, err := collectActivityRuns(ctx, dbgen.New(tx), from, to, taskPrefix)
		if err != nil {
			return err
		}
		resp.Runs = runs
		resp.Friction, err = collectActivityFriction(ctx, tx, from, to, stoppedRuns, taskPrefix)
		return err
	})
	if err != nil {
		return ActivityTimelineResponse{}, err
	}
	return resp, nil
}

type stoppedRunRecord struct {
	runID  int64
	task   string
	part   string
	status string
	ts     int64
}

func collectActivityRuns(ctx context.Context, q *dbgen.Queries, from, to time.Time, taskPrefix string) ([]ActivityTimelineRun, []stoppedRunRecord, error) {
	fromTS, toTS := from.Unix(), to.Unix()
	workRuns, err := q.ActivityListWorkRuns(ctx, dbgen.ActivityListWorkRunsParams{
		UntilTs: to,
		SinceTs: from,
	})
	if err != nil {
		return nil, nil, err
	}
	dispatches, err := q.ActivityListDispatches(ctx, dbgen.ActivityListDispatchesParams{
		UntilTs: to,
		SinceTs: from,
	})
	if err != nil {
		return nil, nil, err
	}

	runs := make([]ActivityTimelineRun, 0, len(workRuns)+len(dispatches))
	seenRunIDs := make(map[int64]bool, len(workRuns))
	var stoppedRuns []stoppedRunRecord

	for _, r := range workRuns {
		seenRunIDs[r.ID] = true
		var endPtr *int64
		if r.EndedAt != nil {
			v := r.EndedAt.Unix()
			endPtr = &v
		}
		cStart, cEnd, ok := ClampActivityRunInterval(r.StartedAt.Unix(), endPtr, fromTS, toTS)
		if !ok {
			continue
		}
		taskKey := FormatActivityTaskKey(taskPrefix, r.TaskNumber)
		runs = append(runs, ActivityTimelineRun{
			ID:      fmt.Sprintf("run-%d", r.ID),
			Task:    taskKey,
			Title:   strings.TrimSpace(r.TaskTitle),
			Part:    r.Part,
			Holder:  r.Holder,
			Status:  r.Status,
			StartTS: cStart,
			EndTS:   cEnd,
		})
		if (r.Status == "stopped" || r.Status == "superseded") && r.EndedAt != nil {
			endTS := r.EndedAt.Unix()
			if endTS >= fromTS && endTS <= toTS {
				stoppedRuns = append(stoppedRuns, stoppedRunRecord{
					runID:  r.ID,
					task:   taskKey,
					part:   r.Part,
					status: r.Status,
					ts:     endTS,
				})
			}
		}
	}

	for _, d := range dispatches {
		if d.WorkRunID > 0 && seenRunIDs[d.WorkRunID] {
			continue
		}
		if d.StartedAt == nil {
			continue
		}
		var endPtr *int64
		if d.EndedAt != nil {
			v := d.EndedAt.Unix()
			endPtr = &v
		}
		cStart, cEnd, ok := ClampActivityRunInterval(d.StartedAt.Unix(), endPtr, fromTS, toTS)
		if !ok {
			continue
		}
		runs = append(runs, ActivityTimelineRun{
			ID:      fmt.Sprintf("dispatch-%d", d.ID),
			Task:    strings.ToUpper(strings.TrimSpace(d.TaskKey)),
			Title:   strings.TrimSpace(d.TaskTitle),
			Part:    d.PartKey,
			Holder:  strings.TrimSpace(d.Holder),
			Status:  d.Status,
			StartTS: cStart,
			EndTS:   cEnd,
		})
	}

	slices.SortFunc(runs, func(a, b ActivityTimelineRun) int {
		if a.StartTS != b.StartTS {
			if a.StartTS < b.StartTS {
				return -1
			}
			return 1
		}
		return strings.Compare(a.ID, b.ID)
	})
	return runs, stoppedRuns, nil
}

func collectActivityFriction(ctx context.Context, tx pgx.Tx, from, to time.Time, stoppedRuns []stoppedRunRecord, taskPrefix string) (ActivityTimelineFriction, error) {
	q := dbgen.New(tx)
	friction := ActivityTimelineFriction{Items: []ActivityFrictionItem{}}

	returns, err := q.ActivityListReturnedDecisions(ctx, dbgen.ActivityListReturnedDecisionsParams{
		SinceTs: from,
		UntilTs: to,
	})
	if err != nil {
		return friction, err
	}
	for _, r := range returns {
		friction.Returns++
		friction.Items = append(friction.Items, ActivityFrictionItem{
			Kind:    "return",
			Task:    FormatActivityTaskKey(taskPrefix, r.TaskNumber),
			Part:    r.Part,
			Summary: strings.TrimSpace(r.Reason),
			TS:      r.DecidedAt.Unix(),
		})
	}

	failedDispatches, err := q.ActivityListFailedDispatches(ctx, dbgen.ActivityListFailedDispatchesParams{
		SinceTs: from,
		UntilTs: to,
	})
	if err != nil {
		return friction, err
	}
	failedTaskParts := make(map[string]bool, len(failedDispatches))
	for _, d := range failedDispatches {
		friction.FailedRuns++
		taskKey := strings.ToUpper(strings.TrimSpace(d.TaskKey))
		failedTaskParts[taskKey+"#"+d.PartKey] = true
		summary := strings.TrimSpace(d.ErrorMessage)
		if summary == "" {
			summary = d.Status
		}
		friction.Items = append(friction.Items, ActivityFrictionItem{
			Kind:    "failed_run",
			Task:    taskKey,
			Part:    d.PartKey,
			Summary: summary,
			TS:      d.EventAt.Unix(),
		})
	}
	for _, sr := range stoppedRuns {
		if failedTaskParts[sr.task+"#"+sr.part] {
			continue
		}
		friction.FailedRuns++
		friction.Items = append(friction.Items, ActivityFrictionItem{
			Kind:    "failed_run",
			Task:    sr.task,
			Part:    sr.part,
			Summary: sr.status,
			TS:      sr.ts,
		})
	}

	tgFailures, err := q.ActivityListTestGuardFailures(ctx, dbgen.ActivityListTestGuardFailuresParams{
		SinceTs: from,
		UntilTs: to,
	})
	if err != nil {
		return friction, err
	}
	for _, tg := range tgFailures {
		kind := "test_guard"
		if tg.Waived {
			kind = "waiver"
			friction.Waivers++
		} else {
			friction.TestGuardFails++
		}
		friction.Items = append(friction.Items, ActivityFrictionItem{
			Kind:    kind,
			Task:    FormatActivityTaskKey(taskPrefix, tg.TaskNumber),
			Part:    tg.Part,
			Summary: kind,
			TS:      tg.ObservedAt.Unix(),
		})
	}

	pending, err := collectActivityPendingReviews(ctx, tx, taskPrefix)
	if err != nil {
		return friction, err
	}
	friction.PendingReviews = len(pending)
	friction.Items = append(friction.Items, pending...)

	friction.TotalEvents = friction.Returns + friction.FailedRuns + friction.TestGuardFails + friction.Waivers + friction.PendingReviews
	slices.SortFunc(friction.Items, func(a, b ActivityFrictionItem) int {
		if a.TS != b.TS {
			if a.TS > b.TS {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Task, b.Task)
	})
	if len(friction.Items) > maxFrictionItems {
		friction.Items = friction.Items[:maxFrictionItems]
	}
	return friction, nil
}

func collectActivityPendingReviews(ctx context.Context, tx pgx.Tx, taskPrefix string) ([]ActivityFrictionItem, error) {
	// Count review steps across the full active projection before capping the timeline.
	page, err := projection.LoadTaskActionability(ctx, tx, projection.ActionabilityListOptions{Limit: math.MaxInt})
	if err != nil {
		return nil, err
	}
	var taskIDs, parts []string
	addReview := func(taskID, part string, action projection.ActionabilityAction) {
		if action == projection.ActionReviewPlan || action == projection.ActionReviewResult {
			taskIDs = append(taskIDs, taskID)
			parts = append(parts, part)
		}
	}
	for _, task := range page.Tasks {
		addReview(task.TaskID, task.PrimaryPart, task.PrimaryAction)
		for _, part := range task.SecondaryParts {
			addReview(task.TaskID, part.Part, part.PrimaryAction)
		}
	}
	if len(taskIDs) == 0 {
		return nil, nil
	}

	// Resolve the display fields for the exact task and part pairs selected above.
	rows, err := tx.Query(ctx, `
		SELECT i.number, step.part, request.requested_at
		FROM unnest($1::text[], $2::text[]) AS step(task_id, part)
		JOIN item i ON i.task_id = step.task_id::uuid
		JOIN current_plan plan ON plan.task_id = i.task_id
		LEFT JOIN current_part part ON part.task_id = i.task_id AND part.plan_rev = plan.plan_rev AND part.part = step.part
		JOIN review_request request ON request.id = CASE WHEN step.part = '' THEN plan.request_id ELSE part.request_id END
		ORDER BY request.requested_at DESC, request.id DESC
	`, taskIDs, parts)
	if err != nil {
		return nil, fmt.Errorf("query activity review metadata: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (ActivityFrictionItem, error) {
		var number int32
		var part string
		var requestedAt time.Time
		err := row.Scan(&number, &part, &requestedAt)
		return ActivityFrictionItem{
			Kind:    "pending_review",
			Task:    FormatActivityTaskKey(taskPrefix, number),
			Part:    part,
			Summary: "pending_review",
			TS:      requestedAt.Unix(),
		}, err
	})
}

// FormatActivityTaskKey formats a positive task number using the normalized project prefix.
func FormatActivityTaskKey(taskPrefix string, number int32) string {
	if number <= 0 {
		return ""
	}
	return riskpath.FormatTaskKey(taskPrefix, int64(number))
}
