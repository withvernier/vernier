package research

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"vernier/pkg/pluginapi"
)

const maxInvertedIndexPositions = 2048

type openAlexSearchResponse struct {
	Results []openAlexWork `json:"results"`
}

type openAlexWork struct {
	ID                    string           `json:"id"`
	DOI                   string           `json:"doi"`
	DisplayName           string           `json:"display_name"`
	PublicationYear       int              `json:"publication_year"`
	CitedByCount          int              `json:"cited_by_count"`
	Authorships           []openAlexAuthor `json:"authorships"`
	PrimaryLocation       *openAlexLoc     `json:"primary_location"`
	AbstractInvertedIndex map[string][]int `json:"abstract_inverted_index"`
}

type openAlexAuthor struct {
	Author struct {
		DisplayName string `json:"display_name"`
	} `json:"author"`
}

type openAlexLoc struct {
	LandingPageURL string `json:"landing_page_url"`
	Source         *struct {
		DisplayName string `json:"display_name"`
	} `json:"source"`
}

func (c *Client) searchOpenAlex(ctx context.Context, query string, limit int) ([]pluginapi.ResearchPaper, error) {
	q := url.Values{}
	q.Set("search", query)
	q.Set("per-page", strconv.Itoa(limit))
	q.Set("select", "id,doi,display_name,publication_year,cited_by_count,authorships,primary_location,abstract_inverted_index")

	endpoint := strings.TrimRight(c.openAlexBaseURL, "/") + "/works?" + q.Encode()
	raw, err := c.doGET(ctx, SourceOpenAlex, endpoint, "application/json")
	if err != nil {
		return nil, fmt.Errorf("openalex search: %w", err)
	}
	var payload openAlexSearchResponse
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, fmt.Errorf("openalex json decode: %w", err)
	}
	papers := make([]pluginapi.ResearchPaper, 0, len(payload.Results))
	for _, w := range payload.Results {
		if p, ok := mapOpenAlexWork(w); ok {
			papers = append(papers, p)
		}
	}
	return papers, nil
}

func (c *Client) fetchOpenAlexWork(ctx context.Context, upstreamID string) (pluginapi.ResearchPaper, bool, error) {
	pathID := strings.TrimSpace(upstreamID)
	if strings.HasPrefix(pathID, "10.") {
		pathID = "https://doi.org/" + pathID
	}
	endpoint := strings.TrimRight(c.openAlexBaseURL, "/") + "/works/" + url.PathEscape(pathID)
	raw, err := c.doGET(ctx, SourceOpenAlex, endpoint, "application/json")
	if errors.Is(err, errUpstreamNotFound) {
		return pluginapi.ResearchPaper{}, false, nil
	}
	if err != nil {
		return pluginapi.ResearchPaper{}, false, fmt.Errorf("openalex fetch: %w", err)
	}
	var work openAlexWork
	if err := json.Unmarshal(raw, &work); err != nil {
		return pluginapi.ResearchPaper{}, false, fmt.Errorf("openalex work decode: %w", err)
	}
	p, ok := mapOpenAlexWork(work)
	return p, ok, nil
}

func mapOpenAlexWork(w openAlexWork) (pluginapi.ResearchPaper, bool) {
	workID := extractOpenAlexID(w.ID)
	if workID == "" {
		return pluginapi.ResearchPaper{}, false
	}
	authors := make([]string, 0, len(w.Authorships))
	for _, a := range w.Authorships {
		if name := strings.TrimSpace(a.Author.DisplayName); name != "" {
			authors = append(authors, name)
		}
	}
	venue := ""
	paperURL := strings.TrimSpace(w.ID)
	if w.PrimaryLocation != nil {
		if w.PrimaryLocation.Source != nil {
			venue = strings.TrimSpace(w.PrimaryLocation.Source.DisplayName)
		}
		if u := strings.TrimSpace(w.PrimaryLocation.LandingPageURL); u != "" {
			paperURL = u
		}
	}
	paper := pluginapi.ResearchPaper{
		PaperID:   "openalex:" + workID,
		Source:    SourceOpenAlex,
		DOI:       NormalizeDOI(w.DOI),
		Title:     w.DisplayName,
		Authors:   authors,
		Year:      w.PublicationYear,
		Venue:     venue,
		Citations: w.CitedByCount,
		URL:       paperURL,
		Abstract:  ReconstructAbstract(w.AbstractInvertedIndex),
	}
	return normalizePaper(paper, true), true
}

func extractOpenAlexID(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	for _, prefix := range []string{
		"https://openalex.org/",
		"http://openalex.org/",
		"https://api.openalex.org/works/",
		"http://api.openalex.org/works/",
		"openalex:",
	} {
		if rest, ok := trimPrefixFold(s, prefix); ok {
			s = rest
			break
		}
	}
	if idx := strings.IndexAny(s, "?#"); idx >= 0 {
		s = s[:idx]
	}
	return strings.Trim(strings.TrimSpace(s), "/")
}

// ReconstructAbstract rebuilds plain text from OpenAlex abstract_inverted_index with strict bounds.
func ReconstructAbstract(inv map[string][]int) string {
	if len(inv) == 0 {
		return ""
	}
	maxPos := -1
	for _, positions := range inv {
		for _, pos := range positions {
			if pos < 0 || pos >= maxInvertedIndexPositions {
				continue
			}
			if pos > maxPos {
				maxPos = pos
			}
		}
	}
	if maxPos < 0 {
		return ""
	}
	tokens := make([]string, maxPos+1)
	for word, positions := range inv {
		w := strings.TrimSpace(word)
		if w == "" {
			continue
		}
		for _, pos := range positions {
			if pos >= 0 && pos <= maxPos && tokens[pos] == "" {
				tokens[pos] = w
			}
		}
	}
	var b strings.Builder
	for _, tok := range tokens {
		if tok == "" {
			continue
		}
		if b.Len() > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(tok)
	}
	return b.String()
}
