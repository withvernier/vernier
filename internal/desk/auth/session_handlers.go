package auth

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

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
	store.logAuditBestEffort(r.Context(), p.ActorID, "session_exchange", "user_session", p.ActorID, "ok", map[string]any{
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
