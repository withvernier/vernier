package auth

import (
	"context"
	"errors"
	"fmt"
	"os"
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

func countProjectAdminsTx(ctx context.Context, q *dbgen.Queries, projID string) (int, error) {
	members, err := q.IdentityListProjectMembers(ctx, projID)
	if err != nil {
		return 0, err
	}
	count := 0
	for _, m := range members {
		if m.Role == deskkit.ProjectRoleAdmin {
			count++
		}
	}
	return count, nil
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
	err := pgx.BeginTxFunc(ctx, s.db, pgx.TxOptions{IsoLevel: pgx.Serializable}, func(tx pgx.Tx) error {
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
	return pgx.BeginTxFunc(ctx, s.db, pgx.TxOptions{IsoLevel: pgx.Serializable}, func(tx pgx.Tx) error {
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

// EffectiveSessionTTL resolves the DB user session lifetime from OAuthConfig, runtimeconfig,
// or VRN_AUTH_SESSION_TTL, falling back to UserSessionTTL (7d).
func (a *Credentials) EffectiveSessionTTL() time.Duration {
	if a != nil {
		if ttl := a.EffectiveOAuthConfig().SessionTTL; ttl > 0 {
			return ttl
		}
	}
	if rc, err := runtimeconfig.Load(); err == nil && rc.Auth.SessionTTL > 0 {
		return rc.Auth.SessionTTL
	}
	if rawTTL := strings.TrimSpace(os.Getenv("VRN_AUTH_SESSION_TTL")); rawTTL != "" {
		if d, err := time.ParseDuration(rawTTL); err == nil && d > 0 {
			return d
		}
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
