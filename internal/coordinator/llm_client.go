package coordinator

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"
)

// LLMProvider identifies a direct HTTPS LLM API provider.
type LLMProvider string

const (
	LLMProviderAnthropic      LLMProvider = "anthropic"
	LLMProviderOpenAI         LLMProvider = "openai"
	LLMProviderGemini         LLMProvider = "gemini"
	defaultAnthropicVersion               = "2023-06-01"
	defaultLLMHeaderTimeout               = 10 * time.Second
	defaultLLMStreamIdle                  = 15 * time.Second
	defaultLLMRequestTimeout              = DefaultChiefFastChatTimeout
	defaultLLMMaxTokens                   = 1024
	maxLLMErrorBodyBytes                  = 16 << 10
	maxLLMSSELineBytes                    = 4 << 20
	redactedSecretPlaceholder             = "[REDACTED]"
)

var (
	ErrLLMInvalidConfig    = errors.New("invalid llm client config")
	ErrLLMInvalidRequest   = errors.New("invalid llm request")
	ErrLLMInsecureEndpoint = errors.New("llm endpoint must use https")
	ErrLLMRedirectBlocked  = errors.New("llm http redirect blocked")
	ErrLLMStreamIdle       = errors.New("llm sse stream idle timeout")
	llmProviderBaseURLs    = map[LLMProvider]string{LLMProviderAnthropic: "https://api.anthropic.com", LLMProviderOpenAI: "https://api.openai.com", LLMProviderGemini: "https://generativelanguage.googleapis.com"}
)

// LLMHTTPError represents a non-2xx HTTP response from an LLM provider with secrets redacted.
type LLMHTTPError struct {
	Provider   LLMProvider
	StatusCode int
	Message    string
}

func (e *LLMHTTPError) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("llm %s http %d", e.Provider, e.StatusCode)
	}
	return fmt.Sprintf("llm %s http %d: %s", e.Provider, e.StatusCode, e.Message)
}

// LLMClientConfig configures a pure-stdlib direct HTTPS SSE LLM client.
type LLMClientConfig struct {
	Provider          LLMProvider   `json:"provider"`
	APIKey            string        `json:"-"`
	Model             string        `json:"model"`
	BaseURL           string        `json:"base_url,omitempty"`
	AnthropicVersion  string        `json:"anthropic_version,omitempty"`
	RequestTimeout    time.Duration `json:"request_timeout,omitempty"`
	FirstByteTimeout  time.Duration `json:"first_byte_timeout,omitempty"`
	StreamIdleTimeout time.Duration `json:"stream_idle_timeout,omitempty"`
	AllowInsecureHTTP bool          `json:"allow_insecure_http,omitempty"`
	HTTPClient        *http.Client  `json:"-"`
}

func (c LLMClientConfig) String() string {
	return fmt.Sprintf("LLMClientConfig{Provider:%q Model:%q BaseURL:%q APIKey:%s}", c.Provider, c.Model, c.BaseURL, redactedSecretPlaceholder)
}
func (c LLMClientConfig) GoString() string { return c.String() }

// LLMMessage represents one role/content turn in a completion request.
type LLMMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// LLMJSONSchema configures structured JSON output constrained by a JSON Schema.
type LLMJSONSchema struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Schema      json.RawMessage `json:"schema"`
	Strict      bool            `json:"strict,omitempty"`
}

// LLMRequest describes one streaming completion call.
type LLMRequest struct {
	Model, System, Prompt string
	Messages              []LLMMessage
	MaxTokens             int
	Temperature           *float64
	JSONSchema            *LLMJSONSchema
	Timeout               time.Duration
	OnDelta               func(delta string)
}

// LLMUsage captures token accounting reported by the provider SSE stream.
type LLMUsage struct {
	InputTokens         int64 `json:"input_tokens"`
	OutputTokens        int64 `json:"output_tokens"`
	CachedTokens        int64 `json:"cached_tokens,omitempty"`
	CacheCreationTokens int64 `json:"cache_creation_tokens,omitempty"`
}

// LLMResponse holds the completed text, usage, and latency metrics of an LLM call.
type LLMResponse struct {
	Provider   LLMProvider   `json:"provider"`
	Model      string        `json:"model"`
	Text       string        `json:"text"`
	StopReason string        `json:"stop_reason,omitempty"`
	Usage      LLMUsage      `json:"usage"`
	TTFB       time.Duration `json:"ttfb"`
	Duration   time.Duration `json:"duration"`
}

// LLMClient performs direct HTTPS SSE calls to Anthropic, OpenAI, or Gemini without CLI spawn.
type LLMClient struct {
	cfg        LLMClientConfig
	baseURL    string
	httpClient *http.Client
}

func (c *LLMClient) String() string {
	if c == nil {
		return "<nil>"
	}
	return fmt.Sprintf("LLMClient{%s}", c.cfg.String())
}
func (c *LLMClient) GoString() string { return c.String() }

// NewLLMClient validates configuration and returns a ready HTTPS SSE LLM client.
func NewLLMClient(cfg LLMClientConfig) (*LLMClient, error) {
	cfg.Provider = LLMProvider(strings.ToLower(strings.TrimSpace(string(cfg.Provider))))
	cfg.APIKey, cfg.Model = strings.TrimSpace(cfg.APIKey), strings.TrimSpace(cfg.Model)
	defaultBase, ok := llmProviderBaseURLs[cfg.Provider]
	if !ok {
		return nil, fmt.Errorf("%w: unsupported provider %q", ErrLLMInvalidConfig, cfg.Provider)
	}
	if cfg.APIKey == "" {
		return nil, fmt.Errorf("%w: api key is required", ErrLLMInvalidConfig)
	}
	cfg.BaseURL = firstNonEmpty(strings.TrimSpace(cfg.BaseURL), defaultBase)
	cfg.AnthropicVersion = firstNonEmpty(strings.TrimSpace(cfg.AnthropicVersion), defaultAnthropicVersion)
	normalizedBase, err := validateEndpointURL(cfg.BaseURL, cfg.AllowInsecureHTTP)
	if err != nil {
		return nil, err
	}
	cfg.RequestTimeout = defaultDuration(cfg.RequestTimeout, defaultLLMRequestTimeout)
	cfg.FirstByteTimeout = defaultDuration(cfg.FirstByteTimeout, defaultLLMHeaderTimeout)
	cfg.StreamIdleTimeout = defaultDuration(cfg.StreamIdleTimeout, defaultLLMStreamIdle)
	return &LLMClient{cfg: cfg, baseURL: normalizedBase, httpClient: cloneOrBuildHTTPClient(cfg.HTTPClient, cfg.FirstByteTimeout)}, nil
}

func defaultDuration(v, fallback time.Duration) time.Duration {
	if v > 0 {
		return v
	}
	return fallback
}

// Complete sends a streaming SSE request to the configured LLM provider and invokes OnDelta per chunk.
func (c *LLMClient) Complete(ctx context.Context, req LLMRequest) (LLMResponse, error) {
	if c == nil {
		return LLMResponse{}, fmt.Errorf("%w: nil client", ErrLLMInvalidConfig)
	}
	req.Model = firstNonEmpty(strings.TrimSpace(req.Model), c.cfg.Model)
	if req.Model == "" {
		return LLMResponse{}, fmt.Errorf("%w: model is required", ErrLLMInvalidRequest)
	}
	var err error
	if req.Messages, err = normalizeLLMMessages(req); err != nil {
		return LLMResponse{}, err
	}
	if req.JSONSchema != nil {
		if trimmed := bytes.TrimSpace(req.JSONSchema.Schema); len(trimmed) == 0 || trimmed[0] != '{' || !json.Valid(trimmed) {
			return LLMResponse{}, fmt.Errorf("%w: json_schema must be a valid JSON object", ErrLLMInvalidRequest)
		}
	}
	if req.MaxTokens <= 0 {
		req.MaxTokens = defaultLLMMaxTokens
	}
	callCtx, cancel := context.WithTimeout(ctx, defaultDuration(req.Timeout, c.cfg.RequestTimeout))
	defer cancel()
	httpReq, err := c.buildHTTPRequest(callCtx, req)
	if err != nil {
		return LLMResponse{}, c.sanitizeErr(err)
	}
	started := time.Now()
	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		return LLMResponse{}, c.sanitizeErr(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		rawErr, _ := io.ReadAll(io.LimitReader(resp.Body, maxLLMErrorBodyBytes))
		return LLMResponse{}, &LLMHTTPError{Provider: c.cfg.Provider, StatusCode: resp.StatusCode, Message: redactSecret(strings.TrimSpace(string(rawErr)), c.cfg.APIKey)}
	}
	result, err := c.consumeSSE(callCtx, resp.Body, req, time.Since(started))
	if err != nil {
		return LLMResponse{}, c.sanitizeErr(err)
	}
	result.Provider, result.Model, result.Duration = c.cfg.Provider, firstNonEmpty(result.Model, req.Model), time.Since(started)
	return result, nil
}

func validateEndpointURL(raw string, allowInsecure bool) (string, error) {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" {
		return "", fmt.Errorf("%w: invalid base url", ErrLLMInvalidConfig)
	}
	if scheme := strings.ToLower(parsed.Scheme); scheme != "https" && !(allowInsecure && scheme == "http") {
		return "", fmt.Errorf("%w: scheme %q", ErrLLMInsecureEndpoint, parsed.Scheme)
	}
	if parsed.User != nil {
		return "", fmt.Errorf("%w: userinfo in base url is forbidden", ErrLLMInvalidConfig)
	}
	parsed.RawQuery, parsed.Fragment = "", ""
	return strings.TrimRight(parsed.String(), "/"), nil
}

func cloneOrBuildHTTPClient(base *http.Client, headerTimeout time.Duration) *http.Client {
	blockRedirect := func(*http.Request, []*http.Request) error { return ErrLLMRedirectBlocked }
	if base != nil {
		cp := *base
		cp.CheckRedirect = blockRedirect
		return &cp
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.ResponseHeaderTimeout = headerTimeout
	return &http.Client{Transport: tr, CheckRedirect: blockRedirect}
}

func normalizeLLMMessages(req LLMRequest) ([]LLMMessage, error) {
	if len(req.Messages) > 0 {
		out := make([]LLMMessage, 0, len(req.Messages))
		for _, m := range req.Messages {
			role := strings.ToLower(strings.TrimSpace(m.Role))
			if role == "" {
				return nil, fmt.Errorf("%w: message role is required", ErrLLMInvalidRequest)
			}
			out = append(out, LLMMessage{Role: role, Content: m.Content})
		}
		return out, nil
	}
	if strings.TrimSpace(req.Prompt) != "" {
		return []LLMMessage{{Role: "user", Content: req.Prompt}}, nil
	}
	return nil, fmt.Errorf("%w: messages or prompt is required", ErrLLMInvalidRequest)
}

func splitSystemMessages(req LLMRequest) (string, []LLMMessage) {
	var sys []string
	if s := strings.TrimSpace(req.System); s != "" {
		sys = append(sys, s)
	}
	msgs := make([]LLMMessage, 0, len(req.Messages))
	for _, m := range req.Messages {
		if m.Role != "system" {
			msgs = append(msgs, m)
		} else if s := strings.TrimSpace(m.Content); s != "" {
			sys = append(sys, s)
		}
	}
	return strings.Join(sys, "\n\n"), msgs
}

func (c *LLMClient) buildHTTPRequest(ctx context.Context, req LLMRequest) (*http.Request, error) {
	var endpoint string
	var payload map[string]any
	headers := map[string]string{"Content-Type": "application/json", "Accept": "text/event-stream", "Cache-Control": "no-cache"}
	switch c.cfg.Provider {
	case LLMProviderAnthropic:
		endpoint, payload = c.baseURL+"/v1/messages", buildAnthropicPayload(req)
		headers["x-api-key"], headers["anthropic-version"] = c.cfg.APIKey, c.cfg.AnthropicVersion
	case LLMProviderOpenAI:
		endpoint, payload = c.baseURL+"/v1/chat/completions", buildOpenAIPayload(req)
		headers["Authorization"] = "Bearer " + c.cfg.APIKey
	case LLMProviderGemini:
		// Pass Gemini key in header rather than URL query to prevent secret leaks.
		endpoint = fmt.Sprintf("%s/v1beta/models/%s:streamGenerateContent?alt=sse", c.baseURL, url.PathEscape(req.Model))
		payload, headers["x-goog-api-key"] = buildGeminiPayload(req), c.cfg.APIKey
	default:
		return nil, fmt.Errorf("%w: unsupported provider %q", ErrLLMInvalidConfig, c.cfg.Provider)
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	for k, v := range headers {
		httpReq.Header.Set(k, v)
	}
	return httpReq, nil
}

func buildAnthropicPayload(req LLMRequest) map[string]any {
	system, nonSys := splitSystemMessages(req)
	payload := map[string]any{"model": req.Model, "max_tokens": req.MaxTokens, "stream": true, "messages": nonSys}
	if system != "" {
		payload["system"] = system
	}
	if req.Temperature != nil {
		payload["temperature"] = *req.Temperature
	}
	if req.JSONSchema != nil {
		payload["output_config"] = map[string]any{"format": map[string]any{"type": "json_schema", "schema": json.RawMessage(bytes.TrimSpace(req.JSONSchema.Schema))}}
	}
	return payload
}

func buildOpenAIPayload(req LLMRequest) map[string]any {
	msgs := make([]LLMMessage, 0, len(req.Messages)+1)
	if s := strings.TrimSpace(req.System); s != "" {
		msgs = append(msgs, LLMMessage{Role: "system", Content: s})
	}
	msgs = append(msgs, req.Messages...)
	payload := map[string]any{"model": req.Model, "messages": msgs, "max_tokens": req.MaxTokens, "stream": true, "stream_options": map[string]any{"include_usage": true}}
	if req.Temperature != nil {
		payload["temperature"] = *req.Temperature
	}
	if req.JSONSchema != nil {
		schemaObj := map[string]any{"name": firstNonEmpty(strings.TrimSpace(req.JSONSchema.Name), "response_schema"), "schema": json.RawMessage(bytes.TrimSpace(req.JSONSchema.Schema)), "strict": req.JSONSchema.Strict}
		if desc := strings.TrimSpace(req.JSONSchema.Description); desc != "" {
			schemaObj["description"] = desc
		}
		payload["response_format"] = map[string]any{"type": "json_schema", "json_schema": schemaObj}
	}
	return payload
}

func buildGeminiPayload(req LLMRequest) map[string]any {
	system, nonSys := splitSystemMessages(req)
	contents := make([]map[string]any, 0, len(nonSys))
	for _, m := range nonSys {
		role := m.Role
		if role == "assistant" {
			role = "model"
		}
		contents = append(contents, map[string]any{"role": role, "parts": []map[string]string{{"text": m.Content}}})
	}
	genCfg := map[string]any{"maxOutputTokens": req.MaxTokens}
	if req.Temperature != nil {
		genCfg["temperature"] = *req.Temperature
	}
	if req.JSONSchema != nil {
		genCfg["responseMimeType"], genCfg["responseJsonSchema"] = "application/json", json.RawMessage(bytes.TrimSpace(req.JSONSchema.Schema))
	}
	payload := map[string]any{"contents": contents, "generationConfig": genCfg}
	if system != "" {
		payload["systemInstruction"] = map[string]any{"parts": []map[string]string{{"text": system}}}
	}
	return payload
}

type sseEvent struct{ Event, Data string }

func (c *LLMClient) consumeSSE(ctx context.Context, body io.ReadCloser, req LLMRequest, ttfb time.Duration) (LLMResponse, error) {
	var idleTimedOut atomic.Bool
	idleTimer := time.AfterFunc(c.cfg.StreamIdleTimeout, func() { idleTimedOut.Store(true); _ = body.Close() })
	defer idleTimer.Stop()
	state := &sseParseState{provider: c.cfg.Provider, onDelta: req.OnDelta, resp: LLMResponse{TTFB: ttfb}}
	sc := bufio.NewScanner(body)
	sc.Buffer(make([]byte, 0, 32<<10), maxLLMSSELineBytes)
	var eventName string
	var dataLines []string
	flush := func() (bool, error) {
		if len(dataLines) == 0 {
			eventName = ""
			return false, nil
		}
		ev := sseEvent{Event: eventName, Data: strings.Join(dataLines, "\n")}
		eventName, dataLines = "", dataLines[:0]
		return state.handle(ev)
	}
	var readErr error
	for sc.Scan() {
		idleTimer.Reset(c.cfg.StreamIdleTimeout)
		line := sc.Text()
		switch {
		case line == "":
			if done, err := flush(); err != nil || done {
				readErr = err
				goto finish
			}
		case strings.HasPrefix(line, "event:"):
			eventName = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		case strings.HasPrefix(line, "data:"):
			dataLines = append(dataLines, strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
		}
	}
	if readErr = sc.Err(); readErr == nil {
		_, readErr = flush()
	}
finish:
	if readErr != nil {
		if idleTimedOut.Load() {
			return LLMResponse{}, fmt.Errorf("%w: no sse data for %s", ErrLLMStreamIdle, c.cfg.StreamIdleTimeout)
		}
		if ctx.Err() != nil {
			return LLMResponse{}, ctx.Err()
		}
		return LLMResponse{}, readErr
	}
	state.resp.Text = state.text.String()
	return state.resp, nil
}

type sseParseState struct {
	provider LLMProvider
	onDelta  func(string)
	text     strings.Builder
	resp     LLMResponse
}

func (s *sseParseState) emitDelta(delta string) {
	if delta != "" {
		s.text.WriteString(delta)
		if s.onDelta != nil {
			s.onDelta(delta)
		}
	}
}

func (s *sseParseState) handle(ev sseEvent) (bool, error) {
	data := strings.TrimSpace(ev.Data)
	if data == "" || data == "[DONE]" {
		return data == "[DONE]", nil
	}
	switch s.provider {
	case LLMProviderAnthropic:
		return s.handleAnthropic(ev.Event, data)
	case LLMProviderOpenAI:
		return s.handleOpenAI(data)
	case LLMProviderGemini:
		return s.handleGemini(data)
	default:
		return false, fmt.Errorf("%w: unsupported provider %q", ErrLLMInvalidConfig, s.provider)
	}
}

func (s *sseParseState) handleAnthropic(eventName, data string) (bool, error) {
	var msg struct {
		Type    string `json:"type"`
		Message struct {
			Model string `json:"model"`
			Usage struct {
				InputTokens              int64 `json:"input_tokens"`
				OutputTokens             int64 `json:"output_tokens"`
				CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
				CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
			} `json:"usage"`
		} `json:"message"`
		Delta struct {
			Text        string `json:"text"`
			PartialJSON string `json:"partial_json"`
			StopReason  string `json:"stop_reason"`
		} `json:"delta"`
		Usage struct {
			OutputTokens int64 `json:"output_tokens"`
		} `json:"usage"`
		Error *struct{ Type, Message string } `json:"error"`
	}
	if err := json.Unmarshal([]byte(data), &msg); err != nil {
		return false, fmt.Errorf("anthropic sse decode: %w", err)
	}
	switch firstNonEmpty(msg.Type, eventName) {
	case "message_start":
		u, mu := &s.resp.Usage, msg.Message.Usage
		s.resp.Model = firstNonEmpty(msg.Message.Model, s.resp.Model)
		u.InputTokens, u.OutputTokens = u.InputTokens+mu.InputTokens, u.OutputTokens+mu.OutputTokens
		u.CachedTokens, u.CacheCreationTokens = u.CachedTokens+mu.CacheReadInputTokens, u.CacheCreationTokens+mu.CacheCreationInputTokens
	case "content_block_delta":
		s.emitDelta(firstNonEmpty(msg.Delta.Text, msg.Delta.PartialJSON))
	case "message_delta":
		s.resp.StopReason = firstNonEmpty(msg.Delta.StopReason, s.resp.StopReason)
		if msg.Usage.OutputTokens > 0 {
			s.resp.Usage.OutputTokens = msg.Usage.OutputTokens
		}
	case "message_stop":
		return true, nil
	case "error":
		if msg.Error != nil {
			return false, fmt.Errorf("anthropic stream error (%s): %s", msg.Error.Type, msg.Error.Message)
		}
		return false, errors.New("anthropic stream error")
	}
	return false, nil
}

func (s *sseParseState) handleOpenAI(data string) (bool, error) {
	var chunk struct {
		Model   string `json:"model"`
		Choices []struct {
			Delta        struct{ Content string } `json:"delta"`
			FinishReason string                   `json:"finish_reason"`
		} `json:"choices"`
		Usage *struct {
			PromptTokens        int64 `json:"prompt_tokens"`
			CompletionTokens    int64 `json:"completion_tokens"`
			PromptTokensDetails *struct {
				CachedTokens int64 `json:"cached_tokens"`
			} `json:"prompt_tokens_details"`
		} `json:"usage"`
		Error *struct{ Message, Type string } `json:"error"`
	}
	if err := json.Unmarshal([]byte(data), &chunk); err != nil {
		return false, fmt.Errorf("openai sse decode: %w", err)
	}
	if chunk.Error != nil {
		return false, fmt.Errorf("openai stream error (%s): %s", chunk.Error.Type, chunk.Error.Message)
	}
	s.resp.Model = firstNonEmpty(chunk.Model, s.resp.Model)
	for _, ch := range chunk.Choices {
		s.emitDelta(ch.Delta.Content)
		s.resp.StopReason = firstNonEmpty(ch.FinishReason, s.resp.StopReason)
	}
	if u := chunk.Usage; u != nil {
		s.resp.Usage.InputTokens, s.resp.Usage.OutputTokens = u.PromptTokens, u.CompletionTokens
		if u.PromptTokensDetails != nil {
			s.resp.Usage.CachedTokens = u.PromptTokensDetails.CachedTokens
		}
	}
	return false, nil
}

func (s *sseParseState) handleGemini(data string) (bool, error) {
	var chunk struct {
		ModelVersion string
		Candidates   []struct {
			Content      struct{ Parts []struct{ Text string } }
			FinishReason string
		}
		UsageMetadata *struct{ PromptTokenCount, CandidatesTokenCount, CachedContentTokenCount int64 }
		Error         *struct{ Message, Status string }
	}
	if err := json.Unmarshal([]byte(data), &chunk); err != nil {
		return false, fmt.Errorf("gemini sse decode: %w", err)
	}
	if chunk.Error != nil {
		return false, fmt.Errorf("gemini stream error (%s): %s", chunk.Error.Status, chunk.Error.Message)
	}
	s.resp.Model = firstNonEmpty(chunk.ModelVersion, s.resp.Model)
	for _, cand := range chunk.Candidates {
		for _, part := range cand.Content.Parts {
			s.emitDelta(part.Text)
		}
		s.resp.StopReason = firstNonEmpty(cand.FinishReason, s.resp.StopReason)
	}
	if m := chunk.UsageMetadata; m != nil {
		s.resp.Usage = LLMUsage{InputTokens: m.PromptTokenCount, OutputTokens: m.CandidatesTokenCount, CachedTokens: m.CachedContentTokenCount}
	}
	return false, nil
}

type redactedError struct {
	msg   string
	cause error
}

func (e *redactedError) Error() string { return e.msg }
func (e *redactedError) Unwrap() error { return e.cause }

func (c *LLMClient) sanitizeErr(err error) error {
	if err == nil || c.cfg.APIKey == "" {
		return err
	}
	if clean := redactSecret(err.Error(), c.cfg.APIKey); clean != err.Error() {
		return &redactedError{msg: clean, cause: err}
	}
	return err
}

func redactSecret(text, secret string) string {
	if secret == "" || text == "" {
		return text
	}
	out := strings.ReplaceAll(text, secret, redactedSecretPlaceholder)
	if escaped := url.QueryEscape(secret); escaped != "" && escaped != secret {
		out = strings.ReplaceAll(out, escaped, redactedSecretPlaceholder)
	}
	return out
}
