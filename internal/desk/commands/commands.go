package commands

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
	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/pgops"
)

const (
	CommandStatusReserved  = "reserved"
	CommandStatusSucceeded = "succeeded"
	CommandStatusFailed    = "failed"
	CommandStatusUncertain = "uncertain"
)

var validCommandIDPattern = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)

type CommandRecord struct {
	CommandID     string          `json:"command_id"`
	Actor         string          `json:"actor"`
	Operation     string          `json:"operation"`
	RequestSHA256 string          `json:"request_sha256"`
	Status        string          `json:"status"`
	Result        json.RawMessage `json:"result,omitempty"`
	Error         string          `json:"error,omitempty"`
}

func CanonicalRequestSHA(payload any) (string, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func ExecuteIdempotent[T any](
	ctx context.Context,
	a *Store,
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
	existing, err := a.ReserveCommand(ctx, actor, operation, id, payloadForHash)
	if err != nil {
		return zero, err
	}
	if existing != nil {
		return ReplayCommand[T](existing)
	}
	return RunReserved(ctx, a, id, fn)
}

// A nil record grants ownership of a newly inserted command.
func (a *Store) ReserveCommand(ctx context.Context, actor, operation, id string, payloadForHash any) (*CommandRecord, error) {
	if !validCommandIDPattern.MatchString(id) {
		return nil, huma.Error400BadRequest("Некорректный идентификатор команды command_id.")
	}
	reqSHA, err := CanonicalRequestSHA(payloadForHash)
	if err != nil {
		return nil, err
	}
	normActor := deskkit.NormalizeCommandActor(actor)

	inserted, err := dbgen.New(a.DB).CommandReserve(ctx, dbgen.CommandReserveParams{
		CommandID:     id,
		Actor:         normActor,
		Operation:     operation,
		RequestSha256: reqSHA,
		Status:        CommandStatusReserved,
	})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	if inserted == "" {
		existing, getErr := a.GetCommandRecord(ctx, id)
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

func ReplayCommand[T any](existing *CommandRecord) (T, error) {
	var zero T
	switch existing.Status {
	case CommandStatusSucceeded:
		var cached T
		if len(existing.Result) > 0 {
			if uErr := json.Unmarshal(existing.Result, &cached); uErr != nil {
				return zero, uErr
			}
		}
		return cached, nil
	case CommandStatusFailed:
		msg := existing.Error
		if msg == "" {
			msg = "Команда завершилась ошибкой. Обновите почту перед повтором."
		}
		return zero, huma.Error409Conflict(msg)
	default:
		return zero, huma.Error409Conflict("Исход команды не подтверждён. Проверьте статус и обновите почту.")
	}

}

func RunReserved[T any](ctx context.Context, a *Store, id string, fn func() (T, bool, error)) (T, error) {
	var zero T
	res, uncertain, runErr := fn()

	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	q := dbgen.New(a.DB)
	if runErr == nil {
		raw, mErr := json.Marshal(res)
		if mErr != nil {
			pgops.LogNonFatalErrf(q.CommandMarkFailed(saveCtx, dbgen.CommandMarkFailedParams{
				CommandID: id,
				Status:    CommandStatusUncertain,
				ErrorText: mErr.Error(),
			}), "commands.mark_uncertain(id=%s)", id)
			return res, nil
		}
		pgops.LogNonFatalErrf(q.CommandMarkSucceeded(saveCtx, dbgen.CommandMarkSucceededParams{
			CommandID:  id,
			Status:     CommandStatusSucceeded,
			ResultJson: json.RawMessage(raw),
		}), "commands.mark_succeeded(id=%s)", id)
		return res, nil
	}

	nextStatus := CommandStatusFailed
	if uncertain || errors.Is(runErr, context.DeadlineExceeded) || errors.Is(runErr, context.Canceled) {
		nextStatus = CommandStatusUncertain
	}
	pgops.LogNonFatalErrf(q.CommandMarkFailed(saveCtx, dbgen.CommandMarkFailedParams{
		CommandID: id,
		Status:    nextStatus,
		ErrorText: runErr.Error(),
	}), "commands.mark_failed(id=%s,status=%s)", id, nextStatus)
	return zero, runErr
}

func (a *Store) GetCommandRecord(ctx context.Context, commandID string) (CommandRecord, error) {
	id := strings.TrimSpace(commandID)
	if !validCommandIDPattern.MatchString(id) {
		return CommandRecord{}, huma.Error400BadRequest("Некорректный идентификатор команды command_id.")
	}
	row, err := dbgen.New(a.DB).CommandGetRecord(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return CommandRecord{}, huma.Error404NotFound("Команда не найдена.")
	}
	if err != nil {
		return CommandRecord{}, err
	}
	rec := CommandRecord{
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

type Store struct{ DB *pgxpool.Pool }
