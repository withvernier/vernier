package auth

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/runtimeconfig"
)

// ListProjectMembers returns all project_member rows with actor metadata for the active project.
func (s *IdentityStore) ListProjectMembers(ctx context.Context) ([]dbgen.IdentityListProjectMembersRow, error) {
	if s == nil || s.db == nil {
		return nil, ErrIdentityStoreUnavailable
	}
	return dbgen.New(s.db).IdentityListProjectMembers(ctx, s.currentProjectID())
}

func countProjectAdminsTx(ctx context.Context, q *dbgen.Queries, projID string) (int64, error) {
	return q.IdentityCountProjectAdmins(ctx, projID)
}

// SetProjectMemberRole updates actorID's role in the active project while preventing demotion of the last admin.
func (s *IdentityStore) SetProjectMemberRole(ctx context.Context, actorID, role, gitPerm string) (dbgen.ProjectMember, error) {
	if s == nil || s.db == nil {
		return dbgen.ProjectMember{}, ErrIdentityStoreUnavailable
	}
	actorID = strings.TrimSpace(actorID)
	if actorID == "" {
		return dbgen.ProjectMember{}, ErrActorNotFound
	}
	normRole := normalizeProjectRole(role)
	if normRole == "" {
		return dbgen.ProjectMember{}, fmt.Errorf("%w: %q", ErrInvalidProjectRole, role)
	}
	projID := s.currentProjectID()
	var out dbgen.ProjectMember
	err := s.runSerializableTx(ctx, func(tx pgx.Tx) error {
		q := dbgen.New(tx)
		if _, err := q.IdentityGetActor(ctx, actorID); errors.Is(err, pgx.ErrNoRows) {
			return ErrActorNotFound
		} else if err != nil {
			return err
		}
		if normRole != deskkit.ProjectRoleAdmin {
			existing, err := q.IdentityGetProjectMemberRole(ctx, dbgen.IdentityGetProjectMemberRoleParams{
				ProjectID: projID,
				ActorID:   actorID,
			})
			if err == nil && existing.Role == deskkit.ProjectRoleAdmin {
				adminCount, cErr := countProjectAdminsTx(ctx, q, projID)
				if cErr != nil {
					return cErr
				}
				if adminCount <= 1 {
					return ErrLastProjectAdmin
				}
			} else if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
		}
		now := s.currentTime()
		pm, err := q.IdentityUpsertProjectMember(ctx, dbgen.IdentityUpsertProjectMemberParams{
			ProjectID:         projID,
			ActorID:           actorID,
			Role:              normRole,
			SyncedFromGitPerm: strings.TrimSpace(gitPerm),
			SyncedAt:          &now,
		})
		if err != nil {
			return err
		}
		out = pm
		return nil
	})
	return out, err
}

// DeleteProjectMember removes actorID from the active project while refusing to delete the last admin.
func (s *IdentityStore) DeleteProjectMember(ctx context.Context, actorID string) error {
	if s == nil || s.db == nil {
		return ErrIdentityStoreUnavailable
	}
	actorID = strings.TrimSpace(actorID)
	if actorID == "" {
		return ErrMemberNotFound
	}
	projID := s.currentProjectID()
	return s.runSerializableTx(ctx, func(tx pgx.Tx) error {
		q := dbgen.New(tx)
		existing, err := q.IdentityGetProjectMemberRole(ctx, dbgen.IdentityGetProjectMemberRoleParams{
			ProjectID: projID,
			ActorID:   actorID,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrMemberNotFound
		}
		if err != nil {
			return err
		}
		if existing.Role == deskkit.ProjectRoleAdmin {
			adminCount, cErr := countProjectAdminsTx(ctx, q, projID)
			if cErr != nil {
				return cErr
			}
			if adminCount <= 1 {
				return ErrLastProjectAdmin
			}
		}
		return q.IdentityDeleteProjectMember(ctx, dbgen.IdentityDeleteProjectMemberParams{
			ProjectID: projID,
			ActorID:   actorID,
		})
	})
}

func loadAuthRuntimeConfig() runtimeconfig.Auth {
	if snap := runtimeconfig.CurrentSnapshot(); snap != nil {
		return snap.Config.Auth
	}
	if rc, err := runtimeconfig.Load(); err == nil {
		return rc.Auth
	}
	return runtimeconfig.Auth{}
}

// EffectiveSessionTTL resolves the DB user session lifetime from explicit OAuthConfig
// or centralized runtimeconfig (auth.session_ttl / VRN_AUTH_SESSION_TTL), falling back to UserSessionTTL (7d).
func (a *Credentials) EffectiveSessionTTL() time.Duration {
	if a != nil {
		a.cfgMu.RLock()
		cfg := a.oauthCfg
		a.cfgMu.RUnlock()
		if cfg != nil && cfg.SessionTTL > 0 {
			return cfg.SessionTTL
		}
	}
	if authCfg := loadAuthRuntimeConfig(); authCfg.SessionTTL > 0 {
		return authCfg.SessionTTL
	}
	return UserSessionTTL
}

func mergeUniqueStrings(a, b []string) []string {
	out := make([]string, 0, len(a)+len(b))
	seen := make(map[string]bool, len(a)+len(b))
	for _, list := range [][]string{a, b} {
		for _, item := range list {
			trimmed := strings.TrimSpace(item)
			key := strings.ToLower(trimmed)
			if trimmed == "" || seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, trimmed)
		}
	}
	return out
}
