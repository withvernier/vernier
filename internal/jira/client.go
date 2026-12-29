// Package jira posts a single approved comment via Jira Server/Data Center REST v2.
package jira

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
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/cenkalti/backoff/v5"

	"vernier/internal/runtimeconfig"
)

const (
	maxComment  = 16 << 10
	maxResponse = 128 << 10

	// DefaultRetryMaxTries bounds total attempts for strictly idempotent pre-write / 429 / 503 failures.
	DefaultRetryMaxTries uint = 3
	// DefaultRetryInitialInterval is the initial exponential backoff delay.
	DefaultRetryInitialInterval = 150 * time.Millisecond
	// DefaultRetryMaxInterval caps individual exponential backoff intervals.
	DefaultRetryMaxInterval = 1 * time.Second
	// DefaultRetryMaxElapsedTime bounds the total time budget across retries.
	DefaultRetryMaxElapsedTime = 8 * time.Second

	maxRetryAfterSeconds = 3
)

var (
	issueKey    = regexp.MustCompile(`^[A-Z][A-Z0-9_]+-[1-9][0-9]*$`)
	commentID   = regexp.MustCompile(`^[1-9][0-9]*$`)
	bearer      = regexp.MustCompile(`^[A-Za-z0-9._~+/-]+=*$`)
	contextPath = regexp.MustCompile(`^(/[A-Za-z0-9._~-]+)*$`)
)

// RetryConfig tunes bounded exponential backoff for strictly safe Jira retries.
// Zero values fall back to safe defaults.
type RetryConfig struct {
	MaxTries        uint
	InitialInterval time.Duration
	MaxInterval     time.Duration
	MaxElapsedTime  time.Duration
}

type retryAfterMessageError struct {
	msg        string
	retryAfter error
}

func (e *retryAfterMessageError) Error() string { return e.msg }
func (e *retryAfterMessageError) Unwrap() error { return e.retryAfter }

// Client holds one Jira destination and credentials for a server-side request.
type Client struct {
	base  string
	token string
	http  *http.Client

	mu    sync.RWMutex
	retry RetryConfig
}

// Config holds validated Jira endpoint, credentials, and HTTP/retry settings
// injected from the centralized configuration loader.
type Config struct {
	BaseURL     string
	Token       string
	Timeout     time.Duration
	RetryBudget time.Duration
}

// ConfigFromRuntime builds a Jira Config from preloaded runtimeconfig.Integrations
// and an optional lookup function for VRN_JIRA_URL and VRN_JIRA_TOKEN.
func ConfigFromRuntime(integrations runtimeconfig.Integrations, lookup func(string) string) Config {
	var base, token string
	if lookup != nil {
		base = lookup("VRN_JIRA_URL")
		token = lookup("VRN_JIRA_TOKEN")
	}
	return Config{
		BaseURL:     base,
		Token:       token,
		Timeout:     integrations.JiraTimeout,
		RetryBudget: integrations.JiraRetryBudget,
	}
}

func validateClientEndpointAndToken(base, token string) (string, error) {
	u, err := url.Parse(base)
	if err != nil || u.Hostname() == "" || u.User != nil || strings.ContainsAny(base, "?#%\\") ||
		(u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "::1"))) {
		return "", errors.New("укажите HTTPS-адрес Jira без учётных данных и параметров")
	}
	u.Path = strings.TrimSuffix(u.Path, "/")
	if u.Path != "" && (!contextPath.MatchString(u.Path) || u.JoinPath().Path != u.Path) {
		return "", errors.New("некорректный базовый путь Jira")
	}
	if !bearer.MatchString(token) {
		return "", errors.New("укажите корректный VRN_JIRA_TOKEN")
	}
	return u.String(), nil
}

// New constructs a Jira Client from explicit configuration.
// Returns nil, nil when both BaseURL and Token are empty.
func New(cfg Config) (*Client, error) {
	if cfg.BaseURL == "" && cfg.Token == "" {
		return nil, nil
	}
	normalizedURL, err := validateClientEndpointAndToken(cfg.BaseURL, cfg.Token)
	if err != nil {
		return nil, err
	}
	defaults := runtimeconfig.Defaults().Integrations
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = defaults.JiraTimeout
	}
	retryBudget := cfg.RetryBudget
	if retryBudget <= 0 {
		retryBudget = defaults.JiraRetryBudget
	}
	return &Client{
		base: normalizedURL, token: cfg.Token,
		retry: RetryConfig{MaxElapsedTime: retryBudget},
		http: &http.Client{
			Timeout: timeout,
			Transport: &http.Transport{
				MaxResponseHeaderBytes: 32 << 10,
				IdleConnTimeout:        30 * time.Second,
			},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

func loadIntegrationsConfig() (runtimeconfig.Integrations, error) {
	if snap := runtimeconfig.CurrentSnapshot(); snap != nil {
		return snap.Config.Integrations, nil
	}
	rc, err := runtimeconfig.Load()
	if err != nil {
		return runtimeconfig.Integrations{}, err
	}
	return rc.Integrations, nil
}

// FromLookup loads Jira configuration via runtimeconfig and the provided lookup function.
// Returns nil, nil when neither VRN_JIRA_URL nor VRN_JIRA_TOKEN is configured.
func FromLookup(lookup func(string) string) (*Client, error) {
	if lookup == nil {
		return nil, nil
	}
	base := lookup("VRN_JIRA_URL")
	token := lookup("VRN_JIRA_TOKEN")
	if base == "" && token == "" {
		return nil, nil
	}
	if _, err := validateClientEndpointAndToken(base, token); err != nil {
		return nil, err
	}
	integrations, err := loadIntegrationsConfig()
	if err != nil {
		return nil, err
	}
	return New(Config{
		BaseURL:     base,
		Token:       token,
		Timeout:     integrations.JiraTimeout,
		RetryBudget: integrations.JiraRetryBudget,
	})
}

// FromEnv returns nil, nil when neither Jira setting is configured.
func FromEnv() (*Client, error) {
	return FromLookup(os.Getenv)
}

// BaseURL identifies the Jira instance to display before consent.
func (c *Client) BaseURL() string { return c.base }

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

// ValidIssue accepts canonical issue keys only. IDs, paths and JQL are excluded.
func ValidIssue(key string) bool { return len(key) <= 128 && issueKey.MatchString(key) }

// ValidateComment checks the exact values that the user is about to approve.
func ValidateComment(issue, body string) error {
	if !ValidIssue(issue) {
		return errors.New("укажите ключ задачи Jira, например PROJ-123")
	}
	if len(body) > maxComment || !utf8.ValidString(body) || strings.ContainsRune(body, 0) || strings.TrimSpace(body) == "" {
		return errors.New("комментарий Jira должен содержать текст UTF-8 объёмом до 16 КиБ")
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
		return "", errors.New("Jira не настроена")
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
		return "", errors.New("не удалось подготовить комментарий Jira")
	}
	endpoint := c.base + "/rest/api/2/issue/" + url.PathEscape(issue) + "/comment"

	cfg := c.retryConfig()
	ctx, cancel := context.WithTimeout(ctx, cfg.MaxElapsedTime)
	defer cancel()
	exp := backoff.NewExponentialBackOff()
	exp.InitialInterval = cfg.InitialInterval
	exp.MaxInterval = cfg.MaxInterval

	id, err := backoff.Retry(ctx, func() (string, error) {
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
			return "", backoff.Permanent(errors.New("не удалось подготовить запрос Jira"))
		}
		req.GetBody = nil
		req.Header.Set("Authorization", "Bearer "+c.token)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")

		resp, doErr := c.http.Do(req)
		if doErr != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return "", backoff.Permanent(ctxErr)
			}
			safeErr := errors.New("нет подтверждения отправки комментария Jira")
			// Retry ONLY if zero bytes of the request were transmitted (pre-write failure).
			if !wroteRequest.Load() {
				return "", safeErr
			}
			return "", backoff.Permanent(safeErr)
		}

		if resp.StatusCode == http.StatusTooManyRequests {
			retryAfterHeader := resp.Header.Get("Retry-After")
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
			resp.Body.Close()
			msg := fmt.Sprintf("Jira не подтвердила создание комментария (HTTP %d)", resp.StatusCode)
			if sec, ok := parseRetryAfterSeconds(retryAfterHeader); ok {
				return "", &retryAfterMessageError{
					msg:        msg,
					retryAfter: backoff.RetryAfter(sec),
				}
			}
			return "", errors.New(msg)
		}

		if resp.StatusCode == http.StatusServiceUnavailable {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
			resp.Body.Close()
			return "", fmt.Errorf("Jira не подтвердила создание комментария (HTTP %d)", resp.StatusCode)
		}

		defer resp.Body.Close()
		if resp.StatusCode != http.StatusCreated {
			return "", backoff.Permanent(fmt.Errorf("Jira не подтвердила создание комментария (HTTP %d)", resp.StatusCode))
		}

		data, readErr := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
		var result struct {
			ID json.Number `json:"id"`
		}
		if readErr != nil || len(data) > maxResponse || json.Unmarshal(data, &result) != nil || !commentID.MatchString(result.ID.String()) || len(result.ID) > 32 {
			return "", backoff.Permanent(errors.New("Jira сообщила о создании комментария, проверьте его идентификатор перед повтором"))
		}
		return result.ID.String(), nil
	}, backoff.WithBackOff(exp), backoff.WithMaxTries(cfg.MaxTries), backoff.WithMaxElapsedTime(cfg.MaxElapsedTime))

	if err != nil {
		var perm *backoff.PermanentError
		if errors.As(err, &perm) {
			err = perm.Unwrap()
		}
		return "", err
	}
	return id, nil
}
