package knowledge

import (
	"math"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"vernier/internal/desk/deskkit"
	"vernier/internal/security"
)

type ragSourceDocument struct {
	URI           string `json:"uri"`
	RelPath       string `json:"rel_path"`
	Title         string `json:"title"`
	ChunkCount    int64  `json:"chunk_count"`
	EmbeddedCount int64  `json:"embedded_count"`
	ByteSize      int64  `json:"byte_size"`
	IndexedAt     string `json:"indexed_at"`
	Trust         string `json:"trust"`
	Authority     int16  `json:"authority"`
}

type ragSourceDocumentsResponse struct {
	SourceKey string              `json:"source_key"`
	Documents []ragSourceDocument `json:"documents"`
	Total     int64               `json:"total"`
	Limit     int                 `json:"limit"`
	Offset    int                 `json:"offset"`
}

// Keep the source and filtered total in the result even when the requested page is empty.
const ragSourceDocumentsSQL = `
WITH matching AS (
    SELECT id, rel_path, uri, title, size_bytes, updated_at
    FROM rag_documents
    WHERE source_key = $1
      AND ($2 = '' OR strpos(lower(rel_path), lower($2)) > 0 OR strpos(lower(title), lower($2)) > 0)
), page AS (
    SELECT *
    FROM matching
    ORDER BY rel_path
    LIMIT $3 OFFSET $4
)
SELECT s.source_key, s.trust, s.authority, totals.total,
       COALESCE(p.uri, ''), COALESCE(p.rel_path, ''), COALESCE(p.title, ''),
       COALESCE(p.size_bytes, 0), p.updated_at, chunks.total, chunks.embedded
FROM rag_sources s
CROSS JOIN (SELECT count(*) AS total FROM matching) totals
LEFT JOIN page p ON true
CROSS JOIN LATERAL (
    SELECT count(*) AS total, count(embedding) AS embedded
    FROM rag_chunks
    WHERE doc_id = p.id
) chunks
WHERE s.source_key = $1
ORDER BY p.rel_path
`

func (a *RAGHandler) listSourceDocuments(w http.ResponseWriter, r *http.Request, params url.Values) {
	key := strings.TrimSpace(params.Get("documents_for"))
	filter := strings.TrimSpace(params.Get("q"))
	limit, limitErr := parseRangeInt(params.Get("limit"), 1, 200, 50)
	offset, offsetErr := parseRangeInt(params.Get("offset"), 0, math.MaxInt, 0)
	if len(params["documents_for"]) != 1 || !ragSourceKeyRe.MatchString(key) ||
		limitErr != nil || offsetErr != nil || !utf8.ValidString(filter) || strings.ContainsRune(filter, 0) {
		deskkit.WriteSecurityError(w, r, http.StatusBadRequest, "Check documents_for, q, limit (1–200), and offset (0 or greater).")
		return
	}

	ctx := r.Context()
	rows, err := a.Service.db.Query(ctx, ragSourceDocumentsSQL, key, filter, limit, offset)
	if err != nil {
		deskkit.WriteSecurityError(w, r, http.StatusInternalServerError, deskkit.InternalAPIErrorMessage)
		return
	}
	defer rows.Close()

	resp := ragSourceDocumentsResponse{Documents: make([]ragSourceDocument, 0), Limit: limit, Offset: offset}
	for rows.Next() {
		var doc ragSourceDocument
		var indexedAt *time.Time
		if err := rows.Scan(&resp.SourceKey, &doc.Trust, &doc.Authority, &resp.Total,
			&doc.URI, &doc.RelPath, &doc.Title, &doc.ByteSize, &indexedAt, &doc.ChunkCount, &doc.EmbeddedCount); err != nil {
			deskkit.WriteSecurityError(w, r, http.StatusInternalServerError, deskkit.InternalAPIErrorMessage)
			return
		}
		if indexedAt != nil {
			doc.IndexedAt = indexedAt.UTC().Format(time.RFC3339)
			doc.Title, _, _ = security.Redact(ctx, doc.Title)
			resp.Documents = append(resp.Documents, doc)
		}
	}
	if rows.Err() != nil {
		deskkit.WriteSecurityError(w, r, http.StatusInternalServerError, deskkit.InternalAPIErrorMessage)
		return
	}
	if resp.SourceKey == "" {
		deskkit.WriteSecurityError(w, r, http.StatusNotFound, "RAG source not found.")
		return
	}
	deskkit.WriteJSON(w, http.StatusOK, resp)
}
