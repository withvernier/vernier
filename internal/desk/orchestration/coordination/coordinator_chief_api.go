package coordination

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5"
	"github.com/tmaxmax/go-sse"

	"vernier/internal/coordinator"
	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/pgops"
	"vernier/internal/schedule"
)

type CoordinatorChiefSettingsView = coord.CoordinatorChiefSettingsView
type CoordinatorSessionView = coord.CoordinatorSessionView
type CoordinatorTurnView = coord.CoordinatorTurnView
type CoordinatorActionCardView = coord.CoordinatorActionCardView
type CoordinatorChiefStatusResponse struct {
	Settings     CoordinatorChiefSettingsView `json:"settings"`
	Session      *CoordinatorSessionView      `json:"session,omitempty"`
	LatestTurn   *CoordinatorTurnView         `json:"latest_turn,omitempty"`
	Coalescer    coordinator.CoalescerStats   `json:"coalescer"`
	CardCounts   map[string]int               `json:"card_counts"`
	PendingCards int                          `json:"pending_cards"`
	StateDigest  string                       `json:"state_digest"`
	Rev          int64                        `json:"rev"`
}
type CoordinatorChiefWakeRequest struct {
	Instruction   string `json:"instruction,omitempty"`
	ProfileID     string `json:"profile_id,omitempty"`
	IncludeIntake bool   `json:"include_intake,omitempty"`
	Force         bool   `json:"force,omitempty"`
	skipIntake    bool
}
type CoordinatorChiefWakeResponse struct {
	Session       CoordinatorSessionView      `json:"session"`
	Turn          CoordinatorTurnView         `json:"turn"`
	EphemeralTurn *CoordinatorTurnView        `json:"ephemeral_turn,omitempty"`
	Cards         []CoordinatorActionCardView `json:"cards"`
	Silent        bool                        `json:"silent"`
	DeferredCount int                         `json:"deferred_count"`
	RejectedCards []string                    `json:"rejected_cards,omitempty"`
	StateDigest   string                      `json:"state_digest"`
}
type CoordinatorChiefResetRequest struct {
	Reason string `json:"reason,omitempty"`
}
type CoordinatorChiefCancelTurnResponse struct {
	Cancelled bool  `json:"cancelled"`
	TurnID    int64 `json:"turn_id"`
}
type CoordinatorCardsListResponse = coord.CoordinatorCardsListResponse
type CoordinatorCardDecideRequest = coord.CoordinatorCardDecideRequest
type CoordinatorCardDecideResponse struct {
	Card          CoordinatorActionCardView `json:"card"`
	Dispatches    []CoordinatorDispatch     `json:"dispatches,omitempty"`
	ExecutionNote string                    `json:"execution_note,omitempty"`
	StateDigest   string                    `json:"state_digest"`
}

type chiefStatusOutput struct {
	Body CoordinatorChiefStatusResponse
}
type chiefWakeInput struct{ Body CoordinatorChiefWakeRequest }
type chiefWakeOutput struct{ Body CoordinatorChiefWakeResponse }
type chiefResetInput struct{ Body CoordinatorChiefResetRequest }
type chiefCardsListInput struct {
	Status  string `query:"status" required:"false"`
	Kind    string `query:"kind" required:"false"`
	TaskKey string `query:"task_key" required:"false"`
	Limit   int    `query:"limit" required:"false"`
}
type chiefCardsListOutput struct{ Body CoordinatorCardsListResponse }
type chiefCardDecideInput struct {
	ID   int64 `path:"id" doc:"Coordinator Action Card identifier"`
	Body CoordinatorCardDecideRequest
}
type chiefCardDecideOutput struct{ Body CoordinatorCardDecideResponse }
type chiefTurnCancelInput struct {
	ID int64 `path:"id" doc:"Chief Coordinator turn identifier (0 cancels active turn)"`
}
type chiefTurnCancelOutput struct {
	Body CoordinatorChiefCancelTurnResponse
}

func (a *Services) registerCoordinatorChiefAPI(api huma.API, _ *Engine, errs []int) {
	eng := a.ChiefEngine()
	eng.Start()
	huma.Register(api, huma.Operation{
		OperationID: "get-coordinator-chief-status", Method: http.MethodGet, Path: "/api/coordinator/chief/status",
		Summary: "Read Chief Coordinator session, coalescer stats, Intervention Budget, and Action Card counts (operator-only)",
		Errors:  []int{http.StatusForbidden, http.StatusInternalServerError},
	}, func(ctx context.Context, _ *struct{}) (*chiefStatusOutput, error) {
		res, err := eng.status(ctx)
		return &chiefStatusOutput{Body: res}, mapChiefErr(err)
	})
	huma.Register(api, huma.Operation{
		OperationID: "post-coordinator-chief-wake", Method: http.MethodPost, Path: "/api/coordinator/chief/wake",
		Summary:      "Trigger an immediate P0 Chief Coordinator turn with optional operator instruction (operator-only)",
		MaxBodyBytes: deskkit.MaxAPIBodyBytes, SkipValidateBody: true, Errors: errs,
	}, func(ctx context.Context, in *chiefWakeInput) (*chiefWakeOutput, error) {
		res, err := eng.Wake(ctx, in.Body)
		return &chiefWakeOutput{Body: res}, mapChiefErr(err)
	})
	huma.Register(api, huma.Operation{
		OperationID: "post-coordinator-chief-session-reset", Method: http.MethodPost, Path: "/api/coordinator/chief/session/reset",
		Summary:      "Force compaction and reset of the active Chief Coordinator CLI session (operator-only)",
		MaxBodyBytes: deskkit.MaxAPIBodyBytes, SkipValidateBody: true, Errors: errs,
	}, func(ctx context.Context, in *chiefResetInput) (*chiefStatusOutput, error) {
		res, err := eng.resetSession(ctx, in.Body.Reason)
		return &chiefStatusOutput{Body: res}, mapChiefErr(err)
	})
	huma.Register(api, huma.Operation{
		OperationID: "get-coordinator-cards", Method: http.MethodGet, Path: "/api/coordinator/cards",
		Summary: "List Chief Coordinator Action Cards filtered by status, kind, or task_key (operator-only)", Errors: errs,
	}, func(ctx context.Context, in *chiefCardsListInput) (*chiefCardsListOutput, error) {
		res, err := eng.listCardsCached(ctx, in.Status, in.Kind, in.TaskKey, in.Limit)
		return &chiefCardsListOutput{Body: res}, mapChiefErr(err)
	})
	huma.Register(api, huma.Operation{
		OperationID: "post-coordinator-card-decide", Method: http.MethodPost, Path: "/api/coordinator/cards/{id}/decide",
		Summary:      "Apply operator decision (accept/reject/edit) to an Action Card with expected_state_digest verification and Contour 3 routing (operator-only)",
		MaxBodyBytes: deskkit.MaxAPIBodyBytes, SkipValidateBody: true, Errors: errs,
	}, func(ctx context.Context, in *chiefCardDecideInput) (*chiefCardDecideOutput, error) {
		res, err := eng.decideCard(ctx, in.ID, in.Body)
		return &chiefCardDecideOutput{Body: res}, mapChiefErr(err)
	})
	huma.Register(api, huma.Operation{
		OperationID: "post-coordinator-chief-turn-cancel", Method: http.MethodPost, Path: "/api/coordinator/chief/turns/{id}/cancel",
		Summary: "Cancel an in-flight Chief Coordinator turn (operator-only)",
		Errors:  errs,
	}, func(_ context.Context, in *chiefTurnCancelInput) (*chiefTurnCancelOutput, error) {
		cancelled, activeID := eng.streamHub().CancelTurn(in.ID)
		return &chiefTurnCancelOutput{Body: CoordinatorChiefCancelTurnResponse{Cancelled: cancelled, TurnID: activeID}}, nil
	})
	a.registerCoordinatorChiefHistoryAPI(api, eng, errs)
}

func mapChiefErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, coord.ErrChiefCardNotFound), errors.Is(err, errChiefSessionNotFound), errors.Is(err, errDispatchNotFound):
		return huma.Error404NotFound(err.Error())
	case errors.Is(err, coord.ErrChiefCardConflict):
		return huma.Error409Conflict(err.Error())
	default:
		return deskkit.MapAPIError(err)
	}
}

type cachedChiefCardSnapshotSource struct {
	chiefCardSnapshotSource
}

func (s cachedChiefCardSnapshotSource) ScheduleWithState(ctx context.Context) (schedule.Report, json.RawMessage, error) {
	return s.e.app.CachedScheduleReportWithState(ctx)
}

func (e *ChiefEngine) cachedCards() coord.ChiefCards {
	return coord.ChiefCards{Source: cachedChiefCardSnapshotSource{chiefCardSnapshotSource: chiefCardSnapshotSource{e: e}}}
}

func (e *ChiefEngine) listCardsCached(ctx context.Context, status, kind, taskKey string, limit int) (CoordinatorCardsListResponse, error) {
	if e.app == nil || e.app.DB == nil {
		return e.cachedCards().List(ctx, nil, status, kind, taskKey, limit, chiefCardExecutable)
	}
	return e.cachedCards().List(ctx, dbgen.New(e.app.DB), status, kind, taskKey, limit, chiefCardExecutable)
}

func (e *ChiefEngine) status(ctx context.Context) (CoordinatorChiefStatusResponse, error) {
	if e.app == nil || e.app.DB == nil {
		return CoordinatorChiefStatusResponse{}, errors.New("база данных не инициализирована")
	}
	q := dbgen.New(e.app.DB)
	snap, err := e.cachedCards().Snapshot(ctx, q)
	if err != nil {
		return CoordinatorChiefStatusResponse{}, err
	}
	var sessView *CoordinatorSessionView
	if sess, err := q.CoordinatorChiefGetActiveSession(ctx, e.ProjectKey()); err == nil {
		v := coord.MapCoordinatorSessionRow(sess)
		sessView = &v
	} else {
		pgops.LogNonFatalErr("chief.status.get_active_session", err, pgx.ErrNoRows)
	}
	var turnView *CoordinatorTurnView
	if turn, err := q.CoordinatorChiefGetLatestCompletedTurn(ctx, e.ProjectKey()); err == nil {
		v := coord.TurnViewFromRow(turn)
		turnView = &v
	} else {
		pgops.LogNonFatalErr("chief.status.get_latest_completed_turn", err, pgx.ErrNoRows)
	}
	counts := map[string]int{}
	if rows, err := q.CoordinatorCardCountByStatus(ctx); err == nil {
		for _, r := range rows {
			counts[r.Status] = int(r.Total)
		}
	} else {
		pgops.LogNonFatalErr("chief.status.count_cards_by_status", err)
	}
	return CoordinatorChiefStatusResponse{
		Settings: coord.MapChiefSettingsRow(snap.ChiefSettings), Session: sessView, LatestTurn: turnView,
		Coalescer: e.coalescer.Stats(), CardCounts: counts, PendingCards: counts[coordinator.CardStatusPending],
		StateDigest: snap.StateDigest, Rev: snap.Rev,
	}, nil
}

func (e *ChiefEngine) resetSession(ctx context.Context, reason string) (CoordinatorChiefStatusResponse, error) {
	if e.app == nil || e.app.DB == nil {
		return CoordinatorChiefStatusResponse{}, errors.New("база данных не инициализирована")
	}
	if err := e.closeActiveSessionForReset(ctx, reason); err != nil {
		return CoordinatorChiefStatusResponse{}, err
	}
	return e.status(ctx)
}

func (e *ChiefEngine) closeActiveSessionForReset(ctx context.Context, reason string) error {
	e.turnMu.Lock()
	defer e.turnMu.Unlock()
	q := dbgen.New(e.app.DB)
	snap, snapErr := e.cachedCards().Snapshot(ctx, q)
	pgops.LogNonFatalErr("chief.reset_session.build_snapshot", snapErr)
	sess, err := q.CoordinatorChiefGetActiveSession(ctx, e.ProjectKey())
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	summary := coordinator.BuildCompactionSummary(snap.OpenCards, snap.Schedule, strings.TrimSpace(reason))
	if _, err := q.CoordinatorChiefCloseSession(ctx, dbgen.CoordinatorChiefCloseSessionParams{
		ID: sess.ID, Status: coordinator.SessionStatusCompacted, CompactionSummary: summary,
	}); err != nil {
		return err
	}
	if snapErr == nil {
		e.app.PublishEvent(StreamEvent{Rev: snap.Rev, Kind: "coordinator_turn", Request: sess.ID, Private: true})
	}
	return nil
}

var errChiefSessionNotFound = coord.ErrChiefSessionNotFound

type CoordinatorChiefTurnsResponse = coord.CoordinatorChiefTurnsResponse
type CoordinatorChiefSessionsResponse = coord.CoordinatorChiefSessionsResponse

type chiefTurnsInput struct {
	SessionID int64 `query:"session_id" required:"false"`
	Limit     int   `query:"limit" required:"false"`
	BeforeID  int64 `query:"before_id" required:"false"`
	AfterID   int64 `query:"after_id" required:"false"`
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

func (a *Services) registerCoordinatorChiefHistoryAPI(api huma.API, eng *ChiefEngine, errs []int) {
	huma.Register(api, huma.Operation{
		OperationID: "get-coordinator-chief-turns",
		Method:      http.MethodGet,
		Path:        "/api/coordinator/chief/turns",
		Summary:     "List Chief Coordinator turn history and linked Action Cards for a session in chronological order (operator-only)",
		Errors:      errs,
	}, func(ctx context.Context, in *chiefTurnsInput) (*chiefTurnsOutput, error) {
		res, err := eng.listTurns(ctx, in.SessionID, in.Limit, in.BeforeID, in.AfterID)
		return &chiefTurnsOutput{Body: res}, mapChiefErr(err)
	})
	huma.Register(api, huma.Operation{
		OperationID: "get-coordinator-chief-sessions",
		Method:      http.MethodGet,
		Path:        "/api/coordinator/chief/sessions",
		Summary:     "List Chief Coordinator sessions for the current project along with active_session_id (operator-only)",
		Errors:      errs,
	}, func(ctx context.Context, in *chiefSessionsInput) (*chiefSessionsOutput, error) {
		res, err := eng.listSessions(ctx, in.Limit)
		return &chiefSessionsOutput{Body: res}, mapChiefErr(err)
	})
}

func (e *ChiefEngine) listTurns(ctx context.Context, sessionID int64, limit int, beforeID int64, afterID int64) (CoordinatorChiefTurnsResponse, error) {
	if e.app == nil || e.app.DB == nil {
		return CoordinatorChiefTurnsResponse{}, errors.New("база данных не инициализирована")
	}
	q := dbgen.New(e.app.DB)
	rev, revErr := q.GetDeskRev(ctx)
	pgops.LogNonFatalErr("chief.list_turns.get_desk_rev", revErr)
	var cachedDigest string
	if e.coalescer != nil {
		cachedDigest = e.coalescer.Stats().LastDigest
	}
	return coord.ListChiefTurns(ctx, q, e.ProjectKey(), coord.ChiefTurnsQuery{
		SessionID:   sessionID,
		Limit:       limit,
		BeforeID:    beforeID,
		AfterID:     afterID,
		StateDigest: cachedDigest,
		Rev:         rev,
	}, chiefCardExecutable)
}

func (e *ChiefEngine) listSessions(ctx context.Context, limit int) (CoordinatorChiefSessionsResponse, error) {
	if e.app == nil || e.app.DB == nil {
		return CoordinatorChiefSessionsResponse{}, errors.New("база данных не инициализирована")
	}
	return coord.ListChiefSessions(ctx, dbgen.New(e.app.DB), e.ProjectKey(), limit)
}

type ChiefStreamEvent = coord.ChiefStreamEvent

func writeChiefSSEEvent(session *sse.Session, ev ChiefStreamEvent) error {
	payload, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	msg := &sse.Message{Type: sse.Type(ev.Type)}
	msg.AppendData(string(payload))
	if err := session.Send(msg); err != nil {
		return err
	}
	return session.Flush()
}

func (a *Services) HandleCoordinatorChiefStream(w http.ResponseWriter, r *http.Request) {
	var requestedTurnID int64
	if raw := strings.TrimSpace(r.URL.Query().Get("turn_id")); raw != "" {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || id < 0 {
			deskkit.WriteSecurityError(w, r, http.StatusBadRequest, "invalid turn_id")
			return
		}
		requestedTurnID = id
	}
	rc := http.NewResponseController(w)
	pgops.LogNonFatalErr("chief.stream.clear_write_deadline", rc.SetWriteDeadline(time.Time{}), http.ErrNotSupported)
	w.Header().Set("X-Accel-Buffering", "no")
	w.Header().Set("Cache-Control", "no-cache")
	session, err := sse.Upgrade(w, r)
	if err != nil {
		deskkit.WriteSecurityError(w, r, http.StatusInternalServerError, "streaming unsupported")
		return
	}

	hub := a.ChiefEngine().streamHub()
	activeTurnID, replay, ch, unsub := hub.Subscribe(requestedTurnID)
	defer unsub()

	connected := ChiefStreamEvent{
		Type:      "connected",
		TurnID:    activeTurnID,
		Timestamp: hub.Now().UTC().Format(time.RFC3339Nano),
	}
	if err := writeChiefSSEEvent(session, connected); err != nil {
		return
	}
	for _, ev := range replay {
		if err := writeChiefSSEEvent(session, ev); err != nil {
			return
		}
	}
	ticker := time.NewTicker(hub.KeepaliveInterval())
	defer ticker.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case ev, ok := <-ch:
			if !ok {
				return
			}
			if err := writeChiefSSEEvent(session, ev); err != nil {
				return
			}
		case <-ticker.C:
			ka := &sse.Message{}
			ka.AppendComment("keepalive")
			if err := session.Send(ka); err != nil {
				return
			}
			if err := session.Flush(); err != nil {
				return
			}
		}
	}
}
