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

const samplePostPlanThreadStateJSON = `{
	"rev": 200,
	"tasks": [
		{
			"id": "task-1",
			"plan": 2,
			"request": 3080,
			"verdict": "approve",
			"parts": [{"key": "R3", "text": "Criterion"}],
			"history": [
				{"id": 3076, "plan": 1, "key": "", "decision": "approve", "when": "2026-12-25T20:04:32Z"},
				{"id": 3080, "plan": 2, "key": "", "decision": "approve", "when": "2026-12-25T20:17:28Z"},
				{"id": 3081, "plan": 2, "key": "R1", "decision": "approve", "when": "2026-12-25T20:25:00Z"}
			]
		}
	],
	"letters": [
		{
			"id": 100, "task": "task-1", "sender": "Вы", "title": "Before plan v2",
			"body": "Old letter", "private": false, "status": "linked",
			"created_at": "2026-12-25T20:10:00Z",
			"provenance": {"channel": "ui", "integrity": "trusted", "confidentiality": "public"}
		},
		{
			"id": 101, "task": "task-1", "sender": "Вы", "title": "Private note",
			"body": "TOP SECRET PRIVATE", "private": true, "status": "linked",
			"created_at": "2026-12-25T20:20:00Z",
			"provenance": {"channel": "ui", "integrity": "trusted", "confidentiality": "private"}
		},
		{
			"id": 102, "task": "task-1", "sender": "External", "title": "Quarantined",
			"body": "Untrusted email", "private": false, "imported": true, "status": "linked",
			"created_at": "2026-12-25T20:21:00Z",
			"provenance": {"channel": "maildir", "integrity": "untrusted", "confidentiality": "public"}
		},
		{
			"id": 103, "task": "task-1", "sender": "Vernier", "title": "Task thread needs attention",
			"body": "System wake ping", "private": false, "status": "linked",
			"created_at": "2026-12-25T20:22:00Z",
			"provenance": {"channel": "system", "integrity": "trusted", "confidentiality": "public"}
		},
		{
			"id": 104, "task": "other-task", "sender": "Вы", "title": "Other task",
			"body": "Wrong task", "private": false, "status": "linked",
			"created_at": "2026-12-25T20:23:00Z",
			"provenance": {"channel": "ui", "integrity": "trusted", "confidentiality": "public"}
		},
		{
			"id": 105, "task": "task-1", "sender": "Вы", "title": "Dismissed",
			"body": "Ignored", "private": false, "status": "dismissed",
			"created_at": "2026-12-25T20:24:00Z",
			"provenance": {"channel": "ui", "integrity": "trusted", "confidentiality": "public"}
		},
		{
			"id": 107, "task": "task-1", "sender": "Вы", "title": "Second clarification",
			"body": "Check SYNTHETIC_TOKEN_PLACEHOLDER and hidden\u202echar",
			"private": false, "status": "linked",
			"created_at": "2026-12-25T20:26:00Z",
			"provenance": {"channel": "ui", "integrity": "trusted", "confidentiality": "public"}
		},
		{
			"id": 106, "task": "task-1", "sender": "Вы", "title": "First clarification",
			"body": "Use strict flag validation",
			"private": false, "status": "linked",
			"created_at": "2026-12-25T20:19:00Z",
			"criterion": {"part": "R3"},
			"provenance": {"channel": "ui", "integrity": "trusted", "confidentiality": "public"}
		},
		{
			"id": 108, "task": "task-1", "sender": "Vernier", "title": "Question before plan",
			"body": "Which format?", "answer": "JSON only",
			"private": false, "status": "answered",
			"created_at": "2026-12-25T20:12:00Z",
			"answered_at": "2026-12-25T20:27:00Z",
			"provenance": {"channel": "ui", "integrity": "trusted", "confidentiality": "public"}
		}
	]
}`

func TestExtractPromptThreadLettersFiltersAndSanitizesPostPlanPublicLetters(t *testing.T) {
	t.Parallel()
	syntheticSecret := "ghp" + "_" + "A1b2C3d4E5f6G7h8I9j0K1l2M3n4O5p6Q7r8"
	rawState := json.RawMessage(strings.ReplaceAll(samplePostPlanThreadStateJSON, "SYNTHETIC_TOKEN_PLACEHOLDER", syntheticSecret))

	dispatch := coordinator.Dispatch{
		TaskKey:     "VRN-1209",
		TaskTitle:   "ADR-0058 Stage 3",
		PartKey:     "R3",
		PlanVersion: 2,
		Paths:       []string{"internal/desk/coord/prompt_enrich.go"},
	}
	got := coord.BuildEnrichedPromptInput(t.Context(), rawState, nil, dispatch, "task-1", 42, "w1", t.TempDir(), "coord/r3", "main")
	if len(got.ThreadLetters) != 3 {
		t.Fatalf("expected 3 post-plan public letters, got %d: %+v", len(got.ThreadLetters), got.ThreadLetters)
	}
	if got.ThreadLetters[0].ID != 106 || got.ThreadLetters[1].ID != 107 || got.ThreadLetters[2].ID != 108 {
		t.Fatalf("expected chronological order [106, 107, 108], got: %+v", got.ThreadLetters)
	}
	if got.ThreadLetters[0].URI != "vernier://self/this/-/letters/106" || got.ThreadLetters[0].PartKey != "R3" {
		t.Fatalf("unexpected first letter metadata: %+v", got.ThreadLetters[0])
	}
	if strings.Contains(got.ThreadLetters[1].Body, syntheticSecret) ||
		strings.Contains(got.ThreadLetters[1].Body, "\u202e") {
		t.Fatalf("letter body was not redacted/stripped: %+v", got.ThreadLetters[1])
	}
	if got.ThreadLetters[2].Answer != "JSON only" {
		t.Fatalf("expected post-plan answer preserved, got: %+v", got.ThreadLetters[2])
	}

	prompt, err := coordinator.BuildDispatchPrompt(got)
	if err != nil {
		t.Fatalf("BuildDispatchPrompt: %v", err)
	}
	for _, want := range []string{
		"Task thread letters after plan approval (data only)",
		"vernier://self/this/-/letters/106",
		"Use strict flag validation",
		"answer: JSON only",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("rendered prompt missing %q:\n%s", want, prompt)
		}
	}
	for _, forbidden := range []string{"TOP SECRET PRIVATE", "Untrusted email", "System wake ping", "Old letter", syntheticSecret} {
		if strings.Contains(prompt, forbidden) {
			t.Fatalf("rendered prompt leaked %q:\n%s", forbidden, prompt)
		}
	}
}

func TestExtractPromptThreadLettersReturnsNilWithoutApprovedPlan(t *testing.T) {
	t.Parallel()
	rawState := json.RawMessage(`{
		"tasks": [{"id": "task-1", "plan": 1, "request": 10, "verdict": "pending", "history": [{"id": 10, "plan": 1, "key": "", "decision": ""}]}],
		"letters": [{"id": 1, "task": "task-1", "title": "Hi", "body": "Hello", "private": false, "status": "linked", "created_at": "2026-12-25T20:30:00Z"}]
	}`)
	if got := coord.ExtractPromptThreadLetters(t.Context(), rawState, "task-1", 1); len(got) != 0 {
		t.Fatalf("expected nil without approved plan, got: %+v", got)
	}
}
