package revision

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/core/action"
	"vernier/internal/desk/dbgen"
)

type stubReviewRow struct {
	dbgen.DBTX
	owner string
	err   error
}

func (r stubReviewRow) QueryRow(context.Context, string, ...any) pgx.Row { return r }

func (r stubReviewRow) Scan(args ...any) error {
	if r.err != nil {
		return r.err
	}
	*args[0].(*string) = r.owner
	return nil
}

func TestCheckSingleReviewRev(t *testing.T) {
	dbErr := errors.New("temporary read error")
	cases := []struct {
		name      string
		task      string
		owner     string
		updated   int64
		readErr   error
		wantErr   error
		wantStale bool
	}{
		{
			name:    "approve ok",
			task:    "task-a",
			owner:   "task-a",
			updated: 4,
		},
		{
			name:      "task updated after snapshot rev",
			task:      "",
			owner:     "task-a",
			updated:   6,
			wantErr:   stale,
			wantStale: true,
		},
		{
			name:      "caller task mismatch",
			task:      "task-b",
			owner:     "task-a",
			updated:   4,
			wantErr:   stale,
			wantStale: true,
		},
		{
			name:      "missing inbox row",
			task:      "task-a",
			updated:   4,
			readErr:   pgx.ErrNoRows,
			wantErr:   stale,
			wantStale: true,
		},
		{
			name:    "read error distinct from stale",
			task:    "task-a",
			updated: 4,
			readErr: dbErr,
			wantErr: dbErr,
		},
		{
			name:      "other owner",
			task:      "task-a",
			owner:     "task-b",
			updated:   4,
			wantErr:   stale,
			wantStale: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			q := dbgen.New(stubReviewRow{owner: tc.owner, err: tc.readErr})
			c := Command{Action: "approve", Task: tc.task, ID: 1, Rev: 5}
			err := checkSingleReviewRev(t.Context(), q, c, []string{"task-a"}, tc.updated, 7)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("got %v, want %v", err, tc.wantErr)
			}
			if !tc.wantStale && errors.Is(err, stale) {
				t.Fatalf("got stale error %v, want non-stale %v", err, tc.wantErr)
			}
		})
	}
}

type stubFuncRow func(args ...any) error

func (f stubFuncRow) Scan(args ...any) error { return f(args...) }

type stubQueryDB struct {
	dbgen.DBTX
	calls    []string
	handlers map[string]func(args []any) pgx.Row
}

func (s *stubQueryDB) QueryRow(_ context.Context, query string, args ...any) pgx.Row {
	name := parseQueryName(query)
	s.calls = append(s.calls, name)
	if fn, ok := s.handlers[name]; ok {
		return fn(args)
	}
	return stubFuncRow(func(...any) error { return pgx.ErrNoRows })
}

func parseQueryName(query string) string {
	line, _, _ := strings.Cut(query, "\n")
	if _, rest, ok := strings.Cut(line, "-- name: "); ok {
		name, _, _ := strings.Cut(rest, " ")
		return strings.TrimSpace(name)
	}
	return strings.TrimSpace(line)
}

func stringRow(val string, err error) pgx.Row {
	return stubFuncRow(func(dest ...any) error {
		if err != nil {
			return err
		}
		*dest[0].(*string) = val
		return nil
	})
}

func pendingLetterRow(title string, priv bool, err error) pgx.Row {
	return stubFuncRow(func(dest ...any) error {
		if err != nil {
			return err
		}
		*dest[0].(*string) = title
		*dest[1].(*bool) = priv
		return nil
	})
}

type singleActionRevCase struct {
	name    string
	cmd     Command
	locked  []string
	updated int64
	global  int64
	db      map[string]func([]any) pgx.Row
	wantErr error
}

func runSingleActionRevCases(t *testing.T, cases []singleActionRevCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			q := dbgen.New(&stubQueryDB{handlers: tc.db})
			err := checkSingleActionRev(t.Context(), q, tc.cmd, tc.locked, tc.updated, tc.global)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("got %v, want %v", err, tc.wantErr)
			}
			if tc.wantErr != stale && errors.Is(err, stale) {
				t.Fatalf("got unexpected stale error: %v", err)
			}
		})
	}
}

func TestCheckSingleActionRevAnswerAndCritical(t *testing.T) {
	const taskA = "11111111-1111-1111-1111-111111111111"
	const taskB = "22222222-2222-2222-2222-222222222222"
	dbErr := errors.New("db read failed")

	runSingleActionRevCases(t, []singleActionRevCase{
		{
			name:    "answer ok without caller task",
			cmd:     Command{Action: "answer", ID: 10, Rev: 5},
			locked:  []string{taskA},
			updated: 4, global: 7,
			db: map[string]func([]any) pgx.Row{"GetMessageTaskID": func([]any) pgx.Row { return stringRow(taskA, nil) }},
		},
		{
			name:    "answer ok with matching caller task",
			cmd:     Command{Action: "answer", ID: 10, Task: strings.ToUpper(taskA), Rev: 5},
			locked:  []string{taskA},
			updated: 5, global: 7,
			db: map[string]func([]any) pgx.Row{"GetMessageTaskID": func([]any) pgx.Row { return stringRow(taskA, nil) }},
		},
		{
			name:    "answer stale when task updated after rev",
			cmd:     Command{Action: "answer", ID: 10, Rev: 5},
			locked:  []string{taskA},
			updated: 6, global: 7,
			db:      map[string]func([]any) pgx.Row{"GetMessageTaskID": func([]any) pgx.Row { return stringRow(taskA, nil) }},
			wantErr: stale,
		},
		{
			name:    "answer stale on owner mismatch",
			cmd:     Command{Action: "answer", ID: 10, Rev: 5},
			locked:  []string{taskA},
			updated: 4, global: 7,
			db:      map[string]func([]any) pgx.Row{"GetMessageTaskID": func([]any) pgx.Row { return stringRow(taskB, nil) }},
			wantErr: stale,
		},
		{
			name:    "answer preserves db error",
			cmd:     Command{Action: "answer", ID: 10, Rev: 5},
			locked:  []string{taskA},
			updated: 4, global: 7,
			db:      map[string]func([]any) pgx.Row{"GetMessageTaskID": func([]any) pgx.Row { return stringRow("", dbErr) }},
			wantErr: dbErr,
		},
		{
			name:    "decide_critical ok",
			cmd:     Command{Action: "decide_critical", ID: 20, Task: taskA, Rev: 5},
			locked:  []string{taskA},
			updated: 4, global: 7,
			db: map[string]func([]any) pgx.Row{"GetCriticalRequestTaskID": func([]any) pgx.Row { return stringRow(taskA, nil) }},
		},
		{
			name:    "decide_critical short answer ok",
			cmd:     Command{Action: "decide_critical", ID: 20, Answer: "approve", Rev: 5},
			locked:  []string{taskA},
			updated: 4, global: 7,
			db: map[string]func([]any) pgx.Row{"GetCriticalRequestTaskID": func([]any) pgx.Row { return stringRow(taskA, nil) }},
		},
		{
			name:    "decide_critical stale on batch decisions",
			cmd:     Command{Action: "decide_critical", ID: 20, Task: taskA, Rev: 5, Decisions: []action.PartDecision{{ID: 1}}},
			locked:  []string{taskA},
			updated: 4, global: 7,
			wantErr: stale,
		},
		{
			name:    "decide_critical preserves db error",
			cmd:     Command{Action: "decide_critical", ID: 20, Task: taskA, Rev: 5},
			locked:  []string{taskA},
			updated: 4, global: 7,
			db:      map[string]func([]any) pgx.Row{"GetCriticalRequestTaskID": func([]any) pgx.Row { return stringRow("", dbErr) }},
			wantErr: dbErr,
		},
	})
}

func TestCheckSingleActionRevCloseAndTake(t *testing.T) {
	const taskA = "11111111-1111-1111-1111-111111111111"
	const taskB = "22222222-2222-2222-2222-222222222222"
	dbErr := errors.New("db read failed")

	runSingleActionRevCases(t, []singleActionRevCase{
		{
			name:    "close_task ok by uuid",
			cmd:     Command{Action: "close_task", Task: taskA, Rev: 5},
			locked:  []string{taskA},
			updated: 4, global: 7,
		},
		{
			name:    "close_task ok by VRN key",
			cmd:     Command{Action: "close_task", Task: "vrn-123", Rev: 5},
			locked:  []string{taskA},
			updated: 4, global: 7,
			db: map[string]func([]any) pgx.Row{"SubmitGetTaskIDByNumber": func([]any) pgx.Row { return stringRow(taskA, nil) }},
		},
		{
			name:    "close_task stale on VRN key mismatch",
			cmd:     Command{Action: "close_task", Task: "VRN-123", Rev: 5},
			locked:  []string{taskA},
			updated: 4, global: 7,
			db:      map[string]func([]any) pgx.Row{"SubmitGetTaskIDByNumber": func([]any) pgx.Row { return stringRow(taskB, nil) }},
			wantErr: stale,
		},
		{
			name:    "close_task stale on uuid mismatch",
			cmd:     Command{Action: "close_task", Task: taskB, Rev: 5},
			locked:  []string{taskA},
			updated: 4, global: 7,
			wantErr: stale,
		},
		{
			name:    "close_task preserves db error on VRN lookup",
			cmd:     Command{Action: "close_task", Task: "VRN-123", Rev: 5},
			locked:  []string{taskA},
			updated: 4, global: 7,
			db:      map[string]func([]any) pgx.Row{"SubmitGetTaskIDByNumber": func([]any) pgx.Row { return stringRow("", dbErr) }},
			wantErr: dbErr,
		},
		{
			name:    "take remains strict globalRev",
			cmd:     Command{Action: "take", ID: 30, Rev: 5},
			updated: 0, global: 7,
			db: map[string]func([]any) pgx.Row{
				"SubmitLockPendingLetter": func([]any) pgx.Row { return pendingLetterRow("Proposal", false, nil) },
			},
			wantErr: stale,
		},
	})
}

func TestCheckSingleActionRevStandaloneDismiss(t *testing.T) {
	const taskA = "11111111-1111-1111-1111-111111111111"
	dbErr := errors.New("lock read failed")
	pendingStandalone := map[string]func([]any) pgx.Row{
		"SubmitLockPendingLetter": func([]any) pgx.Row { return pendingLetterRow("Inbox", false, nil) },
		"GetMessageTaskID":        func([]any) pgx.Row { return stringRow("", pgx.ErrNoRows) },
	}

	runSingleActionRevCases(t, []singleActionRevCase{
		{
			name:   "dismiss standalone pending ok",
			cmd:    Command{Action: "dismiss", ID: 31, Rev: 5},
			global: 7, db: pendingStandalone,
		},
		{
			name:    "dismiss rejects zero rev",
			cmd:     Command{Action: "dismiss", ID: 31, Rev: 0},
			global:  7,
			db:      pendingStandalone,
			wantErr: stale,
		},
		{
			name:    "dismiss rejects caller task or locked tasks",
			cmd:     Command{Action: "dismiss", ID: 31, Task: taskA, Rev: 5},
			locked:  []string{taskA},
			updated: 4, global: 7,
			db:      pendingStandalone,
			wantErr: stale,
		},
		{
			name:   "dismiss rejects already resolved letter",
			cmd:    Command{Action: "dismiss", ID: 31, Rev: 5},
			global: 7,
			db: map[string]func([]any) pgx.Row{
				"SubmitLockPendingLetter": func([]any) pgx.Row { return pendingLetterRow("", false, pgx.ErrNoRows) },
			},
			wantErr: stale,
		},
		{
			name:   "dismiss rejects letter attached to task",
			cmd:    Command{Action: "dismiss", ID: 31, Rev: 5},
			global: 7,
			db: map[string]func([]any) pgx.Row{
				"SubmitLockPendingLetter": func([]any) pgx.Row { return pendingLetterRow("Linked", false, nil) },
				"GetMessageTaskID":        func([]any) pgx.Row { return stringRow(taskA, nil) },
			},
			wantErr: stale,
		},
		{
			name:   "dismiss preserves db error",
			cmd:    Command{Action: "dismiss", ID: 31, Rev: 5},
			global: 7,
			db: map[string]func([]any) pgx.Row{
				"SubmitLockPendingLetter": func([]any) pgx.Row { return pendingLetterRow("", false, dbErr) },
			},
			wantErr: dbErr,
		},
	})
}

func TestCheckSingleActionRevStandaloneLink(t *testing.T) {
	const taskA = "11111111-1111-1111-1111-111111111111"
	const taskB = "22222222-2222-2222-2222-222222222222"
	dbErr := errors.New("lock read failed")
	pendingStandalone := map[string]func([]any) pgx.Row{
		"SubmitLockPendingLetter": func([]any) pgx.Row { return pendingLetterRow("Inbox", false, nil) },
		"GetMessageTaskID":        func([]any) pgx.Row { return stringRow("", pgx.ErrNoRows) },
	}

	runSingleActionRevCases(t, []singleActionRevCase{
		{
			name:    "link standalone pending ok",
			cmd:     Command{Action: "link", ID: 32, Task: taskA, Rev: 5},
			locked:  []string{taskA},
			updated: 4, global: 7,
			db: pendingStandalone,
		},
		{
			name:    "link stale when target task changed",
			cmd:     Command{Action: "link", ID: 32, Task: taskA, Rev: 5},
			locked:  []string{taskA},
			updated: 6, global: 7,
			db:      pendingStandalone,
			wantErr: stale,
		},
		{
			name:    "link stale on caller task mismatch",
			cmd:     Command{Action: "link", ID: 32, Task: taskB, Rev: 5},
			locked:  []string{taskA},
			updated: 4, global: 7,
			db:      pendingStandalone,
			wantErr: stale,
		},
		{
			name:    "link rejects already attached letter",
			cmd:     Command{Action: "link", ID: 32, Task: taskA, Rev: 5},
			locked:  []string{taskA},
			updated: 4, global: 7,
			db: map[string]func([]any) pgx.Row{
				"SubmitLockPendingLetter": func([]any) pgx.Row { return pendingLetterRow("Inbox", false, nil) },
				"GetMessageTaskID":        func([]any) pgx.Row { return stringRow(taskB, nil) },
			},
			wantErr: stale,
		},
		{
			name:    "link preserves message lookup db error",
			cmd:     Command{Action: "link", ID: 32, Task: taskA, Rev: 5},
			locked:  []string{taskA},
			updated: 4, global: 7,
			db: map[string]func([]any) pgx.Row{
				"SubmitLockPendingLetter": func([]any) pgx.Row { return pendingLetterRow("Inbox", false, nil) },
				"GetMessageTaskID":        func([]any) pgx.Row { return stringRow("", dbErr) },
			},
			wantErr: dbErr,
		},
	})
}
