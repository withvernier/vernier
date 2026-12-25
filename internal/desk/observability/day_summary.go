package observability

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/sync/singleflight"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/projection"
)

type DaySummaryResponse = daySummaryResponse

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
	ID                 int64                    `json:"id"`
	Repo               string                   `json:"repo"`
	Branch             string                   `json:"branch"`
	CommitSHA          string                   `json:"commit_sha"`
	Author             string                   `json:"author"`
	Subject            string                   `json:"subject"`
	Files              []string                 `json:"files,omitempty"`
	AffectedC4         []string                 `json:"affected_c4,omitempty"`
	AffectedSpecs      []string                 `json:"affected_specs,omitempty"`
	AffectedADRs       []string                 `json:"affected_adrs,omitempty"`
	ActiveTaskOverlaps []deskkit.OOBTaskOverlap `json:"active_task_overlaps,omitempty"`
	ReflexionOK        *bool                    `json:"reflexion_ok,omitempty"`
	LetterID           *int64                   `json:"letter_id,omitempty"`
	Status             string                   `json:"status"`
	DetectedAt         string                   `json:"detected_at"`
}

type daySummaryResponse struct {
	Date           string                  `json:"date"`
	Rev            int64                   `json:"rev"`
	Priorities     []dayPriorityItem       `json:"priorities"`
	ActiveRuns     []dayActiveRunItem      `json:"active_runs"`
	Telemetry      deskkit.TelemetryTotals `json:"telemetry"`
	Merges         dayMergesSummary        `json:"merges"`
	Zones          dayZoneCounts           `json:"zones"`
	OutOfBand      []dayOOBCommit          `json:"out_of_band,omitempty"`
	OutOfBandCount int                     `json:"out_of_band_count,omitempty"`
	ReturnCodes    ReturnCodeBreakdown     `json:"return_codes"`
	StageLatencies StageLatencyBreakdown   `json:"stage_latencies"`
}

const (
	daySummaryCacheMaxEntries  = 8
	daySummaryCacheLoadTimeout = 30 * time.Second
)

type daySummaryCacheKey struct {
	rev           int64
	date          string
	canSeePrivate bool
	hasReports    bool
	codes         L4Codes
}

func (k daySummaryCacheKey) flightKey() string {
	visibility := "shared"
	if k.canSeePrivate {
		visibility = "private"
	}
	reports := "noreports"
	if k.hasReports {
		reports = "reports"
	}
	return fmt.Sprintf("%d:%s:%s:%s:%s:%s:%s",
		k.rev, k.date, visibility, reports, k.codes.MissingCmd, k.codes.CheckFailed, k.codes.DirtyEval)
}

type cachedDaySummary struct {
	resp     daySummaryResponse
	lastUsed uint64
}

type daySummaryCache struct {
	mu      sync.Mutex
	maxRev  int64
	clock   uint64
	entries map[daySummaryCacheKey]*cachedDaySummary
	group   singleflight.Group
}

var daySummaryCaches sync.Map // *pgxpool.Pool -> *daySummaryCache

func daySummaryCacheForPool(pool *pgxpool.Pool) *daySummaryCache {
	if pool == nil {
		return nil
	}
	if v, ok := daySummaryCaches.Load(pool); ok {
		return v.(*daySummaryCache)
	}
	c := &daySummaryCache{
		entries: make(map[daySummaryCacheKey]*cachedDaySummary, daySummaryCacheMaxEntries),
	}
	actual, _ := daySummaryCaches.LoadOrStore(pool, c)
	return actual.(*daySummaryCache)
}

func (c *daySummaryCache) get(key daySummaryCacheKey) (daySummaryResponse, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[key]
	if !ok {
		return daySummaryResponse{}, false
	}
	c.clock++
	entry.lastUsed = c.clock
	return cloneDaySummaryResponse(entry.resp), true
}

func (c *daySummaryCache) put(key daySummaryCacheKey, val daySummaryResponse) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if key.rev > c.maxRev {
		c.maxRev = key.rev
		for k := range c.entries {
			if k.rev < c.maxRev {
				delete(c.entries, k)
			}
		}
	} else if key.rev < c.maxRev {
		return
	}
	c.clock++
	stored := cachedDaySummary{
		resp:     cloneDaySummaryResponse(val),
		lastUsed: c.clock,
	}
	c.entries[key] = &stored
	for len(c.entries) > daySummaryCacheMaxEntries {
		var oldestKey daySummaryCacheKey
		var oldestClock uint64
		first := true
		for k, v := range c.entries {
			if first || v.lastUsed < oldestClock {
				oldestKey = k
				oldestClock = v.lastUsed
				first = false
			}
		}
		delete(c.entries, oldestKey)
	}
}

func cloneDaySummaryResponse(in daySummaryResponse) daySummaryResponse {
	out := in
	out.Priorities = slices.Clone(in.Priorities)
	out.ActiveRuns = slices.Clone(in.ActiveRuns)
	out.Merges.Recent = slices.Clone(in.Merges.Recent)
	if len(in.OutOfBand) > 0 {
		out.OutOfBand = make([]dayOOBCommit, len(in.OutOfBand))
		for i, item := range in.OutOfBand {
			cp := item
			cp.Files = slices.Clone(item.Files)
			cp.AffectedC4 = slices.Clone(item.AffectedC4)
			cp.AffectedSpecs = slices.Clone(item.AffectedSpecs)
			cp.AffectedADRs = slices.Clone(item.AffectedADRs)
			cp.ActiveTaskOverlaps = slices.Clone(item.ActiveTaskOverlaps)
			if item.ReflexionOK != nil {
				v := *item.ReflexionOK
				cp.ReflexionOK = &v
			}
			if item.LetterID != nil {
				v := *item.LetterID
				cp.LetterID = &v
			}
			out.OutOfBand[i] = cp
		}
	}
	return out
}

func (a *Metrics) DaySummary(ctx context.Context) (daySummaryResponse, error) {
	rev, err := dbgen.New(a.DB).GetDeskRev(ctx)
	if err != nil {
		return daySummaryResponse{}, err
	}
	date := time.Now().UTC().Format("2006-01-02")
	cache := daySummaryCacheForPool(a.DB)
	if cache == nil || rev <= 0 {
		return a.buildDaySummary(ctx, rev, date)
	}
	key := daySummaryCacheKey{
		rev:           rev,
		date:          date,
		canSeePrivate: deskkit.PrincipalFromContext(ctx).CanReviewOrMerge(),
		hasReports:    a.Reports.q != nil,
		codes:         a.Reports.codes,
	}
	if hit, ok := cache.get(key); ok {
		return hit, nil
	}
	if err := ctx.Err(); err != nil {
		return daySummaryResponse{}, err
	}
	ch := cache.group.DoChan(key.flightKey(), func() (any, error) {
		if hit, ok := cache.get(key); ok {
			return hit, nil
		}
		loadCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), daySummaryCacheLoadTimeout)
		defer cancel()
		built, buildErr := a.buildDaySummary(loadCtx, rev, date)
		if buildErr != nil {
			return nil, buildErr
		}
		cache.put(key, built)
		return built, nil
	})
	select {
	case <-ctx.Done():
		return daySummaryResponse{}, ctx.Err()
	case res := <-ch:
		if res.Err != nil {
			return daySummaryResponse{}, res.Err
		}
		return cloneDaySummaryResponse(res.Val.(daySummaryResponse)), nil
	}
}

func (a *Metrics) buildDaySummary(ctx context.Context, rev int64, date string) (daySummaryResponse, error) {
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
	returnCodes, stageLatencies, err := a.Reports.Lifecycle(ctx, time.Time{})
	if err != nil {
		return daySummaryResponse{}, err
	}

	return daySummaryResponse{
		Date:           date,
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

func (a *Metrics) dayPriorities(ctx context.Context) ([]dayPriorityItem, error) {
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

func (a *Metrics) appendDayCriticalPriorities(ctx context.Context, priorities []dayPriorityItem) ([]dayPriorityItem, error) {
	rows, err := dbgen.New(a.DB).DayListCriticalPriorities(ctx)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		priorities = append(priorities, dayPriorityItem{
			Level: "A3",
			Kind:  "critical",
			Task:  fmt.Sprintf("VRN-%d", r.Number),
			Part:  r.Part,
			Title: r.ChangeText,
			URL:   fmt.Sprintf("#msg-%d", r.LetterID),
		})
	}
	return priorities, nil
}

func (a *Metrics) appendDayReviewPriorities(ctx context.Context, priorities []dayPriorityItem) ([]dayPriorityItem, error) {
	err := pgx.BeginTxFunc(ctx, a.DB, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		var err error
		priorities, err = appendProjectedDayReviews(ctx, tx, priorities)
		return err
	})
	if err != nil {
		return nil, err
	}
	return priorities, nil
}

func appendProjectedDayReviews(ctx context.Context, tx pgx.Tx, priorities []dayPriorityItem) ([]dayPriorityItem, error) {
	// This is a project-wide queue. Read all active tasks and include each
	// review step, even when a different part is the task's primary step.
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
		return priorities, nil
	}

	rows, err := dbgen.New(tx).ListDayReviewPriorityDetails(ctx, dbgen.ListDayReviewPriorityDetailsParams{
		TaskIds: taskIDs,
		Parts:   parts,
	})
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		var number int32
		if r.Number != nil {
			number = *r.Number
		}
		item := dayPriorityItem{
			Level: "A2",
			Kind:  "plan",
			Part:  r.Part,
			Title: r.Title,
			Task:  fmt.Sprintf("VRN-%d", number),
			URL:   fmt.Sprintf("#review-%d", r.RequestID),
		}
		if item.Part != "" {
			item.Kind = "result"
		}
		priorities = append(priorities, item)
	}
	return priorities, nil
}

func (a *Metrics) appendDayQuestionPriorities(ctx context.Context, priorities []dayPriorityItem) ([]dayPriorityItem, error) {
	excludePrivate := !deskkit.PrincipalFromContext(ctx).CanReviewOrMerge()
	rows, err := dbgen.New(a.DB).DayListQuestionPriorities(ctx, excludePrivate)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		priorities = append(priorities, dayPriorityItem{
			Level: "A1",
			Kind:  "question",
			Task:  fmt.Sprintf("VRN-%d", r.Number),
			Title: r.Title,
			URL:   fmt.Sprintf("#msg-%d", r.LetterID),
		})
	}
	return priorities, nil
}

func (a *Metrics) dayActiveRuns(ctx context.Context) ([]dayActiveRunItem, error) {
	rows, err := dbgen.New(a.DB).DayListActiveRuns(ctx)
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
			CostUSD:    RoundUSD(r.CostUsd),
		})
	}
	return activeRuns, nil
}

func (a *Metrics) dayTelemetryTotals(ctx context.Context) (deskkit.TelemetryTotals, error) {
	row, err := dbgen.New(a.DB).DayGetTelemetryTotals(ctx)
	if err != nil {
		return deskkit.TelemetryTotals{}, err
	}
	return deskkit.TelemetryTotals{
		Records:    int(row.Records),
		TokensIn:   row.TokensIn,
		TokensOut:  row.TokensOut,
		DurationMS: row.DurationMs,
		CostUSD:    RoundUSD(row.CostUsd),
	}, nil
}

func (a *Metrics) dayMerges(ctx context.Context) (dayMergesSummary, error) {
	q := dbgen.New(a.DB)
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

func (a *Metrics) dayZones(ctx context.Context) (dayZoneCounts, error) {
	q := dbgen.New(a.DB)
	canSeePrivate := deskkit.PrincipalFromContext(ctx).CanReviewOrMerge()
	zc, err := q.DayGetZoneCounts(ctx)
	if err != nil {
		return dayZoneCounts{}, err
	}
	zones := dayZoneCounts{
		Confirmed: int(zc.Confirmed),
		Private:   int(zc.Private),
		Derived:   int(zc.Derived),
	}
	if !canSeePrivate {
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

func (a *Metrics) dayOutOfBand(ctx context.Context) ([]dayOOBCommit, int, error) {
	q := dbgen.New(a.DB)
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
