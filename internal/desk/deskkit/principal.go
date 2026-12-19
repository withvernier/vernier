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
)

// Principal identifies the authenticated caller as resolved strictly by the server.
type Principal struct {
	Role PrincipalRole
	ID   string
}

func (p Principal) IsOperator() bool  { return p.Role == RoleOperator }
func (p Principal) IsAgent() bool     { return p.Role == RoleAgent }
func (p Principal) IsConnector() bool { return p.Role == RoleConnector }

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
