package rag

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
)

const (
	maxHits              = 8
	maxQueryBytes        = 1000
	resourcePrefix       = "vernier://resources/"
	legacyResourcePrefix = "viking://resources/"
	maxDecodePasses      = 2
)

// Backends, modes, and statuses identify the search provider and outcome.
const (
	BackendLocalBM25       = "local_bm25"
	ModeTextFallback       = "text_fallback"
	ModeBM25Fallback       = "bm25_fallback"
	ModeUndisclosed        = "undisclosed"
	StatusAccessDenied     = "access_denied"
	StatusAccessUnknown    = "access_unknown"
	StatusOK               = "ok"
	StatusNoMatches        = "no_matches"
	StatusBadQuery         = "bad_query"
	StatusUnconfigured     = "unconfigured"
	StatusIndexUnavailable = "index_unavailable"
)

var (
	ErrAccessDenied       = errors.New("доступ к источнику запрещён")
	ErrAccessUnknown      = errors.New("не удалось подтвердить доступ к источнику")
	ErrBadQuery           = errors.New("некорректный запрос поиска")
	ErrUnavailable        = errors.New("индекс поиска недоступен")
	ErrInvalidResourceURI = errors.New("некорректный URI ресурса (ожидается vernier://resources/ или viking://resources/)")
)

// Hit projects only the metadata needed to render a search result.
type Hit struct {
	URI, Abstract, Title, Version string
	Digest                        string `json:"Digest,omitempty"`
	Verification                  string `json:"Verification,omitempty"`
	Score                         float64
}

// SearchResult reports scoped hits alongside explicit search diagnostics.
type SearchResult struct {
	Scope       string `json:"scope"`
	Backend     string `json:"backend"`
	Mode        string `json:"mode,omitempty"`
	Degraded    bool   `json:"degraded,omitempty"`
	Status      string `json:"status"`
	Reason      string `json:"reason,omitempty"`
	Limitation  string `json:"limitation,omitempty"`
	FilteredOut int    `json:"filtered_out,omitempty"`
	Truncated   int    `json:"truncated,omitempty"`
	Hits        []Hit  `json:"hits"`
}

// ValidateQuery rejects empty, oversized, or NUL-containing queries without echoing query text.
func ValidateQuery(q string) error {
	if strings.TrimSpace(q) == "" || len(q) > maxQueryBytes || strings.ContainsRune(q, 0) {
		return ErrBadQuery
	}
	return nil
}

// ValidateResourceURI strictly validates a vernier://resources/ or viking://resources/ URI
// against path traversal, percent-encoded traversal/separators (%2e, %2f, %5c, double-encoding),
// control characters, query/fragment injection, and escaping outside the configured scope.
func ValidateResourceURI(uri, scope string) error {
	if err := checkRawResourceURI(uri); err != nil {
		return err
	}
	var normScope string
	if scope != "" {
		decodedScope, err := decodeResourceURI(scope, "")
		if err != nil {
			return err
		}
		normScope = strings.TrimRight(decodedScope, "/") + "/"
		if !strings.HasPrefix(uri, normScope) {
			return fmt.Errorf("%w: выход за пределы области scope", ErrInvalidResourceURI)
		}
	}
	_, err := decodeResourceURI(uri, normScope)
	return err
}

func decodeResourceURI(uri, normScope string) (string, error) {
	if err := checkRawResourceURI(uri); err != nil {
		return "", err
	}
	cur := uri
	for pass := 0; pass < maxDecodePasses; pass++ {
		next, err := url.PathUnescape(cur)
		if err != nil {
			return "", fmt.Errorf("%w: некорректное percent-кодирование", ErrInvalidResourceURI)
		}
		if next == cur {
			break
		}
		if err := checkRawResourceURI(next); err != nil {
			return "", err
		}
		if normScope != "" && !strings.HasPrefix(next, normScope) {
			return "", fmt.Errorf("%w: выход за пределы области scope после декодирования", ErrInvalidResourceURI)
		}
		cur = next
	}
	// Reject over-encoded URIs that still decode further after maxDecodePasses (e.g., triple-encoded %25252e).
	if strings.Contains(cur, "%") {
		extra, err := url.PathUnescape(cur)
		if err != nil || extra != cur {
			return "", fmt.Errorf("%w: избыточное или некорректное percent-кодирование", ErrInvalidResourceURI)
		}
	}
	return cur, nil
}

func stripResourcePrefix(uri string) (string, bool) {
	if rest, ok := strings.CutPrefix(uri, resourcePrefix); ok {
		return rest, true
	}
	if rest, ok := strings.CutPrefix(uri, legacyResourcePrefix); ok {
		return rest, true
	}
	return "", false
}

func checkRawResourceURI(uri string) error {
	rest, ok := stripResourcePrefix(uri)
	if !ok {
		return fmt.Errorf("%w: требуется префикс %s или %s", ErrInvalidResourceURI, resourcePrefix, legacyResourcePrefix)
	}
	for i := 0; i < len(uri); i++ {
		b := uri[i]
		if b < 0x20 || b == 0x7f {
			return fmt.Errorf("%w: запрещённые управляющие символы", ErrInvalidResourceURI)
		}
	}
	if strings.ContainsAny(uri, "?#\\") {
		return fmt.Errorf("%w: запрещённые символы в URI", ErrInvalidResourceURI)
	}
	lower := strings.ToLower(uri)
	for _, forbidden := range []string{"%2e", "%2f", "%5c", "%00", "%0a", "%0d"} {
		if strings.Contains(lower, forbidden) {
			return fmt.Errorf("%w: запрещённая percent-последовательность", ErrInvalidResourceURI)
		}
	}
	if rest == "" || strings.HasPrefix(rest, "/") || strings.Contains(rest, "//") {
		return fmt.Errorf("%w: пустой путь или двойной слэш", ErrInvalidResourceURI)
	}
	trimmed := strings.TrimSuffix(rest, "/")
	if trimmed == "" {
		return fmt.Errorf("%w: отсутствует сегмент ресурса", ErrInvalidResourceURI)
	}
	for _, part := range strings.Split(trimmed, "/") {
		if part == "" || part == "." || part == ".." {
			return fmt.Errorf("%w: обнаружен path traversal сегмент", ErrInvalidResourceURI)
		}
	}
	return nil
}

func joinLimitations(primary string, filteredOut, truncated int) string {
	var parts []string
	if primary != "" {
		parts = append(parts, primary)
	}
	if filteredOut > 0 {
		parts = append(parts, fmt.Sprintf("Отброшено совпадений вне области или неподходящего типа: %d.", filteredOut))
	}
	if truncated > 0 {
		parts = append(parts, fmt.Sprintf("Выдача ограничена лимитом %d (скрыто: %d).", maxHits, truncated))
	}
	return strings.Join(parts, " ")
}
