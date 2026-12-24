package integrations

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
)

func ListMCPTasks(ctx context.Context, db *pgxpool.Pool, filter string) ([]MCPTaskSummary, error) {
	out := []MCPTaskSummary{}
	p := deskkit.PrincipalFromContext(ctx)
	if db == nil || (!p.IsOperator() && !p.IsAgent()) {
		return out, nil
	}
	qCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	err := pgx.BeginTxFunc(qCtx, db, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		rows, err := dbgen.New(tx).MCPListTasks(qCtx)
		if err != nil {
			return err
		}
		out = filterMCPTaskSummaries(rows, filter)
		return loadMCPTaskActionability(qCtx, tx, out, len(rows))
	})
	if err != nil {
		return []MCPTaskSummary{}, err
	}
	return out, nil
}

func filterMCPTaskSummaries(rows []dbgen.MCPListTasksRow, filter string) []MCPTaskSummary {
	out := []MCPTaskSummary{}
	for _, r := range rows {
		var num int64
		if r.Number != nil {
			num = int64(*r.Number)
		}
		item := MCPTaskSummary{
			ID:     r.ID,
			Key:    fmt.Sprintf("VRN-%d", num),
			Number: num,
			Title:  r.Title,
			Kind:   r.Kind,
			State:  r.State,
		}
		if filter != "" && !strings.EqualFold(item.Key, filter) && item.ID != filter {
			continue
		}
		out = append(out, item)
	}
	return out
}
