package knowledge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"time"

	"vernier/internal/desk/dbgen"
	"vernier/internal/research"
)

const (
	researchPaperCacheTTL = 7 * 24 * time.Hour
	researchQueryCacheTTL = 24 * time.Hour
)

// ResearchService executes research requests with an injected client and cache.
type ResearchService struct {
	Queries       *dbgen.Queries
	Client        func() (*research.Client, error)
	InternalError string
}

func (s ResearchService) Search(ctx context.Context, req research.SearchRequest, qHash string) (research.SearchResult, int, string) {
	q := s.Queries
	if !req.Refresh {
		if cached, ok := loadCachedResearchQuery(ctx, q, qHash); ok {
			return cached, http.StatusOK, ""
		}
	}
	if req.Offline {
		res, err := searchResearchOfflineFTS(ctx, q, req, qHash, false, "")
		if err != nil {
			return research.SearchResult{}, http.StatusInternalServerError, s.InternalError
		}
		return res, http.StatusOK, ""
	}
	cli, err := s.Client()
	if err != nil {
		return research.SearchResult{}, http.StatusInternalServerError, s.InternalError
	}
	res, searchErr := cli.Search(ctx, req)
	if searchErr != nil {
		fallback, fErr := searchResearchOfflineFTS(ctx, q, req, qHash, true, fmt.Sprintf("upstream unavailable (%v); served from offline PG17 FTS cache", searchErr))
		if fErr == nil && len(fallback.Papers) > 0 {
			return fallback, http.StatusOK, ""
		}
		return research.SearchResult{}, http.StatusBadGateway, fmt.Sprintf("Внешние научные источники недоступны: %v", searchErr)
	}
	s.persistResearchSearch(ctx, q, res)
	return res, http.StatusOK, ""
}

func (s ResearchService) Fetch(ctx context.Context, rawID, canonicalID, doiLookup string, offline, refresh bool) (research.FetchResult, int, string) {
	q := s.Queries
	cachedRow, cacheErr := q.ResearchGetPaperByIDOrDOI(ctx, dbgen.ResearchGetPaperByIDOrDOIParams{
		PaperID: canonicalID,
		Doi:     doiLookup,
	})
	hasCached := cacheErr == nil
	if hasCached && ((cachedRow.IsFresh && !refresh) || offline) {
		paper := mapCachedPaperRow(cachedRow.PaperID, cachedRow.Source, cachedRow.Doi, cachedRow.Title, cachedRow.Authors, cachedRow.PublishedYear, cachedRow.Venue, cachedRow.Citations, cachedRow.Url, cachedRow.Abstract, cachedRow.Payload, cachedRow.Tainted)
		return research.FetchResult{
			Paper:           paper,
			Cached:          true,
			OfflineFallback: offline && !cachedRow.IsFresh,
			IFC:             paper.IFC,
		}, http.StatusOK, ""
	}
	if offline {
		return research.FetchResult{}, http.StatusNotFound, "Статья не найдена в офлайн-кэше PG17."
	}
	cli, err := s.Client()
	if err != nil {
		return research.FetchResult{}, http.StatusInternalServerError, s.InternalError
	}
	res, fetchErr := cli.Fetch(ctx, rawID)
	if fetchErr != nil {
		if hasCached {
			paper := mapCachedPaperRow(cachedRow.PaperID, cachedRow.Source, cachedRow.Doi, cachedRow.Title, cachedRow.Authors, cachedRow.PublishedYear, cachedRow.Venue, cachedRow.Citations, cachedRow.Url, cachedRow.Abstract, cachedRow.Payload, cachedRow.Tainted)
			return research.FetchResult{
				Paper:           paper,
				Cached:          true,
				OfflineFallback: true,
				Warnings:        []string{fmt.Sprintf("upstream unavailable (%v); served stale cached paper", fetchErr)},
				IFC:             paper.IFC,
			}, http.StatusOK, ""
		}
		if errors.Is(fetchErr, research.ErrPaperNotFound) {
			return research.FetchResult{}, http.StatusNotFound, "Статья не найдена в arXiv/OpenAlex."
		}
		return research.FetchResult{}, http.StatusBadGateway, fmt.Sprintf("Ошибка запроса к научным источникам: %v", fetchErr)
	}
	s.persistResearchPaper(ctx, q, res.Paper)
	return res, http.StatusOK, ""
}

func loadCachedResearchQuery(ctx context.Context, q *dbgen.Queries, qHash string) (research.SearchResult, bool) {
	row, err := q.ResearchGetFreshQueryCache(ctx, qHash)
	if err != nil {
		return research.SearchResult{}, false
	}
	var res research.SearchResult
	if json.Unmarshal(row.Payload, &res) != nil {
		return research.SearchResult{}, false
	}
	res.Cached = true
	res.IFC.Integrity = research.IFCIntegrityUntrusted
	res.IFC.Confidentiality = research.IFCConfidentialityPublic
	res.IFC.TrustLevel = research.TrustLevelUntrustedExternal
	res.IFC.Sanitized = true
	return res, true
}

func searchResearchOfflineFTS(ctx context.Context, q *dbgen.Queries, req research.SearchRequest, qHash string, fallback bool, warning string) (research.SearchResult, error) {
	rows, err := q.ResearchSearchPapersOfflineFTS(ctx, dbgen.ResearchSearchPapersOfflineFTSParams{
		Sources:  req.Sources,
		RowLimit: int32(req.Limit),
		Query:    req.Query,
	})
	if err != nil {
		return research.SearchResult{}, err
	}
	papers := make([]research.Paper, 0, len(rows))
	ifc := research.DefaultIFCLabels()
	for _, row := range rows {
		p := mapCachedPaperRow(row.PaperID, row.Source, row.Doi, row.Title, row.Authors, row.PublishedYear, row.Venue, row.Citations, row.Url, row.Abstract, row.Payload, row.Tainted)
		if p.IFC.Tainted {
			ifc.Tainted = true
		}
		if p.IFC.AuditBlocked {
			ifc.AuditBlocked = true
		}
		papers = append(papers, p)
	}
	var warnings []string
	if warning != "" {
		warnings = []string{warning}
	}
	return research.SearchResult{
		Query:           req.Query,
		QueryHash:       qHash,
		Sources:         req.Sources,
		Papers:          papers,
		Cached:          true,
		OfflineFallback: fallback,
		Warnings:        warnings,
		IFC:             ifc,
	}, nil
}

func (s ResearchService) persistResearchSearch(ctx context.Context, q *dbgen.Queries, res research.SearchResult) {
	paperIDs := make([]string, 0, len(res.Papers))
	for _, p := range res.Papers {
		s.persistResearchPaper(ctx, q, p)
		paperIDs = append(paperIDs, p.PaperID)
	}
	sourcesJSON, err := json.Marshal(res.Sources)
	if err != nil {
		return
	}
	idsJSON, err := json.Marshal(paperIDs)
	if err != nil {
		return
	}
	payloadJSON, err := json.Marshal(res)
	if err != nil {
		return
	}
	if err := q.ResearchUpsertQueryCache(ctx, dbgen.ResearchUpsertQueryCacheParams{
		QueryHash: res.QueryHash,
		QueryText: res.Query,
		Sources:   sourcesJSON,
		PaperIds:  idsJSON,
		Payload:   payloadJSON,
		ExpiresAt: time.Now().UTC().Add(researchQueryCacheTTL),
	}); err != nil {
		log.Printf("desk: research.upsert_query_cache: %v", err)
	}
}

func (s ResearchService) persistResearchPaper(ctx context.Context, q *dbgen.Queries, p research.Paper) {
	authorsJSON, err := json.Marshal(p.Authors)
	if err != nil {
		authorsJSON = json.RawMessage(`[]`)
	}
	payloadJSON, err := json.Marshal(p)
	if err != nil {
		payloadJSON = json.RawMessage(`{}`)
	}
	if err := q.ResearchUpsertPaper(ctx, dbgen.ResearchUpsertPaperParams{
		PaperID:       p.PaperID,
		Source:        p.Source,
		Doi:           p.DOI,
		Title:         p.Title,
		Authors:       authorsJSON,
		PublishedYear: int32(p.Year),
		Venue:         p.Venue,
		Citations:     int32(p.Citations),
		Url:           p.URL,
		Abstract:      p.Abstract,
		Payload:       payloadJSON,
		Tainted:       p.IFC.Tainted,
		ExpiresAt:     time.Now().UTC().Add(researchPaperCacheTTL),
	}); err != nil {
		log.Printf("desk: research.upsert_paper_cache: %v", err)
	}
}

func mapCachedPaperRow(
	paperID, source, doi, title string,
	authorsRaw json.RawMessage,
	year int32,
	venue string,
	citations int32,
	paperURL, abstract string,
	payloadRaw json.RawMessage,
	tainted bool,
) research.Paper {
	var p research.Paper
	if len(payloadRaw) > 0 && json.Unmarshal(payloadRaw, &p) == nil && p.PaperID != "" {
		p.IFC.Integrity = research.IFCIntegrityUntrusted
		p.IFC.Confidentiality = research.IFCConfidentialityPublic
		p.IFC.TrustLevel = research.TrustLevelUntrustedExternal
		p.IFC.Sanitized = true
		if tainted {
			p.IFC.Tainted = true
		}
		return p
	}
	var authors []string
	_ = json.Unmarshal(authorsRaw, &authors)
	if authors == nil {
		authors = []string{}
	}
	ifc := research.DefaultIFCLabels()
	ifc.Tainted = tainted
	return research.Paper{
		PaperID:   paperID,
		Source:    source,
		DOI:       doi,
		Title:     title,
		Authors:   authors,
		Year:      int(year),
		Venue:     venue,
		Citations: int(citations),
		URL:       paperURL,
		Abstract:  abstract,
		IFC:       ifc,
	}
}
