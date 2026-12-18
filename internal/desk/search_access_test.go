package desk

import (
	"context"
	"net/http"
	"testing"

	"vernier/internal/gitcheck"
	"vernier/internal/viking"
)

func TestSearchCanceledContextFailsClosed(t *testing.T) {
	repo, _ := seedOpenSpecCatalogRepo(t)
	a := &App{project: repo.Key, repos: map[string]gitcheck.Repository{repo.Key: repo}}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	res, code := a.searchContext(ctx, "OpenSpec")
	if code != http.StatusForbidden || res.Available || res.Status != viking.StatusAccessUnknown || len(res.Hits) > 0 || res.GitRef != nil {
		t.Fatalf("expected fail-closed canceled search, got HTTP %d %+v", code, res)
	}
}

func TestSearchStandaloneAndEmptyContext(t *testing.T) {
	repo, _ := seedOpenSpecCatalogRepo(t)
	a := &App{project: repo.Key, repos: map[string]gitcheck.Repository{repo.Key: repo}}
	if res, code := a.searchContext(t.Context(), "OpenViking"); code != http.StatusOK || len(res.Hits) == 0 {
		t.Fatal(res)
	}
	for _, capability := range []string{"", "context-sources"} {
		_, res, err := a.mcpGetContextPack(t.Context(), nil, mcpGetContextPackInput{Query: "zzxunfindablesynthetic", Capability: capability})
		if err != nil || res.CatalogNote != "" || len(res.Specs)+len(res.ADRs) > 0 || res.Architecture != nil {
			t.Fatalf("catalog leaked: %+v %v", res, err)
		}
	}
}
