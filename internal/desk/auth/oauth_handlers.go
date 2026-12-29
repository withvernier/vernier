package auth

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"vernier/internal/desk/deskkit"
)

const bearerAuthChallenge = `Bearer realm="vernier"`

// AuthMeResponse is returned by GET /api/auth/me and embedded in POST /api/auth/session.
type AuthMeResponse struct {
	Authenticated bool   `json:"authenticated"`
	ActorID       string `json:"actor_id"`
	DisplayName   string `json:"display_name"`
	Login         string `json:"login,omitempty"`
	Email         string `json:"email,omitempty"`
	AvatarURL     string `json:"avatar_url"`
	Provider      string `json:"provider,omitempty"`
	GitName       string `json:"git_name"`
	GitEmail      string `json:"git_email"`
	Role          string `json:"role"`
	Mode          string `json:"mode"`
}

// CreateTokenRequest is the JSON request body for POST /api/auth/tokens.
type CreateTokenRequest struct {
	Label         string     `json:"label"`
	Kind          string     `json:"kind,omitempty"`
	Prefix        string     `json:"prefix,omitempty"`
	Role          string     `json:"role,omitempty"`
	ProjectIDs    []string   `json:"project_ids,omitempty"`
	Scopes        []string   `json:"scopes,omitempty"`
	ExpiresAt     *time.Time `json:"expires_at,omitempty"`
	ExpiresInDays int        `json:"expires_in_days,omitempty"`
}

// RegisterAuthOAuthMux mounts non-JSON browser redirect and form-encoded OAuth/session
// handlers onto mux. JSON CRUD routes are mounted on Huma v2 via RegisterAuthAPI.
func RegisterAuthOAuthMux(mux *http.ServeMux, creds *Credentials) {
	if mux == nil || creds == nil {
		return
	}
	mux.HandleFunc("GET /api/auth/login/{provider}", creds.HandleOAuthLogin)
	mux.HandleFunc("GET /api/auth/callback/{provider}", creds.HandleOAuthCallback)
	mux.HandleFunc("POST /api/auth/session", creds.handleSessionExchange)
}

// RegisterAuthMux mounts /api/auth/* HTTP handlers onto mux.
func RegisterAuthMux(mux *http.ServeMux, creds *Credentials) {
	if mux == nil || creds == nil {
		return
	}
	mux.HandleFunc("GET /api/auth/me", creds.HandleAuthMe)
	RegisterAuthOAuthMux(mux, creds)
	mux.HandleFunc("POST /api/auth/logout", creds.HandleAuthLogout)
	mux.HandleFunc("GET /api/auth/tokens", creds.HandleListTokens)
	mux.HandleFunc("POST /api/auth/tokens", creds.HandleCreateToken)
	mux.HandleFunc("DELETE /api/auth/tokens/{id}", creds.HandleRevokeToken)
	mux.HandleFunc("GET /api/auth/members", creds.HandleListMembers)
	mux.HandleFunc("POST /api/auth/members", creds.HandleUpsertMember)
	mux.HandleFunc("DELETE /api/auth/members/{actor_id}", creds.HandleDeleteMember)
	mux.HandleFunc("GET /api/auth/git-secrets", creds.HandleListGitSecrets)
	mux.HandleFunc("PUT /api/auth/git-secrets", creds.HandleUpsertGitSecret)
	mux.HandleFunc("DELETE /api/auth/git-secrets", creds.HandleDeleteGitSecret)
}

// HandleAuthMe returns the authenticated caller's profile or 401 in remote mode.
func (a *Credentials) HandleAuthMe(w http.ResponseWriter, r *http.Request) {
	p := deskkit.PrincipalFromContext(r.Context())
	cfg := a.ServerConfig()
	mode := string(cfg.NormalizedMode())

	if p.Role == RoleUnknown {
		if cfg.IsRemote() {
			w.Header().Set("WWW-Authenticate", bearerAuthChallenge)
			deskkit.WriteSecurityError(w, r, http.StatusUnauthorized, "Требуется аутентификация.")
			return
		}
		deskkit.WriteJSON(w, http.StatusOK, AuthMeResponse{
			Authenticated: false,
			Mode:          mode,
		})
		return
	}

	deskkit.WriteJSON(w, http.StatusOK, a.buildAuthMeResponse(r, p))
}

func (a *Credentials) buildAuthMeResponse(r *http.Request, p deskkit.Principal) AuthMeResponse {
	mode := string(a.ServerConfig().NormalizedMode())
	role := strings.TrimSpace(p.ProjectRole)
	if role == "" {
		if p.CanAdmin() {
			role = deskkit.ProjectRoleAdmin
		} else {
			role = string(p.Role)
		}
	}
	displayName := strings.TrimSpace(p.DisplayName)
	if displayName == "" {
		displayName = p.CommandActor()
	}
	email := strings.TrimSpace(p.GitEmail)
	login := ""
	provider := ""
	if store := a.IdentityStore(); store != nil && strings.TrimSpace(p.ActorID) != "" {
		if gitID, found, err := store.PrimaryGitIdentity(r.Context(), p.ActorID); err == nil && found {
			login = strings.TrimSpace(gitID.Login)
			provider = strings.TrimSpace(gitID.Provider)
			if email == "" {
				email = strings.TrimSpace(gitID.Email)
			}
		}
	}
	return AuthMeResponse{
		Authenticated: true,
		ActorID:       p.CommandActor(),
		DisplayName:   displayName,
		Login:         login,
		Email:         email,
		AvatarURL:     p.AvatarURL,
		Provider:      provider,
		GitName:       p.GitName,
		GitEmail:      p.GitEmail,
		Role:          role,
		Mode:          mode,
	}
}

// HandleOAuthLogin generates PKCE S256 + state + nonce, sets an encrypted state cookie,
// and redirects the browser to the Git OAuth2/OIDC provider.
func (a *Credentials) HandleOAuthLogin(w http.ResponseWriter, r *http.Request) {
	providerName := strings.ToLower(strings.TrimSpace(r.PathValue("provider")))
	oauthCfg := a.EffectiveOAuthConfig()
	provider, err := oauthCfg.ResolveProvider(providerName)
	if err != nil {
		deskkit.WriteSecurityError(w, r, http.StatusNotFound, "Провайдер аутентификации недоступен.")
		return
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		deskkit.WriteSecurityError(w, r, http.StatusBadRequest, "Некорректные параметры OAuth.")
		return
	}
	rawRedirect := q.Get("redirect")
	if strings.TrimSpace(rawRedirect) == "" {
		rawRedirect = q.Get("return_to")
	}
	redirectTarget, err := ValidateOAuthRedirectTarget(rawRedirect)
	if err != nil {
		deskkit.WriteSecurityError(w, r, http.StatusBadRequest, "Недопустимый параметр redirect.")
		return
	}
	cfg := a.ServerConfig()
	if redirectTarget == NativeAuthCallbackURL {
		native, ok := parseNativeOAuthRequest(q, nativeOAuthProfile(r, cfg))
		if !ok || rawRedirect != NativeAuthCallbackURL || len(q["redirect"])+len(q["return_to"]) != 1 {
			deskkit.WriteSecurityError(w, r, http.StatusBadRequest, "Некорректные параметры нативного входа OAuth.")
			return
		}
		redirectTarget = native.sealTarget()
	}

	ctx := oauthCfg.providerContext(r.Context(), provider)
	flow, _, err := providerOAuthConfig(ctx, provider, oauthCallbackURL(r, cfg, provider.Name))
	if err != nil {
		deskkit.WriteSecurityError(w, r, http.StatusBadGateway, "Не удалось получить параметры аутентификации у провайдера.")
		return
	}
	state := randomURLSafeToken(32)
	nonce := randomURLSafeToken(32)
	codeVerifier := oauth2.GenerateVerifier()
	sealed, err := sealOAuthState(a.SessionSecret(), oauthStatePayload{
		Provider:     provider.Name,
		Issuer:       provider.BaseURL,
		State:        state,
		Nonce:        nonce,
		CodeVerifier: codeVerifier,
		Redirect:     redirectTarget,
		ExpiresAt:    time.Now().UTC().Add(oauthStateCookieTTL).Unix(),
	})
	if err != nil {
		deskkit.WriteSecurityError(w, r, http.StatusInternalServerError, deskkit.InternalAPIErrorMessage)
		return
	}

	http.SetCookie(w, &http.Cookie{
		Name:     OAuthStateCookieName,
		Value:    sealed,
		Path:     "/api/auth/callback/",
		HttpOnly: true,
		Secure:   IsRequestHTTPS(r, cfg),
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(oauthStateCookieTTL.Seconds()),
	})

	http.Redirect(w, r, flow.AuthCodeURL(state, oidc.Nonce(nonce), oauth2.S256ChallengeOption(codeVerifier)), http.StatusFound)
}

// HandleOAuthCallback verifies the provider login and redirects the browser.
// Native clients receive a code to exchange for a session.
func (a *Credentials) HandleOAuthCallback(w http.ResponseWriter, r *http.Request) {
	providerName := strings.ToLower(strings.TrimSpace(r.PathValue("provider")))
	cfg := a.ServerConfig()
	clearOAuthStateCookie(w, r, cfg)

	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(q["state"]) != 1 || len(q["code"]) > 1 || len(q["error"]) > 1 || (q.Has("error") && q.Has("code")) {
		deskkit.WriteSecurityError(w, r, http.StatusBadRequest, "Некорректные параметры OAuth.")
		return
	}
	oauthCfg := a.EffectiveOAuthConfig()
	provider, err := oauthCfg.ResolveProvider(providerName)
	if err != nil {
		deskkit.WriteSecurityError(w, r, http.StatusNotFound, "Провайдер аутентификации недоступен.")
		return
	}
	cookie, err := r.Cookie(OAuthStateCookieName)
	if err != nil || strings.TrimSpace(cookie.Value) == "" {
		deskkit.WriteSecurityError(w, r, http.StatusBadRequest, "Отсутствует состояние OAuth.")
		return
	}
	st, err := openOAuthState(a.SessionSecret(), cookie.Value)
	if err != nil || st.Provider != provider.Name || (st.Issuer != "" && st.Issuer != provider.BaseURL) || !constantTimeEqual(st.State, q.Get("state")) {
		deskkit.WriteSecurityError(w, r, http.StatusBadRequest, "Некорректный или истёкший параметр state.")
		return
	}
	native, isNative := openNativeOAuthTarget(st.Redirect)
	if st.Redirect == NativeAuthCallbackURL || (isNative && native.profile != nativeOAuthProfile(r, cfg)) {
		deskkit.WriteSecurityError(w, r, http.StatusBadRequest, "Некорректное состояние нативного входа OAuth.")
		return
	}
	if q.Get("error") != "" {
		if isNative {
			redirectNativeOAuth(w, native.state, "error", "access_denied")
		} else {
			deskkit.WriteSecurityError(w, r, http.StatusUnauthorized, "Провайдер отклонил аутентификацию.")
		}
		return
	}
	code := strings.TrimSpace(q.Get("code"))
	if code == "" {
		deskkit.WriteSecurityError(w, r, http.StatusBadRequest, "Отсутствует код авторизации.")
		return
	}
	store := a.IdentityStore()
	if store == nil {
		deskkit.WriteSecurityError(w, r, http.StatusServiceUnavailable, "Хранилище пользователей недоступно.")
		return
	}

	ctx := oauthCfg.providerContext(r.Context(), provider)
	flow, oidcProvider, err := providerOAuthConfig(ctx, provider, oauthCallbackURL(r, cfg, provider.Name))
	if err != nil {
		deskkit.WriteSecurityError(w, r, http.StatusBadGateway, "Не удалось получить параметры аутентификации у провайдера.")
		return
	}
	token, err := flow.Exchange(ctx, code, oauth2.VerifierOption(st.CodeVerifier))
	if err != nil || strings.TrimSpace(token.AccessToken) == "" {
		deskkit.WriteSecurityError(w, r, http.StatusBadGateway, "Не удалось обменять код авторизации у провайдера.")
		return
	}
	var verifiedSubject string
	if oidcProvider != nil {
		verifiedSubject, err = verifyGitLabIDToken(ctx, oidcProvider, flow.ClientID, token, st.Nonce)
		if err != nil {
			deskkit.WriteSecurityError(w, r, http.StatusUnauthorized, "Не удалось подтвердить токен идентификации провайдера.")
			return
		}
	}
	profile, err := oauthCfg.fetchGitUserProfile(r.Context(), provider, strings.TrimSpace(token.AccessToken))
	if err != nil {
		deskkit.WriteSecurityError(w, r, http.StatusBadGateway, "Не удалось получить профиль пользователя у провайдера.")
		return
	}
	if verifiedSubject != "" && verifiedSubject != profile.ExternalSubjectID {
		deskkit.WriteSecurityError(w, r, http.StatusUnauthorized, "Профиль пользователя не соответствует токену идентификации провайдера.")
		return
	}

	actor, _, role, err := store.UpsertActorFromGitIdentity(r.Context(), profile, oauthCfg.DefaultRole)
	if err != nil {
		deskkit.WriteSecurityError(w, r, http.StatusInternalServerError, deskkit.InternalAPIErrorMessage)
		return
	}
	subject := oauthSessionSubject{actorID: actor.ID, provider: profile.Provider, host: profile.Host, role: role}
	if isNative {
		code := nativeOAuthCodes.issue(a, nativeOAuthGrant{
			request:   native,
			store:     store,
			projectID: store.currentProjectID(),
			subject:   subject,
		}, time.Now())
		if code == "" {
			redirectNativeOAuth(w, native.state, "error", "temporarily_unavailable")
		} else {
			redirectNativeOAuth(w, native.state, "code", code)
		}
		return
	}
	if a.setOAuthSession(w, r, cfg, store, subject) {
		target := st.Redirect
		if target == "" {
			target = "/"
		}
		http.Redirect(w, r, target, http.StatusFound)
	}
}

func redirectNativeOAuth(w http.ResponseWriter, state, key, value string) {
	params := url.Values{"state": {state}, key: {value}}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Location", NativeAuthCallbackURL+"?"+params.Encode())
	w.WriteHeader(http.StatusFound)
}

// handleSessionExchange shares the existing session route and its origin checks.
// Native clients send a form body, while PAT exchange uses Bearer or JSON.
func (a *Credentials) handleSessionExchange(w http.ResponseWriter, r *http.Request) {
	contentType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if contentType != nativeOAuthFormType || r.Header.Get("Authorization") != "" {
		a.HandleAuthSession(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	cfg := a.ServerConfig()
	profile := nativeOAuthProfile(r, cfg)
	if profile == "" || r.URL.RawQuery != "" {
		deskkit.WriteSecurityError(w, r, http.StatusBadRequest, "Некорректный запрос обмена кода OAuth.")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if err := r.ParseForm(); err != nil || len(r.PostForm["code"]) != 1 {
		deskkit.WriteSecurityError(w, r, http.StatusBadRequest, "Некорректный запрос обмена кода OAuth.")
		return
	}
	grant, ok := nativeOAuthCodes.take(a, r.PostForm.Get("code"), time.Now())
	store := a.IdentityStore()
	if !ok || !grant.matches(r.PostForm, profile, store) {
		deskkit.WriteSecurityError(w, r, http.StatusBadRequest, "Недействительный или истёкший код OAuth.")
		return
	}
	if a.setOAuthSession(w, r, cfg, store, grant.subject) {
		w.WriteHeader(http.StatusNoContent)
	}
}

type oauthSessionSubject struct {
	actorID  string
	provider string
	host     string
	role     string
}

func (a *Credentials) setOAuthSession(w http.ResponseWriter, r *http.Request, cfg ServerConfig, store *IdentityStore, subject oauthSessionSubject) bool {
	ttl := a.EffectiveSessionTTL()
	rawSession, _, err := store.CreateSession(r.Context(), subject.actorID, r.UserAgent(), ttl)
	if err != nil {
		deskkit.WriteSecurityError(w, r, http.StatusInternalServerError, deskkit.InternalAPIErrorMessage)
		return false
	}
	store.logAuditBestEffort(r.Context(), subject.actorID, "login", "user_session", subject.actorID, "ok", map[string]any{
		"provider": subject.provider,
		"host":     subject.host,
		"role":     subject.role,
	})
	SetUserSessionCookie(w, r, cfg, rawSession, ttl)
	return true
}

// HandleAuthLogout revokes the DB user_session cookie, clears it, and logs the event.
func (a *Credentials) HandleAuthLogout(w http.ResponseWriter, r *http.Request) {
	cfg := a.ServerConfig()
	p := deskkit.PrincipalFromContext(r.Context())
	if store := a.IdentityStore(); store != nil {
		if c, err := r.Cookie(UserSessionCookieName); err == nil && strings.TrimSpace(c.Value) != "" {
			if err := store.RevokeSession(r.Context(), c.Value); err != nil {
				slog.Warn(fmt.Sprintf("auth: failed to revoke user session: %v", err))
			}
		}
		actorID := p.CommandActor()
		if actorID == "" || actorID == string(RoleUnknown) {
			actorID = "unknown"
		}
		store.logAuditBestEffort(r.Context(), actorID, "logout", "user_session", actorID, "ok", nil)
	}
	ClearUserSessionCookie(w, r, cfg)
	deskkit.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// HandleListTokens lists scoped API token metadata owned by the current authenticated operator.
func (a *Credentials) HandleListTokens(w http.ResponseWriter, r *http.Request) {
	p, store, ok := a.requireTokenManagementCaller(w, r)
	if !ok {
		return
	}
	tokens, err := store.ListAPITokens(r.Context(), tokenOwnerActorID(p))
	if err != nil {
		deskkit.WriteSecurityError(w, r, http.StatusInternalServerError, deskkit.InternalAPIErrorMessage)
		return
	}
	deskkit.WriteJSON(w, http.StatusOK, map[string]any{"tokens": tokens})
}

// HandleCreateToken mints a scoped vrn_pat_/vrn_agt_/vrn_con_ token and returns its value once.
func (a *Credentials) HandleCreateToken(w http.ResponseWriter, r *http.Request) {
	p, store, ok := a.requireTokenManagementCaller(w, r)
	if !ok {
		return
	}
	var req CreateTokenRequest
	dec := json.NewDecoder(io.LimitReader(r.Body, deskkit.MaxAPIBodyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		deskkit.WriteSecurityError(w, r, http.StatusBadRequest, "Некорректный JSON-запрос создания токена.")
		return
	}
	rawPrefix := req.Prefix
	if strings.TrimSpace(rawPrefix) == "" {
		rawPrefix = req.Kind
	}
	reqRole := strings.TrimSpace(req.Role)
	if reqRole == "" && (rawPrefix == "" || rawPrefix == "pat" || rawPrefix == TokenPrefixPAT) {
		if p.ProjectRole != "" {
			reqRole = p.ProjectRole
		} else if p.CanAdmin() {
			reqRole = deskkit.ProjectRoleAdmin
		} else {
			reqRole = deskkit.ProjectRoleViewer
		}
	}
	prefix, role, err := validateTokenPrefixAndRole(rawPrefix, reqRole)
	if err != nil {
		deskkit.WriteSecurityError(w, r, http.StatusBadRequest, err.Error())
		return
	}
	if !callerCanMintTokenRole(p, prefix, role) {
		deskkit.WriteSecurityError(w, r, http.StatusForbidden, "Недостаточно прав для выпуска токена с указанной ролью.")
		return
	}
	expiresAt := req.ExpiresAt
	if expiresAt == nil && req.ExpiresInDays > 0 {
		t := time.Now().UTC().Add(time.Duration(req.ExpiresInDays) * 24 * time.Hour)
		expiresAt = &t
	}
	created, err := store.CreateAPIToken(r.Context(), CreateAPITokenInput{
		ActorID:    tokenOwnerActorID(p),
		Prefix:     prefix,
		Role:       role,
		ProjectIDs: req.ProjectIDs,
		Scopes:     req.Scopes,
		Label:      req.Label,
		ExpiresAt:  expiresAt,
	})
	if err != nil {
		deskkit.WriteSecurityError(w, r, http.StatusInternalServerError, deskkit.InternalAPIErrorMessage)
		return
	}
	deskkit.WriteJSON(w, http.StatusCreated, created)
}

// HandleRevokeToken revokes a scoped API token owned by the current authenticated operator.
func (a *Credentials) HandleRevokeToken(w http.ResponseWriter, r *http.Request) {
	p, store, ok := a.requireTokenManagementCaller(w, r)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(strings.TrimSpace(r.PathValue("id")), 10, 64)
	if err != nil || id <= 0 {
		deskkit.WriteSecurityError(w, r, http.StatusBadRequest, "Некорректный идентификатор токена.")
		return
	}
	if err := store.RevokeAPIToken(r.Context(), tokenOwnerActorID(p), id); err != nil {
		deskkit.WriteSecurityError(w, r, http.StatusInternalServerError, deskkit.InternalAPIErrorMessage)
		return
	}
	deskkit.WriteJSON(w, http.StatusOK, map[string]any{"revoked": true, "id": id})
}

func (a *Credentials) requireTokenManagementCaller(w http.ResponseWriter, r *http.Request) (deskkit.Principal, *IdentityStore, bool) {
	p := deskkit.PrincipalFromContext(r.Context())
	if !p.IsOperator() {
		if a.IsRemote() && p.Role == RoleUnknown {
			w.Header().Set("WWW-Authenticate", bearerAuthChallenge)
			deskkit.WriteSecurityError(w, r, http.StatusUnauthorized, "Требуется аутентификация.")
			return deskkit.Principal{}, nil, false
		}
		deskkit.WriteSecurityError(w, r, http.StatusForbidden, "Управление токенами доступно только оператору.")
		return deskkit.Principal{}, nil, false
	}
	store := a.IdentityStore()
	if store == nil {
		deskkit.WriteSecurityError(w, r, http.StatusServiceUnavailable, "Хранилище токенов недоступно.")
		return deskkit.Principal{}, nil, false
	}
	return p, store, true
}

func tokenOwnerActorID(p deskkit.Principal) string {
	if actor := strings.TrimSpace(p.ActorID); actor != "" {
		return actor
	}
	return "local"
}

func oauthCallbackURL(r *http.Request, cfg ServerConfig, provider string) string {
	origin := strings.TrimRight(strings.TrimSpace(cfg.PublicOrigin), "/")
	if origin == "" {
		scheme := "http"
		if IsRequestHTTPS(r, cfg) {
			scheme = "https"
		}
		origin = scheme + "://" + EffectiveHost(r, cfg)
	}
	return origin + "/api/auth/callback/" + provider
}

func clearOAuthStateCookie(w http.ResponseWriter, r *http.Request, cfg ServerConfig) {
	http.SetCookie(w, &http.Cookie{
		Name:     OAuthStateCookieName,
		Value:    "",
		Path:     "/api/auth/callback/",
		HttpOnly: true,
		Secure:   IsRequestHTTPS(r, cfg),
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})
}
