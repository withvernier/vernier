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
	if binding.Rev != rev || !actionAllowedForTaskKind(req.Kind, task.Kind) {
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

	if err := checkLockedAction(ctx, tx, binding, task.Kind, actor, principal.ProjectID, delegated); err != nil {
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
	q := dbgen.New(tx)
	var task, part, page string
	var plan int32
	var err error
	if req.Kind == ActionCriticalReview {
		row, qErr := q.ResolveCriticalActionRequest(ctx, req.RequestID)
		task, plan, part, page, err = row.TaskID, row.PlanRev, row.Part, row.PageSha256, qErr
	} else {
		row, qErr := q.ResolveReviewActionRequest(ctx, req.RequestID)
		task, plan, part, err = row.TaskID, row.PlanRev, row.Part, qErr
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
	role, err := dbgen.New(tx).LockActionReviewer(ctx, dbgen.LockActionReviewerParams{
		ActorID:   actor,
		ProjectID: principal.ProjectID,
	})
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && role != deskkit.ProjectRoleAdmin && role != deskkit.ProjectRoleMaintainer) {
		return ErrActionForbidden
	}
	return err
}

func actionAllowedForTaskKind(action ActionKind, kind string) bool {
	if kind == "work" {
		return true
	}
	return action == ActionCancelTask && kind == "group"
}

func checkCancelTaskAction(ctx context.Context, q *dbgen.Queries, taskID, taskKind string) error {
	// Cancellation uses the close command's prerequisites. The projection
	// models review steps and has no cancellation action.
	if taskKind == "group" {
		openChildren, err := q.WorkCountOpenChildrenForGroup(ctx, taskID)
		if err != nil {
			return err
		}
		if openChildren != 0 {
			return ErrActionForbidden
		}
		return nil
	}
	state, err := q.GetWorkProgressState(ctx, taskID)
	if err != nil {
		return actionLookupError(err)
	}
	count, err := q.WorkCountActiveRunsForTask(ctx, taskID)
	if err != nil {
		return err
	}
	if state == "evidence_complete" || count != 0 {
		return ErrActionForbidden
	}
	return nil
}

func checkLockedAction(ctx context.Context, tx pgx.Tx, req ActionRequest, taskKind, actor, projectID string, delegated bool) error {
	q := dbgen.New(tx)
	if req.Kind == ActionCancelTask {
		return checkCancelTaskAction(ctx, q, req.TaskID, taskKind)
	}
	facts := projection.TaskActionabilityFacts{TaskID: req.TaskID}
	var err error
	facts.State, err = q.GetWorkProgressState(ctx, req.TaskID)
	if err != nil {
		return actionLookupError(err)
	}

	var reviewer string
	var step projection.Actionability
	var action projection.ActionabilityAction
	var expectedReason string
	if req.Kind == ActionPlanReview {
		action = projection.ActionReviewPlan
		expectedReason = "plan_review_due"
		reviewer, err = lockInboxReview(ctx, tx, req.RequestID)
		facts.PlanReviewer = projectedReviewer(reviewer, actor, delegated)
		step = projection.ComputeTaskActionability(facts, actor).Actionability
	} else {
		partRow, qErr := q.GetPartProgressAndCriticalStatus(ctx, dbgen.GetPartProgressAndCriticalStatusParams{
			TaskID:  req.TaskID,
			PlanRev: req.Plan,
			Part:    req.Part,
		})
		if qErr != nil {
			return actionLookupError(qErr)
		}
		part := projection.PartActionabilityFacts{
			Part:           req.Part,
			State:          partRow.State,
			CriticalStatus: partRow.CriticalStatus,
		}
		if req.Kind == ActionResultReview {
			action = projection.ActionReviewResult
			expectedReason = "result_review_due"
			reviewer, err = lockInboxReview(ctx, tx, req.RequestID)
			part.Reviewer = projectedReviewer(reviewer, actor, delegated)
			if err == nil && req.Verdict == "approve" && partRow.BlockingChecksDueCount > 0 {
				return deskkit.Problem("Нельзя принять результат: остались непройденные обязательные проверки (checks_due).")
			}
		} else {
			action = projection.ActionReviewCritical
			expectedReason = "critical_review_due"
			reviewer, err = lockCriticalReview(ctx, tx, req, projectID)
			part.CriticalReviewer = projectedReviewer(reviewer, actor, delegated)
		}
		step = projection.ComputePartActionability(part, actor).Actionability
	}
	if err != nil {
		return actionLookupError(err)
	}
	if step.Phase != projection.PhaseReview || step.Reason != expectedReason {
		return ErrActionStale
	}
	if step.PrimaryAction != action {
		return ErrActionForbidden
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
	return dbgen.New(tx).LockInboxReview(ctx, requestID)
}

func lockCriticalReview(ctx context.Context, tx pgx.Tx, req ActionRequest, projectID string) (string, error) {
	row, err := dbgen.New(tx).LockCriticalReview(ctx, dbgen.LockCriticalReviewParams{
		ProjectID: projectID,
		LetterID:  req.RequestID,
	})
	if err == nil && !row.OwnerAllowed {
		return "", ErrActionForbidden
	}
	return row.Reviewer, err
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
