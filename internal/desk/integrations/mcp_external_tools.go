package integrations

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"vernier/internal/desk/deskkit"
	"vernier/internal/vernieruri"
)

const mcpExternalConsumerRole deskkit.PrincipalRole = "external_consumer"

// MCPExternalReader is the published-result read surface required by the MCP server.
type MCPExternalReader interface {
	GetResult(context.Context, ExternalConsumerPolicy, PublishedResultQuery, time.Time) (ResultLookupResponse, error)
	GetChannelResult(context.Context, ExternalConsumerPolicy, string, string, int64, time.Time) (ResultLookupResponse, error)
	ListChanges(context.Context, ExternalConsumerPolicy, string, string, int, time.Time) (ChangeFeedPage, error)
}

var _ MCPExternalReader = (*MCPExternalStore)(nil)

type mcpExternalAccessKey struct{}

type mcpExternalAccess struct {
	policy       ExternalConsumerPolicy
	channelID    string
	baseTemplate string
	consumerID   string
}

// WithMCPExternalConsumer binds the current audience policy and publication
// channel resolved by the host for an authenticated external_consumer principal.
// The host supplies the verified principal through deskkit.WithPrincipal.
func WithMCPExternalConsumer(ctx context.Context, policy ExternalConsumerPolicy, channelID string) context.Context {
	access := mcpExternalAccess{policy: policy}
	const refMarker = "result_ref"
	uri, err := vernieruri.Canonical(vernieruri.ResourceRef{
		ChannelID: channelID,
		Kind:      vernieruri.PublishedResult,
		ObjectID:  vernieruri.ObjectID{Key: refMarker},
	})
	if err == nil {
		access.channelID = strings.ToLower(channelID)
		access.baseTemplate = strings.TrimSuffix(uri, refMarker) + "{result_ref}"
	}
	return context.WithValue(ctx, mcpExternalAccessKey{}, access)
}

func isMCPExternalConsumer(ctx context.Context) bool {
	return deskkit.PrincipalFromContext(ctx).Role == mcpExternalConsumerRole
}

func mcpExternalAccessFromContext(ctx context.Context) mcpExternalAccess {
	principal := deskkit.PrincipalFromContext(ctx)
	access, _ := ctx.Value(mcpExternalAccessKey{}).(mcpExternalAccess)
	if principal.Role != mcpExternalConsumerRole || strings.TrimSpace(principal.ID) == "" || access.channelID == "" {
		return mcpExternalAccess{}
	}
	access.consumerID = principal.ID
	return access
}

// authorizeMCPExternalPost rejects disallowed calls before the SDK starts an
// HTTP response. The separate tool registry and SDK handlers also enforce access.
func authorizeMCPExternalPost(w http.ResponseWriter, r *http.Request) bool {
	body := http.MaxBytesReader(w, r.Body, MCPMaxBodyBytes)
	defer body.Close()
	raw, err := io.ReadAll(body)
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			http.Error(w, "Request too large", http.StatusRequestEntityTooLarge)
		} else {
			http.Error(w, "Invalid request", http.StatusBadRequest)
		}
		return false
	}
	r.Body = io.NopCloser(bytes.NewReader(raw))

	var messages []json.RawMessage
	if err := json.Unmarshal(raw, &messages); err != nil {
		messages = []json.RawMessage{raw}
	}
	policy := mcpExternalAccessFromContext(r.Context()).policy
	for _, raw := range messages {
		msg, err := jsonrpc.DecodeMessage(raw)
		call, ok := msg.(*jsonrpc.Request)
		if err != nil || !ok || call.Method != "tools/call" {
			continue
		}
		var params mcp.CallToolParamsRaw
		if json.Unmarshal(call.Params, &params) == nil && !policy.AllowsTool(params.Name) {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return false
		}
	}
	return true
}

type mcpListChangesInput struct {
	Cursor string `json:"cursor,omitempty" jsonschema:"opaque cursor returned by the previous page"`
	Limit  int    `json:"limit,omitempty" jsonschema:"maximum number of entries to return"`
}

func newMCPExternalServer(store MCPExternalReader) *mcp.Server {
	srv := mcp.NewServer(&mcp.Implementation{Name: "vrn-desk", Version: "1.0.0"}, &mcp.ServerOptions{
		Capabilities: &mcp.ServerCapabilities{Tools: &mcp.ToolCapabilities{}, Resources: &mcp.ResourceCapabilities{}},
	})
	srv.AddReceivingMiddleware(mcpExternalMethods(store))
	readOnly := &mcp.ToolAnnotations{
		ReadOnlyHint:    true,
		DestructiveHint: mcpBoolPtr(false),
		IdempotentHint:  true,
		OpenWorldHint:   mcpBoolPtr(false),
	}
	mcp.AddTool(srv, &mcp.Tool{
		Name:        MCPToolGetResult,
		Description: "Read the latest published result by result reference or connection-scoped external key.",
		Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, query PublishedResultQuery) (*mcp.CallToolResult, ResultLookupResponse, error) {
		policy := mcpExternalAccessFromContext(ctx).policy
		if store != nil && policy.AllowsTool(MCPToolGetResult) {
			result, err := store.GetResult(ctx, policy, query, time.Now())
			if err == nil && result.Available && result.Result != nil {
				return nil, result, nil
			}
		}
		return nil, NeutralUnavailableResultResponse(), nil
	})
	mcp.AddTool(srv, &mcp.Tool{
		Name:        MCPToolListChanges,
		Description: "Read a snapshot or resume the published result change feed from an opaque cursor.",
		Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input mcpListChangesInput) (*mcp.CallToolResult, ChangeFeedPage, error) {
		access := mcpExternalAccessFromContext(ctx)
		if store != nil && access.policy.AllowsTool(MCPToolListChanges) {
			page, err := store.ListChanges(ctx, access.policy, access.consumerID, input.Cursor, input.Limit, time.Now())
			if err == nil {
				return nil, page, nil
			}
		}
		return mcpToolErrorResult("Changes unavailable", "changes_unavailable"), ChangeFeedPage{}, nil
	})
	return srv
}

func mcpExternalMethods(store MCPExternalReader) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			access := mcpExternalAccessFromContext(ctx)
			switch method {
			case "tools/list":
				result, err := next(ctx, method, req)
				if err != nil {
					return nil, err
				}
				list := result.(*mcp.ListToolsResult)
				list.Tools = access.policy.FilterMCPTools(list.Tools)
				return list, nil
			case "resources/templates/list":
				return access.listResourceTemplates(), nil
			case "resources/read":
				return access.readResource(ctx, store, req.(*mcp.ReadResourceRequest))
			default:
				return next(ctx, method, req)
			}
		}
	}
}

func (a mcpExternalAccess) listResourceTemplates() *mcp.ListResourceTemplatesResult {
	result := &mcp.ListResourceTemplatesResult{ResourceTemplates: []*mcp.ResourceTemplate{}}
	if a.policy.AllowsTool(MCPToolGetResult) {
		result.ResourceTemplates = append(result.ResourceTemplates,
			&mcp.ResourceTemplate{Name: "published_result", URITemplate: a.baseTemplate, MIMEType: "application/json"},
			&mcp.ResourceTemplate{Name: "published_result_revision", URITemplate: a.baseTemplate + "/revisions/{revision}", MIMEType: "application/json"},
		)
	}
	return result
}

func (a mcpExternalAccess) readResource(ctx context.Context, store MCPExternalReader, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
	unavailable := &jsonrpc.Error{Code: mcp.CodeResourceNotFound, Message: NeutralResultUnavailableMessage}
	if store == nil || !a.policy.AllowsTool(MCPToolGetResult) || req.Params == nil {
		return nil, unavailable
	}
	ref, ok := a.resourceRef(req.Params.URI)
	if !ok {
		return nil, unavailable
	}
	uri, err := vernieruri.Canonical(ref)
	if err != nil {
		return nil, unavailable
	}
	result, err := store.GetChannelResult(ctx, a.policy, ref.ChannelID, ref.ObjectID.Key, ref.Revision.Number, time.Now())
	if err != nil || !result.Available || result.Result == nil {
		return nil, unavailable
	}
	raw, err := json.Marshal(result.Result)
	if err != nil {
		return nil, unavailable
	}
	return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: uri, MIMEType: "application/json", Text: string(raw)}}}, nil
}

func (a mcpExternalAccess) resourceRef(raw string) (vernieruri.ResourceRef, bool) {
	ref := vernieruri.ResourceRef{ChannelID: a.channelID, Kind: vernieruri.PublishedResult}
	if uri, err := vernieruri.Parse(raw); err == nil {
		if uri.Authority.Kind != vernieruri.AuthorityChannel || uri.Authority.Value != a.channelID || uri.Kind != vernieruri.PublishedResult ||
			uri.Fragment != "" || uri.View != "" || uri.Tier != "" {
			return ref, false
		}
		ref.ObjectID, ref.Revision = uri.ObjectID, uri.Revision
		return ref, true
	}
	legacy, err := vernieruri.ParseLegacy(raw)
	if err != nil || legacy.Kind != vernieruri.LegacyResult {
		return ref, false
	}
	ref.ObjectID, ref.Revision = legacy.ObjectID, legacy.Revision
	return ref, true
}
