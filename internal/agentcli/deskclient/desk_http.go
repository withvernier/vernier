package deskclient

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"vernier/internal/agentcli/deskapi"
)

func BuildDeskHTTPClients(origin string) (*http.Client, *http.Client) {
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

func Do(ctx context.Context, origin string, hc *http.Client, applyHeaders func(*http.Request), method, rawPath string, data []byte, bearer string) (*http.Response, error) {
	api, err := deskapi.NewClient(origin, deskapi.WithHTTPClient(hc))
	if err != nil {
		return nil, err
	}
	edit := func(_ context.Context, req *http.Request) error {
		applyHeaders(req)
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
	case method == http.MethodGet && u.Path == "/api/state" && u.RawQuery == "":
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
		req, err := http.NewRequestWithContext(ctx, method, origin+rawPath, body)
		if err != nil {
			return nil, err
		}
		if err := edit(ctx, req); err != nil {
			return nil, err
		}
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		return hc.Do(req)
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
