package deskclient

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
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

const defaultIdleConnTimeout = 45 * time.Second

// HTTPClientOptions configures transport security, proxy, CA bundle, and project guard behavior.
type HTTPClientOptions struct {
	Origin            string
	Remote            bool
	ExpectedProjectID string
	CACertPath        string
	Timeout           time.Duration
}

// BuildHTTPTransport creates an *http.Transport with environment proxy support,
// 45s idle connection timeout (below typical 60s ALB/nginx idle timeouts),
// and optional custom CA certificate pool (--ca-cert / VRN_CA_CERT / SSL_CERT_FILE).
func BuildHTTPTransport(caCertPath string) (*http.Transport, error) {
	base, ok := http.DefaultTransport.(*http.Transport)
	var tr *http.Transport
	if ok {
		tr = base.Clone()
	} else {
		tr = &http.Transport{}
	}
	tr.Proxy = http.ProxyFromEnvironment
	tr.IdleConnTimeout = defaultIdleConnTimeout
	tr.TLSHandshakeTimeout = 10 * time.Second
	tr.ForceAttemptHTTP2 = true

	tlsCfg, err := loadClientTLSConfig(caCertPath)
	if err != nil {
		return nil, err
	}
	if tlsCfg != nil {
		tr.TLSClientConfig = tlsCfg
	}
	return tr, nil
}

func loadClientTLSConfig(explicitPath string) (*tls.Config, error) {
	path := strings.TrimSpace(explicitPath)
	explicit := path != ""
	if path == "" {
		path = strings.TrimSpace(os.Getenv("VRN_CA_CERT"))
	}
	if path == "" {
		path = strings.TrimSpace(os.Getenv("SSL_CERT_FILE"))
	}
	if path == "" {
		return nil, nil
	}
	pemBytes, err := os.ReadFile(path)
	if err != nil {
		if explicit {
			return nil, fmt.Errorf("чтение CA-сертификата %q: %w", path, err)
		}
		return nil, nil
	}
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	if !pool.AppendCertsFromPEM(pemBytes) {
		if explicit {
			return nil, fmt.Errorf("некорректный PEM CA-сертификат в %q", path)
		}
		return nil, nil
	}
	return &tls.Config{
		RootCAs:    pool,
		MinVersion: tls.VersionTLS12,
	}, nil
}

// BuildDeskHTTPClients builds HTTP and SSE clients for a local loopback origin.
func BuildDeskHTTPClients(origin string) (*http.Client, *http.Client) {
	httpClient, streamClient, err := BuildDeskHTTPClientsWithOptions(HTTPClientOptions{Origin: origin})
	if err == nil {
		return httpClient, streamClient
	}
	noRedirect := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	fallbackTr := &http.Transport{
		Proxy:           http.ProxyFromEnvironment,
		IdleConnTimeout: defaultIdleConnTimeout,
	}
	return &http.Client{
			Timeout:       15 * time.Second,
			Transport:     newRepoGuardTransport(origin, fallbackTr),
			CheckRedirect: noRedirect,
		}, &http.Client{
			Timeout:       0,
			Transport:     newRepoGuardTransport(origin, fallbackTr.Clone()),
			CheckRedirect: noRedirect,
		}
}

// BuildDeskHTTPClientsWithOptions builds HTTP and SSE clients configured for local or remote mode.
func BuildDeskHTTPClientsWithOptions(opts HTTPClientOptions) (*http.Client, *http.Client, error) {
	tr, err := BuildHTTPTransport(opts.CACertPath)
	if err != nil {
		return nil, nil, err
	}
	streamTr := tr.Clone()
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 15 * time.Second
		if opts.Remote {
			timeout = 30 * time.Second
		}
	}
	origin := OriginFromURL(opts.Origin)
	if origin == "" {
		origin = opts.Origin
	}
	noRedirect := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	httpClient := &http.Client{
		Timeout:       timeout,
		Transport:     newRepoGuardTransportWithOptions(origin, opts.Remote, opts.ExpectedProjectID, tr),
		CheckRedirect: noRedirect,
	}
	streamClient := &http.Client{
		Timeout:       0,
		Transport:     newRepoGuardTransportWithOptions(origin, opts.Remote, opts.ExpectedProjectID, streamTr),
		CheckRedirect: noRedirect,
	}
	return httpClient, streamClient, nil
}

func Do(ctx context.Context, baseURL string, hc *http.Client, applyHeaders func(*http.Request), method, rawPath string, data []byte, bearer string) (*http.Response, error) {
	cleanBase := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if cleanBase == "" {
		return nil, errors.New("пустой базовый URL vrn-desk")
	}
	api, err := deskapi.NewClient(cleanBase, deskapi.WithHTTPClient(hc))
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
		req, err := http.NewRequestWithContext(ctx, method, cleanBase+rawPath, body)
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
