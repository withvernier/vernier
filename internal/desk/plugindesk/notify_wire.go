package plugindesk

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"vernier/internal/plugins"
	"vernier/internal/security"
	"vernier/pkg/pluginapi"
)

const deskNotifyTimeout = 5 * time.Second

// deskNotifySem caps concurrent asynchronous Telegram outbound dispatches so
// slow network calls can never accumulate unbounded goroutines.
var deskNotifySem = make(chan struct{}, 16)

// DeskNotifyPayload carries structured Desk notification metadata (A1-A3 gates
// and merge/completion summaries) into TelegramBridge without coupling plugindesk
// back to root internal/desk types.
type DeskNotifyPayload struct {
	Kind        pluginapi.NotifyEventKind
	EventType   string
	Level       string
	Action      string
	TaskKey     string
	Title       string
	Body        string
	Options     []string
	Recommended int // 1-based index into Options; 0 means no recommendation.
	ReviewID    int64
	QuestionID  int64
	LetterID    int64
	Rev         int64
	Private     bool
}

// NewRuntimeWithTelegramBridge constructs a lightweight Runtime wrapping an
// already-initialized legacy TelegramBridge (retained for Wave 2 tests).
func NewRuntimeWithTelegramBridge(projectID string, bridge *TelegramBridge) *Runtime {
	return &Runtime{
		projectID:    strings.TrimSpace(projectID),
		hasCustomReg: true,
		tgBridge:     bridge,
	}
}

// NewRuntimeWithChatManager constructs a lightweight Runtime wrapping an
// already-initialized ChatBridgeManager (for deterministic Desk tests).
func NewRuntimeWithChatManager(projectID string, mgr *ChatBridgeManager) *Runtime {
	return &Runtime{
		projectID:    strings.TrimSpace(projectID),
		hasCustomReg: true,
		chatMgr:      mgr,
	}
}

// ChatBridgeManager returns the dynamic capability-driven chat.interactive supervisor for this Runtime.
func (rt *Runtime) ChatBridgeManager() *ChatBridgeManager {
	if rt == nil {
		return nil
	}
	return rt.ensureChatManager()
}

// HasActiveChatBridge reports whether at least one interactive chat bridge is active.
func (rt *Runtime) HasActiveChatBridge() bool {
	if rt == nil {
		return false
	}
	if mgr := rt.ChatBridgeManager(); mgr != nil && mgr.Count() > 0 {
		return true
	}
	return rt.TelegramBridge() != nil
}

// SetChatFacade attaches or replaces the DeskChatFacade and reconciles all chat.interactive plugins.
func (rt *Runtime) SetChatFacade(facade DeskChatFacade) {
	if rt == nil {
		return
	}
	rt.mu.Lock()
	rt.chatFacade = facade
	rt.mu.Unlock()
	if mgr := rt.ensureChatManager(); mgr != nil {
		mgr.SetFacade(facade)
	}
}

// SetChatClientFactory injects a custom ChatClientFactory (typically in tests) and reconciles chat bridges.
func (rt *Runtime) SetChatClientFactory(factory ChatClientFactory) {
	if rt == nil {
		return
	}
	rt.mu.Lock()
	rt.chatClientFactory = factory
	rt.mu.Unlock()
	if mgr := rt.ensureChatManager(); mgr != nil {
		mgr.SetClientFactory(factory)
	}
}

// SetChatPollTiming configures polling interval and max backoff for chat.interactive bridges managed by Runtime.
func (rt *Runtime) SetChatPollTiming(pollInterval, maxBackoff time.Duration) {
	if rt == nil {
		return
	}
	rt.mu.Lock()
	rt.chatPollInterval, rt.chatBackoff = pollInterval, maxBackoff
	mgr := rt.chatMgr
	rt.mu.Unlock()
	if mgr != nil {
		mgr.mu.Lock()
		mgr.pollInterval, mgr.maxBackoff = pollInterval, maxBackoff
		mgr.mu.Unlock()
	}
}

func (rt *Runtime) ensureChatManager() *ChatBridgeManager {
	if rt == nil {
		return nil
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if rt.chatMgr != nil || rt.reg == nil {
		return rt.chatMgr
	}
	rt.chatMgr = NewChatBridgeManager(ChatBridgeManagerConfig{
		ProjectID:     rt.projectID,
		ScratchRoot:   rt.scratchRoot,
		Registry:      rt.reg,
		Source:        runtimeChatPluginSource{rt: rt},
		Facade:        rt.chatFacade,
		ClientFactory: rt.chatClientFactory,
		PollInterval:  rt.chatPollInterval,
		MaxBackoff:    rt.chatBackoff,
	})
	return rt.chatMgr
}

func (rt *Runtime) reconcileChatBridges() {
	if mgr := rt.ensureChatManager(); mgr != nil {
		mgr.ReconcileAll(context.Background())
	}
}

func (rt *Runtime) closeChatManager(ctx context.Context) error {
	if rt == nil {
		return nil
	}
	rt.mu.Lock()
	mgr := rt.chatMgr
	rt.mu.Unlock()
	if mgr == nil {
		return nil
	}
	return mgr.Close(ctx)
}

type runtimeChatPluginSource struct{ rt *Runtime }

func (s runtimeChatPluginSource) ListChatPlugins() []ChatPluginDescriptor {
	if s.rt == nil || s.rt.reg == nil {
		return nil
	}
	list := s.rt.reg.List()
	out := make([]ChatPluginDescriptor, 0, len(list))
	for _, st := range list {
		if slices.Contains(st.Capabilities, pluginapi.CapabilityChatInteractive) {
			out = append(out, s.rt.buildChatPluginDescriptor(st))
		}
	}
	return out
}

func (s runtimeChatPluginSource) GetChatPlugin(pluginID string) (ChatPluginDescriptor, bool) {
	if s.rt == nil || s.rt.reg == nil {
		return ChatPluginDescriptor{}, false
	}
	st, ok := s.rt.reg.Get(strings.TrimSpace(pluginID))
	if !ok || !slices.Contains(st.Capabilities, pluginapi.CapabilityChatInteractive) {
		return ChatPluginDescriptor{}, false
	}
	return s.rt.buildChatPluginDescriptor(st), true
}

func (s runtimeChatPluginSource) ListSecretStatus(pluginID string) ([]plugins.SecretStatus, error) {
	if s.rt == nil || s.rt.reg == nil {
		return nil, plugins.ErrPluginNotFound
	}
	return s.rt.reg.ListSecretStatus(strings.TrimSpace(pluginID))
}

func (rt *Runtime) buildChatPluginDescriptor(st plugins.PluginStatus) ChatPluginDescriptor {
	rt.mu.Lock()
	disc := rt.discovered[st.ID]
	projectID := rt.projectID
	secretBox := rt.secretBox
	var rawCfg map[string]any
	var persisted map[string]persistedPluginSecret
	if cur := rt.state[st.ID]; cur != nil {
		rawCfg = filterNonSecretConfig(cur.Config, disc.Manifest)
		persisted = maps.Clone(cur.Secrets)
	}
	rt.mu.Unlock()
	manifest := disc.Manifest
	return ChatPluginDescriptor{
		PluginID:   st.ID,
		Status:     st,
		Discovered: disc,
		Config:     rawCfg,
		OpenSecrets: func() (map[string]string, error) {
			return openPluginManifestSecrets(secretBox, projectID, st.ID, manifest, persisted)
		},
	}
}

func openPluginManifestSecrets(
	secretBox *plugins.SecretBox,
	projectID, pluginID string,
	manifest *pluginapi.Manifest,
	persisted map[string]persistedPluginSecret,
) (map[string]string, error) {
	if manifest == nil {
		return nil, nil
	}
	keys := manifest.SecretKeys()
	if len(keys) == 0 {
		return nil, nil
	}
	required := RequiredManifestSecretKeys(manifest)
	out := make(map[string]string, len(keys))
	for _, k := range keys {
		sec, ok := persisted[k]
		if !ok || (sec.KeyID == "" && len(sec.Ciphertext) == 0) {
			if slices.Contains(required, k) {
				clear(out)
				return nil, fmt.Errorf("chat bridge (%s): missing required secret %q", pluginID, k)
			}
			continue
		}
		if secretBox == nil {
			clear(out)
			return nil, plugins.ErrSecretBoxUnavailable
		}
		plain, err := secretBox.OpenSecret(projectID, pluginID, k, security.EncryptedSecret{
			KeyID: sec.KeyID, Nonce: sec.Nonce, Ciphertext: sec.Ciphertext,
		})
		if err != nil {
			clear(out)
			return nil, err
		}
		out[k] = plain
	}
	return out, nil
}

func (rt *Runtime) chatNotifyTargets() (*ChatBridgeManager, *TelegramBridge) {
	if rt == nil {
		return nil, nil
	}
	mgr := rt.ChatBridgeManager()
	if mgr != nil && mgr.Count() == 0 {
		mgr = nil
	}
	return mgr, rt.TelegramBridge()
}

// NotifyDeskEvent dispatches a Desk A1-A3 event to all active chat.interactive bridges
// (and any legacy TelegramBridge) asynchronously with bounded concurrency and a 5-second timeout.
// Private events are hard-dropped fail-closed before any event construction.
func (rt *Runtime) NotifyDeskEvent(payload DeskNotifyPayload) {
	if rt == nil || payload.Private {
		return
	}
	mgr, tgBridge := rt.chatNotifyTargets()
	if mgr == nil && tgBridge == nil {
		return
	}
	select {
	case deskNotifySem <- struct{}{}:
	default:
		slog.Warn(fmt.Sprintf("chat notify (%s %s): skipped (outbound queue busy)",
			sanitizeDeskSingleLine(payload.Level, 16), sanitizeDeskSingleLine(payload.TaskKey, 64)))
		return
	}
	projectID := rt.projectID
	go func() {
		defer func() { <-deskNotifySem }()
		ctx, cancel := context.WithTimeout(context.Background(), deskNotifyTimeout)
		defer cancel()
		if err := deliverDeskNotifyTargets(ctx, mgr, tgBridge, projectID, payload); err != nil {
			safeErr, _ := plugins.SanitizeEgressText(err.Error())
			slog.Warn(fmt.Sprintf("chat notify (%s %s): %s",
				sanitizeDeskSingleLine(payload.Level, 16), sanitizeDeskSingleLine(payload.TaskKey, 64), safeErr))
		}
	}()
}

// NotifyDeskEventSync delivers a Desk A1-A3 event synchronously through all active
// chat.interactive bridges (and any legacy TelegramBridge). Private events are hard-dropped fail-closed.
func (rt *Runtime) NotifyDeskEventSync(ctx context.Context, payload DeskNotifyPayload) error {
	if rt == nil || payload.Private {
		return nil
	}
	mgr, tgBridge := rt.chatNotifyTargets()
	if mgr == nil && tgBridge == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return deliverDeskNotifyTargets(ctx, mgr, tgBridge, rt.projectID, payload)
}

// NotifyWatchedTaskEvent dispatches a watched-task notification asynchronously ONLY to
// chat.interactive bridges currently watching taskKey. Private events are hard-dropped fail-closed.
func (rt *Runtime) NotifyWatchedTaskEvent(taskKey string, payload DeskNotifyPayload) {
	if rt == nil || payload.Private {
		return
	}
	mgr := rt.ChatBridgeManager()
	if mgr == nil || !mgr.IsTaskWatchedAny(taskKey) {
		return
	}
	select {
	case deskNotifySem <- struct{}{}:
	default:
		slog.Warn(fmt.Sprintf("chat watch notify (%s): skipped (outbound queue busy)", sanitizeDeskSingleLine(taskKey, 64)))
		return
	}
	projectID := rt.projectID
	go func() {
		defer func() { <-deskNotifySem }()
		ctx, cancel := context.WithTimeout(context.Background(), deskNotifyTimeout)
		defer cancel()
		if err := deliverWatchedTaskNotify(ctx, mgr, projectID, taskKey, payload); err != nil {
			safeErr, _ := plugins.SanitizeEgressText(err.Error())
			slog.Warn(fmt.Sprintf("chat watch notify (%s): %s", sanitizeDeskSingleLine(taskKey, 64), safeErr))
		}
	}()
}

// NotifyWatchedTaskEventSync delivers a watched-task notification synchronously ONLY to
// chat.interactive bridges currently watching taskKey. Private events are hard-dropped fail-closed.
func (rt *Runtime) NotifyWatchedTaskEventSync(ctx context.Context, taskKey string, payload DeskNotifyPayload) error {
	if rt == nil || payload.Private {
		return nil
	}
	mgr := rt.ChatBridgeManager()
	if mgr == nil || !mgr.IsTaskWatchedAny(taskKey) {
		return nil
	}
	return deliverWatchedTaskNotify(cmp.Or(ctx, context.Background()), mgr, rt.projectID, taskKey, payload)
}

func deliverDeskNotifyTargets(ctx context.Context, mgr *ChatBridgeManager, tgBridge *TelegramBridge, projectID string, payload DeskNotifyPayload) error {
	if payload.Private {
		return nil
	}
	ev := buildDeskNotifyEvent(projectID, payload)
	confidentiality := deskNotifyConfidentiality(payload.Private)
	var errs []error
	if mgr != nil {
		if err := mgr.NotifyAll(ctx, ev, confidentiality); err != nil {
			errs = append(errs, err)
		}
	}
	if tgBridge != nil && (mgr == nil || mgr.Bridge(tgBridge.pluginID) == nil) {
		if err := tgBridge.Notify(ctx, ev, confidentiality); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func deliverWatchedTaskNotify(ctx context.Context, mgr *ChatBridgeManager, projectID, taskKey string, payload DeskNotifyPayload) error {
	if mgr == nil || payload.Private {
		return nil
	}
	ev := buildDeskNotifyEvent(projectID, payload)
	return mgr.NotifyWatchedTask(ctx, taskKey, ev, deskNotifyConfidentiality(payload.Private))
}

func deskNotifyConfidentiality(private bool) string {
	if private {
		return string(plugins.NotifyVisibilityPrivate)
	}
	return string(plugins.NotifyVisibilityPublic)
}

func buildDeskNotifyEvent(projectID string, payload DeskNotifyPayload) pluginapi.NotifyEvent {
	level := strings.ToUpper(sanitizeDeskSingleLine(payload.Level, 16))
	action := strings.ToLower(sanitizeDeskSingleLine(payload.Action, 32))
	eventType := strings.ToLower(sanitizeDeskSingleLine(payload.EventType, 64))
	taskKey := sanitizeDeskSingleLine(payload.TaskKey, 64)
	isMerge := isMergeCompletedDeskPayload(eventType, level, action)
	kind := resolveDeskNotifyKind(payload.Kind, eventType, isMerge)
	title := sanitizeDeskSingleLine(payload.Title, pluginapi.MaxNotifyTitleRunes)
	if title == "" {
		switch {
		case isMerge && taskKey != "":
			title = taskKey + " влита в main"
		case isMerge:
			title = "Слияние завершено"
		case taskKey != "" && level != "":
			title = taskKey + " · " + level
		case level != "":
			title = "Vernier · " + level
		default:
			title = "Vernier"
		}
	}
	summary := sanitizeDeskSummary(payload.Body, pluginapi.MaxNotifySummaryRunes)

	priority, risk := deskNotifyPriorityAndRisk(level)
	attrs := map[string]string{
		"chat_type": "private",
	}
	if eventType != "" {
		attrs["event_type"] = eventType
	} else if isMerge {
		attrs["event_type"] = "merge_completed"
	}
	if level != "" && !isMerge {
		attrs["gate_level"] = level
	}
	if action != "" {
		attrs["action"] = action
	}
	if payload.ReviewID > 0 && !isMerge {
		attrs["review_id"] = strconv.FormatInt(payload.ReviewID, 10)
	}
	if payload.Rev > 0 {
		attrs["rev"] = strconv.FormatInt(payload.Rev, 10)
	}
	if payload.QuestionID > 0 && !isMerge {
		attrs["question_id"] = strconv.FormatInt(payload.QuestionID, 10)
		attachQuestionOptionsAttrs(attrs, payload.Options, payload.Recommended)
	}
	if payload.LetterID > 0 && !isMerge {
		attrs["letter_id"] = strconv.FormatInt(payload.LetterID, 10)
	}

	dedupeKey := buildDeskNotifyDedupeKey(level, action, eventType, taskKey, isMerge, payload)
	stateDigest := ""
	if payload.Rev > 0 {
		stateDigest = fmt.Sprintf("rev-%d", payload.Rev)
	}

	return pluginapi.NotifyEvent{
		SchemaVersion: pluginapi.NotifySchemaVersion,
		Kind:          kind,
		Priority:      priority,
		RiskLevel:     risk,
		ProjectID:     sanitizeDeskSingleLine(projectID, 128),
		TaskKey:       taskKey,
		DedupeKey:     dedupeKey,
		StateDigest:   stateDigest,
		OccurredAt:    time.Now().UTC(),
		Title:         title,
		Summary:       summary,
		Attributes:    attrs,
	}
}

func isMergeCompletedDeskPayload(eventType, level, action string) bool {
	return eventType == "merge_completed" || eventType == "merge.completed" ||
		action == "merge_completed" || action == "merge.completed" ||
		level == "MERGE"
}

func resolveDeskNotifyKind(explicit pluginapi.NotifyEventKind, eventType string, isMerge bool) pluginapi.NotifyEventKind {
	if pluginapi.IsValidNotifyEventKind(explicit) {
		return explicit
	}
	if isMerge || eventType == string(pluginapi.NotifyEventShiftSummary) {
		return pluginapi.NotifyEventShiftSummary
	}
	return pluginapi.NotifyEventDecisionBlocked
}

func deskNotifyPriorityAndRisk(level string) (pluginapi.NotifyPriority, pluginapi.NotifyRiskLevel) {
	switch level {
	case "A3":
		return pluginapi.NotifyPriorityP0, pluginapi.NotifyRiskHigh
	case "A2":
		return pluginapi.NotifyPriorityP1, pluginapi.NotifyRiskHigh
	case "A1":
		return pluginapi.NotifyPriorityP1, pluginapi.NotifyRiskMedium
	default:
		return pluginapi.NotifyPriorityP2, pluginapi.NotifyRiskMedium
	}
}

func buildDeskNotifyDedupeKey(level, action, eventType, taskKey string, isMerge bool, payload DeskNotifyPayload) string {
	if isMerge {
		return fmt.Sprintf("merge:%s:%d", cmp.Or(taskKey, "desk"), payload.Rev)
	}
	switch {
	case payload.ReviewID > 0:
		return fmt.Sprintf("%s:review:%d", cmp.Or(level, "A2"), payload.ReviewID)
	case payload.QuestionID > 0:
		return fmt.Sprintf("%s:question:%d", cmp.Or(level, "A1"), payload.QuestionID)
	case payload.LetterID > 0:
		return fmt.Sprintf("%s:letter:%d", cmp.Or(level, "A2"), payload.LetterID)
	default:
		if taskKey != "" {
			return fmt.Sprintf("%s:%s:%s:%d", cmp.Or(level, "desk"), cmp.Or(action, eventType, "event"), taskKey, payload.Rev)
		}
		return fmt.Sprintf("%s:%s:%d", cmp.Or(level, "desk"), cmp.Or(action, eventType, "event"), payload.Rev)
	}
}

func sanitizeDeskSingleLine(raw string, maxRunes int) string {
	var b strings.Builder
	prevSpace := true
	for _, r := range raw {
		if r == '\r' || r == '\n' || r == '\t' || unicode.IsSpace(r) {
			if !prevSpace {
				b.WriteByte(' ')
				prevSpace = true
			}
			continue
		}
		if r == 0 || !utf8.ValidRune(r) || unicode.IsControl(r) {
			continue
		}
		b.WriteRune(r)
		prevSpace = false
	}
	return clampDeskRunes(strings.TrimSpace(b.String()), maxRunes)
}

func sanitizeDeskSummary(raw string, maxRunes int) string {
	s := strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(raw)
	clean := strings.Map(func(r rune) rune {
		if r == 0 || !utf8.ValidRune(r) || (unicode.IsControl(r) && r != '\n' && r != '\t') {
			return -1
		}
		return r
	}, s)
	return clampDeskRunes(strings.TrimSpace(clean), maxRunes)
}

func clampDeskRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	runes := []rune(s)
	return strings.TrimSpace(string(runes[:maxRunes]))
}
