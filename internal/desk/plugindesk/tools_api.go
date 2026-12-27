package plugindesk

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"vernier/internal/desk/deskkit"
	"vernier/internal/plugins"
	"vernier/pkg/pluginapi"
)

const toolsBridgeTimeout = 30 * time.Second

// PluginToolsListResponse is the 2D IFC-labeled HTTP payload for GET .../plugins/{id}/tools.
type PluginToolsListResponse struct {
	PluginID         string                     `json:"plugin_id"`
	ToolSchemaSHA256 string                     `json:"tool_schema_sha256"`
	Tools            []pluginapi.PluginToolSpec `json:"tools"`
	Integrity        string                     `json:"integrity"`
	PromptSurface    string                     `json:"prompt_surface"`
}

type toolCallHTTPRequest struct {
	Name                string         `json:"name"`
	Arguments           map[string]any `json:"arguments,omitempty"`
	CallerRole          string         `json:"caller_role,omitempty"`
	BoundApprovalDigest string         `json:"bound_approval_digest,omitempty"`
}

type sourceFetchHTTPRequest struct {
	URI      string `json:"uri"`
	MaxBytes int64  `json:"max_bytes,omitempty"`
}

// ToolsBridge returns the Runtime's lazily initialized plugins.ToolsBridge
// configured in strict fail-closed write-approval mode (ADR-0064).
func (rt *Runtime) ToolsBridge() (*plugins.ToolsBridge, error) {
	if rt == nil || rt.reg == nil {
		return nil, errors.New("plugindesk: runtime or registry is nil")
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if rt.toolsBridge != nil {
		return rt.toolsBridge, nil
	}
	bridge, err := plugins.NewToolsBridge(rt.reg, plugins.WithStrictWriteApproval())
	if err != nil {
		return nil, err
	}
	rt.toolsBridge = bridge
	return bridge, nil
}

// SetWriteApprovalVerifier installs a cryptographic WriteApprovalVerifier on the
// Runtime's ToolsBridge while preserving strict fail-closed enforcement.
func (rt *Runtime) SetWriteApprovalVerifier(v plugins.WriteApprovalVerifier) error {
	bridge, err := rt.ToolsBridge()
	if err != nil {
		return err
	}
	bridge.SetWriteApprovalVerifier(v)
	return nil
}

func mountToolsRoutes(mux *http.ServeMux, resolve func() (*Runtime, error)) {
	mount := func(pat string, forceAgent bool, fn func(*Runtime, *plugins.ToolsBridge, string, bool, http.ResponseWriter, *http.Request)) {
		mux.HandleFunc(pat, func(w http.ResponseWriter, r *http.Request) {
			if !forceAgent {
				if p := deskkit.PrincipalFromContext(r.Context()); p.IsAgent() || p.IsConnector() {
					deskkit.WriteSecurityError(w, r, http.StatusForbidden, "Доступ к операторскому маршруту плагинов запрещён.")
					return
				}
			}
			id := strings.TrimSpace(r.PathValue("id"))
			if !isSafePluginSegment(id) {
				deskkit.WriteSecurityError(w, r, http.StatusBadRequest, "Некорректный идентификатор плагина.")
				return
			}
			rt, err := resolve()
			if err != nil {
				writePluginErr(w, r, err)
				return
			}
			if _, found := rt.reg.Get(id); !found {
				deskkit.WriteSecurityError(w, r, http.StatusNotFound, "Плагин не найден.")
				return
			}
			bridge, err := rt.ToolsBridge()
			if err != nil {
				writePluginErr(w, r, err)
				return
			}
			fn(rt, bridge, id, forceAgent, w, r)
		})
	}

	// Operator-only ToolsBridge routes under /api/plugins/{id}/...
	mount("GET /api/plugins/{id}/tools", false, handleToolsList)
	mount("POST /api/plugins/{id}/tools/call", false, handleToolsCall)
	mount("GET /api/plugins/{id}/sources", false, handleSourcesList)
	mount("POST /api/plugins/{id}/sources/fetch", false, handleSourcesFetch)

	// Agent-accessible ToolsBridge routes under /api/agent/plugins/{id}/... (always CallerRoleAgent).
	mount("GET /api/agent/plugins/{id}/tools", true, handleToolsList)
	mount("POST /api/agent/plugins/{id}/tools/call", true, handleToolsCall)
	mount("GET /api/agent/plugins/{id}/sources", true, handleSourcesList)
	mount("POST /api/agent/plugins/{id}/sources/fetch", true, handleSourcesFetch)
}

func handleToolsList(_ *Runtime, bridge *plugins.ToolsBridge, id string, _ bool, w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), toolsBridgeTimeout)
	defer cancel()
	specs, schemaSHA, err := bridge.ListTools(ctx, id)
	if err != nil {
		writeToolsBridgeErr(w, r, err)
		return
	}
	if specs == nil {
		specs = []pluginapi.PluginToolSpec{}
	}
	deskkit.WriteJSON(w, http.StatusOK, PluginToolsListResponse{
		PluginID:         id,
		ToolSchemaSHA256: schemaSHA,
		Tools:            specs,
		Integrity:        plugins.IntegrityUntrustedExternal,
		PromptSurface:    plugins.PromptSurfaceDynamicTailOnly,
	})
}

func handleToolsCall(_ *Runtime, bridge *plugins.ToolsBridge, id string, forceAgent bool, w http.ResponseWriter, r *http.Request) {
	var req toolCallHTTPRequest
	if decodePluginJSON(r.Body, &req, false, true) != nil {
		deskkit.WriteSecurityError(w, r, http.StatusBadRequest, "Некорректный JSON-запрос вызова инструмента плагина.")
		return
	}
	callerRole := plugins.CallerRoleAgent
	if !forceAgent && !strings.EqualFold(strings.TrimSpace(req.CallerRole), plugins.CallerRoleAgent) {
		callerRole = plugins.CallerRoleOperator
	}
	ctx, cancel := context.WithTimeout(r.Context(), toolsBridgeTimeout)
	defer cancel()
	outcome, err := bridge.CallTool(ctx, id, pluginapi.ToolCallParams{
		Name:                strings.TrimSpace(req.Name),
		Arguments:           req.Arguments,
		CallerRole:          callerRole,
		BoundApprovalDigest: strings.TrimSpace(req.BoundApprovalDigest),
	})
	if err != nil {
		writeToolsBridgeErr(w, r, err)
		return
	}
	deskkit.WriteJSON(w, http.StatusOK, outcome)
}

func handleSourcesList(_ *Runtime, bridge *plugins.ToolsBridge, id string, _ bool, w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit := 0
	if rawLimit := strings.TrimSpace(q.Get("limit")); rawLimit != "" {
		parsed, err := strconv.Atoi(rawLimit)
		if err != nil || parsed < 0 {
			deskkit.WriteSecurityError(w, r, http.StatusBadRequest, "Некорректный параметр limit.")
			return
		}
		limit = parsed
	}
	ctx, cancel := context.WithTimeout(r.Context(), toolsBridgeTimeout)
	defer cancel()
	outcome, err := bridge.ListSources(ctx, id, pluginapi.SourceListParams{
		Prefix: strings.TrimSpace(q.Get("prefix")),
		Cursor: strings.TrimSpace(q.Get("cursor")),
		Limit:  limit,
	})
	if err != nil {
		writeToolsBridgeErr(w, r, err)
		return
	}
	if outcome.Items == nil {
		outcome.Items = []pluginapi.SourceItem{}
	}
	deskkit.WriteJSON(w, http.StatusOK, outcome)
}

func handleSourcesFetch(_ *Runtime, bridge *plugins.ToolsBridge, id string, _ bool, w http.ResponseWriter, r *http.Request) {
	var req sourceFetchHTTPRequest
	if decodePluginJSON(r.Body, &req, false, true) != nil {
		deskkit.WriteSecurityError(w, r, http.StatusBadRequest, "Некорректный JSON-запрос загрузки источника плагина.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), toolsBridgeTimeout)
	defer cancel()
	outcome, err := bridge.FetchSource(ctx, id, pluginapi.SourceFetchParams{
		URI:      strings.TrimSpace(req.URI),
		MaxBytes: req.MaxBytes,
	})
	if err != nil {
		writeToolsBridgeErr(w, r, err)
		return
	}
	deskkit.WriteJSON(w, http.StatusOK, outcome)
}

func writeToolsBridgeErr(w http.ResponseWriter, r *http.Request, err error) {
	cleanMsg, _ := plugins.SanitizeEgressText(err.Error())
	switch {
	case errors.Is(err, plugins.ErrWriteToolApprovalRequired):
		deskkit.WriteSecurityError(w, r, http.StatusForbidden, cleanMsg)
	case errors.Is(err, plugins.ErrPluginNotFound), errors.Is(err, plugins.ErrToolNotFound):
		deskkit.WriteSecurityError(w, r, http.StatusNotFound, cleanMsg)
	case errors.Is(err, plugins.ErrPluginDrifted), errors.Is(err, plugins.ErrPinMismatch),
		errors.Is(err, plugins.ErrSchemaDrift), errors.Is(err, plugins.ErrPluginDisabled):
		deskkit.WriteSecurityError(w, r, http.StatusConflict, cleanMsg)
	case errors.Is(err, plugins.ErrCapabilityUnavailable), errors.Is(err, plugins.ErrUntrustedPlugin),
		errors.Is(err, pluginapi.ErrInvalidToolCall), errors.Is(err, pluginapi.ErrInvalidToolSpec),
		errors.Is(err, pluginapi.ErrInvalidSourceURI), errors.Is(err, pluginapi.ErrInvalidSourceRequest):
		deskkit.WriteSecurityError(w, r, http.StatusBadRequest, cleanMsg)
	case errors.Is(err, plugins.ErrInvalidToolOutput):
		deskkit.WriteSecurityError(w, r, http.StatusBadGateway, cleanMsg)
	default:
		writePluginErr(w, r, err)
	}
}
