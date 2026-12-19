package desk

import (
	"context"
	"fmt"
	"strings"
	"time"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/integrations"
	"vernier/internal/gitcheck"
	"vernier/internal/rag"
)

func (a *App) mcpListTasks(ctx context.Context, filter string) ([]integrations.MCPTaskSummary, error) {
	out := []integrations.MCPTaskSummary{}
	if a.db == nil {
		return out, nil
	}
	qCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	rows, err := dbgen.New(a.db).MCPListTasks(qCtx)
	if err != nil {
		return out, err
	}
	upperFilter := strings.ToUpper(filter)
	for _, r := range rows {
		var num int64
		if r.Number != nil {
			num = int64(*r.Number)
		}
		item := integrations.MCPTaskSummary{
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

func (a *App) mcpSearch(ctx context.Context, query string) SearchResponse {
	resp, _ := a.searchContext(ctx, query)
	if resp.Hits == nil {
		resp.Hits = []rag.Hit{}
	}
	if resp.GitRef != nil && resp.GitRef.Refs == nil {
		resp.GitRef.Refs = []gitcheck.ResolvedRef{}
	}
	return resp
}
