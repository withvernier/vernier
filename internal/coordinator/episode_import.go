package coordinator

import (
	"bytes"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
)

// EpisodeImportEvent is adapter-classified evidence from one admitted session.
// CallID links records for one invocation and is discarded after projection.
type EpisodeImportEvent struct {
	CallID string
	Kind   EpisodeImportEventKind
}

// EpisodeImportEventKind describes a call or its recorded terminal result.
type EpisodeImportEventKind uint8

const (
	EpisodeImportTestCall EpisodeImportEventKind = iota + 1
	EpisodeImportRevertCall
	// OtherCall can mark an unsupported invocation so a conflicting use of its ID is rejected.
	EpisodeImportOtherCall
	// Success and failure require a recorded tool outcome. For test calls they
	// signify a recorded test pass or failure. Setup errors, cancellation, and
	// ambiguous exit status use Inconclusive.
	EpisodeImportSucceeded
	EpisodeImportFailed
	EpisodeImportInconclusive
)

// At most 80 points keeps the largest possible canonical trace within 8 KiB
// even at maximum counter widths. The prefix retains completion order and the
// counters include all linked outcomes.
const maxImportedEpisodePoints = 80

type episodeImportCall struct {
	call, result EpisodeImportEventKind
	ambiguous    bool
}

type episodeImportCounts struct {
	passed, failed, reverted int
}

// ProjectImportedEpisode projects a session's events in source order. The
// resulting trace can be sent using EpisodeTrace.MarshalCompactJSON.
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

// ValidateImportedEpisodeJSON checks the raw wire bytes before persistence.
// Rebuilding the projection checks the entire schema, including the absence
// of raw identifiers and detail fields. Errors never include input excerpts.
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
