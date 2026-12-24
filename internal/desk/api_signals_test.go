package desk

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"vernier/internal/desk/auth"
	"vernier/internal/desk/knowledge"
)

type signalsHTTPFixture struct {
	handler     http.Handler
	identity    *auth.IdentityStore
	store       *knowledge.SignalV1Store
	project     string
	operator    string
	agent       string
	connector   string
	connectorID int64
}

const signalsTestOrigin = "https://desk.example.test"

func TestSignalsHTTPRouting(t *testing.T) {
	requireDeskPostgres(t)
	app := openSharedProjectApp(t, newTempDeskDir(t, "signals-http-"), initTestGitRepo(t), "main")
	var version int
	if err := app.db.QueryRow(t.Context(), "SELECT current_setting('server_version_num')::integer").Scan(&version); err != nil || version/10000 != 17 {
		t.Fatalf("PostgreSQL version = %d, error = %v, want PG17", version, err)
	}
	ConfigureServer(app, ServerConfig{Mode: ModeRemote, PublicOrigin: signalsTestOrigin})
	f := signalsHTTPFixture{
		handler: app.Handler("desk.example.test"), identity: credentials(app).IdentityStore(),
		store: knowledge.NewSignalV1Store(app.db), project: projectIDForIdentity(app),
	}
	f.operator = f.mint(t, auth.TokenPrefixPAT, []string{f.project}, "write").Token
	f.agent = f.mint(t, auth.TokenPrefixAgent, []string{f.project}, "write").Token
	connector := f.mint(t, auth.TokenPrefixConnector, []string{f.project}, signalConnectionScope+"tracker")
	f.connector, f.connectorID = connector.Token, connector.Record.ID

	for _, connection := range []knowledge.Connection{
		{Project: f.project, ID: "tracker", State: knowledge.ConnectionEnabled, Mode: knowledge.ConnectionWatch},
		{Project: f.project, ID: "support", State: knowledge.ConnectionEnabled, Mode: knowledge.ConnectionWatch},
		{Project: "other-project", ID: "tracker", State: knowledge.ConnectionEnabled, Mode: knowledge.ConnectionWatch},
	} {
		if err := f.store.PutConnection(t.Context(), connection); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("ACL and connector scope", f.testACL)
	t.Run("delivery and operator history", f.testLifecycle)
	t.Run("paused connection and revoked credential", f.testInactive)
}

func (f signalsHTTPFixture) testACL(t *testing.T) {
	wrongProject := f.mint(t, auth.TokenPrefixConnector, []string{"other-project"}, signalConnectionScope+"tracker").Token
	unbound := f.mint(t, auth.TokenPrefixConnector, []string{f.project}, "write").Token
	wildcard := f.mint(t, auth.TokenPrefixConnector, []string{"*"}, signalConnectionScope+"tracker").Token
	post, get := http.MethodPost, http.MethodGet
	history := signalsPath + "/milestones%2Flaunch/revisions?connection_id=tracker"
	for _, tc := range []struct {
		name, method, path, token string
		status                    int
	}{
		{"anonymous delivery", post, signalsPath, "", http.StatusUnauthorized},
		{"anonymous list", get, signalsPath, "", http.StatusUnauthorized},
		{"anonymous history", get, history, "", http.StatusUnauthorized},
		{"operator delivery", post, signalsPath, f.operator, http.StatusForbidden},
		{"agent delivery", post, signalsPath, f.agent, http.StatusForbidden},
		{"agent list", get, signalsPath, f.agent, http.StatusForbidden},
		{"agent history", get, history, f.agent, http.StatusForbidden},
		{"connector list", get, signalsPath, f.connector, http.StatusUnauthorized},
		{"connector history", get, history, f.connector, http.StatusUnauthorized},
		{"unbound connector delivery", post, signalsPath, unbound, http.StatusUnauthorized},
		{"unbound connector list", get, signalsPath, unbound, http.StatusForbidden},
		{"other project credential", post, signalsPath, wrongProject, http.StatusUnauthorized},
		{"wildcard project credential", post, signalsPath, wildcard, http.StatusUnauthorized},
		{"other project query", post, signalsPath + "?project_id=other-project", f.connector, http.StatusForbidden},
		{"other connection query", post, signalsPath + "?connection_id=support", f.connector, http.StatusForbidden},
		{"connector on legacy ingest", post, "/api/ingest", f.connector, http.StatusUnauthorized},
		{"operator on unregistered route", get, signalsPath + "/tracker/launch/revisions", f.operator, http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := f.request(t, tc.method, tc.path, tc.token, "", tc.status)
			if tc.status == http.StatusUnauthorized && !strings.HasPrefix(rec.Header().Get("WWW-Authenticate"), "Bearer") {
				t.Fatal("401 response missing Bearer challenge")
			}
		})
	}
}

func (f signalsHTTPFixture) testLifecycle(t *testing.T) {
	const item = "milestones/launch ?"
	first := signalHTTPEnvelope(t, item, "v1", "")
	second := signalHTTPEnvelope(t, item, "v2", "v1")
	other := f.mint(t, auth.TokenPrefixConnector, []string{f.project}, signalConnectionScope+"support").Token
	f.deliver(t, f.connector, first, http.StatusOK, knowledge.SignalV1Accepted, "v1")
	f.deliver(t, f.connector, first, http.StatusOK, knowledge.SignalV1Duplicate, "v1")
	f.deliver(t, other, first, http.StatusOK, knowledge.SignalV1Accepted, "v1")
	if _, err := f.store.Receive(t.Context(), "other-project", "tracker", knowledge.DeliveredByBoundConnection, []byte(first)); err != nil {
		t.Fatal(err)
	}
	key := knowledge.SignalV1ItemKey{Project: f.project, Connection: "tracker", Item: item}
	if err := f.store.AddBasisLink(t.Context(), key, "v1", "task", "dependent-task"); err != nil {
		t.Fatal(err)
	}
	f.deliver(t, f.connector, second, http.StatusOK, knowledge.SignalV1Accepted, "v2")
	f.deliver(t, f.connector, signalHTTPEnvelope(t, item, "stale", "v1"), http.StatusConflict, knowledge.SignalV1RevisionConflict, "v2")

	path := "/p/" + f.project + signalsPath
	list := f.read(t, path, "signals")
	if len(list) != 2 || list[0].ConnectionID != "support" || list[0].Envelope.Revision != "v1" ||
		list[1].ConnectionID != "tracker" || list[1].Envelope.Revision != "v2" || !list[1].StaleInput ||
		list[1].DeliveredBy != knowledge.DeliveredByBoundConnection || list[1].Integrity != "untrusted_external" ||
		list[1].Confidentiality != "private" || list[1].ContentSHA256 == "" {
		t.Fatalf("unexpected project heads: %+v", list)
	}
	withdrawal := `{"schema":"signal.v1","op":"withdraw","item":"milestones/launch ?","revision":"v3","replaces":"v2"}`
	f.deliver(t, f.connector, withdrawal, http.StatusOK, knowledge.SignalV1WithdrawalRecorded, "v3")
	f.deliver(t, f.connector, signalHTTPEnvelope(t, item, "v4", "v3"), http.StatusConflict, knowledge.SignalV1Withdrawn, "v3")

	history := path + "/" + url.PathEscape(item) + "/revisions"
	revisions := f.read(t, history+"?connection_id=tracker", "revisions")
	if len(revisions) != 3 || revisions[0].Envelope.Revision != "v1" || revisions[0].SupersededAt == nil || !revisions[0].StaleInput ||
		revisions[1].Envelope.Revision != "v2" || revisions[1].InvalidatedAt == nil ||
		revisions[2].Envelope.Revision != "v3" || revisions[2].Envelope.Op != knowledge.SignalV1Withdraw || revisions[2].ValidTo != nil {
		t.Fatalf("unexpected tracker history: %+v", revisions)
	}
	if revisions := f.read(t, history+"?connection_id=support", "revisions"); len(revisions) != 1 || revisions[0].Envelope.Revision != "v1" {
		t.Fatalf("unexpected support history: %+v", revisions)
	}
	f.request(t, http.MethodGet, history+"?connection_id=unknown", f.operator, "", http.StatusNotFound)
	f.request(t, http.MethodGet, history, f.operator, "", http.StatusBadRequest)
	f.request(t, http.MethodGet, path+"?project_id=other-project", f.operator, "", http.StatusForbidden)
}

func (f signalsHTTPFixture) testInactive(t *testing.T) {
	if err := f.store.PutConnection(t.Context(), knowledge.Connection{
		Project: f.project, ID: "tracker", State: knowledge.ConnectionPaused, Mode: knowledge.ConnectionWatch,
	}); err != nil {
		t.Fatal(err)
	}
	body := signalHTTPEnvelope(t, "another-item", "v1", "")
	f.deliver(t, f.connector, body, http.StatusForbidden, knowledge.SignalV1Paused, "")
	if err := f.identity.RevokeAPIToken(t.Context(), "local", f.connectorID); err != nil {
		t.Fatal(err)
	}
	f.request(t, http.MethodPost, signalsPath, f.connector, body, http.StatusUnauthorized)
}

func (f signalsHTTPFixture) mint(t *testing.T, prefix string, projects []string, scope string) auth.CreatedAPIToken {
	t.Helper()
	token, err := f.identity.CreateAPIToken(t.Context(), auth.CreateAPITokenInput{
		ActorID: "local", Prefix: prefix, ProjectIDs: projects, Scopes: []string{scope},
	})
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func (f signalsHTTPFixture) request(t *testing.T, method, path, token, body string, status int) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, signalsTestOrigin+path, strings.NewReader(body))
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("Origin", signalsTestOrigin)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	if rec.Code != status {
		t.Fatalf("%s %s = %d, want %d, body %s", method, path, rec.Code, status, rec.Body.String())
	}
	return rec
}

func (f signalsHTTPFixture) deliver(t *testing.T, token, body string, status int, result knowledge.SignalV1Status, head string) {
	t.Helper()
	rec := f.request(t, http.MethodPost, signalsPath, token, body, status)
	var receipt knowledge.SignalV1Receipt
	if err := json.Unmarshal(rec.Body.Bytes(), &receipt); err != nil || receipt.Status != result || receipt.Head != head {
		t.Fatalf("delivery receipt = %s, error = %v, want status %q and head %q", rec.Body.String(), err, result, head)
	}
}

func (f signalsHTTPFixture) read(t *testing.T, path, field string) []deskSignalRevision {
	t.Helper()
	rec := f.request(t, http.MethodGet, path, f.operator, "", http.StatusOK)
	var response map[string][]deskSignalRevision
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil || response[field] == nil {
		t.Fatalf("invalid %s response: %s (%v)", field, rec.Body.String(), err)
	}
	return response[field]
}

func signalHTTPEnvelope(t *testing.T, item, revision, replaces string) string {
	t.Helper()
	body, err := json.Marshal(knowledge.SignalV1{
		Schema: knowledge.SignalV1Schema, Op: knowledge.SignalV1Observe,
		Item: item, Revision: revision, Replaces: replaces, Title: "Launch update",
		Text: "The launch notes are ready.", Author: knowledge.SignalV1Author{Label: "Alice", Kind: "human"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}
