// Package jira implements the out-of-process Vernier Jira plugin (REST v2 PAT
// comment publishing and inbound Jira -> Signal v1 mapping).
package jira

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/cenkalti/backoff/v5"

	"vernier/pkg/pluginapi"
)

//go:embed manifest.json
var embeddedManifestJSON []byte

const (
	maxComment             = 16 << 10
	maxResponse            = 128 << 10
	maxResponseHeaderBytes = 32 << 10
	maxSecretsFDBytes      = 64 << 10

	// DefaultTimeout bounds one Jira HTTP request.
	DefaultTimeout = 15 * time.Second

	// DefaultRetryMaxTries bounds total attempts for strictly idempotent pre-write / 429 / 503 failures.
	DefaultRetryMaxTries uint = 3
	// DefaultRetryInitialInterval is the initial exponential backoff delay.
	DefaultRetryInitialInterval = 150 * time.Millisecond
	// DefaultRetryMaxInterval caps individual exponential backoff intervals.
	DefaultRetryMaxInterval = 1 * time.Second
	// DefaultRetryMaxElapsedTime bounds the total time budget across retries.
	DefaultRetryMaxElapsedTime = 8 * time.Second

	maxRetryAfterSeconds = 3

	// MethodSignalMapJira maps an inbound Jira comment or deletion into a Signal v1 envelope.
	MethodSignalMapJira = "signal/map_jira"

	// ErrorKind values attached to structured PublishError and JSON-RPC error data.
	ErrorKindValidation = "validation"
	ErrorKindPreWrite   = "pre_write"
	ErrorKindHTTP       = "http"
	ErrorKindUncertain  = "uncertain"
)

var (
	issueKeyRe    = regexp.MustCompile(`^[A-Z][A-Z0-9_]+-[1-9][0-9]*$`)
	commentIDRe   = regexp.MustCompile(`^[1-9][0-9]*$`)
	bearerRe      = regexp.MustCompile(`^[A-Za-z0-9._~+/-]+=*$`)
	contextPathRe = regexp.MustCompile(`^(/[A-Za-z0-9._~-]+)*$`)
)

// LoadManifest parses and validates the embedded Manifest v1 JSON.
func LoadManifest() (pluginapi.Manifest, error) {
	return pluginapi.ParseManifest(embeddedManifestJSON)
}

// RetryConfig tunes bounded exponential backoff for strictly safe Jira retries.
// Zero values fall back to safe defaults.
type RetryConfig struct {
	MaxTries        uint
	InitialInterval time.Duration
	MaxInterval     time.Duration
	MaxElapsedTime  time.Duration
}

// ClientConfig configures a Jira REST v2 PAT client.
type ClientConfig struct {
	BaseURL     string
	APIToken    string
	CACertPEM   string
	Timeout     time.Duration
	RetryBudget time.Duration
}

// PublishError classifies a comment publish failure without leaking secrets or request data.
// Uncertain == true signals that request bytes were already transmitted (or 201 had an invalid body)
// so Vernier Core MUST keep status='unknown' and NEVER auto-retry.
type PublishError struct {
	Kind       string `json:"kind"`
	Uncertain  bool   `json:"uncertain"`
	StatusCode int    `json:"status_code,omitempty"`
	Message    string `json:"-"`
	Cause      error  `json:"-"`
}

// Error returns a redacted, secret-safe error message.
func (e *PublishError) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

// Unwrap exposes the underlying cause (such as context.Canceled) when present.
func (e *PublishError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// IsUncertain reports whether err indicates an uncertain post-write publish outcome.
func IsUncertain(err error) bool {
	var pe *PublishError
	return errors.As(err, &pe) && pe.Uncertain
}

type retryAfterMessageError struct {
	msg        string
	statusCode int
	retryAfter error
}

func (e *retryAfterMessageError) Error() string { return e.msg }
func (e *retryAfterMessageError) Unwrap() error { return e.retryAfter }

// Client holds one validated Jira destination and PAT credential for REST v2 calls.
type Client struct {
	base     string
	basePath string
	token    string
	http     *http.Client

	mu    sync.RWMutex
	retry RetryConfig
}

// NewClient validates cfg and builds a Jira REST v2 client.
func NewClient(cfg ClientConfig) (*Client, error) {
	base := strings.TrimSpace(cfg.BaseURL)
	token := cfg.APIToken
	u, err := url.Parse(base)
	if err != nil || u.Hostname() == "" || u.User != nil || strings.ContainsAny(base, "?#%\\") ||
		(u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "::1"))) {
		return nil, errors.New("укажите HTTPS-адрес Jira без учётных данных и параметров")
	}
	u.Path = strings.TrimSuffix(u.Path, "/")
	if u.Path != "" && (!contextPathRe.MatchString(u.Path) || u.JoinPath().Path != u.Path) {
		return nil, errors.New("некорректный базовый путь Jira")
	}
	if !bearerRe.MatchString(token) {
		return nil, errors.New("укажите корректный api_token для Jira")
	}
	tlsCfg, err := pluginapi.BuildTLSConfig(cfg.CACertPEM)
	if err != nil {
		return nil, fmt.Errorf("некорректный ca_cert_pem для Jira: %w", err)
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
		base:     u.String(),
		basePath: u.Path,
		token:    token,
		retry:    RetryConfig{MaxElapsedTime: retryBudget},
		http: &http.Client{
			Timeout: timeout,
			Transport: &http.Transport{
				MaxResponseHeaderBytes: maxResponseHeaderBytes,
				IdleConnTimeout:        30 * time.Second,
				TLSClientConfig:        tlsCfg,
			},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

// BaseURL returns the normalized Jira base URL without trailing slash.
func (c *Client) BaseURL() string {
	if c == nil {
		return ""
	}
	return c.base
}

// BasePath returns the normalized optional context path (e.g. "/jira" or "").
func (c *Client) BasePath() string {
	if c == nil {
		return ""
	}
	return c.basePath
}

// CommentURL builds a browser link for a published Jira comment.
func (c *Client) CommentURL(issue, id string) string {
	if c == nil || c.base == "" || !ValidIssue(issue) || !commentIDRe.MatchString(id) {
		return ""
	}
	return c.base + "/browse/" + url.PathEscape(issue) + "?focusedCommentId=" + id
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

// ValidIssue accepts canonical Jira issue keys only. IDs, paths and JQL are excluded.
func ValidIssue(key string) bool { return len(key) <= 128 && issueKeyRe.MatchString(key) }

// ValidateComment checks the exact values approved for publication.
func ValidateComment(issue, body string) error {
	if !ValidIssue(issue) {
		return &PublishError{
			Kind:    ErrorKindValidation,
			Message: "укажите ключ задачи Jira, например PROJ-123",
		}
	}
	if len(body) > maxComment || !utf8.ValidString(body) || strings.ContainsRune(body, 0) || strings.TrimSpace(body) == "" {
		return &PublishError{
			Kind:    ErrorKindValidation,
			Message: "комментарий Jira должен содержать текст UTF-8 объёмом до 16 КиБ",
		}
	}
	return nil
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

// PostComment never follows redirects and only retries strictly idempotent failures
// (pre-write connection errors before request transmission, HTTP 429, or HTTP 503).
// Any post-write error, redirect, 4xx, HTTP 500, or invalid 201 fails immediately without retrying.
func (c *Client) PostComment(ctx context.Context, issue, body string) (string, error) {
	if c == nil || c.http == nil {
		return "", &PublishError{Kind: ErrorKindValidation, Message: "Jira не настроена"}
	}
	if err := ValidateComment(issue, body); err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	payload, err := json.Marshal(struct {
		Body string `json:"body"`
	}{body})
	if err != nil {
		return "", &PublishError{Kind: ErrorKindValidation, Message: "не удалось подготовить комментарий Jira"}
	}
	endpoint := c.base + "/rest/api/2/issue/" + url.PathEscape(issue) + "/comment"

	cfg := c.retryConfig()
	ctx, cancel := context.WithTimeout(ctx, cfg.MaxElapsedTime)
	defer cancel()
	exp := backoff.NewExponentialBackOff()
	exp.InitialInterval = cfg.InitialInterval
	exp.MaxInterval = cfg.MaxInterval

	id, err := backoff.Retry(ctx, func() (string, error) {
		return c.postCommentAttempt(ctx, endpoint, payload)
	}, backoff.WithBackOff(exp), backoff.WithMaxTries(cfg.MaxTries), backoff.WithMaxElapsedTime(cfg.MaxElapsedTime))

	if err != nil {
		return "", normalizePostError(err)
	}
	return id, nil
}

func (c *Client) postCommentAttempt(ctx context.Context, endpoint string, payload []byte) (string, error) {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return "", backoff.Permanent(ctxErr)
	}

	var wroteRequest atomic.Bool
	trace := &httptrace.ClientTrace{
		WroteHeaders: func() { wroteRequest.Store(true) },
		WroteRequest: func(httptrace.WroteRequestInfo) { wroteRequest.Store(true) },
	}
	reqCtx := httptrace.WithClientTrace(ctx, trace)

	req, reqErr := http.NewRequestWithContext(reqCtx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if reqErr != nil {
		return "", backoff.Permanent(&PublishError{
			Kind:    ErrorKindPreWrite,
			Message: "не удалось подготовить запрос Jira",
		})
	}
	req.GetBody = nil
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, doErr := c.http.Do(req)
	if doErr != nil {
		return "", classifyDoError(ctx, wroteRequest.Load())
	}
	return handleCommentResponse(resp)
}

func classifyDoError(ctx context.Context, wrote bool) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		if wrote {
			return backoff.Permanent(&PublishError{
				Kind:      ErrorKindUncertain,
				Uncertain: true,
				Message:   "нет подтверждения отправки комментария Jira",
				Cause:     ctxErr,
			})
		}
		return backoff.Permanent(ctxErr)
	}
	if !wrote {
		return &PublishError{
			Kind:    ErrorKindPreWrite,
			Message: "нет подтверждения отправки комментария Jira",
		}
	}
	return backoff.Permanent(&PublishError{
		Kind:      ErrorKindUncertain,
		Uncertain: true,
		Message:   "нет подтверждения отправки комментария Jira",
	})
}

func handleCommentResponse(resp *http.Response) (string, error) {
	if resp.StatusCode == http.StatusTooManyRequests {
		retryAfterHeader := resp.Header.Get("Retry-After")
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
		resp.Body.Close()
		msg := fmt.Sprintf("Jira не подтвердила создание комментария (HTTP %d)", resp.StatusCode)
		if sec, ok := parseRetryAfterSeconds(retryAfterHeader); ok {
			return "", &retryAfterMessageError{
				msg:        msg,
				statusCode: resp.StatusCode,
				retryAfter: backoff.RetryAfter(sec),
			}
		}
		return "", &PublishError{Kind: ErrorKindHTTP, StatusCode: resp.StatusCode, Message: msg}
	}

	if resp.StatusCode == http.StatusServiceUnavailable {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
		resp.Body.Close()
		return "", &PublishError{
			Kind:       ErrorKindHTTP,
			StatusCode: resp.StatusCode,
			Message:    fmt.Sprintf("Jira не подтвердила создание комментария (HTTP %d)", resp.StatusCode),
		}
	}

	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
		return "", backoff.Permanent(&PublishError{
			Kind:       ErrorKindHTTP,
			StatusCode: resp.StatusCode,
			Message:    fmt.Sprintf("Jira не подтвердила создание комментария (HTTP %d)", resp.StatusCode),
		})
	}

	data, readErr := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	var result struct {
		ID json.Number `json:"id"`
	}
	if readErr != nil || len(data) > maxResponse || json.Unmarshal(data, &result) != nil || !commentIDRe.MatchString(result.ID.String()) || len(result.ID) > 32 {
		return "", backoff.Permanent(&PublishError{
			Kind:       ErrorKindUncertain,
			Uncertain:  true,
			StatusCode: resp.StatusCode,
			Message:    "Jira сообщила о создании комментария, проверьте его идентификатор перед повтором",
		})
	}
	return result.ID.String(), nil
}

func normalizePostError(err error) error {
	var perm *backoff.PermanentError
	if errors.As(err, &perm) {
		err = perm.Unwrap()
	}
	var ra *retryAfterMessageError
	if errors.As(err, &ra) {
		return &PublishError{
			Kind:       ErrorKindHTTP,
			StatusCode: ra.statusCode,
			Message:    ra.msg,
		}
	}
	return err
}

// ToRPCError converts a Jira publish error into a structured JSON-RPC error
// carrying {"uncertain": true|false, "kind": "..."} without leaking secrets.
func ToRPCError(err error) *pluginapi.RPCError {
	if err == nil {
		return nil
	}
	var pe *PublishError
	if errors.As(err, &pe) {
		code := pluginapi.ErrCodeUnavailable
		if pe.Kind == ErrorKindValidation {
			code = pluginapi.ErrCodeInvalidParams
		}
		data := map[string]any{
			"kind":      pe.Kind,
			"uncertain": pe.Uncertain,
		}
		if pe.StatusCode > 0 {
			data["status_code"] = pe.StatusCode
		}
		return pluginapi.NewRPCErrorWithData(code, pe.Message, data)
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return pluginapi.NewRPCErrorWithData(pluginapi.ErrCodeTimeout, err.Error(), map[string]any{
			"kind":      ErrorKindPreWrite,
			"uncertain": false,
		})
	}
	return pluginapi.NewRPCError(pluginapi.ErrCodeInternal, err.Error())
}

// ReadSecretsFD3 reads one-shot JSON secrets from file descriptor 3 when the
// Vernier host sets VRN_SECRETS_FD=3. When unset, it returns nil, nil.
func ReadSecretsFD3() (map[string]string, error) {
	if strings.TrimSpace(os.Getenv("VRN_SECRETS_FD")) != "3" {
		return nil, nil
	}
	f := os.NewFile(3, "vrn-secrets-fd3")
	if f == nil {
		return nil, errors.New("secrets fd:3 is unavailable")
	}
	defer f.Close()
	return ReadSecretsFromReader(f)
}

// ReadSecretsFromReader parses a bounded JSON map[string]string secrets payload.
func ReadSecretsFromReader(r io.Reader) (map[string]string, error) {
	if r == nil {
		return nil, nil
	}
	data, err := io.ReadAll(io.LimitReader(r, maxSecretsFDBytes+1))
	if err != nil {
		return nil, errors.New("failed to read secrets stream")
	}
	if len(data) > maxSecretsFDBytes {
		return nil, errors.New("secrets payload exceeds max size")
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, nil
	}
	var secrets map[string]string
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&secrets); err != nil {
		return nil, errors.New("invalid secrets JSON payload")
	}
	return secrets, nil
}

// ConfigFromInit extracts Jira ClientConfig from validated pluginapi.InitContext
// and optional fd:3 secrets. Secrets are never read from plaintext Config or env.
func ConfigFromInit(init pluginapi.InitContext, fdSecrets map[string]string) (ClientConfig, error) {
	rawURL, _ := init.Config["base_url"].(string)
	caCertPEM, err := pluginapi.ExtractCACertPEM(init.Config)
	if err != nil {
		return ClientConfig{}, err
	}
	token := init.Secrets["api_token"]
	if token == "" && fdSecrets != nil {
		token = fdSecrets["api_token"]
	}
	timeout := DefaultTimeout
	if secs, ok := extractPositiveInt(init.Config["timeout_seconds"]); ok {
		timeout = time.Duration(secs) * time.Second
	}
	retryBudget := DefaultRetryMaxElapsedTime
	if secs, ok := extractPositiveInt(init.Config["retry_budget_seconds"]); ok {
		retryBudget = time.Duration(secs) * time.Second
	}
	return ClientConfig{
		BaseURL:     rawURL,
		APIToken:    token,
		CACertPEM:   caCertPEM,
		Timeout:     timeout,
		RetryBudget: retryBudget,
	}, nil
}

func extractPositiveInt(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, n > 0
	case int64:
		return int(n), n > 0
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) || math.Trunc(n) != n || n <= 0 {
			return 0, false
		}
		return int(n), true
	case json.Number:
		i, err := n.Int64()
		return int(i), err == nil && i > 0
	default:
		return 0, false
	}
}
