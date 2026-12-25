package mail

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/reviewpolicy"
	"vernier/internal/gitcheck"
)

type summaryFixtureLetter struct {
	ID         int    `json:"id"`
	Thread     string `json:"thread"`
	Parent     int    `json:"parent"`
	Title      string `json:"title"`
	Status     string `json:"status"`
	Task       string `json:"task"`
	Provenance string `json:"provenance"`
	Sender     string `json:"sender"`
	CreatedAt  string `json:"created_at"`
	Body       string `json:"body"`
}

func buildLetterSummaryFixture(t *testing.T, count, bodyBytes int) json.RawMessage {
	t.Helper()
	body := strings.Repeat("x", bodyBytes)
	letters := make([]summaryFixtureLetter, count)
	for i := range letters {
		id := i + 1
		letters[i] = summaryFixtureLetter{
			ID:         id,
			Thread:     fmt.Sprintf("thread-%d", id%7),
			Parent:     id - 1,
			Title:      fmt.Sprintf("Letter %d", id),
			Status:     "accepted",
			Task:       "task-1",
			Provenance: "agent",
			Sender:     "Агент",
			CreatedAt:  "2026-12-22T00:00:00Z",
			Body:       body,
		}
	}
	raw, err := json.Marshal(struct {
		Tasks   []map[string]any       `json:"tasks"`
		Letters []summaryFixtureLetter `json:"letters"`
		Sources []map[string]any       `json:"sources"`
	}{
		Tasks: []map[string]any{
			{"id": "task-1", "number": 1, "state": "results_due"},
			{"id": "task-closed", "number": 2, "state": "closed"},
		},
		Letters: letters,
		Sources: []map[string]any{{"id": "src-1"}},
	})
	if err != nil {
		t.Fatalf("marshal fixture: %v", err)
	}
	return raw
}

func assertSummaryLettersOmitted(t *testing.T, label string, data json.RawMessage, wantCount int) {
	t.Helper()
	var doc struct {
		Tasks   []map[string]json.RawMessage `json:"tasks"`
		Letters []map[string]json.RawMessage `json:"letters"`
		Sources []json.RawMessage            `json:"sources"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("%s: unmarshal: %v", label, err)
	}
	if len(doc.Tasks) != 1 || jsonStringField(doc.Tasks[0], "id") != "task-1" {
		t.Fatalf("%s: expected only active task-1 kept and closed task omitted, got %d tasks", label, len(doc.Tasks))
	}
	if len(doc.Sources) != 0 {
		t.Fatalf("%s: expected sources omitted, got %d sources", label, len(doc.Sources))
	}
	if len(doc.Letters) != wantCount {
		t.Fatalf("%s: expected %d letters, got %d", label, wantCount, len(doc.Letters))
	}
	for i, letter := range doc.Letters {
		if _, hasBody := letter["body"]; hasBody {
			t.Fatalf("%s: letter[%d] leaked body field", label, i)
		}
		if i == 0 || i == wantCount-1 {
			assertLetterMetadata(t, label, letter, i+1)
		}
	}
}

func assertLetterMetadata(t *testing.T, label string, letter map[string]json.RawMessage, id int) {
	t.Helper()
	if got := jsonInt64Field(letter, "id"); got != int64(id) {
		t.Fatalf("%s: id = %d, want %d", label, got, id)
	}
	if got := jsonStringField(letter, "thread"); got != fmt.Sprintf("thread-%d", id%7) {
		t.Fatalf("%s: thread = %q, want thread-%d", label, got, id%7)
	}
	if got := jsonInt64Field(letter, "parent"); got != int64(id-1) {
		t.Fatalf("%s: parent = %d, want %d", label, got, id-1)
	}
	if got := jsonStringField(letter, "title"); got != fmt.Sprintf("Letter %d", id) {
		t.Fatalf("%s: title = %q, want Letter %d", label, got, id)
	}
	if got := jsonStringField(letter, "status"); got != "accepted" {
		t.Fatalf("%s: status = %q, want accepted", label, got)
	}
	if got := jsonStringField(letter, "task"); got != "task-1" {
		t.Fatalf("%s: task = %q, want task-1", label, got)
	}
	if got := jsonStringField(letter, "provenance"); got != "agent" {
		t.Fatalf("%s: provenance = %q, want agent", label, got)
	}
	if got := jsonStringField(letter, "sender"); got != "Агент" {
		t.Fatalf("%s: sender = %q, want Агент", label, got)
	}
	if got := jsonStringField(letter, "created_at"); got != "2026-12-22T00:00:00Z" {
		t.Fatalf("%s: created_at = %q, want 2026-12-22T00:00:00Z", label, got)
	}
}

func assertSummaryLettersWithBodies(t *testing.T, label string, data json.RawMessage, wantCount, wantBodyBytes int) {
	t.Helper()
	var doc struct {
		Tasks   []map[string]json.RawMessage `json:"tasks"`
		Letters []struct {
			Body *string `json:"body"`
		} `json:"letters"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("%s: unmarshal: %v", label, err)
	}
	if len(doc.Tasks) != 1 || jsonStringField(doc.Tasks[0], "id") != "task-1" {
		t.Fatalf("%s: expected only active task-1 kept and closed task omitted, got %d tasks", label, len(doc.Tasks))
	}
	if len(doc.Letters) != wantCount {
		t.Fatalf("%s: expected %d letters, got %d", label, wantCount, len(doc.Letters))
	}
	totalBodyBytes := 0
	for i, letter := range doc.Letters {
		if letter.Body == nil {
			t.Fatalf("%s: letter[%d] missing string body", label, i)
		}
		if len(*letter.Body) != wantBodyBytes {
			t.Fatalf("%s: letter[%d] body len = %d, want %d", label, i, len(*letter.Body), wantBodyBytes)
		}
		totalBodyBytes += len(*letter.Body)
	}
	if totalBodyBytes != wantCount*wantBodyBytes {
		t.Fatalf("%s: total body bytes = %d, want %d", label, totalBodyBytes, wantCount*wantBodyBytes)
	}
}

func TestProjectStateDataOmitLetterBodiesIndependentOfBodySize(t *testing.T) {
	counts := []int{0, 100, 1000, 5000}
	for _, n := range counts {
		t.Run(fmt.Sprintf("letters_%d", n), func(t *testing.T) {
			rawSmall := buildLetterSummaryFixture(t, n, 1024)
			rawLarge := buildLetterSummaryFixture(t, n, 8192)

			omitOpts := StateOptions{
				Mode:             StateModeSummary,
				ClosedLimit:      0,
				IncludeSources:   false,
				OmitLetterBodies: true,
			}
			outSmallOmit, err := projectStateData(rawSmall, omitOpts)
			if err != nil {
				t.Fatalf("project small omit: %v", err)
			}
			outLargeOmit, err := projectStateData(rawLarge, omitOpts)
			if err != nil {
				t.Fatalf("project large omit: %v", err)
			}
			if len(outSmallOmit) != len(outLargeOmit) {
				t.Fatalf("N=%d: OmitLetterBodies size grew with body length: 1024B=%d 8192B=%d", n, len(outSmallOmit), len(outLargeOmit))
			}
			assertSummaryLettersOmitted(t, fmt.Sprintf("N=%d/1024B/omit", n), outSmallOmit, n)
			assertSummaryLettersOmitted(t, fmt.Sprintf("N=%d/8192B/omit", n), outLargeOmit, n)

			// Second pass must be idempotent.
			secondPass, err := projectStateData(outSmallOmit, omitOpts)
			if err != nil {
				t.Fatalf("second project omit: %v", err)
			}
			if string(secondPass) != string(outSmallOmit) {
				t.Fatalf("N=%d: OmitLetterBodies projection is not idempotent", n)
			}

			// Default mode (OmitLetterBodies: false) keeps full bodies as before.
			defaultOpts := StateOptions{
				Mode:           StateModeSummary,
				ClosedLimit:    0,
				IncludeSources: false,
			}
			outSmallFull, err := projectStateData(rawSmall, defaultOpts)
			if err != nil {
				t.Fatalf("project small default: %v", err)
			}
			outLargeFull, err := projectStateData(rawLarge, defaultOpts)
			if err != nil {
				t.Fatalf("project large default: %v", err)
			}
			assertSummaryLettersWithBodies(t, fmt.Sprintf("N=%d/1024B/default", n), outSmallFull, n, 1024)
			assertSummaryLettersWithBodies(t, fmt.Sprintf("N=%d/8192B/default", n), outLargeFull, n, 8192)
			if n > 0 && len(outLargeFull) <= len(outSmallFull) {
				t.Fatalf("N=%d: expected default mode JSON to grow with body length: 1024B=%d 8192B=%d", n, len(outSmallFull), len(outLargeFull))
			}
			if n > 0 && len(outSmallOmit) >= len(outSmallFull) {
				t.Fatalf("N=%d: expected OmitLetterBodies JSON to be smaller than default: omit=%d default=%d", n, len(outSmallOmit), len(outSmallFull))
			}
		})
	}
}

type letterBodiesCacheSource struct {
	rev          atomic.Int64
	rawCalls     atomic.Int32
	summaryCalls atomic.Int32
	payload      json.RawMessage
}

func (s *letterBodiesCacheSource) Revision(context.Context) (int64, error) {
	return s.rev.Load(), nil
}

func (s *letterBodiesCacheSource) ReadRawState(context.Context) (json.RawMessage, error) {
	s.rawCalls.Add(1)
	return append(json.RawMessage(nil), s.payload...), nil
}

func (s *letterBodiesCacheSource) Metadata(context.Context) StateSnapshot {
	return StateSnapshot{}
}

func (s *letterBodiesCacheSource) Integrations(context.Context, json.RawMessage) []gitcheck.Integration {
	return nil
}

func (s *letterBodiesCacheSource) RiskPolicy() reviewpolicy.RiskPolicy {
	return reviewpolicy.RiskPolicy{}
}

type letterBodiesSummaryCacheSource struct {
	*letterBodiesCacheSource
}

func (s *letterBodiesSummaryCacheSource) ReadSummaryRawState(_ context.Context, _ StateOptions) (json.RawMessage, error) {
	s.summaryCalls.Add(1)
	// Simulates state_summary.sql which already omits closed tasks and sources but still returns letter bodies.
	return projectStateData(s.payload, StateOptions{
		Mode:           StateModeSummary,
		ClosedLimit:    0,
		IncludeSources: false,
	})
}

func verifyOmitLetterBodiesCacheSeparation(
	t *testing.T,
	ctx context.Context,
	state State,
	optsWithBodies StateOptions,
	optsWithoutBodies StateOptions,
	callCount func() int32,
) {
	t.Helper()

	snapFull1, err := state.SnapshotWithOptions(ctx, optsWithBodies)
	if err != nil {
		t.Fatalf("full snapshot 1: %v", err)
	}
	assertSummaryLettersWithBodies(t, "full1", snapFull1.Data, 12, 2048)
	if got := callCount(); got != 1 {
		t.Fatalf("expected 1 DB read after first full snapshot, got %d", got)
	}

	// Repeat with same options -> cache hit.
	snapFull2, err := state.SnapshotWithOptions(ctx, optsWithBodies)
	if err != nil {
		t.Fatalf("full snapshot 2: %v", err)
	}
	assertSummaryLettersWithBodies(t, "full2", snapFull2.Data, 12, 2048)
	if got := callCount(); got != 1 {
		t.Fatalf("expected cache hit for full snapshot, got %d DB reads", got)
	}

	// Same rev with OmitLetterBodies=true -> distinct cache key, misses cache once.
	snapOmit1, err := state.SnapshotWithOptions(ctx, optsWithoutBodies)
	if err != nil {
		t.Fatalf("omit snapshot 1: %v", err)
	}
	assertSummaryLettersOmitted(t, "omit1", snapOmit1.Data, 12)
	if got := callCount(); got != 2 {
		t.Fatalf("expected separate cache entry for OmitLetterBodies=true, got %d DB reads", got)
	}

	// Repeat OmitLetterBodies=true -> cache hit.
	snapOmit2, err := state.SnapshotWithOptions(ctx, optsWithoutBodies)
	if err != nil {
		t.Fatalf("omit snapshot 2: %v", err)
	}
	assertSummaryLettersOmitted(t, "omit2", snapOmit2.Data, 12)
	if got := callCount(); got != 2 {
		t.Fatalf("expected cache hit for OmitLetterBodies=true, got %d DB reads", got)
	}

	// Switching back to OmitLetterBodies=false on same rev -> still returns bodies from its own cache entry.
	snapFull3, err := state.SnapshotWithOptions(ctx, optsWithBodies)
	if err != nil {
		t.Fatalf("full snapshot 3: %v", err)
	}
	assertSummaryLettersWithBodies(t, "full3", snapFull3.Data, 12, 2048)
	if got := callCount(); got != 2 {
		t.Fatalf("expected cache hit switching back to OmitLetterBodies=false, got %d DB reads", got)
	}
}

func TestSnapshotWithOptionsCacheKeySeparatesOmitLetterBodies(t *testing.T) {
	payload := buildLetterSummaryFixture(t, 12, 2048)
	opCtx := deskkit.WithPrincipal(t.Context(), deskkit.Principal{Role: deskkit.RoleOperator})

	optsWithBodies := StateOptions{
		Mode:             StateModeSummary,
		ClosedLimit:      0,
		IncludeSources:   false,
		OmitLetterBodies: false,
	}
	optsWithoutBodies := StateOptions{
		Mode:             StateModeSummary,
		ClosedLimit:      0,
		IncludeSources:   false,
		OmitLetterBodies: true,
	}

	t.Run("summary_sql_source", func(t *testing.T) {
		base := &letterBodiesCacheSource{payload: payload}
		base.rev.Store(42)
		src := &letterBodiesSummaryCacheSource{letterBodiesCacheSource: base}
		state := State{Source: src, Enricher: &passThroughEnricher{}, Cache: NewStateCache()}
		verifyOmitLetterBodiesCacheSeparation(t, opCtx, state, optsWithBodies, optsWithoutBodies, base.summaryCalls.Load)
		if got := base.rawCalls.Load(); got != 0 {
			t.Fatalf("expected 0 raw calls when SummaryStateSource is implemented, got %d", got)
		}
	})

	t.Run("raw_fallback_source", func(t *testing.T) {
		src := &letterBodiesCacheSource{payload: payload}
		src.rev.Store(42)
		state := State{Source: src, Enricher: &passThroughEnricher{}, Cache: NewStateCache()}
		verifyOmitLetterBodiesCacheSeparation(t, opCtx, state, optsWithBodies, optsWithoutBodies, src.rawCalls.Load)
	})

	t.Run("concurrent_singleflight_isolation", func(t *testing.T) {
		keyFull := stateCacheKey{rev: 42, canSeePrivate: true, mode: StateModeSummary, closedLimit: 0, includeSources: false, omitLetterBodies: false}
		keyOmit := stateCacheKey{rev: 42, canSeePrivate: true, mode: StateModeSummary, closedLimit: 0, includeSources: false, omitLetterBodies: true}
		if keyFull.flightKey() == keyOmit.flightKey() {
			t.Fatalf("expected distinct flight keys, both were %q", keyFull.flightKey())
		}

		base := &letterBodiesCacheSource{payload: payload}
		base.rev.Store(42)
		src := &letterBodiesSummaryCacheSource{letterBodiesCacheSource: base}
		state := State{Source: src, Enricher: &passThroughEnricher{}, Cache: NewStateCache()}

		var wg sync.WaitGroup
		wg.Add(2)
		var fullSnap, omitSnap StateSnapshot
		var fullErr, omitErr error
		go func() {
			defer wg.Done()
			fullSnap, fullErr = state.SnapshotWithOptions(opCtx, optsWithBodies)
		}()
		go func() {
			defer wg.Done()
			omitSnap, omitErr = state.SnapshotWithOptions(opCtx, optsWithoutBodies)
		}()
		wg.Wait()
		if fullErr != nil || omitErr != nil {
			t.Fatalf("concurrent snapshots failed: full=%v omit=%v", fullErr, omitErr)
		}
		assertSummaryLettersWithBodies(t, "concurrent/full", fullSnap.Data, 12, 2048)
		assertSummaryLettersOmitted(t, "concurrent/omit", omitSnap.Data, 12)
	})
}
