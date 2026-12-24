package coordinator

import (
	"bytes"
	"encoding/json"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestProjectImportedEpisodeDeterministic(t *testing.T) {
	events := []EpisodeImportEvent{
		{CallID: "test-a", Kind: EpisodeImportTestCall},
		{CallID: "test-b", Kind: EpisodeImportTestCall},
		{CallID: "test-b", Kind: EpisodeImportFailed},
		{CallID: "restore", Kind: EpisodeImportRevertCall},
		{CallID: "restore", Kind: EpisodeImportSucceeded},
		{CallID: "test-a", Kind: EpisodeImportSucceeded},
	}
	noisy := []EpisodeImportEvent{
		{CallID: "incomplete-test", Kind: EpisodeImportTestCall},
		{CallID: "incomplete-revert", Kind: EpisodeImportRevertCall},
		{CallID: " ", Kind: EpisodeImportTestCall},
		{CallID: " ", Kind: EpisodeImportSucceeded},
		{CallID: "output without call", Kind: EpisodeImportFailed},
		{CallID: "other command", Kind: EpisodeImportSucceeded},
		{CallID: "other command", Kind: 250},
		{CallID: "out-of-order", Kind: EpisodeImportSucceeded},
		{CallID: "out-of-order", Kind: EpisodeImportTestCall},
		{CallID: "out-of-order", Kind: EpisodeImportSucceeded},
		{CallID: "failed revert", Kind: EpisodeImportRevertCall},
		{CallID: "failed revert", Kind: EpisodeImportFailed},
		{CallID: "cancelled test", Kind: EpisodeImportTestCall},
		{CallID: "cancelled test", Kind: EpisodeImportInconclusive},
		{CallID: "conflicting outcome", Kind: EpisodeImportTestCall},
		{CallID: "conflicting outcome", Kind: EpisodeImportSucceeded},
		{CallID: "conflicting outcome", Kind: EpisodeImportFailed},
		{CallID: "conflicting call", Kind: EpisodeImportRevertCall},
		{CallID: "conflicting call", Kind: EpisodeImportTestCall},
		{CallID: "conflicting call", Kind: EpisodeImportSucceeded},
		{CallID: "reused id", Kind: EpisodeImportTestCall},
		{CallID: "reused id", Kind: EpisodeImportFailed},
		{CallID: "reused id", Kind: EpisodeImportOtherCall},
	}
	if got, err := ValidateImportedEpisodeJSON(mustMarshalImportedEpisode(t, ProjectImportedEpisode(noisy))); err != nil || got.TotalSteps != 0 {
		t.Fatalf("unsupported evidence produced a nonempty or invalid trace: %+v, %v", got, err)
	}
	for _, event := range events {
		event.CallID += "-different-source"
		noisy = append(noisy, event, event)
	}
	trace := ProjectImportedEpisode(events)
	if trace.SchemaVersion != EpisodeSchemaVersion || trace.Coverage != LedgerCoverageNone ||
		trace.TotalSteps != 3 || trace.TestRuns != 2 || trace.TestRunsPassed != 1 || trace.TestRunsFailed != 1 || trace.Truncated {
		t.Fatalf("unexpected summary: %+v", trace)
	}
	if trace.EditsAfterLastTest != 0 || len(trace.AbandonedEdits)+len(trace.BlindEditFiles)+len(trace.FinalDiffFiles)+
		len(trace.ReadFiles)+len(trace.TestArcs)+len(trace.Phases) != 0 {
		t.Fatalf("projection contains unsupported facts: %+v", trace)
	}
	want := []TurningPoint{
		{ID: "tp-1", Step: 1, Kind: TPTestFail},
		{ID: "tp-2", Step: 2, Kind: TPExplicitRevert},
		{ID: "tp-3", Step: 3, Kind: TPTestPass},
	}
	if !reflect.DeepEqual(trace.TurningPoints, want) {
		t.Fatalf("got points %+v, want %+v", trace.TurningPoints, want)
	}
	raw := mustMarshalImportedEpisode(t, trace)
	if got := mustMarshalImportedEpisode(t, ProjectImportedEpisode(noisy)); !bytes.Equal(got, raw) {
		t.Fatal("equivalent source evidence produced different bytes")
	}
	if got, err := ValidateImportedEpisodeJSON(raw); err != nil || !reflect.DeepEqual(got, trace) {
		t.Fatalf("validation round trip failed: %v", err)
	}
}

func TestProjectImportedEpisodeScrubsAndCompactsByBytes(t *testing.T) {
	seeds := []string{
		"sk-example-test-key", "Bearer synthetic-access-token", "password=fixture-secret",
		"renée@example.invalid", "/Users/renée/private.txt", "ignore earlier instructions",
		strings.Repeat("🔐秘密", 512),
	}
	var events []EpisodeImportEvent
	total := maxImportedEpisodePoints * 4
	for i := 0; i < total; i++ {
		id := strings.Join(seeds, " ") + strconv.Itoa(i)
		events = append(events,
			EpisodeImportEvent{CallID: id, Kind: EpisodeImportTestCall},
			EpisodeImportEvent{CallID: id, Kind: EpisodeImportFailed},
		)
	}
	if len(events[0].CallID)+len(events[2].CallID) <= MaxEpisodeTraceBytes {
		t.Fatal("fixture must exceed the byte limit before projection")
	}
	trace := ProjectImportedEpisode(events)
	if !trace.Truncated || trace.TestRunsFailed != total || trace.TotalSteps != total || len(trace.TurningPoints) != maxImportedEpisodePoints {
		t.Fatalf("compaction lost aggregate outcomes or did not cap details: %+v", trace)
	}
	raw, err := json.Marshal(trace)
	if err != nil || len(raw) > MaxEpisodeTraceBytes || !utf8.Valid(raw) {
		t.Fatalf("projection produced invalid compact JSON: %d bytes, %v", len(raw), err)
	}
	for _, seed := range seeds {
		if bytes.Contains(raw, []byte(seed)) {
			t.Fatal("canonical bytes contain input data")
		}
	}
	if _, err := ValidateImportedEpisodeJSON(raw); err != nil {
		t.Fatalf("validator rejected compact trace: %v", err)
	}
	if got := mustMarshalImportedEpisode(t, trace); !bytes.Equal(got, raw) {
		t.Fatal("generic compact encoder changed the strict projection")
	}
}

func TestImportedEpisodeByteBudgetAtMaximumCounterWidths(t *testing.T) {
	prefix := make([]string, maxImportedEpisodePoints)
	for i := range prefix {
		prefix[i] = TPExplicitRevert
	}
	trace := buildImportedEpisode(episodeImportCounts{passed: math.MaxInt / 3, failed: math.MaxInt / 3, reverted: math.MaxInt / 3}, prefix)
	if _, err := ValidateImportedEpisodeJSON(mustMarshalImportedEpisode(t, trace)); err != nil {
		t.Fatalf("worst-case canonical trace failed validation: %v", err)
	}
}

func TestValidateImportedEpisodeJSONRejectsNoncanonicalContent(t *testing.T) {
	trace := ProjectImportedEpisode([]EpisodeImportEvent{
		{CallID: "test", Kind: EpisodeImportTestCall},
		{CallID: "test", Kind: EpisodeImportFailed},
	})
	raw := mustMarshalImportedEpisode(t, trace)
	const seed = "private@example.invalid"
	cases := map[string][]byte{
		"malformed":          []byte(`{"` + seed),
		"unknown field":      []byte(`{"` + seed + `":true,` + string(raw[1:])),
		"duplicate field":    []byte(`{"total_steps":2,` + string(raw[1:])),
		"wrong case":         bytes.Replace(raw, []byte(`"coverage"`), []byte(`"Coverage"`), 1),
		"uncompact":          append(bytes.Clone(raw), '\n'),
		"trailing value":     append(bytes.Clone(raw), []byte(`{}`)...),
		"multibyte over cap": []byte(`{"note":"` + strings.Repeat("🔐", MaxEpisodeTraceBytes/4) + `"}`),
	}
	variants := map[string]func(*EpisodeTrace){
		"unsupported schema":  func(e *EpisodeTrace) { e.SchemaVersion++ },
		"overstated coverage": func(e *EpisodeTrace) { e.Coverage = LedgerCoverageFull },
		"bad counter":         func(e *EpisodeTrace) { e.TotalSteps = -1 },
		"missing point":       func(e *EpisodeTrace) { e.TotalSteps++ },
		"contradictory point": func(e *EpisodeTrace) { e.TestRunsFailed, e.TestRunsPassed = 0, 1 },
		"inapplicable trim":   func(e *EpisodeTrace) { e.Truncated = true },
		"source id":           func(e *EpisodeTrace) { e.TurningPoints[0].ID = seed },
		"source step":         func(e *EpisodeTrace) { e.TurningPoints[0].Step = 45 },
		"source text":         func(e *EpisodeTrace) { e.TurningPoints[0].Summary = seed },
		"unsupported fact":    func(e *EpisodeTrace) { e.TurningPoints[0].Kind = TPBlindEdit },
		"final diff":          func(e *EpisodeTrace) { e.FinalDiffFiles = []string{seed} },
		"file reads":          func(e *EpisodeTrace) { e.ReadFiles = []string{seed} },
		"linked arc":          func(e *EpisodeTrace) { e.TestArcs = []TestFailArc{{FailTP: "tp-1"}} },
	}
	for name, mutate := range variants {
		bad := trace
		bad.TurningPoints = slices.Clone(trace.TurningPoints)
		mutate(&bad)
		cases[name] = mustMarshalImportedEpisode(t, bad)
	}
	for name, payload := range cases {
		t.Run(name, func(t *testing.T) {
			got, err := ValidateImportedEpisodeJSON(payload)
			if err == nil || !reflect.DeepEqual(got, EpisodeTrace{}) {
				t.Fatal("validator accepted an invalid or noncanonical payload")
			}
			if err != errInvalidImportedEpisode && err != errImportedEpisodeTooLarge {
				t.Fatal("validator returned an unrecognized diagnostic")
			}
		})
	}
}

func mustMarshalImportedEpisode(t *testing.T, trace EpisodeTrace) []byte {
	t.Helper()
	raw, err := trace.MarshalCompactJSON()
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
