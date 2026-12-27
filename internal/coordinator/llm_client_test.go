package coordinator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestLLMClientAnthropicSSEAndStructuredOutput(t *testing.T) {
	t.Parallel()

	const secretKey = "sk-ant-test-secret-999"
	var gotHeaderKey, gotVersion string
	var gotBody map[string]any

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/messages" {
			http.Error(w, "unexpected path", http.StatusNotFound)
			return
		}
		gotHeaderKey = r.Header.Get("x-api-key")
		gotVersion = r.Header.Get("anthropic-version")
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)

		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		events := []string{
			"event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"model\":\"claude-haiku-4-5\",\"usage\":{\"input_tokens\":120,\"cache_read_input_tokens\":40,\"cache_creation_input_tokens\":10}}}\n\n",
			": keepalive comment\n\n",
			"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"{\\\"answer\\\":\\\"\"}}\n\n",
			"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"ok\\\"}\"}}\n\n",
			"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":18}}\n\n",
			"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n",
		}
		for _, ev := range events {
			_, _ = io.WriteString(w, ev)
			if flusher != nil {
				flusher.Flush()
			}
		}
	}))
	defer srv.Close()

	client, err := NewLLMClient(LLMClientConfig{
		Provider:   LLMProviderAnthropic,
		APIKey:     secretKey,
		Model:      "claude-haiku-4-5",
		BaseURL:    srv.URL,
		HTTPClient: srv.Client(),
	})
	if err != nil {
		t.Fatalf("NewLLMClient: %v", err)
	}

	var deltas []string
	temp := 0.2
	resp, err := client.Complete(context.Background(), LLMRequest{
		System:      "Reply in JSON",
		Prompt:      "Status?",
		Temperature: &temp,
		JSONSchema: &LLMJSONSchema{
			Name:   "fast_reply",
			Schema: json.RawMessage(`{"type":"object","properties":{"answer":{"type":"string"}},"required":["answer"]}`),
			Strict: true,
		},
		OnDelta: func(d string) { deltas = append(deltas, d) },
	})
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}

	if gotHeaderKey != secretKey {
		t.Fatalf("x-api-key mismatch: got %q", gotHeaderKey)
	}
	if gotVersion != defaultAnthropicVersion {
		t.Fatalf("anthropic-version = %q, want %q", gotVersion, defaultAnthropicVersion)
	}
	outCfg, _ := gotBody["output_config"].(map[string]any)
	formatObj, _ := outCfg["format"].(map[string]any)
	if formatObj["type"] != "json_schema" {
		t.Fatalf("expected output_config.format.type=json_schema, got %#v", gotBody["output_config"])
	}
	if gotBody["stream"] != true {
		t.Fatalf("expected stream=true, got %#v", gotBody["stream"])
	}
	if resp.Text != `{"answer":"ok"}` {
		t.Fatalf("resp.Text = %q, want %q", resp.Text, `{"answer":"ok"}`)
	}
	if strings.Join(deltas, "") != resp.Text || len(deltas) != 2 {
		t.Fatalf("unexpected deltas: %#v", deltas)
	}
	if resp.StopReason != "end_turn" || resp.Model != "claude-haiku-4-5" {
		t.Fatalf("unexpected metadata: %+v", resp)
	}
	if resp.Usage.InputTokens != 120 || resp.Usage.OutputTokens != 18 || resp.Usage.CachedTokens != 40 || resp.Usage.CacheCreationTokens != 10 {
		t.Fatalf("unexpected usage: %+v", resp.Usage)
	}
}

func TestLLMClientOpenAISSEAndStructuredOutput(t *testing.T) {
	t.Parallel()

	const secretKey = "sk-openai-test-secret-777"
	var gotAuth string
	var gotBody map[string]any

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" {
			http.Error(w, "unexpected path", http.StatusNotFound)
			return
		}
		gotAuth = r.Header.Get("Authorization")
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)

		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		chunks := []string{
			"data: {\"model\":\"gpt-4o-mini\",\"choices\":[{\"delta\":{\"content\":\"{\\\"ok\\\": \"}}]}\n\n",
			"data: {\"model\":\"gpt-4o-mini\",\"choices\":[{\"delta\":{\"content\":\"true}\"},\"finish_reason\":\"stop\"}]}\n\n",
			"data: {\"model\":\"gpt-4o-mini\",\"choices\":[],\"usage\":{\"prompt_tokens\":88,\"completion_tokens\":9,\"prompt_tokens_details\":{\"cached_tokens\":32}}}\n\n",
			"data: [DONE]\n\n",
		}
		for _, chunk := range chunks {
			_, _ = io.WriteString(w, chunk)
			if flusher != nil {
				flusher.Flush()
			}
		}
	}))
	defer srv.Close()

	client, err := NewLLMClient(LLMClientConfig{
		Provider:   LLMProviderOpenAI,
		APIKey:     secretKey,
		Model:      "gpt-4o-mini",
		BaseURL:    srv.URL,
		HTTPClient: srv.Client(),
	})
	if err != nil {
		t.Fatalf("NewLLMClient: %v", err)
	}

	var deltas []string
	resp, err := client.Complete(context.Background(), LLMRequest{
		System: "Return JSON",
		Messages: []LLMMessage{
			{Role: "user", Content: "ping"},
		},
		JSONSchema: &LLMJSONSchema{
			Name:        "ping_schema",
			Description: "Ping status",
			Schema:      json.RawMessage(`{"type":"object","properties":{"ok":{"type":"boolean"}},"required":["ok"],"additionalProperties":false}`),
			Strict:      true,
		},
		OnDelta: func(d string) { deltas = append(deltas, d) },
	})
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}

	if gotAuth != "Bearer "+secretKey {
		t.Fatalf("Authorization = %q", gotAuth)
	}
	rf, _ := gotBody["response_format"].(map[string]any)
	js, _ := rf["json_schema"].(map[string]any)
	if rf["type"] != "json_schema" || js["name"] != "ping_schema" || js["strict"] != true {
		t.Fatalf("unexpected response_format: %#v", gotBody["response_format"])
	}
	if resp.Text != `{"ok": true}` || len(deltas) != 2 {
		t.Fatalf("unexpected text=%q deltas=%#v", resp.Text, deltas)
	}
	if resp.StopReason != "stop" || resp.Usage.InputTokens != 88 || resp.Usage.OutputTokens != 9 || resp.Usage.CachedTokens != 32 {
		t.Fatalf("unexpected response: %+v", resp)
	}
}

func TestLLMClientGeminiSSEAndStructuredOutput(t *testing.T) {
	t.Parallel()

	const secretKey = "AIza-test-gemini-secret-555"
	var gotKeyHeader, gotRawQuery, gotPath string
	var gotBody map[string]any

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotRawQuery = r.URL.RawQuery
		gotKeyHeader = r.Header.Get("x-goog-api-key")
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)

		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		chunks := []string{
			"data: {\"modelVersion\":\"gemini-2.5-flash\",\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"{\\\"status\\\":\\\"\"}]}}]}\n\n",
			"data: {\"modelVersion\":\"gemini-2.5-flash\",\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"ready\\\"}\"}]},\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":64,\"candidatesTokenCount\":7,\"cachedContentTokenCount\":16}}\n\n",
		}
		for _, chunk := range chunks {
			_, _ = io.WriteString(w, chunk)
			if flusher != nil {
				flusher.Flush()
			}
		}
	}))
	defer srv.Close()

	client, err := NewLLMClient(LLMClientConfig{
		Provider:   LLMProviderGemini,
		APIKey:     secretKey,
		Model:      "gemini-2.5-flash",
		BaseURL:    srv.URL,
		HTTPClient: srv.Client(),
	})
	if err != nil {
		t.Fatalf("NewLLMClient: %v", err)
	}

	var deltas []string
	resp, err := client.Complete(context.Background(), LLMRequest{
		System: "Respond with JSON",
		Messages: []LLMMessage{
			{Role: "user", Content: "hi"},
			{Role: "assistant", Content: "hello"},
			{Role: "user", Content: "status?"},
		},
		JSONSchema: &LLMJSONSchema{
			Name:   "status_schema",
			Schema: json.RawMessage(`{"type":"object","properties":{"status":{"type":"string"}},"required":["status"]}`),
		},
		OnDelta: func(d string) { deltas = append(deltas, d) },
	})
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}

	if gotPath != "/v1beta/models/gemini-2.5-flash:streamGenerateContent" {
		t.Fatalf("path = %q", gotPath)
	}
	if gotRawQuery != "alt=sse" || strings.Contains(gotRawQuery, secretKey) {
		t.Fatalf("query must be alt=sse without API key, got %q", gotRawQuery)
	}
	if gotKeyHeader != secretKey {
		t.Fatalf("x-goog-api-key header mismatch")
	}
	genCfg, _ := gotBody["generationConfig"].(map[string]any)
	if genCfg["responseMimeType"] != "application/json" || genCfg["responseJsonSchema"] == nil {
		t.Fatalf("unexpected generationConfig: %#v", genCfg)
	}
	contents, _ := gotBody["contents"].([]any)
	if len(contents) != 3 {
		t.Fatalf("expected 3 contents entries, got %d", len(contents))
	}
	second, _ := contents[1].(map[string]any)
	if second["role"] != "model" {
		t.Fatalf("expected assistant role mapped to model, got %#v", second["role"])
	}
	if resp.Text != `{"status":"ready"}` || len(deltas) != 2 {
		t.Fatalf("unexpected text=%q deltas=%#v", resp.Text, deltas)
	}
	if resp.StopReason != "STOP" || resp.Usage.InputTokens != 64 || resp.Usage.OutputTokens != 7 || resp.Usage.CachedTokens != 16 {
		t.Fatalf("unexpected response: %+v", resp)
	}
}

func TestLLMClientSecretLeakProtection(t *testing.T) {
	t.Parallel()

	const secretKey = "sk-super-secret-value-42"

	cfg := LLMClientConfig{
		Provider: LLMProviderOpenAI,
		APIKey:   secretKey,
		Model:    "gpt-4o-mini",
	}
	formatted := fmt.Sprintf("%s | %v | %+v | %#v", cfg.String(), cfg, cfg, cfg)
	if strings.Contains(formatted, secretKey) {
		t.Fatalf("config formatting leaked secret: %s", formatted)
	}
	marshaled, err := json.Marshal(cfg)
	if err != nil || strings.Contains(string(marshaled), secretKey) {
		t.Fatalf("json.Marshal leaked secret or failed: %s, err=%v", string(marshaled), err)
	}

	// Plaintext HTTP must be rejected by default.
	if _, err := NewLLMClient(LLMClientConfig{
		Provider: LLMProviderOpenAI,
		APIKey:   secretKey,
		Model:    "gpt-4o-mini",
		BaseURL:  "http://api.example.com",
	}); !errors.Is(err, ErrLLMInsecureEndpoint) {
		t.Fatalf("expected ErrLLMInsecureEndpoint, got %v", err)
	}

	// HTTP error body echoing secret must be redacted.
	errSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "invalid api key: "+secretKey, http.StatusUnauthorized)
	}))
	defer errSrv.Close()

	client, err := NewLLMClient(LLMClientConfig{
		Provider:   LLMProviderOpenAI,
		APIKey:     secretKey,
		Model:      "gpt-4o-mini",
		BaseURL:    errSrv.URL,
		HTTPClient: errSrv.Client(),
	})
	if err != nil {
		t.Fatalf("NewLLMClient: %v", err)
	}
	if strings.Contains(fmt.Sprintf("%v %#v", client, client), secretKey) {
		t.Fatalf("client formatting leaked secret")
	}

	_, err = client.Complete(context.Background(), LLMRequest{Prompt: "hello"})
	if err == nil {
		t.Fatal("expected error on 401")
	}
	var httpErr *LLMHTTPError
	if !errors.As(err, &httpErr) || httpErr.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected LLMHTTPError 401, got %T %v", err, err)
	}
	if strings.Contains(err.Error(), secretKey) || !strings.Contains(err.Error(), redactedSecretPlaceholder) {
		t.Fatalf("HTTP error was not redacted properly: %q", err.Error())
	}

	// SSE error event echoing secret must be redacted.
	sseErrSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, fmt.Sprintf("event: error\ndata: {\"type\":\"error\",\"error\":{\"type\":\"auth_error\",\"message\":\"bad token %s\"}}\n\n", secretKey))
	}))
	defer sseErrSrv.Close()

	antClient, err := NewLLMClient(LLMClientConfig{
		Provider:   LLMProviderAnthropic,
		APIKey:     secretKey,
		Model:      "claude-haiku-4-5",
		BaseURL:    sseErrSrv.URL,
		HTTPClient: sseErrSrv.Client(),
	})
	if err != nil {
		t.Fatalf("NewLLMClient anthropic: %v", err)
	}
	_, err = antClient.Complete(context.Background(), LLMRequest{Prompt: "hello"})
	if err == nil || strings.Contains(err.Error(), secretKey) || !strings.Contains(err.Error(), redactedSecretPlaceholder) {
		t.Fatalf("SSE error was not redacted properly: %v", err)
	}

	// Redirects must be blocked so credentials are never forwarded.
	var targetHits atomic.Int32
	targetSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer targetSrv.Close()

	redirSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, targetSrv.URL+"/steal", http.StatusFound)
	}))
	defer redirSrv.Close()

	redirClient, err := NewLLMClient(LLMClientConfig{
		Provider:   LLMProviderOpenAI,
		APIKey:     secretKey,
		Model:      "gpt-4o-mini",
		BaseURL:    redirSrv.URL,
		HTTPClient: redirSrv.Client(),
	})
	if err != nil {
		t.Fatalf("NewLLMClient redirect: %v", err)
	}
	_, err = redirClient.Complete(context.Background(), LLMRequest{Prompt: "hello"})
	if !errors.Is(err, ErrLLMRedirectBlocked) {
		t.Fatalf("expected ErrLLMRedirectBlocked, got %v", err)
	}
	if targetHits.Load() != 0 {
		t.Fatalf("redirect target was contacted %d times", targetHits.Load())
	}
}

func TestLLMClientTimeoutsAndCancellation(t *testing.T) {
	t.Parallel()

	// 1. Request timeout before headers.
	slowSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
	}))
	defer slowSrv.Close()

	slowClient, err := NewLLMClient(LLMClientConfig{
		Provider:       LLMProviderOpenAI,
		APIKey:         "sk-timeout-test",
		Model:          "gpt-4o-mini",
		BaseURL:        slowSrv.URL,
		RequestTimeout: 80 * time.Millisecond,
		HTTPClient:     slowSrv.Client(),
	})
	if err != nil {
		t.Fatalf("NewLLMClient: %v", err)
	}
	_, err = slowClient.Complete(context.Background(), LLMRequest{Prompt: "hello"})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded, got %v", err)
	}

	// 2. Stream idle timeout mid-stream.
	stallRelease := make(chan struct{})
	defer close(stallRelease)
	stallSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"partial\"}}]}\n\n")
		if flusher != nil {
			flusher.Flush()
		}
		select {
		case <-r.Context().Done():
		case <-stallRelease:
		}
	}))
	defer stallSrv.Close()

	idleClient, err := NewLLMClient(LLMClientConfig{
		Provider:          LLMProviderOpenAI,
		APIKey:            "sk-idle-test",
		Model:             "gpt-4o-mini",
		BaseURL:           stallSrv.URL,
		RequestTimeout:    2 * time.Second,
		StreamIdleTimeout: 80 * time.Millisecond,
		HTTPClient:        stallSrv.Client(),
	})
	if err != nil {
		t.Fatalf("NewLLMClient idle: %v", err)
	}
	var gotDelta string
	_, err = idleClient.Complete(context.Background(), LLMRequest{
		Prompt:  "hello",
		OnDelta: func(d string) { gotDelta += d },
	})
	if !errors.Is(err, ErrLLMStreamIdle) {
		t.Fatalf("expected ErrLLMStreamIdle, got %v", err)
	}
	if gotDelta != "partial" {
		t.Fatalf("expected partial delta before idle timeout, got %q", gotDelta)
	}

	// 3. Explicit caller context cancellation mid-stream.
	ctx, cancel := context.WithCancel(context.Background())
	cancelClient, err := NewLLMClient(LLMClientConfig{
		Provider:          LLMProviderOpenAI,
		APIKey:            "sk-cancel-test",
		Model:             "gpt-4o-mini",
		BaseURL:           stallSrv.URL,
		RequestTimeout:    2 * time.Second,
		StreamIdleTimeout: 2 * time.Second,
		HTTPClient:        stallSrv.Client(),
	})
	if err != nil {
		t.Fatalf("NewLLMClient cancel: %v", err)
	}
	_, err = cancelClient.Complete(ctx, LLMRequest{
		Prompt:  "hello",
		OnDelta: func(string) { cancel() },
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}

func TestLLMClientValidationErrors(t *testing.T) {
	t.Parallel()

	if _, err := NewLLMClient(LLMClientConfig{Provider: "unknown", APIKey: "k"}); !errors.Is(err, ErrLLMInvalidConfig) {
		t.Fatalf("expected ErrLLMInvalidConfig for provider, got %v", err)
	}
	if _, err := NewLLMClient(LLMClientConfig{Provider: LLMProviderAnthropic}); !errors.Is(err, ErrLLMInvalidConfig) {
		t.Fatalf("expected ErrLLMInvalidConfig for empty key, got %v", err)
	}

	client, err := NewLLMClient(LLMClientConfig{
		Provider:          LLMProviderOpenAI,
		APIKey:            "sk-valid",
		BaseURL:           "http://127.0.0.1:1",
		AllowInsecureHTTP: true,
	})
	if err != nil {
		t.Fatalf("NewLLMClient: %v", err)
	}
	if _, err := client.Complete(context.Background(), LLMRequest{Prompt: "hi"}); !errors.Is(err, ErrLLMInvalidRequest) {
		t.Fatalf("expected ErrLLMInvalidRequest for missing model, got %v", err)
	}
	if _, err := client.Complete(context.Background(), LLMRequest{Model: "gpt-4o-mini"}); !errors.Is(err, ErrLLMInvalidRequest) {
		t.Fatalf("expected ErrLLMInvalidRequest for empty prompt/messages, got %v", err)
	}
	if _, err := client.Complete(context.Background(), LLMRequest{
		Model:      "gpt-4o-mini",
		Prompt:     "hi",
		JSONSchema: &LLMJSONSchema{Name: "bad", Schema: json.RawMessage(`not-json`)},
	}); !errors.Is(err, ErrLLMInvalidRequest) {
		t.Fatalf("expected ErrLLMInvalidRequest for invalid json_schema, got %v", err)
	}
}
