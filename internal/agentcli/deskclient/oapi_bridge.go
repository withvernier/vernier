package deskclient

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"time"

	"vernier/internal/agentcli/deskclient/oapigen"
)

// DefaultOpenAPIMaxResponseBytes matches the 64 MiB body cap enforced by deskclient
// before unmarshaling JSON responses from vrn-desk.
const DefaultOpenAPIMaxResponseBytes int64 = 64 << 20

// ErrOpenAPIResponseTooLarge is returned when a vrn-desk response body exceeds
// the configured pre-parse byte limit.
var ErrOpenAPIResponseTooLarge = errors.New("ответ Vernier превышает допустимый размер")

type openAPIConfig struct {
	maxResponseBytes int64
	requestEditors   []oapigen.RequestEditorFn
}

// OpenAPIOption customizes the generated oapi-codegen client bridge.
type OpenAPIOption func(*openAPIConfig)

// WithOpenAPIMaxResponseBytes overrides the maximum response body size read
// before JSON decoding. Values <= 0 keep DefaultOpenAPIMaxResponseBytes.
func WithOpenAPIMaxResponseBytes(limit int64) OpenAPIOption {
	return func(cfg *openAPIConfig) {
		if limit > 0 {
			cfg.maxResponseBytes = limit
		}
	}
}

// WithOpenAPIRequestEditor appends an additional oapi-codegen request editor
// executed after the default Desk auth and origin headers are applied.
func WithOpenAPIRequestEditor(fn oapigen.RequestEditorFn) OpenAPIOption {
	return func(cfg *openAPIConfig) {
		if fn != nil {
			cfg.requestEditors = append(cfg.requestEditors, fn)
		}
	}
}

// OpenAPIClient constructs a typed oapi-codegen ClientWithResponses bound to c's
// effective base URL, auth headers, HTTP transport, auto-port rebinding, and
// bounded response body reader.
func (c *Client) OpenAPIClient(opts ...OpenAPIOption) (*oapigen.ClientWithResponses, error) {
	if c == nil {
		return nil, errors.New("пустой клиент vrn-desk")
	}
	if c.ConfigErr != nil {
		return nil, c.ConfigErr
	}
	baseURL := c.EffectiveBaseURL()
	if baseURL == "" {
		return nil, errors.New("пустой базовый URL vrn-desk")
	}

	cfg := openAPIConfig{maxResponseBytes: DefaultOpenAPIMaxResponseBytes}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	doer := &openAPIDoer{
		client:           c,
		maxResponseBytes: cfg.maxResponseBytes,
	}
	clientOpts := make([]oapigen.ClientOption, 0, 2+len(cfg.requestEditors))
	clientOpts = append(clientOpts,
		oapigen.WithHTTPClient(doer),
		oapigen.WithRequestEditorFn(c.applyOpenAPIHeaders),
	)
	for _, editor := range cfg.requestEditors {
		clientOpts = append(clientOpts, oapigen.WithRequestEditorFn(editor))
	}
	return oapigen.NewClientWithResponses(baseURL, clientOpts...)
}

// InspectOpenAPIAuth maps HTTP 401 and remote auth-related HTTP 403 responses
// from an oapi-codegen ClientWithResponses call to ErrUnauthorized using the
// already-read response body bytes.
func (c *Client) InspectOpenAPIAuth(res *http.Response, body []byte) error {
	if res == nil {
		return nil
	}
	method, path := "", ""
	if res.Request != nil {
		method = res.Request.Method
		if res.Request.URL != nil {
			path = res.Request.URL.Path
		}
	}
	clone := *res
	clone.Body = io.NopCloser(bytes.NewReader(body))
	_, authErr := inspectAuthStatus(&clone, method, path, c != nil && c.IsRemote())
	return authErr
}

func (c *Client) applyOpenAPIHeaders(_ context.Context, req *http.Request) error {
	existingActor := req.Header.Get("X-VRN-Actor")
	c.ApplyHeaders(req)
	if existingActor != "" {
		req.Header.Set("X-VRN-Actor", existingActor)
	}
	return nil
}

type openAPIDoer struct {
	client           *Client
	maxResponseBytes int64
}

func (d *openAPIDoer) Do(req *http.Request) (*http.Response, error) {
	if d.client.ConfigErr != nil {
		return nil, d.client.ConfigErr
	}
	res, err := d.doWithPortRetry(req)
	if err != nil {
		return nil, UnwrapProjectIsolationError(err)
	}
	if res != nil && res.Body != nil && d.maxResponseBytes > 0 {
		res.Body = &limitedReadCloser{
			rc:        res.Body,
			remaining: d.maxResponseBytes,
		}
	}
	return res, nil
}

func (d *openAPIDoer) doOnce(req *http.Request) (*http.Response, error) {
	if d.client.ConfigErr != nil {
		return nil, d.client.ConfigErr
	}
	hc := d.client.HTTP
	if hc == nil {
		timeout := 15 * time.Second
		if d.client.IsRemote() {
			timeout = 30 * time.Second
		}
		var err error
		hc, err = d.client.buildEphemeralHTTPClient(timeout)
		if err != nil {
			return nil, err
		}
	}
	return hc.Do(req)
}

func (d *openAPIDoer) doWithPortRetry(req *http.Request) (*http.Response, error) {
	res, err := d.doOnce(req)
	if d.client.IsRemote() || !d.client.AutoPort || err == nil {
		return res, err
	}
	if req.Body != nil && req.GetBody == nil {
		return res, err
	}
	for _, wait := range PortRetryBackoffsFunc() {
		if !IsConnectionRefused(err) {
			break
		}
		if !d.client.TryReResolvePort() { //nolint:contextcheck // TryReResolvePort takes no context in transport.go
			if sleepErr := SleepWithContext(req.Context(), wait); sleepErr != nil {
				return nil, sleepErr
			}
			d.client.TryReResolvePort() //nolint:contextcheck // TryReResolvePort takes no context in transport.go
		}
		retryReq, cloneErr := d.cloneReboundRequest(req)
		if cloneErr != nil {
			return nil, cloneErr
		}
		res, err = d.doOnce(retryReq)
		if err == nil {
			return res, nil
		}
	}
	if errors.Is(err, ErrProjectIsolationMismatch) && d.client.tryReResolvePort(true) { //nolint:contextcheck // tryReResolvePort takes no context in transport.go
		retryReq, cloneErr := d.cloneReboundRequest(req)
		if cloneErr != nil {
			return nil, cloneErr
		}
		return d.doOnce(retryReq)
	}
	return res, err
}

func (d *openAPIDoer) cloneReboundRequest(orig *http.Request) (*http.Request, error) {
	cloned := orig.Clone(orig.Context())
	if orig.GetBody != nil {
		body, err := orig.GetBody()
		if err != nil {
			return nil, err
		}
		cloned.Body = body
	}
	if base, err := url.Parse(d.client.EffectiveBaseURL()); err == nil && base.Host != "" {
		cloned.URL.Scheme = base.Scheme
		cloned.URL.Host = base.Host
		cloned.Host = base.Host
	}
	if origin := d.client.EffectiveOrigin(); origin != "" {
		cloned.Header.Set("Origin", origin)
	}
	if d.client.Bearer != "" {
		cloned.Header.Set("Authorization", "Bearer "+d.client.Bearer)
	}
	return cloned, nil
}

type limitedReadCloser struct {
	rc        io.ReadCloser
	remaining int64
	exceeded  bool
}

func (l *limitedReadCloser) Read(p []byte) (int, error) {
	if l.exceeded {
		return 0, ErrOpenAPIResponseTooLarge
	}
	if len(p) == 0 {
		return 0, nil
	}
	if l.remaining <= 0 {
		var probe [1]byte
		n, err := l.rc.Read(probe[:])
		if n > 0 {
			l.exceeded = true
			return 0, ErrOpenAPIResponseTooLarge
		}
		return 0, err
	}
	if int64(len(p)) > l.remaining {
		p = p[:l.remaining]
	}
	n, err := l.rc.Read(p)
	l.remaining -= int64(n)
	return n, err
}

func (l *limitedReadCloser) Close() error {
	return l.rc.Close()
}
