package hooks

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"vernier/internal/agentcli/delivery"
	"vernier/internal/agentcli/deskclient"
	"vernier/internal/agentcli/ops"
	"vernier/internal/agentcli/workflow"
	"vernier/internal/hook"
	"vernier/skills"
)

// InboxSignals reads Desk state and returns concise non-private decision signals
// without mutating or resetting the user's inbox ack cursor (ADR-0004).
// To avoid repeating historical reviews on every turn, unbound turns emit nothing and
// bound sessions seed a hook-only per-session cursor on first observation.
func InboxSignals(ctx context.Context, c deskclient.Client, workDir, taskFlag, partFlag string, runFlag int64, consumer, sessionKey string, sessionStart bool) ([]string, error) {
	return inboxSignals(ctx, c, workDir, taskFlag, partFlag, runFlag, consumer, sessionKey, sessionStart, nil)
}

func inboxSignals(ctx context.Context, c deskclient.Client, workDir, taskFlag, partFlag string, runFlag int64, consumer, sessionKey string, sessionStart bool, openAttention []hook.PendingAttention) ([]string, error) {
	s, err := c.ReadSummary(ctx)
	if err != nil {
		return nil, err
	}

	onlyTask, boundRun := findHookInboxTarget(&s, workDir, taskFlag, partFlag, runFlag)
	if onlyTask == nil && boundRun == nil {
		return nil, nil
	}

	sub := delivery.Subscription{Consumer: consumer}
	if onlyTask != nil {
		sub.Task = onlyTask.Key()
		if boundRun != nil {
			sub.Run = boundRun.ID
		} else if runFlag > 0 {
			sub.Run = runFlag
		}
	}
	scope, _, err := delivery.ResolveSubscription(c, s, sub)
	if err != nil {
		scope = delivery.InboxScope(delivery.ProjectID(c, s), consumer)
	}
	acked := readOnlyAckedItems(scope)

	notices := delivery.TaskNotices(c, s, *onlyTask)
	currentItems := make(map[string]string, len(notices))
	for _, n := range notices {
		currentItems[n.Key] = n.Hash
	}

	cursorSession := strings.TrimSpace(sessionKey)
	if cursorSession == "" {
		if boundRun != nil && boundRun.ID > 0 {
			cursorSession = fmt.Sprintf("run-%d", boundRun.ID)
		} else {
			cursorSession = consumer
		}
	}
	cursorPath := hookSignalCursorPath(scope, cursorSession)
	seenCursor, hasCursor := readHookSignalCursor(cursorPath)

	openLetterKeys := openAttentionLetterKeys(openAttention)
	var signals []string
	if sessionStart {
		if boundRun != nil {
			signals = append(signals, fmt.Sprintf(
				"Сессия Vernier: %s %s (run #%d, plan v%d, статус=%s) %s",
				onlyTask.Key(), boundRun.Part, boundRun.ID, boundRun.Plan, onlyTask.State, c.Link("task", onlyTask.Number),
			))
		} else {
			signals = append(signals, fmt.Sprintf(
				"Сессия Vernier: %s (plan v%d, статус=%s) %s",
				onlyTask.Key(), onlyTask.Plan, onlyTask.State, c.Link("task", onlyTask.Number),
			))
		}
		writeHookSignalCursor(cursorPath, hookSignalCursor{
			Rev:   s.Data.Rev,
			Items: excludeBaselineKeys(currentItems, openLetterKeys),
		})
		return signals, nil
	}

	// First before_turn in a session without a seeded cursor: baseline current notices
	// so historical reviews/letters are not re-injected as "new" on every turn,
	// while keeping open waiting_worker source letters out of the baseline.
	if !hasCursor {
		writeHookSignalCursor(cursorPath, hookSignalCursor{
			Rev:   s.Data.Rev,
			Items: excludeBaselineKeys(currentItems, openLetterKeys),
		})
		return nil, nil
	}

	nextItems := make(map[string]string, len(currentItems))
	for k, h := range seenCursor.Items {
		if cur, ok := currentItems[k]; ok && cur == h {
			nextItems[k] = h
		}
	}

	const maxSignals = 8
	for _, n := range notices {
		if seenCursor.Items[n.Key] == n.Hash {
			continue
		}
		if openLetterKeys[n.Key] {
			// PendingAttentionFunc delivers the richer data-only task_attention signal
			// on this turn; record the notice hash so it does not replay after resolution.
			nextItems[n.Key] = n.Hash
			continue
		}
		if acked != nil && acked[n.Key] == n.Hash {
			nextItems[n.Key] = n.Hash
			continue
		}
		sig := formatHookNoticeSignal(n, false)
		if sig == "" {
			nextItems[n.Key] = n.Hash
			continue
		}
		if len(signals) >= maxSignals {
			break
		}
		signals = append(signals, sig)
		nextItems[n.Key] = n.Hash
	}

	writeHookSignalCursor(cursorPath, hookSignalCursor{Rev: s.Data.Rev, Items: nextItems})
	return signals, nil
}

type hookSignalCursor struct {
	Rev   int64             `json:"rev"`
	Items map[string]string `json:"items"`
}

func hookSignalCursorPath(scope, sessionKey string) string {
	baseDir := strings.TrimSpace(os.Getenv("XDG_STATE_HOME"))
	if baseDir != "" {
		baseDir = filepath.Join(baseDir, "vrn-agent", "hook-signals")
	} else if envDir := strings.TrimSpace(os.Getenv("VRN_AGENT_STATE_DIR")); envDir != "" {
		baseDir = filepath.Join(envDir, "hook-signals")
	} else {
		home, err := UserHomeDir()
		if err != nil || strings.TrimSpace(home) == "" {
			return ""
		}
		baseDir = filepath.Join(home, ".local", "state", "vrn-agent", "hook-signals")
	}
	digest := ops.SHA256Hex([]byte(scope + "\x00" + sessionKey))
	if len(digest) > 24 {
		digest = digest[:24]
	}
	return filepath.Join(baseDir, digest+".json")
}

func readHookSignalCursor(path string) (hookSignalCursor, bool) {
	if path == "" {
		return hookSignalCursor{}, false
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return hookSignalCursor{}, false
	}
	var cur hookSignalCursor
	if err := json.Unmarshal(raw, &cur); err != nil {
		return hookSignalCursor{}, false
	}
	if cur.Items == nil {
		cur.Items = map[string]string{}
	}
	return cur, true
}

func writeHookSignalCursor(path string, cur hookSignalCursor) {
	if path == "" {
		return
	}
	if cur.Items == nil {
		cur.Items = map[string]string{}
	}
	raw, err := json.Marshal(cur)
	if err != nil {
		return
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return
	}
	tmp, err := os.CreateTemp(dir, ".cursor-*.tmp")
	if err != nil {
		return
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		_ = os.Remove(tmpName)
		return
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
	}
}

func findHookInboxTarget(s *deskclient.State, workDir, taskFlag, partFlag string, runFlag int64) (*deskclient.Task, *deskclient.Binding) {
	var onlyTask *deskclient.Task
	var boundRun *deskclient.Binding
	if taskFlag != "" {
		if t, err := s.Lookup(taskFlag); err == nil {
			onlyTask = &t
		}
	}
	if onlyTask == nil && workDir != "" {
		for i := range s.Data.Tasks {
			t := &s.Data.Tasks[i]
			for j := range t.Runs {
				u := &t.Runs[j]
				if (runFlag > 0 && u.ID == runFlag) || (runFlag == 0 && workflow.SameOrChildPath(u.Root, workDir) && (partFlag == "" || u.Part == partFlag)) {
					return t, u
				}
			}
		}
		return nil, nil
	}
	if onlyTask != nil {
		for j := range onlyTask.Runs {
			u := &onlyTask.Runs[j]
			if (runFlag > 0 && u.ID == runFlag) || (runFlag == 0 && (partFlag == "" || u.Part == partFlag)) {
				boundRun = u
				break
			}
		}
	}
	return onlyTask, boundRun
}

func formatHookNoticeSignal(n delivery.Notice, sessionStart bool) string {
	kind, _ := n.Item["kind"].(string)
	status, _ := n.Item["status"].(string)
	url, _ := n.Item["url"].(string)
	taskRef, _ := n.Item["task"].(string)
	partRef, _ := n.Item["part"].(string)

	switch kind {
	case "review":
		if status == "obsolete" {
			return ""
		}
		if !sessionStart && status != "approve" && status != "return" {
			return ""
		}
		reqID := n.Item["request"]
		target := taskRef
		if partRef != "" {
			target = strings.TrimSpace(target + " " + partRef)
		}
		return fmt.Sprintf("Новое решение: review #%v (%s) статус=%s %s", reqID, target, status, url)
	case "letter":
		if status == "obsolete" {
			return ""
		}
		letterID := n.Item["letter"]
		target := taskRef
		if partRef != "" {
			target = strings.TrimSpace(target + " " + partRef)
		}
		if target != "" {
			return fmt.Sprintf("Новое событие: letter #%v (%s) статус=%s %s", letterID, target, status, url)
		}
		return fmt.Sprintf("Новое событие: letter #%v статус=%s %s", letterID, status, url)
	default:
		return ""
	}
}

// readOnlyAckedItems reads the user's inbox acked digests without creating or modifying cursor files.
func readOnlyAckedItems(scope string) map[string]string {
	dir := os.Getenv("VRN_AGENT_STATE_DIR")
	if dir == "" {
		root, err := os.UserConfigDir()
		if err != nil {
			return nil
		}
		dir = filepath.Join(root, "vrn-agent", "inbox")
	}
	path := filepath.Join(dir, scope+".json")
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var p delivery.Position
	if json.Unmarshal(raw, &p) != nil {
		return nil
	}
	return p.Acked.Items
}

// CheckInstalledSkillDriftNotice performs a fast (<2ms, pure local) SHA-256 check comparing
// the harness's installed SKILL.md against the embedded vernier/SKILL.md.
func CheckInstalledSkillDriftNotice(harness hook.Harness, homeOverride string) string {
	var rel string
	switch harness {
	case hook.HarnessAgy:
		rel = ".gemini/config/skills/vernier/SKILL.md"
	case hook.HarnessCodex:
		rel = ".codex/skills/vernier/SKILL.md"
	default:
		return ""
	}
	home := strings.TrimSpace(homeOverride)
	if home == "" {
		h, err := UserHomeDir()
		if err != nil || strings.TrimSpace(h) == "" {
			return ""
		}
		home = h
	}
	if abs, err := filepath.Abs(home); err == nil {
		home = abs
	}
	if resolved, err := filepath.EvalSymlinks(home); err == nil {
		home = resolved
	}
	full, err := ops.EnsureSafePath(home, rel)
	if err != nil {
		return ""
	}
	info, err := os.Lstat(full)
	if err != nil || !info.Mode().IsRegular() {
		return ""
	}
	installed, err := os.ReadFile(full)
	if err != nil {
		return ""
	}
	embedded, err := skills.ReadFile(skills.SkillPath)
	if err != nil {
		return ""
	}
	if ops.SHA256Hex(installed) != ops.SHA256Hex(embedded) {
		return SessionStartSkillDriftNotice
	}
	return ""
}
