package integration

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/merge"
)

type Worker struct {
	mu             sync.Mutex
	id             string
	done           chan struct{}
	closed         bool
	prewarm        mergePrewarmer
	derivedTimeout time.Duration
}

const DefaultDerivedCommandTimeout = 2 * time.Minute

// SetDerivedCommandTimeout updates the command budget for this project only.
// A nonpositive duration restores the default.
func (w *Worker) SetDerivedCommandTimeout(timeout time.Duration) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.derivedTimeout = timeout
}

func (w *Worker) commandTimeout() time.Duration {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.derivedTimeout > 0 {
		return w.derivedTimeout
	}
	return DefaultDerivedCommandTimeout
}

func (w *Worker) Close() {
	w.mu.Lock()
	w.closed = true
	done := w.done
	w.mu.Unlock()
	w.prewarm.close()
	// MergeFromMail owns its deadline. Keep the database open through the receipt write.
	if done != nil {
		<-done
	}
}

// The project lock is exclusive. No previous process can still own these commands.
func (a *Service) ReconcileMerges(ctx context.Context) error {
	return dbgen.New(a.DB).CommandReconcileReservedMerges(ctx, dbgen.CommandReconcileReservedMergesParams{
		NextStatus:     a.UncertainStatus,
		ErrorText:      "Сервер перезапущен до подтверждения слияния. Сверьте Git перед новым решением.",
		ExpectedStatus: a.ReservedStatus,
	})
}

func (input MergeRequest) confirmed() bool {
	return input.Confirm && input.Rev > 0 && input.Repo != "" && input.Source != "" &&
		input.SHA != "" && input.TargetHead != "" && input.Target != ""
}

func (a *Service) QueueMerge(ctx context.Context, actor string, input MergeRequest) (MergeResponse, error) {
	var zero MergeResponse
	id := strings.TrimSpace(input.CommandID)
	if id == "" || !input.confirmed() {
		return zero, deskkit.BadRequest("Подтвердите обе ветки, версию и номер команды.")
	}
	w := a.Worker
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed || w.id != "" && w.id != id {
		return zero, deskkit.Conflict("Слияние сейчас недоступно. Проверьте текущую команду.")
	}
	input.CommandID = ""
	existing, err := a.ReserveMerge(ctx, actor, id, input, w.id == id)
	if err != nil {
		return zero, err
	}
	pending := MergeResponse{Pending: true}
	if existing != nil {
		return *existing, nil
	}
	w.id, w.done = id, make(chan struct{})
	go a.finishMerge(context.WithoutCancel(ctx), id, input)
	return pending, nil
}

func (a *Service) finishMerge(ctx context.Context, id string, input MergeRequest) {
	w := a.Worker
	defer func() {
		// A background goroutine runs outside the HTTP recovery middleware.
		if failure := recover(); failure != nil {
			slog.Warn(fmt.Sprintf("Слияние прервано: %T", failure))
		}
		// A failed receipt write must not leave the UI waiting for a worker that exited.
		save, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := dbgen.New(a.DB).CommandMarkReservedUncertain(save, dbgen.CommandMarkReservedUncertainParams{
			NextStatus:     a.UncertainStatus,
			ErrorText:      "Нет подтверждения результата слияния. Сверьте Git перед повтором.",
			CommandID:      id,
			ExpectedStatus: a.ReservedStatus,
		}); err != nil {
			slog.Warn(fmt.Sprintf("Не удалось сверить запись слияния: %T", err))
		}
		w.mu.Lock()
		defer w.mu.Unlock()
		close(w.done)
		w.id, w.done = "", nil
	}()
	a.RunReservedMerge(ctx, id, func() (MergeResponse, bool, error) {
		result, err := a.MergeFromMail(ctx, input)
		return result, result.Merged || ctx.Err() != nil, err
	})
}

func (a *Service) QueueMergeBatch(
	ctx context.Context,
	input MergeBatchRequest,
	reserve func(ctx context.Context, id string, payload MergeBatchRequest, running bool) (*MergeBatchResponse, error),
	runReserved func(ctx context.Context, id string, run func() (MergeBatchResponse, bool, error)),
) (MergeBatchResponse, error) {
	var zero MergeBatchResponse
	id := strings.TrimSpace(input.CommandID)
	if id == "" {
		return zero, deskkit.BadRequest("Подтвердите целевую ветку, версию, список веток и номер команды.")
	}
	if _, err := input.normalizedItems(); err != nil {
		return zero, err
	}
	w := a.Worker
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed || w.id != "" && w.id != id {
		return zero, deskkit.Conflict("Слияние сейчас недоступно. Проверьте текущую команду.")
	}
	payload := input
	payload.CommandID = ""
	existing, err := reserve(ctx, id, payload, w.id == id)
	if err != nil {
		return zero, err
	}
	if existing != nil {
		return *existing, nil
	}
	w.id, w.done = id, make(chan struct{})
	go a.finishMergeBatch(context.WithoutCancel(ctx), id, payload, runReserved)
	return MergeBatchResponse{Pending: true}, nil
}

func (a *Service) finishMergeBatch(
	ctx context.Context,
	id string,
	input MergeBatchRequest,
	runReserved func(ctx context.Context, id string, run func() (MergeBatchResponse, bool, error)),
) {
	w := a.Worker
	defer func() {
		if failure := recover(); failure != nil {
			slog.Warn(fmt.Sprintf("Пакетное слияние прервано: %T", failure))
		}
		save, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := dbgen.New(a.DB).CommandMarkReservedUncertain(save, dbgen.CommandMarkReservedUncertainParams{
			NextStatus:     a.UncertainStatus,
			ErrorText:      "Нет подтверждения результата пакетного слияния. Сверьте Git перед повтором.",
			CommandID:      id,
			ExpectedStatus: a.ReservedStatus,
		}); err != nil {
			slog.Warn(fmt.Sprintf("Не удалось сверить запись пакетного слияния: %T", err))
		}
		w.mu.Lock()
		defer w.mu.Unlock()
		close(w.done)
		w.id, w.done = "", nil
	}()
	runReserved(ctx, id, func() (MergeBatchResponse, bool, error) {
		result, err := a.MergeBatchFromMail(ctx, input)
		return result, result.Merged || ctx.Err() != nil, err
	})
}

func (a *Service) MergeOperationBudget() time.Duration {
	if a == nil || a.Project == "" {
		return merge.DefaultMergeBudget
	}
	repo, ok := a.Repos[a.Project]
	if !ok {
		return merge.DefaultMergeBudget
	}
	policy, err := merge.LoadPolicy(repo)
	// This only estimates a deadline. PrepareMerge and prepareBatchMerge still
	// load and enforce the complete trusted policy, rejecting invalid input.
	if err != nil {
		return merge.DefaultMergeBudget
	}
	return merge.OperationBudget(policy, a.Worker.commandTimeout())
}

func (a *Service) MergeContext(parent context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(parent, a.MergeOperationBudget())
}
