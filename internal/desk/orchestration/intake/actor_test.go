package intake_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"vernier/internal/desk/knowledge"
)

func TestAgentActorForbiddenOnHumanDecisionsAndMerge(t *testing.T) {
	requireDeskPostgres(t)
	dir, err := os.MkdirTemp("/tmp", "ctx-actor-")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	app, err := Open(t.Context(), dir, "", "main")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer app.Close()
	app.project = "test-actor-project"

	const host = "127.0.0.1:8791"
	handler := app.Handler(host)

	postJSON := func(path, actor, bearer string, body map[string]any, sameOrigin bool) *httptest.ResponseRecorder {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		req := httptest.NewRequest(http.MethodPost, "http://"+host+path, bytes.NewReader(raw))
		req.Host = host
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-VRN-Desk", "1")
		req.Header.Set("Origin", "http://"+host)
		if sameOrigin {
			req.Header.Set("Sec-Fetch-Site", "same-origin")
		}
		if actor != "" {
			req.Header.Set("X-VRN-Actor", actor)
		}
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	// 1. Every human-only /api/action command MUST return 403 problem+json for agent, unknown, and spoofed operator header.
	forbiddenActions := []string{
		"approve",
		"return",
		"decide",
		"decide_critical",
		"answer",
		"take",
		"link",
		"dismiss",
		"endorse_run",
		"verify",
		"request_sync",
		"close_task",
		"create",
		"note",
		"unknown_future_human_action",
	}
	for _, action := range forbiddenActions {
		for _, actor := range []string{"agent", "Agent", " agent ", "", "operator", "developer"} {
			rec := postJSON("/api/action", actor, "", map[string]any{
				"action": action,
				"rev":    1,
			}, false)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("action=%q actor=%q: expected 403, got %d body=%s", action, actor, rec.Code, rec.Body.String())
			}
			if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "application/problem+json") {
				t.Fatalf("action=%q actor=%q: expected application/problem+json, got %q", action, actor, ct)
			}
		}
	}

	// 2. POST /api/git/merge MUST return 403 problem+json for agent or unauthenticated caller even with same-origin headers.
	for _, actor := range []string{"agent", "", "operator"} {
		mergeRec := postJSON("/api/git/merge", actor, "", map[string]any{
			"rev":        1,
			"repo":       "main",
			"source":     "feat/demo",
			"target":     "main",
			"sha":        strings.Repeat("a", 40),
			"targetHead": strings.Repeat("b", 40),
			"confirm_l4": true,
		}, true)
		if mergeRec.Code != http.StatusForbidden {
			t.Fatalf("/api/git/merge actor=%q: expected 403, got %d body=%s", actor, mergeRec.Code, mergeRec.Body.String())
		}
		if ct := mergeRec.Header().Get("Content-Type"); !strings.Contains(ct, "application/problem+json") {
			t.Fatalf("/api/git/merge actor=%q: expected application/problem+json, got %q", actor, ct)
		}
	}

	// 3. Allowed agent action (receive proposal) MUST succeed with X-VRN-Actor: agent.
	assertProposalCanBeAcceptedByOperator(t, host, handler, postJSON, app)
}

func assertProposalCanBeAcceptedByOperator(t *testing.T, host string, handler http.Handler, postJSON func(path string, actor string, bearer string, body map[string]any, sameOrigin bool) *httptest.ResponseRecorder, app *App) {
	t.Helper()
	revReq := httptest.NewRequest(http.MethodGet, "http://"+host+"/api/revision", nil)
	revReq.Host = host
	revReq.Header.Set("X-VRN-Desk", "1")
	revReq.Header.Set("X-VRN-Actor", "agent")
	revRec := httptest.NewRecorder()
	handler.ServeHTTP(revRec, revReq)
	if revRec.Code != http.StatusOK {
		t.Fatalf("/api/revision: got %d", revRec.Code)
	}
	var rev int64
	if err := json.NewDecoder(revRec.Body).Decode(&rev); err != nil {
		t.Fatalf("decode rev: %v", err)
	}

	propRec := postJSON("/api/action", "agent", "", map[string]any{
		"action": "receive",
		"rev":    rev,
		"sender": "Агент",
		"title":  "Предложение от агента",
		"body":   "Проверка разрешённой команды для X-VRN-Actor: agent.",
	}, false)
	if propRec.Code != http.StatusOK {
		t.Fatalf("agent receive proposal: expected 200, got %d body=%s", propRec.Code, propRec.Body.String())
	}
	var propOut struct {
		Letter int64 `json:"letter"`
	}
	if err := json.NewDecoder(propRec.Body).Decode(&propOut); err != nil || propOut.Letter == 0 {
		t.Fatalf("decode proposal output: err=%v out=%+v", err, propOut)
	}

	// 4. Verified operator (with operator.token) MUST still be able to accept the proposal.
	takeRec := postJSON("/api/action", "", app.OperatorToken(), map[string]any{
		"action": "take",
		"rev":    rev + 1,
		"id":     propOut.Letter,
	}, false)
	if takeRec.Code != http.StatusOK {
		t.Fatalf("developer take proposal: expected 200, got %d body=%s", takeRec.Code, takeRec.Body.String())
	}
}

func TestAgentActorForbiddenOnZonesAndSyncSnapshot(t *testing.T) {
	requireDeskPostgres(t)
	dir, err := os.MkdirTemp("/tmp", "ctx-actor-zones-")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	app, err := Open(t.Context(), dir, "", "main")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer app.Close()
	app.project = "test-actor-zones"

	const host = "127.0.0.1:8791"
	handler := app.Handler(host)

	doReq := func(method, path, actor string, body map[string]any) *httptest.ResponseRecorder {
		t.Helper()
		var buf bytes.Buffer
		if body != nil {
			if err := json.NewEncoder(&buf).Encode(body); err != nil {
				t.Fatalf("marshal: %v", err)
			}
		}
		req := httptest.NewRequest(method, "http://"+host+path, &buf)
		req.Host = host
		req.Header.Set("X-VRN-Desk", "1")
		req.Header.Set("Origin", "http://"+host)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if actor == "operator" {
			req.Header.Set("Authorization", "Bearer "+app.OperatorToken())
		} else if actor != "" {
			req.Header.Set("X-VRN-Actor", actor)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	// Operator seeds confirmed, private, and derived zone records.
	assertAgentCannotAccessPrivateZones(t, doReq)

	// 5. Agent CAN write to derived zone and read confirmed/derived zones explicitly.
	derivedWrite := doReq(http.MethodPost, "/api/zones", "agent", map[string]any{
		"zone":        "derived",
		"entity_type": "summary",
		"entity_key":  "agent-derived-note",
		"title":       "Черновик агента",
		"body":        "Производный индекс",
	})
	if derivedWrite.Code != http.StatusOK {
		t.Fatalf("POST /api/zones derived actor=agent: expected 200, got %d body=%s", derivedWrite.Code, derivedWrite.Body.String())
	}
	confRead := doReq(http.MethodGet, "/api/zones?zone=confirmed", "agent", nil)
	if confRead.Code != http.StatusOK || !strings.Contains(confRead.Body.String(), "CONFIRMED_VISIBLE_TO_AGENT") {
		t.Fatalf("GET /api/zones?zone=confirmed actor=agent: got %d body=%s", confRead.Code, confRead.Body.String())
	}

	// 6. Verified operator CAN read private zone and export sync snapshot.
	opPriv := doReq(http.MethodGet, "/api/zones?zone=private", "operator", nil)
	if opPriv.Code != http.StatusOK || !strings.Contains(opPriv.Body.String(), "PRIVATE_SECRET_DO_NOT_LEAK") {
		t.Fatalf("operator GET /api/zones?zone=private: got %d body=%s", opPriv.Code, opPriv.Body.String())
	}
	opAll := doReq(http.MethodGet, "/api/zones", "operator", nil)
	if opAll.Code != http.StatusOK || !strings.Contains(opAll.Body.String(), "PRIVATE_SECRET_DO_NOT_LEAK") {
		t.Fatalf("operator GET /api/zones: got %d body=%s", opAll.Code, opAll.Body.String())
	}
	opSnap := doReq(http.MethodGet, "/api/sync/snapshot", "operator", nil)
	if opSnap.Code != http.StatusOK {
		t.Fatalf("operator GET /api/sync/snapshot: got %d body=%s", opSnap.Code, opSnap.Body.String())
	}
}

func assertAgentCannotAccessPrivateZones(t *testing.T, doReq func(method string, path string, actor string, body map[string]any) *httptest.ResponseRecorder) {
	t.Helper()
	for _, item := range []map[string]any{
		{
			"zone":        "confirmed",
			"entity_type": "spec",
			"entity_key":  "actor-confirmed",
			"title":       "Подтверждённый факт",
			"body":        "CONFIRMED_VISIBLE_TO_AGENT",
		},
		{
			"zone":        "private",
			"entity_type": "mail",
			"entity_key":  "actor-private",
			"title":       "Личная запись",
			"body":        "PRIVATE_SECRET_DO_NOT_LEAK",
		},
		{
			"zone":        "derived",
			"entity_type": "summary",
			"entity_key":  "actor-derived",
			"title":       "Производная сводка",
			"body":        "DERIVED_VISIBLE_TO_AGENT",
		},
	} {
		rec := doReq(http.MethodPost, "/api/zones", "operator", item)
		if rec.Code != http.StatusOK {
			t.Fatalf("operator seed %v: got %d body=%s", item["zone"], rec.Code, rec.Body.String())
		}
	}

	for _, actor := range []string{"agent", "Agent", " agent "} {
		// 1. GET /api/zones?zone=private MUST return 403 problem+json and never leak private body.
		privRec := doReq(http.MethodGet, "/api/zones?zone=private", actor, nil)
		if privRec.Code != http.StatusForbidden {
			t.Fatalf("GET /api/zones?zone=private actor=%q: expected 403, got %d body=%s", actor, privRec.Code, privRec.Body.String())
		}
		if ct := privRec.Header().Get("Content-Type"); !strings.Contains(ct, "application/problem+json") {
			t.Fatalf("GET /api/zones?zone=private actor=%q: expected problem+json, got %q", actor, ct)
		}
		if strings.Contains(privRec.Body.String(), "PRIVATE_SECRET_DO_NOT_LEAK") {
			t.Fatalf("GET /api/zones?zone=private leaked private record: %s", privRec.Body.String())
		}

		// 2. Unfiltered GET /api/zones MUST exclude private records for agent and return only confirmed & derived.
		listRec := doReq(http.MethodGet, "/api/zones", actor, nil)
		if listRec.Code != http.StatusOK {
			t.Fatalf("GET /api/zones actor=%q: expected 200, got %d body=%s", actor, listRec.Code, listRec.Body.String())
		}
		if strings.Contains(listRec.Body.String(), "PRIVATE_SECRET_DO_NOT_LEAK") {
			t.Fatalf("GET /api/zones actor=%q leaked private record: %s", actor, listRec.Body.String())
		}
		var listResp knowledge.ContextZonesListResponse
		if err := json.Unmarshal(listRec.Body.Bytes(), &listResp); err != nil {
			t.Fatalf("decode zones list: %v", err)
		}
		if len(listResp.Records) != 2 {
			t.Fatalf("GET /api/zones actor=%q: expected 2 non-private records, got %d (%+v)", actor, len(listResp.Records), listResp.Records)
		}
		for _, rec := range listResp.Records {
			if rec.Zone == ZonePrivate {
				t.Fatalf("GET /api/zones actor=%q returned private record: %+v", actor, rec)
			}
		}

		// 3. POST /api/zones with zone=confirmed MUST return 403 problem+json for agent.
		confirmRec := doReq(http.MethodPost, "/api/zones", actor, map[string]any{
			"zone":        "confirmed",
			"entity_type": "spec",
			"entity_key":  "agent-cannot-confirm",
			"title":       "Попытка агента",
			"body":        "Агент не должен подтверждать знания",
		})
		if confirmRec.Code != http.StatusForbidden {
			t.Fatalf("POST /api/zones confirmed actor=%q: expected 403, got %d body=%s", actor, confirmRec.Code, confirmRec.Body.String())
		}
		if ct := confirmRec.Header().Get("Content-Type"); !strings.Contains(ct, "application/problem+json") {
			t.Fatalf("POST /api/zones confirmed actor=%q: expected problem+json, got %q", actor, ct)
		}

		// 4. GET /api/sync/snapshot MUST return 403 problem+json for agent.
		snapRec := doReq(http.MethodGet, "/api/sync/snapshot", actor, nil)
		if snapRec.Code != http.StatusForbidden {
			t.Fatalf("GET /api/sync/snapshot actor=%q: expected 403, got %d body=%s", actor, snapRec.Code, snapRec.Body.String())
		}
		if ct := snapRec.Header().Get("Content-Type"); !strings.Contains(ct, "application/problem+json") {
			t.Fatalf("GET /api/sync/snapshot actor=%q: expected problem+json, got %q", actor, ct)
		}
	}
}
