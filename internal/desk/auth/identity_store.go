package auth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/runtimeconfig"
)

const (
	// UserSessionCookieName is the HttpOnly session cookie issued after OAuth2/OIDC sign-in.
	UserSessionCookieName = "vrn_user_session"
	// UserSessionTTL is the default lifetime for DB-backed user sessions.
	UserSessionTTL = 7 * 24 * time.Hour

	defaultIdentityProjectID = "default"
)

var (
	// ErrIdentityStoreUnavailable indicates the identity store has no active database pool.
	ErrIdentityStoreUnavailable = errors.New("identity store unavailable")
	// ErrInvalidGitIdentity indicates a missing immutable provider subject tuple.
	ErrInvalidGitIdentity = errors.New("git identity requires provider, host, and external_subject_id")
	// ErrInvalidProjectRole indicates an unsupported project_member role.
	ErrInvalidProjectRole = errors.New("invalid project role")
	// ErrLastProjectAdmin indicates removing or demoting the only project admin is forbidden.
	ErrLastProjectAdmin = errors.New("cannot remove or demote the last project admin")
	// ErrMemberNotFound indicates the target actor is not a member of the active project.
	ErrMemberNotFound = errors.New("project member not found")
	// ErrActorNotFound indicates the target actor does not exist.
	ErrActorNotFound = errors.New("actor not found")
)

// GitUserProfile holds verified provider attributes retrieved from GitHub, GitLab, or Gitea.
type GitUserProfile struct {
	Provider          string
	Host              string
	ExternalSubjectID string
	Login             string
	Email             string
	EmailVerified     bool
	DisplayName       string
	AvatarURL         string
}

// IdentityStore manages DB-backed actors, Git identities, project memberships,
// user sessions, scoped API tokens, and append-only security audit records.
type IdentityStore struct {
	db                    *pgxpool.Pool
	projectID             func() string
	now                   func() time.Time
	cfgMu                 sync.RWMutex
	adminLogins           []string
	adminLoginsConfigured bool
}

// NewIdentityStore constructs a PostgreSQL-backed IdentityStore over db.
func NewIdentityStore(db *pgxpool.Pool, projectID func() string) *IdentityStore {
	if db == nil {
		return nil
	}
	return &IdentityStore{
		db:        db,
		projectID: projectID,
		now:       func() time.Time { return time.Now().UTC() },
	}
}

// NewIdentityStoreWithConfig constructs a PostgreSQL-backed IdentityStore over db
// with preloaded runtimeconfig.Auth settings (including bootstrap admin logins).
func NewIdentityStoreWithConfig(db *pgxpool.Pool, projectID func() string, authCfg runtimeconfig.Auth) *IdentityStore {
	store := NewIdentityStore(db, projectID)
	if store != nil {
		store.SetAdminLogins(authCfg.AdminLogins)
	}
	return store
}

// SetAdminLogins sets the explicit bootstrap admin logins for this IdentityStore,
// overriding runtimeconfig fallback.
func (s *IdentityStore) SetAdminLogins(logins []string) {
	if s == nil {
		return
	}
	cleaned := make([]string, 0, len(logins))
	for _, item := range logins {
		if trimmed := strings.TrimSpace(item); trimmed != "" {
			cleaned = append(cleaned, trimmed)
		}
	}
	s.cfgMu.Lock()
	s.adminLogins = cleaned
	s.adminLoginsConfigured = true
	s.cfgMu.Unlock()
}

func (s *IdentityStore) currentTime() time.Time {
	if s != nil && s.now != nil {
		return s.now().UTC()
	}
	return time.Now().UTC()
}

func (s *IdentityStore) currentProjectID() string {
	if s != nil && s.projectID != nil {
		if id := strings.TrimSpace(s.projectID()); id != "" {
			return id
		}
	}
	return defaultIdentityProjectID
}

// HashToken returns the lowercase SHA-256 hex digest stored in user_session and api_token.
func HashToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

// CreateSession mints a new 32-byte opaque session token and stores its SHA-256 hash.
func (s *IdentityStore) CreateSession(ctx context.Context, actorID, userAgent string, ttl time.Duration) (string, dbgen.UserSession, error) {
	if s == nil || s.db == nil {
		return "", dbgen.UserSession{}, ErrIdentityStoreUnavailable
	}
	actorID = strings.TrimSpace(actorID)
	if actorID == "" {
		return "", dbgen.UserSession{}, errors.New("actor_id is required")
	}
	if ttl <= 0 {
		ttl = UserSessionTTL
	}
	rawToken := RandomHexToken(32)
	hash := HashToken(rawToken)
	ua := strings.TrimSpace(userAgent)
	if len(ua) > 512 {
		ua = ua[:512]
	}
	sess, err := dbgen.New(s.db).IdentityCreateUserSession(ctx, dbgen.IdentityCreateUserSessionParams{
		TokenHash: hash,
		ActorID:   actorID,
		ExpiresAt: s.currentTime().Add(ttl),
		UserAgent: ua,
	})
	if err != nil {
		return "", dbgen.UserSession{}, err
	}
	return rawToken, sess, nil
}

// ResolveSession validates rawToken against user_session, touches last_seen_at,
// and returns a server-verified Principal with actor profile and project role.
func (s *IdentityStore) ResolveSession(ctx context.Context, rawToken string) (deskkit.Principal, bool, error) {
	if s == nil || s.db == nil {
		return deskkit.Principal{}, false, nil
	}
	tok := strings.TrimSpace(rawToken)
	if tok == "" {
		return deskkit.Principal{}, false, nil
	}
	q := dbgen.New(s.db)
	row, err := q.IdentityGetActiveUserSessionByHash(ctx, HashToken(tok))
	if errors.Is(err, pgx.ErrNoRows) {
		return deskkit.Principal{}, false, nil
	}
	if err != nil {
		return deskkit.Principal{}, false, err
	}
	if err := q.IdentityTouchUserSession(ctx, row.TokenHash); err != nil {
		slog.Warn(fmt.Sprintf("auth: failed to touch user session: %v", err))
	}
	role := s.resolveActorProjectRole(ctx, q, row.ActorID)
	return deskkit.Principal{
		Role:        deskkit.RoleOperator,
		ID:          "user:" + row.ActorID,
		ActorID:     row.ActorID,
		DisplayName: row.ActorDisplayName,
		AvatarURL:   row.ActorAvatarUrl,
		GitName:     row.ActorGitName,
		GitEmail:    row.ActorGitEmail,
		ProjectRole: role,
	}, true, nil
}

// RevokeSession marks the user session identified by rawToken as revoked.
func (s *IdentityStore) RevokeSession(ctx context.Context, rawToken string) error {
	if s == nil || s.db == nil {
		return ErrIdentityStoreUnavailable
	}
	if strings.TrimSpace(rawToken) == "" {
		return nil
	}
	return dbgen.New(s.db).IdentityRevokeUserSession(ctx, HashToken(strings.TrimSpace(rawToken)))
}

// SetUserSessionCookie writes the HttpOnly SameSite=Lax DB session cookie.
func SetUserSessionCookie(w http.ResponseWriter, r *http.Request, cfg ServerConfig, rawToken string, ttl time.Duration) {
	if ttl <= 0 {
		ttl = UserSessionTTL
	}
	http.SetCookie(w, &http.Cookie{
		Name:     UserSessionCookieName,
		Value:    rawToken,
		Path:     "/",
		HttpOnly: true,
		Secure:   IsRequestHTTPS(r, cfg),
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(ttl.Seconds()),
	})
}

// ClearUserSessionCookie expires the DB session cookie in the client browser.
func ClearUserSessionCookie(w http.ResponseWriter, r *http.Request, cfg ServerConfig) {
	http.SetCookie(w, &http.Cookie{
		Name:     UserSessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   IsRequestHTTPS(r, cfg),
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})
}

// UpsertActorFromGitIdentity binds or updates an actor strictly by immutable
// (provider, host, external_subject_id). Accounts are never auto-merged by email.
func (s *IdentityStore) UpsertActorFromGitIdentity(
	ctx context.Context,
	profile GitUserProfile,
	defaultRole string,
) (dbgen.Actor, dbgen.ActorGitIdentity, string, error) {
	if s == nil || s.db == nil {
		return dbgen.Actor{}, dbgen.ActorGitIdentity{}, "", ErrIdentityStoreUnavailable
	}
	provider := strings.ToLower(strings.TrimSpace(profile.Provider))
	host := strings.ToLower(strings.TrimSpace(profile.Host))
	subjectID := strings.TrimSpace(profile.ExternalSubjectID)
	if !isSupportedGitProvider(provider) || host == "" || subjectID == "" {
		return dbgen.Actor{}, dbgen.ActorGitIdentity{}, "", ErrInvalidGitIdentity
	}
	login := strings.TrimSpace(profile.Login)
	displayName := strings.TrimSpace(profile.DisplayName)
	if displayName == "" {
		displayName = login
	}
	if displayName == "" {
		displayName = provider + ":" + subjectID
	}
	gitName := displayName
	gitEmail := ""
	if profile.EmailVerified {
		gitEmail = strings.TrimSpace(profile.Email)
	}

	var (
		actor   dbgen.Actor
		gitRow  dbgen.ActorGitIdentity
		outRole string
	)
	err := s.runSerializableTx(ctx, func(tx pgx.Tx) error {
		q := dbgen.New(tx)
		actorID := ""
		existing, gErr := q.IdentityGetGitIdentityBySubject(ctx, dbgen.IdentityGetGitIdentityBySubjectParams{
			Provider:          provider,
			Host:              host,
			ExternalSubjectID: subjectID,
		})
		switch {
		case gErr == nil:
			actorID = existing.ActorID
			if prev, aErr := q.IdentityGetActor(ctx, actorID); aErr == nil && gitEmail == "" {
				gitEmail = prev.GitEmail
			}
		case errors.Is(gErr, pgx.ErrNoRows):
			actorID = newHumanActorID()
		default:
			return gErr
		}

		var err error
		actor, err = q.IdentityUpsertActor(ctx, dbgen.IdentityUpsertActorParams{
			ID:          actorID,
			Kind:        "human",
			DisplayName: displayName,
			AvatarUrl:   strings.TrimSpace(profile.AvatarURL),
			GitName:     gitName,
			GitEmail:    gitEmail,
		})
		if err != nil {
			return err
		}
		gitRow, err = q.IdentityUpsertGitIdentity(ctx, dbgen.IdentityUpsertGitIdentityParams{
			ActorID:           actorID,
			Provider:          provider,
			Host:              host,
			ExternalSubjectID: subjectID,
			Login:             login,
			Email:             strings.TrimSpace(profile.Email),
			EmailVerified:     profile.EmailVerified,
		})
		if err != nil {
			return err
		}

		outRole, err = s.ensureProjectMembershipTx(ctx, q, actorID, login, defaultRole)
		return err
	})
	if err != nil {
		return dbgen.Actor{}, dbgen.ActorGitIdentity{}, "", err
	}
	return actor, gitRow, outRole, nil
}

func (s *IdentityStore) effectiveAdminLogins() []string {
	if s != nil {
		s.cfgMu.RLock()
		configured := s.adminLoginsConfigured
		logins := s.adminLogins
		s.cfgMu.RUnlock()
		if configured {
			return logins
		}
	}
	return loadAuthRuntimeConfig().AdminLogins
}

func (s *IdentityStore) isBootstrapAdminLogin(login string) bool {
	target := strings.ToLower(strings.TrimSpace(login))
	if target == "" {
		return false
	}
	for _, item := range s.effectiveAdminLogins() {
		if strings.EqualFold(strings.TrimSpace(item), target) {
			return true
		}
	}
	return false
}

func (s *IdentityStore) ensureProjectMembershipTx(ctx context.Context, q *dbgen.Queries, actorID, login, defaultRole string) (string, error) {
	projID := s.currentProjectID()
	isEnvAdmin := s.isBootstrapAdminLogin(login)
	existing, err := q.IdentityGetProjectMemberRole(ctx, dbgen.IdentityGetProjectMemberRoleParams{
		ProjectID: projID,
		ActorID:   actorID,
	})
	if err == nil {
		if isEnvAdmin && existing.Role != deskkit.ProjectRoleAdmin {
			return s.bootstrapAdminTx(ctx, q, projID, actorID, login, "env_admin_logins")
		}
		return existing.Role, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return "", err
	}
	if isEnvAdmin {
		return s.bootstrapAdminTx(ctx, q, projID, actorID, login, "env_admin_logins")
	}
	adminCount, err := countProjectAdminsTx(ctx, q, projID)
	if err != nil {
		return "", err
	}
	if adminCount == 0 {
		return s.bootstrapAdminTx(ctx, q, projID, actorID, login, "first_project_admin")
	}
	role := normalizeProjectRole(defaultRole)
	if role == "" {
		role = deskkit.ProjectRoleViewer
	}
	now := s.currentTime()
	pm, err := q.IdentityUpsertProjectMember(ctx, dbgen.IdentityUpsertProjectMemberParams{
		ProjectID:         projID,
		ActorID:           actorID,
		Role:              role,
		SyncedFromGitPerm: "oauth_login",
		SyncedAt:          &now,
	})
	if err != nil {
		return "", err
	}
	return pm.Role, nil
}

func (s *IdentityStore) bootstrapAdminTx(ctx context.Context, q *dbgen.Queries, projID, actorID, login, reason string) (string, error) {
	now := s.currentTime()
	pm, err := q.IdentityUpsertProjectMember(ctx, dbgen.IdentityUpsertProjectMemberParams{
		ProjectID:         projID,
		ActorID:           actorID,
		Role:              deskkit.ProjectRoleAdmin,
		SyncedFromGitPerm: "bootstrap_admin",
		SyncedAt:          &now,
	})
	if err != nil {
		return "", err
	}
	detailRaw, _ := json.Marshal(map[string]any{
		"project_id": projID,
		"login":      strings.TrimSpace(login),
		"reason":     reason,
	})
	if _, err := q.IdentityInsertSecurityAuditLog(ctx, dbgen.IdentityInsertSecurityAuditLogParams{
		ActorID:    actorID,
		Action:     "bootstrap_admin",
		TargetType: "project_member",
		TargetID:   actorID,
		Outcome:    "ok",
		DetailJson: detailRaw,
	}); err != nil {
		return "", err
	}
	return pm.Role, nil
}

// PrimaryGitIdentity returns the first linked Git identity for actorID, if any.
func (s *IdentityStore) PrimaryGitIdentity(ctx context.Context, actorID string) (dbgen.ActorGitIdentity, bool, error) {
	if s == nil || s.db == nil || strings.TrimSpace(actorID) == "" {
		return dbgen.ActorGitIdentity{}, false, nil
	}
	rows, err := dbgen.New(s.db).IdentityListGitIdentitiesByActor(ctx, strings.TrimSpace(actorID))
	if err != nil || len(rows) == 0 {
		return dbgen.ActorGitIdentity{}, false, err
	}
	return rows[0], true, nil
}

// LogAudit appends a security fact attribution record to security_audit_log (ADR-0048 compliant).
func (s *IdentityStore) LogAudit(ctx context.Context, actorID, action, targetType, targetID, outcome string, detail map[string]any) error {
	if s == nil || s.db == nil {
		return nil
	}
	if strings.TrimSpace(outcome) == "" {
		outcome = "ok"
	}
	raw := json.RawMessage(`{}`)
	if len(detail) > 0 {
		if encoded, err := json.Marshal(detail); err == nil {
			raw = encoded
		}
	}
	_, err := dbgen.New(s.db).IdentityInsertSecurityAuditLog(ctx, dbgen.IdentityInsertSecurityAuditLogParams{
		ActorID:    strings.TrimSpace(actorID),
		Action:     strings.TrimSpace(action),
		TargetType: strings.TrimSpace(targetType),
		TargetID:   strings.TrimSpace(targetID),
		Outcome:    strings.TrimSpace(outcome),
		DetailJson: raw,
	})
	return err
}

func (s *IdentityStore) logAuditBestEffort(ctx context.Context, actorID, action, targetType, targetID, outcome string, detail map[string]any) {
	if err := s.LogAudit(ctx, actorID, action, targetType, targetID, outcome, detail); err != nil {
		slog.Warn(fmt.Sprintf("auth: security audit log failed (action=%s target=%s): %v", action, targetType, err))
	}
}

func isSerializationFailure(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "40001"
}

func (s *IdentityStore) runSerializableTx(ctx context.Context, fn func(pgx.Tx) error) error {
	const maxAttempts = 3
	var lastErr error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		err := pgx.BeginTxFunc(ctx, s.db, pgx.TxOptions{IsoLevel: pgx.Serializable}, fn)
		if err == nil {
			return nil
		}
		lastErr = err
		if !isSerializationFailure(err) || attempt == maxAttempts-1 || ctx.Err() != nil {
			return err
		}
	}
	return lastErr
}

func (s *IdentityStore) resolveActorProjectRole(ctx context.Context, q *dbgen.Queries, actorID string) string {
	pm, err := q.IdentityGetProjectMemberRole(ctx, dbgen.IdentityGetProjectMemberRoleParams{
		ProjectID: s.currentProjectID(),
		ActorID:   actorID,
	})
	if err != nil {
		return deskkit.ProjectRoleViewer
	}
	if role := normalizeProjectRole(pm.Role); role != "" {
		return role
	}
	return deskkit.ProjectRoleViewer
}

func newHumanActorID() string {
	if id, err := uuid.NewV7(); err == nil {
		return "usr:" + id.String()
	}
	return "usr:" + uuid.NewString()
}

func isSupportedGitProvider(provider string) bool {
	return provider == "github" || provider == "gitlab" || provider == "gitea"
}

func normalizeProjectRole(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case deskkit.ProjectRoleAdmin:
		return deskkit.ProjectRoleAdmin
	case deskkit.ProjectRoleMaintainer:
		return deskkit.ProjectRoleMaintainer
	case deskkit.ProjectRoleMember:
		return deskkit.ProjectRoleMember
	case deskkit.ProjectRoleViewer:
		return deskkit.ProjectRoleViewer
	default:
		return ""
	}
}

func projectRoleRank(role string) int {
	switch normalizeProjectRole(role) {
	case deskkit.ProjectRoleAdmin:
		return 4
	case deskkit.ProjectRoleMaintainer:
		return 3
	case deskkit.ProjectRoleMember:
		return 2
	case deskkit.ProjectRoleViewer:
		return 1
	default:
		return 0
	}
}
