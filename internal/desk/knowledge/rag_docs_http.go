package knowledge

import (
	"math"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"vernier/internal/desk/dbgen"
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
	rows, err := dbgen.New(a.Service.db).RagListSourceDocuments(ctx, dbgen.RagListSourceDocumentsParams{
		SourceKey: key, Filter: filter, PageLimit: int64(limit), PageOffset: int64(offset),
	})
	if err != nil {
		deskkit.WriteSecurityError(w, r, http.StatusInternalServerError, deskkit.InternalAPIErrorMessage)
		return
	}
	if len(rows) == 0 {
		deskkit.WriteSecurityError(w, r, http.StatusNotFound, "RAG source not found.")
		return
	}
	resp := ragSourceDocumentsResponse{
		SourceKey: rows[0].SourceKey, Total: rows[0].Total, Limit: limit, Offset: offset,
		Documents: make([]ragSourceDocument, 0, len(rows)),
	}
	for _, row := range rows {
		if row.IndexedAt == nil {
			continue
		}
		title, _, _ := security.Redact(ctx, row.Title)
		resp.Documents = append(resp.Documents, ragSourceDocument{
			URI: row.Uri, RelPath: row.RelPath, Title: title, ByteSize: row.ByteSize,
			ChunkCount: row.ChunkCount, EmbeddedCount: row.EmbeddedCount,
			IndexedAt: row.IndexedAt.UTC().Format(time.RFC3339), Trust: row.Trust, Authority: row.Authority,
		})
	}
	deskkit.WriteJSON(w, http.StatusOK, resp)
}
