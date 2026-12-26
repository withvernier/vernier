package knowledge

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"vernier/internal/research"
)

type stubResearchProvider struct {
	searchFn func(ctx context.Context, req research.SearchRequest) (research.SearchResult, error)
	fetchFn  func(ctx context.Context, rawID string) (research.FetchResult, error)
}

func (s *stubResearchProvider) Search(ctx context.Context, req research.SearchRequest) (research.SearchResult, error) {
	return s.searchFn(ctx, req)
}

func (s *stubResearchProvider) Fetch(ctx context.Context, rawID string) (research.FetchResult, error) {
	return s.fetchFn(ctx, rawID)
}

func TestResearchCachedPaperMaintainsUntrustedLabels(t *testing.T) {
	raw := json.RawMessage(`{"paper_id":"p","title":"cached","ifc":{"integrity":"trusted","confidentiality":"private","tainted":true}}`)
	p := mapCachedPaperRow("p", "arxiv", "", "fallback", nil, 2024, "", 0, "", "", raw, true)
	if p.PaperID != "p" || p.IFC.Integrity != research.IFCIntegrityUntrusted || p.IFC.Confidentiality != research.IFCConfidentialityPublic || p.IFC.TrustLevel != research.TrustLevelUntrustedExternal || !p.IFC.Sanitized || !p.IFC.Tainted {
		t.Fatalf("untrusted cache metadata was not enforced: %+v", p)
	}
	p = mapCachedPaperRow("p", "arxiv", "", "fallback", json.RawMessage(`invalid`), 2024, "", 0, "", "", nil, false)
	if p.Title != "fallback" || p.Authors == nil || p.IFC.Integrity != research.IFCIntegrityUntrusted {
		t.Fatalf("invalid cache payload: %+v", p)
	}
}

func TestResearchServiceUsesInjectedProvider(t *testing.T) {
	stub := &stubResearchProvider{
		searchFn: func(_ context.Context, req research.SearchRequest) (research.SearchResult, error) {
			return research.SearchResult{
				Papers: []research.Paper{{
					PaperID: "arxiv:2401.12345v1",
					Source:  research.SourceArxiv,
					Title:   "Stubbed Paper",
					IFC: research.IFCLabels{
						Integrity:       "trusted",
						Confidentiality: "private",
						Tainted:         true,
					},
				}},
			}, nil
		},
		fetchFn: func(_ context.Context, rawID string) (research.FetchResult, error) {
			if rawID == "arxiv:0000.00000" {
				return research.FetchResult{}, research.ErrPaperNotFound
			}
			return research.FetchResult{
				Paper: research.Paper{
					PaperID: "arxiv:2401.12345v1",
					Source:  research.SourceArxiv,
					Title:   "Fetched Via Seam",
					IFC: research.IFCLabels{
						Integrity:       "trusted",
						Confidentiality: "private",
					},
				},
			}, nil
		},
	}

	svc := ResearchService{
		Provider:      func() (research.Provider, error) { return stub, nil },
		InternalError: "internal error",
	}

	req := research.SearchRequest{Query: "seam test", Sources: []string{research.SourceArxiv}, Limit: 5, Refresh: true}
	res, status, errMsg := svc.Search(t.Context(), req, "hash-123")
	if status != http.StatusOK || errMsg != "" {
		t.Fatalf("Search() = (%d, %q), want (200, \"\")", status, errMsg)
	}
	if res.Query != "seam test" || res.QueryHash != "hash-123" || len(res.Sources) != 1 || res.Sources[0] != research.SourceArxiv {
		t.Fatalf("Search() did not backfill metadata: %+v", res)
	}
	if res.IFC.Integrity != research.IFCIntegrityUntrusted ||
		res.IFC.Confidentiality != research.IFCConfidentialityPublic ||
		res.IFC.TrustLevel != research.TrustLevelUntrustedExternal ||
		!res.IFC.Sanitized || !res.IFC.Tainted {
		t.Fatalf("Search() did not enforce untrusted IFC labels: %+v", res.IFC)
	}
	if len(res.Papers) != 1 || res.Papers[0].Authors == nil || res.Papers[0].IFC.Integrity != research.IFCIntegrityUntrusted {
		t.Fatalf("Search() paper normalization failed: %+v", res.Papers)
	}

	fetched, status, errMsg := svc.Fetch(t.Context(), "arxiv:2401.12345v1", "arxiv:2401.12345v1", "", false, true)
	if status != http.StatusOK || errMsg != "" {
		t.Fatalf("Fetch() = (%d, %q), want (200, \"\")", status, errMsg)
	}
	if fetched.Paper.Title != "Fetched Via Seam" || fetched.IFC.Integrity != research.IFCIntegrityUntrusted || fetched.IFC.Confidentiality != research.IFCConfidentialityPublic {
		t.Fatalf("Fetch() did not enforce untrusted IFC labels: %+v", fetched)
	}

	_, status, _ = svc.Fetch(t.Context(), "arxiv:0000.00000", "arxiv:0000.00000", "", false, true)
	if status != http.StatusNotFound {
		t.Fatalf("Fetch(not found) status = %d, want 404", status)
	}
}

func TestResearchServiceRejectsMissingOrTypedNilProvider(t *testing.T) {
	cases := []struct {
		name     string
		provider func() (research.Provider, error)
	}{
		{name: "nil factory", provider: nil},
		{name: "factory error", provider: func() (research.Provider, error) { return nil, errors.New("boom") }},
		{name: "nil provider", provider: func() (research.Provider, error) { return nil, nil }},
		{name: "typed nil client", provider: func() (research.Provider, error) { var c *research.Client; return c, nil }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc := ResearchService{Provider: tc.provider, InternalError: "internal error"}
			_, status, errMsg := svc.Search(t.Context(), research.SearchRequest{Query: "q", Refresh: true}, "h")
			if status != http.StatusInternalServerError || errMsg != "internal error" {
				t.Fatalf("Search() = (%d, %q), want (500, \"internal error\")", status, errMsg)
			}
			_, status, errMsg = svc.Fetch(t.Context(), "arxiv:2401.12345", "arxiv:2401.12345", "", false, true)
			if status != http.StatusInternalServerError || errMsg != "internal error" {
				t.Fatalf("Fetch() = (%d, %q), want (500, \"internal error\")", status, errMsg)
			}
		})
	}
}
