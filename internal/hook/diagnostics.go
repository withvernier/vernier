package hook

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const (
	// TrajectoryKindEdit marks a completed file edit in post_tool.
	TrajectoryKindEdit = "edit"
	// TrajectoryKindDeny marks a blocked tool invocation in pre_tool.
	TrajectoryKindDeny = "deny"
	// TrajectoryKindTool marks any other completed tool invocation.
	TrajectoryKindTool = "tool"

	// DiagnosticEditThrashing fires when the same file is edited >= 4 times in a row.
	DiagnosticEditThrashing = "edit-thrashing"
	// DiagnosticDeniedLoop fires when >= 3 pre_tool calls are denied consecutively.
	DiagnosticDeniedLoop = "denied-loop"

	trajectoryWindowSize   = 32
	editThrashingThreshold = 4
	deniedLoopThreshold    = 3
)

// TrajectoryEvent represents a single normalized hook action in the agent's sliding window.
type TrajectoryEvent struct {
	Kind   string    `json:"kind"`
	Target string    `json:"target,omitempty"`
	At     time.Time `json:"at"`
}

// TrajectoryDiagnostic describes a repetitive loop detected by TrajectoryTracker.
type TrajectoryDiagnostic struct {
	Code   string `json:"code"`
	Target string `json:"target,omitempty"`
	Count  int    `json:"count"`
	Advice string `json:"advice"`
}

type trajectorySnapshot struct {
	Events []TrajectoryEvent `json:"events"`
}

// TrajectoryTracker persists a bounded sliding window (max 32 events) of recent hook actions
// in a JSON file and detects repetitive edit-thrashing or denied-loop patterns on a best-effort basis.
type TrajectoryTracker struct {
	StateFile string
}

// NewTrajectoryTracker creates a tracker backed by the specified JSON state file path.
func NewTrajectoryTracker(stateFile string) *TrajectoryTracker {
	return &TrajectoryTracker{StateFile: stateFile}
}

// DefaultTrajectoryStateFile returns the default out-of-worktree JSON path alongside coedit state.
func DefaultTrajectoryStateFile(workRoot, sessionKey string) (string, error) {
	baseDir := strings.TrimSpace(os.Getenv("XDG_STATE_HOME"))
	if baseDir != "" {
		baseDir = filepath.Join(baseDir, "vrn-agent", "trajectory")
	} else if envDir := strings.TrimSpace(os.Getenv("VRN_AGENT_STATE_DIR")); envDir != "" {
		baseDir = filepath.Join(envDir, "trajectory")
	} else {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("не удалось определить каталог состояния trajectory: %w", err)
		}
		baseDir = filepath.Join(home, ".local", "state", "vrn-agent", "trajectory")
	}

	canonRoot := canonicalWorkRoot(workRoot)
	rootSum := sha256.Sum256([]byte(canonRoot))
	projectHash := hex.EncodeToString(rootSum[:8])

	sessionPart := sanitizeKey(sessionKey)
	if sessionPart == "" {
		sessionPart = "default"
	}
	return filepath.Join(baseDir, projectHash+"-"+sessionPart+".json"), nil
}

// Record appends an event into the bounded sliding window and returns any active
// self-correction diagnostics. All filesystem errors are handled best-effort so hooks never fail.
func (t *TrajectoryTracker) Record(ev TrajectoryEvent) []TrajectoryDiagnostic {
	if t == nil || strings.TrimSpace(t.StateFile) == "" {
		return nil
	}
	normEv, ok := normalizeTrajectoryEvent(ev)
	if !ok {
		return nil
	}

	dir := filepath.Dir(t.StateFile)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil
	}

	lockFile, err := os.OpenFile(t.StateFile+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil
	}
	defer lockFile.Close()
	if err := syscall.Flock(int(lockFile.Fd()), syscall.LOCK_EX); err != nil {
		return nil
	}
	defer syscall.Flock(int(lockFile.Fd()), syscall.LOCK_UN)

	var snap trajectorySnapshot
	if data, err := os.ReadFile(t.StateFile); err == nil {
		_ = json.Unmarshal(data, &snap)
	}

	snap.Events = append(snap.Events, normEv)
	if len(snap.Events) > trajectoryWindowSize {
		snap.Events = snap.Events[len(snap.Events)-trajectoryWindowSize:]
	}

	_ = writeTrajectoryAtomic(t.StateFile, snap)
	return analyzeTrajectory(snap.Events)
}

// FormatDiagnostics renders a concise Russian self-correction hint for InjectContext.
func FormatDiagnostics(diags []TrajectoryDiagnostic) string {
	if len(diags) == 0 {
		return ""
	}
	parts := make([]string, 0, len(diags))
	for _, d := range diags {
		advice := strings.TrimSpace(d.Advice)
		if advice == "" {
			if d.Target != "" {
				advice = fmt.Sprintf("%s (%s, %d)", d.Code, d.Target, d.Count)
			} else {
				advice = fmt.Sprintf("%s (%d)", d.Code, d.Count)
			}
		}
		parts = append(parts, fmt.Sprintf("[%s] %s", d.Code, advice))
	}
	return "Диагностика траектории (самокоррекция): " + strings.Join(parts, " ")
}

func normalizeTrajectoryEvent(ev TrajectoryEvent) (TrajectoryEvent, bool) {
	kind := strings.ToLower(strings.TrimSpace(ev.Kind))
	switch kind {
	case TrajectoryKindEdit, TrajectoryKindDeny, TrajectoryKindTool:
	default:
		return TrajectoryEvent{}, false
	}
	at := ev.At
	if at.IsZero() {
		at = time.Now().UTC()
	}
	return TrajectoryEvent{
		Kind:   kind,
		Target: normalizeTrajectoryTarget(ev.Target),
		At:     at.UTC(),
	}, true
}

func normalizeTrajectoryTarget(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	s = strings.ReplaceAll(s, "\\", "/")
	s = path.Clean(s)
	s = strings.TrimPrefix(s, "./")
	if s == "." {
		return ""
	}
	return s
}

func analyzeTrajectory(events []TrajectoryEvent) []TrajectoryDiagnostic {
	if len(events) == 0 {
		return nil
	}
	var diags []TrajectoryDiagnostic
	last := events[len(events)-1]

	if last.Kind == TrajectoryKindEdit && last.Target != "" {
		count := 0
		for i := len(events) - 1; i >= 0; i-- {
			if events[i].Kind == TrajectoryKindEdit && events[i].Target == last.Target {
				count++
			} else {
				break
			}
		}
		if count >= editThrashingThreshold {
			diags = append(diags, TrajectoryDiagnostic{
				Code:   DiagnosticEditThrashing,
				Target: last.Target,
				Count:  count,
				Advice: fmt.Sprintf("Файл %s отредактирован %d раз подряд без смены фокуса. Остановитесь, перечитайте требования и диагностику ошибок, затем внесите целостное изменение.", last.Target, count),
			})
		}
	}

	if last.Kind == TrajectoryKindDeny {
		count := 0
		for i := len(events) - 1; i >= 0; i-- {
			if events[i].Kind == TrajectoryKindDeny {
				count++
			} else {
				break
			}
		}
		if count >= deniedLoopThreshold {
			diags = append(diags, TrajectoryDiagnostic{
				Code:   DiagnosticDeniedLoop,
				Target: last.Target,
				Count:  count,
				Advice: fmt.Sprintf("Зафиксировано %d последовательных блокировок инструментов. Пересмотрите план, проверьте разрешённый контур записи и не повторяйте заблокированный вызов.", count),
			})
		}
	}

	return diags
}

func writeTrajectoryAtomic(filePath string, snap trajectorySnapshot) error {
	raw, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')

	tmp, err := os.CreateTemp(filepath.Dir(filePath), ".trajectory-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)

	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, filePath)
}
