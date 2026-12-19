package reports

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/transaction"
)

type Friction struct {
	ResolveTask func(context.Context, *dbgen.Queries, string) (string, error)
	DB          dbgen.DBTX
}

func (a Friction) CheckTaint(ctx context.Context, q *dbgen.Queries, runID int64, taskKey string) error {
	var taskID string
	if strings.TrimSpace(taskKey) != "" {
		if resolved, err := a.ResolveTask(ctx, q, taskKey); err == nil {
			taskID = resolved
		}
	}
	if runID > 0 {
		st, err := transaction.ReadLineageTaintState(ctx, a.DB, runID, taskID)
		if err == nil {
			if st.IsActiveTaint() {
				return transaction.TaintBlockedError{Message: fmt.Sprintf("IFC taint: отправка отчёта о трении заблокирована для run #%d (источник: %s)", runID, st.Source)}
			}
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return transaction.TaintBlockedError{Message: "IFC taint: ошибка проверки статуса запуска (fail-closed)"}
		}
	}
	if taskID != "" {
		if coord.HasActiveTaskTaintFailClosed(ctx, q, taskID) {
			return transaction.TaintBlockedError{Message: fmt.Sprintf("IFC taint: отправка отчёта о трении заблокирована для задачи %s", taskKey)}
		}
		return nil
	}
	if runID == 0 && coord.HasActiveTaintFailClosed(ctx, q) {
		return transaction.TaintBlockedError{Message: "IFC taint: активен неподтверждённый taint в проекте"}
	}
	return nil
}
