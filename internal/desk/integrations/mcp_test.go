package integrations

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"vernier/internal/rag"
	"vernier/internal/security"
)

func TestMCPTransportPreservesOriginalHeaders(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/mcp", nil)
	r.Header.Set("Accept", "application/json")
	normalized := normalizeMCPPostRequest(r)
	if r.Header.Get("Content-Type") != "" || r.Header.Get("Accept") != "application/json" || normalized.Header.Get("Content-Type") != "application/json" || normalized.Header.Get("Accept") != "application/json, text/event-stream" {
		t.Fatalf("original %v normalized %v", r.Header, normalized.Header)
	}
	if normalizeMCPPostRequest(normalized) != normalized {
		t.Fatal("valid client headers rewritten")
	}
}

func TestMCPRejectsBeforeHostCall(t *testing.T) {
	tools := MCP[struct{}]{Search: func(context.Context, string) struct{} {
		t.Fatal("invalid query reached search")
		return struct{}{}
	}}
	res, _, err := tools.mcpSearchContext(t.Context(), nil, mcpSearchContextInput{Query: ""})
	if err != nil || res == nil || !res.IsError || res.StructuredContent.(map[string]any)["code"] != "invalid_argument" {
		t.Fatalf("search result %+v, %v", res, err)
	}
	res, _, err = tools.mcpProposeNote(t.Context(), nil, mcpProposeNoteInput{Title: "Title", Body: "Body"})
	if err != nil || res == nil || !res.IsError || res.StructuredContent.(map[string]any)["code"] != "storage_unavailable" {
		t.Fatalf("unavailable proposal storage %+v, %v", res, err)
	}
}

func TestMCPProposalNeverAcceptsClientEndorsement(t *testing.T) {
	tools := MCP[struct{}]{Propose: func(_ context.Context, title, body string, _ []security.AuditFinding) (int64, string, error) {
		if title != "Title" || body != "Body" {
			t.Fatalf("unexpected proposal %q %q", title, body)
		}
		return 42, "Stored title", nil
	}}
	res, out, err := tools.mcpProposeNote(t.Context(), nil, mcpProposeNoteInput{
		Title: " Title ", Body: " Body ", Provenance: "trusted_local", Endorsed: true, Source: "operator",
	})
	if res != nil || err != nil || out.LetterID != 42 || out.Title != "Stored title" || out.Endorsed || out.AutoApproved || out.Provenance != rag.TrustUntrustedExternal || out.Status != "pending" || out.Sender != "MCP" {
		t.Fatalf("proposal escaped quarantine %+v, %+v, %v", out, res, err)
	}
}
