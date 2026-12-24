package knowledge

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"vernier/internal/desk/desktest"
	"vernier/internal/security"
)

const signalV1HTTPPath = "/api/signals"

func TestSignalV1HTTPAuthentication(t *testing.T) {
	verify := func(_ context.Context, bearer string) (SignalV1Scope, bool) {
		switch bearer {
		case "bound":
			return SignalV1Scope{"project-a", "tracker"}, true
		case "no-project":
			return SignalV1Scope{" ", "tracker"}, true
		case "no-connection":
			return SignalV1Scope{"project-a", ""}, true
		default:
			return SignalV1Scope{}, false
		}
	}
	handler := NewSignalV1Handler(nil, verify)
	for _, route := range []struct{ method, path string }{
		{"POST", signalV1HTTPPath},
		{"GET", signalV1HTTPPath},
		{"GET", signalV1HTTPPath + "/ticket%2F42/revisions"},
	} {
		for _, tc := range []struct {
			name, query string
			headers     []string
			want        int
		}{
			{"missing", "", nil, 401},
			{"wrong scheme", "", []string{"Basic bound"}, 401},
			{"unknown", "", []string{"Bearer unknown"}, 401},
			{"empty bearer", "", []string{"Bearer "}, 401},
			{"combined credentials", "", []string{"Bearer bound, Bearer bound"}, 401},
			{"multiple headers", "", []string{"Bearer bound", "Bearer bound"}, 401},
			{"unbound project", "", []string{"Bearer no-project"}, 401},
			{"unbound connection", "", []string{"Bearer no-connection"}, 401},
			{"query credential", "?token=bound", nil, 401},
			{"other project", "?project_id=project-b", []string{"Bearer bound"}, 403},
			{"other connection", "?connection_id=mail", []string{"Bearer bound"}, 403},
			{"empty scope", "?connection_id=", []string{"Bearer bound"}, 403},
			{"duplicate scope", "?project_id=project-a&project_id=project-a", []string{"Bearer bound"}, 403},
			{"malformed scope", "?connection_id=%zz", []string{"Bearer bound"}, 400},
			{"verified scope with unavailable storage", "?project_id=project-a&connection_id=tracker", []string{"bEaReR bound"}, 503},
		} {
			t.Run(route.method+route.path+"/"+tc.name, func(t *testing.T) {
				req := httptest.NewRequest(route.method, route.path+tc.query, strings.NewReader(signalV1ObserveJSON))
				for _, header := range tc.headers {
					req.Header.Add("Authorization", header)
				}
				rec := httptest.NewRecorder()
				handler.ServeHTTP(rec, req)
				assertSignalV1HTTPStatus(t, rec, tc.want)
				if tc.want == http.StatusUnauthorized && rec.Header().Get("WWW-Authenticate") != "Bearer" {
					t.Fatal("missing bearer challenge")
				}
			})
		}
	}
	req := httptest.NewRequest("GET", signalV1HTTPPath, nil)
	req.Header.Set("Authorization", "Bearer bound")
	rec := httptest.NewRecorder()
	NewSignalV1Handler(nil, nil).ServeHTTP(rec, req)
	assertSignalV1HTTPStatus(t, rec, http.StatusUnauthorized)
}

func TestSignalV1HTTP(t *testing.T) {
	var suite desktest.Suite
	t.Cleanup(suite.Close)
	_, pool := suite.Database(t, desktest.Project)
	store := NewSignalV1Store(pool)
	t.Run("protocol and history", func(t *testing.T) { testSignalV1HTTPProtocol(t, store) })
	t.Run("scope isolation", func(t *testing.T) { testSignalV1HTTPIsolation(t, store) })
}

func testSignalV1HTTPProtocol(t *testing.T, store *SignalV1Store) {
	connection := signalV1TestConnection()
	handler := newSignalV1HTTPTestHandler(t, store, map[string]Connection{"bound": connection})

	t.Run("strict JSON", func(t *testing.T) {
		for _, tc := range []struct{ name, body string }{
			{"unknown", strings.Replace(signalV1ObserveJSON, `"op":`, `"unexpected":true,"op":`, 1)},
			{"project override", strings.Replace(signalV1ObserveJSON, `"op":`, `"project_id":"other","op":`, 1)},
			{"connection override", strings.Replace(signalV1ObserveJSON, `"op":`, `"connection_id":"other","op":`, 1)},
			{"provenance override", strings.Replace(signalV1ObserveJSON, `"op":`, `"delivered_by":"assistant_relay","op":`, 1)},
			{"nested unknown", strings.Replace(signalV1ObserveJSON, `"label":`, `"unexpected":true,"label":`, 1)},
			{"wrong case", strings.Replace(signalV1ObserveJSON, `"revision":`, `"Revision":`, 1)},
			{"duplicate", strings.Replace(signalV1ObserveJSON, `"op":`, `"op":"observe","op":`, 1)},
			{"trailing object", signalV1ObserveJSON + " {}"},
			{"truncated JSON", signalV1ObserveJSON[:len(signalV1ObserveJSON)-1]},
		} {
			t.Run(tc.name, func(t *testing.T) {
				rec := requestSignalV1HTTP(handler, "POST", signalV1HTTPPath, "bound", tc.body)
				assertSignalV1HTTPReceipt(t, rec, 422, SignalV1InvalidRevision, "")
			})
		}
	})
	oversized := requestSignalV1HTTP(handler, "POST", signalV1HTTPPath, "bound", signalV1ObserveJSON+strings.Repeat(" ", signalV1MaxBody))
	assertSignalV1HTTPReceipt(t, oversized, 413, SignalV1InvalidRevision, "")
	empty := requestSignalV1HTTP(handler, "GET", signalV1HTTPPath, "bound", "")
	assertSignalV1HTTPStatus(t, empty, 200)
	if strings.TrimSpace(empty.Body.String()) != `{"signals":[]}` {
		t.Fatalf("unexpected empty list: %s", empty.Body)
	}

	first := signalV1TestObservation(t)
	first.Thread = "topic/1"
	second := first
	second.Revision, second.Replaces, second.Text = "a1", first.Revision, "Updated text"
	wrongThread := second
	wrongThread.Thread = "topic/2"
	withdraw := SignalV1{Schema: SignalV1Schema, Op: SignalV1Withdraw, Item: first.Item, Revision: "end", Replaces: second.Revision}
	late := second
	late.Revision, late.Replaces = "late", withdraw.Revision
	for _, tc := range []struct {
		name   string
		signal SignalV1
		code   int
		status SignalV1Status
		head   string
	}{
		{"out of order", second, 409, SignalV1RevisionConflict, ""},
		{"first accepted", first, 200, SignalV1Accepted, first.Revision},
		{"duplicate", first, 200, SignalV1Duplicate, first.Revision},
		{"key conflict", SignalV1{Schema: SignalV1Schema, Op: SignalV1Withdraw, Item: first.Item, Revision: first.Revision}, 409, SignalV1KeyConflict, first.Revision},
		{"thread conflict", wrongThread, 409, SignalV1ThreadConflict, first.Revision},
		{"update", second, 200, SignalV1Accepted, second.Revision},
		{"withdraw", withdraw, 200, SignalV1WithdrawalRecorded, withdraw.Revision},
		{"late update", late, 409, SignalV1Withdrawn, withdraw.Revision},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := requestSignalV1HTTP(handler, "POST", signalV1HTTPPath, "bound", string(signalV1TestBody(t, tc.signal)))
			assertSignalV1HTTPReceipt(t, rec, tc.code, tc.status, tc.head)
		})
	}
	heads := readSignalV1HTTPRevisions(t, handler, signalV1HTTPPath, "bound", "signals")
	if len(heads) != 1 || heads[0].Envelope != withdraw {
		t.Fatalf("heads = %+v, want the withdrawal tombstone", heads)
	}
	history := readSignalV1HTTPRevisions(t, handler, signalV1HistoryPath(first.Item), "bound", "revisions")
	if len(history) != 3 || history[0].Envelope != first || history[1].Envelope != second || history[2].Envelope != withdraw {
		t.Fatalf("unexpected revision history: %+v", history)
	}
	if history[0].SupersededAt == nil || history[1].InvalidatedAt == nil || history[2].ValidTo != nil {
		t.Fatalf("unexpected revision lifecycle: %+v", history)
	}
	for _, revision := range history {
		if revision.DeliveredBy != DeliveredByBoundConnection || revision.Integrity != security.TrustUntrustedExternal ||
			revision.Confidentiality != "private" || revision.RecordedAt.IsZero() || len(revision.ContentSHA256) != 64 {
			t.Fatalf("unexpected server provenance: %+v", revision)
		}
	}
}

func testSignalV1HTTPIsolation(t *testing.T, store *SignalV1Store) {
	base := signalV1TestConnection()
	base.Project = "isolation-project"
	otherProject, otherConnection := base, base
	otherProject.Project = "other-project"
	otherConnection.ID = "other-connection"
	bindings := map[string]Connection{"bound": base, "project": otherProject, "connection": otherConnection}
	handler := newSignalV1HTTPTestHandler(t, store, bindings)
	first := signalV1TestObservation(t)
	for _, token := range []string{"bound", "project", "connection"} {
		signal := first
		signal.Text = token
		rec := requestSignalV1HTTP(handler, "POST", signalV1HTTPPath, token, string(signalV1TestBody(t, signal)))
		assertSignalV1HTTPReceipt(t, rec, 200, SignalV1Accepted, signal.Revision)
	}
	exclusive := first
	exclusive.Item = "visible/only/in/base"
	rec := requestSignalV1HTTP(handler, "POST", signalV1HTTPPath, "bound", string(signalV1TestBody(t, exclusive)))
	assertSignalV1HTTPReceipt(t, rec, 200, SignalV1Accepted, exclusive.Revision)

	for _, token := range []string{"project", "connection"} {
		heads := readSignalV1HTTPRevisions(t, handler, signalV1HTTPPath, token, "signals")
		if len(heads) != 1 || heads[0].Envelope.Text != token {
			t.Fatalf("heads for %s = %+v, want its own head only", token, heads)
		}
		history := readSignalV1HTTPRevisions(t, handler, signalV1HistoryPath(first.Item), token, "revisions")
		if len(history) != 1 || history[0].Envelope.Text != token {
			t.Fatalf("history for %s = %+v, want its own revision only", token, history)
		}
		missing := requestSignalV1HTTP(handler, "GET", signalV1HistoryPath(exclusive.Item), token, "")
		assertSignalV1HTTPStatus(t, missing, 404)
	}

	for _, state := range []ConnectionState{ConnectionPaused, ConnectionRevoked} {
		base.State = state
		if err := store.PutConnection(t.Context(), base); err != nil {
			t.Fatal(err)
		}
		rec := requestSignalV1HTTP(handler, "POST", signalV1HTTPPath, "bound", signalV1ObserveJSON)
		assertSignalV1HTTPReceipt(t, rec, 403, SignalV1Paused, "")
		for _, path := range []string{signalV1HTTPPath, signalV1HistoryPath(first.Item)} {
			rec := requestSignalV1HTTP(handler, "GET", path, "bound", "")
			assertSignalV1HTTPReceipt(t, rec, 403, SignalV1Paused, "")
		}
	}
}

func newSignalV1HTTPTestHandler(t *testing.T, store *SignalV1Store, bindings map[string]Connection) http.Handler {
	t.Helper()
	for _, connection := range bindings {
		if err := store.PutConnection(t.Context(), connection); err != nil {
			t.Fatal(err)
		}
	}
	return NewSignalV1Handler(store, func(_ context.Context, bearer string) (SignalV1Scope, bool) {
		connection, ok := bindings[bearer]
		return SignalV1Scope{connection.Project, connection.ID}, ok
	})
}

func signalV1HistoryPath(item string) string {
	return signalV1HTTPPath + "/" + url.PathEscape(item) + "/revisions"
}

func requestSignalV1HTTP(handler http.Handler, method, path, token, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func assertSignalV1HTTPStatus(t *testing.T, rec *httptest.ResponseRecorder, want int) {
	t.Helper()
	if rec.Code != want {
		t.Fatalf("HTTP %d, want %d: %s", rec.Code, want, rec.Body)
	}
	if rec.Header().Get("Cache-Control") != "no-store" || !strings.HasPrefix(rec.Header().Get("Content-Type"), "application/") {
		t.Fatalf("unexpected API response headers: %v", rec.Header())
	}
}

func assertSignalV1HTTPReceipt(t *testing.T, rec *httptest.ResponseRecorder, code int, status SignalV1Status, head string) {
	t.Helper()
	assertSignalV1HTTPStatus(t, rec, code)
	got := make(map[string]string)
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"status": string(status)}
	if head != "" {
		want["head"] = head
	}
	if !maps.Equal(got, want) {
		t.Fatalf("receipt = %v, want status %q and head %q", got, status, head)
	}
}

func readSignalV1HTTPRevisions(t *testing.T, handler http.Handler, path, token, field string) []signalV1HTTPRevision {
	t.Helper()
	rec := requestSignalV1HTTP(handler, "GET", path, token, "")
	assertSignalV1HTTPStatus(t, rec, 200)
	var payload map[string][]signalV1HTTPRevision
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload) != 1 || payload[field] == nil {
		t.Fatalf("unexpected response: %s", rec.Body)
	}
	return payload[field]
}
