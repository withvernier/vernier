package knowledge

import (
	"context"
	"net/http"
	"net/url"

	"vernier/internal/research"
)

// ResearchHTTPHeaders carries the 2D IFC headers returned by research endpoints.
type ResearchHTTPHeaders struct {
	IFCIntegrity       string
	IFCConfidentiality string
	TrustLevel         string
}

// SearchHTTP executes ResearchHandler.Search and returns the decoded result and IFC headers.
func (a ResearchHandler) SearchHTTP(ctx context.Context, rawBody []byte) (research.SearchResult, ResearchHTTPHeaders, int, string) {
	res := InvokeKnowledgeHTTP(ctx, http.MethodPost, "/search", "", nil, rawBody, a.Search)
	out, status, errMsg := DecodeKnowledgeJSON[research.SearchResult](res)
	return out, extractResearchHeaders(res.Header), status, errMsg
}

// FetchPaperHTTP executes ResearchHandler.FetchPaper and returns the decoded result and IFC headers.
func (a ResearchHandler) FetchPaperHTTP(ctx context.Context, id, offline, refresh, runID, taskID string) (research.FetchResult, ResearchHTTPHeaders, int, string) {
	rawQuery := BuildQueryString(map[string]string{
		"offline": offline,
		"refresh": refresh,
		"run_id":  runID,
		"task_id": taskID,
	})
	res := InvokeKnowledgeHTTP(ctx, http.MethodGet, "/paper/"+url.PathEscape(id), rawQuery, map[string]string{"id": id}, nil, a.FetchPaper)
	out, status, errMsg := DecodeKnowledgeJSON[research.FetchResult](res)
	return out, extractResearchHeaders(res.Header), status, errMsg
}

func extractResearchHeaders(h http.Header) ResearchHTTPHeaders {
	return ResearchHTTPHeaders{
		IFCIntegrity:       h.Get("X-VRN-IFC-Integrity"),
		IFCConfidentiality: h.Get("X-VRN-IFC-Confidentiality"),
		TrustLevel:         h.Get("X-VRN-Trust-Level"),
	}
}
