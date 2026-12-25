package revision

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
)

func TestRevFloorUnitChecks(t *testing.T) {
	t.Run("standalone proposal receive detection", func(t *testing.T) {
		if !isStandaloneProposalReceive(Command{Action: "receive"}, nil) {
			t.Fatal("expected bare receive to be standalone proposal")
		}
		if isStandaloneProposalReceive(Command{Action: "receive", Task: "task-1"}, nil) {
			t.Fatal("receive with task must not be standalone proposal")
		}
		if isStandaloneProposalReceive(Command{Action: "receive", ID: 42}, nil) {
			t.Fatal("reply receive with ID>0 must not be standalone proposal")
		}
		if isStandaloneProposalReceive(Command{Action: "receive"}, []string{"task-1"}) {
			t.Fatal("receive with pre-locked task must not be standalone proposal")
		}
		if isStandaloneProposalReceive(Command{Action: "create"}, nil) {
			t.Fatal("non-receive action must not be standalone proposal")
		}
		if !(&Locked{action: "create"}).allowsNewTask() || !(&Locked{action: "take"}).allowsNewTask() {
			t.Fatal("create and take must allow bumping newly created task")
		}
		if !(&Locked{action: "receive", standaloneProposal: true}).allowsNewTask() {
			t.Fatal("standalone proposal receive must allow bumping auto-accepted task")
		}
		if (&Locked{action: "receive"}).allowsNewTask() || (&Locked{action: "plan"}).allowsNewTask() {
			t.Fatal("non-standalone receive and plan must reject unlocked resultTask")
		}
	})

	t.Run("global action rev floor", func(t *testing.T) {
		cases := []struct {
			name      string
			cmd       Command
			locked    []string
			globalRev int64
			wantStale bool
		}{
			{"proposal older rev allowed", Command{Action: "receive", Rev: 5}, nil, 12, false},
			{"proposal exact rev allowed", Command{Action: "receive", Rev: 12}, nil, 12, false},
			{"proposal zero rev rejected", Command{Action: "receive", Rev: 0}, nil, 12, true},
			{"proposal negative rev rejected", Command{Action: "receive", Rev: -1}, nil, 12, true},
			{"proposal future rev rejected", Command{Action: "receive", Rev: 13}, nil, 12, true},
			{"reply receive requires exact rev", Command{Action: "receive", ID: 7, Rev: 11}, []string{"t1"}, 12, true},
			{"create requires exact rev", Command{Action: "create", Rev: 11}, nil, 12, true},
			{"create exact rev allowed", Command{Action: "create", Rev: 12}, nil, 12, false},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				err := checkGlobalActionRev(tc.cmd, tc.locked, tc.globalRev)
				if tc.wantStale && !errors.Is(err, stale) {
					t.Fatalf("got %v, want stale", err)
				}
				if !tc.wantStale && err != nil {
					t.Fatalf("got %v, want nil", err)
				}
			})
		}
	})

	t.Run("per-task rev floor without DB", func(t *testing.T) {
		ctx := context.Background()
		if err := checkActionRevFloor(ctx, nil, Command{Action: "start", Rev: 0}, 5, 10); !errors.Is(err, stale) {
			t.Fatalf("zero rev = %v, want stale", err)
		}
		if err := checkActionRevFloor(ctx, nil, Command{Action: "start", Rev: 11}, 5, 10); !errors.Is(err, stale) {
			t.Fatalf("future rev = %v, want stale", err)
		}
		if err := checkActionRevFloor(ctx, nil, Command{Action: "start", Rev: 7}, 5, 10); err != nil {
			t.Fatalf("rev >= itemUpdatedRev = %v, want nil", err)
		}
		if err := checkActionRevFloor(ctx, nil, Command{Action: "ask", Rev: 4}, 5, 10); !errors.Is(err, stale) {
			t.Fatalf("non-start/submit stale task rev = %v, want stale", err)
		}
	})
}

func itemRevRow(taskRev, updatedRev int64, err error) pgx.Row {
	return stubFuncRow(func(dest ...any) error {
		if err != nil {
			return err
		}
		*dest[0].(*int64) = taskRev
		*dest[1].(*int64) = updatedRev
		return nil
	})
}

func int64Row(val int64, err error) pgx.Row {
	return stubFuncRow(func(dest ...any) error {
		if err != nil {
			return err
		}
		*dest[0].(*int64) = val
		return nil
	})
}

func TestResolveMissingPreLockTasksAndAcquireRows(t *testing.T) {
	const taskA = "11111111-1111-1111-1111-111111111111"
	ctx := t.Context()

	t.Run("decide_critical short answer resolves and locks item before desk rev", func(t *testing.T) {
		stub := &stubQueryDB{handlers: map[string]func([]any) pgx.Row{
			"GetCriticalRequestTaskID": func([]any) pgx.Row { return stringRow(taskA, nil) },
			"LockItemRevForUpdate":     func([]any) pgx.Row { return itemRevRow(2, 4, nil) },
			"LockDeskRevForUpdate":     func([]any) pgx.Row { return int64Row(7, nil) },
		}}
		tasks, err := acquireRows(ctx, dbgen.New(stub), Command{Action: "decide_critical", ID: 9, Answer: "approve", Rev: 5}, false, nil, "")
		if err != nil {
			t.Fatalf("acquireRows = %v, want nil", err)
		}
		if !slices.Equal(tasks, []string{taskA}) {
			t.Fatalf("locked tasks = %v, want [%s]", tasks, taskA)
		}
		wantOrder := []string{"GetCriticalRequestTaskID", "LockItemRevForUpdate", "LockDeskRevForUpdate", "GetCriticalRequestTaskID"}
		if !slices.Equal(stub.calls, wantOrder) {
			t.Fatalf("query order = %v, want %v", stub.calls, wantOrder)
		}
	})

	t.Run("close_task VRN ref resolves and accepts per-item CAS", func(t *testing.T) {
		stub := &stubQueryDB{handlers: map[string]func([]any) pgx.Row{
			"SubmitGetTaskIDByNumber": func([]any) pgx.Row { return stringRow(taskA, nil) },
			"LockItemRevForUpdate":    func([]any) pgx.Row { return itemRevRow(3, 5, nil) },
			"LockDeskRevForUpdate":    func([]any) pgx.Row { return int64Row(9, nil) },
		}}
		tasks, err := acquireRows(ctx, dbgen.New(stub), Command{Action: "close_task", Task: "VRN-42", Rev: 5}, false, nil, "")
		if err != nil {
			t.Fatalf("acquireRows = %v, want nil", err)
		}
		if !slices.Equal(tasks, []string{taskA}) {
			t.Fatalf("locked tasks = %v, want [%s]", tasks, taskA)
		}
	})

	t.Run("standalone dismiss and link acquire cleanly while take stays strict", func(t *testing.T) {
		dismissStub := &stubQueryDB{handlers: map[string]func([]any) pgx.Row{
			"LockDeskRevForUpdate":    func([]any) pgx.Row { return int64Row(8, nil) },
			"SubmitLockPendingLetter": func([]any) pgx.Row { return pendingLetterRow("Mail", false, nil) },
			"GetMessageTaskID":        func([]any) pgx.Row { return stringRow("", pgx.ErrNoRows) },
		}}
		if tasks, err := acquireRows(ctx, dbgen.New(dismissStub), Command{Action: "dismiss", ID: 12, Rev: 5}, false, nil, ""); err != nil || len(tasks) != 0 {
			t.Fatalf("dismiss acquireRows = (%v, %v), want ([], nil)", tasks, err)
		}

		linkStub := &stubQueryDB{handlers: map[string]func([]any) pgx.Row{
			"LockItemRevForUpdate":    func([]any) pgx.Row { return itemRevRow(2, 4, nil) },
			"LockDeskRevForUpdate":    func([]any) pgx.Row { return int64Row(8, nil) },
			"SubmitLockPendingLetter": func([]any) pgx.Row { return pendingLetterRow("Mail", false, nil) },
			"GetMessageTaskID":        func([]any) pgx.Row { return stringRow("", pgx.ErrNoRows) },
		}}
		if tasks, err := acquireRows(ctx, dbgen.New(linkStub), Command{Action: "link", ID: 13, Task: taskA, Rev: 5}, false, nil, ""); err != nil || !slices.Equal(tasks, []string{taskA}) {
			t.Fatalf("link acquireRows = (%v, %v), want ([%s], nil)", tasks, err, taskA)
		}

		takeStub := &stubQueryDB{handlers: map[string]func([]any) pgx.Row{
			"LockDeskRevForUpdate":    func([]any) pgx.Row { return int64Row(8, nil) },
			"SubmitLockPendingLetter": func([]any) pgx.Row { return pendingLetterRow("Mail", false, nil) },
		}}
		if _, err := acquireRows(ctx, dbgen.New(takeStub), Command{Action: "take", ID: 14, Rev: 5}, false, nil, ""); !errors.Is(err, stale) {
			t.Fatalf("take acquireRows err = %v, want stale", err)
		}
	})

	t.Run("resolveMissingPreLockTasks preserves db error and ignores ErrNoRows", func(t *testing.T) {
		dbErr := errors.New("lookup failed")
		errStub := &stubQueryDB{handlers: map[string]func([]any) pgx.Row{
			"GetMessageTaskID": func([]any) pgx.Row { return stringRow("", dbErr) },
		}}
		if _, err := resolveMissingPreLockTasks(ctx, dbgen.New(errStub), Command{Action: "answer", ID: 5}, nil); !errors.Is(err, dbErr) {
			t.Fatalf("got %v, want %v", err, dbErr)
		}
		noRowsStub := &stubQueryDB{handlers: map[string]func([]any) pgx.Row{
			"GetMessageTaskID": func([]any) pgx.Row { return stringRow("", pgx.ErrNoRows) },
		}}
		got, err := resolveMissingPreLockTasks(ctx, dbgen.New(noRowsStub), Command{Action: "answer", ID: 5}, nil)
		if err != nil || len(got) != 0 {
			t.Fatalf("ErrNoRows got (%v, %v), want ([], nil)", got, err)
		}
	})
}
