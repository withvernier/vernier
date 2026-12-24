package integrations

import (
	"context"
	"errors"
	"regexp"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const MCPToolPublishAction = "sdd_publish_action"

var mcpPayloadDigestPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// MCPPublicationState contains the live binding fields observed by the host.
type MCPPublicationState struct {
	ResultRevision   int64
	PermissionDigest string
	ToolSchemaSHA256 string
}

// MCPOutboundActions configures publication for a single project.
type MCPOutboundActions struct {
	Store *MCPBoundActionStore
	// Resolve authorizes the caller from ctx for this request and reads the
	// current result revision, permission digest and observed schema pin from
	// trusted sources. It must return an error if any check is unavailable.
	// It may run under the store's approval and attempt locks, so it must
	// avoid operations that require acquiring those locks.
	Resolve func(context.Context, PublicationRequest) (MCPPublicationState, error)
	Send    MCPBoundActionSender
}

type mcpPublishActionInput struct {
	PayloadDigest  string `json:"payload_digest" jsonschema:"SHA-256 binding of the stored human approval"`
	TargetSystem   string `json:"target_system"`
	RecipientRef   string `json:"recipient_ref"`
	Text           string `json:"text"`
	ResultRef      string `json:"result_ref"`
	ResultRevision int64  `json:"result_revision"`
}

func (a *MCPOutboundActions) register(srv *mcp.Server) {
	if a == nil || a.Store == nil || a.Store.pool == nil || a.Resolve == nil || a.Send == nil {
		return
	}
	mcp.AddTool(srv, &mcp.Tool{
		Name:        MCPToolPublishAction,
		Description: "Publish the exact payload covered by a stored human approval. An unknown delivery requires reconciliation before it can be retried.",
		Annotations: &mcp.ToolAnnotations{
			IdempotentHint: true,
			OpenWorldHint:  mcpBoolPtr(true),
		},
	}, a.publish)
}

func (a MCPOutboundActions) publish(ctx context.Context, _ *mcp.CallToolRequest, in mcpPublishActionInput) (*mcp.CallToolResult, PublicationOutcome, error) {
	if !mcpPayloadDigestPattern.MatchString(in.PayloadDigest) {
		return mcpToolErrorResult("Invalid payload digest", "invalid_payload_digest"), PublicationOutcome{}, nil
	}
	req := PublicationRequest{
		TargetSystem: in.TargetSystem, RecipientRef: in.RecipientRef, Text: in.Text,
		ResultRef: in.ResultRef, ResultRevision: in.ResultRevision,
	}
	state, err := a.Resolve(ctx, req)
	if err != nil || state.ResultRevision != req.ResultRevision || strings.TrimSpace(state.PermissionDigest) == "" ||
		!mcpPayloadDigestPattern.MatchString(state.ToolSchemaSHA256) {
		return mcpPublicationDenied()
	}
	bound := req
	bound.PermissionDigest = state.PermissionDigest
	bound.ToolSchemaSHA256 = state.ToolSchemaSHA256
	out, err := a.Store.Execute(ctx, in.PayloadDigest, bound, func(ctx context.Context, approval BoundPublicationApproval, payload PublicationRequest) (PublicationDeliverResult, error) {
		// The store rechecks the digest and human approval under lock. Refresh
		// the live binding as reservation or delivery may have waited on a lock.
		current, err := a.Resolve(ctx, req)
		if err != nil || current != state {
			return PublicationDeliverResult{}, ErrApprovalInvalidated
		}
		return a.Send(ctx, approval, payload)
	})
	switch {
	case err == nil, errors.Is(err, ErrPublicationReconcileRequired):
		return nil, out, nil
	case errors.Is(err, ErrApprovalInvalidated), errors.Is(err, ErrHumanDirectRequired):
		return mcpPublicationDenied()
	default:
		return mcpToolErrorResult("Publication unavailable", "publication_unavailable"), PublicationOutcome{}, nil
	}
}

func mcpPublicationDenied() (*mcp.CallToolResult, PublicationOutcome, error) {
	return mcpToolErrorResult("Publication approval unavailable", "approval_unavailable"), PublicationOutcome{}, nil
}
