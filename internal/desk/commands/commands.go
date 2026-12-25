package commands

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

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

const commandErrorEnvelopePrefix = "vrn-err-v1:"

type commandErrorEnvelope struct {
	Status int    `json:"status,omitempty"`
	Error  string `json:"error,omitempty"`
}

type CommandRecord struct {
	CommandID     string          `json:"command_id"`
	Actor         string          `json:"actor"`
	Operation     string          `json:"operation"`
	RequestSHA256 string          `json:"request_sha256"`
	Status        string          `json:"status"`
	Result        json.RawMessage `json:"result,omitempty"`
	Error         string          `json:"error,omitempty"`
	ErrorStatus   int             `json:"error_status,omitempty"`
}

func classifyCommandError(err error) (int, string) {
	if err == nil {
		return 0, ""
	}
	var statusErr interface{ GetStatus() int }
	if errors.As(err, &statusErr) {
		if code := statusErr.GetStatus(); code > 0 {
			return code, err.Error()
		}
	}
	var appErr *deskkit.Error
	if errors.As(err, &appErr) {
		status := appErr.HTTPStatus()
		msg := appErr.Detail
		if msg == "" {
			if status == http.StatusInternalServerError {
				msg = deskkit.InternalAPIErrorMessage
			} else {
				msg = appErr.Error()
			}
		}
		return status, msg
	}
	var p deskkit.Problem
	switch {
	case errors.Is(err, deskkit.Stale) || errors.Is(err, pgx.ErrNoRows):
		return http.StatusConflict, deskkit.Stale.Error()
	case errors.Is(err, deskkit.MissingConfirmation):
		return http.StatusUnprocessableEntity, deskkit.MissingConfirmation.Error()
	case errors.Is(err, deskkit.ErrTaintBlocked):
		return http.StatusForbidden, err.Error()
	case errors.As(err, &p):
		return http.StatusBadRequest, p.Error()
	case errors.Is(err, context.DeadlineExceeded):
		return http.StatusGatewayTimeout, err.Error()
	case errors.Is(err, context.Canceled):
		return http.StatusRequestTimeout, err.Error()
	default:
		return http.StatusInternalServerError, err.Error()
	}
}

func encodeCommandError(err error) (string, int) {
	status, msg := classifyCommandError(err)
	if status <= 0 {
		return msg, 0
	}
	raw, mErr := json.Marshal(commandErrorEnvelope{Status: status, Error: msg})
	if mErr != nil {
		return msg, status
	}
	return commandErrorEnvelopePrefix + string(raw), status
}

func decodeCommandError(raw string) (string, int) {
	payload, ok := strings.CutPrefix(raw, commandErrorEnvelopePrefix)
	if !ok {
		return raw, 0
	}
	var env commandErrorEnvelope
	if err := json.Unmarshal([]byte(payload), &env); err != nil {
		return raw, 0
	}
	if env.Status == 0 && env.Error == "" {
		return raw, 0
	}
	return env.Error, env.Status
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
		return nil, deskkit.BadRequest("Некорректный идентификатор команды command_id.")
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
			return nil, deskkit.Conflict("Команда с этим command_id уже использована с другими параметрами.")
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
		if existing.ErrorStatus >= http.StatusBadRequest && existing.ErrorStatus <= 599 {
			return zero, deskkit.StatusError(existing.ErrorStatus, msg)
		}
		return zero, deskkit.Conflict(msg)
	default:
		return zero, deskkit.Conflict("Исход команды не подтверждён. Проверьте статус и обновите почту.")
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
			encodedErr, _ := encodeCommandError(mErr)
			pgops.LogNonFatalErrf(q.CommandMarkFailed(saveCtx, dbgen.CommandMarkFailedParams{
				CommandID: id,
				Status:    CommandStatusUncertain,
				ErrorText: encodedErr,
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

	encodedErr, errStatus := encodeCommandError(runErr)
	nextStatus := CommandStatusFailed
	if uncertain ||
		errors.Is(runErr, context.DeadlineExceeded) ||
		errors.Is(runErr, context.Canceled) ||
		errStatus == http.StatusGatewayTimeout ||
		errStatus == http.StatusRequestTimeout {
		nextStatus = CommandStatusUncertain
	}
	pgops.LogNonFatalErrf(q.CommandMarkFailed(saveCtx, dbgen.CommandMarkFailedParams{
		CommandID: id,
		Status:    nextStatus,
		ErrorText: encodedErr,
	}), "commands.mark_failed(id=%s,status=%s)", id, nextStatus)
	return zero, runErr
}

func (a *Store) GetCommandRecord(ctx context.Context, commandID string) (CommandRecord, error) {
	id := strings.TrimSpace(commandID)
	if !validCommandIDPattern.MatchString(id) {
		return CommandRecord{}, deskkit.BadRequest("Некорректный идентификатор команды command_id.")
	}
	row, err := dbgen.New(a.DB).CommandGetRecord(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return CommandRecord{}, deskkit.NotFound("Команда не найдена.")
	}
	if err != nil {
		return CommandRecord{}, err
	}
	errMsg, errStatus := decodeCommandError(row.ErrorText)
	rec := CommandRecord{
		CommandID:     row.CommandID,
		Actor:         row.Actor,
		Operation:     row.Operation,
		RequestSHA256: row.RequestSha256,
		Status:        row.Status,
		Error:         errMsg,
		ErrorStatus:   errStatus,
	}
	if len(row.ResultJson) > 0 && string(row.ResultJson) != "null" {
		rec.Result = row.ResultJson
	}
	return rec, nil
}

type Store struct{ DB *pgxpool.Pool }
