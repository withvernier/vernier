// Package acp implements a zero-dependency Agent Client Protocol (ACP) client
// over stdio NDJSON JSON-RPC 2.0 for Coordinator runner processes.
package acp

import (
	"encoding/json"
	"fmt"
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
	Name    string   `json:"name"`
	Command string   `json:"command"`
	Args    []string `json:"args,omitempty"`
	Env     []EnvVar `json:"env,omitempty"`
}

// NewSessionParams carries parameters for session/new.
type NewSessionParams struct {
	Cwd        string      `json:"cwd"`
	MCPServers []MCPServer `json:"mcpServers"`
}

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
	SessionUpdate string        `json:"sessionUpdate"`
	Content       *ContentBlock `json:"content,omitempty"`
	ToolCallID    string        `json:"toolCallId,omitempty"`
	Title         string        `json:"title,omitempty"`
	Kind          string        `json:"kind,omitempty"`
	Status        string        `json:"status,omitempty"`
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

// PermissionToolCall summarizes the tool call requesting permission.
type PermissionToolCall struct {
	ToolCallID string          `json:"toolCallId"`
	Title      string          `json:"title,omitempty"`
	Kind       string          `json:"kind,omitempty"`
	Status     string          `json:"status,omitempty"`
	RawInput   json.RawMessage `json:"rawInput,omitempty"`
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
	return PermissionResponse{
		Outcome: PermissionOutcome{
			Outcome:  PermissionOutcomeSelected,
			OptionID: optionID,
		},
	}
}

// CancelledPermission constructs a fail-closed cancelled PermissionResponse.
func CancelledPermission() PermissionResponse {
	return PermissionResponse{
		Outcome: PermissionOutcome{
			Outcome: PermissionOutcomeCancelled,
		},
	}
}
