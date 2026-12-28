package desk

import (
	"fmt"
	"strings"

	"github.com/tmaxmax/go-sse"

	"vernier/internal/coordinator"
	"vernier/internal/desk/orchestration/coordination"
	"vernier/internal/desk/plugindesk"
	"vernier/pkg/pluginapi"
)

type watchedTaskEventMeta struct {
	kind        pluginapi.NotifyEventKind
	eventType   string
	level       string
	title       string
	autoUnwatch bool
}

func startTelegramWatchPusher(a *App) {
	if a == nil {
		return
	}
	a.warmupMu.Lock()
	ctx := a.warmupCtx
	if ctx == nil || ctx.Err() != nil {
		a.warmupMu.Unlock()
		return
	}
	a.warmupWG.Add(2)
	a.warmupMu.Unlock()

	evCh := make(chan coordination.StreamEvent, 32)
	go func() {
		defer a.warmupWG.Done()
		defer close(evCh)
		// Subscribe to sseTopicAgent (public-only topic): EventBroker structurally drops
		// Private=true events before JSON serialization strips StreamEvent.Private (`json:"-"`).
		_ = a.stream.Subscribe(ctx, sse.Subscription{
			Client: &coordination.CoordinatorSSEAdapter{Events: evCh},
			Topics: []string{sseTopicAgent},
		})
	}()
	go func() {
		defer a.warmupWG.Done()
		for ev := range evCh {
			handleWatchedTaskStreamEvent(a, ev)
		}
	}()
}

func handleWatchedTaskStreamEvent(a *App, ev coordination.StreamEvent) {
	// Fail-closed 2D IFC guard: never notify or auto-unwatch from private events.
	if a == nil || ev.Private {
		return
	}
	taskKey, ok := plugindesk.NormalizeWatchTaskKey(ev.Task)
	if !ok {
		return
	}
	meta, significant := classifyWatchedTaskEvent(ev.Kind)
	if !significant {
		return
	}
	rt := currentPlugins(a)
	if rt == nil {
		return
	}
	bridge := rt.TelegramBridge()
	if bridge == nil || !bridge.IsTaskWatched(taskKey) {
		return
	}
	if meta.autoUnwatch {
		bridge.UnwatchTask(taskKey)
	}
	rt.NotifyDeskEvent(buildWatchedTaskNotifyPayload(taskKey, ev, meta))
	wakeChiefForWatchedTask(a, taskKey, ev)
}

func classifyWatchedTaskEvent(rawKind string) (watchedTaskEventMeta, bool) {
	switch strings.ToLower(strings.TrimSpace(rawKind)) {
	case "submit", "pair_finish":
		return watchedTaskEventMeta{
			kind: pluginapi.NotifyEventDecisionBlocked, eventType: "watch.submit", level: NotifyLevelA2, title: "Сдана на ревью",
		}, true
	case "approve", "decision", "decide":
		return watchedTaskEventMeta{
			kind: pluginapi.NotifyEventShiftSummary, eventType: "watch.approved", level: NotifyLevelA1, title: "Решение принято",
		}, true
	case "return":
		return watchedTaskEventMeta{
			kind: pluginapi.NotifyEventDecisionBlocked, eventType: "watch.returned", level: NotifyLevelA2, title: "Возвращена на доработку",
		}, true
	case "critical", "fail", "failed", "error", "run_failed", "check_failed":
		return watchedTaskEventMeta{
			kind: pluginapi.NotifyEventDecisionBlocked, eventType: "watch.failed", level: NotifyLevelA3, title: "Сбой / критичный блокер",
		}, true
	case "merge", "merge_completed", "merged":
		return watchedTaskEventMeta{
			kind: pluginapi.NotifyEventShiftSummary, eventType: "merge_completed", level: NotifyLevelA1, title: "Слита в целевую ветку",
		}, true
	case "close", "closed", "cancel", "cancelled", "superseded", "done":
		return watchedTaskEventMeta{
			kind: pluginapi.NotifyEventShiftSummary, eventType: "watch.closed", level: NotifyLevelA1, title: "Задача закрыта", autoUnwatch: true,
		}, true
	case "stop", "pair_abort":
		return watchedTaskEventMeta{
			kind: pluginapi.NotifyEventShiftSummary, eventType: "watch.stopped", level: NotifyLevelA1, title: "Запуск остановлен",
		}, true
	default:
		return watchedTaskEventMeta{}, false
	}
}

func buildWatchedTaskNotifyPayload(taskKey string, ev coordination.StreamEvent, meta watchedTaskEventMeta) plugindesk.DeskNotifyPayload {
	var bodyParts []string
	bodyParts = append(bodyParts, fmt.Sprintf("Событие: %s", strings.TrimSpace(ev.Kind)))
	if part := strings.TrimSpace(ev.Part); part != "" {
		bodyParts = append(bodyParts, "Часть: "+part)
	}
	if reason := strings.TrimSpace(ev.Reason); reason != "" {
		bodyParts = append(bodyParts, reason)
	}
	if meta.autoUnwatch {
		bodyParts = append(bodyParts, "Подписка снята автоматически.")
	}
	return plugindesk.DeskNotifyPayload{
		Kind:      meta.kind,
		EventType: meta.eventType,
		Level:     meta.level,
		Action:    strings.ToLower(strings.TrimSpace(ev.Kind)),
		TaskKey:   taskKey,
		Title:     fmt.Sprintf("🔔 %s: %s", taskKey, meta.title),
		Body:      strings.Join(bodyParts, " · "),
		ReviewID:  ev.Request,
		Rev:       ev.Rev,
		Private:   false,
	}
}

func wakeChiefForWatchedTask(a *App, taskKey string, ev coordination.StreamEvent) {
	if a == nil || a.db == nil {
		return
	}
	chief := a.coordination().ChiefEngine()
	if chief == nil {
		return
	}
	coalescer := chief.Coalescer()
	if coalescer == nil {
		return
	}
	coalescer.Push(coordinator.CoalescerEvent{
		Kind:        "watch_task_event",
		EntityKey:   taskKey,
		Rev:         ev.Rev,
		Task:        taskKey,
		Request:     ev.Request,
		Letter:      ev.Letter,
		Instruction: fmt.Sprintf("Отслеживаемая задача %s: событие %s (rev %d)", taskKey, strings.TrimSpace(ev.Kind), ev.Rev),
		Severity:    "high",
		Private:     false,
	})
}
