package deskclient

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"vernier/internal/agentcli/deskclient/oapigen"
)

func TestOpenAPIClientCapabilitiesAndHeaders(t *testing.T) {
	var gotDesk, gotOrigin, gotActor, gotAuth, gotCustom string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/capabilities" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		gotDesk = r.Header.Get("X-VRN-Desk")
		gotOrigin = r.Header.Get("Origin")
		gotActor = r.Header.Get("X-VRN-Actor")
		gotAuth = r.Header.Get("Authorization")
		gotCustom = r.Header.Get("X-Test-Trace")

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"mode": "local",
			"auth_required": false,
			"can_admin": true,
			"can_backup": true,
			"can_manage_rag": true,
			"can_manage_runners": true,
			"local_workspace_tools": true,
			"sync_checkout_enabled": false,
			"token_login_enabled": false,
			"auth_providers": []
		}`))
	}))
	defer srv.Close()

	client := Client{
		Origin:  srv.URL,
		BaseURL: srv.URL,
		Actor:   "agent",
		Bearer:  "secret-token-123",
		HTTP:    srv.Client(),
	}
	api, err := client.OpenAPIClient(WithOpenAPIRequestEditor(func(_ context.Context, req *http.Request) error {
		req.Header.Set("X-Test-Trace", "vrn-1290-r3")
		return nil
	}))
	if err != nil {
		t.Fatalf("OpenAPIClient() error = %v", err)
	}

	resp, err := api.GetCapabilitiesWithResponse(t.Context())
	if err != nil {
		t.Fatalf("GetCapabilitiesWithResponse() error = %v", err)
	}
	if resp.StatusCode() != http.StatusOK || resp.JSON200 == nil {
		t.Fatalf("status=%d json200=%v body=%s", resp.StatusCode(), resp.JSON200, string(resp.Body))
	}
	if resp.JSON200.Mode != "local" || !resp.JSON200.CanManageRag || !resp.JSON200.LocalWorkspaceTools {
		t.Fatalf("unexpected capabilities payload: %+v", resp.JSON200)
	}
	if gotDesk != "1" || gotOrigin != srv.URL || gotActor != "agent" || gotAuth != "Bearer secret-token-123" || gotCustom != "vrn-1290-r3" {
		t.Fatalf("unexpected headers: desk=%q origin=%q actor=%q auth=%q custom=%q", gotDesk, gotOrigin, gotActor, gotAuth, gotCustom)
	}
}

func TestOpenAPIClientPostCheckWriteAndProblemResponse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/check-write" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.Header.Get("Authorization") != "Bearer test-bearer" {
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"title":"Unauthorized","status":401,"detail":"Требуется аутентификация."}`))
			return
		}
		var reqBody oapigen.WriteRequest
		if err := json.NewDecoder(r.Body).Decode(&reqBody); err != nil {
			t.Errorf("decode request body: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if len(reqBody.Paths) == 1 && reqBody.Paths[0] == "outside/forbidden.go" {
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"title":"Forbidden","status":403,"detail":"путь вне утверждённой области изменений."}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"allowed": true,
			"holder": "agent",
			"part": "R3",
			"rev": 14642,
			"run": 2912,
			"path_hints": []
		}`))
	}))
	defer srv.Close()

	task := "VRN-1290"
	part := "R3"
	runID := int64(2912)

	t.Run("typed 200 JSON response", func(t *testing.T) {
		c := Client{Origin: srv.URL, BaseURL: srv.URL, Actor: "agent", Bearer: "test-bearer", HTTP: srv.Client()}
		api, err := c.OpenAPIClient()
		if err != nil {
			t.Fatalf("OpenAPIClient() error = %v", err)
		}
		resp, err := api.PostCheckWriteWithResponse(t.Context(), oapigen.PostCheckWriteJSONRequestBody{
			Task:  &task,
			Part:  &part,
			Run:   &runID,
			Paths: []string{"internal/agentcli/deskclient/oapi_bridge.go"},
		})
		if err != nil {
			t.Fatalf("PostCheckWriteWithResponse() error = %v", err)
		}
		if resp.JSON200 == nil || !resp.JSON200.Allowed || resp.JSON200.Part != "R3" || resp.JSON200.Run != 2912 {
			t.Fatalf("unexpected 200 payload: status=%d json200=%+v", resp.StatusCode(), resp.JSON200)
		}
	})

	t.Run("403 RFC 9457 problem+json business refusal", func(t *testing.T) {
		c := Client{Origin: srv.URL, BaseURL: srv.URL, Actor: "agent", Bearer: "test-bearer", Remote: true, HTTP: srv.Client()}
		api, err := c.OpenAPIClient()
		if err != nil {
			t.Fatalf("OpenAPIClient() error = %v", err)
		}
		resp, err := api.PostCheckWriteWithResponse(t.Context(), oapigen.PostCheckWriteJSONRequestBody{
			Task:  &task,
			Part:  &part,
			Run:   &runID,
			Paths: []string{"outside/forbidden.go"},
		})
		if err != nil {
			t.Fatalf("PostCheckWriteWithResponse() error = %v", err)
		}
		if resp.ApplicationProblemJSON403 == nil || resp.ApplicationProblemJSON403.Detail == nil {
			t.Fatalf("expected ApplicationProblemJSON403, got status=%d body=%s", resp.StatusCode(), string(resp.Body))
		}
		if !strings.Contains(*resp.ApplicationProblemJSON403.Detail, "вне утверждённой области") {
			t.Fatalf("unexpected problem detail: %q", *resp.ApplicationProblemJSON403.Detail)
		}
		if authErr := c.InspectOpenAPIAuth(resp.HTTPResponse, resp.Body); authErr != nil {
			t.Fatalf("business refusal must not map to ErrUnauthorized, got %v", authErr)
		}
	})

	t.Run("401 maps to ErrUnauthorized via InspectOpenAPIAuth", func(t *testing.T) {
		c := Client{Origin: srv.URL, BaseURL: srv.URL, Actor: "agent", Bearer: "wrong-token", HTTP: srv.Client()}
		api, err := c.OpenAPIClient()
		if err != nil {
			t.Fatalf("OpenAPIClient() error = %v", err)
		}
		resp, err := api.PostCheckWriteWithResponse(t.Context(), oapigen.PostCheckWriteJSONRequestBody{
			Task:  &task,
			Part:  &part,
			Run:   &runID,
			Paths: []string{"Makefile"},
		})
		if err != nil {
			t.Fatalf("PostCheckWriteWithResponse() error = %v", err)
		}
		if resp.StatusCode() != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", resp.StatusCode())
		}
		authErr := c.InspectOpenAPIAuth(resp.HTTPResponse, resp.Body)
		if !errors.Is(authErr, ErrUnauthorized) {
			t.Fatalf("InspectOpenAPIAuth() = %v, want ErrUnauthorized", authErr)
		}
	})
}

func TestOpenAPIClientRemoteProjectPrefixAndExplicitActorHeader(t *testing.T) {
	var gotPath, gotOrigin, gotActor, gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotOrigin = r.Header.Get("Origin")
		gotActor = r.Header.Get("X-VRN-Actor")
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"task":"VRN-1290","rev":14643,"part":"R3"}`))
	}))
	defer srv.Close()

	c := Client{
		Origin:    srv.URL,
		BaseURL:   srv.URL + "/p/demo-proj",
		ProjectID: "demo-proj",
		Actor:     "agent",
		Bearer:    "remote-pat",
		Remote:    true,
		HTTP:      srv.Client(),
	}
	api, err := c.OpenAPIClient()
	if err != nil {
		t.Fatalf("OpenAPIClient() error = %v", err)
	}
	explicitActor := "operator"
	resp, err := api.PostActionWithResponse(
		t.Context(),
		&oapigen.PostActionParams{XVRNActor: &explicitActor},
		oapigen.PostActionJSONRequestBody{Action: "ping"},
	)
	if err != nil {
		t.Fatalf("PostActionWithResponse() error = %v", err)
	}
	if resp.JSON200 == nil || resp.JSON200.Task != "VRN-1290" || resp.JSON200.Rev == nil || *resp.JSON200.Rev != 14643 {
		t.Fatalf("unexpected action result: status=%d json200=%+v", resp.StatusCode(), resp.JSON200)
	}
	if gotPath != "/p/demo-proj/api/action" {
		t.Fatalf("path = %q, want /p/demo-proj/api/action", gotPath)
	}
	if gotOrigin != srv.URL {
		t.Fatalf("Origin = %q, want %q", gotOrigin, srv.URL)
	}
	if gotActor != "operator" {
		t.Fatalf("X-VRN-Actor = %q, want explicit operation header \"operator\"", gotActor)
	}
	if gotAuth != "Bearer remote-pat" {
		t.Fatalf("Authorization = %q, want Bearer remote-pat", gotAuth)
	}
}

func TestOpenAPIClientEnforcesResponseBodyLimit(t *testing.T) {
	t.Run("exact limit succeeds", func(t *testing.T) {
		payload := `14642`
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(payload))
		}))
		defer srv.Close()

		c := Client{Origin: srv.URL, BaseURL: srv.URL, Actor: "agent", HTTP: srv.Client()}
		api, err := c.OpenAPIClient(WithOpenAPIMaxResponseBytes(int64(len(payload))))
		if err != nil {
			t.Fatalf("OpenAPIClient() error = %v", err)
		}
		resp, err := api.GetRevisionWithResponse(t.Context())
		if err != nil {
			t.Fatalf("GetRevisionWithResponse() error = %v", err)
		}
		if resp.JSON200 == nil || *resp.JSON200 != 14642 {
			t.Fatalf("JSON200 = %v, want 14642", resp.JSON200)
		}
	})

	t.Run("over limit fails before unmarshal", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`"` + strings.Repeat("a", 128) + `"`))
		}))
		defer srv.Close()

		c := Client{Origin: srv.URL, BaseURL: srv.URL, Actor: "agent", HTTP: srv.Client()}
		api, err := c.OpenAPIClient(WithOpenAPIMaxResponseBytes(64))
		if err != nil {
			t.Fatalf("OpenAPIClient() error = %v", err)
		}
		_, err = api.GetRevisionWithResponse(t.Context())
		if !errors.Is(err, ErrOpenAPIResponseTooLarge) {
			t.Fatalf("GetRevisionWithResponse() error = %v, want ErrOpenAPIResponseTooLarge", err)
		}
	})
}

func TestOpenAPIClientRemote403AuthMapsToUnauthorized(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("WWW-Authenticate", "Bearer")
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"title":"Forbidden","status":403,"detail":"expired token"}`))
	}))
	defer srv.Close()

	c := Client{Origin: srv.URL, BaseURL: srv.URL, Actor: "agent", Remote: true, HTTP: srv.Client()}
	api, err := c.OpenAPIClient()
	if err != nil {
		t.Fatalf("OpenAPIClient() error = %v", err)
	}
	resp, err := api.GetRevisionWithResponse(t.Context())
	if err != nil {
		t.Fatalf("GetRevisionWithResponse() error = %v", err)
	}
	if authErr := c.InspectOpenAPIAuth(resp.HTTPResponse, resp.Body); !errors.Is(authErr, ErrUnauthorized) {
		t.Fatalf("InspectOpenAPIAuth() = %v, want ErrUnauthorized", authErr)
	}
}

func TestOpenAPIClientAutoPortRebindOnConnectionRefused(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("VRN_RUNTIME_PORTS_DIR", "")
	t.Chdir(home)

	deadLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen dead port: %v", err)
	}
	deadPort := deadLn.Addr().(*net.TCPAddr).Port
	_ = deadLn.Close()

	liveSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/check-write" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var reqBody oapigen.WriteRequest
		if decErr := json.NewDecoder(r.Body).Decode(&reqBody); decErr != nil {
			t.Errorf("decode rebound body: %v", decErr)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if len(reqBody.Paths) != 1 || reqBody.Paths[0] != "Makefile" {
			t.Errorf("rebound body paths = %v, want [Makefile]", reqBody.Paths)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"allowed":true,"holder":"agent","part":"R3","rev":77,"run":9,"path_hints":[]}`))
	}))
	defer liveSrv.Close()

	liveURL, err := url.Parse(liveSrv.URL)
	if err != nil {
		t.Fatalf("parse live URL: %v", err)
	}
	livePort, err := strconv.Atoi(liveURL.Port())
	if err != nil {
		t.Fatalf("parse live port: %v", err)
	}

	origBackoffs := PortRetryBackoffsFunc
	PortRetryBackoffsFunc = func() []time.Duration { return []time.Duration{time.Millisecond} }
	t.Cleanup(func() { PortRetryBackoffsFunc = origBackoffs })

	deadOrigin := LocalBaseURL(deadPort)
	c := Client{
		Origin:   deadOrigin,
		BaseURL:  deadOrigin,
		Actor:    "agent",
		AutoPort: true,
		HTTP:     &http.Client{Timeout: 5 * time.Second},
		LookupPort: func(string) (int, bool) {
			return livePort, true
		},
	}
	api, err := c.OpenAPIClient()
	if err != nil {
		t.Fatalf("OpenAPIClient() error = %v", err)
	}
	resp, err := api.PostCheckWriteWithResponse(t.Context(), oapigen.PostCheckWriteJSONRequestBody{
		Paths: []string{"Makefile"},
	})
	if err != nil {
		t.Fatalf("PostCheckWriteWithResponse() after rebind error = %v", err)
	}
	if resp.JSON200 == nil || !resp.JSON200.Allowed || resp.JSON200.Rev != 77 {
		t.Fatalf("unexpected rebound response: status=%d json200=%+v", resp.StatusCode(), resp.JSON200)
	}
	if c.Origin != LocalBaseURL(livePort) {
		t.Fatalf("client Origin = %q, want %q", c.Origin, LocalBaseURL(livePort))
	}
}

func TestOpenAPIClientValidationErrors(t *testing.T) {
	var nilClient *Client
	if _, err := nilClient.OpenAPIClient(); err == nil {
		t.Fatal("nil client must return error")
	}
	cfgErr := errors.New("config boom")
	errClient := ErrorClient(cfgErr, "agent")
	if _, err := errClient.OpenAPIClient(); !errors.Is(err, cfgErr) {
		t.Fatalf("ErrorClient OpenAPIClient() error = %v, want %v", err, cfgErr)
	}
	emptyURL := Client{Actor: "agent"}
	if _, err := emptyURL.OpenAPIClient(); err == nil {
		t.Fatal("empty base URL must return error")
	}
}
