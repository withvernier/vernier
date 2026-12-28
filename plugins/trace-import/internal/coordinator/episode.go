// Package coordinator provides the self-contained canonical EpisodeTrace
// projection and shell command classification for vrn-plugin-trace-import.
package coordinator

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	EpisodeSchemaVersion = 1
	MaxEpisodeTraceBytes = 8192
	LedgerCoverageNone   = "none"

	TPTestFail       = "test_fail"
	TPTestPass       = "test_pass"
	TPExplicitRevert = "explicit_revert"
)

// EpisodeTrace matches the canonical wire JSON contract validated by Vernier Core.
type EpisodeTrace struct {
	SchemaVersion      int            `json:"schema_version"`
	Coverage           string         `json:"coverage"`
	TotalSteps         int            `json:"total_steps"`
	TestRuns           int            `json:"test_runs"`
	TestRunsPassed     int            `json:"test_runs_passed"`
	TestRunsFailed     int            `json:"test_runs_failed"`
	EditsAfterLastTest int            `json:"edits_after_last_test"`
	TurningPoints      []TurningPoint `json:"turning_points,omitempty"`
	Truncated          bool           `json:"truncated,omitempty"`
}

// TurningPoint marks one deterministic turning point in an imported episode.
type TurningPoint struct {
	ID        string    `json:"id"`
	Step      int       `json:"step"`
	Kind      string    `json:"kind"`
	Timestamp time.Time `json:"timestamp,omitempty"`
}

// MarshalCompactJSON serializes EpisodeTrace within MaxEpisodeTraceBytes.
func (t EpisodeTrace) MarshalCompactJSON() ([]byte, error) {
	t.SchemaVersion = cmp.Or(t.SchemaVersion, EpisodeSchemaVersion)
	raw, err := json.Marshal(t)
	if err == nil && len(raw) <= MaxEpisodeTraceBytes {
		return raw, nil
	}
	t.Truncated = true
	t.TurningPoints = nil
	return json.Marshal(t)
}

// EpisodeImportEvent is adapter-classified evidence from one admitted session.
type EpisodeImportEvent struct {
	CallID string
	Kind   EpisodeImportEventKind
}

// EpisodeImportEventKind describes a call or its recorded terminal result.
type EpisodeImportEventKind uint8

const (
	EpisodeImportTestCall EpisodeImportEventKind = iota + 1
	EpisodeImportRevertCall
	EpisodeImportOtherCall
	EpisodeImportSucceeded
	EpisodeImportFailed
	EpisodeImportInconclusive
)

const maxImportedEpisodePoints = 80

type episodeImportCall struct {
	call, result EpisodeImportEventKind
	ambiguous    bool
}

type episodeImportCounts struct {
	passed, failed, reverted int
}

// ProjectImportedEpisode projects a session's events in source order.
func ProjectImportedEpisode(events []EpisodeImportEvent) EpisodeTrace {
	calls := map[string]episodeImportCall{}
	var completed []string
	for _, event := range events {
		if strings.TrimSpace(event.CallID) == "" {
			continue
		}
		state := calls[event.CallID]
		switch event.Kind {
		case EpisodeImportTestCall, EpisodeImportRevertCall, EpisodeImportOtherCall:
			if state.call != 0 && state.call != event.Kind {
				state.ambiguous = true
			}
			state.call = event.Kind
		case EpisodeImportSucceeded, EpisodeImportFailed, EpisodeImportInconclusive:
			if state.result == 0 {
				completed = append(completed, event.CallID)
			} else if state.result != event.Kind {
				state.ambiguous = true
			}
			if state.call == 0 {
				state.ambiguous = true
			}
			state.result = event.Kind
		default:
			continue
		}
		calls[event.CallID] = state
	}

	var counts episodeImportCounts
	var prefix []string
	for _, id := range completed {
		kind := calls[id].turningPointKind()
		if counts.add(kind) && len(prefix) < maxImportedEpisodePoints {
			prefix = append(prefix, kind)
		}
	}
	return buildImportedEpisode(counts, prefix)
}

func (c episodeImportCall) turningPointKind() string {
	if c.ambiguous {
		return ""
	}
	switch {
	case c.call == EpisodeImportTestCall && c.result == EpisodeImportSucceeded:
		return TPTestPass
	case c.call == EpisodeImportTestCall && c.result == EpisodeImportFailed:
		return TPTestFail
	case c.call == EpisodeImportRevertCall && c.result == EpisodeImportSucceeded:
		return TPExplicitRevert
	default:
		return ""
	}
}

func (c *episodeImportCounts) add(kind string) bool {
	switch kind {
	case TPTestPass:
		c.passed++
	case TPTestFail:
		c.failed++
	case TPExplicitRevert:
		c.reverted++
	default:
		return false
	}
	return true
}

func buildImportedEpisode(counts episodeImportCounts, prefix []string) EpisodeTrace {
	tests := counts.passed + counts.failed
	trace := EpisodeTrace{
		SchemaVersion:  EpisodeSchemaVersion,
		Coverage:       LedgerCoverageNone,
		TotalSteps:     tests + counts.reverted,
		TestRuns:       tests,
		TestRunsPassed: counts.passed,
		TestRunsFailed: counts.failed,
		Truncated:      tests+counts.reverted > len(prefix),
	}
	for i, kind := range prefix {
		step := i + 1
		trace.TurningPoints = append(trace.TurningPoints, TurningPoint{
			ID: "tp-" + strconv.Itoa(step), Step: step, Kind: kind,
		})
	}
	return trace
}

var (
	errImportedEpisodeTooLarge = errors.New("imported episode exceeds the byte limit")
	errInvalidImportedEpisode  = errors.New("invalid canonical imported episode")
)

// ValidateImportedEpisodeJSON verifies raw canonical wire bytes.
func ValidateImportedEpisodeJSON(raw []byte) (EpisodeTrace, error) {
	if len(raw) > MaxEpisodeTraceBytes {
		return EpisodeTrace{}, errImportedEpisodeTooLarge
	}
	var trace EpisodeTrace
	if err := json.Unmarshal(raw, &trace); err != nil {
		return EpisodeTrace{}, errInvalidImportedEpisode
	}
	if trace.TestRuns < 0 || trace.TestRuns > trace.TotalSteps || trace.TestRunsFailed < 0 ||
		trace.TestRunsFailed > trace.TestRuns || trace.TestRunsPassed != trace.TestRuns-trace.TestRunsFailed ||
		len(trace.TurningPoints) != min(trace.TotalSteps, maxImportedEpisodePoints) {
		return EpisodeTrace{}, errInvalidImportedEpisode
	}
	counts := episodeImportCounts{
		passed:   trace.TestRunsPassed,
		failed:   trace.TestRunsFailed,
		reverted: trace.TotalSteps - trace.TestRuns,
	}
	var retained episodeImportCounts
	var prefix []string
	for _, point := range trace.TurningPoints {
		if !retained.add(point.Kind) {
			return EpisodeTrace{}, errInvalidImportedEpisode
		}
		prefix = append(prefix, point.Kind)
	}
	if retained.passed > counts.passed || retained.failed > counts.failed || retained.reverted > counts.reverted {
		return EpisodeTrace{}, errInvalidImportedEpisode
	}
	expected := buildImportedEpisode(counts, prefix)
	canonical, err := json.Marshal(expected)
	if err != nil || !bytes.Equal(raw, canonical) {
		return EpisodeTrace{}, errInvalidImportedEpisode
	}
	return expected, nil
}

// IsTestCommand deterministically classifies whether a shell command executes a test suite.
func IsTestCommand(cmd string) bool {
	for _, seg := range shellSegments(cmd) {
		if tokens := stripLeadingEnv(seg); len(tokens) > 0 && isTestSegment(tokens) {
			return true
		}
	}
	return false
}

func isTestSegment(tokens []string) bool {
	bin, args := strings.ToLower(filepath.Base(tokens[0])), tokens[1:]
	switch bin {
	case "go", "bun", "cargo":
		return len(args) > 0 && args[0] == "test"
	case "npm", "pnpm", "yarn":
		return (len(args) > 0 && slices.Contains([]string{"test", "t", "vitest", "jest"}, args[0])) ||
			(len(args) > 1 && args[0] == "run" && (args[1] == "test" || strings.HasPrefix(args[1], "test:")))
	case "npx", "bunx":
		return len(args) > 0 && (args[0] == "vitest" || args[0] == "jest")
	case "vitest", "jest", "pytest":
		return true
	case "python", "python3":
		return len(args) >= 2 && args[0] == "-m" && args[1] == "pytest"
	case "uv":
		return len(args) >= 2 && args[0] == "run" && args[1] == "pytest"
	case "gradle", "gradlew":
		return slices.ContainsFunc(args, func(a string) bool {
			return !strings.HasPrefix(a, "-") && slices.Contains([]string{"test", "check", "integrationtest"}, strings.ToLower(a[strings.LastIndex(a, ":")+1:]))
		})
	case "mvn", "mvnw":
		return slices.ContainsFunc(args, func(a string) bool { return a == "test" || a == "verify" })
	case "vrn":
		return len(args) >= 2 && args[0] == "agent" && args[1] == "eval"
	default:
		return false
	}
}

// ExtractGitRevertTargets detects explicit Git worktree revert commands.
func ExtractGitRevertTargets(cmd string) []string {
	var out []string
	seen := make(map[string]bool)
	add := func(target string) {
		t := strings.TrimSpace(target)
		if t != "" && !seen[t] {
			seen[t] = true
			out = append(out, t)
		}
	}
	for _, seg := range shellSegments(cmd) {
		tokens := stripLeadingEnv(seg)
		sub, args, ok := parseGitSubcommand(tokens)
		if !ok {
			continue
		}
		for _, target := range extractRevertTargetsForSubcommand(sub, args) {
			add(target)
		}
	}
	return out
}

func shellSegments(cmd string) [][]string {
	var segs [][]string
	var cur []string
	var tok strings.Builder
	var quote byte
	flush := func(endSeg bool) {
		if tok.Len() > 0 {
			cur = append(cur, tok.String())
			tok.Reset()
		}
		if endSeg && len(cur) > 0 {
			segs, cur = append(segs, cur), nil
		}
	}
	for i := 0; i < len(cmd); i++ {
		c := cmd[i]
		if quote != 0 {
			if c == quote {
				quote = 0
			} else {
				tok.WriteByte(c)
			}
			continue
		}
		switch {
		case c == '\'' || c == '"':
			quote = c
		case c == ' ' || c == '\t':
			flush(false)
		case c == ';' || c == '\n' || c == '|' || (c == '&' && i+1 < len(cmd) && cmd[i+1] == '&'):
			flush(true)
			if (c == '|' || c == '&') && i+1 < len(cmd) && cmd[i+1] == c {
				i++
			}
		default:
			tok.WriteByte(c)
		}
	}
	flush(true)
	return segs
}

func stripLeadingEnv(tokens []string) []string {
	i := 0
	if i < len(tokens) && filepath.Base(tokens[i]) == "env" {
		i++
	}
	for i < len(tokens) && strings.IndexByte(tokens[i], '=') > 0 && !strings.HasPrefix(tokens[i], "-") {
		i++
	}
	return tokens[i:]
}

func parseGitSubcommand(tokens []string) (string, []string, bool) {
	if len(tokens) < 2 || strings.ToLower(filepath.Base(tokens[0])) != "git" {
		return "", nil, false
	}
	i := 1
	for i < len(tokens) {
		tok := tokens[i]
		if !strings.HasPrefix(tok, "-") {
			return strings.ToLower(tok), tokens[i+1:], true
		}
		if slices.Contains([]string{"-C", "-c", "--git-dir", "--work-tree", "--namespace"}, tok) {
			i += 2
			continue
		}
		i++
	}
	return "", nil, false
}

func extractRevertTargetsForSubcommand(sub string, args []string) []string {
	switch sub {
	case "restore":
		return extractGitRestoreTargets(args)
	case "checkout":
		idx := slices.Index(args, "--")
		if idx < 0 || idx+1 >= len(args) {
			return nil
		}
		return args[idx+1:]
	case "reset":
		if slices.Contains(args, "--hard") {
			return []string{"."}
		}
	}
	return nil
}

func extractGitRestoreTargets(args []string) []string {
	var stagedOnly, worktreeFlag, afterDash bool
	var targets []string
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if afterDash {
			targets = append(targets, tok)
			continue
		}
		if tok == "--" {
			afterDash = true
			continue
		}
		if tok == "--staged" || tok == "-S" {
			stagedOnly = true
			continue
		}
		if tok == "--worktree" || tok == "-W" {
			worktreeFlag = true
			continue
		}
		if tok == "-s" || tok == "--source" {
			i++
			continue
		}
		if strings.HasPrefix(tok, "-") {
			continue
		}
		targets = append(targets, tok)
	}
	if stagedOnly && !worktreeFlag {
		return nil
	}
	return targets
}
