package research

import "time"

const (
	// DefaultArxivBaseURL is the official arXiv Atom API origin.
	DefaultArxivBaseURL = "https://export.arxiv.org"
	// DefaultOpenAlexBaseURL is the official OpenAlex REST API origin.
	DefaultOpenAlexBaseURL = "https://api.openalex.org"

	// SourceArxiv identifies records sourced from arXiv.
	SourceArxiv = "arxiv"
	// SourceOpenAlex identifies records sourced from OpenAlex.
	SourceOpenAlex = "openalex"

	// MaxAbstractRunes enforces the strict upper bound on returned paper abstracts.
	MaxAbstractRunes = 1200
	// MaxTitleRunes caps paper titles to a safe length.
	MaxTitleRunes = 400
	// MaxResponseBytes caps upstream HTTP response bodies to prevent memory abuse.
	MaxResponseBytes = 2 << 20 // 2 MiB
	// DefaultTimeout is the upstream HTTP client timeout.
	DefaultTimeout = 10 * time.Second
	// DefaultLimit is the default result count for search queries.
	DefaultLimit = 5
	// MaxLimit is the maximum result count for search queries.
	MaxLimit = 20

	// IFCIntegrityUntrusted marks all scientific external metadata as untrusted.
	IFCIntegrityUntrusted = "untrusted"
	// IFCConfidentialityPublic marks scientific paper metadata as public.
	IFCConfidentialityPublic = "public"
	// TrustLevelUntrustedExternal matches security.TrustUntrustedExternal.
	TrustLevelUntrustedExternal = "untrusted_external"
)

// IFCLabels attaches explicit 2D IFC provenance and sanitization flags to research outputs.
type IFCLabels struct {
	Integrity       string   `json:"integrity"`
	Confidentiality string   `json:"confidentiality"`
	TrustLevel      string   `json:"trust_level"`
	Tainted         bool     `json:"tainted"`
	Sanitized       bool     `json:"sanitized"`
	AuditBlocked    bool     `json:"audit_blocked,omitempty"`
	AuditFlags      []string `json:"audit_flags,omitempty"`
}

// DefaultIFCLabels returns the canonical IFC label baseline for external scientific data.
func DefaultIFCLabels() IFCLabels {
	return IFCLabels{
		Integrity:       IFCIntegrityUntrusted,
		Confidentiality: IFCConfidentialityPublic,
		TrustLevel:      TrustLevelUntrustedExternal,
		Sanitized:       true,
	}
}

// Paper represents a sanitized, strictly typed scientific publication record.
type Paper struct {
	PaperID   string    `json:"paper_id"`
	Source    string    `json:"source"`
	DOI       string    `json:"doi,omitempty"`
	Title     string    `json:"title"`
	Authors   []string  `json:"authors"`
	Year      int       `json:"year,omitempty"`
	Venue     string    `json:"venue,omitempty"`
	Citations int       `json:"citations"`
	URL       string    `json:"url"`
	Abstract  string    `json:"abstract"`
	IFC       IFCLabels `json:"ifc"`
}

// SearchRequest describes a scientific literature query across allowlisted sources.
type SearchRequest struct {
	Query   string   `json:"query"`
	Sources []string `json:"sources,omitempty"`
	Limit   int      `json:"limit,omitempty"`
	Offline bool     `json:"offline,omitempty"`
	Refresh bool     `json:"refresh,omitempty"`
	RunID   int64    `json:"run_id,omitempty"`
	TaskID  string   `json:"task_id,omitempty"`
}

// SearchResult is the sanitized response returned by research search operations.
type SearchResult struct {
	Query           string    `json:"query"`
	QueryHash       string    `json:"query_hash"`
	Sources         []string  `json:"sources"`
	Papers          []Paper   `json:"papers"`
	Cached          bool      `json:"cached"`
	OfflineFallback bool      `json:"offline_fallback,omitempty"`
	Warnings        []string  `json:"warnings,omitempty"`
	IFC             IFCLabels `json:"ifc"`
}

// FetchResult is the sanitized response returned for a single paper lookup.
type FetchResult struct {
	Paper           Paper     `json:"paper"`
	Cached          bool      `json:"cached"`
	OfflineFallback bool      `json:"offline_fallback,omitempty"`
	Warnings        []string  `json:"warnings,omitempty"`
	IFC             IFCLabels `json:"ifc"`
}
