package auth

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"vernier/internal/desk/deskkit"
)

// ProjectMemberSummary describes a project member and their actor metadata for admin endpoints.
type ProjectMemberSummary struct {
	ProjectID         string     `json:"project_id"`
	ActorID           string     `json:"actor_id"`
	Role              string     `json:"role"`
	DisplayName       string     `json:"display_name"`
	AvatarURL         string     `json:"avatar_url,omitempty"`
	GitName           string     `json:"git_name,omitempty"`
	GitEmail          string     `json:"git_email,omitempty"`
	Kind              string     `json:"kind"`
	SyncedFromGitPerm string     `json:"synced_from_git_perm,omitempty"`
	SyncedAt          *time.Time `json:"synced_at,omitempty"`
	DisabledAt        *time.Time `json:"disabled_at,omitempty"`
	CreatedAt         time.Time  `json:"created_at"`
	UpdatedAt         time.Time  `json:"updated_at"`
}

// UpsertMemberRequest is the JSON request body for POST /api/auth/members.
type UpsertMemberRequest struct {
	ActorID string `json:"actor_id"`
	Role    string `json:"role"`
}

func (a *Credentials) requireAdminCaller(w http.ResponseWriter, r *http.Request) (deskkit.Principal, *IdentityStore, bool) {
	p := deskkit.PrincipalFromContext(r.Context())
	if !p.IsOperator() {
		if a.IsRemote() && p.Role == RoleUnknown {
			w.Header().Set("WWW-Authenticate", bearerAuthChallenge)
			deskkit.WriteSecurityError(w, r, http.StatusUnauthorized, "Требуется аутентификация.")
			return deskkit.Principal{}, nil, false
		}
		deskkit.WriteSecurityError(w, r, http.StatusForbidden, "Управление участниками проекта доступно только администратору.")
		return deskkit.Principal{}, nil, false
	}
	if !p.CanAdmin() {
		deskkit.WriteSecurityError(w, r, http.StatusForbidden, "Управление участниками проекта доступно только администратору.")
		return deskkit.Principal{}, nil, false
	}
	store := a.IdentityStore()
	if store == nil {
		deskkit.WriteSecurityError(w, r, http.StatusServiceUnavailable, "Хранилище пользователей недоступно.")
		return deskkit.Principal{}, nil, false
	}
	return p, store, true
}

// HandleListMembers returns all project members and their roles for admin users.
func (a *Credentials) HandleListMembers(w http.ResponseWriter, r *http.Request) {
	_, store, ok := a.requireAdminCaller(w, r)
	if !ok {
		return
	}
	rows, err := store.ListProjectMembers(r.Context())
	if err != nil {
		deskkit.WriteSecurityError(w, r, http.StatusInternalServerError, deskkit.InternalAPIErrorMessage)
		return
	}
	members := make([]ProjectMemberSummary, 0, len(rows))
	for _, row := range rows {
		members = append(members, ProjectMemberSummary{
			ProjectID:         row.ProjectID,
			ActorID:           row.ActorID,
			Role:              row.Role,
			DisplayName:       row.ActorDisplayName,
			AvatarURL:         row.ActorAvatarUrl,
			GitName:           row.ActorGitName,
			GitEmail:          row.ActorGitEmail,
			Kind:              row.ActorKind,
			SyncedFromGitPerm: row.SyncedFromGitPerm,
			SyncedAt:          row.SyncedAt,
			DisabledAt:        row.ActorDisabledAt,
			CreatedAt:         row.CreatedAt,
			UpdatedAt:         row.UpdatedAt,
		})
	}
	deskkit.WriteJSON(w, http.StatusOK, map[string]any{"members": members})
}

// HandleUpsertMember updates or assigns a project role for an existing actor.
func (a *Credentials) HandleUpsertMember(w http.ResponseWriter, r *http.Request) {
	p, store, ok := a.requireAdminCaller(w, r)
	if !ok {
		return
	}
	var req UpsertMemberRequest
	dec := json.NewDecoder(io.LimitReader(r.Body, deskkit.MaxAPIBodyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		deskkit.WriteSecurityError(w, r, http.StatusBadRequest, "Некорректный JSON-запрос изменения участника.")
		return
	}
	actorID := strings.TrimSpace(req.ActorID)
	role := normalizeProjectRole(req.Role)
	if actorID == "" || role == "" {
		deskkit.WriteSecurityError(w, r, http.StatusBadRequest, "Укажите actor_id и допустимую роль (admin, maintainer, member, viewer).")
		return
	}
	pm, err := store.SetProjectMemberRole(r.Context(), actorID, role, "admin_api")
	if err != nil {
		switch {
		case errors.Is(err, ErrActorNotFound):
			deskkit.WriteSecurityError(w, r, http.StatusNotFound, "Пользователь не найден.")
		case errors.Is(err, ErrLastProjectAdmin):
			deskkit.WriteSecurityError(w, r, http.StatusConflict, "Нельзя понизить последнего администратора проекта.")
		case errors.Is(err, ErrInvalidProjectRole):
			deskkit.WriteSecurityError(w, r, http.StatusBadRequest, "Недопустимая роль участника.")
		default:
			deskkit.WriteSecurityError(w, r, http.StatusInternalServerError, deskkit.InternalAPIErrorMessage)
		}
		return
	}
	store.logAuditBestEffort(r.Context(), p.CommandActor(), "member_role_updated", "project_member", actorID, "ok", map[string]any{
		"project_id": pm.ProjectID,
		"role":       pm.Role,
	})
	deskkit.WriteJSON(w, http.StatusOK, pm)
}

// HandleDeleteMember removes a project member while refusing to delete the last admin.
func (a *Credentials) HandleDeleteMember(w http.ResponseWriter, r *http.Request) {
	p, store, ok := a.requireAdminCaller(w, r)
	if !ok {
		return
	}
	actorID := strings.TrimSpace(r.PathValue("actor_id"))
	if actorID == "" {
		deskkit.WriteSecurityError(w, r, http.StatusBadRequest, "Не указан идентификатор участника.")
		return
	}
	if err := store.DeleteProjectMember(r.Context(), actorID); err != nil {
		switch {
		case errors.Is(err, ErrMemberNotFound):
			deskkit.WriteSecurityError(w, r, http.StatusNotFound, "Участник проекта не найден.")
		case errors.Is(err, ErrLastProjectAdmin):
			deskkit.WriteSecurityError(w, r, http.StatusConflict, "Нельзя удалить последнего администратора проекта.")
		default:
			deskkit.WriteSecurityError(w, r, http.StatusInternalServerError, deskkit.InternalAPIErrorMessage)
		}
		return
	}
	store.logAuditBestEffort(r.Context(), p.CommandActor(), "member_removed", "project_member", actorID, "ok", map[string]any{
		"project_id": store.currentProjectID(),
	})
	deskkit.WriteJSON(w, http.StatusOK, map[string]any{"removed": true, "actor_id": actorID})
}
