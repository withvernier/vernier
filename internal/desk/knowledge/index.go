package knowledge

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	"vernier/internal/gitcheck"
	"vernier/internal/openspec"
	"vernier/internal/rag"
)

// SearchIssue describes a structured degradation, truncation, or security audit notice.
type SearchIssue struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// BuildHybridChunks reads the pinned commit supplied by Desk, even if HEAD moves.
func BuildHybridChunks(ctx context.Context, repo gitcheck.Repository, sha, scope string) ([]rag.DocChunk, []SearchIssue, error) {
	const partial = "Расширенный локальный индекс недоступен; индексирован базовый каталог OpenSpec/ADR."
	files, issues, err := indexDocuments(ctx, repo, sha, partial)
	if err != nil {
		return nil, nil, err
	}
	return rag.ChunkFiles(files, scope, sha), issues, nil
}

// Both indexes use the same path and content policy. Only the diagnostic text
// differs when Git can read the base catalog but not the expanded tree.
func indexDocuments(ctx context.Context, repo gitcheck.Repository, sha, partial string) (map[string]string, []SearchIssue, error) {
	var issues []SearchIssue
	files, err := repo.Documents(ctx, sha, IsLocalSearchDocument,
		"openspec/architecture.yaml", "openspec/specs", "openspec/changes", "docs", "README.md")
	if err != nil {
		files, err = repo.Documents(ctx, sha, openspec.IsDocument, "openspec/architecture.yaml", "openspec/specs", "docs/adr")
		if err != nil {
			return nil, nil, err
		}
		issues = append(issues, SearchIssue{Code: "local_index_partial", Message: partial})
	}
	// Documents returns a fresh map owned by this read.
	total := len(files)
	for path, body := range files {
		if len(body) > MaxLocalSearchDocBytes || !utf8.ValidString(body) || strings.IndexByte(body, 0) >= 0 {
			delete(files, path)
		}
	}
	if skipped := total - len(files); skipped > 0 {
		issues = append(issues, SearchIssue{
			Code: "local_index_skipped_docs",
			Message: fmt.Sprintf("%s %d %s (не-UTF-8 или превышен лимит размера).",
				pluralRu(skipped, "Пропущен", "Пропущено", "Пропущено"),
				skipped,
				pluralRu(skipped, "локальный документ", "локальных документа", "локальных документов")),
		})
	}
	return files, issues, nil
}

func pluralRu(n int, one, few, many string) string {
	if n < 0 {
		n = -n
	}
	if mod100 := n % 100; mod100 >= 11 && mod100 <= 14 {
		return many
	}
	switch n % 10 {
	case 1:
		return one
	case 2, 3, 4:
		return few
	default:
		return many
	}
}
