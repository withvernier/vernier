package plugindesk

import (
	"cmp"
	"context"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"vernier/internal/plugins"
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
// already-initialized TelegramBridge (primarily for deterministic Desk tests).
func NewRuntimeWithTelegramBridge(projectID string, bridge *TelegramBridge) *Runtime {
	return &Runtime{
		projectID:    strings.TrimSpace(projectID),
		hasCustomReg: true,
		tgBridge:     bridge,
	}
}

// NotifyDeskEvent dispatches a Desk A1-A3 event to the active TelegramBridge
// asynchronously with a bounded concurrency slot and a 5-second timeout.
// Private events are hard-dropped fail-closed before any event construction.
func (rt *Runtime) NotifyDeskEvent(payload DeskNotifyPayload) {
	if rt == nil || payload.Private {
		return
	}
	bridge := rt.TelegramBridge()
	if bridge == nil {
		return
	}
	select {
	case deskNotifySem <- struct{}{}:
	default:
		log.Printf("telegram notify (%s %s): skipped (outbound queue busy)",
			sanitizeDeskSingleLine(payload.Level, 16), sanitizeDeskSingleLine(payload.TaskKey, 64))
		return
	}
	projectID := rt.projectID
	go func() {
		defer func() { <-deskNotifySem }()
		ctx, cancel := context.WithTimeout(context.Background(), deskNotifyTimeout)
		defer cancel()
		if err := deliverDeskNotify(ctx, bridge, projectID, payload); err != nil {
			safeErr, _ := plugins.SanitizeEgressText(err.Error())
			log.Printf("telegram notify (%s %s): %s",
				sanitizeDeskSingleLine(payload.Level, 16), sanitizeDeskSingleLine(payload.TaskKey, 64), safeErr)
		}
	}()
}

// NotifyDeskEventSync delivers a Desk A1-A3 event synchronously through the
// active TelegramBridge. Private events are hard-dropped fail-closed.
func (rt *Runtime) NotifyDeskEventSync(ctx context.Context, payload DeskNotifyPayload) error {
	if rt == nil || payload.Private {
		return nil
	}
	bridge := rt.TelegramBridge()
	if bridge == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return deliverDeskNotify(ctx, bridge, rt.projectID, payload)
}

func deliverDeskNotify(ctx context.Context, bridge *TelegramBridge, projectID string, payload DeskNotifyPayload) error {
	if bridge == nil {
		return nil
	}
	// Fail-closed 2D IFC double-check before building any pluginapi.NotifyEvent.
	if payload.Private {
		return nil
	}
	ev := buildDeskNotifyEvent(projectID, payload)
	confidentiality := deskNotifyConfidentiality(payload.Private)
	return bridge.Notify(ctx, ev, confidentiality)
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
