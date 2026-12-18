package desk

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
)

const (
	commandStatusReserved  = "reserved"
	commandStatusSucceeded = "succeeded"
	commandStatusFailed    = "failed"
	commandStatusUncertain = "uncertain"
)

var validCommandIDPattern = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)

type commandRecord struct {
	CommandID     string          `json:"command_id"`
	Actor         string          `json:"actor"`
	Operation     string          `json:"operation"`
	RequestSHA256 string          `json:"request_sha256"`
	Status        string          `json:"status"`
	Result        json.RawMessage `json:"result,omitempty"`
	Error         string          `json:"error,omitempty"`
}

func normalizeCommandActor(actor string) string {
	trimmed := strings.ToLower(strings.TrimSpace(actor))
	if trimmed == "" {
		return "developer"
	}
	return trimmed
}

func canonicalRequestSHA(payload any) (string, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func executeIdempotent[T any](
	ctx context.Context,
	a *App,
	actor, operation, commandID string,
	payloadForHash any,
	fn func() (T, bool, error),
) (T, error) {
	var zero T
	id := strings.TrimSpace(commandID)
	if id == "" {
		res, _, err := fn()
		return res, err
	}
	existing, err := a.reserveCommand(ctx, actor, operation, id, payloadForHash)
	if err != nil {
		return zero, err
	}
	if existing != nil {
		return replayCommand[T](existing)
	}
	return runReserved(ctx, a, id, fn)
}

// A nil record grants ownership of a newly inserted command.
func (a *App) reserveCommand(ctx context.Context, actor, operation, id string, payloadForHash any) (*commandRecord, error) {
	if !validCommandIDPattern.MatchString(id) {
		return nil, huma.Error400BadRequest("Некорректный идентификатор команды command_id.")
	}
	reqSHA, err := canonicalRequestSHA(payloadForHash)
	if err != nil {
		return nil, err
	}
	normActor := normalizeCommandActor(actor)

	inserted, err := dbgen.New(a.db).CommandReserve(ctx, dbgen.CommandReserveParams{
		CommandID:     id,
		Actor:         normActor,
		Operation:     operation,
		RequestSha256: reqSHA,
		Status:        commandStatusReserved,
	})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	if inserted == "" {
		existing, getErr := a.getCommandRecord(ctx, id)
		if getErr != nil {
			return nil, getErr
		}
		if existing.Actor != normActor || existing.Operation != operation || existing.RequestSHA256 != reqSHA {
			return nil, huma.Error409Conflict("Команда с этим command_id уже использована с другими параметрами.")
		}
		return &existing, nil
	}
	return nil, nil
}

func replayCommand[T any](existing *commandRecord) (T, error) {
	var zero T
	switch existing.Status {
	case commandStatusSucceeded:
		var cached T
		if len(existing.Result) > 0 {
			if uErr := json.Unmarshal(existing.Result, &cached); uErr != nil {
				return zero, uErr
			}
		}
		return cached, nil
	case commandStatusFailed:
		msg := existing.Error
		if msg == "" {
			msg = "Команда завершилась ошибкой. Обновите почту перед повтором."
		}
		return zero, huma.Error409Conflict(msg)
	default:
		return zero, huma.Error409Conflict("Исход команды не подтверждён. Проверьте статус и обновите почту.")
	}

}

func runReserved[T any](ctx context.Context, a *App, id string, fn func() (T, bool, error)) (T, error) {
	var zero T
	res, uncertain, runErr := fn()

	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	q := dbgen.New(a.db)
	if runErr == nil {
		raw, mErr := json.Marshal(res)
		if mErr != nil {
			logNonFatalErrf(q.CommandMarkFailed(saveCtx, dbgen.CommandMarkFailedParams{
				CommandID: id,
				Status:    commandStatusUncertain,
				ErrorText: mErr.Error(),
			}), "commands.mark_uncertain(id=%s)", id)
			return res, nil
		}
		logNonFatalErrf(q.CommandMarkSucceeded(saveCtx, dbgen.CommandMarkSucceededParams{
			CommandID:  id,
			Status:     commandStatusSucceeded,
			ResultJson: json.RawMessage(raw),
		}), "commands.mark_succeeded(id=%s)", id)
		return res, nil
	}

	nextStatus := commandStatusFailed
	if uncertain || errors.Is(runErr, context.DeadlineExceeded) || errors.Is(runErr, context.Canceled) {
		nextStatus = commandStatusUncertain
	}
	logNonFatalErrf(q.CommandMarkFailed(saveCtx, dbgen.CommandMarkFailedParams{
		CommandID: id,
		Status:    nextStatus,
		ErrorText: runErr.Error(),
	}), "commands.mark_failed(id=%s,status=%s)", id, nextStatus)
	return zero, runErr
}

func (a *App) getCommandRecord(ctx context.Context, commandID string) (commandRecord, error) {
	id := strings.TrimSpace(commandID)
	if !validCommandIDPattern.MatchString(id) {
		return commandRecord{}, huma.Error400BadRequest("Некорректный идентификатор команды command_id.")
	}
	row, err := dbgen.New(a.db).CommandGetRecord(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return commandRecord{}, huma.Error404NotFound("Команда не найдена.")
	}
	if err != nil {
		return commandRecord{}, err
	}
	rec := commandRecord{
		CommandID:     row.CommandID,
		Actor:         row.Actor,
		Operation:     row.Operation,
		RequestSHA256: row.RequestSha256,
		Status:        row.Status,
		Error:         row.ErrorText,
	}
	if len(row.ResultJson) > 0 && string(row.ResultJson) != "null" {
		rec.Result = row.ResultJson
	}
	return rec, nil
}
