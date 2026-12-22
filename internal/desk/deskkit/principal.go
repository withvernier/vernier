package deskkit

import (
	"context"
	"strings"
)

// PrincipalRole represents the server-verified trust role of a Desk caller.
type PrincipalRole string

const (
	RoleOperator  PrincipalRole = "operator"
	RoleAgent     PrincipalRole = "agent"
	RoleConnector PrincipalRole = "connector"
	RoleUnknown   PrincipalRole = "unknown"

	ProjectRoleAdmin      = "admin"
	ProjectRoleMaintainer = "maintainer"
	ProjectRoleMember     = "member"
	ProjectRoleViewer     = "viewer"
)

// Principal identifies the authenticated caller as resolved strictly by the server.
type Principal struct {
	Role        PrincipalRole
	ID          string
	ActorID     string
	DisplayName string
	AvatarURL   string
	GitName     string
	GitEmail    string
	ProjectRole string
}

func (p Principal) IsOperator() bool  { return p.Role == RoleOperator }
func (p Principal) IsAgent() bool     { return p.Role == RoleAgent }
func (p Principal) IsConnector() bool { return p.Role == RoleConnector }

// CanAdmin reports whether p may perform project/server administration operations.
// Local operators without a project role keep full permissions; remote users require ProjectRole == "admin".
func (p Principal) CanAdmin() bool {
	if !p.IsOperator() {
		return false
	}
	role := strings.ToLower(strings.TrimSpace(p.ProjectRole))
	if role == "" {
		return strings.TrimSpace(p.ActorID) == ""
	}
	return role == ProjectRoleAdmin
}

// CanReviewOrMerge reports whether p may perform review decisions, merges, and PR publication.
// Local operators keep full permissions; remote users require ProjectRole "admin" or "maintainer".
func (p Principal) CanReviewOrMerge() bool {
	if !p.IsOperator() {
		return false
	}
	role := strings.ToLower(strings.TrimSpace(p.ProjectRole))
	if role == "" {
		return strings.TrimSpace(p.ActorID) == ""
	}
	return role == ProjectRoleAdmin || role == ProjectRoleMaintainer
}

// IsViewer reports whether an operator principal is restricted to read-only project access.
func (p Principal) IsViewer() bool {
	if !p.IsOperator() {
		return false
	}
	role := strings.ToLower(strings.TrimSpace(p.ProjectRole))
	if role == "" {
		return strings.TrimSpace(p.ActorID) != ""
	}
	return role == ProjectRoleViewer
}

type principalCtxKey struct{}

func WithPrincipal(ctx context.Context, p Principal) context.Context {
	return context.WithValue(ctx, principalCtxKey{}, p)
}

func PrincipalFromContext(ctx context.Context) Principal {
	if ctx == nil {
		return Principal{Role: RoleUnknown, ID: "unknown"}
	}
	if p, ok := ctx.Value(principalCtxKey{}).(Principal); ok && p.Role != "" {
		return p
	}
	return Principal{Role: RoleUnknown, ID: "unknown"}
}

// CommandActor is an audit label. Authorization checks must use the verified role.
func (p Principal) CommandActor() string {
	if actor := strings.TrimSpace(p.ActorID); actor != "" {
		return actor
	}
	if p.IsOperator() {
		return "developer"
	}
	return string(p.Role)
}

// NormalizeCommandActor preserves the legacy default for internal commands.
func NormalizeCommandActor(actor string) string {
	trimmed := strings.ToLower(strings.TrimSpace(actor))
	if trimmed == "" {
		return "developer"
	}
	return trimmed
}
