package desk

import (
	"context"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/merge"
)

type mergeWorker struct {
	mu      sync.Mutex
	id      string
	done    chan struct{}
	closed  bool
	prewarm mergePrewarmer
}

func (w *mergeWorker) close() {
	w.mu.Lock()
	w.closed = true
	done := w.done
	w.mu.Unlock()
	w.prewarm.close()
	// mergeFromMail owns its deadline. Keep the database open through the receipt write.
	if done != nil {
		<-done
	}
}

// The project lock is exclusive. No previous process can still own these commands.
func (a *App) reconcileMerges(ctx context.Context) error {
	return dbgen.New(a.db).CommandReconcileReservedMerges(ctx, dbgen.CommandReconcileReservedMergesParams{
		NextStatus:     commandStatusUncertain,
		ErrorText:      "Сервер перезапущен до подтверждения слияния. Сверьте Git перед новым решением.",
		ExpectedStatus: commandStatusReserved,
	})
}

func (input mergeRequest) confirmed() bool {
	return input.Confirm && input.Rev > 0 && input.Repo != "" && input.Source != "" &&
		input.SHA != "" && input.TargetHead != "" && input.Target != ""
}

func (a *App) queueMerge(ctx context.Context, actor string, input mergeRequest) (mergeResponse, error) {
	var zero mergeResponse
	id := strings.TrimSpace(input.CommandID)
	if id == "" || !input.confirmed() {
		return zero, huma.Error400BadRequest("Подтвердите обе ветки, версию и номер команды.")
	}
	w := &a.merges
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed || w.id != "" && w.id != id {
		return zero, huma.Error409Conflict("Слияние сейчас недоступно. Проверьте текущую команду.")
	}
	input.CommandID = ""
	existing, err := a.reserveCommand(ctx, actor, "git_merge", id, input)
	if err != nil {
		return zero, err
	}
	pending := mergeResponse{Pending: true}
	if existing != nil {
		if existing.Status == commandStatusReserved && w.id == id {
			return pending, nil
		}
		return replayCommand[mergeResponse](existing)
	}
	w.id, w.done = id, make(chan struct{})
	go a.finishMerge(context.WithoutCancel(ctx), id, input)
	return pending, nil
}

func (a *App) finishMerge(ctx context.Context, id string, input mergeRequest) {
	w := &a.merges
	defer func() {
		// A background goroutine runs outside the HTTP recovery middleware.
		if failure := recover(); failure != nil {
			log.Printf("Слияние прервано: %T", failure)
		}
		// A failed receipt write must not leave the UI waiting for a worker that exited.
		save, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := dbgen.New(a.db).CommandMarkReservedUncertain(save, dbgen.CommandMarkReservedUncertainParams{
			NextStatus:     commandStatusUncertain,
			ErrorText:      "Нет подтверждения результата слияния. Сверьте Git перед повтором.",
			CommandID:      id,
			ExpectedStatus: commandStatusReserved,
		}); err != nil {
			log.Printf("Не удалось сверить запись слияния: %T", err)
		}
		w.mu.Lock()
		defer w.mu.Unlock()
		close(w.done)
		w.id, w.done = "", nil
	}()
	_, _ = runReserved(ctx, a, id, func() (mergeResponse, bool, error) {
		result, err := a.mergeFromMail(ctx, input)
		return result, result.Merged || ctx.Err() != nil, mapAPIError(err)
	})
}

func (a *App) mergeOperationBudget() time.Duration {
	if a == nil || a.project == "" {
		return merge.DefaultMergeBudget
	}
	repo, ok := a.repos[a.project]
	if !ok {
		return merge.DefaultMergeBudget
	}
	policy, err := merge.LoadPolicy(repo)
	// This only estimates a deadline. prepareMerge and prepareBatchMerge still
	// load and enforce the complete trusted policy, rejecting invalid input.
	if err != nil {
		return merge.DefaultMergeBudget
	}
	return merge.OperationBudget(policy, derivedCommandTimeout)
}

func (a *App) mergeContext(parent context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(parent, a.mergeOperationBudget())
}
