package plugindesk

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"reflect"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"vernier/internal/desk/deskkit"
	"vernier/internal/plugins"
)

// PluginListResponse is returned by GET /api/plugins.
type PluginListResponse struct {
	Plugins []PluginInfo `json:"plugins"`
}

// PluginTrustRequest is the optional JSON body for POST /api/plugins/{id}/trust.
type PluginTrustRequest struct {
	BinarySHA256       string `json:"binary_sha256,omitempty"`
	ConfigSchemaSHA256 string `json:"config_schema_sha256,omitempty"`
	ToolSchemaSHA256   string `json:"tool_schema_sha256,omitempty"`
}

// PluginHealthTestResponse is returned by POST /api/plugins/{id}/test.
type PluginHealthTestResponse struct {
	OK        bool   `json:"ok"`
	Status    string `json:"status"`
	LatencyMS int64  `json:"latency_ms"`
	Detail    string `json:"detail,omitempty"`
}

// PluginSecretPutRequest is the JSON body for PUT /api/plugins/{id}/secrets/{key}.
type PluginSecretPutRequest struct {
	Value string `json:"value"`
}

// PluginSecretStatusResponse is returned by PUT and DELETE /api/plugins/{id}/secrets/{key}.
type PluginSecretStatusResponse struct {
	Key        string `json:"key"`
	Configured bool   `json:"configured"`
	UpdatedAt  string `json:"updated_at,omitempty"`
}

// PluginToolCallRequest is the JSON body for POST .../plugins/{id}/tools/call.
type PluginToolCallRequest = toolCallHTTPRequest

// PluginSourceFetchRequest is the JSON body for POST .../plugins/{id}/sources/fetch.
type PluginSourceFetchRequest = sourceFetchHTTPRequest

type (
	pluginIDInput struct {
		ID string `path:"id" doc:"Plugin identifier"`
	}
	pluginIDRawBodyInput struct {
		ID      string `path:"id" doc:"Plugin identifier"`
		RawBody []byte `contentType:"application/json"`
	}
	pluginSecretPathInput struct {
		ID  string `path:"id" doc:"Plugin identifier"`
		Key string `path:"key" doc:"Secret key declared in plugin manifest"`
	}
	pluginSecretPutInput struct {
		ID      string `path:"id" doc:"Plugin identifier"`
		Key     string `path:"key" doc:"Secret key declared in plugin manifest"`
		RawBody []byte `contentType:"application/json"`
	}
	pluginSourcesListInput struct {
		ID     string `path:"id" doc:"Plugin identifier"`
		Prefix string `query:"prefix" doc:"Optional source prefix filter"`
		Cursor string `query:"cursor" doc:"Pagination cursor"`
		Limit  string `query:"limit" doc:"Maximum items to return"`
	}
	pluginListOutput        struct{ Body PluginListResponse }
	pluginInfoOutput        struct{ Body PluginInfo }
	pluginHealthTestOutput  struct{ Body PluginHealthTestResponse }
	pluginSecretOutput      struct{ Body PluginSecretStatusResponse }
	pluginToolsListOutput   struct{ Body PluginToolsListResponse }
	pluginToolCallOutput    struct{ Body plugins.ToolCallOutcome }
	pluginSourcesListOutput struct{ Body plugins.SourceListOutcome }
	pluginSourceFetchOutput struct{ Body plugins.SourceFetchOutcome }
)

// RegisterAPI mounts all JSON /api/plugins/* and /api/agent/plugins/* routes on Huma v2.
func RegisterAPI(api huma.API, resolve func() (*Runtime, error)) {
	registerPluginAdminAPI(api, resolve)
	registerPluginSecretAPI(api, resolve)
	registerPluginToolsAPI(api, resolve, "/api/plugins/{id}", "plugin", false)
	registerPluginToolsAPI(api, resolve, "/api/agent/plugins/{id}", "agent-plugin", true)
}

func registerPluginAdminAPI(api huma.API, resolve func() (*Runtime, error)) {
	errs := []int{http.StatusBadRequest, http.StatusForbidden, http.StatusNotFound, http.StatusConflict, http.StatusServiceUnavailable, http.StatusInternalServerError}
	huma.Register(api, huma.Operation{
		OperationID: "list-plugins", Method: http.MethodGet, Path: "/api/plugins",
		Summary: "List discovered plugins with status, config, and secret status (operator-only)",
		Errors:  errs,
	}, func(_ context.Context, _ *struct{}) (*pluginListOutput, error) {
		rt, err := resolve()
		if err != nil {
			return nil, pluginErrToHuma(err)
		}
		items := make([]PluginInfo, 0)
		for _, st := range rt.reg.List() {
			items = append(items, rt.buildInfo(st))
		}
		return &pluginListOutput{Body: PluginListResponse{Plugins: items}}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-plugin", Method: http.MethodGet, Path: "/api/plugins/{id}",
		Summary: "Read a single plugin's status, config schema, and secret metadata (operator-only)",
		Errors:  errs,
	}, func(_ context.Context, in *pluginIDInput) (*pluginInfoOutput, error) {
		rt, st, err := resolvePluginStatus(resolve, in.ID)
		if err != nil {
			return nil, err
		}
		return &pluginInfoOutput{Body: rt.buildInfo(st)}, nil
	})

	for _, op := range []struct {
		id, path, sum string
		fn            func(*Runtime, plugins.PluginStatus, http.ResponseWriter, *http.Request)
	}{
		{"enable-plugin", "/api/plugins/{id}/enable", "Enable a trusted plugin (operator-only)", handleToggle},
		{"disable-plugin", "/api/plugins/{id}/disable", "Disable a plugin (operator-only)", handleToggle},
	} {
		huma.Register(api, huma.Operation{
			OperationID: op.id, Method: http.MethodPost, Path: op.path, Summary: op.sum, Errors: errs,
		}, func(ctx context.Context, in *pluginIDInput) (*pluginInfoOutput, error) {
			return invokePluginInfoOp(ctx, resolve, in.ID, http.MethodPost, strings.Replace(op.path, "{id}", url.PathEscape(in.ID), 1), nil, op.fn)
		})
	}

	trustReqBody := &huma.RequestBody{}
	huma.Register(api, huma.Operation{
		OperationID: "trust-plugin", Method: http.MethodPost, Path: "/api/plugins/{id}/trust",
		Summary:      "Pin and trust a plugin binary, config schema, and permissions (operator-only)",
		MaxBodyBytes: maxPluginRequestBodyBytes, SkipValidateBody: true,
		RequestBody: trustReqBody,
		Errors:      errs,
	}, func(ctx context.Context, in *pluginIDRawBodyInput) (*pluginInfoOutput, error) {
		return invokePluginInfoOp(ctx, resolve, in.ID, http.MethodPost, "/api/plugins/"+url.PathEscape(in.ID)+"/trust", in.RawBody, handleTrust)
	})
	trustReqBody.Content["application/json"].Schema = api.OpenAPI().Components.Schemas.Schema(reflect.TypeFor[PluginTrustRequest](), true, "PluginTrustRequest")
	trustReqBody.Required = false

	huma.Register(api, huma.Operation{
		OperationID: "test-plugin", Method: http.MethodPost, Path: "/api/plugins/{id}/test",
		Summary: "Run a health check against a plugin (operator-only)", Errors: errs,
	}, func(ctx context.Context, in *pluginIDInput) (*pluginHealthTestOutput, error) {
		rt, st, err := resolvePluginStatus(resolve, in.ID)
		if err != nil {
			return nil, err
		}
		rec := invokePluginHandler(ctx, http.MethodPost, "/api/plugins/"+url.PathEscape(in.ID)+"/test", nil, nil, nil, func(w http.ResponseWriter, r *http.Request) {
			handleTest(rt, st, w, r)
		})
		if rec.status >= http.StatusBadRequest {
			return nil, pluginBufferToHumaErr(rec)
		}
		var out PluginHealthTestResponse
		if err := json.Unmarshal(rec.body.Bytes(), &out); err != nil {
			return nil, huma.Error500InternalServerError(deskkit.InternalAPIErrorMessage)
		}
		return &pluginHealthTestOutput{Body: out}, nil
	})

	cfgReqBody := &huma.RequestBody{}
	huma.Register(api, huma.Operation{
		OperationID: "patch-plugin-config", Method: http.MethodPatch, Path: "/api/plugins/{id}/config",
		Summary:      "Patch non-secret plugin configuration fields (operator-only)",
		MaxBodyBytes: maxPluginRequestBodyBytes, SkipValidateBody: true,
		RequestBody: cfgReqBody,
		Errors:      errs,
	}, func(ctx context.Context, in *pluginIDRawBodyInput) (*pluginInfoOutput, error) {
		return invokePluginInfoOp(ctx, resolve, in.ID, http.MethodPatch, "/api/plugins/"+url.PathEscape(in.ID)+"/config", in.RawBody, handleConfigPatch)
	})
	cfgReqBody.Content["application/json"].Schema = api.OpenAPI().Components.Schemas.Schema(reflect.TypeFor[map[string]any](), true, "PluginConfigPatchRequest")
	cfgReqBody.Required = false
}

func registerPluginSecretAPI(api huma.API, resolve func() (*Runtime, error)) {
	errs := []int{http.StatusBadRequest, http.StatusForbidden, http.StatusNotFound, http.StatusServiceUnavailable, http.StatusInternalServerError}
	putReqBody := &huma.RequestBody{}
	huma.Register(api, huma.Operation{
		OperationID: "put-plugin-secret", Method: http.MethodPut, Path: "/api/plugins/{id}/secrets/{key}",
		Summary:      "Encrypt and store a plugin secret declared in manifest (operator-only)",
		MaxBodyBytes: maxPluginRequestBodyBytes, SkipValidateBody: true,
		RequestBody: putReqBody,
		Errors:      errs,
	}, func(ctx context.Context, in *pluginSecretPutInput) (*pluginSecretOutput, error) {
		return invokePluginSecretOp(ctx, resolve, in.ID, in.Key, http.MethodPut, in.RawBody)
	})
	putReqBody.Content["application/json"].Schema = api.OpenAPI().Components.Schemas.Schema(reflect.TypeFor[PluginSecretPutRequest](), true, "PluginSecretPutRequest")
	putReqBody.Required = false

	huma.Register(api, huma.Operation{
		OperationID: "delete-plugin-secret", Method: http.MethodDelete, Path: "/api/plugins/{id}/secrets/{key}",
		Summary: "Delete a stored plugin secret (operator-only)", Errors: errs,
	}, func(ctx context.Context, in *pluginSecretPathInput) (*pluginSecretOutput, error) {
		return invokePluginSecretOp(ctx, resolve, in.ID, in.Key, http.MethodDelete, nil)
	})
}

func registerPluginToolsAPI(api huma.API, resolve func() (*Runtime, error), basePath, opPrefix string, forceAgent bool) {
	errs := []int{http.StatusBadRequest, http.StatusForbidden, http.StatusNotFound, http.StatusConflict, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusInternalServerError}
	huma.Register(api, huma.Operation{
		OperationID: "list-" + opPrefix + "-tools", Method: http.MethodGet, Path: basePath + "/tools",
		Summary: "List tools exported by a plugin with IFC labels", Errors: errs,
	}, func(ctx context.Context, in *pluginIDInput) (*pluginToolsListOutput, error) {
		rt, bridge, id, err := resolvePluginToolsBridge(ctx, resolve, in.ID, forceAgent)
		if err != nil {
			return nil, err
		}
		rec := invokePluginHandler(ctx, http.MethodGet, basePath+"/tools", nil, nil, nil, func(w http.ResponseWriter, r *http.Request) {
			handleToolsList(rt, bridge, id, forceAgent, w, r)
		})
		if rec.status >= http.StatusBadRequest {
			return nil, pluginBufferToHumaErr(rec)
		}
		var out PluginToolsListResponse
		if err := json.Unmarshal(rec.body.Bytes(), &out); err != nil {
			return nil, huma.Error500InternalServerError(deskkit.InternalAPIErrorMessage)
		}
		return &pluginToolsListOutput{Body: out}, nil
	})

	callReqBody := &huma.RequestBody{}
	huma.Register(api, huma.Operation{
		OperationID: "call-" + opPrefix + "-tool", Method: http.MethodPost, Path: basePath + "/tools/call",
		Summary:      "Invoke a plugin tool through the IFC-enforced ToolsBridge",
		MaxBodyBytes: maxPluginRequestBodyBytes, SkipValidateBody: true,
		RequestBody: callReqBody,
		Errors:      errs,
	}, func(ctx context.Context, in *pluginIDRawBodyInput) (*pluginToolCallOutput, error) {
		rt, bridge, id, err := resolvePluginToolsBridge(ctx, resolve, in.ID, forceAgent)
		if err != nil {
			return nil, err
		}
		rec := invokePluginHandler(ctx, http.MethodPost, basePath+"/tools/call", nil, nil, in.RawBody, func(w http.ResponseWriter, r *http.Request) {
			handleToolsCall(rt, bridge, id, forceAgent, w, r)
		})
		if rec.status >= http.StatusBadRequest {
			return nil, pluginBufferToHumaErr(rec)
		}
		var out plugins.ToolCallOutcome
		if err := json.Unmarshal(rec.body.Bytes(), &out); err != nil {
			return nil, huma.Error500InternalServerError(deskkit.InternalAPIErrorMessage)
		}
		return &pluginToolCallOutput{Body: out}, nil
	})
	callReqBody.Content["application/json"].Schema = api.OpenAPI().Components.Schemas.Schema(reflect.TypeFor[PluginToolCallRequest](), true, "PluginToolCallRequest")
	callReqBody.Required = false

	huma.Register(api, huma.Operation{
		OperationID: "list-" + opPrefix + "-sources", Method: http.MethodGet, Path: basePath + "/sources",
		Summary: "List external source items exposed by a plugin", Errors: errs,
	}, func(ctx context.Context, in *pluginSourcesListInput) (*pluginSourcesListOutput, error) {
		rt, bridge, id, err := resolvePluginToolsBridge(ctx, resolve, in.ID, forceAgent)
		if err != nil {
			return nil, err
		}
		q := url.Values{}
		if in.Prefix != "" {
			q.Set("prefix", in.Prefix)
		}
		if in.Cursor != "" {
			q.Set("cursor", in.Cursor)
		}
		if in.Limit != "" {
			q.Set("limit", in.Limit)
		}
		rec := invokePluginHandler(ctx, http.MethodGet, basePath+"/sources", nil, q, nil, func(w http.ResponseWriter, r *http.Request) {
			handleSourcesList(rt, bridge, id, forceAgent, w, r)
		})
		if rec.status >= http.StatusBadRequest {
			return nil, pluginBufferToHumaErr(rec)
		}
		var out plugins.SourceListOutcome
		if err := json.Unmarshal(rec.body.Bytes(), &out); err != nil {
			return nil, huma.Error500InternalServerError(deskkit.InternalAPIErrorMessage)
		}
		return &pluginSourcesListOutput{Body: out}, nil
	})

	fetchReqBody := &huma.RequestBody{}
	huma.Register(api, huma.Operation{
		OperationID: "fetch-" + opPrefix + "-source", Method: http.MethodPost, Path: basePath + "/sources/fetch",
		Summary:      "Fetch an external source item through the IFC-enforced ToolsBridge",
		MaxBodyBytes: maxPluginRequestBodyBytes, SkipValidateBody: true,
		RequestBody: fetchReqBody,
		Errors:      errs,
	}, func(ctx context.Context, in *pluginIDRawBodyInput) (*pluginSourceFetchOutput, error) {
		rt, bridge, id, err := resolvePluginToolsBridge(ctx, resolve, in.ID, forceAgent)
		if err != nil {
			return nil, err
		}
		rec := invokePluginHandler(ctx, http.MethodPost, basePath+"/sources/fetch", nil, nil, in.RawBody, func(w http.ResponseWriter, r *http.Request) {
			handleSourcesFetch(rt, bridge, id, forceAgent, w, r)
		})
		if rec.status >= http.StatusBadRequest {
			return nil, pluginBufferToHumaErr(rec)
		}
		var out plugins.SourceFetchOutcome
		if err := json.Unmarshal(rec.body.Bytes(), &out); err != nil {
			return nil, huma.Error500InternalServerError(deskkit.InternalAPIErrorMessage)
		}
		return &pluginSourceFetchOutput{Body: out}, nil
	})
	fetchReqBody.Content["application/json"].Schema = api.OpenAPI().Components.Schemas.Schema(reflect.TypeFor[PluginSourceFetchRequest](), true, "PluginSourceFetchRequest")
	fetchReqBody.Required = false
}

func resolvePluginStatus(resolve func() (*Runtime, error), rawID string) (*Runtime, plugins.PluginStatus, error) {
	id := strings.TrimSpace(rawID)
	if !isSafePluginSegment(id) {
		return nil, plugins.PluginStatus{}, huma.Error400BadRequest("Некорректный идентификатор плагина.")
	}
	rt, err := resolve()
	if err != nil {
		return nil, plugins.PluginStatus{}, pluginErrToHuma(err)
	}
	st, found := rt.reg.Get(id)
	if !found {
		return nil, plugins.PluginStatus{}, huma.Error404NotFound("Плагин не найден.")
	}
	return rt, st, nil
}

func resolvePluginToolsBridge(ctx context.Context, resolve func() (*Runtime, error), rawID string, forceAgent bool) (*Runtime, *plugins.ToolsBridge, string, error) {
	if !forceAgent {
		if p := deskkit.PrincipalFromContext(ctx); p.IsAgent() || p.IsConnector() {
			return nil, nil, "", huma.Error403Forbidden("Доступ к операторскому маршруту плагинов запрещён.")
		}
	}
	rt, st, err := resolvePluginStatus(resolve, rawID)
	if err != nil {
		return nil, nil, "", err
	}
	bridge, err := rt.ToolsBridge()
	if err != nil {
		return nil, nil, "", pluginErrToHuma(err)
	}
	return rt, bridge, st.ID, nil
}

func invokePluginInfoOp(ctx context.Context, resolve func() (*Runtime, error), id, method, path string, body []byte, fn func(*Runtime, plugins.PluginStatus, http.ResponseWriter, *http.Request)) (*pluginInfoOutput, error) {
	rt, st, err := resolvePluginStatus(resolve, id)
	if err != nil {
		return nil, err
	}
	rec := invokePluginHandler(ctx, method, path, nil, nil, body, func(w http.ResponseWriter, r *http.Request) {
		fn(rt, st, w, r)
	})
	if rec.status >= http.StatusBadRequest {
		return nil, pluginBufferToHumaErr(rec)
	}
	var out PluginInfo
	if err := json.Unmarshal(rec.body.Bytes(), &out); err != nil {
		return nil, huma.Error500InternalServerError(deskkit.InternalAPIErrorMessage)
	}
	return &pluginInfoOutput{Body: out}, nil
}

func invokePluginSecretOp(ctx context.Context, resolve func() (*Runtime, error), id, key, method string, body []byte) (*pluginSecretOutput, error) {
	rt, st, err := resolvePluginStatus(resolve, id)
	if err != nil {
		return nil, err
	}
	path := "/api/plugins/" + url.PathEscape(st.ID) + "/secrets/" + url.PathEscape(key)
	rec := invokePluginHandler(ctx, method, path, map[string]string{"id": st.ID, "key": key}, nil, body, func(w http.ResponseWriter, r *http.Request) {
		handleSecret(rt, st, w, r)
	})
	if rec.status >= http.StatusBadRequest {
		return nil, pluginBufferToHumaErr(rec)
	}
	var out PluginSecretStatusResponse
	if err := json.Unmarshal(rec.body.Bytes(), &out); err != nil {
		return nil, huma.Error500InternalServerError(deskkit.InternalAPIErrorMessage)
	}
	return &pluginSecretOutput{Body: out}, nil
}

type pluginBufferWriter struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (b *pluginBufferWriter) Header() http.Header         { return b.header }
func (b *pluginBufferWriter) WriteHeader(statusCode int)  { b.status = statusCode }
func (b *pluginBufferWriter) Write(p []byte) (int, error) { return b.body.Write(p) }

func invokePluginHandler(ctx context.Context, method, path string, pathVals map[string]string, query url.Values, body []byte, fn http.HandlerFunc) *pluginBufferWriter {
	target := path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	req, _ := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(body))
	for k, v := range pathVals {
		req.SetPathValue(k, v)
	}
	rec := &pluginBufferWriter{header: make(http.Header), status: http.StatusOK}
	fn(rec, req)
	return rec
}

func pluginBufferToHumaErr(rec *pluginBufferWriter) error {
	var prob struct {
		Detail string `json:"detail"`
	}
	_ = json.Unmarshal(rec.body.Bytes(), &prob)
	detail := strings.TrimSpace(prob.Detail)
	if detail == "" {
		detail = http.StatusText(rec.status)
	}
	return huma.NewError(rec.status, detail)
}

func pluginErrToHuma(err error) error {
	rec := &pluginBufferWriter{header: make(http.Header), status: http.StatusOK}
	req, _ := http.NewRequest(http.MethodGet, "/api/plugins", nil)
	writePluginErr(rec, req, err)
	return pluginBufferToHumaErr(rec)
}
