package desk

import (
	"context"
	"strings"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/knowledge"
)

// Legacy requests retain the readers' historical response format and lookup rules.
func isVernierV3URI(raw string) bool {
	scheme, rest, ok := strings.Cut(strings.TrimSpace(raw), "://")
	authority, _, _ := strings.Cut(rest, "/")
	return ok && strings.EqualFold(scheme, "vernier") && !strings.EqualFold(authority, "resources")
}

func (a *App) vernierURIContext() knowledge.VernierURIContext {
	ref := a.identity
	repo, ok := a.repos[a.project]
	if a.project == "" || !ok || ref.ProjectID == "" || ref.RepositoryID == "" {
		return knowledge.VernierURIContext{}
	}
	return knowledge.VernierURIContext{
		// Desk serves one persisted project per App. Use its stable ID for
		// self until Desk has an independent instance registry.
		InstanceID:           ref.ProjectID,
		SelectedProjectID:    ref.ProjectID,
		SelectedRepositoryID: ref.RepositoryID,
		Projects: []knowledge.VernierURIProject{{
			ID:                  ref.ProjectID,
			DefaultRepositoryID: ref.RepositoryID,
			Repositories: []knowledge.VernierURIRepository{{
				ID:         ref.RepositoryID,
				LegacyKeys: []string{repo.Key},
			}},
		}},
	}
}

func (a *App) vernierURISources(ctx context.Context) ([]knowledge.VernierURISource, error) {
	// The App database is the active project's RAG store. Resolution only
	// needs the registered source keys.
	rows, err := a.db.Query(ctx, `SELECT source_key FROM rag_sources`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (knowledge.VernierURISource, error) {
		key, err := pgx.RowTo[string](row)
		return knowledge.VernierURISource{Slug: strings.ToLower(key), StorageKey: key}, err
	})
}
