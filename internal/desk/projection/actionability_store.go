package projection

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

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

// LoadTaskActionability projects the page and totals from one PostgreSQL
// statement snapshot. SQL loads facts, while the pure projection assigns groups.
func LoadTaskActionability(ctx context.Context, db ActionabilityQuerier, opts ActionabilityListOptions) (TaskActionabilityPage, error) {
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
	rows, err := db.Query(ctx, loadTaskActionabilitySQL, opts.Repo, opts.Viewer)
	if err != nil {
		return TaskActionabilityPage{}, fmt.Errorf("query task actionability: %w", err)
	}
	factsList, err := collectActionabilityFacts(rows, opts)
	rows.Close()
	if err != nil {
		return TaskActionabilityPage{}, err
	}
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

func collectActionabilityFacts(rows pgx.Rows, opts ActionabilityListOptions) ([]TaskActionabilityFacts, error) {
	var list []TaskActionabilityFacts
	var facts TaskActionabilityFacts
	prefixes := make(map[string]string)
	allPartsMerged := true
	appendTask := func() {
		facts.MergeVerified = facts.MergeVerified && allPartsMerged
		list = append(list, facts)
	}
	for rows.Next() {
		task, part, repo, err := scanActionabilityRow(rows, opts.Viewer)
		if err != nil {
			return nil, fmt.Errorf("scan task actionability: %w", err)
		}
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
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read task actionability: %w", err)
	}
	if facts.TaskID != "" {
		appendTask()
	}
	return list, nil
}

func loadOpenQuestionTasks(ctx context.Context, db ActionabilityQuerier, factsList []TaskActionabilityFacts) (map[string]bool, error) {
	if len(factsList) == 0 {
		return nil, nil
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
	openTasks := make(map[string]bool)
	for _, row := range openRows {
		if !numbers[row.Number] {
			continue
		}
		qCtx, err := q.AutonomyGetQuestionContext(ctx, row.LetterID)
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("load question context %d: %w", row.LetterID, err)
		}
		if qCtx.Answer == "" && qCtx.PlanRev == qCtx.CurrentPlanRev {
			openTasks[qCtx.TaskID] = true
		}
	}
	return openTasks, nil
}

func scanActionabilityRow(row pgx.Rows, viewer string) (TaskActionabilityFacts, PartActionabilityFacts, string, error) {
	var task TaskActionabilityFacts
	var part PartActionabilityFacts
	var repo string
	var ownerID, ownerKind, planReviewerID, planReviewerKind, reviewerID, reviewerKind, holderID, holderKind string
	var sharedReviewer bool
	err := row.Scan(
		&task.TaskID, &task.Number, &task.Title, &repo, &task.Lifecycle, &task.State, &ownerID, &ownerKind,
		&planReviewerID, &planReviewerKind, &task.PlanDecisionOrigin, &sharedReviewer,
		&part.Part, &part.State, &reviewerID, &reviewerKind, &holderID, &holderKind, &part.ActiveRun,
		&part.DependencyBlocked, &part.CriticalStatus, &part.ChecksDue, &part.MergeDue, &part.MergeVerified,
		&part.DecisionOrigin, &part.CriticalDecisionOrigin,
	)
	if err != nil {
		return task, part, repo, err
	}

	task.Planner = resolveActionabilityOwner(ownerID, ownerKind, OwnerHuman)
	task.PlanReviewer = resolveActionabilityReviewer(planReviewerID, planReviewerKind, viewer, sharedReviewer)
	task.QuestionOwner = resolveActionabilityQuestionOwner(task.PlanReviewer, ownerID, ownerKind, viewer, sharedReviewer)
	part.Executor = task.Planner
	if part.ActiveRun {
		part.Executor = resolveActionabilityOwner(holderID, holderKind, OwnerAgent)
	}
	part.Reviewer = resolveActionabilityReviewer(reviewerID, reviewerKind, viewer, sharedReviewer)
	part.CriticalReviewer = task.PlanReviewer
	part.MergeOwner = task.Planner
	return task, part, repo, nil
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

const loadTaskActionabilitySQL = `
WITH viewer AS (
    SELECT EXISTS (
        SELECT FROM project_member pm JOIN actor a ON a.id = pm.actor_id
        WHERE pm.actor_id = $2 AND pm.role IN ('admin', 'maintainer')
          AND a.kind = 'human' AND a.disabled_at IS NULL
    ) AS shared_reviewer
)
SELECT t.id::text, i.number, t.title, i.repo, COALESCE(t.closed_status, ''), w.state,
       t.owner_id, COALESCE(CASE WHEN owner.disabled_at IS NOT NULL THEN 'disabled' ELSE owner.kind END, ''),
       COALESCE(plan_inbox.reviewer, plan_request.reviewer, ''),
       COALESCE(CASE WHEN plan_actor.disabled_at IS NOT NULL THEN 'disabled' ELSE plan_actor.kind END, ''),
       COALESCE(plan_origin.origin, ''), viewer.shared_reviewer,
       COALESCE(p.part, ''), COALESCE(p.state, ''), COALESCE(result_inbox.reviewer, ''),
       COALESCE(CASE WHEN result_actor.disabled_at IS NOT NULL THEN 'disabled' ELSE result_actor.kind END, ''),
       COALESCE(run.holder, ''),
       COALESCE(CASE WHEN holder.disabled_at IS NOT NULL THEN 'disabled' ELSE holder.kind END, ''), run.id IS NOT NULL,
       EXISTS (` + blockedActionabilityDependencySQL + `),
       COALESCE(gate.status, ''), COALESCE(cardinality(p.checks_due) > 0, false),
       COALESCE(cardinality(p.repos_due) > 0, false),
       COALESCE(p.state = 'accepted' AND p.target_branches <> '{}' AND cardinality(p.repos_due) = 0, false),
       COALESCE(result_origin.origin, ''), COALESCE(critical_origin.origin, '')
FROM item i
JOIN task t ON t.id = i.task_id
JOIN work_progress w ON w.task_id = i.task_id
CROSS JOIN viewer
LEFT JOIN current_plan plan ON plan.task_id = i.task_id
LEFT JOIN review_request plan_request ON plan_request.id = plan.request_id
LEFT JOIN inbox plan_inbox ON plan_inbox.id = plan.request_id
LEFT JOIN decision_origin plan_origin ON plan_origin.request_id = plan.request_id
LEFT JOIN submission plan_body ON plan_body.request_id = plan.request_id
LEFT JOIN part_progress p ON (p.task_id, p.plan_rev) = (plan.task_id, plan.plan_rev)
    AND plan.verdict = 'approve'
LEFT JOIN inbox result_inbox ON result_inbox.id = p.request_id AND result_inbox.plan_rev = p.plan_rev
LEFT JOIN decision_origin result_origin ON result_origin.request_id = p.request_id
LEFT JOIN critical_gate gate ON gate.task_id = p.task_id AND gate.part = p.part
LEFT JOIN critical_decision_origin critical_origin ON critical_origin.letter_id = gate.letter_id
    AND gate.plan_rev = p.plan_rev
LEFT JOIN work_run run ON (run.task_id, run.plan_rev, run.part) = (p.task_id, p.plan_rev, p.part)
    AND run.ended_at IS NULL AND run.parent_run_id IS NULL
LEFT JOIN actor owner ON owner.id = t.owner_id
LEFT JOIN actor plan_actor ON plan_actor.id = COALESCE(plan_inbox.reviewer, plan_request.reviewer)
LEFT JOIN actor result_actor ON result_actor.id = result_inbox.reviewer
LEFT JOIN actor holder ON holder.id = run.holder
WHERE ($1 = '' OR i.repo = $1)
ORDER BY i.updated_rev DESC, i.number DESC, p.part
`

// A dependency is satisfied by acceptance of the referenced part in its current
// approved plan, or complete evidence for a reference to a whole task.
const blockedActionabilityDependencySQL = `
    SELECT
    FROM LATERAL (
        SELECT CASE WHEN p.part ~ '^R[1-9][0-9]?$' AND pg_input_is_valid(plan_body.body, 'jsonb')
                    THEN plan_body.body::jsonb -> (substring(p.part, 2)::int - 1) -> 'Depends'
               END AS dependencies
    ) AS plan_part_body
    CROSS JOIN LATERAL jsonb_array_elements_text(
        CASE WHEN jsonb_typeof(plan_part_body.dependencies) = 'array'
             THEN plan_part_body.dependencies ELSE '[]'::jsonb END
    ) AS ref(raw)
    CROSS JOIN LATERAL (
        SELECT upper(btrim(ref.raw)) AS key,
               regexp_match(upper(btrim(ref.raw)), '^[A-Z][A-Z0-9]{1,9}-([1-9][0-9]*)(?::(R[1-9][0-9]?))?$') AS target
    ) AS dep
    LEFT JOIN item dep_item ON dep_item.number = CASE WHEN pg_input_is_valid(dep.target[1], 'integer') THEN dep.target[1]::int END
    WHERE (p.state IN ('missing', 'returned', 'stale', 'resubmit'))
      AND NOT CASE
        WHEN dep.key ~ '^R[1-9][0-9]?$' THEN EXISTS (
            SELECT FROM current_part x
            WHERE x.task_id = p.task_id AND x.plan_rev = p.plan_rev AND x.part = dep.key AND x.state = 'accepted'
        )
        WHEN dep.target[2] IS NOT NULL THEN EXISTS (
            SELECT FROM current_plan cp JOIN current_part x USING (task_id, plan_rev)
            WHERE cp.task_id = dep_item.task_id AND cp.verdict = 'approve'
              AND x.part = dep.target[2] AND x.state = 'accepted'
        )
        WHEN dep.target[1] IS NOT NULL THEN EXISTS (
            SELECT FROM work_progress wp WHERE wp.task_id = dep_item.task_id AND wp.state = 'evidence_complete'
        )
        ELSE false
      END
`
