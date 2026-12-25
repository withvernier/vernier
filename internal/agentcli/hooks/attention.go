package hooks

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/gofrs/flock"

	"vernier/internal/agentcli/deskclient"
	"vernier/internal/agentcli/ops"
	"vernier/internal/hook"
)

type hookAttentionCursor struct {
	RunID        int64   `json:"run_id,omitempty"`
	DeliveredIDs []int64 `json:"delivered_ids,omitempty"`
}

func openAttentionLetterKeys(items []hook.PendingAttention) map[string]bool {
	open := hook.FilterOpenPendingAttention(items)
	if len(open) == 0 {
		return nil
	}
	keys := make(map[string]bool, len(open))
	for _, item := range open {
		if item.SourceLetterID > 0 {
			keys[fmt.Sprintf("letter-%d", item.SourceLetterID)] = true
		}
	}
	if len(keys) == 0 {
		return nil
	}
	return keys
}

func excludeBaselineKeys(items map[string]string, excluded map[string]bool) map[string]string {
	out := make(map[string]string, len(items))
	for k, v := range items {
		if excluded[k] {
			continue
		}
		out[k] = v
	}
	return out
}

func hookAttentionCursorPath(c deskclient.Client, workDir string, binding *RunBinding, sessionKey string) string {
	baseDir := strings.TrimSpace(os.Getenv("XDG_STATE_HOME"))
	if baseDir != "" {
		baseDir = filepath.Join(baseDir, "vrn-agent", "hook-attention")
	} else if envDir := strings.TrimSpace(os.Getenv("VRN_AGENT_STATE_DIR")); envDir != "" {
		baseDir = filepath.Join(envDir, "hook-attention")
	} else {
		home, err := UserHomeDir()
		if err != nil || strings.TrimSpace(home) == "" {
			return ""
		}
		baseDir = filepath.Join(home, ".local", "state", "vrn-agent", "hook-attention")
	}

	var projectScope, runScope string
	if binding != nil {
		projectScope = strings.TrimSpace(binding.Repo)
		if binding.RunID > 0 {
			runScope = fmt.Sprintf("run-%d", binding.RunID)
		} else {
			runScope = strings.TrimSpace(binding.TaskID)
		}
	}
	projectScope = cmp.Or(projectScope, strings.TrimSpace(c.EffectiveBaseURL()))
	runScope = cmp.Or(runScope, strings.TrimSpace(workDir))
	sess := cmp.Or(strings.TrimSpace(sessionKey), runScope)

	digest := ops.SHA256Hex([]byte(projectScope + "\x00" + runScope + "\x00" + sess))
	if len(digest) > 24 {
		digest = digest[:24]
	}
	return filepath.Join(baseDir, digest+".json")
}

func withAttentionCursorLock(path string, createDir bool, fn func(cur *hookAttentionCursor) bool) {
	if path == "" {
		return
	}
	dir := filepath.Dir(path)
	if createDir {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return
		}
	} else if _, err := os.Stat(path); err != nil {
		return
	}
	fl := flock.New(path+".lock", flock.SetPermissions(0o600))
	if err := fl.Lock(); err != nil {
		return
	}
	defer func() { _ = fl.Unlock() }()

	var cur hookAttentionCursor
	if raw, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(raw, &cur)
	}
	if fn(&cur) {
		writeAttentionCursorAtomic(path, cur)
	}
}

func writeAttentionCursorAtomic(path string, cur hookAttentionCursor) {
	raw, err := json.Marshal(cur)
	if err != nil {
		return
	}
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".attention-*.tmp")
	if err != nil {
		return
	}
	tmpName := tmp.Name()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return
	}
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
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

// PreserveOpenAttentionOnSessionStart ensures currently open waiting_worker obligations
// are never recorded as already delivered in the per-session attention cursor on SessionStart.
func PreserveOpenAttentionOnSessionStart(c deskclient.Client, workDir string, binding *RunBinding, sessionKey string, items []hook.PendingAttention) {
	open := hook.FilterOpenPendingAttention(items)
	if len(open) == 0 {
		return
	}
	path := hookAttentionCursorPath(c, workDir, binding, sessionKey)
	if path == "" {
		return
	}
	openIDs := make(map[int64]bool, len(open))
	for _, item := range open {
		openIDs[item.AttentionID] = true
	}
	withAttentionCursorLock(path, false, func(cur *hookAttentionCursor) bool {
		if len(cur.DeliveredIDs) == 0 {
			return false
		}
		filtered := make([]int64, 0, len(cur.DeliveredIDs))
		changed := false
		for _, id := range cur.DeliveredIDs {
			if openIDs[id] {
				changed = true
				continue
			}
			filtered = append(filtered, id)
		}
		if !changed {
			return false
		}
		cur.DeliveredIDs = filtered
		return true
	})
}

// ConsumeNewPendingAttention returns only open waiting_worker obligations not yet delivered
// in this session and records their attention_ids in the per-session cursor.
func ConsumeNewPendingAttention(c deskclient.Client, workDir string, binding *RunBinding, sessionKey string, items []hook.PendingAttention) []hook.PendingAttention {
	open := hook.FilterOpenPendingAttention(items)
	path := hookAttentionCursorPath(c, workDir, binding, sessionKey)
	if len(open) == 0 {
		if path != "" {
			withAttentionCursorLock(path, false, func(cur *hookAttentionCursor) bool {
				if len(cur.DeliveredIDs) == 0 {
					return false
				}
				cur.DeliveredIDs = nil
				return true
			})
		}
		return nil
	}
	if path == "" {
		return open
	}

	var fresh []hook.PendingAttention
	withAttentionCursorLock(path, true, func(cur *hookAttentionCursor) bool {
		seen := make(map[int64]bool, len(cur.DeliveredIDs))
		for _, id := range cur.DeliveredIDs {
			seen[id] = true
		}
		nextDelivered := make([]int64, 0, len(open))
		for _, item := range open {
			nextDelivered = append(nextDelivered, item.AttentionID)
			if !seen[item.AttentionID] {
				fresh = append(fresh, item)
			}
		}
		if binding != nil {
			cur.RunID = binding.RunID
		}
		if slices.Equal(cur.DeliveredIDs, nextDelivered) {
			return false
		}
		cur.DeliveredIDs = nextDelivered
		return true
	})
	return fresh
}

// ResolveStopPendingAttention refreshes /api/hook/binding to inspect all currently open
// waiting_worker obligations before allowing Stop, without mutating the delivery cursor.
func ResolveStopPendingAttention(
	ctx context.Context,
	c deskclient.Client,
	workDir, taskFlag, partFlag, holderFlag string,
	runFlag int64,
	initial []hook.PendingAttention,
) ([]hook.PendingAttention, error) {
	if workDir == "" && taskFlag == "" && runFlag == 0 && partFlag == "" {
		return hook.FilterOpenPendingAttention(initial), nil
	}
	bound, _, _, pending, stateErr, runErr := resolveRunWithTaintAndAttention(ctx, c, workDir, taskFlag, partFlag, holderFlag, runFlag)
	if stateErr != nil {
		// Fall back to already-fetched open obligations if Desk became transiently unavailable;
		// Desk reachability itself is enforced fail-closed by ReportCheckOutcome.
		return hook.FilterOpenPendingAttention(initial), nil
	}
	if runErr != nil || bound == nil {
		return nil, nil
	}
	return hook.FilterOpenPendingAttention(pending), nil
}
