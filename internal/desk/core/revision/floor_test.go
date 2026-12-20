package revision

import (
	"context"

	"errors"
	"testing"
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
