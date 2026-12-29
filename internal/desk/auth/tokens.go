package auth

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
)

const (
	// TokenPrefixPAT identifies personal access tokens issued to human actors.
	TokenPrefixPAT = "vrn_pat_"
	// TokenPrefixAgent identifies scoped agent tokens for CLI, hooks, and MCP.
	TokenPrefixAgent = "vrn_agt_"
	// TokenPrefixConnector identifies scoped connector tokens for /api/ingest.
	TokenPrefixConnector = "vrn_con_"
)

var (
	// ErrInvalidTokenPrefix indicates a token prefix outside vrn_pat_/vrn_agt_/vrn_con_.
	ErrInvalidTokenPrefix = errors.New("unsupported api token prefix")
	// ErrInvalidTokenRole indicates a token role incompatible with its prefix.
	ErrInvalidTokenRole = errors.New("api token role incompatible with prefix")
)

// CreateAPITokenInput defines parameters for minting a scoped DB-backed API token.
type CreateAPITokenInput struct {
	ActorID    string
	Prefix     string
	Role       string
	ProjectIDs []string
	Scopes     []string
	Label      string
	ExpiresAt  *time.Time
}

// APITokenSummary is the safe public representation of an api_token row (never exposes hashes).
type APITokenSummary struct {
	ID         int64      `json:"id"`
	Prefix     string     `json:"prefix"`
	ActorID    string     `json:"actor_id"`
	Role       string     `json:"role"`
	ProjectIDs []string   `json:"project_ids"`
	Scopes     []string   `json:"scopes"`
	Label      string     `json:"label"`
	ExpiresAt  *time.Time `json:"expires_at,omitempty"`
	RevokedAt  *time.Time `json:"revoked_at,omitempty"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
}

// CreatedAPIToken pairs the one-time plaintext token with its persisted metadata.
type CreatedAPIToken struct {
	Token  string          `json:"token"`
	Record APITokenSummary `json:"record"`
}

// IsScopedAPIToken reports whether raw uses one of the DB-backed token prefixes.
func IsScopedAPIToken(raw string) bool {
	return strings.HasPrefix(raw, TokenPrefixPAT) ||
		strings.HasPrefix(raw, TokenPrefixAgent) ||
		strings.HasPrefix(raw, TokenPrefixConnector)
}

// NormalizeTokenPrefix resolves kind/prefix aliases into a canonical token prefix.
func NormalizeTokenPrefix(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "pat", TokenPrefixPAT:
		return TokenPrefixPAT, nil
	case "agent", "agt", TokenPrefixAgent:
		return TokenPrefixAgent, nil
	case "connector", "con", TokenPrefixConnector:
		return TokenPrefixConnector, nil
	default:
		return "", fmt.Errorf("%w: %q", ErrInvalidTokenPrefix, raw)
	}
}

func validateTokenPrefixAndRole(prefix, role string) (string, string, error) {
	normRole := strings.ToLower(strings.TrimSpace(role))
	rawPrefix := strings.TrimSpace(prefix)
	if rawPrefix == "" {
		switch normRole {
		case string(deskkit.RoleAgent):
			rawPrefix = TokenPrefixAgent
		case string(deskkit.RoleConnector):
			rawPrefix = TokenPrefixConnector
		}
	}
	normPrefix, err := NormalizeTokenPrefix(rawPrefix)
	if err != nil {
		return "", "", err
	}
	switch normPrefix {
	case TokenPrefixPAT:
		if normRole == "" {
			normRole = deskkit.ProjectRoleViewer
		}
		if normalizeProjectRole(normRole) == "" {
			return "", "", fmt.Errorf("%w: prefix %s requires human role", ErrInvalidTokenRole, normPrefix)
		}
		return normPrefix, normRole, nil
	case TokenPrefixAgent:
		if normRole == "" || normRole == string(deskkit.RoleAgent) {
			return normPrefix, string(deskkit.RoleAgent), nil
		}
		return "", "", fmt.Errorf("%w: prefix %s requires role agent", ErrInvalidTokenRole, normPrefix)
	case TokenPrefixConnector:
		if normRole == "" || normRole == string(deskkit.RoleConnector) {
			return normPrefix, string(deskkit.RoleConnector), nil
		}
		return "", "", fmt.Errorf("%w: prefix %s requires role connector", ErrInvalidTokenRole, normPrefix)
	default:
		return "", "", ErrInvalidTokenPrefix
	}
}

// CreateAPIToken mints a new scoped API token, persists its SHA-256 hash,
// writes a security_audit_log entry, and returns the plaintext token once.
func (s *IdentityStore) CreateAPIToken(ctx context.Context, in CreateAPITokenInput) (CreatedAPIToken, error) {
	if s == nil || s.db == nil {
		return CreatedAPIToken{}, ErrIdentityStoreUnavailable
	}
	actorID := strings.TrimSpace(in.ActorID)
	if actorID == "" {
		return CreatedAPIToken{}, errors.New("actor_id is required")
	}
	prefix, role, err := validateTokenPrefixAndRole(in.Prefix, in.Role)
	if err != nil {
		return CreatedAPIToken{}, err
	}
	rawToken := prefix + RandomHexToken(32)
	projectIDs := cleanStringList(in.ProjectIDs)
	scopes := cleanStringList(in.Scopes)
	label := strings.TrimSpace(in.Label)
	if len(label) > 128 {
		label = label[:128]
	}

	row, err := dbgen.New(s.db).IdentityCreateAPIToken(ctx, dbgen.IdentityCreateAPITokenParams{
		Prefix:     prefix,
		TokenHash:  HashToken(rawToken),
		ActorID:    actorID,
		Role:       role,
		ProjectIds: projectIDs,
		Scopes:     scopes,
		Label:      label,
		ExpiresAt:  in.ExpiresAt,
	})
	if err != nil {
		return CreatedAPIToken{}, err
	}
	s.logAuditBestEffort(ctx, actorID, "token_created", "api_token", strconv.FormatInt(row.ID, 10), "ok", map[string]any{
		"prefix": prefix,
		"role":   role,
		"label":  label,
	})
	return CreatedAPIToken{
		Token: rawToken,
		Record: APITokenSummary{
			ID:         row.ID,
			Prefix:     row.Prefix,
			ActorID:    row.ActorID,
			Role:       row.Role,
			ProjectIDs: nonNilStrings(row.ProjectIds),
			Scopes:     nonNilStrings(row.Scopes),
			Label:      row.Label,
			ExpiresAt:  row.ExpiresAt,
			RevokedAt:  row.RevokedAt,
			LastUsedAt: row.LastUsedAt,
			CreatedAt:  row.CreatedAt,
		},
	}, nil
}

// ListAPITokens lists all API token metadata records belonging to actorID.
func (s *IdentityStore) ListAPITokens(ctx context.Context, actorID string) ([]APITokenSummary, error) {
	if s == nil || s.db == nil {
		return nil, ErrIdentityStoreUnavailable
	}
	rows, err := dbgen.New(s.db).IdentityListAPITokensByActor(ctx, strings.TrimSpace(actorID))
	if err != nil {
		return nil, err
	}
	out := make([]APITokenSummary, 0, len(rows))
	for _, r := range rows {
		out = append(out, APITokenSummary{
			ID:         r.ID,
			Prefix:     r.Prefix,
			ActorID:    r.ActorID,
			Role:       r.Role,
			ProjectIDs: nonNilStrings(r.ProjectIds),
			Scopes:     nonNilStrings(r.Scopes),
			Label:      r.Label,
			ExpiresAt:  r.ExpiresAt,
			RevokedAt:  r.RevokedAt,
			LastUsedAt: r.LastUsedAt,
			CreatedAt:  r.CreatedAt,
		})
	}
	return out, nil
}

// RevokeAPIToken revokes tokenID owned by actorID and records an audit event.
func (s *IdentityStore) RevokeAPIToken(ctx context.Context, actorID string, tokenID int64) error {
	if s == nil || s.db == nil {
		return ErrIdentityStoreUnavailable
	}
	if tokenID <= 0 {
		return errors.New("token id must be positive")
	}
	actorID = strings.TrimSpace(actorID)
	if err := dbgen.New(s.db).IdentityRevokeAPIToken(ctx, dbgen.IdentityRevokeAPITokenParams{
		ID:      tokenID,
		ActorID: actorID,
	}); err != nil {
		return err
	}
	s.logAuditBestEffort(ctx, actorID, "token_revoked", "api_token", strconv.FormatInt(tokenID, 10), "ok", nil)
	return nil
}

type resolvedSessionPAT struct {
	Principal  deskkit.Principal
	TokenID    int64
	TokenRole  string
	MemberRole string
	ProjectIDs []string
	Scopes     []string
	ExpiresAt  *time.Time
}

// ResolveAPIToken validates a scoped DB token against hash, expiry, revocation,
// project_ids, and scopes, touches last_used_at, and returns the resolved Principal.
func (s *IdentityStore) ResolveAPIToken(ctx context.Context, rawToken, reqMethod, reqPath string) (deskkit.Principal, bool, error) {
	row, q, ok, err := s.lookupActiveAPITokenRow(ctx, rawToken, reqMethod, reqPath)
	if err != nil || !ok {
		return deskkit.Principal{}, false, err
	}
	if err := q.IdentityTouchAPIToken(ctx, row.ID); err != nil {
		slog.Warn(fmt.Sprintf("auth: failed to touch api token: %v", err))
	}

	switch row.Role {
	case string(deskkit.RoleAgent):
		return deskkit.Principal{
			Role:        deskkit.RoleAgent,
			ID:          "agent:" + row.ActorID,
			ActorID:     row.ActorID,
			DisplayName: row.ActorDisplayName,
		}, true, nil
	case string(deskkit.RoleConnector):
		return deskkit.Principal{
			Role:        deskkit.RoleConnector,
			ID:          "connector:" + row.ActorID,
			ActorID:     row.ActorID,
			DisplayName: row.ActorDisplayName,
		}, true, nil
	default:
		projectRole, err := s.resolveEffectiveTokenProjectRole(ctx, q, row.ActorID, row.Role)
		if err != nil {
			return deskkit.Principal{}, false, err
		}
		return deskkit.Principal{
			Role:        deskkit.RoleOperator,
			ID:          "pat:" + row.ActorID,
			ActorID:     row.ActorID,
			DisplayName: row.ActorDisplayName,
			AvatarURL:   row.ActorAvatarUrl,
			GitName:     row.ActorGitName,
			GitEmail:    row.ActorGitEmail,
			ProjectRole: projectRole,
		}, true, nil
	}
}

func (s *IdentityStore) resolvePATForSessionExchange(ctx context.Context, rawToken, reqMethod, reqPath string) (resolvedSessionPAT, bool, error) {
	if !strings.HasPrefix(strings.TrimSpace(rawToken), TokenPrefixPAT) {
		return resolvedSessionPAT{}, false, nil
	}
	row, q, ok, err := s.lookupActiveAPITokenRow(ctx, rawToken, reqMethod, reqPath)
	if err != nil || !ok {
		return resolvedSessionPAT{}, false, err
	}
	if row.Prefix != TokenPrefixPAT {
		return resolvedSessionPAT{}, false, nil
	}
	effectiveRole, normTokRole, memberRole, err := s.resolveTokenRoleAndMemberRole(ctx, q, row.ActorID, row.Role)
	if err != nil {
		return resolvedSessionPAT{}, false, err
	}
	if normTokRole == "" {
		return resolvedSessionPAT{}, false, nil
	}
	if err := q.IdentityTouchAPIToken(ctx, row.ID); err != nil {
		slog.Warn(fmt.Sprintf("auth: failed to touch api token: %v", err))
	}
	return resolvedSessionPAT{
		Principal: deskkit.Principal{
			Role:        deskkit.RoleOperator,
			ID:          "pat:" + row.ActorID,
			ActorID:     row.ActorID,
			DisplayName: row.ActorDisplayName,
			AvatarURL:   row.ActorAvatarUrl,
			GitName:     row.ActorGitName,
			GitEmail:    row.ActorGitEmail,
			ProjectRole: effectiveRole,
		},
		TokenID:    row.ID,
		TokenRole:  normTokRole,
		MemberRole: memberRole,
		ProjectIDs: nonNilStrings(row.ProjectIds),
		Scopes:     nonNilStrings(row.Scopes),
		ExpiresAt:  row.ExpiresAt,
	}, true, nil
}

func (s *IdentityStore) lookupActiveAPITokenRow(ctx context.Context, rawToken, reqMethod, reqPath string) (dbgen.IdentityGetActiveAPITokenByHashRow, *dbgen.Queries, bool, error) {
	if s == nil || s.db == nil {
		return dbgen.IdentityGetActiveAPITokenByHashRow{}, nil, false, nil
	}
	tok := strings.TrimSpace(rawToken)
	if !IsScopedAPIToken(tok) {
		return dbgen.IdentityGetActiveAPITokenByHashRow{}, nil, false, nil
	}
	q := dbgen.New(s.db)
	row, err := q.IdentityGetActiveAPITokenByHash(ctx, HashToken(tok))
	if errors.Is(err, pgx.ErrNoRows) {
		return dbgen.IdentityGetActiveAPITokenByHashRow{}, nil, false, nil
	}
	if err != nil {
		return dbgen.IdentityGetActiveAPITokenByHashRow{}, nil, false, err
	}
	if row.RevokedAt != nil {
		return dbgen.IdentityGetActiveAPITokenByHashRow{}, nil, false, nil
	}
	if row.ExpiresAt != nil && !row.ExpiresAt.After(s.currentTime()) {
		return dbgen.IdentityGetActiveAPITokenByHashRow{}, nil, false, nil
	}
	if !tokenMatchesProject(row.ProjectIds, s.currentProjectID()) {
		return dbgen.IdentityGetActiveAPITokenByHashRow{}, nil, false, nil
	}
	if !tokenMatchesScope(row.Scopes, reqMethod, reqPath) {
		return dbgen.IdentityGetActiveAPITokenByHashRow{}, nil, false, nil
	}
	return row, q, true, nil
}

func (s *IdentityStore) resolveEffectiveTokenProjectRole(ctx context.Context, q *dbgen.Queries, actorID, tokenRole string) (string, error) {
	effectiveRole, _, _, err := s.resolveTokenRoleAndMemberRole(ctx, q, actorID, tokenRole)
	return effectiveRole, err
}

func (s *IdentityStore) resolveTokenRoleAndMemberRole(ctx context.Context, q *dbgen.Queries, actorID, tokenRole string) (effectiveRole, normTok, memberRole string, err error) {
	normTok = normalizeProjectRole(tokenRole)
	if normTok == "" {
		return deskkit.ProjectRoleViewer, "", deskkit.ProjectRoleViewer, nil
	}
	pm, err := q.IdentityGetProjectMemberRole(ctx, dbgen.IdentityGetProjectMemberRoleParams{
		ProjectID: s.currentProjectID(),
		ActorID:   actorID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		if strings.TrimSpace(actorID) != "local" {
			return deskkit.ProjectRoleViewer, normTok, deskkit.ProjectRoleViewer, nil
		}
		return normTok, normTok, normTok, nil
	}
	if err != nil {
		return "", "", "", err
	}
	memberRole = normalizeProjectRole(pm.Role)
	if memberRole == "" {
		memberRole = deskkit.ProjectRoleViewer
	}
	if projectRoleRank(memberRole) < projectRoleRank(normTok) {
		return memberRole, normTok, memberRole, nil
	}
	return normTok, normTok, memberRole, nil
}

func callerCanMintTokenRole(p deskkit.Principal, prefix, role string) bool {
	if !p.IsOperator() {
		return false
	}
	if p.CanAdmin() {
		return true
	}
	switch prefix {
	case TokenPrefixConnector:
		return false
	case TokenPrefixAgent:
		return p.CanReviewOrMerge()
	case TokenPrefixPAT:
		callerRank := projectRoleRank(p.ProjectRole)
		if callerRank == 0 && strings.TrimSpace(p.ActorID) == "" {
			return true
		}
		return projectRoleRank(role) > 0 && projectRoleRank(role) <= callerRank
	default:
		return false
	}
}

func tokenMatchesProject(allowed []string, currentProjectID string) bool {
	if len(allowed) == 0 || currentProjectID == "" {
		return true
	}
	for _, id := range allowed {
		if id == "*" || id == currentProjectID {
			return true
		}
	}
	return false
}

func tokenMatchesScope(scopes []string, method, reqPath string) bool {
	if len(scopes) == 0 {
		return true
	}
	if slices.Contains(scopes, "*") {
		return true
	}
	if reqPath == "/mcp" {
		return slices.Contains(scopes, "mcp:read") || slices.Contains(scopes, "mcp")
	}
	if method == http.MethodGet || method == http.MethodHead {
		return slices.Contains(scopes, "read") || slices.Contains(scopes, "api:read") || slices.Contains(scopes, "write") || slices.Contains(scopes, "api:write")
	}
	return slices.Contains(scopes, "write") || slices.Contains(scopes, "api:write") || slices.Contains(scopes, "review")
}

func cleanStringList(items []string) []string {
	out := make([]string, 0, len(items))
	for _, raw := range items {
		if trimmed := strings.TrimSpace(raw); trimmed != "" && !slices.Contains(out, trimmed) {
			out = append(out, trimmed)
		}
	}
	return out
}

func nonNilStrings(items []string) []string {
	if items == nil {
		return []string{}
	}
	return items
}
