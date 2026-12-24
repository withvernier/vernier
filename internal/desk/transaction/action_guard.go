package transaction

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/projection"
)

var (
	ErrActionStale     = deskkit.Conflict("Action no longer matches the current Desk state")
	ErrTaskClosed      = deskkit.Conflict("Task is closed")
	ErrActionForbidden = deskkit.Forbidden("Actor cannot perform this action")
)

type ActionKind string

const (
	ActionPlanReview     ActionKind = "plan"
	ActionResultReview   ActionKind = "result"
	ActionCriticalReview ActionKind = "critical"
	ActionCancelTask     ActionKind = "cancel"
)

// ActionRequest binds a review verdict to a review request or critical letter.
// Cancel uses a task UUID. Rev is the Desk revision from which the action was offered.
type ActionRequest struct {
	Kind       ActionKind
	Verdict    string
	Rev        int64
	RequestID  int64
	TaskID     string
	Plan       int32
	Part       string
	PageSHA256 string
}

// ActionPrincipal is assembled by a server command handler using verified identity.
// AuthorizeDelegation must apply the current autonomy policy to the exact action
// using the supplied transaction. It is required for internal automation actors.
type ActionPrincipal struct {
	deskkit.Principal
	ProjectID           string
	AuthorizeDelegation func(context.Context, pgx.Tx, ActionRequest) (bool, error)
	projectRepo         string
}

type ExecutionContext struct {
	ActionRequest
	ActorID        string
	DecisionOrigin string
}

func (w Work) actionPrincipal() ActionPrincipal {
	p := deskkit.PrincipalFromContext(w.Context)
	// Internal callers of Work without a request identity use Desk's local
	// operator. HTTP and MCP supply their authenticated principal.
	if p == (deskkit.Principal{Role: deskkit.RoleUnknown, ID: "unknown"}) {
		p.Role = deskkit.RoleOperator
	}
	principal := ActionPrincipal{Principal: p}
	if w.Services != nil {
		principal.ProjectID = w.Services.Project
	}
	// Authenticated user sessions and PATs are scoped by the persistent
	// project ID. Internal callers may still use the legacy repository key.
	if p.ID == "user:"+p.ActorID || p.ID == "pat:"+p.ActorID || p.ActorID == "" {
		principal.projectRepo = principal.ProjectID
	}
	if principal.ProjectID == "" {
		principal.ProjectID = "default"
	}
	return principal
}

func decisionActionError(err error) error {
	if errors.Is(err, ErrTaskClosed) {
		return deskkit.BadRequest(err.Error(), err)
	}
	return err
}

// AuthorizeAndLockAction checks the current action under its write locks.
// Use a Read Committed transaction and apply the returned binding and audit
// attribution within that transaction. The caller owns commit and rollback.
func AuthorizeAndLockAction(ctx context.Context, tx pgx.Tx, req ActionRequest, principal ActionPrincipal) (ExecutionContext, error) {
	actor := strings.TrimSpace(principal.ActorID)
	delegated := actor == AutonomyActorCoordinator || actor == AutonomyActorSystem
	switch {
	case delegated:
		if principal.AuthorizeDelegation == nil || req.Verdict != "approve" || req.Kind == ActionCancelTask {
			return ExecutionContext{}, ErrActionForbidden
		}
	case !principal.IsOperator() || !principal.CanReviewOrMerge():
		return ExecutionContext{}, ErrActionForbidden
	case actor == "":
		actor = "local"
	}

	binding, err := resolveActionRequest(ctx, tx, req)
	if err != nil {
		return ExecutionContext{}, err
	}
	q := dbgen.New(tx)
	// Use Desk's write order: item revision, Desk revision, task, then request.
	if _, err := q.LockItemRevForUpdate(ctx, binding.TaskID); err != nil {
		return ExecutionContext{}, actionLookupError(err)
	}
	rev, err := q.LockDeskRevForUpdate(ctx)
	if err != nil {
		return ExecutionContext{}, err
	}
	task, err := q.WorkLockTaskForCloseByID(ctx, binding.TaskID)
	if err != nil {
		return ExecutionContext{}, actionLookupError(err)
	}
	if task.ClosedStatus != "" {
		return ExecutionContext{}, deskkit.Conflict("Задача закрыта ("+task.ClosedStatus+")", ErrTaskClosed)
	}
	if binding.Rev != rev || task.Kind != "work" {
		return ExecutionContext{}, ErrActionStale
	}

	if principal.projectRepo != "" && (actor != "local" || req.Kind == ActionCriticalReview) {
		project, err := q.GetProjectIdentity(ctx, principal.projectRepo)
		if err == nil {
			principal.ProjectID = project.ProjectID
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return ExecutionContext{}, err
		}
	}
	origin := authorshipHumanDirect
	if delegated {
		origin = authorshipDelegatedAuto
	} else if err := lockActionReviewer(ctx, tx, actor, principal); err != nil {
		return ExecutionContext{}, err
	}

	if err := checkLockedAction(ctx, tx, binding, actor, principal.ProjectID, delegated); err != nil {
		return ExecutionContext{}, err
	}
	if delegated {
		allowed, err := principal.AuthorizeDelegation(ctx, tx, binding)
		if err != nil {
			return ExecutionContext{}, err
		}
		if !allowed {
			return ExecutionContext{}, ErrActionForbidden
		}
	}
	return ExecutionContext{ActionRequest: binding, ActorID: actor, DecisionOrigin: origin}, nil
}

func resolveActionRequest(ctx context.Context, tx pgx.Tx, req ActionRequest) (ActionRequest, error) {
	switch req.Kind {
	case ActionCancelTask:
		if !deskkit.IsUUID(req.TaskID) || req.RequestID != 0 || req.Verdict != "" ||
			req.Part != "" || req.Plan != 0 || req.PageSHA256 != "" {
			return ActionRequest{}, ErrActionStale
		}
		req.TaskID = strings.ToLower(req.TaskID)
		return req, nil
	case ActionPlanReview, ActionResultReview, ActionCriticalReview:
		if req.RequestID <= 0 || (req.Verdict != "approve" && req.Verdict != "return") {
			return ActionRequest{}, ErrActionStale
		}
	default:
		return ActionRequest{}, ErrActionForbidden
	}
	// Review/critical requests are append-only. Resolve their scope before
	// acquiring locks, then validate currentness in a new statement under lock.
	var task, part, page string
	var plan int32
	var err error
	if req.Kind == ActionCriticalReview {
		err = tx.QueryRow(ctx, `
			SELECT task_id::text, plan_rev, part, page_sha256
			FROM critical_request WHERE letter_id = $1
		`, req.RequestID).Scan(&task, &plan, &part, &page)
	} else {
		err = tx.QueryRow(ctx, `
			SELECT task_id::text, plan_rev, COALESCE(part, '')
			FROM review_request WHERE id = $1
		`, req.RequestID).Scan(&task, &plan, &part)
	}
	if err != nil {
		return ActionRequest{}, actionLookupError(err)
	}
	if (req.Kind == ActionResultReview && part == "") || (req.Kind == ActionPlanReview && part != "") ||
		(req.TaskID != "" && !strings.EqualFold(req.TaskID, task)) ||
		(req.Plan != 0 && req.Plan != plan) || (req.Part != "" && req.Part != part) ||
		req.PageSHA256 != page {
		return ActionRequest{}, ErrActionStale
	}
	req.TaskID, req.Part, req.Plan = task, part, plan
	return req, nil
}

func lockActionReviewer(ctx context.Context, tx pgx.Tx, actor string, principal ActionPrincipal) error {
	if actor == "local" && strings.TrimSpace(principal.ActorID) == "" {
		return nil
	}
	var role string
	err := tx.QueryRow(ctx, `
		SELECT m.role FROM project_member m JOIN actor a ON a.id = m.actor_id
		WHERE m.actor_id = $1 AND m.project_id = $2 AND a.kind = 'human' AND a.disabled_at IS NULL
		FOR SHARE OF m, a
	`, actor, principal.ProjectID).Scan(&role)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && role != deskkit.ProjectRoleAdmin && role != deskkit.ProjectRoleMaintainer) {
		return ErrActionForbidden
	}
	return err
}

func checkLockedAction(ctx context.Context, tx pgx.Tx, req ActionRequest, actor, projectID string, delegated bool) error {
	facts := projection.TaskActionabilityFacts{TaskID: req.TaskID}
	err := tx.QueryRow(ctx, `SELECT state FROM work_progress WHERE task_id = $1::uuid`, req.TaskID).Scan(&facts.State)
	if err != nil {
		return actionLookupError(err)
	}
	if req.Kind == ActionCancelTask {
		count, err := dbgen.New(tx).WorkCountActiveRunsForTask(ctx, req.TaskID)
		if err != nil {
			return err
		}
		// Cancellation uses the close command's prerequisites. The projection
		// models review steps and has no cancellation action.
		if facts.State == "evidence_complete" || count != 0 {
			return ErrActionForbidden
		}
		return nil
	}

	var reviewer string
	var step projection.Actionability
	var action projection.ActionabilityAction
	if req.Kind == ActionPlanReview {
		action = projection.ActionReviewPlan
		reviewer, err = lockInboxReview(ctx, tx, req.RequestID)
		facts.PlanReviewer = projectedReviewer(reviewer, actor, delegated)
		step = projection.ComputeTaskActionability(facts, actor).Actionability
	} else {
		part := projection.PartActionabilityFacts{Part: req.Part}
		err = tx.QueryRow(ctx, `
			SELECT p.state, COALESCE(g.status, '')
			FROM part_progress p LEFT JOIN critical_gate g USING (task_id, part)
			WHERE p.task_id = $1::uuid AND p.plan_rev = $2 AND p.part = $3
		`, req.TaskID, req.Plan, req.Part).Scan(&part.State, &part.CriticalStatus)
		if err != nil {
			return actionLookupError(err)
		}
		if req.Kind == ActionResultReview {
			action = projection.ActionReviewResult
			reviewer, err = lockInboxReview(ctx, tx, req.RequestID)
			part.Reviewer = projectedReviewer(reviewer, actor, delegated)
		} else {
			action = projection.ActionReviewCritical
			reviewer, err = lockCriticalReview(ctx, tx, req, projectID)
			part.CriticalReviewer = projectedReviewer(reviewer, actor, delegated)
		}
		step = projection.ComputePartActionability(part, actor).Actionability
	}
	if err != nil {
		return actionLookupError(err)
	}
	if step.PrimaryAction != action {
		return ErrActionStale
	}
	if req.Verdict == "return" {
		action = projection.ActionReturn
	}
	if !slices.Contains(step.AvailableActions, action) {
		return ErrActionForbidden
	}
	return nil
}

func lockInboxReview(ctx context.Context, tx pgx.Tx, requestID int64) (string, error) {
	var reviewer string
	err := tx.QueryRow(ctx, `
		SELECT r.reviewer FROM review_request r JOIN inbox i ON i.id = r.id
		WHERE r.id = $1 FOR UPDATE OF r
	`, requestID).Scan(&reviewer)
	return reviewer, err
}

func lockCriticalReview(ctx context.Context, tx pgx.Tx, req ActionRequest, projectID string) (string, error) {
	var reviewer string
	var ownerAllowed bool
	err := tx.QueryRow(ctx, `
		SELECT r.reviewer, t.owner_id = 'local' OR EXISTS (
			SELECT 1 FROM project_member m JOIN actor a ON a.id = m.actor_id
			WHERE m.actor_id = t.owner_id AND m.project_id = $2 AND a.disabled_at IS NULL
			FOR SHARE OF m, a
		)
		FROM critical_request c
		JOIN critical_gate g USING (letter_id, task_id, plan_rev, part, page_sha256)
		JOIN current_plan p USING (task_id, plan_rev)
		JOIN review_request r ON r.id = p.request_id
		JOIN task t ON t.id = c.task_id
		WHERE c.letter_id = $1 AND g.status = 'pending'
		FOR UPDATE OF r, c
	`, req.RequestID, projectID).Scan(&reviewer, &ownerAllowed)
	if err == nil && !ownerAllowed {
		return "", ErrActionForbidden
	}
	return reviewer, err
}

func projectedReviewer(reviewer, actor string, delegated bool) projection.ActionabilityOwner {
	if delegated {
		if reviewer == "local" {
			return projection.ActionabilityOwner{Kind: projection.OwnerAgent, ID: actor}
		}
	} else if reviewer == actor || reviewer == "local" || (reviewer == "*" && actor != "local") {
		return projection.ActionabilityOwner{Kind: projection.OwnerHuman, ID: actor}
	}
	return projection.ActionabilityOwner{}
}

func actionLookupError(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrActionStale
	}
	return err
}
