package auth

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
)

type sessionExchangeHarness struct {
	pool    *pgxpool.Pool
	store   *IdentityStore
	handler http.Handler
}

func newSessionExchangeHarness(t *testing.T, projectID, sessionTTL string) *sessionExchangeHarness {
	t.Helper()
	pool := openAuthTestPG(t)
	t.Setenv("VRN_AUTH_SESSION_TTL", sessionTTL)

	var creds Credentials
	creds.EnsureAuth("")
	creds.SetServerConfig(ServerConfig{Mode: ModeRemote, PublicOrigin: "https://desk.example.com"})
	store := NewIdentityStore(pool, func() string { return projectID })
	creds.SetIdentityStore(store)

	mux := http.NewServeMux()
	RegisterAuthMux(mux, &creds)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := creds.ResolvePrincipal(r, "desk.example.com")
		mux.ServeHTTP(w, r.WithContext(deskkit.WithPrincipal(r.Context(), p)))
	})
	return &sessionExchangeHarness{pool: pool, store: store, handler: handler}
}

func (h *sessionExchangeHarness) upsertActor(t *testing.T, subjectID, login, defaultRole string) (dbgen.Actor, string) {
	t.Helper()
	actor, _, role, err := h.store.UpsertActorFromGitIdentity(t.Context(), GitUserProfile{
		Provider:          "github",
		Host:              "github.com",
		ExternalSubjectID: subjectID,
		Login:             login,
		DisplayName:       login,
		Email:             login + "@example.org",
		EmailVerified:     true,
	}, defaultRole)
	if err != nil {
		t.Fatalf("UpsertActorFromGitIdentity(%s): %v", login, err)
	}
	return actor, role
}

func (h *sessionExchangeHarness) exchangeBearer(token string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "https://desk.example.com/api/auth/session?include_token=1", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-VRN-Desk", "1")
	rec := httptest.NewRecorder()
	h.handler.ServeHTTP(rec, req)
	return rec
}

func (h *sessionExchangeHarness) exchangeBody(token string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "https://desk.example.com/api/auth/session?include_token=1", strings.NewReader(`{"token":"`+token+`"}`))
	req.Header.Set("Origin", "https://desk.example.com")
	req.Header.Set("X-VRN-Desk", "1")
	rec := httptest.NewRecorder()
	h.handler.ServeHTTP(rec, req)
	return rec
}

func findUserSessionCookie(rec *httptest.ResponseRecorder) *http.Cookie {
	for _, ck := range rec.Result().Cookies() {
		if ck.Name == UserSessionCookieName {
			return ck
		}
	}
	return nil
}

func TestSessionExchangeBlocksDowngradedAndScopedPATPG(t *testing.T) {
	h := newSessionExchangeHarness(t, "proj-sess-x1", "24h")
	adminActor, adminRole := h.upsertActor(t, "x1-admin", "x1admin", deskkit.ProjectRoleViewer)
	if adminRole != deskkit.ProjectRoleAdmin {
		t.Fatalf("first actor role = %q, want admin", adminRole)
	}
	maintActor, _ := h.upsertActor(t, "x1-maint", "x1maint", deskkit.ProjectRoleMaintainer)
	memberActor, _ := h.upsertActor(t, "x1-member", "x1member", deskkit.ProjectRoleMember)
	viewerActor, _ := h.upsertActor(t, "x1-viewer", "x1viewer", deskkit.ProjectRoleViewer)

	verifyForbiddenPATExchanges(t, h, adminActor.ID, memberActor.ID, viewerActor.ID)
	verifyUnauthorizedPATExchanges(t, h, adminActor.ID)
	verifyAllowedPATExchangeTTLClamping(t, h, adminActor.ID, maintActor.ID)
	verifyRemovedMemberPATExchangeForbidden(t, h)
}

func verifyForbiddenPATExchanges(t *testing.T, h *sessionExchangeHarness, adminID, memberID, viewerID string) {
	t.Helper()
	shortExp := time.Now().UTC().Add(2 * time.Minute)
	cases := []struct {
		name  string
		input CreateAPITokenInput
	}{
		{
			name: "admin_viewer_pat",
			input: CreateAPITokenInput{
				ActorID: adminID, Prefix: TokenPrefixPAT, Role: deskkit.ProjectRoleViewer,
				Label: "viewer-pat", ExpiresAt: &shortExp,
			},
		},
		{
			name: "admin_member_pat",
			input: CreateAPITokenInput{
				ActorID: adminID, Prefix: TokenPrefixPAT, Role: deskkit.ProjectRoleMember,
				Label: "member-pat",
			},
		},
		{
			name: "admin_maintainer_downgraded_pat",
			input: CreateAPITokenInput{
				ActorID: adminID, Prefix: TokenPrefixPAT, Role: deskkit.ProjectRoleMaintainer,
				Label: "downgraded-maint-pat",
			},
		},
		{
			name: "viewer_user_viewer_pat",
			input: CreateAPITokenInput{
				ActorID: viewerID, Prefix: TokenPrefixPAT, Role: deskkit.ProjectRoleViewer,
				Label: "viewer-self-pat",
			},
		},
		{
			name: "member_user_member_pat",
			input: CreateAPITokenInput{
				ActorID: memberID, Prefix: TokenPrefixPAT, Role: deskkit.ProjectRoleMember,
				Label: "member-self-pat",
			},
		},
		{
			name: "admin_project_restricted_pat",
			input: CreateAPITokenInput{
				ActorID: adminID, Prefix: TokenPrefixPAT, Role: deskkit.ProjectRoleAdmin,
				ProjectIDs: []string{"proj-sess-x1"}, Label: "project-scoped-pat",
			},
		},
		{
			name: "admin_write_scoped_pat",
			input: CreateAPITokenInput{
				ActorID: adminID, Prefix: TokenPrefixPAT, Role: deskkit.ProjectRoleAdmin,
				Scopes: []string{"write"}, Label: "write-scoped-pat",
			},
		},
		{
			name: "admin_review_scoped_pat",
			input: CreateAPITokenInput{
				ActorID: adminID, Prefix: TokenPrefixPAT, Role: deskkit.ProjectRoleAdmin,
				Scopes: []string{"review"}, Label: "review-scoped-pat",
			},
		},
	}

	for _, tc := range cases {
		t.Run("Forbidden_"+tc.name, func(t *testing.T) {
			tok, err := h.store.CreateAPIToken(t.Context(), tc.input)
			if err != nil {
				t.Fatalf("CreateAPIToken(%s): %v", tc.name, err)
			}
			for _, rec := range []*httptest.ResponseRecorder{h.exchangeBearer(tok.Token), h.exchangeBody(tok.Token)} {
				if rec.Code != http.StatusForbidden {
					t.Fatalf("%s: status = %d, want 403 body=%s", tc.name, rec.Code, rec.Body.String())
				}
				if ck := findUserSessionCookie(rec); ck != nil {
					t.Fatalf("%s: unexpected session cookie issued: %+v", tc.name, ck)
				}
			}
		})
	}
}

func verifyUnauthorizedPATExchanges(t *testing.T, h *sessionExchangeHarness, adminID string) {
	t.Helper()
	ctx := t.Context()
	pastExp := time.Now().UTC().Add(-1 * time.Minute)
	inputs := []struct {
		name   string
		input  CreateAPITokenInput
		revoke bool
	}{
		{
			name: "read_scoped",
			input: CreateAPITokenInput{
				ActorID: adminID, Prefix: TokenPrefixPAT, Role: deskkit.ProjectRoleAdmin,
				Scopes: []string{"read"}, Label: "read-only",
			},
		},
		{
			name: "wrong_project",
			input: CreateAPITokenInput{
				ActorID: adminID, Prefix: TokenPrefixPAT, Role: deskkit.ProjectRoleAdmin,
				ProjectIDs: []string{"proj-other"}, Label: "other-proj",
			},
		},
		{
			name: "expired",
			input: CreateAPITokenInput{
				ActorID: adminID, Prefix: TokenPrefixPAT, Role: deskkit.ProjectRoleAdmin,
				Label: "expired-pat", ExpiresAt: &pastExp,
			},
		},
		{
			name: "revoked",
			input: CreateAPITokenInput{
				ActorID: adminID, Prefix: TokenPrefixPAT, Role: deskkit.ProjectRoleAdmin,
				Label: "revoked-pat",
			},
			revoke: true,
		},
		{
			name: "agent",
			input: CreateAPITokenInput{
				ActorID: adminID, Prefix: TokenPrefixAgent, Role: string(deskkit.RoleAgent),
				Label: "agent-tok",
			},
		},
		{
			name: "connector",
			input: CreateAPITokenInput{
				ActorID: adminID, Prefix: TokenPrefixConnector, Role: string(deskkit.RoleConnector),
				Label: "conn-tok",
			},
		},
	}

	for _, tc := range inputs {
		t.Run("Unauthorized_"+tc.name, func(t *testing.T) {
			tok, err := h.store.CreateAPIToken(ctx, tc.input)
			if err != nil {
				t.Fatalf("CreateAPIToken(%s): %v", tc.name, err)
			}
			if tc.revoke {
				if err := h.store.RevokeAPIToken(ctx, adminID, tok.Record.ID); err != nil {
					t.Fatalf("RevokeAPIToken: %v", err)
				}
			}
			rec := h.exchangeBearer(tok.Token)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("%s: status = %d, want 401 body=%s", tc.name, rec.Code, rec.Body.String())
			}
			if ck := findUserSessionCookie(rec); ck != nil {
				t.Fatalf("%s: unexpected session cookie issued", tc.name)
			}
		})
	}
}

func verifyAllowedPATExchangeTTLClamping(t *testing.T, h *sessionExchangeHarness, adminID, maintID string) {
	t.Helper()
	t.Run("Allowed_FullAdminPAT_ClampsTTLToTokenExpiry", func(t *testing.T) {
		ctx := t.Context()
		exp := time.Now().UTC().Add(2 * time.Minute)
		adminPAT, err := h.store.CreateAPIToken(ctx, CreateAPITokenInput{
			ActorID: adminID, Prefix: TokenPrefixPAT, Role: deskkit.ProjectRoleAdmin,
			ProjectIDs: []string{"*"}, Scopes: []string{"*"},
			Label: "short-admin-pat", ExpiresAt: &exp,
		})
		if err != nil {
			t.Fatal(err)
		}
		rec := h.exchangeBearer(adminPAT.Token)
		if rec.Code != http.StatusOK {
			t.Fatalf("full admin PAT status = %d, want 200 body=%s", rec.Code, rec.Body.String())
		}
		var resp AuthSessionResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		ck := findUserSessionCookie(rec)
		if ck == nil || ck.Value != resp.SessionToken {
			t.Fatalf("missing or mismatched session cookie: %+v", ck)
		}
		if ck.MaxAge <= 0 || ck.MaxAge > 120 {
			t.Fatalf("cookie MaxAge = %ds, want clamped in (0, 120]", ck.MaxAge)
		}
		sessRow, err := dbgen.New(h.pool).IdentityGetActiveUserSessionByHash(ctx, HashToken(resp.SessionToken))
		if err != nil {
			t.Fatalf("IdentityGetActiveUserSessionByHash: %v", err)
		}
		if sessRow.ExpiresAt.After(exp.Add(time.Second)) {
			t.Fatalf("session expires_at %v exceeds PAT expires_at %v", sessRow.ExpiresAt, exp)
		}
	})

	t.Run("Allowed_FullMaintainerPAT_LongExpiryUsesSessionTTL", func(t *testing.T) {
		t.Setenv("VRN_AUTH_SESSION_TTL", "2h")
		longExp := time.Now().UTC().Add(48 * time.Hour)
		maintPAT, err := h.store.CreateAPIToken(t.Context(), CreateAPITokenInput{
			ActorID: maintID, Prefix: TokenPrefixPAT, Role: deskkit.ProjectRoleMaintainer,
			Label: "full-maint-pat", ExpiresAt: &longExp,
		})
		if err != nil {
			t.Fatal(err)
		}
		rec := h.exchangeBody(maintPAT.Token)
		if rec.Code != http.StatusOK {
			t.Fatalf("full maintainer PAT status = %d, want 200 body=%s", rec.Code, rec.Body.String())
		}
		ck := findUserSessionCookie(rec)
		if ck == nil || ck.MaxAge != int((2*time.Hour).Seconds()) {
			t.Fatalf("cookie MaxAge = %v, want 7200s", ck)
		}
	})
}

func verifyRemovedMemberPATExchangeForbidden(t *testing.T, h *sessionExchangeHarness) {
	t.Helper()
	t.Run("Forbidden_RemovedMemberAdminPAT", func(t *testing.T) {
		ctx := t.Context()
		t.Setenv("VRN_ADMIN_LOGINS", "x1-removed-admin")
		secondAdmin, role2 := h.upsertActor(t, "x1-admin-2", "x1-removed-admin", deskkit.ProjectRoleViewer)
		if role2 != deskkit.ProjectRoleAdmin {
			t.Fatalf("second admin role = %q, want admin", role2)
		}
		pat, err := h.store.CreateAPIToken(ctx, CreateAPITokenInput{
			ActorID: secondAdmin.ID, Prefix: TokenPrefixPAT, Role: deskkit.ProjectRoleAdmin,
			Label: "stale-admin-pat",
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := h.store.DeleteProjectMember(ctx, secondAdmin.ID); err != nil {
			t.Fatal(err)
		}
		rec := h.exchangeBearer(pat.Token)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("removed member admin PAT status = %d, want 403 body=%s", rec.Code, rec.Body.String())
		}
	})
}

func TestClampSessionTTLToToken(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)

	if ttl, ok := clampSessionTTLToToken(24*time.Hour, nil, now); !ok || ttl != 24*time.Hour {
		t.Fatalf("nil expiresAt = (%v, %v), want (24h, true)", ttl, ok)
	}
	shorter := now.Add(90 * time.Second)
	if ttl, ok := clampSessionTTLToToken(24*time.Hour, &shorter, now); !ok || ttl != 90*time.Second {
		t.Fatalf("shorter expiresAt = (%v, %v), want (90s, true)", ttl, ok)
	}
	longer := now.Add(48 * time.Hour)
	if ttl, ok := clampSessionTTLToToken(4*time.Hour, &longer, now); !ok || ttl != 4*time.Hour {
		t.Fatalf("longer expiresAt = (%v, %v), want (4h, true)", ttl, ok)
	}
	expired := now.Add(-time.Second)
	if ttl, ok := clampSessionTTLToToken(4*time.Hour, &expired, now); ok || ttl != 0 {
		t.Fatalf("expired expiresAt = (%v, %v), want (0, false)", ttl, ok)
	}
	atNow := now
	if ttl, ok := clampSessionTTLToToken(4*time.Hour, &atNow, now); ok || ttl != 0 {
		t.Fatalf("exact now expiresAt = (%v, %v), want (0, false)", ttl, ok)
	}
}
