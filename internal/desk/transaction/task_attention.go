package transaction

import (
	"context"
	"fmt"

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
	_, err = q.EnqueueTaskAttention(w.Context, dbgen.EnqueueTaskAttentionParams{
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
	return nil
}
