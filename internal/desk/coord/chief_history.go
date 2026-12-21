package coord

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
)

const (
	defaultChiefTurnsLimit    = 30
	maxChiefTurnsLimit        = 100
	defaultChiefSessionsLimit = 20
	maxChiefSessionsLimit     = 100
)

var ErrChiefSessionNotFound = errors.New("сессия координатора не найдена")

type CoordinatorChiefSettingsView struct {
	ChiefEnabled          bool      `json:"chief_enabled"`
	ChiefProfile          string    `json:"chief_profile,omitempty"`
	IntakeProfile         string    `json:"intake_profile,omitempty"`
	CoalesceWindowMs      int       `json:"coalesce_window_ms"`
	MaxTurnsPerSession    int       `json:"max_turns_per_session"`
	InterventionBudgetPct int       `json:"intervention_budget_pct"`
	UpdatedAt             time.Time `json:"updated_at"`
}
type CoordinatorSessionView struct {
	ID                int64      `json:"id"`
	ProjectKey        string     `json:"project_key"`
	ProfileID         string     `json:"profile_id"`
	CliSessionID      string     `json:"cli_session_id,omitempty"`
	Status            string     `json:"status"`
	TurnCount         int        `json:"turn_count"`
	TokensIn          int64      `json:"tokens_in"`
	TokensOut         int64      `json:"tokens_out"`
	CompactionSummary string     `json:"compaction_summary,omitempty"`
	LastTurnAt        *time.Time `json:"last_turn_at,omitempty"`
	CreatedAt         time.Time  `json:"created_at"`
	UpdatedAt         time.Time  `json:"updated_at"`
}
type CoordinatorTurnView struct {
	ID                  int64      `json:"id"`
	SessionID           int64      `json:"session_id"`
	TriggerBatchID      string     `json:"trigger_batch_id"`
	TriggerKinds        []string   `json:"trigger_kinds"`
	TriggerRev          int64      `json:"trigger_rev"`
	InputDigest         string     `json:"input_digest"`
	PacketBytes         int        `json:"packet_bytes"`
	Status              string     `json:"status"`
	TurnSummary         string     `json:"turn_summary,omitempty"`
	OperatorInstruction string     `json:"operator_instruction,omitempty"`
	RawOutputBlobSHA256 string     `json:"raw_output_blob_sha256,omitempty"`
	ErrorMessage        string     `json:"error_message,omitempty"`
	StartedAt           time.Time  `json:"started_at"`
	EndedAt             *time.Time `json:"ended_at,omitempty"`
}
type CoordinatorActionCardView struct {
	ID              int64           `json:"id"`
	TurnID          int64           `json:"turn_id"`
	Kind            string          `json:"kind"`
	Priority        int             `json:"priority"`
	RiskLevel       string          `json:"risk_level"`
	Confidentiality string          `json:"confidentiality"`
	DedupeKey       string          `json:"dedupe_key"`
	StateDigest     string          `json:"state_digest"`
	TaskKey         string          `json:"task_key,omitempty"`
	PartKey         string          `json:"part_key,omitempty"`
	Title           string          `json:"title"`
	Summary         string          `json:"summary,omitempty"`
	Rationale       []string        `json:"rationale"`
	ProposedAction  json.RawMessage `json:"proposed_action"`
	Executable      bool            `json:"executable"`
	Foil            string          `json:"foil,omitempty"`
	Status          string          `json:"status"`
	DecidedBy       string          `json:"decided_by,omitempty"`
	DecidedAt       *time.Time      `json:"decided_at,omitempty"`
	DecisionNote    string          `json:"decision_note,omitempty"`
	ExpiresAt       *time.Time      `json:"expires_at,omitempty"`
	CreatedAt       time.Time       `json:"created_at"`
	UpdatedAt       time.Time       `json:"updated_at"`
}

type CoordinatorChiefTurnsResponse struct {
	Session      *CoordinatorSessionView     `json:"session,omitempty"`
	Turns        []CoordinatorTurnView       `json:"turns"`
	Cards        []CoordinatorActionCardView `json:"cards"`
	HasMore      bool                        `json:"has_more"`
	NextBeforeID int64                       `json:"next_before_id,omitempty"`
	StateDigest  string                      `json:"state_digest"`
	Rev          int64                       `json:"rev"`
}

type ChiefTurnsQuery struct {
	SessionID   int64
	Limit       int
	BeforeID    int64
	AfterID     int64
	StateDigest string
	Rev         int64
}

type CoordinatorChiefSessionsResponse struct {
	Sessions        []CoordinatorSessionView `json:"sessions"`
	ActiveSessionID int64                    `json:"active_session_id"`
}

func MapChiefSettingsRow(r dbgen.CoordinatorChiefGetSettingsRow) CoordinatorChiefSettingsView {
	return CoordinatorChiefSettingsView{
		ChiefEnabled: r.ChiefEnabled, ChiefProfile: r.ChiefProfile, IntakeProfile: r.IntakeProfile,
		CoalesceWindowMs: int(r.CoalesceWindowMs), MaxTurnsPerSession: int(r.MaxTurnsPerSession),
		InterventionBudgetPct: int(r.InterventionBudgetPct), UpdatedAt: r.UpdatedAt,
	}
}

func MapCoordinatorSessionRow(r dbgen.CoordinatorSession) CoordinatorSessionView {
	return CoordinatorSessionView{
		ID: r.ID, ProjectKey: r.ProjectKey, ProfileID: r.ProfileID, CliSessionID: r.CliSessionID,
		Status: r.Status, TurnCount: int(r.TurnCount), TokensIn: r.TokensIn, TokensOut: r.TokensOut,
		CompactionSummary: r.CompactionSummary, LastTurnAt: r.LastTurnAt, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}

func MapCoordinatorTurnRow(r dbgen.CoordinatorTurn) CoordinatorTurnView {
	var kinds []string
	if len(r.TriggerKinds) > 0 {
		_ = json.Unmarshal(r.TriggerKinds, &kinds)
	}
	if kinds == nil {
		kinds = []string{}
	}
	return CoordinatorTurnView{
		ID: r.ID, SessionID: r.SessionID, TriggerBatchID: r.TriggerBatchID, TriggerKinds: kinds,
		TriggerRev: r.TriggerRev, InputDigest: r.InputDigest, PacketBytes: int(r.PacketBytes),
		Status: r.Status, TurnSummary: r.TurnSummary, RawOutputBlobSHA256: r.RawOutputBlobSha256,
		ErrorMessage: r.ErrorMessage, StartedAt: r.StartedAt, EndedAt: r.EndedAt,
	}
}

func MapCoordinatorCardRow(r dbgen.CoordinatorActionCard, executable func(string, json.RawMessage) bool) CoordinatorActionCardView {
	var rationale []string
	if len(r.Rationale) > 0 {
		_ = json.Unmarshal(r.Rationale, &rationale)
	}
	if rationale == nil {
		rationale = []string{}
	}
	action := r.ProposedAction
	if len(action) == 0 {
		action = json.RawMessage(`{}`)
	}
	return CoordinatorActionCardView{
		ID: r.ID, TurnID: r.TurnID, Kind: r.Kind, Priority: int(r.Priority), RiskLevel: r.RiskLevel,
		Confidentiality: r.Confidentiality, DedupeKey: r.DedupeKey, StateDigest: r.StateDigest,
		TaskKey: r.TaskKey, PartKey: r.PartKey, Title: r.Title, Summary: r.Summary,
		Rationale: rationale, ProposedAction: action, Foil: r.Foil, Status: r.Status,
		Executable: executable(r.Kind, action),
		DecidedBy:  r.DecidedBy, DecidedAt: r.DecidedAt, DecisionNote: r.DecisionNote,
		ExpiresAt: r.ExpiresAt, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}

func TurnViewFromRow(r dbgen.CoordinatorTurn) CoordinatorTurnView {
	v := MapCoordinatorTurnRow(r)
	v.OperatorInstruction = r.OperatorInstruction
	return v
}
func resolveSessionForHistory(ctx context.Context, q *dbgen.Queries, project string, sessionID int64) (*dbgen.CoordinatorSession, error) {
	if sessionID < 0 {
		return nil, deskkit.Problem("session_id должен быть неотрицательным")
	}
	if sessionID > 0 {
		sess, err := q.CoordinatorChiefGetSessionByID(ctx, sessionID)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && sess.ProjectKey != project) {
			return nil, ErrChiefSessionNotFound
		}
		if err != nil {
			return nil, err
		}
		return &sess, nil
	}
	sess, err := q.CoordinatorChiefGetActiveSession(ctx, project)
	if err == nil {
		return &sess, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	latest, err := q.CoordinatorChiefListSessions(ctx, dbgen.CoordinatorChiefListSessionsParams{
		ProjectKey: project, Limit: 1,
	})
	if err != nil {
		return nil, err
	}
	if len(latest) == 0 {
		return nil, nil
	}
	return &latest[0], nil
}

func fetchChiefTurnPage(ctx context.Context, q *dbgen.Queries, sessionID int64, limit int, beforeID, afterID int64) ([]dbgen.CoordinatorTurn, bool, int64, error) {
	fetchLimit := int32(limit + 1)
	if afterID > 0 {
		rows, err := q.CoordinatorChiefListTurnsBySessionAfter(ctx, dbgen.CoordinatorChiefListTurnsBySessionAfterParams{
			SessionID: sessionID, ID: afterID, Limit: fetchLimit,
		})
		if err != nil {
			return nil, false, 0, err
		}
		hasMore := len(rows) > limit
		if hasMore {
			rows = rows[:limit]
		}
		return rows, hasMore, 0, nil
	}
	var (
		rows []dbgen.CoordinatorTurn
		err  error
	)
	if beforeID > 0 {
		rows, err = q.CoordinatorChiefListTurnsBySessionBefore(ctx, dbgen.CoordinatorChiefListTurnsBySessionBeforeParams{
			SessionID: sessionID, ID: beforeID, Limit: fetchLimit,
		})
	} else {
		rows, err = q.CoordinatorChiefListTurnsBySession(ctx, dbgen.CoordinatorChiefListTurnsBySessionParams{
			SessionID: sessionID, Limit: fetchLimit,
		})
	}
	if err != nil {
		return nil, false, 0, err
	}
	hasMore := len(rows) > limit
	if hasMore {
		rows = rows[:limit]
	}
	slices.Reverse(rows)
	var nextBeforeID int64
	if hasMore && len(rows) > 0 {
		nextBeforeID = rows[0].ID
	}
	return rows, hasMore, nextBeforeID, nil
}

func resolveFallbackStateDigest(stateDigest string, turns []CoordinatorTurnView, cards []CoordinatorActionCardView) string {
	if stateDigest != "" {
		return stateDigest
	}
	for i := len(cards) - 1; i >= 0; i-- {
		if cards[i].StateDigest != "" {
			return cards[i].StateDigest
		}
	}
	for i := len(turns) - 1; i >= 0; i-- {
		if turns[i].InputDigest != "" {
			return turns[i].InputDigest
		}
	}
	return ""
}

func ListChiefTurns(ctx context.Context, q *dbgen.Queries, project string, opts ChiefTurnsQuery, executable func(string, json.RawMessage) bool) (CoordinatorChiefTurnsResponse, error) {
	if opts.BeforeID < 0 || opts.AfterID < 0 {
		return CoordinatorChiefTurnsResponse{}, deskkit.Problem("before_id и after_id должны быть неотрицательными")
	}
	if opts.BeforeID > 0 && opts.AfterID > 0 {
		return CoordinatorChiefTurnsResponse{}, deskkit.Problem("нельзя одновременно указывать before_id и after_id")
	}
	sess, err := resolveSessionForHistory(ctx, q, project, opts.SessionID)
	if err != nil {
		return CoordinatorChiefTurnsResponse{}, err
	}
	emptyResp := CoordinatorChiefTurnsResponse{
		Turns: []CoordinatorTurnView{}, Cards: []CoordinatorActionCardView{},
		StateDigest: opts.StateDigest, Rev: opts.Rev,
	}
	if sess == nil {
		return emptyResp, nil
	}
	limit := opts.Limit
	if limit <= 0 {
		limit = defaultChiefTurnsLimit
	}
	limit = min(limit, maxChiefTurnsLimit)
	turnRows, hasMore, nextBeforeID, err := fetchChiefTurnPage(ctx, q, sess.ID, limit, opts.BeforeID, opts.AfterID)
	if err != nil {
		return CoordinatorChiefTurnsResponse{}, err
	}
	turns := make([]CoordinatorTurnView, 0, len(turnRows))
	turnIDs := make([]int64, 0, len(turnRows))
	for _, r := range turnRows {
		turns = append(turns, TurnViewFromRow(r))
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
			cards = append(cards, MapCoordinatorCardRow(c, executable))
		}
	}
	sessView := MapCoordinatorSessionRow(*sess)
	digest := resolveFallbackStateDigest(opts.StateDigest, turns, cards)
	return CoordinatorChiefTurnsResponse{
		Session: &sessView, Turns: turns, Cards: cards,
		HasMore: hasMore, NextBeforeID: nextBeforeID,
		StateDigest: digest, Rev: opts.Rev,
	}, nil
}

func ListChiefSessions(ctx context.Context, q *dbgen.Queries, project string, limit int) (CoordinatorChiefSessionsResponse, error) {
	if limit <= 0 {
		limit = defaultChiefSessionsLimit
	}
	rows, err := q.CoordinatorChiefListSessions(ctx, dbgen.CoordinatorChiefListSessionsParams{
		ProjectKey: project, Limit: int32(min(limit, maxChiefSessionsLimit)),
	})
	if err != nil {
		return CoordinatorChiefSessionsResponse{}, err
	}
	sessions := make([]CoordinatorSessionView, 0, len(rows))
	for _, r := range rows {
		sessions = append(sessions, MapCoordinatorSessionRow(r))
	}
	var activeID int64
	if active, err := q.CoordinatorChiefGetActiveSession(ctx, project); err == nil {
		activeID = active.ID
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return CoordinatorChiefSessionsResponse{}, err
	}
	return CoordinatorChiefSessionsResponse{
		Sessions: sessions, ActiveSessionID: activeID,
	}, nil
}

func TruncateOperatorInstruction(raw string) string {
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
