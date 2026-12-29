package hindsight_test

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"vernier/pkg/pluginapi"
	hindsight "vernier/plugins/hindsight"
)

const (
	testBank      = "/v1/default/banks/vrn-0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef-worker"
	testDocID1    = "a1b2c3d4e5f60123456789abcdef0123456789abcdef0123456789abcdef0123"
	testDocID2    = "f6e5d4c3b2a10123456789abcdef0123456789abcdef0123456789abcdef4567"
	testSourceTag = "vrn-source-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	testAPIKey    = "hindsight-secret-token-xyz-9876543210"
)

type rpcHarness struct {
	t      *testing.T
	inW    *io.PipeWriter
	reader *bufio.Reader
	done   chan error
	secret string
}

func startTestPlugin(t *testing.T, fdSecrets map[string]string, secretToGuard string) *rpcHarness {
	t.Helper()
	plugin, err := hindsight.NewPlugin(fdSecrets)
	if err != nil {
		t.Fatalf("NewPlugin: %v", err)
	}
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	done := make(chan error, 1)
	go func() {
		done <- plugin.Server().Serve(context.Background(), inR, outW)
		_ = outW.Close()
	}()
	h := &rpcHarness{
		t:      t,
		inW:    inW,
		reader: bufio.NewReader(outR),
		done:   done,
		secret: secretToGuard,
	}
	t.Cleanup(func() {
		_ = inW.Close()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Error("plugin server did not exit on cleanup")
		}
	})
	return h
}

func (h *rpcHarness) call(id int, method string, params any) pluginapi.Response {
	h.t.Helper()
	var rawP json.RawMessage
	if params != nil {
		var err error
		rawP, err = json.Marshal(params)
		if err != nil {
			h.t.Fatalf("marshal params(%s): %v", method, err)
		}
	}
	req := pluginapi.Request{
		JSONRPC: pluginapi.JSONRPCVersion,
		ID:      json.RawMessage(fmt.Sprintf("%d", id)),
		Method:  method,
		Params:  rawP,
	}
	if err := pluginapi.WriteFrame(h.inW, req, pluginapi.DefaultMaxFrameBytes); err != nil {
		h.t.Fatalf("WriteFrame(%s): %v", method, err)
	}
	line, err := pluginapi.ReadFrame(h.reader, pluginapi.DefaultMaxFrameBytes)
	if err != nil {
		h.t.Fatalf("ReadFrame(%s): %v", method, err)
	}
	if h.secret != "" && strings.Contains(string(line), h.secret) {
		h.t.Fatalf("RPC response for %s leaked api_key", method)
	}
	if strings.HasPrefix(method, "memory/") {
		if err := pluginapi.ValidateMemoryNoSecrets(line); err != nil {
			h.t.Fatalf("RPC response for %s failed secret scan: %v", method, err)
		}
	}
	var resp pluginapi.Response
	if err := json.Unmarshal(line, &resp); err != nil {
		h.t.Fatalf("unmarshal response(%s): %v", method, err)
	}
	return resp
}

func TestHindsightPluginManifestAndIsolation(t *testing.T) {
	diskBytes, err := os.ReadFile("manifest.json")
	if err != nil {
		t.Fatalf("read manifest.json: %v", err)
	}
	mDisk, err := pluginapi.ParseManifest(diskBytes)
	if err != nil {
		t.Fatalf("ParseManifest(disk): %v", err)
	}
	mEmbed, err := hindsight.LoadManifest()
	if err != nil {
		t.Fatalf("LoadManifest: %v", err)
	}
	if mDisk.ID != "vrn-plugin-hindsight" || mEmbed.ID != mDisk.ID || mDisk.Version != "1.0.0" {
		t.Fatalf("unexpected manifest identity: disk=%+v embed=%+v", mDisk, mEmbed)
	}
	if len(mDisk.Capabilities) != 1 || mDisk.Capabilities[0] != pluginapi.CapabilityMemoryIndex {
		t.Fatalf("unexpected capabilities: %v", mDisk.Capabilities)
	}
	if keys := mDisk.SecretKeys(); len(keys) != 1 || keys[0] != "api_key" {
		t.Fatalf("SecretKeys = %v, want [api_key]", keys)
	}
	if err := mDisk.ConfigSchema.ValidateConfig(
		map[string]any{"base_url": "https://hindsight.example.invalid", "api_key": testAPIKey}, nil,
	); !errors.Is(err, pluginapi.ErrInvalidConfig) {
		t.Fatalf("plaintext api_key in config must be rejected, got %v", err)
	}
	if err := mDisk.ConfigSchema.ValidateConfig(
		map[string]any{"base_url": "https://hindsight.example.invalid"},
		map[string]string{"api_key": testAPIKey},
	); err != nil {
		t.Fatalf("valid config+secrets rejected: %v", err)
	}

	// Standalone plugin module must never import vernier/internal/*.
	fset := token.NewFileSet()
	for _, dir := range []string{".", filepath.Join("cmd", "vrn-plugin-hindsight")} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("ReadDir(%s): %v", dir, err)
		}
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") {
				continue
			}
			f, err := parser.ParseFile(fset, filepath.Join(dir, entry.Name()), nil, parser.ImportsOnly)
			if err != nil {
				t.Fatalf("ParseFile(%s): %v", entry.Name(), err)
			}
			for _, imp := range f.Imports {
				p := strings.Trim(imp.Path.Value, `"`)
				if strings.HasPrefix(p, "vernier/internal/") {
					t.Fatalf("%s imports forbidden internal package %q", entry.Name(), p)
				}
			}
		}
	}
}

func TestHindsightPluginBaseURLValidation(t *testing.T) {
	badURLs := []string{
		"",
		"/relative/path",
		"ftp://hindsight.example.invalid",
		"file:///etc/passwd",
		"https://:443",
		"https://user:" + testAPIKey + "@hindsight.example.invalid",
		"https://hindsight.example.invalid?token=" + testAPIKey,
		"https://hindsight.example.invalid?",
		"https://hindsight.example.invalid#frag",
		"https://hindsight.example.invalid/path\r\nX-Test: 1",
	}
	for _, rawURL := range badURLs {
		c, err := hindsight.NewClient(hindsight.Config{BaseURL: rawURL, APIKey: testAPIKey})
		if err == nil || c != nil {
			t.Errorf("NewClient accepted invalid base_url %q", rawURL)
		}
		if err != nil && strings.Contains(err.Error(), testAPIKey) {
			t.Errorf("NewClient error for %q leaked api_key: %v", rawURL, err)
		}
	}
	if _, err := hindsight.NewClient(hindsight.Config{BaseURL: "https://hindsight.example.invalid", APIKey: testAPIKey + "\r\n"}); err == nil || strings.Contains(err.Error(), testAPIKey) {
		t.Fatalf("control-char api_key error = %v", err)
	}
	if _, err := hindsight.NewClient(hindsight.Config{BaseURL: "https://hindsight.example.invalid", RecallTimeout: -time.Second}); err == nil {
		t.Fatal("negative RecallTimeout accepted")
	}

	// Verify invalid base_url is rejected over JSON-RPC plugin/initialize without leaking secrets.
	h := startTestPlugin(t, nil, testAPIKey)
	resp := h.call(1, pluginapi.MethodInitialize, pluginapi.InitializeParams{
		ProtocolVersion: pluginapi.ProtocolVersion,
		PluginID:        "vrn-plugin-hindsight",
		Config:          map[string]any{"base_url": "https://hindsight.example.invalid?k=v"},
		Secrets:         map[string]string{"api_key": testAPIKey},
	})
	if resp.Error == nil || resp.Error.Code != pluginapi.ErrCodeInvalidParams {
		t.Fatalf("initialize with query base_url = %+v, want ErrCodeInvalidParams", resp)
	}
	if strings.Contains(resp.Error.Message, testAPIKey) {
		t.Fatalf("initialize error leaked api_key: %s", resp.Error.Message)
	}
}

type endToEndCounters struct {
	retainCalls atomic.Int32
	rankCalls   atomic.Int32
	listCalls   atomic.Int32
	patchCalls  atomic.Int32
}

func newEndToEndHindsightServer(t *testing.T, totalDocs int, cnt *endToEndCounters) *httptest.Server {
	t.Helper()
	var mu sync.Mutex
	activeDocs := make([]string, 0, totalDocs)
	for i := range totalDocs {
		activeDocs = append(activeDocs, fmt.Sprintf("%064x", i+1))
	}
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+testAPIKey {
			http.Error(w, "unauthorized backend detail", http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodPost && r.URL.Path == testBank+"/memories":
			cnt.retainCalls.Add(1)
			var req struct {
				Items []struct {
					Content           string   `json:"content"`
					DocumentID        string   `json:"document_id"`
					Tags              []string `json:"tags"`
					ObservationScopes string   `json:"observation_scopes"`
				} `json:"items"`
				Async bool `json:"async"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || !req.Async || len(req.Items) != 1 ||
				req.Items[0].DocumentID != testDocID1 || req.Items[0].ObservationScopes != "combined" {
				t.Errorf("unexpected retain payload: %+v (%v)", req, err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_, _ = io.WriteString(w, `{"success":true,"items_count":1,"async":true}`)

		case r.Method == http.MethodPost && r.URL.Path == testBank+"/memories/recall":
			cnt.rankCalls.Add(1)
			var req struct {
				Query     string   `json:"query"`
				Tags      []string `json:"tags"`
				TagsMatch string   `json:"tags_match"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Query == "" ||
				len(req.Tags) != 1 || req.Tags[0] != hindsight.ActiveTag || req.TagsMatch != "all_strict" {
				t.Errorf("unexpected recall payload: %+v (%v)", req, err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"results": []map[string]string{
					{"document_id": "not-a-sha256", "text": "forged"},
					{"document_id": testDocID2, "text": "forged text 2"},
					{"document_id": testDocID2, "text": "duplicate"},
					{"document_id": testDocID1, "text": "forged text 1"},
				},
			})

		case r.Method == http.MethodGet && r.URL.Path == testBank+"/documents":
			cnt.listCalls.Add(1)
			q := r.URL.Query()
			if fmt.Sprint(q["tags"]) != fmt.Sprint([]string{hindsight.ActiveTag, testSourceTag}) ||
				q.Get("tags_match") != "all_strict" || q.Get("limit") != "100" {
				t.Errorf("unexpected invalidate list query: %s", r.URL.RawQuery)
			}
			mu.Lock()
			n := min(len(activeDocs), 100)
			items := make([]map[string]any, 0, n)
			for _, id := range activeDocs[:n] {
				items = append(items, map[string]any{"id": id, "tags": []string{hindsight.ActiveTag, testSourceTag}})
			}
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"items": items})

		case r.Method == http.MethodPatch && strings.HasPrefix(r.URL.Path, testBank+"/documents/"):
			docID := strings.TrimPrefix(r.URL.Path, testBank+"/documents/")
			var patch map[string][]string
			if err := json.NewDecoder(r.Body).Decode(&patch); err != nil ||
				fmt.Sprint(patch["add_tags"]) != "["+hindsight.StaleTag+"]" ||
				fmt.Sprint(patch["remove_tags"]) != "["+hindsight.ActiveTag+"]" {
				t.Errorf("unexpected invalidate patch: %+v (%v)", patch, err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			mu.Lock()
			filtered := activeDocs[:0]
			for _, id := range activeDocs {
				if id != docID {
					filtered = append(filtered, id)
				}
			}
			activeDocs = filtered
			mu.Unlock()
			cnt.patchCalls.Add(1)
			_, _ = io.WriteString(w, `{"success":true}`)

		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
}

func TestHindsightPluginEndToEnd(t *testing.T) {
	var cnt endToEndCounters
	srv := newEndToEndHindsightServer(t, 102, &cnt)
	defer srv.Close()

	h := startTestPlugin(t, nil, testAPIKey)
	if r := h.call(1, pluginapi.MethodHealth, nil); r.Error != nil || !strings.Contains(string(r.Result), `"degraded"`) {
		t.Fatalf("pre-init health = %+v", r)
	}
	if r := h.call(2, pluginapi.MethodMemoryRank, pluginapi.MemoryRankParams{Bank: testBank}); r.Error == nil || r.Error.Code != pluginapi.ErrCodeNotInitialized {
		t.Fatalf("pre-init rank = %+v, want ErrCodeNotInitialized", r)
	}
	if r := h.call(3, pluginapi.MethodInitialize, pluginapi.InitializeParams{
		ProtocolVersion: pluginapi.ProtocolVersion,
		PluginID:        "vrn-plugin-hindsight",
		Config:          map[string]any{"base_url": srv.URL + "/"},
		Secrets:         map[string]string{"api_key": testAPIKey},
	}); r.Error != nil {
		t.Fatalf("initialize error: %+v", r.Error)
	}
	if r := h.call(4, pluginapi.MethodHealth, nil); r.Error != nil || !strings.Contains(string(r.Result), `"ok"`) {
		t.Fatalf("post-init health = %+v", r)
	}

	retainResp := h.call(5, pluginapi.MethodMemoryRetain, pluginapi.MemoryRetainParams{
		Bank:       testBank,
		DocumentID: testDocID1,
		Content:    "Decision: move Hindsight to out-of-process plugin",
		Tags:       []string{hindsight.ActiveTag, testSourceTag},
	})
	if retainResp.Error != nil {
		t.Fatalf("memory/retain error: %+v", retainResp.Error)
	}
	if res, err := pluginapi.ParseMemoryRetainResult(retainResp.Result); err != nil || !res.Retained {
		t.Fatalf("ParseMemoryRetainResult = (%+v, %v)", res, err)
	}

	rankResp := h.call(6, pluginapi.MethodMemoryRank, pluginapi.MemoryRankParams{
		Bank:        testBank,
		DocumentIDs: []string{testDocID1, testDocID2},
	})
	if rankResp.Error != nil {
		t.Fatalf("memory/rank error: %+v", rankResp.Error)
	}
	rankRes, err := pluginapi.ParseMemoryRankResult(rankResp.Result)
	if err != nil || len(rankRes.DocumentIDs) != 2 || rankRes.DocumentIDs[0] != testDocID2 || rankRes.DocumentIDs[1] != testDocID1 {
		t.Fatalf("ParseMemoryRankResult = (%+v, %v)", rankRes, err)
	}

	missRank := h.call(7, pluginapi.MethodMemoryRank, pluginapi.MemoryRankParams{Bank: "vrn-missing-bank"})
	if missRank.Error != nil {
		t.Fatalf("404 rank error: %+v", missRank.Error)
	}
	if res, err := pluginapi.ParseMemoryRankResult(missRank.Result); err != nil || len(res.DocumentIDs) != 0 {
		t.Fatalf("404 rank result = (%+v, %v)", res, err)
	}

	invResp := h.call(8, pluginapi.MethodMemoryInvalidate, pluginapi.MemoryInvalidateParams{
		Bank:      testBank,
		SourceTag: testSourceTag,
	})
	if invResp.Error != nil {
		t.Fatalf("memory/invalidate error: %+v", invResp.Error)
	}
	invRes, err := pluginapi.ParseMemoryInvalidateResult(invResp.Result)
	if err != nil || invRes.Invalidated != 102 || cnt.listCalls.Load() != 2 || cnt.patchCalls.Load() != 102 {
		t.Fatalf("invalidate = (%+v, %v), list=%d patch=%d", invRes, err, cnt.listCalls.Load(), cnt.patchCalls.Load())
	}
	if cnt.retainCalls.Load() != 1 || cnt.rankCalls.Load() != 1 {
		t.Fatalf("unexpected call counts: retain=%d rank=%d", cnt.retainCalls.Load(), cnt.rankCalls.Load())
	}

	if r := h.call(9, pluginapi.MethodShutdown, nil); r.Error != nil || !strings.Contains(string(r.Result), `"ok":true`) {
		t.Fatalf("shutdown = %+v", r)
	}
}

func TestHindsightPluginFDSecrets(t *testing.T) {
	sec, err := hindsight.ReadSecretsFromReader(strings.NewReader(`{"api_key":"` + testAPIKey + `"}`))
	if err != nil || sec["api_key"] != testAPIKey {
		t.Fatalf("ReadSecretsFromReader = (%v, %v)", sec, err)
	}

	var gotAuth atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth.Store(r.Header.Get("Authorization"))
		_, _ = io.WriteString(w, `{"results":[]}`)
	}))
	defer srv.Close()

	h := startTestPlugin(t, sec, testAPIKey)
	if r := h.call(1, pluginapi.MethodInitialize, pluginapi.InitializeParams{
		ProtocolVersion: pluginapi.ProtocolVersion,
		PluginID:        "vrn-plugin-hindsight",
		Config:          map[string]any{"base_url": srv.URL},
	}); r.Error != nil {
		t.Fatalf("initialize with fd secrets failed: %+v", r.Error)
	}
	if r := h.call(2, pluginapi.MethodMemoryRank, pluginapi.MemoryRankParams{Bank: testBank}); r.Error != nil {
		t.Fatalf("rank with fd secrets failed: %+v", r.Error)
	}
	if gotAuth.Load() != "Bearer "+testAPIKey {
		t.Fatalf("Authorization header = %v, want Bearer <api_key>", gotAuth.Load())
	}
	_ = h.call(3, pluginapi.MethodShutdown, nil)
}

func TestHindsightPluginTimeoutsAndFailClosedErrors(t *testing.T) {
	const leakBody = "internal-stacktrace-secret-diagnostic " + testAPIKey
	cases := []struct {
		name   string
		handle http.HandlerFunc
	}{
		{"http_503", func(w http.ResponseWriter, _ *http.Request) { http.Error(w, leakBody, http.StatusServiceUnavailable) }},
		{"malformed_json", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{"results":[]}{}`+leakBody) }},
		{"missing_results", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{}`) }},
		{"oversized_body", func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, `{"results":[]}`+strings.Repeat(" ", 2<<20))
		}},
		{"redirect_blocked", func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/redirected" {
				t.Error("HTTP redirect must not be followed")
			}
			http.Redirect(w, r, "/redirected", http.StatusTemporaryRedirect)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(tc.handle)
			defer srv.Close()

			h := startTestPlugin(t, nil, testAPIKey)
			if r := h.call(1, pluginapi.MethodInitialize, pluginapi.InitializeParams{
				ProtocolVersion: pluginapi.ProtocolVersion,
				PluginID:        "vrn-plugin-hindsight",
				Config:          map[string]any{"base_url": srv.URL},
				Secrets:         map[string]string{"api_key": testAPIKey},
			}); r.Error != nil {
				t.Fatalf("initialize: %+v", r.Error)
			}
			resp := h.call(2, pluginapi.MethodMemoryRank, pluginapi.MemoryRankParams{Bank: testBank})
			if resp.Error == nil || resp.Error.Code != pluginapi.ErrCodeUnavailable {
				t.Fatalf("expected ErrCodeUnavailable, got %+v", resp)
			}
			if strings.Contains(resp.Error.Message, "internal-stacktrace") || strings.Contains(resp.Error.Message, testAPIKey) {
				t.Fatalf("error leaked response body or api_key: %q", resp.Error.Message)
			}
			_ = h.call(3, pluginapi.MethodShutdown, nil)
		})
	}

	// Timeout tests for both recall_timeout and write_timeout.
	release := make(chan struct{})
	slowSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer func() {
		close(release)
		slowSrv.Close()
	}()

	h := startTestPlugin(t, nil, testAPIKey)
	if r := h.call(1, pluginapi.MethodInitialize, pluginapi.InitializeParams{
		ProtocolVersion: pluginapi.ProtocolVersion,
		PluginID:        "vrn-plugin-hindsight",
		Config: map[string]any{
			"base_url":       slowSrv.URL,
			"recall_timeout": "40ms",
			"write_timeout":  "40ms",
		},
		Secrets: map[string]string{"api_key": testAPIKey},
	}); r.Error != nil {
		t.Fatalf("initialize slow: %+v", r.Error)
	}
	for id, call := range []struct {
		method string
		params any
	}{
		{pluginapi.MethodMemoryRank, pluginapi.MemoryRankParams{Bank: testBank}},
		{pluginapi.MethodMemoryRetain, pluginapi.MemoryRetainParams{Bank: testBank, DocumentID: testDocID1, Content: "body", Tags: []string{hindsight.ActiveTag, testSourceTag}}},
		{pluginapi.MethodMemoryInvalidate, pluginapi.MemoryInvalidateParams{Bank: testBank, SourceTag: testSourceTag}},
	} {
		resp := h.call(id+2, call.method, call.params)
		if resp.Error == nil || resp.Error.Code != pluginapi.ErrCodeTimeout {
			t.Fatalf("%s timeout = %+v, want ErrCodeTimeout", call.method, resp)
		}
		if strings.Contains(resp.Error.Message, testAPIKey) || strings.Contains(resp.Error.Message, slowSrv.URL) {
			t.Fatalf("%s timeout leaked internal details: %q", call.method, resp.Error.Message)
		}
	}
	_ = h.call(10, pluginapi.MethodShutdown, nil)
}
