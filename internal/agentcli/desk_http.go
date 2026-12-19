package agentcli

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"vernier/internal/agentcli/deskapi"
)

var portRetryBackoffs = []time.Duration{
	150 * time.Millisecond,
	350 * time.Millisecond,
}

func buildDeskHTTPClients(origin string) (*http.Client, *http.Client) {
	noRedirect := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	httpClient := &http.Client{
		Timeout:       15 * time.Second,
		Transport:     newRepoGuardTransport(origin, &http.Transport{Proxy: nil}),
		CheckRedirect: noRedirect,
	}
	streamClient := &http.Client{
		Timeout:       0,
		Transport:     newRepoGuardTransport(origin, &http.Transport{Proxy: nil}),
		CheckRedirect: noRedirect,
	}
	return httpClient, streamClient
}

func (c *client) rebindPort(port int) {
	if c == nil || !validPort(port) {
		return
	}
	origin := fmt.Sprintf("http://127.0.0.1:%d", port)
	if c.origin == origin {
		return
	}
	if c.http != nil {
		c.http.CloseIdleConnections()
	}
	if c.stream != nil {
		c.stream.CloseIdleConnections()
	}
	c.origin = origin
	c.http, c.stream = buildDeskHTTPClients(origin)
}

func (c *client) tryReResolvePort() bool {
	if c == nil || !c.autoPort {
		return false
	}
	cwd, err := os.Getwd()
	if err != nil {
		cwd = ""
	}
	nextPort, ok := reResolveLiveClientPort(cwd, c.origin)
	if !ok {
		return false
	}
	c.rebindPort(nextPort)
	return true
}

func (c *client) doDesk(ctx context.Context, method, rawPath string, data []byte, bearer string) (*http.Response, error) {
	res, err := c.doDeskOnce(ctx, method, rawPath, data, bearer)
	if err == nil || !c.autoPort || !isConnectionRefused(err) {
		return res, err
	}
	for _, backoff := range portRetryBackoffs {
		if !c.tryReResolvePort() {
			if sleepErr := sleepWithContext(ctx, backoff); sleepErr != nil {
				return nil, sleepErr
			}
			c.tryReResolvePort()
		}
		res, err = c.doDeskOnce(ctx, method, rawPath, data, bearer)
		if err == nil || !isConnectionRefused(err) {
			return res, err
		}
	}
	return nil, err
}

func (c *client) doDeskOnce(ctx context.Context, method, rawPath string, data []byte, bearer string) (*http.Response, error) {
	api, err := deskapi.NewClient(c.origin, deskapi.WithHTTPClient(c.http))
	if err != nil {
		return nil, err
	}
	edit := func(_ context.Context, req *http.Request) error {
		c.applyHeaders(req)
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		return nil
	}
	u, err := url.Parse(rawPath)
	if err != nil {
		return nil, err
	}
	var body io.Reader
	contentType := ""
	if data != nil {
		body = bytes.NewReader(data)
		contentType = "application/json"
	}
	switch {
	case method == http.MethodGet && u.Path == "/api/state":
		return api.GetState(ctx, edit)
	case method == http.MethodGet && u.Path == "/api/revision":
		return api.GetRevision(ctx, edit)
	case method == http.MethodPost && u.Path == "/api/action":
		return api.PostActionWithBody(ctx, contentType, body, edit)
	case method == http.MethodPost && u.Path == "/api/search":
		return api.PostSearchWithBody(ctx, contentType, body, edit)
	case method == http.MethodPost && u.Path == "/api/find":
		return api.PostFindWithBody(ctx, contentType, body, edit)
	case method == http.MethodPost && u.Path == "/api/check-write":
		return api.PostCheckWriteWithBody(ctx, contentType, body, edit)
	case method == http.MethodPost && u.Path == "/api/check-outcome":
		return api.PostCheckOutcomeWithBody(ctx, contentType, body, edit)
	case method == http.MethodPost && u.Path == "/api/pair/start":
		return api.PostPairStartWithBody(ctx, contentType, body, edit)
	case method == http.MethodPost && u.Path == "/api/pair/finish":
		return api.PostPairFinishWithBody(ctx, contentType, body, edit)
	case method == http.MethodPost && u.Path == "/api/pair/abort":
		return api.PostPairAbortWithBody(ctx, contentType, body, edit)
	case method == http.MethodPost && u.Path == "/api/waves/spawn":
		return api.PostWaveSpawnWithBody(ctx, contentType, body, edit)
	case method == http.MethodGet && u.Path == "/api/hook/binding":
		params, err := hookBindingParams(u.Query())
		if err != nil {
			return nil, err
		}
		return api.GetHookBinding(ctx, params, edit)
	case method == http.MethodGet && strings.HasPrefix(u.Path, "/api/waves/"):
		return api.GetWave(ctx, strings.TrimPrefix(u.Path, "/api/waves/"), edit)
	default:
		req, err := http.NewRequestWithContext(ctx, method, c.origin+rawPath, body)
		if err != nil {
			return nil, err
		}
		if err := edit(ctx, req); err != nil {
			return nil, err
		}
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		return c.http.Do(req)
	}
}

func hookBindingParams(query url.Values) (*deskapi.GetHookBindingParams, error) {
	params := &deskapi.GetHookBindingParams{}
	if value := query.Get("task"); value != "" {
		params.Task = &value
	}
	if value := query.Get("part"); value != "" {
		params.Part = &value
	}
	if value := query.Get("worktree"); value != "" {
		params.Worktree = &value
	}
	if value := query.Get("run"); value != "" {
		run, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			return nil, err
		}
		params.Run = &run
	}
	return params, nil
}
