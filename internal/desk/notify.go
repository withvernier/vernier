package desk

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/locale"
	"vernier/internal/desk/transaction"
)

const (
	NotifyLevelA1 = "A1"
	NotifyLevelA2 = "A2"
	NotifyLevelA3 = "A3"
	NotifyLevelL1 = NotifyLevelA1
	NotifyLevelL2 = NotifyLevelA2
	NotifyLevelL3 = NotifyLevelA3

	defaultNotifyTimeout = 3 * time.Second
	maxNotifyTitleRunes  = 120
	maxNotifyBodyRunes   = 200
)

// NotifyEvent describes a new pending A1-A3 request eligible for OS desktop notification.
type NotifyEvent struct {
	Level string
	Key   string
	Title string
	Body  string
	Rev   int64
}

func (e NotifyEvent) dedupKey() string {
	return e.Level + ":" + e.Key
}

// Notifier dispatches desktop notifications asynchronously.
type Notifier interface {
	Notify(event NotifyEvent)
}

// NotifyEnabledFromEnv reports whether VRN_NOTIFY enables OS desktop notifications.
func NotifyEnabledFromEnv() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("VRN_NOTIFY"))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

type notifyRunner func(ctx context.Context, goos, title, body string) error

// OSNotifier delivers desktop notifications via native OS utilities without invoking a shell.
type OSNotifier struct {
	goos    string
	timeout time.Duration
	runner  notifyRunner
	logf    func(string, ...any)

	mu     sync.Mutex
	seen   map[string]struct{}
	warned bool
	wg     sync.WaitGroup
}

// NewOSNotifier constructs a safe asynchronous desktop notifier for the current OS.
func NewOSNotifier() *OSNotifier {
	return &OSNotifier{
		goos:    runtime.GOOS,
		timeout: defaultNotifyTimeout,
		runner:  runOSNotify,
		logf:    log.Printf,
		seen:    map[string]struct{}{},
	}
}

// Notify schedules delivery of event once per unique event key without blocking the caller.
func (n *OSNotifier) Notify(event NotifyEvent) {
	if n == nil || event.Key == "" || event.Level == "" {
		return
	}
	key := event.dedupKey()
	n.mu.Lock()
	if n.seen == nil {
		n.seen = map[string]struct{}{}
	}
	if _, dup := n.seen[key]; dup {
		n.mu.Unlock()
		return
	}
	n.seen[key] = struct{}{}
	n.mu.Unlock()

	title := sanitizeNotifyText(event.Title, maxNotifyTitleRunes)
	body := sanitizeNotifyText(event.Body, maxNotifyBodyRunes)
	if title == "" {
		title = "Vernier · " + event.Level
	}

	timeout := n.timeout
	if timeout <= 0 {
		timeout = defaultNotifyTimeout
	}
	runner := n.runner
	if runner == nil {
		runner = runOSNotify
	}
	goos := n.goos
	if goos == "" {
		goos = runtime.GOOS
	}

	n.wg.Add(1)
	go func() {
		defer n.wg.Done()
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		if err := runner(ctx, goos, title, body); err != nil {
			n.warnOnce(err)
		}
	}()
}

// Wait blocks until all in-flight asynchronous notification goroutines finish.
func (n *OSNotifier) Wait() {
	if n == nil {
		return
	}
	n.wg.Wait()
}

func (n *OSNotifier) warnOnce(err error) {
	n.mu.Lock()
	if n.warned {
		n.mu.Unlock()
		return
	}
	n.warned = true
	logf := n.logf
	n.mu.Unlock()
	if logf != nil {
		logf("desktop notification unavailable: %v", err)
	}
}

func runOSNotify(ctx context.Context, goos, title, body string) error {
	cmd, err := buildNotifyCommand(ctx, goos, title, body)
	if err != nil {
		return err
	}
	return cmd.Run()
}

const macNotifyScript = "on run argv\ndisplay notification (item 2 of argv) with title (item 1 of argv)\nend run"

func buildNotifyCommand(ctx context.Context, goos, title, body string) (*exec.Cmd, error) {
	switch goos {
	case "darwin":
		return exec.CommandContext(ctx, "osascript", "-e", macNotifyScript, "--", title, body), nil
	case "linux":
		return exec.CommandContext(ctx, "notify-send", "--", title, body), nil
	default:
		return nil, fmt.Errorf("desktop notifications are unsupported on %s", goos)
	}
}

func sanitizeNotifyText(s string, maxRunes int) string {
	var b strings.Builder
	prevSpace := true
	for _, r := range s {
		if r == '\r' || r == '\n' || r == '\t' {
			if !prevSpace {
				b.WriteByte(' ')
				prevSpace = true
			}
			continue
		}
		if unicode.IsControl(r) {
			continue
		}
		if unicode.IsSpace(r) {
			if !prevSpace {
				b.WriteByte(' ')
				prevSpace = true
			}
			continue
		}
		b.WriteRune(r)
		prevSpace = false
	}
	out := strings.TrimSpace(b.String())
	if maxRunes > 0 {
		runes := []rune(out)
		if len(runes) > maxRunes {
			out = strings.TrimSpace(string(runes[:maxRunes-1])) + "…"
		}
	}
	return out
}

func lookupTaskLabel(ctx context.Context, tx pgx.Tx, taskID string) (int, string) {
	if tx == nil || taskID == "" {
		return 0, ""
	}
	row, err := dbgen.New(tx).NotifyGetTaskLabel(ctx, taskID)
	if err != nil {
		return 0, ""
	}
	var num int
	if row.Number != nil {
		num = int(*row.Number)
	}
	return num, row.Title
}

func taskPrefix(num int) string {
	if num > 0 {
		return fmt.Sprintf("VRN-%d", num)
	}
	return "Vernier"
}

func buildNotifyEvent(ctx context.Context, tx pgx.Tx, c Command, res transaction.Result, rev int64) *NotifyEvent {
	loc := locale.FromContext(ctx)
	switch c.Action {
	case "ask":
		// Private letters must never leak their text into OS notifications.
		if c.Private || res.Letter <= 0 {
			return nil
		}
		num, taskTitle := lookupTaskLabel(ctx, tx, res.Task)
		body := c.Title
		if body == "" {
			body = c.Body
		}
		if body == "" {
			body = taskTitle
		}
		return &NotifyEvent{
			Level: NotifyLevelL1,
			Key:   fmt.Sprintf("msg-%d", res.Letter),
			Title: locale.NotifyTitle(loc, "ask", taskPrefix(num), ""),
			Body:  sanitizeNotifyText(body, maxNotifyBodyRunes),
			Rev:   rev,
		}

	case "critical":
		if c.Private || res.Letter <= 0 {
			return nil
		}
		num, taskTitle := lookupTaskLabel(ctx, tx, res.Task)
		body := c.Change
		if body == "" {
			body = taskTitle
		}
		title := locale.NotifyTitle(loc, "critical", taskPrefix(num), c.Part)
		return &NotifyEvent{
			Level: NotifyLevelL3,
			Key:   fmt.Sprintf("msg-%d", res.Letter),
			Title: title,
			Body:  sanitizeNotifyText(body, maxNotifyBodyRunes),
			Rev:   rev,
		}

	case "plan":
		if res.Request <= 0 {
			return nil
		}
		num, taskTitle := lookupTaskLabel(ctx, tx, res.Task)
		body := taskTitle
		if body == "" && len(c.Rows) > 0 {
			body = c.Rows[0].Text
		}
		return &NotifyEvent{
			Level: NotifyLevelL2,
			Key:   fmt.Sprintf("review-%d", res.Request),
			Title: locale.NotifyTitle(loc, "plan", taskPrefix(num), ""),
			Body:  sanitizeNotifyText(body, maxNotifyBodyRunes),
			Rev:   rev,
		}

	case "submit":
		if res.Request <= 0 {
			return nil
		}
		num, taskTitle := lookupTaskLabel(ctx, tx, res.Task)
		title := locale.NotifyTitle(loc, "submit", taskPrefix(num), c.Part)
		body := taskTitle
		if body == "" {
			body = c.Body
		}
		return &NotifyEvent{
			Level: NotifyLevelL2,
			Key:   fmt.Sprintf("review-%d", res.Request),
			Title: title,
			Body:  sanitizeNotifyText(body, maxNotifyBodyRunes),
			Rev:   rev,
		}

	case "receive":
		if c.Private || c.ID != 0 || res.Letter <= 0 {
			return nil
		}
		if tx != nil {
			row, err := dbgen.New(tx).NotifyGetLetterStatusPrivate(ctx, res.Letter)
			if err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					return nil
				}
				return nil
			}
			if row.Private || row.Status != "pending" {
				return nil
			}
		} else if c.Task != "" {
			return nil
		}
		body := c.Title
		if body == "" {
			body = c.Body
		}
		return &NotifyEvent{
			Level: NotifyLevelL2,
			Key:   fmt.Sprintf("msg-%d", res.Letter),
			Title: locale.NotifyTitle(loc, "receive", "", ""),
			Body:  sanitizeNotifyText(body, maxNotifyBodyRunes),
			Rev:   rev,
		}

	default:
		return nil
	}
}
