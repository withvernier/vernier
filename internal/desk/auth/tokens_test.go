package auth

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"vernier/internal/desk/deskkit"
)

func TestValidateTokenPrefixAndRoleInfersPrefixFromRole(t *testing.T) {
	if p, r, err := validateTokenPrefixAndRole("", "agent"); err != nil || p != TokenPrefixAgent || r != "agent" {
		t.Fatalf("empty prefix + agent = (%q, %q, %v), want (%q, agent, nil)", p, r, err, TokenPrefixAgent)
	}
	if p, r, err := validateTokenPrefixAndRole("", "connector"); err != nil || p != TokenPrefixConnector || r != "connector" {
		t.Fatalf("empty prefix + connector = (%q, %q, %v), want (%q, connector, nil)", p, r, err, TokenPrefixConnector)
	}
	if p, r, err := validateTokenPrefixAndRole("", "member"); err != nil || p != TokenPrefixPAT || r != "member" {
		t.Fatalf("empty prefix + member = (%q, %q, %v), want (%q, member, nil)", p, r, err, TokenPrefixPAT)
	}
	if _, _, err := validateTokenPrefixAndRole("pat", "agent"); err == nil {
		t.Fatal("explicit pat prefix with agent role must fail")
	}
}

func TestRemovedMemberAdminPATDowngradesToViewerPG(t *testing.T) {
	pool := openAuthTestPG(t)
	ctx := t.Context()

	t.Setenv("VRN_ADMIN_LOGINS", "second-admin")

	var creds Credentials
	creds.EnsureAuth("")
	creds.SetServerConfig(ServerConfig{Mode: ModeRemote, PublicOrigin: "https://desk.example.com"})
	store := NewIdentityStore(pool, func() string { return "proj-revoke" })
	creds.SetIdentityStore(store)

	mux := http.NewServeMux()
	RegisterAuthMux(mux, &creds)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := creds.ResolvePrincipal(r, "desk.example.com")
		mux.ServeHTTP(w, r.WithContext(deskkit.WithPrincipal(r.Context(), p)))
	})

	_, _, role1, err := store.UpsertActorFromGitIdentity(ctx, GitUserProfile{
		Provider: "github", Host: "github.com", ExternalSubjectID: "201",
		Login: "primary-admin", DisplayName: "Primary Admin", Email: "primary@example.org", EmailVerified: true,
	}, deskkit.ProjectRoleViewer)
	if err != nil || role1 != deskkit.ProjectRoleAdmin {
		t.Fatalf("first admin setup = (%q, %v), want admin", role1, err)
	}
	secondAdmin, _, role2, err := store.UpsertActorFromGitIdentity(ctx, GitUserProfile{
		Provider: "github", Host: "github.com", ExternalSubjectID: "202",
		Login: "second-admin", DisplayName: "Second Admin", Email: "second@example.org", EmailVerified: true,
		AvatarURL: "https://avatars.example/second.png",
	}, deskkit.ProjectRoleViewer)
	if err != nil || role2 != deskkit.ProjectRoleAdmin {
		t.Fatalf("second admin setup = (%q, %v), want admin", role2, err)
	}

	adminPAT, err := store.CreateAPIToken(ctx, CreateAPITokenInput{
		ActorID: secondAdmin.ID,
		Prefix:  TokenPrefixPAT,
		Role:    deskkit.ProjectRoleAdmin,
		Label:   "ci-admin-pat",
	})
	if err != nil {
		t.Fatalf("CreateAPIToken: %v", err)
	}

	// Before removal, PAT resolves as admin with actor metadata from single joined SELECT.
	pBefore, ok, err := store.ResolveAPIToken(ctx, adminPAT.Token, http.MethodGet, "/api/auth/members")
	if err != nil || !ok || pBefore.ProjectRole != deskkit.ProjectRoleAdmin || !pBefore.CanAdmin() {
		t.Fatalf("before removal ResolveAPIToken = (%+v, %v, %v), want admin", pBefore, ok, err)
	}
	if pBefore.AvatarURL != "https://avatars.example/second.png" || pBefore.GitName != "Second Admin" || pBefore.GitEmail != "second@example.org" {
		t.Fatalf("PAT principal missing actor metadata: %+v", pBefore)
	}

	// Remove secondAdmin from project_member.
	if err := store.DeleteProjectMember(ctx, secondAdmin.ID); err != nil {
		t.Fatalf("DeleteProjectMember: %v", err)
	}

	// Active admin PAT must downgrade immediately to viewer and fail admin-only endpoints.
	pAfter, ok, err := store.ResolveAPIToken(ctx, adminPAT.Token, http.MethodGet, "/api/auth/members")
	if err != nil || !ok {
		t.Fatalf("after removal ResolveAPIToken = (%+v, %v, %v), want found viewer", pAfter, ok, err)
	}
	if pAfter.ProjectRole != deskkit.ProjectRoleViewer || pAfter.CanAdmin() || !pAfter.IsViewer() {
		t.Fatalf("removed member PAT retained elevated role: %+v", pAfter)
	}

	membersReq := httptest.NewRequest(http.MethodGet, "https://desk.example.com/api/auth/members", nil)
	membersReq.Header.Set("Authorization", "Bearer "+adminPAT.Token)
	membersRec := httptest.NewRecorder()
	handler.ServeHTTP(membersRec, membersReq)
	if membersRec.Code != http.StatusForbidden {
		t.Fatalf("removed member PAT GET /api/auth/members = %d, want 403 body=%s", membersRec.Code, membersRec.Body.String())
	}
}
