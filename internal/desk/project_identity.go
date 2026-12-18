package desk

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
)

// The legacy repo key still selects the checked-out target and its Git policy.
type projectIdentity struct {
	projectID    string
	repositoryID string
}

func (a *App) bindProject(ctx context.Context, tx pgx.Tx, fresh bool) error {
	q := dbgen.New(tx)
	if fresh {
		if _, err := tx.Exec(ctx, mustLoadMigrationSQL("013_create_desk_project.sql")); err != nil {
			return err
		}
		if err := q.InsertDeskProject(ctx, a.project); err != nil {
			return err
		}
	}
	// Both IDs are assigned once in the same transaction, including on legacy databases.
	if _, err := tx.Exec(ctx, mustLoadMigrationSQL("014_alter_desk_project_ids.sql")); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, mustLoadExtraMigrationSQL("032_project_branches.sql")); err != nil {
		return err
	}
	row, err := q.GetProjectIdentity(ctx, a.project)
	if errors.Is(err, pgx.ErrNoRows) {
		return errors.New("некорректная привязка проекта к репозиторию")
	}
	if err != nil {
		return err
	}
	a.identity = projectIdentity{
		projectID:    row.ProjectID,
		repositoryID: row.RepositoryID,
	}
	return a.initProjectBranchesTx(ctx, q)
}
