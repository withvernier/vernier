// Package acp implements an Agent Client Protocol (ACP) client over bounded
// stdio NDJSON JSON-RPC 2.0 (via sourcegraph/jsonrpc2) for Coordinator runner processes.
package acp

import (
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync/atomic"
)

const (
	// JSONRPCVersion is the wire protocol version for all ACP frames.
	JSONRPCVersion = "2.0"

	// ProtocolVersion is the ACP specification major version negotiated during initialize.
	ProtocolVersion = 1

	// ACP JSON-RPC method names.
	MethodInitialize               = "initialize"
	MethodSessionNew               = "session/new"
	MethodSessionPrompt            = "session/prompt"
	MethodSessionCancel            = "session/cancel"
	MethodSessionUpdate            = "session/update"
	MethodSessionRequestPermission = "session/request_permission"

	// Standard JSON-RPC 2.0 and ACP application error codes.
	ErrCodeParse            = -32700
	ErrCodeInvalidRequest   = -32600
	ErrCodeMethodNotFound   = -32601
	ErrCodeInvalidParams    = -32602
	ErrCodeInternal         = -32603
	ErrCodePermissionDenied = -32001

	// Permission outcome kinds defined by ACP.
	PermissionOutcomeSelected  = "selected"
	PermissionOutcomeCancelled = "cancelled"

	// Permission option kinds defined by ACP.
	PermissionKindAllowOnce    = "allow_once"
	PermissionKindAllowAlways  = "allow_always"
	PermissionKindRejectOnce   = "reject_once"
	PermissionKindRejectAlways = "reject_always"
)

// Request represents an outbound JSON-RPC 2.0 request frame.
type Request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      any             `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// Notification represents a JSON-RPC 2.0 notification frame (no id).
type Notification struct {
	JSONRPC string          `json:"jsonrpc"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// Response represents a JSON-RPC 2.0 response frame.
type Response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

// RPCError represents a JSON-RPC 2.0 error object.
type RPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

// Error implements the error interface.
func (e *RPCError) Error() string {
	if e == nil {
		return ""
	}
	return fmt.Sprintf("acp rpc error %d: %s", e.Code, e.Message)
}

type rawMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
	Result  json.RawMessage `json:"result"`
	Error   *RPCError       `json:"error"`
}

// ClientInfo identifies a client or agent implementation during initialize.
type ClientInfo struct {
	Name    string `json:"name"`
	Title   string `json:"title,omitempty"`
	Version string `json:"version"`
}

// FSCapabilities describes filesystem capabilities advertised by the client.
type FSCapabilities struct {
	ReadTextFile  bool `json:"readTextFile,omitempty"`
	WriteTextFile bool `json:"writeTextFile,omitempty"`
}

// ClientCapabilities describes capabilities supported by the ACP client.
type ClientCapabilities struct {
	FS       *FSCapabilities `json:"fs,omitempty"`
	Terminal bool            `json:"terminal,omitempty"`
}

// InitializeParams carries parameters for the ACP initialize request.
type InitializeParams struct {
	ProtocolVersion    int                 `json:"protocolVersion"`
	ClientCapabilities *ClientCapabilities `json:"clientCapabilities,omitempty"`
	ClientInfo         *ClientInfo         `json:"clientInfo,omitempty"`
}

// AgentCapabilities describes capabilities reported by the ACP agent.
type AgentCapabilities struct {
	LoadSession        bool            `json:"loadSession,omitempty"`
	PromptCapabilities map[string]bool `json:"promptCapabilities,omitempty"`
	MCPCapabilities    map[string]bool `json:"mcpCapabilities,omitempty"`
}

// AuthMethod describes an authentication mechanism advertised by an ACP agent.
type AuthMethod struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// InitializeResult is returned by the agent in response to initialize.
type InitializeResult struct {
	ProtocolVersion   int                `json:"protocolVersion"`
	AgentCapabilities *AgentCapabilities `json:"agentCapabilities,omitempty"`
	AgentInfo         *ClientInfo        `json:"agentInfo,omitempty"`
	AuthMethods       []AuthMethod       `json:"authMethods,omitempty"`
}

// EnvVar represents a name/value pair passed to an MCP server descriptor.
type EnvVar struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// MCPServer describes an MCP server configuration passed to session/new.
type MCPServer struct {
	Name     string   `json:"name"`
	Type     string   `json:"type,omitempty"`
	Command  string   `json:"command,omitempty"`
	Args     []string `json:"args,omitempty"`
	Env      []EnvVar `json:"env,omitempty"`
	URL      string   `json:"url,omitempty"`
	Headers  []EnvVar `json:"headers,omitempty"`
	ReadOnly bool     `json:"readOnly,omitempty"`
	Scopes   []string `json:"scopes,omitempty"`
	AllowEnv []string `json:"-"`
}

// MCPServerConfig is an alias for MCPServer used by session and gatekeeper validation.
type MCPServerConfig = MCPServer

// NewSessionParams carries parameters for session/new.
type NewSessionParams struct {
	Cwd        string      `json:"cwd"`
	MCPServers []MCPServer `json:"mcpServers"`
}

// SessionNewParams is an alias for NewSessionParams.
type SessionNewParams = NewSessionParams

// NewSessionResult is returned by the agent in response to session/new.
type NewSessionResult struct {
	SessionID string          `json:"sessionId"`
	Modes     json.RawMessage `json:"modes,omitempty"`
}

// ContentBlock represents an ACP prompt or output content block.
type ContentBlock struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	Data     string `json:"data,omitempty"`
	MimeType string `json:"mimeType,omitempty"`
	URI      string `json:"uri,omitempty"`
}

// TextBlock returns a text ContentBlock for prompt messages.
func TextBlock(text string) ContentBlock {
	return ContentBlock{Type: "text", Text: text}
}

// PromptParams carries parameters for session/prompt.
type PromptParams struct {
	SessionID string         `json:"sessionId"`
	Prompt    []ContentBlock `json:"prompt"`
}

// PromptResult is returned by the agent when a session/prompt turn completes.
type PromptResult struct {
	StopReason string          `json:"stopReason"`
	Usage      json.RawMessage `json:"usage,omitempty"`
}

// CancelParams carries parameters for the session/cancel notification.
type CancelParams struct {
	SessionID string `json:"sessionId"`
}

// SessionUpdate represents an inbound session/update notification payload.
type SessionUpdate struct {
	SessionID string          `json:"sessionId"`
	Update    json.RawMessage `json:"update"`
}

// SessionUpdateDetail contains commonly used fields decoded from SessionUpdate.Update.
type SessionUpdateDetail struct {
	SessionUpdate string             `json:"sessionUpdate"`
	Content       *ContentBlock      `json:"content,omitempty"`
	ToolCallID    string             `json:"toolCallId,omitempty"`
	Title         string             `json:"title,omitempty"`
	Kind          string             `json:"kind,omitempty"`
	Status        string             `json:"status,omitempty"`
	Locations     []ToolCallLocation `json:"locations,omitempty"`
	RawInput      json.RawMessage    `json:"rawInput,omitempty"`
}

// ExtractPaths returns deduplicated file paths referenced by Locations or RawInput.
func (d SessionUpdateDetail) ExtractPaths() []string {
	return extractToolCallPaths(d.Locations, d.RawInput, false)
}

// ExtractCommand returns the shell command from RawInput, optionally falling back to Title.
func (d SessionUpdateDetail) ExtractCommand(fallbackTitle bool) string {
	title := ""
	if fallbackTitle {
		title = d.Title
	}
	cmd, _ := extractToolCallCommand(title, d.RawInput)
	return cmd
}

// DecodeDetail parses common structured fields from the raw Update payload.
func (u SessionUpdate) DecodeDetail() (SessionUpdateDetail, error) {
	var d SessionUpdateDetail
	if len(u.Update) == 0 {
		return d, nil
	}
	if err := json.Unmarshal(u.Update, &d); err != nil {
		return SessionUpdateDetail{}, err
	}
	return d, nil
}

// PermissionOption describes one choice presented in session/request_permission.
type PermissionOption struct {
	OptionID string `json:"optionId"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
}

// ToolCallLocation identifies a file path referenced by a tool call.
type ToolCallLocation struct {
	Path string `json:"path"`
	Line int    `json:"line,omitempty"`
}

// PermissionToolCall summarizes the tool call requesting permission.
type PermissionToolCall struct {
	ToolCallID string             `json:"toolCallId"`
	Title      string             `json:"title,omitempty"`
	Kind       string             `json:"kind,omitempty"`
	Status     string             `json:"status,omitempty"`
	Locations  []ToolCallLocation `json:"locations,omitempty"`
	RawInput   json.RawMessage    `json:"rawInput,omitempty"`
}

// PermissionRequest represents a server-initiated session/request_permission call.
type PermissionRequest struct {
	SessionID string              `json:"sessionId"`
	ToolCall  *PermissionToolCall `json:"toolCall,omitempty"`
	Options   []PermissionOption  `json:"options"`
}

// PermissionOutcome carries the client's decision for a permission request.
type PermissionOutcome struct {
	Outcome  string `json:"outcome"`
	OptionID string `json:"optionId,omitempty"`
}

// PermissionResponse is returned to the agent for session/request_permission.
type PermissionResponse struct {
	Outcome PermissionOutcome `json:"outcome"`
}

// SelectedPermission constructs a PermissionResponse selecting a specific option ID.
func SelectedPermission(optionID string) PermissionResponse {
	return PermissionResponse{Outcome: PermissionOutcome{Outcome: PermissionOutcomeSelected, OptionID: optionID}}
}

// CancelledPermission constructs a fail-closed cancelled PermissionResponse.
func CancelledPermission() PermissionResponse {
	return PermissionResponse{Outcome: PermissionOutcome{Outcome: PermissionOutcomeCancelled}}
}

// TrustedMCPOriginsEnvVar names the comma-separated allowlist of trusted HTTPS MCP origins.
const TrustedMCPOriginsEnvVar = "VRN_TRUSTED_MCP_ORIGINS"

var defaultTrustedMCPOrigins atomic.Pointer[[]string]

// SetDefaultTrustedMCPOrigins sets process-wide trusted HTTPS MCP origins resolved via DI (ADR-0065).
func SetDefaultTrustedMCPOrigins(origins []string) {
	if len(origins) == 0 {
		defaultTrustedMCPOrigins.Store(nil)
		return
	}
	cloned := slices.Clone(origins)
	defaultTrustedMCPOrigins.Store(&cloned)
}

// MCPValidationOptions configures non-loopback trusted HTTPS MCP origins for INV-005.
type MCPValidationOptions struct {
	TrustedOrigins []string
}

// ParseTrustedMCPOrigins parses a comma-separated list of HTTPS MCP origins.
func ParseTrustedMCPOrigins(raw string) []string {
	var out []string
	for p := range strings.SplitSeq(raw, ",") {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

// TrustedMCPOriginsFromEnv resolves trusted HTTPS MCP origins from DI defaults or VRN_TRUSTED_MCP_ORIGINS.
func TrustedMCPOriginsFromEnv() []string { return trustedMCPOriginsFromLookup(os.LookupEnv) }

func trustedMCPOriginsFromLookup(lookup func(string) (string, bool)) []string {
	if configured := defaultTrustedMCPOrigins.Load(); configured != nil {
		return slices.Clone(*configured)
	}
	if lookup == nil {
		return nil
	}
	raw, _ := lookup(TrustedMCPOriginsEnvVar)
	return ParseTrustedMCPOrigins(raw)
}

// ValidateReadOnlyMCPServers verifies that every configured MCP server is marked
// ReadOnly without write scopes, and uses a secret-free local stdio process, a
// loopback HTTP/SSE endpoint, or an explicitly allowlisted HTTPS origin.
func ValidateReadOnlyMCPServers(servers []MCPServerConfig) error {
	return ValidateReadOnlyMCPServersWithOptions(servers, MCPValidationOptions{
		TrustedOrigins: TrustedMCPOriginsFromEnv(),
	})
}

// ValidateReadOnlyMCPServersWithOptions validates read-only MCP servers using explicit options.
func ValidateReadOnlyMCPServersWithOptions(servers []MCPServerConfig, opts MCPValidationOptions) error {
	allowedOrigins := normalizeTrustedHTTPSOrigins(opts.TrustedOrigins)
	for i, srv := range servers {
		name := strings.TrimSpace(srv.Name)
		if name == "" {
			return fmt.Errorf("acp mcp server[%d]: name is required", i)
		}
		if !srv.ReadOnly {
			return fmt.Errorf("acp mcp server %q: readOnly must be true", name)
		}
		if bad := findDisallowedMCPScope(srv.Scopes); bad != "" {
			return fmt.Errorf("acp mcp server %q: disallowed write scope %q", name, bad)
		}
		srvType := strings.ToLower(strings.TrimSpace(srv.Type))
		cmd := strings.TrimSpace(srv.Command)
		rawURL := strings.TrimSpace(srv.URL)
		if cmd != "" && rawURL != "" {
			return fmt.Errorf("acp mcp server %q: cannot specify both command and url", name)
		}
		switch {
		case srvType == "http" || srvType == "sse" || (srvType == "" && rawURL != ""):
			if err := validateLoopbackMCPURL(name, rawURL, srv.Headers, allowedOrigins); err != nil {
				return err
			}
		case srvType == "" || srvType == "stdio":
			if cmd == "" {
				return fmt.Errorf("acp mcp server %q: stdio server requires command", name)
			}
			if err := validateStdioMCPEnv(name, srv.Env, srv.AllowEnv); err != nil {
				return err
			}
		default:
			return fmt.Errorf("acp mcp server %q: unsupported transport type %q", name, srv.Type)
		}
	}
	return nil
}

func validateLoopbackMCPURL(name, rawURL string, headers []EnvVar, allowedHTTPSOrigins map[string]bool) error {
	u, err := url.Parse(rawURL)
	if rawURL == "" || err != nil {
		return fmt.Errorf("acp mcp server %q: invalid url: %v", name, err)
	}
	scheme := strings.ToLower(u.Scheme)
	if (scheme != "http" && scheme != "https") || u.User != nil {
		return fmt.Errorf("acp mcp server %q: unsupported url scheme or userinfo", name)
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	isLoopback := host == "localhost"
	if !isLoopback {
		if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
			isLoopback = true
		}
	}
	if !isLoopback {
		if scheme != "https" {
			return fmt.Errorf("acp mcp server %q: host %q is not loopback and non-https urls are forbidden", name, host)
		}
		origin, ok := canonicalHTTPSOrigin(u)
		if !ok || !allowedHTTPSOrigins[origin] {
			return fmt.Errorf("acp mcp server %q: host %q is not loopback and origin %q is not allowlisted", name, host, origin)
		}
	}
	for _, h := range headers {
		if IsForbiddenEnvKey(h.Name) {
			return fmt.Errorf("acp mcp server %q: forbidden header %q", name, h.Name)
		}
	}
	return nil
}

func normalizeTrustedHTTPSOrigins(raw []string) map[string]bool {
	if len(raw) == 0 {
		return nil
	}
	allowed := make(map[string]bool, len(raw))
	for _, entry := range raw {
		u, err := url.Parse(strings.TrimSpace(entry))
		if err != nil || !strings.EqualFold(u.Scheme, "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
			continue
		}
		if origin, ok := canonicalHTTPSOrigin(u); ok {
			allowed[origin] = true
		}
	}
	return allowed
}

func canonicalHTTPSOrigin(u *url.URL) (string, bool) {
	if u == nil || !strings.EqualFold(u.Scheme, "https") {
		return "", false
	}
	hostname := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if hostname == "" {
		return "", false
	}
	port := strings.TrimSpace(u.Port())
	if port == "443" {
		port = ""
	}
	host := hostname
	if port != "" {
		host = net.JoinHostPort(hostname, port)
	} else if strings.Contains(hostname, ":") {
		host = "[" + hostname + "]"
	}
	return "https://" + host, true
}

func validateStdioMCPEnv(name string, env []EnvVar, allowList []string) error {
	allowed := make(map[string]bool, len(allowList))
	for _, k := range allowList {
		if norm := strings.ToUpper(strings.TrimSpace(k)); norm != "" {
			allowed[norm] = true
		}
	}
	for _, ev := range env {
		key := strings.TrimSpace(ev.Name)
		if IsForbiddenEnvKey(key) {
			return fmt.Errorf("acp mcp server %q: forbidden env key %q", name, key)
		}
		if IsSecretEnvKey(key) && !allowed[strings.ToUpper(key)] {
			return fmt.Errorf("acp mcp server %q: secret env key %q is not allowlisted", name, key)
		}
	}
	return nil
}

func findDisallowedMCPScope(scopes []string) string {
	disallowed := []string{"write", "edit", "delete", "mutate", "exec", "shell", "admin", "push", "commit"}
	for _, raw := range scopes {
		s := strings.ToLower(strings.TrimSpace(raw))
		if s == "*" || s == "all" {
			return raw
		}
		for _, bad := range disallowed {
			if strings.Contains(s, bad) {
				return raw
			}
		}
	}
	return ""
}

func (tc *PermissionToolCall) extractPaths(ignoreHTTPURLs bool) []string {
	return extractToolCallPaths(tc.Locations, tc.RawInput, ignoreHTTPURLs)
}

func extractToolCallPaths(locations []ToolCallLocation, rawInput json.RawMessage, ignoreHTTPURLs bool) []string {
	seen := map[string]bool{}
	var out []string
	add := func(raw string) {
		p := strings.TrimSpace(raw)
		if p != "" && !seen[p] && (!ignoreHTTPURLs || (!strings.HasPrefix(p, "http://") && !strings.HasPrefix(p, "https://"))) {
			seen[p] = true
			out = append(out, p)
		}
	}
	for _, loc := range locations {
		add(loc.Path)
	}
	var obj map[string]any
	if len(rawInput) == 0 || json.Unmarshal(rawInput, &obj) != nil {
		return out
	}
	keys := []string{
		"path", "file_path", "filePath", "file", "target", "target_path", "targetPath",
		"source", "src", "dest", "destination", "from", "to", "old_path", "new_path",
		"oldPath", "newPath", "dir", "directory", "paths", "files", "targets",
	}
	for _, k := range keys {
		switch v := obj[k].(type) {
		case string:
			add(v)
		case []any:
			for _, elem := range v {
				if s, ok := elem.(string); ok {
					add(s)
				}
			}
		}
	}
	return out
}

func (tc *PermissionToolCall) extractCommand() (string, string) {
	return extractToolCallCommand(tc.Title, tc.RawInput)
}

func extractToolCallCommand(title string, rawInput json.RawMessage) (string, string) {
	var obj map[string]any
	if len(rawInput) == 0 || json.Unmarshal(rawInput, &obj) != nil {
		return strings.TrimSpace(title), ""
	}
	var cmd, cwd string
	for _, k := range []string{"cwd", "workdir", "dir"} {
		if s, ok := obj[k].(string); ok && strings.TrimSpace(s) != "" {
			cwd = strings.TrimSpace(s)
			break
		}
	}
	for _, k := range []string{"command", "cmd", "script"} {
		if s, ok := obj[k].(string); ok && strings.TrimSpace(s) != "" {
			cmd = strings.TrimSpace(s)
			break
		}
		if list, ok := obj[k].([]any); ok {
			if cmd = joinAnyStrings(list); cmd != "" {
				break
			}
		}
	}
	if args, ok := obj["args"].([]any); ok && cmd != "" {
		if extra := joinAnyStrings(args); extra != "" {
			cmd += " " + extra
		}
	}
	if cmd == "" {
		cmd = strings.TrimSpace(title)
	}
	return cmd, cwd
}

func joinAnyStrings(list []any) string {
	var parts []string
	for _, elem := range list {
		if s, ok := elem.(string); ok && s != "" {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, " ")
}
