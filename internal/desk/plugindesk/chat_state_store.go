package plugindesk

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
)

const (
	// MaxChatCorrEntries caps persisted outbound message->Desk correlation entries.
	MaxChatCorrEntries = 2000
	// MaxChatSeenDecisions caps persisted deduplicated callback/decision keys.
	MaxChatSeenDecisions = 4000
	// MaxChatMetadataKeys caps top-level keys stored in plugin_bridge_state.metadata.
	MaxChatMetadataKeys = 256
	// MaxChatMetadataBytes caps serialized JSON size of plugin_bridge_state.metadata.
	MaxChatMetadataBytes = 64 << 10
	// MaxChatCursorLen caps the length of a persisted opaque polling/sync cursor.
	MaxChatCursorLen = 1024
	// ChatMetaDeveloperMode is the canonical metadata key for /developer mode.
	ChatMetaDeveloperMode = "developer_mode"
)

var chatBridgePluginIDRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{1,63}$`)

// ChatCorrelationEntry binds an outbound chat message ID to its Desk context.
type ChatCorrelationEntry struct {
	ChatID               string `json:"chat_id,omitempty"`
	ThreadID             string `json:"thread_id,omitempty"`
	TaskKey              string `json:"task_key,omitempty"`
	QuestionID           string `json:"question_id,omitempty"`
	ReviewID             string `json:"review_id,omitempty"`
	Rev                  int64  `json:"rev,omitempty"`
	AwaitingReturnReason bool   `json:"awaiting_return_reason,omitempty"`
	RecordedAtUnix       int64  `json:"recorded_at_unix,omitempty"`
}

// ChatBridgeState holds persisted cursor, correlation map, deduplicated decisions,
// and extensible JSON metadata for any chat.interactive plugin bridge.
type ChatBridgeState struct {
	Cursor        string                          `json:"cursor"`
	CorrMap       map[string]ChatCorrelationEntry `json:"corr_map"`
	SeenDecisions map[string]int64                `json:"seen_decisions"`
	Metadata      map[string]any                  `json:"metadata"`
	UpdatedAt     time.Time                       `json:"updated_at"`
}

// DeveloperMode reports whether developer_mode is enabled in bridge metadata.
func (s ChatBridgeState) DeveloperMode() bool {
	if len(s.Metadata) == 0 {
		return false
	}
	switch v := s.Metadata[ChatMetaDeveloperMode].(type) {
	case bool:
		return v
	case float64:
		return v > 0
	case int:
		return v > 0
	case int64:
		return v > 0
	default:
		return false
	}
}

// SetDeveloperMode updates the developer_mode flag inside Metadata.
func (s *ChatBridgeState) SetDeveloperMode(enabled bool) {
	if s == nil {
		return
	}
	if s.Metadata == nil {
		s.Metadata = map[string]any{}
	}
	s.Metadata[ChatMetaDeveloperMode] = enabled
}

// ChatBridgeStateStore persists generic chat.interactive bridge state across restarts.
type ChatBridgeStateStore interface {
	Load(ctx context.Context) (ChatBridgeState, error)
	Save(ctx context.Context, state ChatBridgeState) (ChatBridgeState, error)
	UpdateCursor(ctx context.Context, cursor string) (string, error)
	UpsertCorrelation(ctx context.Context, msgID string, entry ChatCorrelationEntry) error
	MarkDecisionSeen(ctx context.Context, key string, seenAtUnix int64) error
	SetMetadata(ctx context.Context, key string, value any) error
	Delete(ctx context.Context) error
}

// PGChatBridgeStateStore implements ChatBridgeStateStore backed by PostgreSQL via sqlc.
type PGChatBridgeStateStore struct {
	q         *dbgen.Queries
	projectID string
	pluginID  string
	now       func() time.Time
	mu        sync.Mutex
}

var _ ChatBridgeStateStore = (*PGChatBridgeStateStore)(nil)

// NewPGChatBridgeStateStore constructs a PostgreSQL-backed ChatBridgeStateStore
// scoped to (projectID, pluginID).
func NewPGChatBridgeStateStore(db dbgen.DBTX, projectID, pluginID string) (*PGChatBridgeStateStore, error) {
	if db == nil {
		return nil, errors.New("chat bridge state store: db is required")
	}
	return NewPGChatBridgeStateStoreFromQueries(dbgen.New(db), projectID, pluginID)
}

// NewPGChatBridgeStateStoreFromQueries constructs a PostgreSQL-backed ChatBridgeStateStore
// from an existing *dbgen.Queries instance scoped to (projectID, pluginID).
func NewPGChatBridgeStateStoreFromQueries(q *dbgen.Queries, projectID, pluginID string) (*PGChatBridgeStateStore, error) {
	if q == nil {
		return nil, errors.New("chat bridge state store: queries is required")
	}
	proj, plug, err := validateChatBridgeScope(projectID, pluginID)
	if err != nil {
		return nil, err
	}
	return &PGChatBridgeStateStore{q: q, projectID: proj, pluginID: plug, now: time.Now}, nil
}

func validateChatBridgeScope(projectID, pluginID string) (string, string, error) {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return "", "", errors.New("chat bridge state store: project_id is required")
	}
	pluginID = strings.TrimSpace(pluginID)
	if !isValidChatBridgePluginID(pluginID) {
		return "", "", fmt.Errorf("chat bridge state store: invalid plugin_id %q", pluginID)
	}
	return projectID, pluginID, nil
}

func isValidChatBridgePluginID(pluginID string) bool {
	return chatBridgePluginIDRe.MatchString(pluginID) && !strings.Contains(pluginID, "..")
}

func validateChatCursor(cursor string, allowEmpty bool) (string, error) {
	cursor = strings.TrimSpace(cursor)
	if cursor == "" {
		if allowEmpty {
			return "", nil
		}
		return "", errors.New("chat bridge state store: cursor is required")
	}
	if len(cursor) > MaxChatCursorLen {
		return "", fmt.Errorf("chat bridge state store: cursor exceeds max length %d", MaxChatCursorLen)
	}
	if strings.ContainsAny(cursor, "\r\n\x00") {
		return "", errors.New("chat bridge state store: cursor contains control characters")
	}
	return cursor, nil
}

func emptyChatBridgeState() ChatBridgeState {
	return ChatBridgeState{
		CorrMap:       map[string]ChatCorrelationEntry{},
		SeenDecisions: map[string]int64{},
		Metadata:      map[string]any{},
	}
}

// ProjectID returns the project scope bound to this store.
func (s *PGChatBridgeStateStore) ProjectID() string {
	if s == nil {
		return ""
	}
	return s.projectID
}

// PluginID returns the plugin scope bound to this store.
func (s *PGChatBridgeStateStore) PluginID() string {
	if s == nil {
		return ""
	}
	return s.pluginID
}

// Load fetches the persisted state, returning an empty initialized state when no row exists.
func (s *PGChatBridgeStateStore) Load(ctx context.Context) (ChatBridgeState, error) {
	if s == nil {
		return ChatBridgeState{}, errors.New("chat bridge state store: nil store")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loadLocked(cmp.Or(ctx, context.Background()))
}

func (s *PGChatBridgeStateStore) loadLocked(ctx context.Context) (ChatBridgeState, error) {
	row, err := s.q.PluginBridgeStateGet(ctx, dbgen.PluginBridgeStateGetParams{
		ProjectID: s.projectID,
		PluginID:  s.pluginID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return emptyChatBridgeState(), nil
	}
	if err != nil {
		return ChatBridgeState{}, fmt.Errorf("chat bridge state store: load: %w", err)
	}
	return decodeChatBridgeState(row.Cursor, row.CorrMap, row.SeenDecisions, row.Metadata, row.UpdatedAt)
}

// Save upserts the full bridge state with bounded map pruning and safe cursor persistence.
func (s *PGChatBridgeStateStore) Save(ctx context.Context, state ChatBridgeState) (ChatBridgeState, error) {
	if s == nil {
		return ChatBridgeState{}, errors.New("chat bridge state store: nil store")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.saveLocked(cmp.Or(ctx, context.Background()), state)
}

func (s *PGChatBridgeStateStore) saveLocked(ctx context.Context, state ChatBridgeState) (ChatBridgeState, error) {
	cursor, err := validateChatCursor(state.Cursor, true)
	if err != nil {
		return ChatBridgeState{}, err
	}
	corrMap := pruneChatMap(state.CorrMap, MaxChatCorrEntries, func(e ChatCorrelationEntry) int64 { return e.RecordedAtUnix })
	seenDecisions := pruneChatMap(state.SeenDecisions, MaxChatSeenDecisions, func(ts int64) int64 { return ts })
	corrRaw, err := json.Marshal(corrMap)
	if err != nil {
		return ChatBridgeState{}, fmt.Errorf("chat bridge state store: marshal corr_map: %w", err)
	}
	seenRaw, err := json.Marshal(seenDecisions)
	if err != nil {
		return ChatBridgeState{}, fmt.Errorf("chat bridge state store: marshal seen_decisions: %w", err)
	}
	metaRaw, err := marshalChatMetadata(state.Metadata)
	if err != nil {
		return ChatBridgeState{}, err
	}
	row, err := s.q.PluginBridgeStateUpsert(ctx, dbgen.PluginBridgeStateUpsertParams{
		ProjectID:     s.projectID,
		PluginID:      s.pluginID,
		Cursor:        cursor,
		CorrMap:       corrRaw,
		SeenDecisions: seenRaw,
		Metadata:      metaRaw,
	})
	if err != nil {
		return ChatBridgeState{}, fmt.Errorf("chat bridge state store: save: %w", err)
	}
	return decodeChatBridgeState(row.Cursor, row.CorrMap, row.SeenDecisions, row.Metadata, row.UpdatedAt)
}

// UpdateCursor updates the bridge cursor without modifying corr_map, seen_decisions, or metadata.
// Canonical non-negative integer cursors advance monotonically in PostgreSQL; opaque tokens replace in place.
func (s *PGChatBridgeStateStore) UpdateCursor(ctx context.Context, cursor string) (string, error) {
	if s == nil {
		return "", errors.New("chat bridge state store: nil store")
	}
	clean, err := validateChatCursor(cursor, false)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	row, err := s.q.PluginBridgeStateUpdateCursor(cmp.Or(ctx, context.Background()), dbgen.PluginBridgeStateUpdateCursorParams{
		ProjectID: s.projectID,
		PluginID:  s.pluginID,
		Cursor:    clean,
	})
	if err != nil {
		return "", fmt.Errorf("chat bridge state store: update cursor: %w", err)
	}
	return row.Cursor, nil
}

// UpsertCorrelation records or updates correlation metadata for an outbound message ID.
func (s *PGChatBridgeStateStore) UpsertCorrelation(ctx context.Context, msgID string, entry ChatCorrelationEntry) error {
	if s == nil {
		return errors.New("chat bridge state store: nil store")
	}
	msgID = strings.TrimSpace(msgID)
	if msgID == "" {
		return errors.New("chat bridge state store: msg_id is required")
	}
	ctx = cmp.Or(ctx, context.Background())
	s.mu.Lock()
	defer s.mu.Unlock()
	state, err := s.loadLocked(ctx)
	if err != nil {
		return err
	}
	clean := ChatCorrelationEntry{
		ChatID:               strings.TrimSpace(entry.ChatID),
		ThreadID:             strings.TrimSpace(entry.ThreadID),
		TaskKey:              strings.TrimSpace(entry.TaskKey),
		QuestionID:           strings.TrimSpace(entry.QuestionID),
		ReviewID:             strings.TrimSpace(entry.ReviewID),
		Rev:                  max(entry.Rev, 0),
		AwaitingReturnReason: entry.AwaitingReturnReason,
		RecordedAtUnix:       entry.RecordedAtUnix,
	}
	if clean.RecordedAtUnix <= 0 {
		clean.RecordedAtUnix = s.nowUnix()
	}
	state.CorrMap[msgID] = clean
	_, err = s.saveLocked(ctx, state)
	return err
}

// MarkDecisionSeen records a decision deduplication key and timestamp in persisted state.
func (s *PGChatBridgeStateStore) MarkDecisionSeen(ctx context.Context, key string, seenAtUnix int64) error {
	if s == nil {
		return errors.New("chat bridge state store: nil store")
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return errors.New("chat bridge state store: decision key is required")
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

// SetMetadata sets or removes (when value == nil) a single metadata key while preserving
// cursor, corr_map, seen_decisions, and other metadata entries.
func (s *PGChatBridgeStateStore) SetMetadata(ctx context.Context, key string, value any) error {
	if s == nil {
		return errors.New("chat bridge state store: nil store")
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return errors.New("chat bridge state store: metadata key is required")
	}
	ctx = cmp.Or(ctx, context.Background())
	s.mu.Lock()
	defer s.mu.Unlock()
	state, err := s.loadLocked(ctx)
	if err != nil {
		return err
	}
	if value == nil {
		delete(state.Metadata, key)
	} else {
		state.Metadata[key] = value
	}
	_, err = s.saveLocked(ctx, state)
	return err
}

// SetDeveloperMode persists the developer_mode metadata toggle while preserving all other state.
func (s *PGChatBridgeStateStore) SetDeveloperMode(ctx context.Context, enabled bool) error {
	return s.SetMetadata(ctx, ChatMetaDeveloperMode, enabled)
}

// Delete removes the persisted state row for this (project_id, plugin_id).
func (s *PGChatBridgeStateStore) Delete(ctx context.Context) error {
	if s == nil {
		return errors.New("chat bridge state store: nil store")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.q.PluginBridgeStateDelete(cmp.Or(ctx, context.Background()), dbgen.PluginBridgeStateDeleteParams{
		ProjectID: s.projectID,
		PluginID:  s.pluginID,
	})
	if err != nil {
		return fmt.Errorf("chat bridge state store: delete: %w", err)
	}
	return nil
}

func (s *PGChatBridgeStateStore) nowUnix() int64 {
	if s != nil && s.now != nil {
		return s.now().UTC().Unix()
	}
	return time.Now().UTC().Unix()
}

func decodeChatBridgeState(
	cursor string,
	corrRaw, seenRaw, metaRaw json.RawMessage,
	updatedAt time.Time,
) (ChatBridgeState, error) {
	out := emptyChatBridgeState()
	out.Cursor = cursor
	out.UpdatedAt = updatedAt
	if err := unmarshalChatObject(corrRaw, &out.CorrMap, "corr_map"); err != nil {
		return ChatBridgeState{}, err
	}
	if err := unmarshalChatObject(seenRaw, &out.SeenDecisions, "seen_decisions"); err != nil {
		return ChatBridgeState{}, err
	}
	if err := unmarshalChatObject(metaRaw, &out.Metadata, "metadata"); err != nil {
		return ChatBridgeState{}, err
	}
	return out, nil
}

func unmarshalChatObject[V any](raw json.RawMessage, dst *map[string]V, field string) error {
	if len(raw) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return fmt.Errorf("chat bridge state store: unmarshal %s: %w", field, err)
	}
	if *dst == nil {
		*dst = map[string]V{}
	}
	return nil
}

func marshalChatMetadata(in map[string]any) (json.RawMessage, error) {
	clean := make(map[string]any, len(in))
	for k, v := range in {
		if ck := strings.TrimSpace(k); ck != "" {
			clean[ck] = v
		}
	}
	if len(clean) > MaxChatMetadataKeys {
		return nil, fmt.Errorf("chat bridge state store: metadata exceeds max keys %d", MaxChatMetadataKeys)
	}
	raw, err := json.Marshal(clean)
	if err != nil {
		return nil, fmt.Errorf("chat bridge state store: marshal metadata: %w", err)
	}
	if len(raw) > MaxChatMetadataBytes {
		return nil, fmt.Errorf("chat bridge state store: metadata exceeds max size %d bytes", MaxChatMetadataBytes)
	}
	return raw, nil
}

type chatTimestampedKey struct {
	key string
	ts  int64
}

func pruneChatMap[V any](in map[string]V, maxEntries int, ts func(V) int64) map[string]V {
	out := make(map[string]V, min(len(in), maxEntries))
	for k, v := range in {
		if cleanKey := strings.TrimSpace(k); cleanKey != "" {
			out[cleanKey] = v
		}
	}
	if len(out) <= maxEntries {
		return out
	}
	items := make([]chatTimestampedKey, 0, len(out))
	for k, v := range out {
		items = append(items, chatTimestampedKey{key: k, ts: ts(v)})
	}
	slices.SortFunc(items, func(a, b chatTimestampedKey) int {
		return cmp.Or(cmp.Compare(a.ts, b.ts), cmp.Compare(a.key, b.key))
	})
	for _, item := range items[:len(out)-maxEntries] {
		delete(out, item.key)
	}
	return out
}
