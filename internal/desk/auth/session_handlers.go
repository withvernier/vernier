package auth

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"vernier/internal/desk/deskkit"
)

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

// HandleAuthSession exchanges a full-privilege vrn_pat_ token (from Bearer header or JSON body)
// for a DB-backed user_session and sets the HttpOnly vrn_user_session cookie.
// Downgraded or scoped PATs are rejected with 403 Forbidden.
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
	resolved, found, err := store.resolvePATForSessionExchange(r.Context(), rawToken, r.Method, r.URL.Path)
	if err != nil {
		deskkit.WriteSecurityError(w, r, http.StatusInternalServerError, deskkit.InternalAPIErrorMessage)
		return
	}
	p := resolved.Principal
	if !found || !p.IsOperator() || strings.TrimSpace(p.ActorID) == "" {
		w.Header().Set("WWW-Authenticate", bearerAuthChallenge)
		deskkit.WriteSecurityError(w, r, http.StatusUnauthorized, "Недействительный или истёкший токен доступа.")
		return
	}
	if reason, detail := sessionExchangeDenialReason(resolved); reason != "" {
		store.logAuditBestEffort(r.Context(), p.ActorID, "session_exchange", "user_session", p.ActorID, "denied", map[string]any{
			"method":      "pat",
			"reason":      reason,
			"token_id":    resolved.TokenID,
			"token_role":  resolved.TokenRole,
			"member_role": resolved.MemberRole,
		})
		deskkit.WriteSecurityError(w, r, http.StatusForbidden, detail)
		return
	}

	ttl, ok := clampSessionTTLToToken(a.EffectiveSessionTTL(), resolved.ExpiresAt, store.currentTime())
	if !ok {
		w.Header().Set("WWW-Authenticate", bearerAuthChallenge)
		deskkit.WriteSecurityError(w, r, http.StatusUnauthorized, "Недействительный или истёкший токен доступа.")
		return
	}
	rawSession, _, err := store.CreateSession(r.Context(), p.ActorID, r.UserAgent(), ttl)
	if err != nil {
		deskkit.WriteSecurityError(w, r, http.StatusInternalServerError, deskkit.InternalAPIErrorMessage)
		return
	}
	store.logAuditBestEffort(r.Context(), p.ActorID, "session_exchange", "user_session", p.ActorID, "ok", map[string]any{
		"method":   "pat",
		"role":     p.ProjectRole,
		"token_id": resolved.TokenID,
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

func sessionExchangeDenialReason(res resolvedSessionPAT) (reason, detail string) {
	if hasRestrictedStringSet(res.ProjectIDs) {
		return "restricted_project_ids", "Обмен на пользовательскую сессию запрещён для токена с ограничением по проектам."
	}
	if hasRestrictedStringSet(res.Scopes) {
		return "restricted_scopes", "Обмен на пользовательскую сессию запрещён для токена с ограниченными scopes."
	}
	if res.TokenRole == deskkit.ProjectRoleViewer || res.TokenRole == deskkit.ProjectRoleMember {
		return "downgraded_token_role", "Обмен на пользовательскую сессию запрещён для токена с пониженной ролью."
	}
	if res.Principal.ProjectRole == deskkit.ProjectRoleViewer || res.Principal.ProjectRole == deskkit.ProjectRoleMember {
		return "insufficient_effective_role", "Обмен на пользовательскую сессию недоступен для текущей роли участника проекта."
	}
	if projectRoleRank(res.TokenRole) < projectRoleRank(res.MemberRole) {
		return "downgraded_relative_to_member", "Обмен на пользовательскую сессию запрещён для токена с ролью ниже роли пользователя в проекте."
	}
	return "", ""
}

func hasRestrictedStringSet(items []string) bool {
	cleaned := cleanStringList(items)
	if len(cleaned) == 0 {
		return false
	}
	return !slices.Contains(cleaned, "*")
}

func clampSessionTTLToToken(sessionTTL time.Duration, expiresAt *time.Time, now time.Time) (time.Duration, bool) {
	if sessionTTL <= 0 {
		sessionTTL = UserSessionTTL
	}
	if expiresAt == nil {
		return sessionTTL, true
	}
	remaining := expiresAt.Sub(now)
	if remaining <= 0 {
		return 0, false
	}
	if remaining < sessionTTL {
		return remaining, true
	}
	return sessionTTL, true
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
