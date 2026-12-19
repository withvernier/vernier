package desk

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/danielgtaylor/huma/v2"

	"vernier/internal/coordinator"
	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
)

const (
	defaultChiefTurnsLimit    = 100
	maxChiefTurnsLimit        = 200
	defaultChiefSessionsLimit = 20
	maxChiefSessionsLimit     = 100
)

var errChiefSessionNotFound = coord.ErrChiefSessionNotFound

type CoordinatorChiefTurnsResponse = coord.CoordinatorChiefTurnsResponse
type CoordinatorChiefSessionsResponse = coord.CoordinatorChiefSessionsResponse

type chiefTurnsInput struct {
	SessionID int64 `query:"session_id" required:"false"`
	Limit     int   `query:"limit" required:"false"`
}

type chiefTurnsOutput struct{ Body CoordinatorChiefTurnsResponse }

type chiefSessionsInput struct {
	Limit int `query:"limit" required:"false"`
}

type chiefSessionsOutput struct {
	Body CoordinatorChiefSessionsResponse
}

// UnmarshalJSON tracks explicit include_intake=false while keeping omitted fields defaulted to true.
func (r *CoordinatorChiefWakeRequest) UnmarshalJSON(data []byte) error {
	var aux struct {
		Instruction   string `json:"instruction,omitempty"`
		ProfileID     string `json:"profile_id,omitempty"`
		IncludeIntake *bool  `json:"include_intake,omitempty"`
		Force         bool   `json:"force,omitempty"`
	}
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	r.Instruction = aux.Instruction
	r.ProfileID = aux.ProfileID
	r.Force = aux.Force
	if aux.IncludeIntake != nil {
		r.IncludeIntake = *aux.IncludeIntake
		r.skipIntake = !*aux.IncludeIntake
	} else {
		r.IncludeIntake = false
		r.skipIntake = false
	}
	return nil
}

func truncateOperatorInstruction(raw string) string {
	s := strings.TrimSpace(raw)
	maxBytes := coordinator.MaxChiefOperatorInstructionBytes
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	i := maxBytes
	for i > 0 && !utf8.RuneStart(s[i]) {
		i--
	}
	return s[:i]
}

func turnViewFromRow(r dbgen.CoordinatorTurn) CoordinatorTurnView {
	v := mapCoordinatorTurnRow(r)
	v.OperatorInstruction = r.OperatorInstruction
	return v
}

func (e *deskChiefEngine) maybeRunEphemeralIntake(
	ctx context.Context, q *dbgen.Queries, snap chiefStateSnapshot, sessionID int64, req CoordinatorChiefWakeRequest,
) (dbgen.CoordinatorTurn, []CoordinatorActionCardView, int, []string, bool) {
	if req.skipIntake {
		return dbgen.CoordinatorTurn{}, nil, 0, nil, false
	}
	return e.runEphemeralIntakeTurn(ctx, q, snap, sessionID, req.ProfileID)
}

func (a *App) registerCoordinatorChiefHistoryAPI(api huma.API, eng *deskChiefEngine, opOnly func(context.Context) error, errs []int) {
	huma.Register(api, huma.Operation{
		OperationID: "get-coordinator-chief-turns",
		Method:      http.MethodGet,
		Path:        "/api/coordinator/chief/turns",
		Summary:     "List Chief Coordinator turn history and linked Action Cards for a session in chronological order (operator-only)",
		Errors:      errs,
	}, func(ctx context.Context, in *chiefTurnsInput) (*chiefTurnsOutput, error) {
		if err := opOnly(ctx); err != nil {
			return nil, err
		}
		res, err := eng.listTurns(ctx, in.SessionID, in.Limit)
		return &chiefTurnsOutput{Body: res}, mapChiefErr(err)
	})
	huma.Register(api, huma.Operation{
		OperationID: "get-coordinator-chief-sessions",
		Method:      http.MethodGet,
		Path:        "/api/coordinator/chief/sessions",
		Summary:     "List Chief Coordinator sessions for the current project along with active_session_id (operator-only)",
		Errors:      errs,
	}, func(ctx context.Context, in *chiefSessionsInput) (*chiefSessionsOutput, error) {
		if err := opOnly(ctx); err != nil {
			return nil, err
		}
		res, err := eng.listSessions(ctx, in.Limit)
		return &chiefSessionsOutput{Body: res}, mapChiefErr(err)
	})
}

func (e *deskChiefEngine) listTurns(ctx context.Context, sessionID int64, limit int) (CoordinatorChiefTurnsResponse, error) {
	if e.app == nil || e.app.db == nil {
		return CoordinatorChiefTurnsResponse{}, errors.New("база данных не инициализирована")
	}
	q := dbgen.New(e.app.db)
	snap, err := e.buildStateSnapshot(ctx, q)
	if err != nil {
		return CoordinatorChiefTurnsResponse{}, err
	}
	return coord.ListChiefTurns(ctx, q, e.projectKey(), sessionID, limit, snap.stateDigest, snap.rev, chiefCardExecutable)
}

func (e *deskChiefEngine) listSessions(ctx context.Context, limit int) (CoordinatorChiefSessionsResponse, error) {
	if e.app == nil || e.app.db == nil {
		return CoordinatorChiefSessionsResponse{}, errors.New("база данных не инициализирована")
	}
	return coord.ListChiefSessions(ctx, dbgen.New(e.app.db), e.projectKey(), limit)
}
