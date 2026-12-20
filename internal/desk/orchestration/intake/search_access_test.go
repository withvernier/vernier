package intake_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"vernier/internal/desk/integrations"
	"vernier/internal/gitcheck"
	"vernier/internal/rag"
)

type mcpSpecSummary = integrations.MCPSpecSummary

func TestSearchCanceledContextFailsClosed(t *testing.T) {
	repo, _ := seedOpenSpecCatalogRepo(t)
	a := &App{project: repo.Key, repos: map[string]gitcheck.Repository{repo.Key: repo}}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	res, code := a.search().Search(ctx, "OpenSpec")
	if code != http.StatusForbidden || res.Available || res.Status != rag.StatusAccessUnknown || len(res.Hits) > 0 || res.GitRef != nil {
		t.Fatalf("expected fail-closed canceled search, got HTTP %d %+v", code, res)
	}
}

func TestSearchStandaloneAndEmptyContext(t *testing.T) {
	repo, _ := seedOpenSpecCatalogRepo(t)
	a := &App{project: repo.Key, repos: map[string]gitcheck.Repository{repo.Key: repo}}
	if res, code := a.search().Search(t.Context(), "OpenViking"); code != http.StatusOK || len(res.Hits) == 0 {
		t.Fatal(res)
	}
	handler := mcpHandler(a)
	for _, capability := range []string{"", "context-sources"} {
		rec := postMCP(t, handler, map[string]any{
			"jsonrpc": "2.0", "id": 1, "method": "tools/call",
			"params": map[string]any{
				"name":      "sdd_get_context_pack",
				"arguments": map[string]string{"query": "zzxunfindablesynthetic", "capability": capability},
			},
		})
		var response struct {
			Result struct {
				IsError           bool
				StructuredContent *struct {
					CatalogNote  string `json:"catalog_note"`
					Specs        []mcpSpecSummary
					ADRs         []json.RawMessage
					Architecture any
				}
			}
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		res := response.Result.StructuredContent
		if rec.Code != http.StatusOK || response.Result.IsError || res == nil || res.CatalogNote != "" || res.Specs == nil || res.ADRs == nil ||
			len(res.Specs)+len(res.ADRs) > 0 || res.Architecture != nil {
			t.Fatalf("unexpected context pack: HTTP %d %s", rec.Code, rec.Body.String())
		}
	}
}
