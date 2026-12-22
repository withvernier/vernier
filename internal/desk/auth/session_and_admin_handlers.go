package auth

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/gitcheck/prpublish"
	"vernier/internal/runtimeconfig"
)

const defaultGitSecretScopeKind = "pr_publish"

// AuthSessionRequest is the optional JSON body for POST /api/auth/session.
type AuthSessionRequest struct {
	Token string `json:"token"`
}

// AuthSessionResponse is returned by POST /api/auth/session after exchanging a PAT for a cookie session.
type AuthSessionResponse struct {
	AuthMeResponse
	CookieName   string `json:"cookie_name"`
	SessionToken string `json:"session_token,omitempty"`
}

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

// ActorGitSecretSummary is the safe metadata representation of actor_encrypted_secret (never contains plaintext).
type ActorGitSecretSummary struct {
	Provider  string     `json:"provider"`
	Host      string     `json:"host"`
	ScopeKind string     `json:"scope_kind"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	UpdatedAt time.Time  `json:"updated_at"`
}

// UpsertGitSecretRequest is the JSON request body for PUT /api/auth/git-secrets.
type UpsertGitSecretRequest struct {
	Provider  string     `json:"provider"`
	Host      string     `json:"host"`
	ScopeKind string     `json:"scope_kind,omitempty"`
	Token     string     `json:"token"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

// HandleAuthSession exchanges a valid vrn_pat_ token (from Bearer header or JSON body)
// for a DB-backed user_session and sets the HttpOnly vrn_user_session cookie.
func (a *Credentials) HandleAuthSession(w http.ResponseWriter, r *http.Request) {
	store := a.IdentityStore()
	if store == nil {
		deskkit.WriteSecurityError(w, r, http.StatusServiceUnavailable, "Хранилище пользователей недоступно.")
		return
	}
	rawToken, err := extractSessionExchangeToken(r)
	if err != nil {
		deskkit.WriteSecurityError(w, r, http.StatusBadRequest, "Некорректный JSON-запрос обмена токена на сессию.")
		return
	}
	if !strings.HasPrefix(rawToken, TokenPrefixPAT) {
		w.Header().Set("WWW-Authenticate", bearerAuthChallenge)
		deskkit.WriteSecurityError(w, r, http.StatusUnauthorized, "Для создания сессии требуется действительный персональный токен vrn_pat_.")
		return
	}
	p, found, err := store.ResolveAPIToken(r.Context(), rawToken, r.Method, r.URL.Path)
	if err != nil {
		deskkit.WriteSecurityError(w, r, http.StatusInternalServerError, deskkit.InternalAPIErrorMessage)
		return
	}
	if !found || !p.IsOperator() || strings.TrimSpace(p.ActorID) == "" {
		w.Header().Set("WWW-Authenticate", bearerAuthChallenge)
		deskkit.WriteSecurityError(w, r, http.StatusUnauthorized, "Недействительный или истёкший токен доступа.")
		return
	}

	ttl := a.EffectiveSessionTTL()
	rawSession, _, err := store.CreateSession(r.Context(), p.ActorID, r.UserAgent(), ttl)
	if err != nil {
		deskkit.WriteSecurityError(w, r, http.StatusInternalServerError, deskkit.InternalAPIErrorMessage)
		return
	}
	_ = store.LogAudit(r.Context(), p.ActorID, "session_exchange", "user_session", p.ActorID, "ok", map[string]any{
		"method": "pat",
		"role":   p.ProjectRole,
	})

	cfg := a.ServerConfig()
	SetUserSessionCookie(w, r, cfg, rawSession, ttl)
	resp := AuthSessionResponse{
		AuthMeResponse: a.buildAuthMeResponse(r, p),
		CookieName:     UserSessionCookieName,
	}
	if wantsSessionTokenInResponse(r) {
		resp.SessionToken = rawSession
	}
	deskkit.WriteJSON(w, http.StatusOK, resp)
}

func extractSessionExchangeToken(r *http.Request) (string, error) {
	authz := strings.TrimSpace(r.Header.Get("Authorization"))
	if scheme, tok, ok := strings.Cut(authz, " "); ok && strings.EqualFold(scheme, "Bearer") {
		if cleaned := strings.TrimSpace(tok); cleaned != "" {
			return cleaned, nil
		}
	}
	if r.Body == nil {
		return "", nil
	}
	var req AuthSessionRequest
	dec := json.NewDecoder(io.LimitReader(r.Body, deskkit.MaxAPIBodyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		if errors.Is(err, io.EOF) {
			return "", nil
		}
		return "", err
	}
	return strings.TrimSpace(req.Token), nil
}

func wantsSessionTokenInResponse(r *http.Request) bool {
	q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("include_token")))
	if q == "1" || q == "true" {
		return true
	}
	for _, hdr := range []string{"X-VRN-Include-Session-Token", "X-VRN-Native-Session"} {
		v := strings.ToLower(strings.TrimSpace(r.Header.Get(hdr)))
		if v == "1" || v == "true" {
			return true
		}
	}
	return false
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
	_ = store.LogAudit(r.Context(), p.CommandActor(), "member_role_updated", "project_member", actorID, "ok", map[string]any{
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
	_ = store.LogAudit(r.Context(), p.CommandActor(), "member_removed", "project_member", actorID, "ok", map[string]any{
		"project_id": store.currentProjectID(),
	})
	deskkit.WriteJSON(w, http.StatusOK, map[string]any{"removed": true, "actor_id": actorID})
}

// HandleListGitSecrets returns metadata of the caller's stored encrypted Git/PR secrets (never plaintext).
func (a *Credentials) HandleListGitSecrets(w http.ResponseWriter, r *http.Request) {
	p, store, ok := a.requireTokenManagementCaller(w, r)
	if !ok {
		return
	}
	secrets, err := store.ListActorGitSecrets(r.Context(), tokenOwnerActorID(p))
	if err != nil {
		deskkit.WriteSecurityError(w, r, http.StatusInternalServerError, deskkit.InternalAPIErrorMessage)
		return
	}
	deskkit.WriteJSON(w, http.StatusOK, map[string]any{"secrets": secrets})
}

// HandleUpsertGitSecret encrypts a caller-supplied Git/PR token using VRN_MASTER_KEY and stores it.
func (a *Credentials) HandleUpsertGitSecret(w http.ResponseWriter, r *http.Request) {
	p, store, ok := a.requireTokenManagementCaller(w, r)
	if !ok {
		return
	}
	var req UpsertGitSecretRequest
	dec := json.NewDecoder(io.LimitReader(r.Body, deskkit.MaxAPIBodyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		deskkit.WriteSecurityError(w, r, http.StatusBadRequest, "Некорректный JSON-запрос сохранения секрета.")
		return
	}
	provider, host, scopeKind, err := normalizeGitSecretTarget(req.Provider, req.Host, req.ScopeKind)
	if err != nil {
		deskkit.WriteSecurityError(w, r, http.StatusBadRequest, err.Error())
		return
	}
	token := strings.TrimSpace(req.Token)
	if token == "" {
		deskkit.WriteSecurityError(w, r, http.StatusBadRequest, "Не указан токен для сохранения.")
		return
	}
	masterKey, err := resolveActiveMasterKey(os.Getenv("VRN_MASTER_KEY"))
	if err != nil {
		deskkit.WriteSecurityError(w, r, http.StatusServiceUnavailable, err.Error())
		return
	}
	actorID := tokenOwnerActorID(p)
	sealed, err := prpublish.EncryptSecret(masterKey, []byte(token), prpublish.SecretAAD{
		ActorID:  actorID,
		Provider: provider,
		Host:     host,
	})
	if err != nil {
		deskkit.WriteSecurityError(w, r, http.StatusInternalServerError, deskkit.InternalAPIErrorMessage)
		return
	}
	row, err := dbgen.New(store.db).IdentityUpsertActorSecret(r.Context(), dbgen.IdentityUpsertActorSecretParams{
		ActorID:    actorID,
		Provider:   provider,
		Host:       host,
		ScopeKind:  scopeKind,
		KeyID:      sealed.KeyID,
		Nonce:      sealed.Nonce,
		Ciphertext: sealed.Ciphertext,
		ExpiresAt:  req.ExpiresAt,
	})
	if err != nil {
		deskkit.WriteSecurityError(w, r, http.StatusInternalServerError, deskkit.InternalAPIErrorMessage)
		return
	}
	_ = store.LogAudit(r.Context(), actorID, "git_secret_saved", "actor_encrypted_secret", provider+"/"+host+"/"+scopeKind, "ok", map[string]any{
		"provider":   provider,
		"host":       host,
		"scope_kind": scopeKind,
		"key_id":     sealed.KeyID,
	})
	deskkit.WriteJSON(w, http.StatusOK, ActorGitSecretSummary{
		Provider:  row.Provider,
		Host:      row.Host,
		ScopeKind: row.ScopeKind,
		ExpiresAt: row.ExpiresAt,
		UpdatedAt: row.UpdatedAt,
	})
}

// HandleDeleteGitSecret deletes one of the caller's stored encrypted Git/PR secrets.
func (a *Credentials) HandleDeleteGitSecret(w http.ResponseWriter, r *http.Request) {
	p, store, ok := a.requireTokenManagementCaller(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	provider, host, scopeKind, err := normalizeGitSecretTarget(q.Get("provider"), q.Get("host"), q.Get("scope_kind"))
	if err != nil {
		deskkit.WriteSecurityError(w, r, http.StatusBadRequest, err.Error())
		return
	}
	actorID := tokenOwnerActorID(p)
	if err := dbgen.New(store.db).IdentityDeleteActorSecret(r.Context(), dbgen.IdentityDeleteActorSecretParams{
		ActorID:   actorID,
		Provider:  provider,
		Host:      host,
		ScopeKind: scopeKind,
	}); err != nil {
		deskkit.WriteSecurityError(w, r, http.StatusInternalServerError, deskkit.InternalAPIErrorMessage)
		return
	}
	_ = store.LogAudit(r.Context(), actorID, "git_secret_deleted", "actor_encrypted_secret", provider+"/"+host+"/"+scopeKind, "ok", map[string]any{
		"provider":   provider,
		"host":       host,
		"scope_kind": scopeKind,
	})
	deskkit.WriteJSON(w, http.StatusOK, map[string]any{
		"deleted":    true,
		"provider":   provider,
		"host":       host,
		"scope_kind": scopeKind,
	})
}

type gitSecretCandidate struct {
	provider  string
	host      string
	scopeKind string
}

// ListActorGitSecrets returns metadata rows for actor_encrypted_secret without exposing ciphertext or nonce.
func (s *IdentityStore) ListActorGitSecrets(ctx context.Context, actorID string) ([]ActorGitSecretSummary, error) {
	if s == nil || s.db == nil {
		return nil, ErrIdentityStoreUnavailable
	}
	actorID = strings.TrimSpace(actorID)
	q := dbgen.New(s.db)
	candidates := s.collectGitSecretCandidates(ctx, q, actorID)
	out := make([]ActorGitSecretSummary, 0, len(candidates))
	for _, cand := range candidates {
		row, err := q.IdentityGetActorSecret(ctx, dbgen.IdentityGetActorSecretParams{
			ActorID:   actorID,
			Provider:  cand.provider,
			Host:      cand.host,
			ScopeKind: cand.scopeKind,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, ActorGitSecretSummary{
			Provider:  row.Provider,
			Host:      row.Host,
			ScopeKind: row.ScopeKind,
			ExpiresAt: row.ExpiresAt,
			UpdatedAt: row.UpdatedAt,
		})
	}
	slices.SortFunc(out, func(a, b ActorGitSecretSummary) int {
		if c := strings.Compare(a.Provider, b.Provider); c != 0 {
			return c
		}
		if c := strings.Compare(a.Host, b.Host); c != 0 {
			return c
		}
		return strings.Compare(a.ScopeKind, b.ScopeKind)
	})
	return out, nil
}

func (s *IdentityStore) collectGitSecretCandidates(ctx context.Context, q *dbgen.Queries, actorID string) []gitSecretCandidate {
	seen := make(map[gitSecretCandidate]bool)
	out := make([]gitSecretCandidate, 0, 8)
	add := func(provider, host, scope string) {
		p, h, sc, err := normalizeGitSecretTarget(provider, host, scope)
		if err != nil {
			return
		}
		cand := gitSecretCandidate{provider: p, host: h, scopeKind: sc}
		if !seen[cand] {
			seen[cand] = true
			out = append(out, cand)
		}
	}
	add("github", "github.com", defaultGitSecretScopeKind)
	add("gitlab", "gitlab.com", defaultGitSecretScopeKind)
	if ids, err := q.IdentityListGitIdentitiesByActor(ctx, actorID); err == nil {
		for _, id := range ids {
			add(id.Provider, id.Host, defaultGitSecretScopeKind)
		}
	}
	if rc, err := runtimeconfig.Load(); err == nil {
		for host, prHost := range rc.Integrations.PRHosts {
			add(prHost.Provider, host, defaultGitSecretScopeKind)
		}
	}
	if audits, err := q.IdentityListRecentSecurityAuditLog(ctx, 500); err == nil {
		for _, row := range audits {
			if row.ActorID != actorID || row.Action != "git_secret_saved" {
				continue
			}
			var detail struct {
				Provider  string `json:"provider"`
				Host      string `json:"host"`
				ScopeKind string `json:"scope_kind"`
			}
			if json.Unmarshal(row.DetailJson, &detail) == nil {
				add(detail.Provider, detail.Host, detail.ScopeKind)
			}
		}
	}
	return out
}

func normalizeGitSecretTarget(rawProvider, rawHost, rawScope string) (provider, host, scopeKind string, err error) {
	provider = strings.ToLower(strings.TrimSpace(rawProvider))
	if !isSupportedGitProvider(provider) {
		return "", "", "", errors.New("укажите поддерживаемый провайдер (github, gitlab, gitea)")
	}
	host = strings.ToLower(strings.TrimSpace(rawHost))
	if host == "" {
		switch provider {
		case "github":
			host = "github.com"
		case "gitlab":
			host = "gitlab.com"
		}
	}
	if host == "" || strings.Contains(host, "://") || strings.ContainsAny(host, "/ \t\r\n\x00") {
		return "", "", "", errors.New("укажите корректное имя хоста Git-провайдера")
	}
	scopeKind = strings.ToLower(strings.TrimSpace(rawScope))
	if scopeKind == "" || scopeKind == "prpublish" {
		scopeKind = defaultGitSecretScopeKind
	}
	if len(scopeKind) > 64 || strings.ContainsAny(scopeKind, " \t\r\n\x00/") {
		return "", "", "", errors.New("некорректный параметр scope_kind")
	}
	return provider, host, scopeKind, nil
}

func resolveActiveMasterKey(rawEnv string) (prpublish.SecretKey, error) {
	trimmed := strings.TrimSpace(rawEnv)
	if trimmed == "" {
		return prpublish.SecretKey{}, errors.New("шифрование секретов недоступно: не задана переменная VRN_MASTER_KEY")
	}
	for _, entry := range strings.Split(trimmed, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		keyID := "default"
		encoded := entry
		if id, val, hasID := strings.Cut(entry, ":"); hasID {
			keyID = strings.TrimSpace(id)
			encoded = strings.TrimSpace(val)
		}
		rawKey, ok := decodeAES256MasterKey(encoded)
		if !ok || keyID == "" {
			return prpublish.SecretKey{}, errors.New("некорректный формат VRN_MASTER_KEY: ожидается 32-байтный AES-256 ключ в hex или base64")
		}
		return prpublish.SecretKey{ID: keyID, Key: rawKey}, nil
	}
	return prpublish.SecretKey{}, errors.New("шифрование секретов недоступно: не задана переменная VRN_MASTER_KEY")
}

func decodeAES256MasterKey(raw string) ([]byte, bool) {
	s := strings.TrimSpace(raw)
	if len(s) == prpublish.SecretKeySize*2 {
		if b, err := hex.DecodeString(s); err == nil && len(b) == prpublish.SecretKeySize {
			return b, true
		}
	}
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if b, err := enc.DecodeString(s); err == nil && len(b) == prpublish.SecretKeySize {
			return b, true
		}
	}
	return nil, false
}
