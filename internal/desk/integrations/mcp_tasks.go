package integrations

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/dbgen"
)

func ListMCPTasks(ctx context.Context, db *pgxpool.Pool, filter string) ([]MCPTaskSummary, error) {
	out := []MCPTaskSummary{}
	if db == nil {
		return out, nil
	}
	qCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	rows, err := dbgen.New(db).MCPListTasks(qCtx)
	if err != nil {
		return out, err
	}
	upperFilter := strings.ToUpper(filter)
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
		if filter != "" && strings.ToUpper(item.Key) != upperFilter && item.ID != filter {
			continue
		}
		out = append(out, item)
	}
	return out, nil
}
