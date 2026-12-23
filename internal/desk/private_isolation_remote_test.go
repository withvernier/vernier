package desk

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"vernier/internal/desk/auth"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/knowledge"
	"vernier/internal/rag"
)

const (
	isoRemoteHost        = "desk.example.com"
	isoRemoteOrigin      = "https://" + isoRemoteHost
	isoSecretBlobPayload = "REMOTE-PRIVATE-BLOB-SECRET-731"
	isoPublicBlobPayload = "REMOTE-PUBLIC-BLOB-CONTENT-732"
	isoSecretZoneKw      = "ObsidianPrivateZoneToken733"
	isoPublicZoneKw      = "GranitePublicZoneToken734"
	isoSecretLetterKw    = "SaffronPrivateLetterToken735"
	isoPublicLetterKw    = "MarblePublicLetterToken736"
	isoSecretClaimStmt   = "Remote private claim statement 737"
	isoPublicClaimStmt   = "Remote public claim statement 738"
	isoSecretEvNote      = "Private contradiction evidence note 739"
)

type remotePrivateEnv struct {
	handler    http.Handler
	adminTok   string
	maintTok   string
	memberTok  string
	viewerTok  string
	agentTok   string
	privBlobID string
	pubBlobID  string
}

func (e *remotePrivateEnv) doReq(t *testing.T, method, path, token string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var rdr bytes.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rdr = *bytes.NewReader(raw)
	}
	req := httptest.NewRequest(method, isoRemoteOrigin+path, &rdr)
	req.Host = isoRemoteHost
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Origin", isoRemoteOrigin)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	e.handler.ServeHTTP(rec, req)
	return rec
}

func setupRemotePrivateEnv(t *testing.T) *remotePrivateEnv {
	t.Helper()
	requireDeskPostgres(t)
	dir, repo := newTempDeskDir(t, "private-iso-remote-"), initTestGitRepo(t)
	app := openSharedProjectApp(t, dir, repo, "main")
	ConfigureServer(app, ServerConfig{Mode: ModeRemote, PublicOrigin: isoRemoteOrigin})

	store := credentials(app).IdentityStore()
	if store == nil {
		t.Fatal("expected non-nil IdentityStore")
	}
	ctx := t.Context()
	mintUser := func(sub, login, role string) (string, string) {
		actor, _, gotRole, err := store.UpsertActorFromGitIdentity(ctx, auth.GitUserProfile{
			Provider: "github", Host: "github.com", ExternalSubjectID: sub,
			Login: login, DisplayName: login, Email: login + "@example.org", EmailVerified: true,
		}, deskkit.ProjectRoleViewer)
		if err != nil {
			t.Fatalf("upsert %s: %v", login, err)
		}
		if gotRole != role {
			if _, err := store.SetProjectMemberRole(ctx, actor.ID, role, "test"); err != nil {
				t.Fatalf("set role %s=%s: %v", login, role, err)
			}
		}
		tok, err := store.CreateAPIToken(ctx, auth.CreateAPITokenInput{
			ActorID: actor.ID, Prefix: auth.TokenPrefixPAT, Role: role, Label: login,
		})
		if err != nil {
			t.Fatalf("mint token %s: %v", login, err)
		}
		return actor.ID, tok.Token
	}

	adminID, adminTok := mintUser("iso-admin", "isoadmin", deskkit.ProjectRoleAdmin)
	_, maintTok := mintUser("iso-maint", "isomaint", deskkit.ProjectRoleMaintainer)
	_, memberTok := mintUser("iso-member", "isomember", deskkit.ProjectRoleMember)
	_, viewerTok := mintUser("iso-viewer", "isoviewer", deskkit.ProjectRoleViewer)
	agentTokObj, err := store.CreateAPIToken(ctx, auth.CreateAPITokenInput{
		ActorID: adminID, Prefix: auth.TokenPrefixAgent, Role: string(deskkit.RoleAgent), Label: "iso-agent",
	})
	if err != nil {
		t.Fatalf("mint agent token: %v", err)
	}

	env := &remotePrivateEnv{
		handler:   app.Handler(isoRemoteHost),
		adminTok:  adminTok,
		maintTok:  maintTok,
		memberTok: memberTok,
		viewerTok: viewerTok,
		agentTok:  agentTokObj.Token,
	}
	env.seedFixtures(t)
	return env
}

func (e *remotePrivateEnv) seedFixtures(t *testing.T) {
	t.Helper()
	createBlob := func(payload string) string {
		rec := e.doReq(t, http.MethodPost, "/api/blobs", e.adminTok, knowledge.BlobCreateRequest{
			Data: payload, MediaType: "text/plain",
		})
		var out knowledge.BlobCreateResponse
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &out) != nil {
			t.Fatalf("POST /api/blobs = %d: %s", rec.Code, rec.Body.String())
		}
		return out.SHA256
	}
	e.privBlobID = createBlob(isoSecretBlobPayload)
	e.pubBlobID = createBlob(isoPublicBlobPayload)

	for _, zreq := range []knowledge.ContextZoneUpsertRequest{
		{Zone: ZonePrivate, EntityType: "note", EntityKey: "iso-priv-note", Title: "Private Note", Body: "Secret " + isoSecretZoneKw, BlobSHA256: e.privBlobID},
		{Zone: ZoneConfirmed, EntityType: "note", EntityKey: "iso-pub-note", Title: "Public Note", Body: "Shared " + isoPublicZoneKw, BlobSHA256: e.pubBlobID},
	} {
		if rec := e.doReq(t, http.MethodPost, "/api/zones", e.adminTok, zreq); rec.Code != http.StatusOK {
			t.Fatalf("admin POST /api/zones(%s) = %d: %s", zreq.Zone, rec.Code, rec.Body.String())
		}
	}

	if rec := e.doReq(t, http.MethodPost, "/api/claims", e.adminTok, knowledge.ClaimCreateRequest{
		Statement: isoSecretClaimStmt, TopicKey: "iso-private", Confidentiality: "private",
	}); rec.Code != http.StatusOK {
		t.Fatalf("admin POST private claim = %d: %s", rec.Code, rec.Body.String())
	}
	pubClaimRec := e.doReq(t, http.MethodPost, "/api/claims", e.adminTok, knowledge.ClaimCreateRequest{
		Statement: isoPublicClaimStmt, TopicKey: "iso-public", Confidentiality: "public",
	})
	var pubClaim knowledge.ClaimView
	if pubClaimRec.Code != http.StatusOK || json.Unmarshal(pubClaimRec.Body.Bytes(), &pubClaim) != nil {
		t.Fatalf("admin POST public claim = %d: %s", pubClaimRec.Code, pubClaimRec.Body.String())
	}
	if rec := e.doReq(t, http.MethodPost, "/api/claims/"+pubClaim.ID+"/evidence", e.adminTok, knowledge.ClaimEvidenceCreateRequest{
		Kind: "attestation", Relation: "contradicts",
		SourceRef: json.RawMessage(`{"note":"` + isoSecretEvNote + `"}`), Confidentiality: "private",
	}); rec.Code != http.StatusOK {
		t.Fatalf("admin POST private evidence = %d: %s", rec.Code, rec.Body.String())
	}

	postLetter := func(title, body string, priv bool) {
		revRec := e.doReq(t, http.MethodGet, "/api/revision", e.adminTok, nil)
		var rev int64
		if revRec.Code != http.StatusOK || json.Unmarshal(revRec.Body.Bytes(), &rev) != nil {
			t.Fatalf("GET /api/revision = %d: %s", revRec.Code, revRec.Body.String())
		}
		if rec := e.doReq(t, http.MethodPost, "/api/action", e.adminTok, Command{
			Rev: rev, Action: "receive", Title: title, Body: body, Private: priv,
		}); rec.Code != http.StatusOK {
			t.Fatalf("POST /api/action(receive, private=%v) = %d: %s", priv, rec.Code, rec.Body.String())
		}
	}
	postLetter("Private Letter", "Contains "+isoSecretLetterKw, true)
	postLetter("Public Letter", "Contains "+isoPublicLetterKw, false)

	// Warm universal search DB cache with admin first on the current rev.
	e.assertSearchFinds(t, "admin", e.adminTok, isoSecretLetterKw, isoSecretZoneKw)
}

func (e *remotePrivateEnv) assertSearchFinds(t *testing.T, role, token string, keywords ...string) {
	t.Helper()
	for _, kw := range keywords {
		rec := e.doReq(t, http.MethodPost, "/api/search/universal", token, UniversalSearchRequest{Query: kw})
		var resp UniversalSearchResponse
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &resp) != nil || len(resp.Hits) == 0 {
			t.Fatalf("%s universal search(%s) = %d %s", role, kw, rec.Code, rec.Body.String())
		}
	}
}

func (e *remotePrivateEnv) assertMaintainerAccess(t *testing.T) {
	if rec := e.doReq(t, http.MethodGet, "/api/zones?zone=private", e.maintTok, nil); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), isoSecretZoneKw) {
		t.Fatalf("maintainer GET /api/zones?zone=private = %d: %s", rec.Code, rec.Body.String())
	}
	bRec := e.doReq(t, http.MethodGet, "/api/blobs/"+e.privBlobID, e.maintTok, nil)
	var b knowledge.BlobGetResponse
	if bRec.Code != http.StatusOK || json.Unmarshal(bRec.Body.Bytes(), &b) != nil {
		t.Fatalf("maintainer GET private blob = %d: %s", bRec.Code, bRec.Body.String())
	}
	if raw, err := base64.StdEncoding.DecodeString(b.DataBase64); err != nil || string(raw) != isoSecretBlobPayload {
		t.Fatalf("maintainer private blob payload = (%q, %v)", string(raw), err)
	}
	if rec := e.doReq(t, http.MethodGet, "/api/claims", e.maintTok, nil); rec.Code != http.StatusOK ||
		!strings.Contains(rec.Body.String(), isoSecretClaimStmt) || !strings.Contains(rec.Body.String(), isoSecretEvNote) {
		t.Fatalf("maintainer GET /api/claims missing private data: %d %s", rec.Code, rec.Body.String())
	}
	e.assertSearchFinds(t, "maintainer", e.maintTok, isoSecretLetterKw, isoSecretZoneKw)
	if rec := e.doReq(t, http.MethodPost, "/api/zones", e.maintTok, knowledge.ContextZoneUpsertRequest{
		Zone: ZonePrivate, EntityType: "note", EntityKey: "iso-maint-priv", Title: "Maintainer Private", Body: "Allowed",
	}); rec.Code != http.StatusOK {
		t.Fatalf("maintainer POST /api/zones(private) = %d: %s", rec.Code, rec.Body.String())
	}
}

func (e *remotePrivateEnv) assertNoPrivateRead(t *testing.T, role, token string) {
	if rec := e.doReq(t, http.MethodGet, "/api/zones?zone=private", token, nil); rec.Code != http.StatusForbidden {
		t.Errorf("%s GET /api/zones?zone=private = %d, want 403 body=%s", role, rec.Code, rec.Body.String())
	}
	listRec := e.doReq(t, http.MethodGet, "/api/zones", token, nil)
	if listRec.Code != http.StatusOK || !strings.Contains(listRec.Body.String(), isoPublicZoneKw) || strings.Contains(listRec.Body.String(), isoSecretZoneKw) {
		t.Errorf("%s GET /api/zones = %d body=%s", role, listRec.Code, listRec.Body.String())
	}
	if rec := e.doReq(t, http.MethodGet, "/api/blobs/"+e.privBlobID, token, nil); rec.Code != http.StatusForbidden {
		t.Errorf("%s GET private blob = %d, want 403 body=%s", role, rec.Code, rec.Body.String())
	}
	if rec := e.doReq(t, http.MethodGet, "/api/blobs/"+e.pubBlobID, token, nil); rec.Code != http.StatusOK {
		t.Errorf("%s GET public blob = %d, want 200 body=%s", role, rec.Code, rec.Body.String())
	}
	claimsRec := e.doReq(t, http.MethodGet, "/api/claims", token, nil)
	if claimsRec.Code != http.StatusOK ||
		!strings.Contains(claimsRec.Body.String(), isoPublicClaimStmt) ||
		strings.Contains(claimsRec.Body.String(), isoSecretClaimStmt) ||
		strings.Contains(claimsRec.Body.String(), isoSecretEvNote) {
		t.Errorf("%s GET /api/claims leaked private data or missed public claim: %d %s", role, claimsRec.Code, claimsRec.Body.String())
	}
}

func (e *remotePrivateEnv) assertUniversalSearchIsolation(t *testing.T, role, token string) {
	for _, secretKw := range []string{isoSecretLetterKw, isoSecretZoneKw} {
		rec := e.doReq(t, http.MethodPost, "/api/search/universal", token, UniversalSearchRequest{Query: secretKw})
		var resp UniversalSearchResponse
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &resp) != nil {
			t.Fatalf("%s universal search(%s) = %d: %s", role, secretKw, rec.Code, rec.Body.String())
		}
		if resp.Status != rag.StatusNoMatches || len(resp.Hits) != 0 || resp.Total != 0 {
			t.Errorf("%s universal search leaked private hits for %q: %+v", role, secretKw, resp)
		}
	}
	for _, common := range []struct {
		query   string
		wantPub string
		forbid  string
	}{
		{"Contains", isoPublicLetterKw, isoSecretLetterKw},
		{"Note", isoPublicZoneKw, isoSecretZoneKw},
	} {
		rec := e.doReq(t, http.MethodPost, "/api/search/universal", token, UniversalSearchRequest{Query: common.query})
		var resp UniversalSearchResponse
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &resp) != nil {
			t.Fatalf("%s universal search(%s) = %d: %s", role, common.query, rec.Code, rec.Body.String())
		}
		hitsJSON, _ := json.Marshal(resp.Hits)
		if !strings.Contains(string(hitsJSON), common.wantPub) {
			t.Errorf("%s universal search(%s) missed public item %q: %s", role, common.query, common.wantPub, hitsJSON)
		}
		if strings.Contains(string(hitsJSON), common.forbid) {
			t.Errorf("%s universal search(%s) leaked private item %q: %s", role, common.query, common.forbid, hitsJSON)
		}
	}
	e.assertSearchFinds(t, role, token, isoPublicLetterKw, isoPublicZoneKw)
}

func (e *remotePrivateEnv) assertMemberPrivateWritesBlocked(t *testing.T) {
	for _, z := range []string{ZonePrivate, ZoneConfirmed} {
		if rec := e.doReq(t, http.MethodPost, "/api/zones", e.memberTok, knowledge.ContextZoneUpsertRequest{
			Zone: z, EntityType: "note", EntityKey: "member-blocked-" + z, Title: "Blocked", Body: "Blocked",
		}); rec.Code != http.StatusForbidden {
			t.Errorf("member POST /api/zones(%s) = %d, want 403 body=%s", z, rec.Code, rec.Body.String())
		}
	}
	dupRec := e.doReq(t, http.MethodPost, "/api/blobs", e.memberTok, knowledge.BlobCreateRequest{
		Data: isoSecretBlobPayload, MediaType: "text/plain",
	})
	var dupOut knowledge.BlobCreateResponse
	if dupRec.Code != http.StatusOK || json.Unmarshal(dupRec.Body.Bytes(), &dupOut) != nil || dupOut.Deduplicated {
		t.Errorf("member POST /api/blobs leaked private dedup oracle: %d %s", dupRec.Code, dupRec.Body.String())
	}
	if rec := e.doReq(t, http.MethodPost, "/api/zones", e.memberTok, knowledge.ContextZoneUpsertRequest{
		Zone: ZoneDerived, EntityType: "note", EntityKey: "member-link-priv", Title: "Link", Body: "Link", BlobSHA256: e.privBlobID,
	}); rec.Code != http.StatusForbidden {
		t.Errorf("member POST /api/zones(derived, private blob) = %d, want 403 body=%s", rec.Code, rec.Body.String())
	}
}

func TestPrivateIsolationRemote(t *testing.T) {
	env := setupRemotePrivateEnv(t)

	t.Run("MaintainerCanReadAndWritePrivate", env.assertMaintainerAccess)
	for _, tc := range []struct{ name, token string }{
		{"viewer", env.viewerTok},
		{"member", env.memberTok},
		{"agent", env.agentTok},
	} {
		t.Run("NoPrivateRead_"+tc.name, func(t *testing.T) { env.assertNoPrivateRead(t, tc.name, tc.token) })
	}
	for _, tc := range []struct{ name, token string }{
		{"viewer", env.viewerTok},
		{"member", env.memberTok},
	} {
		t.Run("UniversalSearchCacheIsolation_"+tc.name, func(t *testing.T) { env.assertUniversalSearchIsolation(t, tc.name, tc.token) })
	}
	t.Run("AdminCacheSlotIntactAfterViewerQueries", func(t *testing.T) {
		env.assertSearchFinds(t, "admin", env.adminTok, isoSecretLetterKw, isoSecretZoneKw)
	})
	t.Run("MemberBlockedFromPrivateWritesAndOracles", env.assertMemberPrivateWritesBlocked)
}
