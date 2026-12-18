package research

import (
	"context"
	"encoding/xml"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

type arxivFeed struct {
	XMLName xml.Name     `xml:"feed"`
	Entries []arxivEntry `xml:"entry"`
}

type arxivEntry struct {
	ID              string          `xml:"id"`
	Title           string          `xml:"title"`
	Summary         string          `xml:"summary"`
	Published       string          `xml:"published"`
	Authors         []arxivAuthor   `xml:"author"`
	DOI             string          `xml:"doi"`
	JournalRef      string          `xml:"journal_ref"`
	PrimaryCategory arxivCategory   `xml:"primary_category"`
	Links           []arxivLink     `xml:"link"`
}

type arxivAuthor struct {
	Name string `xml:"name"`
}

type arxivCategory struct {
	Term string `xml:"term,attr"`
}

type arxivLink struct {
	Href string `xml:"href,attr"`
	Rel  string `xml:"rel,attr"`
	Type string `xml:"type,attr"`
}

func (c *Client) searchArxiv(ctx context.Context, query string, limit int) ([]Paper, error) {
	q := url.Values{}
	q.Set("search_query", "all:"+query)
	q.Set("start", "0")
	q.Set("max_results", strconv.Itoa(limit))
	q.Set("sortBy", "relevance")
	q.Set("sortOrder", "descending")

	endpoint := strings.TrimRight(c.arxivBaseURL, "/") + "/api/query?" + q.Encode()
	return c.fetchArxivFeed(ctx, endpoint)
}

func (c *Client) fetchArxivByID(ctx context.Context, arxivID string) (Paper, bool, error) {
	q := url.Values{}
	q.Set("id_list", arxivID)
	q.Set("max_results", "1")

	endpoint := strings.TrimRight(c.arxivBaseURL, "/") + "/api/query?" + q.Encode()
	papers, err := c.fetchArxivFeed(ctx, endpoint)
	if err != nil {
		return Paper{}, false, err
	}
	if len(papers) == 0 {
		return Paper{}, false, nil
	}
	return papers[0], true, nil
}

func (c *Client) fetchArxivFeed(ctx context.Context, endpoint string) ([]Paper, error) {
	raw, err := c.doGET(ctx, endpoint, "application/atom+xml, application/xml")
	if err != nil {
		return nil, fmt.Errorf("arxiv request: %w", err)
	}
	dec, err := NewSafeXMLDecoder(raw)
	if err != nil {
		return nil, fmt.Errorf("arxiv xml guard: %w", err)
	}
	var feed arxivFeed
	if err := dec.Decode(&feed); err != nil {
		return nil, fmt.Errorf("arxiv xml decode: %w", err)
	}
	papers := make([]Paper, 0, len(feed.Entries))
	for _, entry := range feed.Entries {
		p, ok := mapArxivEntry(ctx, entry)
		if ok {
			papers = append(papers, p)
		}
	}
	return papers, nil
}

func mapArxivEntry(ctx context.Context, e arxivEntry) (Paper, bool) {
	rawID := extractArxivID(e.ID)
	if rawID == "" {
		return Paper{}, false
	}
	authors := make([]string, 0, len(e.Authors))
	for _, a := range e.Authors {
		if name := strings.TrimSpace(a.Name); name != "" {
			authors = append(authors, name)
		}
	}
	year := parsePublishedYear(e.Published)
	venue := strings.TrimSpace(e.JournalRef)
	if venue == "" && strings.TrimSpace(e.PrimaryCategory.Term) != "" {
		venue = "arXiv:" + strings.TrimSpace(e.PrimaryCategory.Term)
	}
	paperURL := strings.TrimSpace(e.ID)
	for _, l := range e.Links {
		if l.Rel == "alternate" && strings.TrimSpace(l.Href) != "" {
			paperURL = strings.TrimSpace(l.Href)
			break
		}
	}
	paper := Paper{
		PaperID:  "arxiv:" + rawID,
		Source:   SourceArxiv,
		DOI:      strings.TrimSpace(e.DOI),
		Title:    e.Title,
		Authors:  authors,
		Year:     year,
		Venue:    venue,
		URL:      paperURL,
		Abstract: e.Summary,
	}
	return SanitizePaper(ctx, paper), true
}

func extractArxivID(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	for _, prefix := range []string{
		"https://arxiv.org/abs/",
		"http://arxiv.org/abs/",
		"https://export.arxiv.org/abs/",
		"http://export.arxiv.org/abs/",
		"arxiv:",
		"arXiv:",
	} {
		if strings.HasPrefix(s, prefix) {
			s = strings.TrimPrefix(s, prefix)
			break
		}
	}
	s = strings.TrimSpace(strings.Trim(s, "/"))
	if idx := strings.IndexAny(s, "?#"); idx >= 0 {
		s = s[:idx]
	}
	return s
}

func parsePublishedYear(published string) int {
	s := strings.TrimSpace(published)
	if len(s) < 4 {
		return 0
	}
	yr, err := strconv.Atoi(s[:4])
	if err != nil || yr < 1900 || yr > 2200 {
		return 0
	}
	return yr
}

func (c *Client) doGET(ctx context.Context, rawURL, accept string) ([]byte, error) {
	u, err := ValidateTargetURL(rawURL, c.allowLoopbackForTest)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("User-Agent", c.userAgent)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, errUpstreamNotFound
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("upstream HTTP %d", resp.StatusCode)
	}
	return readLimitedBody(resp.Body, c.maxResponseBytes)
}
