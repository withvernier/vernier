package project

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
)

type Binding struct {
	Identity                 deskkit.ProjectIdentity
	BaseBranch, ActiveBranch string
}

// LoadBinding checks the repository before initializing the branch mirror in the caller's transaction.
func LoadBinding(ctx context.Context, q *dbgen.Queries, repo, defaultBranch string) (Binding, error) {
	row, err := q.GetProjectIdentity(ctx, repo)
	if errors.Is(err, pgx.ErrNoRows) {
		return Binding{}, errors.New("некорректная привязка проекта к репозиторию")
	}
	if err != nil {
		return Binding{}, err
	}
	branches, err := q.InitProjectBranches(ctx, dbgen.InitProjectBranchesParams{Repo: repo, DefaultBranch: strings.TrimSpace(defaultBranch)})
	if err != nil {
		return Binding{}, err
	}
	return Binding{
		Identity:     deskkit.ProjectIdentity{ProjectID: row.ProjectID, RepositoryID: row.RepositoryID},
		BaseBranch:   branches.BaseBranch,
		ActiveBranch: branches.ActiveBranch,
	}, nil
}
