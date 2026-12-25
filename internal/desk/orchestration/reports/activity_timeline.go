package reports

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/sync/singleflight"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/projection"
	"vernier/internal/desk/riskpath"
)

const (
	defaultActivityWindow = "12h"
	maxFrictionItems      = 25
	gitCommitsBucketSec   = 15
	gitCommitsCacheTTL    = 30 * time.Second
	gitCommitsCacheMax    = 128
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
	clampedEnd := max(clampedStart, min(*endTS, toTS))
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
		parts := strings.SplitN(strings.TrimSpace(line), "\x1f", 4)
		if len(parts) < 4 {
			continue
		}
		sha := strings.TrimSpace(parts[0])
		ts, err := strconv.ParseInt(strings.TrimSpace(parts[1]), 10, 64)
		if sha == "" || err != nil || ts < fromTS || ts > toTS {
			continue
		}
		subject := strings.TrimSpace(parts[3])
		commits = append(commits, ActivityTimelineCommit{
			SHA: sha, ShortSHA: sha[:min(len(sha), 7)], TS: ts,
			IsMerge: len(strings.Fields(parts[2])) > 1, Subject: subject,
			Task: extractCommitTaskKey(subject, prefixRE),
		})
	}
	slices.SortFunc(commits, func(a, b ActivityTimelineCommit) int {
		return cmp.Or(cmp.Compare(a.TS, b.TS), strings.Compare(a.SHA, b.SHA))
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
	if target == "HEAD" || strings.HasPrefix(target, "refs/") || strings.Contains(target, "..") || strings.ContainsAny(target, "^~:@") {
		return []string{target}
	}
	return []string{"refs/heads/" + target, target}
}

type gitCommitsCacheEntry struct {
	commits   []ActivityTimelineCommit
	expiresAt time.Time
}

type gitCommitsCache struct {
	mu      sync.Mutex
	entries map[string]gitCommitsCacheEntry
	group   singleflight.Group
	hits    atomic.Int64
	misses  atomic.Int64
}

var defaultGitCommitsCache = &gitCommitsCache{entries: make(map[string]gitCommitsCacheEntry)}

// GitCommitsCacheStats returns cumulative cache hit and miss counts for ReadGitCommits.
func GitCommitsCacheStats() (hits, misses int64) {
	return defaultGitCommitsCache.hits.Load(), defaultGitCommitsCache.misses.Load()
}

func (c *gitCommitsCache) get(key string, now time.Time) ([]ActivityTimelineCommit, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[key]
	if !ok || now.After(e.expiresAt) {
		delete(c.entries, key)
		return nil, false
	}
	return e.commits, true
}

func (c *gitCommitsCache) put(key string, commits []ActivityTimelineCommit, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.entries) >= gitCommitsCacheMax {
		var oldestKey string
		var oldestExp time.Time
		for k, v := range c.entries {
			if now.After(v.expiresAt) {
				delete(c.entries, k)
				continue
			}
			if oldestKey == "" || v.expiresAt.Before(oldestExp) {
				oldestKey, oldestExp = k, v.expiresAt
			}
		}
		if len(c.entries) >= gitCommitsCacheMax && oldestKey != "" {
			delete(c.entries, oldestKey)
		}
	}
	c.entries[key] = gitCommitsCacheEntry{commits: commits, expiresAt: now.Add(gitCommitsCacheTTL)}
}

func resolveGitLogTarget(ctx context.Context, repoPath string, refs []string) (ref, headSHA string, ok bool) {
	for _, r := range refs {
		if strings.Contains(r, "..") {
			return r, "", true
		}
		if out, err := exec.CommandContext(ctx, "git", "-C", repoPath, "rev-parse", "--verify", "--quiet", r+"^{commit}").Output(); err == nil {
			if sha := strings.TrimSpace(string(out)); sha != "" {
				return r, sha, true
			}
		}
	}
	return "", "", false
}

func runGitLog(ctx context.Context, repoPath, ref string, fromTS, toTS int64, taskPrefix string) ([]ActivityTimelineCommit, error) {
	gitCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(gitCtx, "git", "-C", repoPath, "log",
		"--format=%H%x1f%ct%x1f%P%x1f%s", fmt.Sprintf("--since=%d", fromTS), fmt.Sprintf("--until=%d", toTS), ref, "--",
	).Output()
	if err != nil {
		return nil, err
	}
	return ParseGitLogOutputWithPrefix(string(out), fromTS, toTS, taskPrefix), nil
}

func floorBucket(ts, size int64) int64 {
	if ts >= 0 {
		return (ts / size) * size
	}
	return ((ts - size + 1) / size) * size
}

func filterCommitsByWindow(commits []ActivityTimelineCommit, fromTS, toTS int64) []ActivityTimelineCommit {
	out := make([]ActivityTimelineCommit, 0, len(commits))
	for _, c := range commits {
		if c.TS >= fromTS && c.TS <= toTS {
			out = append(out, c)
		}
	}
	return out
}

// ReadMainGitCommits fetches commits from main (falling back to HEAD) in [from, to].
func ReadMainGitCommits(ctx context.Context, repoPath string, from, to time.Time) []ActivityTimelineCommit {
	return ReadGitCommits(ctx, repoPath, from, to, ActivityTimelineOptions{})
}

// ReadGitCommits fetches commits from opts.TargetBranch (or main falling back to HEAD when empty) in [from, to].
func ReadGitCommits(ctx context.Context, repoPath string, from, to time.Time, opts ActivityTimelineOptions) []ActivityTimelineCommit {
	repoPath = strings.TrimSpace(repoPath)
	fromTS, toTS := from.Unix(), to.Unix()
	if repoPath == "" || fromTS > toTS || ctx.Err() != nil {
		return []ActivityTimelineCommit{}
	}
	repoPath = filepath.Clean(repoPath)
	refs := gitLogTargetRefs(opts.TargetBranch)
	if len(refs) == 0 {
		return []ActivityTimelineCommit{}
	}
	resolveCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	ref, headSHA, ok := resolveGitLogTarget(resolveCtx, repoPath, refs)
	cancel()
	if !ok {
		return []ActivityTimelineCommit{}
	}
	if headSHA == "" {
		if commits, err := runGitLog(ctx, repoPath, ref, fromTS, toTS, opts.TaskPrefix); err == nil {
			return commits
		}
		return []ActivityTimelineCommit{}
	}
	bFrom, bTo := floorBucket(fromTS, gitCommitsBucketSec), floorBucket(toTS, gitCommitsBucketSec)+gitCommitsBucketSec-1
	normPrefix := riskpath.NormalizeTaskPrefix(opts.TaskPrefix)
	key := fmt.Sprintf("%s\x00%s\x00%s\x00%d\x00%d", repoPath, headSHA, normPrefix, bFrom, bTo)
	if cached, hit := defaultGitCommitsCache.get(key, time.Now()); hit {
		defaultGitCommitsCache.hits.Add(1)
		return filterCommitsByWindow(cached, fromTS, toTS)
	}
	loadCtx := context.WithoutCancel(ctx)
	ch := defaultGitCommitsCache.group.DoChan(key, func() (any, error) {
		if cached, hit := defaultGitCommitsCache.get(key, time.Now()); hit {
			return cached, nil
		}
		defaultGitCommitsCache.misses.Add(1)
		commits, err := runGitLog(loadCtx, repoPath, headSHA, bFrom, bTo, normPrefix)
		if err != nil {
			return nil, err
		}
		defaultGitCommitsCache.put(key, commits, time.Now())
		return commits, nil
	})
	select {
	case <-ctx.Done():
		return []ActivityTimelineCommit{}
	case res := <-ch:
		if res.Err != nil {
			return []ActivityTimelineCommit{}
		}
		commits, _ := res.Val.([]ActivityTimelineCommit)
		return filterCommitsByWindow(commits, fromTS, toTS)
	}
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
		Window: window, From: fromTS, To: toTS, Now: toTS,
		Runs:     []ActivityTimelineRun{},
		Friction: ActivityTimelineFriction{Items: []ActivityFrictionItem{}},
	}
	if db == nil {
		resp.Commits = ReadGitCommits(ctx, repoPath, from, to, opts)
		return resp, nil
	}
	gitCtx, cancelGit := context.WithCancel(ctx)
	defer cancelGit()
	commitsCh := make(chan []ActivityTimelineCommit, 1)
	go func() { commitsCh <- ReadGitCommits(gitCtx, repoPath, from, to, opts) }()

	// Review steps and their display metadata must come from the same snapshot.
	err = pgx.BeginTxFunc(ctx, db, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		runs, stoppedRuns, txErr := collectActivityRuns(ctx, dbgen.New(tx), from, to, taskPrefix)
		if txErr != nil {
			return txErr
		}
		resp.Runs = runs
		resp.Friction, txErr = collectActivityFriction(ctx, tx, from, to, stoppedRuns, taskPrefix)
		return txErr
	})
	if err != nil {
		cancelGit()
		<-commitsCh
		return ActivityTimelineResponse{}, err
	}
	resp.Commits = <-commitsCh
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
	workRuns, err := q.ActivityListWorkRuns(ctx, dbgen.ActivityListWorkRunsParams{UntilTs: to, SinceTs: from})
	if err != nil {
		return nil, nil, err
	}
	dispatches, err := q.ActivityListDispatches(ctx, dbgen.ActivityListDispatchesParams{UntilTs: to, SinceTs: from})
	if err != nil {
		return nil, nil, err
	}
	runs := make([]ActivityTimelineRun, 0, len(workRuns)+len(dispatches))
	seenRunIDs := make(map[int64]bool, len(workRuns))
	var stoppedRuns []stoppedRunRecord
	for _, r := range workRuns {
		seenRunIDs[r.ID] = true
		cStart, cEnd, ok := ClampActivityRunInterval(r.StartedAt.Unix(), unixPtr(r.EndedAt), fromTS, toTS)
		if !ok {
			continue
		}
		taskKey := FormatActivityTaskKey(taskPrefix, r.TaskNumber)
		runs = append(runs, ActivityTimelineRun{
			ID: fmt.Sprintf("run-%d", r.ID), Task: taskKey, Title: strings.TrimSpace(r.TaskTitle),
			Part: r.Part, Holder: r.Holder, Status: r.Status, StartTS: cStart, EndTS: cEnd,
		})
		if (r.Status == "stopped" || r.Status == "superseded") && r.EndedAt != nil {
			if endTS := r.EndedAt.Unix(); endTS >= fromTS && endTS <= toTS {
				stoppedRuns = append(stoppedRuns, stoppedRunRecord{runID: r.ID, task: taskKey, part: r.Part, status: r.Status, ts: endTS})
			}
		}
	}
	for _, d := range dispatches {
		if (d.WorkRunID > 0 && seenRunIDs[d.WorkRunID]) || d.StartedAt == nil {
			continue
		}
		cStart, cEnd, ok := ClampActivityRunInterval(d.StartedAt.Unix(), unixPtr(d.EndedAt), fromTS, toTS)
		if !ok {
			continue
		}
		runs = append(runs, ActivityTimelineRun{
			ID: fmt.Sprintf("dispatch-%d", d.ID), Task: strings.ToUpper(strings.TrimSpace(d.TaskKey)),
			Title: strings.TrimSpace(d.TaskTitle), Part: d.PartKey, Holder: strings.TrimSpace(d.Holder),
			Status: d.Status, StartTS: cStart, EndTS: cEnd,
		})
	}
	slices.SortFunc(runs, func(a, b ActivityTimelineRun) int {
		return cmp.Or(cmp.Compare(a.StartTS, b.StartTS), strings.Compare(a.ID, b.ID))
	})
	return runs, stoppedRuns, nil
}

func collectActivityFriction(ctx context.Context, tx pgx.Tx, from, to time.Time, stoppedRuns []stoppedRunRecord, taskPrefix string) (ActivityTimelineFriction, error) {
	q := dbgen.New(tx)
	friction := ActivityTimelineFriction{Items: []ActivityFrictionItem{}}
	returns, err := q.ActivityListReturnedDecisions(ctx, dbgen.ActivityListReturnedDecisionsParams{SinceTs: from, UntilTs: to})
	if err != nil {
		return friction, err
	}
	for _, r := range returns {
		friction.Returns++
		friction.Items = append(friction.Items, ActivityFrictionItem{
			Kind: "return", Task: FormatActivityTaskKey(taskPrefix, r.TaskNumber),
			Part: r.Part, Summary: strings.TrimSpace(r.Reason), TS: r.DecidedAt.Unix(),
		})
	}
	failedDispatches, err := q.ActivityListFailedDispatches(ctx, dbgen.ActivityListFailedDispatchesParams{SinceTs: from, UntilTs: to})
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
			Kind: "failed_run", Task: taskKey, Part: d.PartKey, Summary: summary, TS: d.EventAt.Unix(),
		})
	}
	for _, sr := range stoppedRuns {
		if failedTaskParts[sr.task+"#"+sr.part] {
			continue
		}
		friction.FailedRuns++
		friction.Items = append(friction.Items, ActivityFrictionItem{
			Kind: "failed_run", Task: sr.task, Part: sr.part, Summary: sr.status, TS: sr.ts,
		})
	}
	tgFailures, err := q.ActivityListTestGuardFailures(ctx, dbgen.ActivityListTestGuardFailuresParams{SinceTs: from, UntilTs: to})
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
			Kind: kind, Task: FormatActivityTaskKey(taskPrefix, tg.TaskNumber),
			Part: tg.Part, Summary: kind, TS: tg.ObservedAt.Unix(),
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
		return cmp.Or(cmp.Compare(b.TS, a.TS), strings.Compare(a.Task, b.Task))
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
	addReview := func(taskID, part string, step projection.Actionability) {
		if step.Phase == projection.PhaseReview && (step.Reason == "plan_review_due" || step.Reason == "result_review_due") {
			taskIDs = append(taskIDs, taskID)
			parts = append(parts, part)
		}
	}
	for _, task := range page.Tasks {
		addReview(task.TaskID, task.PrimaryPart, task.Actionability)
		for _, part := range task.SecondaryParts {
			addReview(task.TaskID, part.Part, part.Actionability)
		}
	}
	if len(taskIDs) == 0 {
		return nil, nil
	}
	// Resolve the display fields for the exact task and part pairs selected above.
	rows, err := dbgen.New(tx).ListActivityPendingReviewDetails(ctx, dbgen.ListActivityPendingReviewDetailsParams{TaskIds: taskIDs, Parts: parts})
	if err != nil {
		return nil, fmt.Errorf("query activity review metadata: %w", err)
	}
	items := make([]ActivityFrictionItem, 0, len(rows))
	for _, r := range rows {
		var number int32
		if r.Number != nil {
			number = *r.Number
		}
		items = append(items, ActivityFrictionItem{
			Kind: "pending_review", Task: FormatActivityTaskKey(taskPrefix, number),
			Part: r.Part, Summary: "pending_review", TS: r.RequestedAt.Unix(),
		})
	}
	return items, nil
}

// FormatActivityTaskKey formats a positive task number using the normalized project prefix.
func FormatActivityTaskKey(taskPrefix string, number int32) string {
	if number <= 0 {
		return ""
	}
	return riskpath.FormatTaskKey(taskPrefix, int64(number))
}

func unixPtr(t *time.Time) *int64 {
	if t == nil {
		return nil
	}
	v := t.Unix()
	return &v
}
