package desk

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
)

const (
	defaultChiefTurnsLimit    = 100
	maxChiefTurnsLimit        = 200
	defaultChiefSessionsLimit = 20
	maxChiefSessionsLimit     = 100
)

var errChiefSessionNotFound = errors.New("сессия координатора не найдена")

type CoordinatorChiefTurnsResponse struct {
	Session     *CoordinatorSessionView     `json:"session,omitempty"`
	Turns       []CoordinatorTurnView       `json:"turns"`
	Cards       []CoordinatorActionCardView `json:"cards"`
	StateDigest string                      `json:"state_digest"`
	Rev         int64                       `json:"rev"`
}

type CoordinatorChiefSessionsResponse struct {
	Sessions        []CoordinatorSessionView `json:"sessions"`
	ActiveSessionID int64                    `json:"active_session_id"`
}

type chiefTurnsInput struct {
	SessionID int64 `query:"session_id" required:"false"`
	Limit     int   `query:"limit" required:"false"`
}

type chiefTurnsOutput struct{ Body CoordinatorChiefTurnsResponse }

type chiefSessionsInput struct {
	Limit int `query:"limit" required:"false"`
}

type chiefSessionsOutput struct{ Body CoordinatorChiefSessionsResponse }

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

func (e *deskChiefEngine) resolveSessionForHistory(ctx context.Context, q *dbgen.Queries, sessionID int64) (*dbgen.CoordinatorSession, error) {
	if sessionID < 0 {
		return nil, problem("session_id должен быть неотрицательным")
	}
	if sessionID > 0 {
		sess, err := q.CoordinatorChiefGetSessionByID(ctx, sessionID)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && sess.ProjectKey != e.projectKey()) {
			return nil, errChiefSessionNotFound
		}
		if err != nil {
			return nil, err
		}
		return &sess, nil
	}
	sess, err := q.CoordinatorChiefGetActiveSession(ctx, e.projectKey())
	if err == nil {
		return &sess, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	latest, err := q.CoordinatorChiefListSessions(ctx, dbgen.CoordinatorChiefListSessionsParams{
		ProjectKey: e.projectKey(), Limit: 1,
	})
	if err != nil {
		return nil, err
	}
	if len(latest) == 0 {
		return nil, nil
	}
	return &latest[0], nil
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
	sess, err := e.resolveSessionForHistory(ctx, q, sessionID)
	if err != nil {
		return CoordinatorChiefTurnsResponse{}, err
	}
	emptyResp := CoordinatorChiefTurnsResponse{
		Turns: []CoordinatorTurnView{}, Cards: []CoordinatorActionCardView{},
		StateDigest: snap.stateDigest, Rev: snap.rev,
	}
	if sess == nil {
		return emptyResp, nil
	}
	if limit <= 0 {
		limit = defaultChiefTurnsLimit
	}
	turnRows, err := q.CoordinatorChiefListTurnsBySession(ctx, dbgen.CoordinatorChiefListTurnsBySessionParams{
		SessionID: sess.ID, Limit: int32(min(limit, maxChiefTurnsLimit)),
	})
	if err != nil {
		return CoordinatorChiefTurnsResponse{}, err
	}
	slices.Reverse(turnRows)
	turns := make([]CoordinatorTurnView, 0, len(turnRows))
	turnIDs := make([]int64, 0, len(turnRows))
	for _, r := range turnRows {
		turns = append(turns, turnViewFromRow(r))
		turnIDs = append(turnIDs, r.ID)
	}
	cards := []CoordinatorActionCardView{}
	if len(turnIDs) > 0 {
		_ = q.CoordinatorCardExpireStale(ctx)
		cardRows, err := q.CoordinatorCardListByTurnIDs(ctx, turnIDs)
		if err != nil {
			return CoordinatorChiefTurnsResponse{}, err
		}
		cards = make([]CoordinatorActionCardView, 0, len(cardRows))
		for _, c := range cardRows {
			cards = append(cards, enrichActionCardViewWithFriction(mapCoordinatorCardRow(c)))
		}
	}
	sessView := mapCoordinatorSessionRow(*sess)
	return CoordinatorChiefTurnsResponse{
		Session: &sessView, Turns: turns, Cards: cards, StateDigest: snap.stateDigest, Rev: snap.rev,
	}, nil
}

func (e *deskChiefEngine) listSessions(ctx context.Context, limit int) (CoordinatorChiefSessionsResponse, error) {
	if e.app == nil || e.app.db == nil {
		return CoordinatorChiefSessionsResponse{}, errors.New("база данных не инициализирована")
	}
	q := dbgen.New(e.app.db)
	if limit <= 0 {
		limit = defaultChiefSessionsLimit
	}
	rows, err := q.CoordinatorChiefListSessions(ctx, dbgen.CoordinatorChiefListSessionsParams{
		ProjectKey: e.projectKey(), Limit: int32(min(limit, maxChiefSessionsLimit)),
	})
	if err != nil {
		return CoordinatorChiefSessionsResponse{}, err
	}
	sessions := make([]CoordinatorSessionView, 0, len(rows))
	for _, r := range rows {
		sessions = append(sessions, mapCoordinatorSessionRow(r))
	}
	var activeID int64
	if active, err := q.CoordinatorChiefGetActiveSession(ctx, e.projectKey()); err == nil {
		activeID = active.ID
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return CoordinatorChiefSessionsResponse{}, err
	}
	return CoordinatorChiefSessionsResponse{
		Sessions: sessions, ActiveSessionID: activeID,
	}, nil
}
