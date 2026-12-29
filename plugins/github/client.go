// Package github implements the out-of-process Vernier GitHub Issues plugin
// (REST API v3 tools, knowledge sources, comment publishing, and Signal v1 inbound polling).
package github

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
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cenkalti/backoff/v5"

	"vernier/pkg/pluginapi"
)

const (
	// DefaultBaseURL is the public GitHub REST API v3 endpoint.
	DefaultBaseURL = "https://api.github.com"

	maxBodyBytes           = 64 << 10
	maxTitleBytes          = 1024
	maxResponseBytes       = 2 << 20
	maxCommentRespBytes    = 128 << 10
	maxResponseHeaderBytes = 32 << 10
	maxSecretsFDBytes      = 64 << 10
	maxRetryAfterSeconds   = 3

	// DefaultTimeout bounds one GitHub HTTP request.
	DefaultTimeout = 15 * time.Second
	// DefaultRetryMaxTries bounds total attempts for strictly safe retries.
	DefaultRetryMaxTries uint = 3
	// DefaultRetryInitialInterval is the initial exponential backoff delay.
	DefaultRetryInitialInterval = 150 * time.Millisecond
	// DefaultRetryMaxInterval caps individual exponential backoff intervals.
	DefaultRetryMaxInterval = 1 * time.Second
	// DefaultRetryMaxElapsedTime bounds the total time budget across retries.
	DefaultRetryMaxElapsedTime = 8 * time.Second

	// MethodSignalMapGitHub maps an inbound GitHub issue/comment/withdraw into a Signal v1 envelope.
	MethodSignalMapGitHub = "signal/map_github"
	// MethodGitHubPollIssues polls updated GitHub issues and comments and returns Signal v1 items.
	MethodGitHubPollIssues = "github/poll_issues"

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

// ClientConfig configures a GitHub REST API v3 client.
type ClientConfig struct {
	BaseURL     string
	Repository  string
	Labels      string
	APIToken    string
	Timeout     time.Duration
	RetryBudget time.Duration
}

// APIError classifies a GitHub API failure without leaking secrets or request data.
// Uncertain == true signals that write request bytes were already transmitted (or a
// 201 response had an invalid body) so Core MUST keep status='unknown' and never auto-retry.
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

// Client holds one validated GitHub API destination, default repository, and bearer token.
type Client struct {
	base          string
	basePath      string
	defaultOwner  string
	defaultRepo   string
	defaultLabels string
	token         string
	http          *http.Client

	mu    sync.RWMutex
	retry RetryConfig
}

// NewClient validates cfg and constructs a GitHub REST API v3 client.
func NewClient(cfg ClientConfig) (*Client, error) {
	base := strings.TrimSpace(cfg.BaseURL)
	if base == "" {
		base = DefaultBaseURL
	}
	u, err := url.Parse(base)
	if err != nil || u.Hostname() == "" || u.User != nil || strings.ContainsAny(base, "?#%\\") ||
		(u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "::1"))) {
		return nil, &APIError{Kind: ErrorKindValidation, Message: "укажите HTTPS-адрес GitHub API без учётных данных и параметров"}
	}
	u.Path = strings.TrimSuffix(u.Path, "/")
	if u.Path != "" && (!contextPathRe.MatchString(u.Path) || u.JoinPath().Path != u.Path) {
		return nil, &APIError{Kind: ErrorKindValidation, Message: "некорректный базовый путь GitHub API"}
	}
	owner, repo, err := ParseRepo(cfg.Repository)
	if err != nil {
		return nil, err
	}
	if len(cfg.APIToken) == 0 || len(cfg.APIToken) > 4096 || !tokenRe.MatchString(cfg.APIToken) {
		return nil, &APIError{Kind: ErrorKindValidation, Message: "укажите корректный api_token для GitHub"}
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
		base:          u.String(),
		basePath:      u.Path,
		defaultOwner:  owner,
		defaultRepo:   repo,
		defaultLabels: strings.TrimSpace(cfg.Labels),
		token:         cfg.APIToken,
		retry:         RetryConfig{MaxElapsedTime: retryBudget},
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

// BaseURL returns the normalized GitHub API base URL without trailing slash.
func (c *Client) BaseURL() string {
	if c == nil {
		return ""
	}
	return c.base
}

// DefaultRepository returns the configured "owner/repo".
func (c *Client) DefaultRepository() string {
	if c == nil || c.defaultOwner == "" || c.defaultRepo == "" {
		return ""
	}
	return c.defaultOwner + "/" + c.defaultRepo
}

// DefaultLabels returns the optional comma-separated label filter configured on init.
func (c *Client) DefaultLabels() string {
	if c == nil {
		return ""
	}
	return c.defaultLabels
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

func (c *Client) resolveRepo(override string) (string, string, error) {
	if strings.TrimSpace(override) == "" {
		if c == nil || c.defaultOwner == "" || c.defaultRepo == "" {
			return "", "", &APIError{Kind: ErrorKindValidation, Message: "репозиторий GitHub не настроен"}
		}
		return c.defaultOwner, c.defaultRepo, nil
	}
	return ParseRepo(override)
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
		return nil, 0, &APIError{Kind: ErrorKindValidation, Message: "GitHub клиент не инициализирован"}
	}
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	var payload []byte
	if body != nil {
		var err error
		payload, err = json.Marshal(body)
		if err != nil {
			return nil, 0, &APIError{Kind: ErrorKindValidation, Message: "не удалось сериализовать тело запроса GitHub"}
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
		return nil, 0, backoff.Permanent(&APIError{Kind: ErrorKindPreWrite, Message: "не удалось подготовить запрос GitHub"})
	}
	req.GetBody = nil
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "vrn-plugin-github/1.0")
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
				Message:   "нет подтверждения операции записи GitHub",
				Cause:     ctxErr,
			})
		}
		return backoff.Permanent(ctxErr)
	}
	if !wrote || !isWrite {
		return &APIError{Kind: ErrorKindPreWrite, Message: "сетевая ошибка при обращении к GitHub API"}
	}
	return backoff.Permanent(&APIError{
		Kind:      ErrorKindUncertain,
		Uncertain: true,
		Message:   "нет подтверждения операции записи GitHub",
	})
}

func handleHTTPResponse(resp *http.Response, expectedStatuses []int, maxResp int, isWrite bool) ([]byte, int, error) {
	if resp.StatusCode == http.StatusTooManyRequests {
		ra := resp.Header.Get("Retry-After")
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
		resp.Body.Close()
		msg := fmt.Sprintf("GitHub API ограничил запросы (HTTP %d)", resp.StatusCode)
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
			Message:    fmt.Sprintf("GitHub API временно недоступен (HTTP %d)", resp.StatusCode),
		}
	}
	defer resp.Body.Close()
	okStatus := false
	for _, st := range expectedStatuses {
		if resp.StatusCode == st {
			okStatus = true
			break
		}
	}
	if !okStatus {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
		return nil, resp.StatusCode, backoff.Permanent(&APIError{
			Kind:       ErrorKindHTTP,
			StatusCode: resp.StatusCode,
			Message:    fmt.Sprintf("GitHub API отклонил запрос (HTTP %d)", resp.StatusCode),
		})
	}
	data, readErr := io.ReadAll(io.LimitReader(resp.Body, int64(maxResp)+1))
	if readErr != nil || len(data) > maxResp {
		if isWrite {
			return nil, resp.StatusCode, backoff.Permanent(&APIError{
				Kind:       ErrorKindUncertain,
				Uncertain:  true,
				StatusCode: resp.StatusCode,
				Message:    "GitHub подтвердил запись, но ответ повреждён или превысил лимит; проверьте состояние перед повтором",
			})
		}
		return nil, resp.StatusCode, backoff.Permanent(&APIError{
			Kind:       ErrorKindHTTP,
			StatusCode: resp.StatusCode,
			Message:    "ответ GitHub API повреждён или превысил лимит размера",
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

// ToRPCError converts a GitHub APIError into a structured JSON-RPC error without leaking secrets.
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
		data := map[string]any{
			"kind":      ae.Kind,
			"uncertain": ae.Uncertain,
		}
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
