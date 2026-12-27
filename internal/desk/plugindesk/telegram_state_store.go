package plugindesk

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
)

const (
	// MaxTelegramCorrEntries caps persisted message->context correlation entries.
	MaxTelegramCorrEntries = 2000
	// MaxTelegramSeenDecisions caps persisted deduplicated callback decision keys.
	MaxTelegramSeenDecisions      = 4000
	telegramStateDeveloperModeKey = "__vrn_meta:developer_mode"
)

var telegramStatePluginIDRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{1,63}$`)

// TelegramCorrelationEntry binds an outbound Telegram message ID to its Desk context.
type TelegramCorrelationEntry struct {
	TaskKey              string `json:"task_key,omitempty"`
	QuestionID           string `json:"question_id,omitempty"`
	ReviewID             string `json:"review_id,omitempty"`
	Rev                  int64  `json:"rev,omitempty"`
	AwaitingReturnReason bool   `json:"awaiting_return_reason,omitempty"`
	RecordedAtUnix       int64  `json:"recorded_at_unix,omitempty"`
}

// TelegramBridgeState holds the persisted Telegram bridge polling cursor and maps.
type TelegramBridgeState struct {
	PollOffset    int64                               `json:"poll_offset"`
	CorrMap       map[string]TelegramCorrelationEntry `json:"corr_map"`
	SeenDecisions map[string]int64                    `json:"seen_decisions"`
	DeveloperMode bool                                `json:"developer_mode,omitempty"`
	UpdatedAt     time.Time                           `json:"updated_at"`
}

// TelegramDeveloperModeStore is an optional extension of TelegramStateStore
// for persisting the /developer mode toggle without altering the base interface.
type TelegramDeveloperModeStore interface {
	SetDeveloperMode(ctx context.Context, enabled bool) error
}

// TelegramStateStore persists TelegramBridge state across Desk and plugin restarts.
type TelegramStateStore interface {
	Load(ctx context.Context) (TelegramBridgeState, error)
	Save(ctx context.Context, state TelegramBridgeState) (TelegramBridgeState, error)
	AdvanceOffset(ctx context.Context, offset int64) (int64, error)
	UpsertCorrelation(ctx context.Context, msgID int64, entry TelegramCorrelationEntry) error
	MarkDecisionSeen(ctx context.Context, key string, seenAtUnix int64) error
	Delete(ctx context.Context) error
}

// PGTelegramStateStore implements TelegramStateStore backed by PostgreSQL via sqlc.
type PGTelegramStateStore struct {
	q         *dbgen.Queries
	projectID string
	pluginID  string
	now       func() time.Time
	mu        sync.Mutex
}

var _ TelegramStateStore = (*PGTelegramStateStore)(nil)

// NewPGTelegramStateStore constructs a PostgreSQL-backed TelegramStateStore scoped to (projectID, pluginID).
func NewPGTelegramStateStore(db dbgen.DBTX, projectID, pluginID string) (*PGTelegramStateStore, error) {
	if db == nil {
		return nil, errors.New("telegram state store: db is required")
	}
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return nil, errors.New("telegram state store: project_id is required")
	}
	pluginID = strings.TrimSpace(pluginID)
	if !isValidTelegramStatePluginID(pluginID) {
		return nil, fmt.Errorf("telegram state store: invalid plugin_id %q", pluginID)
	}
	return &PGTelegramStateStore{q: dbgen.New(db), projectID: projectID, pluginID: pluginID, now: time.Now}, nil
}

func isValidTelegramStatePluginID(pluginID string) bool {
	return telegramStatePluginIDRe.MatchString(pluginID) && !strings.Contains(pluginID, "..")
}

func emptyTelegramBridgeState() TelegramBridgeState {
	return TelegramBridgeState{CorrMap: map[string]TelegramCorrelationEntry{}, SeenDecisions: map[string]int64{}}
}

// Load fetches the persisted state, returning an empty default state when no row exists.
func (s *PGTelegramStateStore) Load(ctx context.Context) (TelegramBridgeState, error) {
	if s == nil {
		return TelegramBridgeState{}, errors.New("telegram state store: nil store")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loadLocked(cmp.Or(ctx, context.Background()))
}

func (s *PGTelegramStateStore) loadLocked(ctx context.Context) (TelegramBridgeState, error) {
	row, err := s.q.TelegramStateGet(ctx, dbgen.TelegramStateGetParams{ProjectID: s.projectID, PluginID: s.pluginID})
	if errors.Is(err, pgx.ErrNoRows) {
		return emptyTelegramBridgeState(), nil
	}
	if err != nil {
		return TelegramBridgeState{}, fmt.Errorf("telegram state store: load: %w", err)
	}
	return decodeTelegramBridgeState(row)
}

// Save upserts the full bridge state with monotonic poll_offset and bounded map pruning.
func (s *PGTelegramStateStore) Save(ctx context.Context, state TelegramBridgeState) (TelegramBridgeState, error) {
	if s == nil {
		return TelegramBridgeState{}, errors.New("telegram state store: nil store")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.saveLocked(cmp.Or(ctx, context.Background()), state)
}

func (s *PGTelegramStateStore) saveLocked(ctx context.Context, state TelegramBridgeState) (TelegramBridgeState, error) {
	if state.PollOffset < 0 {
		return TelegramBridgeState{}, errors.New("telegram state store: poll_offset must be non-negative")
	}
	corrMap := normalizeAndPruneMap(state.CorrMap, MaxTelegramCorrEntries, func(e TelegramCorrelationEntry) int64 { return e.RecordedAtUnix })
	cleanSeen := make(map[string]int64, len(state.SeenDecisions))
	for k, v := range state.SeenDecisions {
		if ck := strings.TrimSpace(k); ck != "" && ck != telegramStateDeveloperModeKey {
			cleanSeen[ck] = v
		}
	}
	seenDecisions := normalizeAndPruneMap(cleanSeen, MaxTelegramSeenDecisions, func(ts int64) int64 { return ts })
	if state.DeveloperMode {
		seenDecisions[telegramStateDeveloperModeKey] = 1
	}
	corrRaw, err := json.Marshal(corrMap)
	if err != nil {
		return TelegramBridgeState{}, fmt.Errorf("telegram state store: marshal corr_map: %w", err)
	}
	seenRaw, err := json.Marshal(seenDecisions)
	if err != nil {
		return TelegramBridgeState{}, fmt.Errorf("telegram state store: marshal seen_decisions: %w", err)
	}
	row, err := s.q.TelegramStateUpsert(ctx, dbgen.TelegramStateUpsertParams{
		ProjectID: s.projectID, PluginID: s.pluginID, PollOffset: state.PollOffset,
		CorrMap: corrRaw, SeenDecisions: seenRaw,
	})
	if err != nil {
		return TelegramBridgeState{}, fmt.Errorf("telegram state store: save: %w", err)
	}
	return decodeTelegramBridgeState(row)
}

// AdvanceOffset monotonically advances poll_offset without modifying corr_map or seen_decisions.
func (s *PGTelegramStateStore) AdvanceOffset(ctx context.Context, offset int64) (int64, error) {
	if s == nil {
		return 0, errors.New("telegram state store: nil store")
	}
	if offset < 0 {
		return 0, errors.New("telegram state store: offset must be non-negative")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	row, err := s.q.TelegramStateAdvanceOffset(cmp.Or(ctx, context.Background()), dbgen.TelegramStateAdvanceOffsetParams{
		ProjectID: s.projectID, PluginID: s.pluginID, PollOffset: offset,
	})
	if err != nil {
		return 0, fmt.Errorf("telegram state store: advance offset: %w", err)
	}
	return row.PollOffset, nil
}

// UpsertCorrelation records or updates correlation metadata for an outbound Telegram message ID.
func (s *PGTelegramStateStore) UpsertCorrelation(ctx context.Context, msgID int64, entry TelegramCorrelationEntry) error {
	if s == nil {
		return errors.New("telegram state store: nil store")
	}
	if msgID <= 0 {
		return errors.New("telegram state store: msg_id must be positive")
	}
	ctx = cmp.Or(ctx, context.Background())
	s.mu.Lock()
	defer s.mu.Unlock()
	state, err := s.loadLocked(ctx)
	if err != nil {
		return err
	}
	clean := TelegramCorrelationEntry{
		TaskKey: strings.TrimSpace(entry.TaskKey), QuestionID: strings.TrimSpace(entry.QuestionID),
		ReviewID: strings.TrimSpace(entry.ReviewID), Rev: max(entry.Rev, 0),
		AwaitingReturnReason: entry.AwaitingReturnReason, RecordedAtUnix: entry.RecordedAtUnix,
	}
	if clean.RecordedAtUnix <= 0 {
		clean.RecordedAtUnix = s.nowUnix()
	}
	state.CorrMap[strconv.FormatInt(msgID, 10)] = clean
	_, err = s.saveLocked(ctx, state)
	return err
}

// MarkDecisionSeen records a decision deduplication key and timestamp in persisted state.
func (s *PGTelegramStateStore) MarkDecisionSeen(ctx context.Context, key string, seenAtUnix int64) error {
	if s == nil {
		return errors.New("telegram state store: nil store")
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return errors.New("telegram state store: decision key is required")
	}
	ctx = cmp.Or(ctx, context.Background())
	s.mu.Lock()
	defer s.mu.Unlock()
	state, err := s.loadLocked(ctx)
	if err != nil {
		return err
	}
	if seenAtUnix <= 0 {
		seenAtUnix = s.nowUnix()
	}
	if prev, ok := state.SeenDecisions[key]; !ok || seenAtUnix > prev {
		state.SeenDecisions[key] = seenAtUnix
	}
	_, err = s.saveLocked(ctx, state)
	return err
}

// SetDeveloperMode persists the /developer mode toggle while preserving poll_offset and maps.
func (s *PGTelegramStateStore) SetDeveloperMode(ctx context.Context, enabled bool) error {
	if s == nil {
		return errors.New("telegram state store: nil store")
	}
	ctx = cmp.Or(ctx, context.Background())
	s.mu.Lock()
	defer s.mu.Unlock()
	state, err := s.loadLocked(ctx)
	if err != nil {
		return err
	}
	state.DeveloperMode = enabled
	_, err = s.saveLocked(ctx, state)
	return err
}

// Delete removes the persisted state row for this (project_id, plugin_id).
func (s *PGTelegramStateStore) Delete(ctx context.Context) error {
	if s == nil {
		return errors.New("telegram state store: nil store")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.q.TelegramStateDelete(cmp.Or(ctx, context.Background()), dbgen.TelegramStateDeleteParams{
		ProjectID: s.projectID, PluginID: s.pluginID,
	})
	if err != nil {
		return fmt.Errorf("telegram state store: delete: %w", err)
	}
	return nil
}

func (s *PGTelegramStateStore) nowUnix() int64 {
	if s != nil && s.now != nil {
		return s.now().UTC().Unix()
	}
	return time.Now().UTC().Unix()
}

func decodeTelegramBridgeState(row dbgen.TelegramBridgeState) (TelegramBridgeState, error) {
	out := TelegramBridgeState{
		PollOffset: row.PollOffset, CorrMap: map[string]TelegramCorrelationEntry{},
		SeenDecisions: map[string]int64{}, UpdatedAt: row.UpdatedAt,
	}
	if len(row.CorrMap) > 0 {
		if err := json.Unmarshal(row.CorrMap, &out.CorrMap); err != nil {
			return TelegramBridgeState{}, fmt.Errorf("telegram state store: unmarshal corr_map: %w", err)
		}
		if out.CorrMap == nil {
			out.CorrMap = map[string]TelegramCorrelationEntry{}
		}
	}
	if len(row.SeenDecisions) > 0 {
		if err := json.Unmarshal(row.SeenDecisions, &out.SeenDecisions); err != nil {
			return TelegramBridgeState{}, fmt.Errorf("telegram state store: unmarshal seen_decisions: %w", err)
		}
		if out.SeenDecisions == nil {
			out.SeenDecisions = map[string]int64{}
		}
		if flag, ok := out.SeenDecisions[telegramStateDeveloperModeKey]; ok {
			out.DeveloperMode = flag > 0
			delete(out.SeenDecisions, telegramStateDeveloperModeKey)
		}
	}
	return out, nil
}

type timestampedKey struct {
	key string
	ts  int64
}

func normalizeAndPruneMap[V any](in map[string]V, maxEntries int, ts func(V) int64) map[string]V {
	out := make(map[string]V, min(len(in), maxEntries))
	for k, v := range in {
		if cleanKey := strings.TrimSpace(k); cleanKey != "" {
			out[cleanKey] = v
		}
	}
	if len(out) <= maxEntries {
		return out
	}
	items := make([]timestampedKey, 0, len(out))
	for k, v := range out {
		items = append(items, timestampedKey{key: k, ts: ts(v)})
	}
	slices.SortFunc(items, func(a, b timestampedKey) int {
		return cmp.Or(cmp.Compare(a.ts, b.ts), cmp.Compare(a.key, b.key))
	})
	for _, item := range items[:len(out)-maxEntries] {
		delete(out, item.key)
	}
	return out
}
