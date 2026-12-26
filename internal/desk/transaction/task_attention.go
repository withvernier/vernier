package transaction

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
)

const (
	authorshipHumanDirect   = "human_direct"
	authorshipDelegatedAuto = "delegated_auto"
	authorshipAgent         = "agent"
	authorshipSystem        = "system"
	authorshipExternal      = "external"
	authorshipLegacy        = "legacy_unknown"
)

type taskMessageOriginKey struct{}

type taskMessageOrigin struct {
	projectID     string
	credentialRef string
	delegated     bool
}

// WithInteractiveTaskMessage marks one verified interactive send. The ingress must
// establish thread write access and interactive intent before setting this context.
// credentialRef is an opaque server-side reference, never a credential value.
func WithInteractiveTaskMessage(ctx context.Context, projectID, credentialRef string) context.Context {
	if origin, _ := ctx.Value(taskMessageOriginKey{}).(taskMessageOrigin); origin.delegated {
		return ctx
	}
	return context.WithValue(ctx, taskMessageOriginKey{}, taskMessageOrigin{
		projectID: projectID, credentialRef: credentialRef,
	})
}

// WithDelegatedTaskMessage marks automation acting on behalf of a user,
// including automation running with a user session.
func WithDelegatedTaskMessage(ctx context.Context) context.Context {
	return context.WithValue(ctx, taskMessageOriginKey{}, taskMessageOrigin{delegated: true})
}

func (w Work) receiveAuthorship(c Command, account string) string {
	switch account {
	case mailAccount, "eml", "jira", "messenger", "git":
		return authorshipExternal
	case "system":
		return authorshipSystem
	case "mcp":
		return authorshipAgent
	}

	p := deskkit.PrincipalFromContext(w.Context)
	origin, _ := w.Context.Value(taskMessageOriginKey{}).(taskMessageOrigin)
	switch {
	case p.IsAgent():
		return authorshipAgent
	case p.IsConnector():
		return authorshipExternal
	case c.Action == "receive" && origin.delegated:
		return authorshipDelegatedAuto
	case account == "local" && c.Action == "receive" && c.Run == 0 &&
		p.IsOperator() && p.ID != "" && attentionSourceRole(p) != "" && origin.projectID != "":
		return authorshipHumanDirect
	default:
		return authorshipLegacy
	}
}

func provenanceAuthorship(prov ProvenanceInput) string {
	if prov.authorship != "" {
		return prov.authorship
	}
	// The separate provenance ingress uses server-selected channels.
	switch prov.Channel {
	case "eml", "jira", "messenger", "git":
		return authorshipExternal
	case "system":
		return authorshipSystem
	case "mcp":
		return authorshipAgent
	default:
		return authorshipLegacy
	}
}

func attentionSourceRole(p deskkit.Principal) string {
	switch p.ProjectRole {
	case deskkit.ProjectRoleAdmin, deskkit.ProjectRoleMaintainer, deskkit.ProjectRoleMember:
		if p.ActorID != "" {
			return p.ProjectRole
		}
	case "":
		if p.ID == "operator:session" && p.ActorID == "" {
			return deskkit.ProjectRoleAdmin
		}
	}
	return ""
}

func (w Work) finishTaskMessage(c Command, letterID int64, prov ProvenanceInput, explicitThread bool, writeErr error) error {
	if writeErr != nil || prov.authorship != authorshipHumanDirect {
		return writeErr
	}

	q := dbgen.New(w.Tx)
	origin, _ := w.Context.Value(taskMessageOriginKey{}).(taskMessageOrigin)
	project, err := q.GetProjectIdentity(w.Context, w.Services.Project)
	if err != nil {
		return fmt.Errorf("resolve task attention project: %w", err)
	}
	if project.ProjectID != origin.projectID {
		return problem("Проект отправки не совпадает с проектом треда")
	}
	if !explicitThread || c.Task == "" || c.Private || prov.Integrity != "trusted" || prov.Confidentiality != "public" {
		return nil
	}
	kind, err := q.QuestionGetTaskKind(w.Context, c.Task)
	if err != nil {
		return err
	}
	if kind != "work" {
		return nil
	}

	var credentialRef *string
	if origin.credentialRef != "" {
		credentialRef = &origin.credentialRef
	}
	row, err := q.EnqueueTaskAttention(w.Context, dbgen.EnqueueTaskAttentionParams{
		ProjectID:           project.ProjectID,
		TaskID:              c.Task,
		SourceLetterID:      letterID,
		SourceActorID:       currentActorID(w.Context),
		SourceRole:          attentionSourceRole(deskkit.PrincipalFromContext(w.Context)),
		SourceCredentialRef: credentialRef,
	})
	if err != nil {
		return fmt.Errorf("enqueue task attention for letter %d: %w", letterID, err)
	}
	if w.Services != nil && w.Services.EnqueueTaskAttentionTx != nil {
		if err := w.Services.EnqueueTaskAttentionTx(w.Context, w.Tx, row.ProjectID, row.ID); err != nil {
			return fmt.Errorf("enqueue task attention river job %d: %w", row.ID, err)
		}
	}
	return nil
}

// SubmitRemediation describes an actionable self-correction hint returned when submit is blocked.
type SubmitRemediation struct {
	Violation       string `json:"violation"`
	RuleID          string `json:"rule_id"`
	RemediationHint string `json:"remediation_hint"`
	NextCmd         string `json:"next_cmd"`
}

// PendingAttentionSubmitError is a structured application/problem+json refusal
// returned by applySubmit when open waiting_worker task_attention obligations remain.
type PendingAttentionSubmitError struct {
	Status              int                `json:"status"`
	Title               string             `json:"title"`
	Detail              string             `json:"detail"`
	Code                string             `json:"code"`
	PendingAttentionIDs []int64            `json:"pending_attention_ids"`
	SourceURIs          []string           `json:"source_uris"`
	Remediation         *SubmitRemediation `json:"remediation"`
}

func (e *PendingAttentionSubmitError) Error() string  { return e.Detail }
func (e *PendingAttentionSubmitError) GetStatus() int { return e.Status }
func (e *PendingAttentionSubmitError) ContentType(string) string {
	return "application/problem+json"
}

func (w Work) checkSubmitPendingAttention(c Command) error {
	if c.Run <= 0 || w.Services == nil || w.Services.Project == "" {
		return nil
	}
	q := dbgen.New(w.Tx)
	project, err := q.GetProjectIdentity(w.Context, w.Services.Project)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	rows, err := q.ListOpenWorkerAttentionForSubmit(w.Context, dbgen.ListOpenWorkerAttentionForSubmitParams{
		ProjectID: project.ProjectID,
		TaskID:    c.Task,
		RunID:     c.Run,
	})
	if err != nil || len(rows) == 0 {
		return err
	}
	taskKey := c.Task
	if num := deskkit.RunTaskNumber(rows[0].Number); num > 0 {
		taskKey = fmt.Sprintf("VRN-%d", num)
	}
	ids := make([]int64, len(rows))
	uris := make([]string, len(rows))
	for i, row := range rows {
		ids[i] = row.ID
		uris[i] = fmt.Sprintf("vernier://self/this/-/letters/%d", row.SourceLetterID)
	}
	nextCmd := fmt.Sprintf("vrn agent context %s && vrn agent attention list %s --run %d", taskKey, taskKey, c.Run)
	if c.Part != "" {
		nextCmd = fmt.Sprintf("vrn agent context %s --part %s && vrn agent attention list %s --run %d", taskKey, c.Part, taskKey, c.Run)
	}
	detail := fmt.Sprintf(
		"Нельзя сдать результат: у запуска #%d есть необработанные обязательства task_attention (%d). Перечитайте контекст и закройте их перед сдачей: %s",
		c.Run, len(rows), nextCmd,
	)
	return &PendingAttentionSubmitError{
		Status:              http.StatusUnprocessableEntity,
		Title:               http.StatusText(http.StatusUnprocessableEntity),
		Detail:              detail,
		Code:                "pending_task_attention",
		PendingAttentionIDs: ids,
		SourceURIs:          uris,
		Remediation: &SubmitRemediation{
			Violation:       fmt.Sprintf("У запуска #%d есть открытые обязательства task_attention в статусе waiting_worker (%d).", c.Run, len(rows)),
			RuleID:          "adr0058_submit_pending_attention",
			RemediationHint: "Перечитайте контекст задачи и зафиксируйте исход (answered, incorporated, needs_clarification, requires_replan или blocked) для каждого открытого task_attention перед повторной сдачей.",
			NextCmd:         nextCmd,
		},
	}
}
