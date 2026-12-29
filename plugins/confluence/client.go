// Package confluence implements the out-of-process Vernier Confluence Server/Data Center
// plugin (REST API v1 + PAT, RAG sources, agent tools, comment publishing, and Signal v1 polling).
package confluence

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cenkalti/backoff/v5"

	"vernier/pkg/pluginapi"
)

const (
	maxBodyBytes           = 256 << 10
	maxCommentBytes        = 32 << 10
	maxTitleBytes          = 512
	maxResponseBytes       = 4 << 20
	maxCommentRespBytes    = 128 << 10
	maxResponseHeaderBytes = 32 << 10
	maxSecretsFDBytes      = 64 << 10
	maxRetryAfterSeconds   = 3

	// DefaultTimeout bounds one Confluence HTTP request.
	DefaultTimeout = 15 * time.Second
	// DefaultRetryMaxTries bounds total attempts for strictly safe retries.
	DefaultRetryMaxTries uint = 3
	// DefaultRetryInitialInterval is the initial exponential backoff delay.
	DefaultRetryInitialInterval = 150 * time.Millisecond
	// DefaultRetryMaxInterval caps individual exponential backoff intervals.
	DefaultRetryMaxInterval = 1 * time.Second
	// DefaultRetryMaxElapsedTime bounds total retry duration.
	DefaultRetryMaxElapsedTime = 8 * time.Second

	// MethodSignalMapConfluence maps an inbound Confluence page/comment/withdraw into Signal v1.
	MethodSignalMapConfluence = "signal/map_confluence"
	// MethodConfluencePollUpdates polls updated Confluence pages and comments into Signal v1.
	MethodConfluencePollUpdates = "confluence/poll_updates"

	// ErrorKind values attached to structured APIError and JSON-RPC error data.
	ErrorKindValidation = "validation"
	ErrorKindPreWrite   = "pre_write"
	ErrorKindHTTP       = "http"
	ErrorKindUncertain  = "uncertain"
)

// RetryConfig tunes bounded exponential backoff for strictly safe retries.
type RetryConfig struct {
	MaxTries        uint
	InitialInterval time.Duration
	MaxInterval     time.Duration
	MaxElapsedTime  time.Duration
}

// ClientConfig configures a Confluence Server/Data Center REST v1 PAT client.
type ClientConfig struct {
	BaseURL     string
	SpaceKeys   []string
	CQLFilter   string
	APIToken    string
	Timeout     time.Duration
	RetryBudget time.Duration
}

// APIError classifies a Confluence REST API failure without leaking secrets.
// Uncertain == true signals that write request bytes were already transmitted (or a
// 200/201 response had an invalid body) so Core MUST keep status='unknown' and never auto-retry.
type APIError struct {
	Kind       string `json:"kind"`
	Uncertain  bool   `json:"uncertain"`
	StatusCode int    `json:"status_code,omitempty"`
	Message    string `json:"-"`
	Cause      error  `json:"-"`
}

// Error returns a redacted, secret-safe error message.
func (e *APIError) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

// Unwrap exposes the underlying cause when present.
func (e *APIError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// IsUncertain reports whether err indicates an uncertain post-write outcome.
func IsUncertain(err error) bool {
	var ae *APIError
	return errors.As(err, &ae) && ae.Uncertain
}

type retryAfterError struct {
	msg        string
	statusCode int
	retryAfter error
}

func (e *retryAfterError) Error() string { return e.msg }
func (e *retryAfterError) Unwrap() error { return e.retryAfter }

// Client holds one validated Confluence Server/DC destination and Bearer PAT.
type Client struct {
	base      string
	basePath  string
	spaceKeys []string
	cqlFilter string
	token     string
	http      *http.Client

	mu    sync.RWMutex
	retry RetryConfig
}

// NewClient validates cfg and constructs a Confluence Server/Data Center REST v1 client.
func NewClient(cfg ClientConfig) (*Client, error) {
	base := strings.TrimSpace(cfg.BaseURL)
	u, err := url.Parse(base)
	if err != nil || u.Hostname() == "" || u.User != nil || strings.ContainsAny(base, "?#%\\") ||
		(u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "::1"))) {
		return nil, &APIError{Kind: ErrorKindValidation, Message: "укажите HTTPS-адрес Confluence без учётных данных и параметров"}
	}
	u.Path = strings.TrimSuffix(u.Path, "/")
	if u.Path != "" && (!contextPathRe.MatchString(u.Path) || u.JoinPath().Path != u.Path) {
		return nil, &APIError{Kind: ErrorKindValidation, Message: "некорректный базовый путь Confluence"}
	}
	for _, sk := range cfg.SpaceKeys {
		if !ValidSpaceKey(sk) {
			return nil, &APIError{Kind: ErrorKindValidation, Message: fmt.Sprintf("некорректный ключ пространства Confluence %q", sk)}
		}
	}
	if len(cfg.APIToken) == 0 || len(cfg.APIToken) > 4096 || !tokenRe.MatchString(cfg.APIToken) {
		return nil, &APIError{Kind: ErrorKindValidation, Message: "укажите корректный api_token (PAT) для Confluence"}
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	retryBudget := cfg.RetryBudget
	if retryBudget <= 0 {
		retryBudget = DefaultRetryMaxElapsedTime
	}
	return &Client{
		base:      u.String(),
		basePath:  u.Path,
		spaceKeys: slices.Clone(cfg.SpaceKeys),
		cqlFilter: strings.TrimSpace(cfg.CQLFilter),
		token:     cfg.APIToken,
		retry:     RetryConfig{MaxElapsedTime: retryBudget},
		http: &http.Client{
			Timeout: timeout,
			Transport: &http.Transport{
				MaxResponseHeaderBytes: maxResponseHeaderBytes,
				IdleConnTimeout:        30 * time.Second,
			},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

// BaseURL returns the normalized Confluence base URL without trailing slash.
func (c *Client) BaseURL() string {
	if c == nil {
		return ""
	}
	return c.base
}

// BasePath returns the optional context path (e.g. "/confluence" or "").
func (c *Client) BasePath() string {
	if c == nil {
		return ""
	}
	return c.basePath
}

// SpaceKeys returns a defensive copy of configured space keys.
func (c *Client) SpaceKeys() []string {
	if c == nil {
		return nil
	}
	return slices.Clone(c.spaceKeys)
}

// CQLFilter returns the optional additional CQL polling filter.
func (c *Client) CQLFilter() string {
	if c == nil {
		return ""
	}
	return c.cqlFilter
}

// PageURL builds a browser link for a Confluence content item.
func (c *Client) PageURL(pageID string) string {
	if c == nil || c.base == "" || !ValidContentID(pageID) {
		return ""
	}
	return c.base + "/pages/viewpage.action?pageId=" + url.QueryEscape(strings.TrimSpace(pageID))
}

// CloseIdleConnections releases idle HTTP transport connections.
func (c *Client) CloseIdleConnections() {
	if c == nil || c.http == nil {
		return
	}
	c.http.CloseIdleConnections()
}

// SetRetryConfig overrides bounded backoff settings (primarily for tuning or tests).
func (c *Client) SetRetryConfig(cfg RetryConfig) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.retry = cfg
	c.mu.Unlock()
}

func (c *Client) retryConfig() RetryConfig {
	c.mu.RLock()
	cfg := c.retry
	c.mu.RUnlock()
	if cfg.MaxTries == 0 {
		cfg.MaxTries = DefaultRetryMaxTries
	}
	if cfg.InitialInterval <= 0 {
		cfg.InitialInterval = DefaultRetryInitialInterval
	}
	if cfg.MaxInterval <= 0 {
		cfg.MaxInterval = DefaultRetryMaxInterval
	}
	if cfg.MaxElapsedTime <= 0 {
		cfg.MaxElapsedTime = DefaultRetryMaxElapsedTime
	}
	return cfg
}

func parseRetryAfterSeconds(raw string) (int, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, false
	}
	sec, err := strconv.Atoi(trimmed)
	if err != nil || sec <= 0 || sec > maxRetryAfterSeconds {
		return 0, false
	}
	return sec, true
}

func (c *Client) doJSON(ctx context.Context, method, endpoint string, body any, expectedStatuses []int, maxResp int, isWrite bool) ([]byte, int, error) {
	if c == nil || c.http == nil {
		return nil, 0, &APIError{Kind: ErrorKindValidation, Message: "Confluence клиент не инициализирован"}
	}
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	var payload []byte
	if body != nil {
		var err error
		payload, err = json.Marshal(body)
		if err != nil {
			return nil, 0, &APIError{Kind: ErrorKindValidation, Message: "не удалось сериализовать запрос Confluence"}
		}
	}
	cfg := c.retryConfig()
	retryCtx, cancel := context.WithTimeout(ctx, cfg.MaxElapsedTime)
	defer cancel()
	exp := backoff.NewExponentialBackOff()
	exp.InitialInterval = cfg.InitialInterval
	exp.MaxInterval = cfg.MaxInterval

	type attemptRes struct {
		data   []byte
		status int
	}
	res, err := backoff.Retry(retryCtx, func() (attemptRes, error) {
		data, status, aErr := c.doAttempt(retryCtx, method, endpoint, payload, expectedStatuses, maxResp, isWrite)
		return attemptRes{data: data, status: status}, aErr
	}, backoff.WithBackOff(exp), backoff.WithMaxTries(cfg.MaxTries), backoff.WithMaxElapsedTime(cfg.MaxElapsedTime))
	if err != nil {
		return nil, 0, normalizeAPIError(err)
	}
	return res.data, res.status, nil
}

func (c *Client) doAttempt(ctx context.Context, method, endpoint string, payload []byte, expectedStatuses []int, maxResp int, isWrite bool) ([]byte, int, error) {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, 0, backoff.Permanent(ctxErr)
	}
	var wroteRequest atomic.Bool
	trace := &httptrace.ClientTrace{
		WroteHeaders: func() { wroteRequest.Store(true) },
		WroteRequest: func(httptrace.WroteRequestInfo) { wroteRequest.Store(true) },
	}
	var bodyReader io.Reader
	if payload != nil {
		bodyReader = bytes.NewReader(payload)
	}
	req, reqErr := http.NewRequestWithContext(httptrace.WithClientTrace(ctx, trace), method, endpoint, bodyReader)
	if reqErr != nil {
		return nil, 0, backoff.Permanent(&APIError{Kind: ErrorKindPreWrite, Message: "не удалось подготовить запрос Confluence"})
	}
	req.GetBody = nil
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "vrn-plugin-confluence/1.0")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, doErr := c.http.Do(req)
	if doErr != nil {
		return nil, 0, classifyTransportError(ctx, wroteRequest.Load(), isWrite)
	}
	return handleHTTPResponse(resp, expectedStatuses, maxResp, isWrite)
}

func classifyTransportError(ctx context.Context, wrote, isWrite bool) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		if isWrite && wrote {
			return backoff.Permanent(&APIError{
				Kind:      ErrorKindUncertain,
				Uncertain: true,
				Message:   "нет подтверждения операции записи Confluence",
				Cause:     ctxErr,
			})
		}
		return backoff.Permanent(ctxErr)
	}
	if !wrote || !isWrite {
		return &APIError{Kind: ErrorKindPreWrite, Message: "сетевая ошибка при обращении к Confluence API"}
	}
	return backoff.Permanent(&APIError{
		Kind:      ErrorKindUncertain,
		Uncertain: true,
		Message:   "нет подтверждения операции записи Confluence",
	})
}

func handleHTTPResponse(resp *http.Response, expectedStatuses []int, maxResp int, isWrite bool) ([]byte, int, error) {
	if resp.StatusCode == http.StatusTooManyRequests {
		ra := resp.Header.Get("Retry-After")
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
		resp.Body.Close()
		msg := fmt.Sprintf("Confluence ограничил запросы (HTTP %d)", resp.StatusCode)
		if sec, ok := parseRetryAfterSeconds(ra); ok {
			return nil, resp.StatusCode, &retryAfterError{msg: msg, statusCode: resp.StatusCode, retryAfter: backoff.RetryAfter(sec)}
		}
		return nil, resp.StatusCode, &APIError{Kind: ErrorKindHTTP, StatusCode: resp.StatusCode, Message: msg}
	}
	if resp.StatusCode == http.StatusServiceUnavailable || (!isWrite && resp.StatusCode == http.StatusBadGateway) {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
		resp.Body.Close()
		return nil, resp.StatusCode, &APIError{
			Kind:       ErrorKindHTTP,
			StatusCode: resp.StatusCode,
			Message:    fmt.Sprintf("Confluence временно недоступен (HTTP %d)", resp.StatusCode),
		}
	}
	defer resp.Body.Close()
	if !slices.Contains(expectedStatuses, resp.StatusCode) {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
		return nil, resp.StatusCode, backoff.Permanent(&APIError{
			Kind:       ErrorKindHTTP,
			StatusCode: resp.StatusCode,
			Message:    fmt.Sprintf("Confluence отклонил запрос (HTTP %d)", resp.StatusCode),
		})
	}
	data, readErr := io.ReadAll(io.LimitReader(resp.Body, int64(maxResp)+1))
	if readErr != nil || len(data) > maxResp {
		if isWrite {
			return nil, resp.StatusCode, backoff.Permanent(&APIError{
				Kind:       ErrorKindUncertain,
				Uncertain:  true,
				StatusCode: resp.StatusCode,
				Message:    "Confluence подтвердил запись, но ответ повреждён или превысил лимит; проверьте состояние перед повтором",
			})
		}
		return nil, resp.StatusCode, backoff.Permanent(&APIError{
			Kind:       ErrorKindHTTP,
			StatusCode: resp.StatusCode,
			Message:    "ответ Confluence повреждён или превысил лимит размера",
		})
	}
	return data, resp.StatusCode, nil
}

func normalizeAPIError(err error) error {
	var perm *backoff.PermanentError
	if errors.As(err, &perm) {
		err = perm.Unwrap()
	}
	var ra *retryAfterError
	if errors.As(err, &ra) {
		return &APIError{Kind: ErrorKindHTTP, StatusCode: ra.statusCode, Message: ra.msg}
	}
	return err
}

// ToRPCError converts a Confluence APIError into a structured JSON-RPC error without leaking secrets.
func ToRPCError(err error) *pluginapi.RPCError {
	if err == nil {
		return nil
	}
	var rpcErr *pluginapi.RPCError
	if errors.As(err, &rpcErr) {
		return rpcErr
	}
	var ae *APIError
	if errors.As(err, &ae) {
		code := pluginapi.ErrCodeUnavailable
		if ae.Kind == ErrorKindValidation {
			code = pluginapi.ErrCodeInvalidParams
		}
		data := map[string]any{"kind": ae.Kind, "uncertain": ae.Uncertain}
		if ae.StatusCode > 0 {
			data["status_code"] = ae.StatusCode
		}
		return pluginapi.NewRPCErrorWithData(code, ae.Message, data)
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return pluginapi.NewRPCErrorWithData(pluginapi.ErrCodeTimeout, err.Error(), map[string]any{
			"kind":      ErrorKindPreWrite,
			"uncertain": false,
		})
	}
	return pluginapi.NewRPCError(pluginapi.ErrCodeInternal, err.Error())
}
