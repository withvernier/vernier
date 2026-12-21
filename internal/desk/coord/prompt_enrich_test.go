package coord_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"vernier/internal/coordinator"
	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
)

type fakeConventionRow struct {
	val string
	err error
}

func (r fakeConventionRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	if len(dest) == 1 {
		if sp, ok := dest[0].(*string); ok {
			*sp = r.val
			return nil
		}
	}
	return errors.New("unexpected scan target")
}

type fakePromptEnrichDB struct {
	conventionByRun map[int64]string
	conventionErr   error
	queriedRunID    int64
}

func (db *fakePromptEnrichDB) Exec(context.Context, string, ...interface{}) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, errors.New("unexpected exec")
}

func (db *fakePromptEnrichDB) Query(context.Context, string, ...interface{}) (pgx.Rows, error) {
	return nil, errors.New("unexpected query")
}

func (db *fakePromptEnrichDB) CopyFrom(context.Context, pgx.Identifier, []string, pgx.CopyFromSource) (int64, error) {
	return 0, errors.New("unexpected copy")
}

func (db *fakePromptEnrichDB) QueryRow(_ context.Context, sql string, args ...interface{}) pgx.Row {
	if strings.Contains(sql, "SELECT convention_block") {
		if len(args) == 1 {
			if id, ok := args[0].(int64); ok {
				db.queriedRunID = id
				if db.conventionErr != nil {
					return fakeConventionRow{err: db.conventionErr}
				}
				return fakeConventionRow{val: db.conventionByRun[id]}
			}
		}
	}
	return fakeConventionRow{err: pgx.ErrNoRows}
}

func TestBuildEnrichedPromptInputLoadsWaveConventionBlock(t *testing.T) {
	t.Parallel()
	const conv = "## Wave Shared Convention Block\n- Task: VRN-827\n- Workers: 2"
	rawState := json.RawMessage(`{"rev": 77, "tasks": [{"id": "task-1", "parts": [{"key": "R1", "text": "Implement feature", "required_checks": ["go test"]}]}]}`)
	dispatch := coordinator.Dispatch{
		TaskKey:     "VRN-827",
		TaskTitle:   "Wave convention delivery",
		PartKey:     "R1",
		PlanVersion: 1,
		Paths:       []string{"internal/desk/coord/prompt_enrich.go"},
	}

	t.Run("loads and trims convention block for workRunID", func(t *testing.T) {
		db := &fakePromptEnrichDB{conventionByRun: map[int64]string{42: "\n  " + conv + "  \n"}}
		got := coord.BuildEnrichedPromptInput(t.Context(), rawState, dbgen.New(db), dispatch, "task-1", 42, "w1", t.TempDir(), "wave/1", "main")
		if db.queriedRunID != 42 {
			t.Fatalf("queriedRunID = %d, want 42", db.queriedRunID)
		}
		if got.WaveConventionBlock != conv {
			t.Fatalf("WaveConventionBlock = %q, want %q", got.WaveConventionBlock, conv)
		}
		if got.DeskRev != 77 || got.Criterion != "Implement feature" {
			t.Fatalf("unexpected enriched fields: %+v", got)
		}
	})

	t.Run("best-effort ignores lookup error", func(t *testing.T) {
		db := &fakePromptEnrichDB{conventionErr: pgx.ErrNoRows}
		got := coord.BuildEnrichedPromptInput(t.Context(), rawState, dbgen.New(db), dispatch, "task-1", 99, "w1", t.TempDir(), "wave/1", "main")
		if got.WaveConventionBlock != "" {
			t.Fatalf("expected empty WaveConventionBlock on error, got %q", got.WaveConventionBlock)
		}
		if got.DeskRev != 77 || got.Criterion != "Implement feature" {
			t.Fatalf("prompt enrichment must succeed on convention lookup error: %+v", got)
		}
	})

	t.Run("skips lookup when workRunID is zero or queries nil", func(t *testing.T) {
		db := &fakePromptEnrichDB{conventionByRun: map[int64]string{0: conv}}
		gotZero := coord.BuildEnrichedPromptInput(t.Context(), rawState, dbgen.New(db), dispatch, "task-1", 0, "w1", t.TempDir(), "wave/1", "main")
		if db.queriedRunID != 0 || gotZero.WaveConventionBlock != "" {
			t.Fatalf("expected no convention lookup for runID=0, got %q", gotZero.WaveConventionBlock)
		}
		gotNil := coord.BuildEnrichedPromptInput(t.Context(), rawState, nil, dispatch, "task-1", 42, "w1", t.TempDir(), "wave/1", "main")
		if gotNil.WaveConventionBlock != "" {
			t.Fatalf("expected empty WaveConventionBlock for nil queries, got %q", gotNil.WaveConventionBlock)
		}
	})
}
