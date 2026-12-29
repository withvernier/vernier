package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"reflect"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
)

// AuthLogoutResponse is returned by POST /api/auth/logout.
type AuthLogoutResponse struct {
	OK bool `json:"ok"`
}

// AuthTokensListResponse is returned by GET /api/auth/tokens.
type AuthTokensListResponse struct {
	Tokens []APITokenSummary `json:"tokens"`
}

// AuthTokenRevokeResponse is returned by DELETE /api/auth/tokens/{id}.
type AuthTokenRevokeResponse struct {
	Revoked bool  `json:"revoked"`
	ID      int64 `json:"id"`
}

// AuthMembersListResponse is returned by GET /api/auth/members.
type AuthMembersListResponse struct {
	Members []ProjectMemberSummary `json:"members"`
}

// AuthMemberDeleteResponse is returned by DELETE /api/auth/members/{actor_id}.
type AuthMemberDeleteResponse struct {
	Removed bool   `json:"removed"`
	ActorID string `json:"actor_id"`
}

// AuthGitSecretsListResponse is returned by GET /api/auth/git-secrets.
type AuthGitSecretsListResponse struct {
	Secrets []ActorGitSecretSummary `json:"secrets"`
}

// AuthGitSecretDeleteResponse is returned by DELETE /api/auth/git-secrets.
type AuthGitSecretDeleteResponse struct {
	Deleted   bool   `json:"deleted"`
	Provider  string `json:"provider"`
	Host      string `json:"host"`
	ScopeKind string `json:"scope_kind"`
}

type authMeOutput struct {
	Body AuthMeResponse
}

type authLogoutInput struct {
	Cookie          string `header:"Cookie"`
	XForwardedProto string `header:"X-Forwarded-Proto"`
}

type authLogoutOutput struct {
	SetCookie string `header:"Set-Cookie"`
	Body      AuthLogoutResponse
}

type authTokensListOutput struct {
	Body AuthTokensListResponse
}

type authCreateTokenInput struct {
	RawBody []byte `contentType:"application/json"`
}

type authCreateTokenOutput struct {
	Body CreatedAPIToken
}

type authRevokeTokenInput struct {
	ID string `path:"id" doc:"API token ID"`
}

type authRevokeTokenOutput struct {
	Body AuthTokenRevokeResponse
}

type authMembersListOutput struct {
	Body AuthMembersListResponse
}

type authUpsertMemberInput struct {
	RawBody []byte `contentType:"application/json"`
}

type authUpsertMemberOutput struct {
	Body dbgen.ProjectMember
}

type authDeleteMemberInput struct {
	ActorID string `path:"actor_id" doc:"Project member actor ID"`
}

type authDeleteMemberOutput struct {
	Body AuthMemberDeleteResponse
}

type authGitSecretsListOutput struct {
	Body AuthGitSecretsListResponse
}

type authUpsertGitSecretInput struct {
	RawBody []byte `contentType:"application/json"`
}

type authUpsertGitSecretOutput struct {
	Body ActorGitSecretSummary
}

type authDeleteGitSecretInput struct {
	Provider  string `query:"provider" doc:"Git provider (github, gitlab, gitea)"`
	Host      string `query:"host" doc:"Git provider hostname"`
	ScopeKind string `query:"scope_kind" doc:"Secret scope kind (default pr_publish)"`
}

type authDeleteGitSecretOutput struct {
	Body AuthGitSecretDeleteResponse
}

// RegisterAuthAPI mounts JSON CRUD /api/auth/* routes on the Huma v2 router.
// Browser OAuth redirect and form-encoded session routes remain on ServeMux via RegisterAuthOAuthMux.
func RegisterAuthAPI(api huma.API, resolve func() *Credentials) {
	registerAuthSessionCRUD(api, resolve)
	registerAuthTokensAPI(api, resolve)
	registerAuthMembersAPI(api, resolve)
	registerAuthGitSecretsAPI(api, resolve)
}

func registerAuthSessionCRUD(api huma.API, resolve func() *Credentials) {
	huma.Register(api, huma.Operation{
		OperationID: "get-auth-me",
		Method:      http.MethodGet,
		Path:        "/api/auth/me",
		Summary:     "Read the authenticated caller profile or 401 in remote mode",
		Errors:      []int{http.StatusUnauthorized, http.StatusForbidden},
	}, func(ctx context.Context, _ *struct{}) (*authMeOutput, error) {
		creds := resolveCreds(resolve)
		if creds == nil {
			return nil, huma.Error503ServiceUnavailable("Служба аутентификации недоступна.")
		}
		rec := invokeAuthHandler(ctx, http.MethodGet, "/api/auth/me", nil, nil, nil, creds.HandleAuthMe)
		if rec.status >= http.StatusBadRequest {
			return nil, authErrorFromBuffer(rec)
		}
		var body AuthMeResponse
		if err := json.Unmarshal(rec.body.Bytes(), &body); err != nil {
			return nil, huma.Error500InternalServerError(deskkit.InternalAPIErrorMessage)
		}
		return &authMeOutput{Body: body}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "post-auth-logout",
		Method:      http.MethodPost,
		Path:        "/api/auth/logout",
		Summary:     "Revoke the current DB-backed user session and clear the session cookie",
		Errors:      []int{http.StatusForbidden, http.StatusInternalServerError},
	}, func(ctx context.Context, in *authLogoutInput) (*authLogoutOutput, error) {
		creds := resolveCreds(resolve)
		if creds == nil {
			return nil, huma.Error503ServiceUnavailable("Служба аутентификации недоступна.")
		}
		hdrs := http.Header{}
		if in.Cookie != "" {
			hdrs.Set("Cookie", in.Cookie)
		}
		if in.XForwardedProto != "" {
			hdrs.Set("X-Forwarded-Proto", in.XForwardedProto)
		}
		rec := invokeAuthHandler(ctx, http.MethodPost, "/api/auth/logout", nil, hdrs, nil, creds.HandleAuthLogout)
		if rec.status >= http.StatusBadRequest {
			return nil, authErrorFromBuffer(rec)
		}
		var body AuthLogoutResponse
		if err := json.Unmarshal(rec.body.Bytes(), &body); err != nil {
			return nil, huma.Error500InternalServerError(deskkit.InternalAPIErrorMessage)
		}
		return &authLogoutOutput{
			SetCookie: rec.header.Get("Set-Cookie"),
			Body:      body,
		}, nil
	})
}

func registerAuthTokensAPI(api huma.API, resolve func() *Credentials) {
	huma.Register(api, huma.Operation{
		OperationID: "list-auth-tokens",
		Method:      http.MethodGet,
		Path:        "/api/auth/tokens",
		Summary:     "List scoped API token metadata owned by the current operator",
		Errors:      []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusServiceUnavailable, http.StatusInternalServerError},
	}, func(ctx context.Context, _ *struct{}) (*authTokensListOutput, error) {
		creds := resolveCreds(resolve)
		if creds == nil {
			return nil, huma.Error503ServiceUnavailable("Хранилище токенов недоступно.")
		}
		rec := invokeAuthHandler(ctx, http.MethodGet, "/api/auth/tokens", nil, nil, nil, creds.HandleListTokens)
		if rec.status >= http.StatusBadRequest {
			return nil, authErrorFromBuffer(rec)
		}
		var body AuthTokensListResponse
		if err := json.Unmarshal(rec.body.Bytes(), &body); err != nil {
			return nil, huma.Error500InternalServerError(deskkit.InternalAPIErrorMessage)
		}
		if body.Tokens == nil {
			body.Tokens = []APITokenSummary{}
		}
		return &authTokensListOutput{Body: body}, nil
	})

	createReqBody := &huma.RequestBody{}
	huma.Register(api, huma.Operation{
		OperationID:      "create-auth-token",
		Method:           http.MethodPost,
		Path:             "/api/auth/tokens",
		DefaultStatus:    http.StatusCreated,
		Summary:          "Mint a scoped API token and return its plaintext value once",
		MaxBodyBytes:     deskkit.MaxAPIBodyBytes,
		SkipValidateBody: true,
		RequestBody:      createReqBody,
		Errors:           []int{http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusServiceUnavailable, http.StatusInternalServerError},
	}, func(ctx context.Context, in *authCreateTokenInput) (*authCreateTokenOutput, error) {
		creds := resolveCreds(resolve)
		if creds == nil {
			return nil, huma.Error503ServiceUnavailable("Хранилище токенов недоступно.")
		}
		rec := invokeAuthHandler(ctx, http.MethodPost, "/api/auth/tokens", nil, nil, in.RawBody, creds.HandleCreateToken)
		if rec.status >= http.StatusBadRequest {
			return nil, authErrorFromBuffer(rec)
		}
		var body CreatedAPIToken
		if err := json.Unmarshal(rec.body.Bytes(), &body); err != nil {
			return nil, huma.Error500InternalServerError(deskkit.InternalAPIErrorMessage)
		}
		return &authCreateTokenOutput{Body: body}, nil
	})
	createReqBody.Content["application/json"].Schema = api.OpenAPI().Components.Schemas.Schema(reflect.TypeFor[CreateTokenRequest](), true, "CreateTokenRequest")
	createReqBody.Required = false

	huma.Register(api, huma.Operation{
		OperationID: "revoke-auth-token",
		Method:      http.MethodDelete,
		Path:        "/api/auth/tokens/{id}",
		Summary:     "Revoke an API token owned by the current operator",
		Errors:      []int{http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusServiceUnavailable, http.StatusInternalServerError},
	}, func(ctx context.Context, in *authRevokeTokenInput) (*authRevokeTokenOutput, error) {
		creds := resolveCreds(resolve)
		if creds == nil {
			return nil, huma.Error503ServiceUnavailable("Хранилище токенов недоступно.")
		}
		rec := invokeAuthHandlerWithPath(ctx, http.MethodDelete, "/api/auth/tokens/"+url.PathEscape(in.ID), map[string]string{"id": in.ID}, nil, nil, nil, creds.HandleRevokeToken)
		if rec.status >= http.StatusBadRequest {
			return nil, authErrorFromBuffer(rec)
		}
		var body AuthTokenRevokeResponse
		if err := json.Unmarshal(rec.body.Bytes(), &body); err != nil {
			return nil, huma.Error500InternalServerError(deskkit.InternalAPIErrorMessage)
		}
		return &authRevokeTokenOutput{Body: body}, nil
	})
}

func registerAuthMembersAPI(api huma.API, resolve func() *Credentials) {
	huma.Register(api, huma.Operation{
		OperationID: "list-auth-members",
		Method:      http.MethodGet,
		Path:        "/api/auth/members",
		Summary:     "List project members and their RBAC roles (admin-only)",
		Errors:      []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusServiceUnavailable, http.StatusInternalServerError},
	}, func(ctx context.Context, _ *struct{}) (*authMembersListOutput, error) {
		creds := resolveCreds(resolve)
		if creds == nil {
			return nil, huma.Error503ServiceUnavailable("Хранилище пользователей недоступно.")
		}
		rec := invokeAuthHandler(ctx, http.MethodGet, "/api/auth/members", nil, nil, nil, creds.HandleListMembers)
		if rec.status >= http.StatusBadRequest {
			return nil, authErrorFromBuffer(rec)
		}
		var body AuthMembersListResponse
		if err := json.Unmarshal(rec.body.Bytes(), &body); err != nil {
			return nil, huma.Error500InternalServerError(deskkit.InternalAPIErrorMessage)
		}
		if body.Members == nil {
			body.Members = []ProjectMemberSummary{}
		}
		return &authMembersListOutput{Body: body}, nil
	})

	upsertReqBody := &huma.RequestBody{}
	huma.Register(api, huma.Operation{
		OperationID:      "upsert-auth-member",
		Method:           http.MethodPost,
		Path:             "/api/auth/members",
		Summary:          "Assign or update a project member role (admin-only)",
		MaxBodyBytes:     deskkit.MaxAPIBodyBytes,
		SkipValidateBody: true,
		RequestBody:      upsertReqBody,
		Errors:           []int{http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusConflict, http.StatusServiceUnavailable, http.StatusInternalServerError},
	}, func(ctx context.Context, in *authUpsertMemberInput) (*authUpsertMemberOutput, error) {
		creds := resolveCreds(resolve)
		if creds == nil {
			return nil, huma.Error503ServiceUnavailable("Хранилище пользователей недоступно.")
		}
		rec := invokeAuthHandler(ctx, http.MethodPost, "/api/auth/members", nil, nil, in.RawBody, creds.HandleUpsertMember)
		if rec.status >= http.StatusBadRequest {
			return nil, authErrorFromBuffer(rec)
		}
		var body dbgen.ProjectMember
		if err := json.Unmarshal(rec.body.Bytes(), &body); err != nil {
			return nil, huma.Error500InternalServerError(deskkit.InternalAPIErrorMessage)
		}
		return &authUpsertMemberOutput{Body: body}, nil
	})
	upsertReqBody.Content["application/json"].Schema = api.OpenAPI().Components.Schemas.Schema(reflect.TypeFor[UpsertMemberRequest](), true, "UpsertMemberRequest")
	upsertReqBody.Required = false

	huma.Register(api, huma.Operation{
		OperationID: "delete-auth-member",
		Method:      http.MethodDelete,
		Path:        "/api/auth/members/{actor_id}",
		Summary:     "Remove a project member while preserving the last admin (admin-only)",
		Errors:      []int{http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusConflict, http.StatusServiceUnavailable, http.StatusInternalServerError},
	}, func(ctx context.Context, in *authDeleteMemberInput) (*authDeleteMemberOutput, error) {
		creds := resolveCreds(resolve)
		if creds == nil {
			return nil, huma.Error503ServiceUnavailable("Хранилище пользователей недоступно.")
		}
		rec := invokeAuthHandlerWithPath(ctx, http.MethodDelete, "/api/auth/members/"+url.PathEscape(in.ActorID), map[string]string{"actor_id": in.ActorID}, nil, nil, nil, creds.HandleDeleteMember)
		if rec.status >= http.StatusBadRequest {
			return nil, authErrorFromBuffer(rec)
		}
		var body AuthMemberDeleteResponse
		if err := json.Unmarshal(rec.body.Bytes(), &body); err != nil {
			return nil, huma.Error500InternalServerError(deskkit.InternalAPIErrorMessage)
		}
		return &authDeleteMemberOutput{Body: body}, nil
	})
}

func registerAuthGitSecretsAPI(api huma.API, resolve func() *Credentials) {
	huma.Register(api, huma.Operation{
		OperationID: "list-auth-git-secrets",
		Method:      http.MethodGet,
		Path:        "/api/auth/git-secrets",
		Summary:     "List metadata for the caller's encrypted Git/PR secrets",
		Errors:      []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusServiceUnavailable, http.StatusInternalServerError},
	}, func(ctx context.Context, _ *struct{}) (*authGitSecretsListOutput, error) {
		creds := resolveCreds(resolve)
		if creds == nil {
			return nil, huma.Error503ServiceUnavailable("Хранилище токенов недоступно.")
		}
		rec := invokeAuthHandler(ctx, http.MethodGet, "/api/auth/git-secrets", nil, nil, nil, creds.HandleListGitSecrets)
		if rec.status >= http.StatusBadRequest {
			return nil, authErrorFromBuffer(rec)
		}
		var body AuthGitSecretsListResponse
		if err := json.Unmarshal(rec.body.Bytes(), &body); err != nil {
			return nil, huma.Error500InternalServerError(deskkit.InternalAPIErrorMessage)
		}
		if body.Secrets == nil {
			body.Secrets = []ActorGitSecretSummary{}
		}
		return &authGitSecretsListOutput{Body: body}, nil
	})

	upsertSecretBody := &huma.RequestBody{}
	huma.Register(api, huma.Operation{
		OperationID:      "upsert-auth-git-secret",
		Method:           http.MethodPut,
		Path:             "/api/auth/git-secrets",
		Summary:          "Encrypt and store a Git/PR token for the authenticated caller",
		MaxBodyBytes:     deskkit.MaxAPIBodyBytes,
		SkipValidateBody: true,
		RequestBody:      upsertSecretBody,
		Errors:           []int{http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusServiceUnavailable, http.StatusInternalServerError},
	}, func(ctx context.Context, in *authUpsertGitSecretInput) (*authUpsertGitSecretOutput, error) {
		creds := resolveCreds(resolve)
		if creds == nil {
			return nil, huma.Error503ServiceUnavailable("Хранилище токенов недоступно.")
		}
		rec := invokeAuthHandler(ctx, http.MethodPut, "/api/auth/git-secrets", nil, nil, in.RawBody, creds.HandleUpsertGitSecret)
		if rec.status >= http.StatusBadRequest {
			return nil, authErrorFromBuffer(rec)
		}
		var body ActorGitSecretSummary
		if err := json.Unmarshal(rec.body.Bytes(), &body); err != nil {
			return nil, huma.Error500InternalServerError(deskkit.InternalAPIErrorMessage)
		}
		return &authUpsertGitSecretOutput{Body: body}, nil
	})
	upsertSecretBody.Content["application/json"].Schema = api.OpenAPI().Components.Schemas.Schema(reflect.TypeFor[UpsertGitSecretRequest](), true, "UpsertGitSecretRequest")
	upsertSecretBody.Required = false

	huma.Register(api, huma.Operation{
		OperationID: "delete-auth-git-secret",
		Method:      http.MethodDelete,
		Path:        "/api/auth/git-secrets",
		Summary:     "Delete one of the caller's stored encrypted Git/PR secrets",
		Errors:      []int{http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusServiceUnavailable, http.StatusInternalServerError},
	}, func(ctx context.Context, in *authDeleteGitSecretInput) (*authDeleteGitSecretOutput, error) {
		creds := resolveCreds(resolve)
		if creds == nil {
			return nil, huma.Error503ServiceUnavailable("Хранилище токенов недоступно.")
		}
		q := url.Values{}
		if in.Provider != "" {
			q.Set("provider", in.Provider)
		}
		if in.Host != "" {
			q.Set("host", in.Host)
		}
		if in.ScopeKind != "" {
			q.Set("scope_kind", in.ScopeKind)
		}
		rec := invokeAuthHandler(ctx, http.MethodDelete, "/api/auth/git-secrets", q, nil, nil, creds.HandleDeleteGitSecret)
		if rec.status >= http.StatusBadRequest {
			return nil, authErrorFromBuffer(rec)
		}
		var body AuthGitSecretDeleteResponse
		if err := json.Unmarshal(rec.body.Bytes(), &body); err != nil {
			return nil, huma.Error500InternalServerError(deskkit.InternalAPIErrorMessage)
		}
		return &authDeleteGitSecretOutput{Body: body}, nil
	})
}

func resolveCreds(resolve func() *Credentials) *Credentials {
	if resolve == nil {
		return nil
	}
	return resolve()
}

type authBufferWriter struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (b *authBufferWriter) Header() http.Header         { return b.header }
func (b *authBufferWriter) WriteHeader(statusCode int)  { b.status = statusCode }
func (b *authBufferWriter) Write(p []byte) (int, error) { return b.body.Write(p) }

func invokeAuthHandler(ctx context.Context, method, path string, query url.Values, headers http.Header, body []byte, fn http.HandlerFunc) *authBufferWriter {
	return invokeAuthHandlerWithPath(ctx, method, path, nil, query, headers, body, fn)
}

func invokeAuthHandlerWithPath(ctx context.Context, method, path string, pathVals map[string]string, query url.Values, headers http.Header, body []byte, fn http.HandlerFunc) *authBufferWriter {
	target := path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	req, _ := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(body))
	for k, vals := range headers {
		for _, v := range vals {
			req.Header.Add(k, v)
		}
	}
	for k, v := range pathVals {
		req.SetPathValue(k, v)
	}
	rec := &authBufferWriter{header: make(http.Header), status: http.StatusOK}
	fn(rec, req)
	return rec
}

func authErrorFromBuffer(rec *authBufferWriter) error {
	var prob struct {
		Detail string `json:"detail"`
	}
	_ = json.Unmarshal(rec.body.Bytes(), &prob)
	detail := strings.TrimSpace(prob.Detail)
	if detail == "" {
		detail = http.StatusText(rec.status)
	}
	err := huma.NewError(rec.status, detail)
	if challenge := rec.header.Get("WWW-Authenticate"); challenge != "" {
		return huma.ErrorWithHeaders(err, http.Header{"WWW-Authenticate": {challenge}})
	}
	return err
}
