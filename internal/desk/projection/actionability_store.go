package projection

import (
	"context"
	"fmt"
	"reflect"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/riskpath"
)

// ActionabilityListOptions scopes the totals by repository and the page by group.
// By default the page contains active tasks. IncludeClosed adds past tasks, and
// selecting GroupPast explicitly returns the history page.
type ActionabilityListOptions struct {
	Viewer        string
	Repo          string // Empty means all repositories in this Desk.
	Group         ActionabilityGroup
	IncludeClosed bool
	Offset        int
	Limit         int // Zero uses a page size of 50.
	// TaskPrefixForRepo resolves a stored repository key. Nil or an empty result uses the default prefix.
	TaskPrefixForRepo func(repo string) string
}

type TaskActionabilityPage struct {
	Tasks  []TaskActionability
	Counts ActionabilityCounts // All work tasks in scope, across groups, before pagination.
}

// ActionabilityQuerier is implemented by a pgx pool, connection, or transaction.
type ActionabilityQuerier interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}

type actionabilityQueryDB struct {
	ActionabilityQuerier
}

func (q actionabilityQueryDB) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	if isNilActionabilityQuerier(q.ActionabilityQuerier) {
		return nil, fmt.Errorf("actionability querier is nil")
	}
	return q.ActionabilityQuerier.Query(ctx, sql, args...)
}

type errActionabilityRow struct {
	err error
}

func (r errActionabilityRow) Scan(...any) error {
	return r.err
}

func (actionabilityQueryDB) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, fmt.Errorf("actionability querier does not support Exec")
}

func (actionabilityQueryDB) QueryRow(context.Context, string, ...any) pgx.Row {
	return errActionabilityRow{err: fmt.Errorf("actionability querier does not support QueryRow")}
}

func (actionabilityQueryDB) CopyFrom(context.Context, pgx.Identifier, []string, pgx.CopyFromSource) (int64, error) {
	return 0, fmt.Errorf("actionability querier does not support CopyFrom")
}

func isNilActionabilityQuerier(db ActionabilityQuerier) bool {
	if db == nil {
		return true
	}
	switch v := reflect.ValueOf(db); v.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Ptr, reflect.Slice:
		return v.IsNil()
	default:
		return false
	}
}

// LoadTaskActionability projects the page and totals from one PostgreSQL
// statement snapshot. SQL loads facts, while the pure projection assigns groups.
func LoadTaskActionability(ctx context.Context, db ActionabilityQuerier, opts ActionabilityListOptions) (TaskActionabilityPage, error) {
	if isNilActionabilityQuerier(db) {
		return TaskActionabilityPage{}, fmt.Errorf("actionability querier is nil")
	}
	if opts.Offset < 0 || opts.Limit < 0 {
		return TaskActionabilityPage{}, fmt.Errorf("actionability offset and limit must be non-negative")
	}
	switch opts.Group {
	case "", GroupMine, GroupOther, GroupPast:
	default:
		return TaskActionabilityPage{}, fmt.Errorf("invalid actionability group %q", opts.Group)
	}
	if opts.Limit == 0 {
		opts.Limit = 50
	}
	var dbtx dbgen.DBTX
	if v, ok := db.(dbgen.DBTX); ok {
		dbtx = v
	} else {
		dbtx = actionabilityQueryDB{db}
	}
	rows, err := dbgen.New(dbtx).LoadTaskActionability(ctx, dbgen.LoadTaskActionabilityParams{
		Repo:   opts.Repo,
		Viewer: opts.Viewer,
	})
	if err != nil {
		return TaskActionabilityPage{}, fmt.Errorf("query task actionability: %w", err)
	}
	factsList := collectActionabilityFacts(rows, opts)
	openQuestions, err := loadOpenQuestionTasks(ctx, db, factsList)
	if err != nil {
		return TaskActionabilityPage{}, err
	}
	tasks := make([]TaskActionability, 0, len(factsList))
	for i := range factsList {
		factsList[i].OpenQuestion = openQuestions[factsList[i].TaskID]
		tasks = append(tasks, ComputeTaskActionability(factsList[i], opts.Viewer))
	}
	page := TaskActionabilityPage{
		Tasks:  make([]TaskActionability, 0, min(opts.Limit, len(tasks))),
		Counts: SummarizeActionabilityCounts(tasks),
	}
	for _, task := range tasks {
		if opts.Group != "" && task.Group != opts.Group {
			continue
		}
		if task.Group == GroupPast && !opts.IncludeClosed && opts.Group != GroupPast {
			continue
		}
		if opts.Offset > 0 {
			opts.Offset--
			continue
		}
		page.Tasks = append(page.Tasks, task)
		if len(page.Tasks) == opts.Limit {
			break
		}
	}
	return page, nil
}

func collectActionabilityFacts(rows []dbgen.LoadTaskActionabilityRow, opts ActionabilityListOptions) []TaskActionabilityFacts {
	var list []TaskActionabilityFacts
	var facts TaskActionabilityFacts
	prefixes := make(map[string]string)
	allPartsMerged := true
	appendTask := func() {
		facts.MergeVerified = facts.MergeVerified && allPartsMerged
		list = append(list, facts)
	}
	for _, row := range rows {
		task, part, repo := actionabilityFactsFromRow(row, opts.Viewer)
		if task.TaskID != facts.TaskID {
			if facts.TaskID != "" {
				appendTask()
			}
			prefix, cached := prefixes[repo]
			if !cached && opts.TaskPrefixForRepo != nil {
				prefix = opts.TaskPrefixForRepo(repo)
				prefixes[repo] = prefix
			}
			task.Code = riskpath.FormatTaskKey(prefix, int64(task.Number))
			facts = task
			allPartsMerged = true
		}
		if part.Part != "" {
			facts.Parts = append(facts.Parts, part)
			facts.MergeVerified = facts.MergeVerified || part.MergeVerified
			allPartsMerged = allPartsMerged && part.State == "accepted" && !part.MergeDue
		}
	}
	if facts.TaskID != "" {
		appendTask()
	}
	return list
}

func loadOpenQuestionTasks(ctx context.Context, db ActionabilityQuerier, factsList []TaskActionabilityFacts) (map[string]bool, error) {
	if len(factsList) == 0 {
		return nil, nil
	}
	if isNilActionabilityQuerier(db) {
		return nil, fmt.Errorf("actionability querier is nil")
	}
	dbtx, ok := db.(dbgen.DBTX)
	if !ok {
		return nil, nil
	}
	numbers := make(map[int32]bool, len(factsList))
	for _, f := range factsList {
		if f.Lifecycle == "" || f.Lifecycle == LifecycleOpen {
			numbers[f.Number] = true
		}
	}
	if len(numbers) == 0 {
		return nil, nil
	}
	q := dbgen.New(dbtx)
	openRows, err := q.DayListQuestionPriorities(ctx, false)
	if err != nil {
		return nil, fmt.Errorf("list open question priorities: %w", err)
	}
	if len(openRows) == 0 {
		return nil, nil
	}
	letterIDs := make([]int64, 0, len(openRows))
	seenLetters := make(map[int64]bool, len(openRows))
	for _, row := range openRows {
		if !numbers[row.Number] || seenLetters[row.LetterID] {
			continue
		}
		seenLetters[row.LetterID] = true
		letterIDs = append(letterIDs, row.LetterID)
	}
	if len(letterIDs) == 0 {
		return nil, nil
	}
	taskIDs, err := q.ListOpenQuestionTaskIDsByLetterIDs(ctx, letterIDs)
	if err != nil {
		return nil, fmt.Errorf("list open question tasks: %w", err)
	}
	openTasks := make(map[string]bool, len(taskIDs))
	for _, taskID := range taskIDs {
		openTasks[taskID] = true
	}
	return openTasks, nil
}

func actionabilityFactsFromRow(row dbgen.LoadTaskActionabilityRow, viewer string) (TaskActionabilityFacts, PartActionabilityFacts, string) {
	var number int32
	if row.Number != nil {
		number = *row.Number
	}
	task := TaskActionabilityFacts{
		TaskID:             row.TaskID,
		Number:             number,
		Title:              row.Title,
		Lifecycle:          ActionabilityLifecycle(row.Lifecycle),
		State:              row.State,
		PlanDecisionOrigin: row.PlanDecisionOrigin,
	}
	part := PartActionabilityFacts{
		Part:                   row.Part,
		State:                  row.PartState,
		ActiveRun:              row.ActiveRun,
		DependencyBlocked:      row.DependencyBlocked,
		CriticalStatus:         row.CriticalStatus,
		ChecksDue:              row.ChecksDue,
		MergeDue:               row.MergeDue,
		MergeVerified:          row.MergeVerified,
		DecisionOrigin:         row.DecisionOrigin,
		CriticalDecisionOrigin: row.CriticalDecisionOrigin,
	}

	task.Planner = resolveActionabilityOwner(row.OwnerID, row.OwnerKind, OwnerHuman)
	task.PlanReviewer = resolveActionabilityReviewer(row.PlanReviewerID, row.PlanReviewerKind, viewer, row.SharedReviewer)
	task.QuestionOwner = resolveActionabilityQuestionOwner(task.PlanReviewer, row.OwnerID, row.OwnerKind, viewer, row.SharedReviewer)
	part.Executor = task.Planner
	if part.ActiveRun {
		part.Executor = resolveActionabilityOwner(row.HolderID, row.HolderKind, OwnerAgent)
	}
	part.Reviewer = resolveActionabilityReviewer(row.ReviewerID, row.ReviewerKind, viewer, row.SharedReviewer)
	part.CriticalReviewer = task.PlanReviewer
	part.MergeOwner = task.Planner
	return task, part, row.Repo
}

func resolveActionabilityReviewer(id, kind, viewer string, sharedReviewer bool) ActionabilityOwner {
	if sharedReviewer && (id == "*" || id == "local") {
		return ActionabilityOwner{Kind: OwnerHuman, ID: viewer}
	}
	if id == "*" {
		return ActionabilityOwner{Kind: OwnerHuman}
	}
	return resolveActionabilityOwner(id, kind, OwnerHuman)
}

func resolveActionabilityQuestionOwner(planReviewer ActionabilityOwner, ownerID, ownerKind, viewer string, sharedReviewer bool) ActionabilityOwner {
	if planReviewer.Kind != "" && planReviewer.Kind != OwnerNone {
		return planReviewer
	}
	if ownerID != "" && ownerKind != "agent" && ownerKind != "connector" && ownerKind != "disabled" {
		return resolveActionabilityReviewer(ownerID, ownerKind, viewer, sharedReviewer)
	}
	if sharedReviewer {
		return ActionabilityOwner{Kind: OwnerHuman, ID: viewer}
	}
	return ActionabilityOwner{Kind: OwnerHuman}
}

func resolveActionabilityOwner(id, kind string, fallback ActionabilityOwnerKind) ActionabilityOwner {
	switch {
	case id == "", kind == "disabled":
		return ActionabilityOwner{Kind: OwnerNone}
	case id == "local":
		// The storage sentinel represents the operator in local mode.
		return ActionabilityOwner{Kind: OwnerHuman, ID: id}
	case kind == "":
		return ActionabilityOwner{Kind: fallback, ID: id}
	case kind == "connector":
		return ActionabilityOwner{Kind: OwnerSystem, ID: id}
	default:
		return ActionabilityOwner{Kind: ActionabilityOwnerKind(kind), ID: id}
	}
}
