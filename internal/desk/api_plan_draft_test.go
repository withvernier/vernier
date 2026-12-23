package desk

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/routes"
)

func newPlanDraftTestHandler(t *testing.T) (*App, http.Handler) {
	t.Helper()
	app := &App{project: "project"}
	t.Cleanup(app.Close)
	return app, app.Handler(testHost)
}

func postPlanDraftRaw(h http.Handler, rawBody string, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, origin+"/api/plan-draft/parse", strings.NewReader(rawBody))
	req.Host = testHost
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func postPlanDraftAsOperator(t *testing.T, app *App, h http.Handler, payload PlanDraftParseRequest) (*httptest.ResponseRecorder, PlanDraftParseResponse) {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	rec := postPlanDraftRaw(h, string(raw), map[string]string{
		"Authorization": "Bearer " + app.OperatorToken(),
		"Origin":        origin,
	})
	var resp PlanDraftParseResponse
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal PlanDraftParseResponse: %v (body=%s)", err, rec.Body.String())
		}
	}
	return rec, resp
}

func TestPlanDraftParseAPIValidBlocks(t *testing.T) {
	app, h := newPlanDraftTestHandler(t)

	t.Run("array format", func(t *testing.T) {
		body := "Введение\n\n```vrn-plan\n[\n  {\n    \"Text\": \"Добавить серверный парсер\",\n    \"Paths\": [\"internal/desk/api_plan_draft.go\"],\n    \"Depends\": [\"R0\"],\n    \"required_checks\": [\"go test -race ./internal/desk/...\"]\n  }\n]\n```\n"
		rec, resp := postPlanDraftAsOperator(t, app, h, PlanDraftParseRequest{Body: body})
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
		}
		if !resp.Found || !resp.Valid || resp.Error != "" {
			t.Fatalf("unexpected parse flags: %+v", resp)
		}
		if resp.TrustedProvenance {
			t.Fatalf("expected trusted_provenance=false without provenance, got true")
		}
		if len(resp.Rows) != 1 {
			t.Fatalf("len(rows) = %d, want 1", len(resp.Rows))
		}
		row := resp.Rows[0]
		if row.Text != "Добавить серверный парсер" {
			t.Fatalf("row.Text = %q", row.Text)
		}
		if len(row.Paths) != 1 || row.Paths[0] != "internal/desk/api_plan_draft.go" {
			t.Fatalf("row.Paths = %+v", row.Paths)
		}
		if len(row.Depends) != 1 || row.Depends[0] != "R0" {
			t.Fatalf("row.Depends = %+v", row.Depends)
		}
		if len(row.RequiredChecks) != 1 || row.RequiredChecks[0] != "go test -race ./internal/desk/..." {
			t.Fatalf("row.RequiredChecks = %+v", row.RequiredChecks)
		}
		var rawMap map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &rawMap); err != nil {
			t.Fatalf("unmarshal raw map: %v", err)
		}
		if _, hasErr := rawMap["error"]; hasErr {
			t.Fatalf("valid response must omit error field, got %s", rec.Body.String())
		}
	})

	t.Run("wrapped rows object with CRLF", func(t *testing.T) {
		body := "Описание\r\n```vrn-plan\r\n{\"rows\":[{\"Text\":\"Часть 1\",\"Paths\":[\"a.go\"]},{\"Text\":\"Часть 2\",\"Paths\":[\"b.go\"]}]}\r\n```\r\n"
		rec, resp := postPlanDraftAsOperator(t, app, h, PlanDraftParseRequest{Body: body})
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
		}
		if !resp.Found || !resp.Valid || resp.Error != "" {
			t.Fatalf("unexpected parse response: %+v", resp)
		}
		if len(resp.Rows) != 2 || resp.Rows[0].Text != "Часть 1" || resp.Rows[1].Text != "Часть 2" {
			t.Fatalf("unexpected rows: %+v", resp.Rows)
		}
	})
}

func TestPlanDraftParseAPIMissingAndNestedBlocks(t *testing.T) {
	app, h := newPlanDraftTestHandler(t)

	cases := []struct {
		name string
		body string
	}{
		{
			name: "plain prose without block",
			body: "Обычный текст письма без блока плана.",
		},
		{
			name: "empty body",
			body: "",
		},
		{
			name: "vrn-plan example inside four-backtick markdown fence",
			body: "Пример:\n````markdown\n```vrn-plan\n[{\"Text\":\"Пример из документации\"}]\n```\n````\n",
		},
		{
			name: "vrn-plan example inside tilde outer fence",
			body: "~~~text\n```vrn-plan\n[{\"Text\":\"Пример в тильдах\"}]\n```\n~~~\n",
		},
		{
			name: "four-backtick vrn-plan fence is not a top-level three-backtick draft",
			body: "````vrn-plan\n[{\"Text\":\"Пример\"}]\n````\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec, resp := postPlanDraftAsOperator(t, app, h, PlanDraftParseRequest{Body: tc.body})
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
			}
			if resp.Found || resp.Valid || resp.Error != "" || len(resp.Rows) != 0 {
				t.Fatalf("got %+v, want found=false valid=false error='' rows=nil", resp)
			}
			var rawMap map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &rawMap); err != nil {
				t.Fatalf("unmarshal raw map: %v", err)
			}
			if _, hasRows := rawMap["rows"]; hasRows {
				t.Fatalf("missing-block response must omit rows, got %s", rec.Body.String())
			}
			if _, hasErr := rawMap["error"]; hasErr {
				t.Fatalf("missing-block response must omit error, got %s", rec.Body.String())
			}
		})
	}

	t.Run("nested example skipped before real top-level vrn-plan", func(t *testing.T) {
		body := "````markdown\n```vrn-plan\n[{\"Text\":\"Игнорировать\"}]\n```\n````\n\n```vrn-plan\n[{\"Text\":\"Настоящий шаг\",\"Paths\":[\"internal/desk/api_plan_draft.go\"]}]\n```"
		rec, resp := postPlanDraftAsOperator(t, app, h, PlanDraftParseRequest{Body: body})
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
		}
		if !resp.Found || !resp.Valid || len(resp.Rows) != 1 || resp.Rows[0].Text != "Настоящий шаг" {
			t.Fatalf("unexpected response: %+v", resp)
		}
	})
}

func TestPlanDraftParseAPIEmptyAndInvalidBlocks(t *testing.T) {
	app, h := newPlanDraftTestHandler(t)

	cases := []struct {
		name    string
		body    string
		wantErr string
	}{
		{
			name:    "empty vrn-plan fence",
			body:    "Текст\n```vrn-plan\n   \n```",
			wantErr: "Блок vrn-plan пуст",
		},
		{
			name:    "malformed JSON",
			body:    "Текст\n```vrn-plan\n{not valid json}\n```",
			wantErr: "Некорректный JSON черновика плана в блоке vrn-plan",
		},
		{
			name:    "empty array",
			body:    "```vrn-plan\n[]\n```",
			wantErr: "Некорректный JSON черновика плана в блоке vrn-plan",
		},
		{
			name:    "empty wrapped rows",
			body:    "```vrn-plan\n{\"rows\": []}\n```",
			wantErr: "Некорректный JSON черновика плана в блоке vrn-plan",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec, resp := postPlanDraftAsOperator(t, app, h, PlanDraftParseRequest{Body: tc.body})
			if rec.Code != http.StatusOK {
				t.Fatalf("invalid vrn-plan must return HTTP 200 with structured error, got %d (body=%s)", rec.Code, rec.Body.String())
			}
			if !resp.Found || resp.Valid || len(resp.Rows) != 0 {
				t.Fatalf("got %+v, want found=true valid=false rows=nil", resp)
			}
			if resp.Error != tc.wantErr {
				t.Fatalf("error = %q, want %q", resp.Error, tc.wantErr)
			}
		})
	}
}

func TestPlanDraftParseAPIProvenanceTrust(t *testing.T) {
	app, h := newPlanDraftTestHandler(t)
	validBody := "```vrn-plan\n[{\"Text\":\"Проверить доверие\"}]\n```"
	prov := func(ch, sender, integrity, conf string) *PlanDraftProvenanceInput {
		return &PlanDraftProvenanceInput{
			Channel: ch, SenderKind: sender, Integrity: integrity, Confidentiality: conf,
		}
	}

	cases := []struct {
		name        string
		req         PlanDraftParseRequest
		wantTrusted bool
	}{
		{"trusted local human", PlanDraftParseRequest{Body: validBody, Provenance: prov("local", "human", "trusted", "public")}, true},
		{"trusted system agent", PlanDraftParseRequest{Body: validBody, Provenance: prov("system", "agent", "trusted", "internal")}, true},
		{"missing provenance", PlanDraftParseRequest{Body: validBody}, false},
		{"imported letter rejected", PlanDraftParseRequest{Body: validBody, Imported: true, Provenance: prov("local", "human", "trusted", "public")}, false},
		{"private flag rejected", PlanDraftParseRequest{Body: validBody, Private: true, Provenance: prov("local", "human", "trusted", "public")}, false},
		{"untrusted integrity rejected", PlanDraftParseRequest{Body: validBody, Provenance: prov("local", "human", "untrusted", "public")}, false},
		{"private confidentiality rejected", PlanDraftParseRequest{Body: validBody, Provenance: prov("local", "human", "trusted", "private")}, false},
		{"external channel rejected", PlanDraftParseRequest{Body: validBody, Provenance: prov("email", "human", "trusted", "public")}, false},
		{"external_ai sender rejected", PlanDraftParseRequest{Body: validBody, Provenance: prov("local", "external_ai", "trusted", "public")}, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec, resp := postPlanDraftAsOperator(t, app, h, tc.req)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
			}
			if !resp.Found || !resp.Valid {
				t.Fatalf("expected valid block, got %+v", resp)
			}
			if resp.TrustedProvenance != tc.wantTrusted {
				t.Fatalf("trusted_provenance = %v, want %v", resp.TrustedProvenance, tc.wantTrusted)
			}
		})
	}
}

func TestPlanDraftParseAPIACLRegistry(t *testing.T) {
	reg := routes.DefaultACLRegistry()
	for _, role := range []deskkit.PrincipalRole{
		deskkit.RoleOperator,
		deskkit.RoleAgent,
		deskkit.RoleConnector,
		deskkit.RoleUnknown,
	} {
		allowed, matched := reg.Authorize(role, http.MethodPost, "/api/plan-draft/parse")
		wantAllowed := role == deskkit.RoleOperator || role == deskkit.RoleAgent
		if !matched || allowed != wantAllowed {
			t.Fatalf("POST /api/plan-draft/parse role=%s: matched=%v allowed=%v, want matched=true allowed=%v",
				role, matched, allowed, wantAllowed)
		}
		if reg.CanAccess(role, http.MethodGet, "/api/plan-draft/parse") ||
			reg.CanAccess(role, http.MethodPut, "/api/plan-draft/parse") ||
			reg.CanAccess(role, http.MethodDelete, "/api/plan-draft/parse") {
			t.Fatalf("non-POST /api/plan-draft/parse must be denied for role=%s", role)
		}
	}
	// Read-only parsing must remain accessible to authenticated viewer operators in remote mode.
	viewer := deskkit.Principal{Role: deskkit.RoleOperator, ActorID: "usr:viewer", ProjectRole: deskkit.ProjectRoleViewer}
	if !reg.CanAccessPrincipal(viewer, http.MethodPost, "/api/plan-draft/parse", true) {
		t.Fatal("remote viewer operator must be allowed POST /api/plan-draft/parse")
	}
}

func TestPlanDraftParseAPIACLLocalMode(t *testing.T) {
	app, h := newPlanDraftTestHandler(t)
	payload := `{"body":"` + "```vrn-plan\\n[{\\\"Text\\\":\\\"ACL check\\\"}]\\n```" + `"}`

	anonRec := postPlanDraftRaw(h, payload, map[string]string{
		"X-VRN-Desk": "1",
		"Origin":     origin,
	})
	if anonRec.Code != http.StatusForbidden {
		t.Fatalf("local anonymous POST /api/plan-draft/parse = %d, want 403 (body=%s)", anonRec.Code, anonRec.Body.String())
	}

	req := httptest.NewRequest(http.MethodPost, origin+"/api/plan-draft/parse", bytes.NewBufferString(payload))
	req.Host = testHost
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("Origin", origin)
	req.Header.Set("Content-Type", "application/json")
	attachOperatorSession(req, h, testHost)
	opSessionRec := httptest.NewRecorder()
	h.ServeHTTP(opSessionRec, req)
	if opSessionRec.Code != http.StatusOK {
		t.Fatalf("operator session POST /api/plan-draft/parse = %d, want 200 (body=%s)", opSessionRec.Code, opSessionRec.Body.String())
	}

	agentRec := postPlanDraftRaw(h, payload, map[string]string{
		"Authorization": "Bearer " + AgentToken(app),
		"Origin":        origin,
	})
	if agentRec.Code != http.StatusOK {
		t.Fatalf("agent bearer POST /api/plan-draft/parse = %d, want 200 (body=%s)", agentRec.Code, agentRec.Body.String())
	}
	var agentResp PlanDraftParseResponse
	if err := json.Unmarshal(agentRec.Body.Bytes(), &agentResp); err != nil || !agentResp.Found || !agentResp.Valid {
		t.Fatalf("unexpected agent response: %+v (err=%v)", agentResp, err)
	}

	connRec := postPlanDraftRaw(h, payload, map[string]string{
		"Authorization": "Bearer " + app.ConnectorToken(),
		"Origin":        origin,
	})
	if connRec.Code != http.StatusForbidden {
		t.Fatalf("connector bearer POST /api/plan-draft/parse = %d, want 403 (body=%s)", connRec.Code, connRec.Body.String())
	}
}

func TestPlanDraftParseAPIACLRemoteMode(t *testing.T) {
	const remoteHost = "desk.example.com"
	proxies, err := ParseTrustedProxies("10.0.0.0/8")
	if err != nil {
		t.Fatal(err)
	}
	app := &App{project: "project"}
	defer app.Close()
	ConfigureServer(app, ServerConfig{
		Mode:           ModeRemote,
		PublicOrigin:   "https://" + remoteHost,
		TrustedProxies: proxies,
	})
	h := app.Handler(remoteHost)
	payload := `{"body":"` + "```vrn-plan\\n[{\\\"Text\\\":\\\"Remote ACL\\\"}]\\n```" + `"}`

	doRemote := func(authHeader string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8791/api/plan-draft/parse", strings.NewReader(payload))
		req.RemoteAddr = "10.1.2.3:4567"
		req.Header.Set("X-Forwarded-Host", remoteHost)
		req.Header.Set("X-Forwarded-Proto", "https")
		req.Header.Set("Origin", "https://"+remoteHost)
		req.Header.Set("Content-Type", "application/json")
		if authHeader != "" {
			req.Header.Set("Authorization", authHeader)
		} else {
			req.Header.Set("X-VRN-Desk", "1")
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	unauthRec := doRemote("")
	if unauthRec.Code != http.StatusUnauthorized || unauthRec.Header().Get("WWW-Authenticate") != `Bearer realm="vernier"` {
		t.Fatalf("remote anonymous = (%d, %q), want (401, Bearer realm)", unauthRec.Code, unauthRec.Header().Get("WWW-Authenticate"))
	}
	if rec := doRemote("Bearer " + app.OperatorToken()); rec.Code != http.StatusOK {
		t.Fatalf("remote operator = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	if rec := doRemote("Bearer " + AgentToken(app)); rec.Code != http.StatusOK {
		t.Fatalf("remote agent = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	if rec := doRemote("Bearer " + app.ConnectorToken()); rec.Code != http.StatusForbidden {
		t.Fatalf("remote connector = %d, want 403 (body=%s)", rec.Code, rec.Body.String())
	}
}
