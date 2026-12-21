package hook

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gofrs/flock"
	"github.com/google/renameio/v2"
)

const (
	// TrajectoryKindEdit marks a completed file edit in post_tool.
	TrajectoryKindEdit = "edit"
	// TrajectoryKindDeny marks a blocked tool invocation in pre_tool.
	TrajectoryKindDeny = "deny"
	// TrajectoryKindTool marks any other completed tool invocation.
	TrajectoryKindTool = "tool"
	// TrajectoryKindRead marks a file read observation in pre_tool/post_tool.
	TrajectoryKindRead = "read"
	// TrajectoryKindTest marks a test command execution in post_tool.
	TrajectoryKindTest = "test"

	// DiagnosticEditThrashing fires when the same file is edited >= 4 times in a row.
	DiagnosticEditThrashing = "edit-thrashing"
	// DiagnosticDeniedLoop fires when >= 3 pre_tool calls are denied consecutively.
	DiagnosticDeniedLoop = "denied-loop"
	// DiagnosticEditFailLoop fires when >= 2 consecutive edit->failed-test cycles occur.
	DiagnosticEditFailLoop = "edit-fail-loop"

	// DiagnosticContextPrefix prefixes formatted trajectory/rot warnings injected into agent context.
	DiagnosticContextPrefix = "Диагностика траектории (самокоррекция): "

	SessionLedgerSchemaVersion   = 1
	MaxSessionLedgerBytes        = 4096
	LedgerCoverageFull           = "full"
	LedgerCoveragePartialNoReads = "partial_no_reads"

	trajectoryWindowSize   = 32
	editThrashingThreshold = 4
	deniedLoopThreshold    = 3
	editFailLoopThreshold  = 2
	maxLedgerPaths         = 256
	maxDenyReasonKeys      = 32
)

// TrajectoryEvent represents a single normalized hook action in the agent's sliding window.
type TrajectoryEvent struct {
	Kind        string    `json:"kind"`
	Target      string    `json:"target,omitempty"`
	At          time.Time `json:"at"`
	ReasonCode  string    `json:"reason_code,omitempty"`
	Succeeded   *bool     `json:"succeeded,omitempty"`
	FileExisted bool      `json:"file_existed,omitempty"`
}

// TrajectoryDiagnostic describes a repetitive loop detected by TrajectoryTracker.
type TrajectoryDiagnostic struct {
	Code   string `json:"code"`
	Target string `json:"target,omitempty"`
	Count  int    `json:"count"`
	Advice string `json:"advice"`
}

// SessionLedger persists bounded per-session operational counters in the trajectory state file.
type SessionLedger struct {
	ToolCallsTotal           int            `json:"tool_calls_total,omitempty"`
	ToolErrorsTotal          int            `json:"tool_errors_total,omitempty"`
	ReadPaths                []string       `json:"read_paths,omitempty"`
	CreatedPaths             []string       `json:"created_paths,omitempty"`
	WrittenPaths             map[string]int `json:"written_paths,omitempty"`
	WriteOps                 int            `json:"write_ops,omitempty"`
	BlindEdits               int            `json:"blind_edits,omitempty"`
	DeniedActions            int            `json:"denied_actions,omitempty"`
	DenyReasons              map[string]int `json:"deny_reasons,omitempty"`
	TestRuns                 int            `json:"test_runs,omitempty"`
	TestRunsPassed           int            `json:"test_runs_passed,omitempty"`
	TestRunsFailed           int            `json:"test_runs_failed,omitempty"`
	EditFailLoops            int            `json:"edit_fail_loops,omitempty"`
	ConsecutiveEditFailLoops int            `json:"consecutive_edit_fail_loops,omitempty"`
	EditsAfterLastTest       int            `json:"edits_after_last_test,omitempty"`
	MaxSameFileEdits         int            `json:"max_same_file_edits,omitempty"`
	HasReadObservation       bool           `json:"has_read_observation,omitempty"`
	RotLevel                 string         `json:"rot_level,omitempty"`
	RotCode                  string         `json:"rot_code,omitempty"`
	RotAdvice                string         `json:"rot_advice,omitempty"`
	RotWarning               string         `json:"rot_warning,omitempty"`
}

// SessionRotState captures the latest evaluated Context Rot state inside SessionLedgerSnapshot.
type SessionRotState struct {
	Level  string `json:"level,omitempty"`
	Code   string `json:"code,omitempty"`
	Advice string `json:"advice,omitempty"`
}

// SessionLedgerSnapshot is a compact (<= 4 KiB), PII-free operational summary of a hook session.
type SessionLedgerSnapshot struct {
	SchemaVersion      int             `json:"schema_version"`
	Coverage           string          `json:"coverage"`
	ToolCallsTotal     int             `json:"tool_calls_total"`
	ToolErrorsTotal    int             `json:"tool_errors_total"`
	FilesRead          int             `json:"files_read"`
	FilesWritten       int             `json:"files_written"`
	WriteOps           int             `json:"write_ops"`
	BlindEdits         *int            `json:"blind_edits"`
	DeniedActions      int             `json:"denied_actions"`
	DenyReasons        map[string]int  `json:"deny_reasons,omitempty"`
	TestRuns           int             `json:"test_runs"`
	TestRunsPassed     int             `json:"test_runs_passed"`
	TestRunsFailed     int             `json:"test_runs_failed"`
	EditFailLoops      int             `json:"edit_fail_loops"`
	EditsAfterLastTest int             `json:"edits_after_last_test"`
	MaxSameFileEdits   int             `json:"max_same_file_edits"`
	Rot                SessionRotState `json:"rot"`
}

// MarshalCompactJSON serializes the snapshot guaranteed to fit within MaxSessionLedgerBytes.
func (s SessionLedgerSnapshot) MarshalCompactJSON() ([]byte, error) {
	s.SchemaVersion = cmp.Or(s.SchemaVersion, SessionLedgerSchemaVersion)
	raw, err := json.Marshal(s)
	if err != nil || len(raw) <= MaxSessionLedgerBytes {
		return raw, err
	}
	for _, lim := range []struct{ reasons, advice int }{{8, 200}, {3, 80}} {
		s.Rot.Advice = truncateUTF8Bytes(s.Rot.Advice, lim.advice)
		if len(s.DenyReasons) > lim.reasons {
			s.DenyReasons = topSessionDenyReasons(s.DenyReasons, lim.reasons)
		}
		if raw, err = json.Marshal(s); err != nil || len(raw) <= MaxSessionLedgerBytes {
			return raw, err
		}
	}
	s.DenyReasons = nil
	s.Rot.Advice = ""
	return json.Marshal(s)
}

type trajectorySnapshot struct {
	Events []TrajectoryEvent `json:"events"`
	Ledger SessionLedger     `json:"ledger,omitempty"`
}

// TrajectoryTracker persists a bounded sliding window (max 32 events) and SessionLedger counters
// in a JSON file and detects repetitive edit-thrashing, edit-fail-loop, or denied-loop patterns.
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

func (t *TrajectoryTracker) withLockedState(write bool, fn func(*trajectorySnapshot)) {
	if t == nil || strings.TrimSpace(t.StateFile) == "" {
		return
	}
	dir := filepath.Dir(t.StateFile)
	if write {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return
		}
	} else if _, err := os.Stat(dir); err != nil {
		return
	}
	fl := flock.New(t.StateFile+".lock", flock.SetPermissions(0o600))
	if err := fl.Lock(); err != nil {
		return
	}
	defer func() { _ = fl.Unlock() }()
	var snap trajectorySnapshot
	if data, err := os.ReadFile(t.StateFile); err == nil {
		_ = json.Unmarshal(data, &snap)
	}
	fn(&snap)
	if write {
		_ = writeTrajectoryAtomic(t.StateFile, snap)
	}
}

// Record appends an event into the bounded sliding window, updates SessionLedger counters,
// and returns any active self-correction diagnostics. Filesystem errors are handled best-effort.
func (t *TrajectoryTracker) Record(ev TrajectoryEvent) []TrajectoryDiagnostic {
	normEv, ok := normalizeTrajectoryEvent(ev)
	if !ok {
		return nil
	}
	var diags []TrajectoryDiagnostic
	t.withLockedState(true, func(snap *trajectorySnapshot) {
		snap.Events = append(snap.Events, normEv)
		if len(snap.Events) > trajectoryWindowSize {
			snap.Events = snap.Events[len(snap.Events)-trajectoryWindowSize:]
		}
		updateSessionLedger(&snap.Ledger, normEv)
		diags = analyzeTrajectory(snap.Events, snap.Ledger)
		updateLedgerRotState(&snap.Ledger, diags)
	})
	return diags
}

// ObserveReadPaths records file read observations in ReadPaths (capped at 256) without
// incrementing ToolCallsTotal or modifying the sliding event window.
func (t *TrajectoryTracker) ObserveReadPaths(paths []string) {
	if t == nil || len(paths) == 0 {
		return
	}
	t.withLockedState(true, func(snap *trajectorySnapshot) {
		snap.Ledger.HasReadObservation = true
		for _, raw := range paths {
			addBoundedPath(&snap.Ledger.ReadPaths, normalizeTrajectoryTarget(raw), maxLedgerPaths)
		}
	})
}

// ObserveNewPaths notes files that did not exist before a write so they are not counted as blind edits.
func (t *TrajectoryTracker) ObserveNewPaths(paths []string) {
	if t == nil || len(paths) == 0 {
		return
	}
	t.withLockedState(true, func(snap *trajectorySnapshot) {
		for _, raw := range paths {
			addBoundedPath(&snap.Ledger.CreatedPaths, normalizeTrajectoryTarget(raw), maxLedgerPaths)
		}
	})
}

// Snapshot returns a compact (<= 4 KiB), PII-free operational summary of the session ledger.
func (t *TrajectoryTracker) Snapshot() SessionLedgerSnapshot {
	out := SessionLedgerSnapshot{
		SchemaVersion: SessionLedgerSchemaVersion,
		Coverage:      LedgerCoveragePartialNoReads,
		Rot:           SessionRotState{Level: "none"},
	}
	t.withLockedState(false, func(snap *trajectorySnapshot) {
		out = buildLedgerSnapshot(snap.Ledger)
	})
	return out
}

// RotWarning returns the currently active Context Rot / trajectory warning text, if any.
func (t *TrajectoryTracker) RotWarning() string {
	var warn string
	t.withLockedState(false, func(snap *trajectorySnapshot) {
		warn = strings.TrimSpace(snap.Ledger.RotWarning)
	})
	return warn
}

func buildLedgerSnapshot(l SessionLedger) SessionLedgerSnapshot {
	coverage := LedgerCoveragePartialNoReads
	var blindPtr *int
	if l.HasReadObservation {
		coverage = LedgerCoverageFull
		v := l.BlindEdits
		blindPtr = &v
	}
	var reasons map[string]int
	if len(l.DenyReasons) > 0 {
		reasons = topSessionDenyReasons(l.DenyReasons, maxDenyReasonKeys)
	}
	rotLevel := strings.TrimSpace(l.RotLevel)
	if rotLevel == "" {
		rotLevel = "none"
	}
	snap := SessionLedgerSnapshot{
		SchemaVersion:      SessionLedgerSchemaVersion,
		Coverage:           coverage,
		ToolCallsTotal:     l.ToolCallsTotal,
		ToolErrorsTotal:    l.ToolErrorsTotal,
		FilesRead:          len(l.ReadPaths),
		FilesWritten:       len(l.WrittenPaths),
		WriteOps:           l.WriteOps,
		BlindEdits:         blindPtr,
		DeniedActions:      l.DeniedActions,
		DenyReasons:        reasons,
		TestRuns:           l.TestRuns,
		TestRunsPassed:     l.TestRunsPassed,
		TestRunsFailed:     l.TestRunsFailed,
		EditFailLoops:      l.EditFailLoops,
		EditsAfterLastTest: l.EditsAfterLastTest,
		MaxSameFileEdits:   l.MaxSameFileEdits,
		Rot: SessionRotState{
			Level:  rotLevel,
			Code:   l.RotCode,
			Advice: truncateUTF8Bytes(l.RotAdvice, 200),
		},
	}
	if raw, err := snap.MarshalCompactJSON(); err == nil && len(raw) <= MaxSessionLedgerBytes {
		var bounded SessionLedgerSnapshot
		if json.Unmarshal(raw, &bounded) == nil {
			return bounded
		}
	}
	return snap
}

func updateSessionLedger(l *SessionLedger, ev TrajectoryEvent) {
	l.ToolCallsTotal++
	succeeded := ev.Succeeded == nil || *ev.Succeeded
	switch ev.Kind {
	case TrajectoryKindRead:
		l.HasReadObservation = true
		if !succeeded {
			l.ToolErrorsTotal++
		}
		if ev.Target != "" {
			addBoundedPath(&l.ReadPaths, ev.Target, maxLedgerPaths)
		}
	case TrajectoryKindEdit:
		if !succeeded {
			l.ToolErrorsTotal++
			return
		}
		recordLedgerEdit(l, ev)
	case TrajectoryKindDeny:
		l.DeniedActions++
		if l.DenyReasons == nil {
			l.DenyReasons = make(map[string]int)
		}
		code := normalizeDenyCode(ev.ReasonCode)
		if _, exists := l.DenyReasons[code]; exists || len(l.DenyReasons) < maxDenyReasonKeys {
			l.DenyReasons[code]++
		}
	case TrajectoryKindTest:
		l.TestRuns++
		if succeeded {
			l.TestRunsPassed++
			l.ConsecutiveEditFailLoops = 0
		} else {
			l.ToolErrorsTotal++
			l.TestRunsFailed++
			if l.EditsAfterLastTest > 0 {
				l.EditFailLoops++
				l.ConsecutiveEditFailLoops++
			}
		}
		l.EditsAfterLastTest = 0
	case TrajectoryKindTool:
		if !succeeded {
			l.ToolErrorsTotal++
		}
	}
}

func recordLedgerEdit(l *SessionLedger, ev TrajectoryEvent) {
	if l.WrittenPaths == nil {
		l.WrittenPaths = make(map[string]int)
	}
	if ev.Target != "" {
		alreadyWritten := l.WrittenPaths[ev.Target] > 0
		if !alreadyWritten && ev.FileExisted && !slices.Contains(l.ReadPaths, ev.Target) && !slices.Contains(l.CreatedPaths, ev.Target) {
			l.BlindEdits++
		}
		if alreadyWritten || len(l.WrittenPaths) < maxLedgerPaths {
			l.WrittenPaths[ev.Target]++
			l.MaxSameFileEdits = max(l.MaxSameFileEdits, l.WrittenPaths[ev.Target])
		}
	}
	l.WriteOps++
	l.EditsAfterLastTest++
}

func updateLedgerRotState(l *SessionLedger, diags []TrajectoryDiagnostic) {
	if len(diags) == 0 {
		l.RotLevel = "none"
		l.RotCode = ""
		l.RotAdvice = ""
		l.RotWarning = ""
		return
	}
	primary := diags[0]
	l.RotLevel = "warn"
	l.RotCode = strings.ReplaceAll(primary.Code, "-", "_")
	l.RotAdvice = formatPIIFreeRotAdvice(primary)
	l.RotWarning = FormatDiagnostics(diags)
}

func formatPIIFreeRotAdvice(d TrajectoryDiagnostic) string {
	switch d.Code {
	case DiagnosticEditThrashing:
		return fmt.Sprintf("warn: same file edited %d times", d.Count)
	case DiagnosticDeniedLoop:
		return fmt.Sprintf("warn: %d consecutive denied actions", d.Count)
	case DiagnosticEditFailLoop:
		return fmt.Sprintf("warn: %d consecutive edit-test failure cycles", d.Count)
	default:
		return fmt.Sprintf("warn: %s (%d)", d.Code, d.Count)
	}
}

// IsDiagnosticContextMessage reports whether msg was produced by FormatDiagnostics.
func IsDiagnosticContextMessage(msg string) bool {
	return strings.HasPrefix(strings.TrimSpace(msg), strings.TrimSpace(DiagnosticContextPrefix))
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
	return DiagnosticContextPrefix + strings.Join(parts, " ")
}

func normalizeTrajectoryEvent(ev TrajectoryEvent) (TrajectoryEvent, bool) {
	kind := strings.ToLower(strings.TrimSpace(ev.Kind))
	switch kind {
	case TrajectoryKindEdit, TrajectoryKindDeny, TrajectoryKindTool, TrajectoryKindRead, TrajectoryKindTest:
	default:
		return TrajectoryEvent{}, false
	}
	at := ev.At
	if at.IsZero() {
		at = time.Now().UTC()
	}
	var succeeded *bool
	if ev.Succeeded != nil {
		v := *ev.Succeeded
		succeeded = &v
	}
	return TrajectoryEvent{
		Kind:        kind,
		Target:      normalizeTrajectoryTarget(ev.Target),
		At:          at.UTC(),
		ReasonCode:  strings.TrimSpace(ev.ReasonCode),
		Succeeded:   succeeded,
		FileExisted: ev.FileExisted,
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

func analyzeTrajectory(events []TrajectoryEvent, ledger SessionLedger) []TrajectoryDiagnostic {
	if len(events) == 0 {
		return nil
	}
	var diags []TrajectoryDiagnostic
	last := events[len(events)-1]

	if last.Kind == TrajectoryKindEdit && last.Target != "" && (last.Succeeded == nil || *last.Succeeded) {
		count := 0
		for i := len(events) - 1; i >= 0; i-- {
			if events[i].Kind == TrajectoryKindEdit && events[i].Target == last.Target && (events[i].Succeeded == nil || *events[i].Succeeded) {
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

	if last.Kind == TrajectoryKindTest && last.Succeeded != nil && !*last.Succeeded && ledger.ConsecutiveEditFailLoops >= editFailLoopThreshold {
		diags = append(diags, TrajectoryDiagnostic{
			Code:   DiagnosticEditFailLoop,
			Target: last.Target,
			Count:  ledger.ConsecutiveEditFailLoops,
			Advice: fmt.Sprintf("Зафиксировано %d последовательных циклов правка->провал тестов. Остановитесь, изучите первопричину ошибки и не вносите слепых правок.", ledger.ConsecutiveEditFailLoops),
		})
	}
	return diags
}

func normalizeDenyCode(raw string) string {
	code := strings.ToLower(strings.TrimSpace(raw))
	if code == "" {
		return "denied"
	}
	if len(code) > 64 {
		code = code[:64]
	}
	return code
}

func addBoundedPath(dst *[]string, p string, limit int) {
	if p == "" || slices.Contains(*dst, p) || len(*dst) >= limit {
		return
	}
	*dst = append(*dst, p)
}

func topSessionDenyReasons(reasons map[string]int, limit int) map[string]int {
	keys := slices.SortedFunc(maps.Keys(reasons), func(a, b string) int {
		if reasons[a] != reasons[b] {
			return cmp.Compare(reasons[b], reasons[a])
		}
		return cmp.Compare(a, b)
	})
	out := make(map[string]int, min(len(keys), limit))
	for _, k := range keys[:min(len(keys), limit)] {
		out[k] = reasons[k]
	}
	return out
}

func truncateUTF8Bytes(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

func writeTrajectoryAtomic(filePath string, snap trajectorySnapshot) error {
	raw, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return err
	}
	return renameio.WriteFile(filePath, append(raw, '\n'), 0o600)
}
