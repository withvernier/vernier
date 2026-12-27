package plugindesk

import (
	"cmp"
	"errors"
	"fmt"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"weak"

	"vernier/pkg/pluginapi"
)

const (
	telegramWatchCommand    = "watch"
	telegramUnwatchCommand  = "unwatch"
	maxTelegramWatchedTasks = 64
)

var (
	telegramWatchTaskKeyRe = regexp.MustCompile(`^[A-Z][A-Z0-9]*-[1-9][0-9]*$`)

	telegramWatchMu  sync.Mutex
	telegramWatchMap = map[weak.Pointer[TelegramBridge]]*telegramWatchSet{}
)

type telegramWatchSet struct {
	mu    sync.RWMutex
	tasks map[string]struct{}
}

func (b *TelegramBridge) watchSet(create bool) *telegramWatchSet {
	if b == nil {
		return nil
	}
	wp := weak.Make(b)
	telegramWatchMu.Lock()
	defer telegramWatchMu.Unlock()
	if set, ok := telegramWatchMap[wp]; ok {
		return set
	}
	if !create {
		return nil
	}
	set := &telegramWatchSet{tasks: make(map[string]struct{})}
	telegramWatchMap[wp] = set
	runtime.AddCleanup(b, func(key weak.Pointer[TelegramBridge]) {
		telegramWatchMu.Lock()
		delete(telegramWatchMap, key)
		telegramWatchMu.Unlock()
	}, wp)
	return set
}

// NormalizeWatchTaskKey trims and uppercases a task key and validates [A-Z][A-Z0-9]*-[1-9][0-9]*.
func NormalizeWatchTaskKey(raw string) (string, bool) {
	key := strings.ToUpper(strings.TrimSpace(raw))
	if key == "" || !telegramWatchTaskKeyRe.MatchString(key) {
		return "", false
	}
	return key, true
}

// WatchTask adds taskKey to the bridge's thread-safe subscription set (up to 64 active tasks).
// Repeated subscriptions for an already-watched task are idempotent and return added=false, err=nil.
func (b *TelegramBridge) WatchTask(taskKey string) (bool, error) {
	if b == nil {
		return false, errors.New("telegram bridge недоступен")
	}
	key, ok := NormalizeWatchTaskKey(taskKey)
	if !ok {
		return false, fmt.Errorf("некорректный ключ задачи %q (ожидается формат PROJ-42)", strings.TrimSpace(taskKey))
	}
	set := b.watchSet(true)
	set.mu.Lock()
	defer set.mu.Unlock()
	if _, exists := set.tasks[key]; exists {
		return false, nil
	}
	if len(set.tasks) >= maxTelegramWatchedTasks {
		return false, fmt.Errorf("достигнут лимит подписок (%d): снимите лишние через /unwatch <TASK-N>", maxTelegramWatchedTasks)
	}
	set.tasks[key] = struct{}{}
	return true, nil
}

// UnwatchTask removes taskKey from the bridge's subscription set and reports whether it was present.
func (b *TelegramBridge) UnwatchTask(taskKey string) bool {
	key, ok := NormalizeWatchTaskKey(taskKey)
	if !ok {
		return false
	}
	set := b.watchSet(false)
	if set == nil {
		return false
	}
	set.mu.Lock()
	defer set.mu.Unlock()
	if _, exists := set.tasks[key]; !exists {
		return false
	}
	delete(set.tasks, key)
	return true
}

// IsTaskWatched reports whether taskKey is currently watched on this bridge.
func (b *TelegramBridge) IsTaskWatched(taskKey string) bool {
	key, ok := NormalizeWatchTaskKey(taskKey)
	if !ok {
		return false
	}
	set := b.watchSet(false)
	if set == nil {
		return false
	}
	set.mu.RLock()
	defer set.mu.RUnlock()
	_, exists := set.tasks[key]
	return exists
}

// ListWatchedTasks returns a sorted snapshot of all active watched task keys.
func (b *TelegramBridge) ListWatchedTasks() []string {
	set := b.watchSet(false)
	if set == nil {
		return nil
	}
	set.mu.RLock()
	defer set.mu.RUnlock()
	if len(set.tasks) == 0 {
		return nil
	}
	out := make([]string, 0, len(set.tasks))
	for k := range set.tasks {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func (b *TelegramBridge) handleWatchCommand(cmd pluginapi.IngressCommand) (string, error) {
	rawKey := cmp.Or(strings.TrimSpace(cmd.TaskKey), strings.TrimSpace(cmd.Text))
	if rawKey == "" {
		keys := b.ListWatchedTasks()
		if len(keys) == 0 {
			return "Активных подписок нет. Используйте /watch <TASK-N> для подписки на события задачи.", nil
		}
		return "Активные подписки (" + strconv.Itoa(len(keys)) + "):\n• " + strings.Join(keys, "\n• "), nil
	}
	normKey, ok := NormalizeWatchTaskKey(rawKey)
	if !ok {
		return "", fmt.Errorf("некорректный ключ задачи %q (используйте /watch PROJ-42)", rawKey)
	}
	added, err := b.WatchTask(normKey)
	if err != nil {
		return "", err
	}
	if !added {
		return fmt.Sprintf("Вы уже подписаны на %s.", normKey), nil
	}
	return fmt.Sprintf("🔔 Подписка на %s оформлена. Уведомления о событиях будут приходить сразу.", normKey), nil
}

func (b *TelegramBridge) handleUnwatchCommand(cmd pluginapi.IngressCommand) (string, error) {
	rawKey := cmp.Or(strings.TrimSpace(cmd.TaskKey), strings.TrimSpace(cmd.Text))
	normKey, ok := NormalizeWatchTaskKey(rawKey)
	if !ok {
		return "", errors.New("укажите корректный ключ задачи, например /unwatch PROJ-42")
	}
	if b.UnwatchTask(normKey) {
		return fmt.Sprintf("🔕 Подписка на %s снята.", normKey), nil
	}
	return fmt.Sprintf("Подписка на %s не была активна.", normKey), nil
}
