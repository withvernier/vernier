package integrations

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/projection"
)

func loadMCPTaskActionability(ctx context.Context, tx pgx.Tx, tasks []MCPTaskSummary, taskCount int) error {
	if len(tasks) == 0 {
		return nil
	}
	viewer, err := mcpActionabilityViewer(ctx, dbgen.New(tx))
	if err != nil {
		return err
	}
	// Use the full summary count so an exact lookup can include a task
	// outside the shared loader's default page, including closed tasks.
	page, err := projection.LoadTaskActionability(ctx, tx, projection.ActionabilityListOptions{
		Viewer: viewer, IncludeClosed: true, Limit: taskCount,
	})
	if err != nil {
		return err
	}
	byID := make(map[string]*MCPTaskSummary, len(tasks))
	for i := range tasks {
		byID[tasks[i].ID] = &tasks[i]
	}
	for _, step := range page.Tasks {
		if task := byID[step.TaskID]; task != nil {
			task.actionability = &step
		}
	}
	return nil
}

func mcpActionabilityViewer(ctx context.Context, q *dbgen.Queries) (string, error) {
	p := deskkit.PrincipalFromContext(ctx)
	id := strings.TrimSpace(p.ActorID)
	if p.CanReviewOrMerge() {
		if id == "" {
			return "local", nil
		}
		return id, nil
	}
	if !p.IsAgent() || id == "" {
		return "", nil
	}
	// Agent credentials can belong to a human. Such a credential must
	// never acquire the human's reviewer identity in the projection.
	actor, err := q.IdentityGetActor(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if actor.Kind == "agent" && actor.DisabledAt == nil {
		return id, nil
	}
	return "", nil
}
