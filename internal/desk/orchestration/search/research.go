package search

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/knowledge"
	"vernier/internal/desk/pgops"
)

type Research struct{ knowledge.ResearchService }

func (a Research) Handler() knowledge.ResearchHandler {
	return knowledge.ResearchHandler{Service: a.ResearchService, RecordTaint: a.RecordTaint}
}

func (a Research) RecordTaint(ctx context.Context, runID int64, taskID, source string) {
	if a.Queries == nil || runID <= 0 || !deskkit.IsUUID(strings.TrimSpace(taskID)) {
		return
	}
	q := a.Queries
	marked, err := q.TaintMarkRun(ctx, dbgen.TaintMarkRunParams{
		ID:          runID,
		TaskID:      strings.TrimSpace(taskID),
		TaintSource: source,
	})
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			pgops.LogNonFatalErr("research.taint_mark_run", err)
		}
		return
	}
	if marked.ParentRunID != nil && *marked.ParentRunID > 0 {
		pgops.LogNonFatalErr("research.taint_propagate_ancestors", q.TaintPropagateToAncestors(ctx, dbgen.TaintPropagateToAncestorsParams{
			TaintSource: fmt.Sprintf("child_run:%d:%s", marked.ID, source),
			ParentRunID: *marked.ParentRunID,
		}))
	}
}
