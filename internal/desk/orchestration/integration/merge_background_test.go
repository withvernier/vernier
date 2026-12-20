package integration

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/core/action"
	"vernier/internal/security"
)

type stubMergeCommands struct {
	reserve func(ctx context.Context, actor, id string, payload MergeRequest, running bool) (*MergeResponse, error)
}

func (s stubMergeCommands) ReserveMerge(ctx context.Context, actor, id string, payload MergeRequest, running bool) (*MergeResponse, error) {
	return s.reserve(ctx, actor, id, payload, running)
}
func (s stubMergeCommands) RunReservedMerge(context.Context, string, func() (MergeResponse, bool, error)) {
}
func (s stubMergeCommands) ReceiveOOB(context.Context, pgx.Tx, action.Command, string, []security.AuditFinding) (int64, error) {
	return 0, nil
}
func (s stubMergeCommands) ReceiveConflict(context.Context, pgx.Tx, action.Command, string, string) error {
	return nil
}

func TestQueueMergeReplaysCommandWithoutStartingWorker(t *testing.T) {
	w := &Worker{}
	input := MergeRequest{CommandID: " review-1 ", Rev: 1, Repo: "project", Target: "main", TargetHead: "base", Source: "topic", SHA: "tip", Confirm: true}
	calls := 0
	service := &Service{Worker: w, Commands: Commands{
		MergeCommandStore: stubMergeCommands{
			reserve: func(ctx context.Context, actor, id string, payload MergeRequest, running bool) (*MergeResponse, error) {
				calls++
				expected := input
				expected.CommandID = ""
				if actor != "operator" || id != "review-1" || payload != expected || running {
					t.Fatalf("unexpected reservation: %q %q %+v running=%v", actor, id, payload, running)
				}
				return &MergeResponse{Merged: true, Verified: true}, nil
			},
		},
	}}
	got, err := service.QueueMerge(t.Context(), "operator", input)
	if err != nil || !got.Merged || !got.Verified || got.Pending || w.id != "" || w.done != nil {
		t.Fatalf("replayed merge started a new operation: %+v, %v", got, err)
	}
	w.Close()
	if _, err := service.QueueMerge(t.Context(), "operator", input); err == nil || calls != 1 {
		t.Fatalf("closed worker accepted reservation: calls=%d err=%v", calls, err)
	}
}

func TestQueueMergeRejectsCompetingCommandBeforeReservation(t *testing.T) {
	service := &Service{Worker: &Worker{id: "in-progress"}}
	input := MergeRequest{CommandID: "another", Rev: 1, Repo: "project", Target: "main", TargetHead: "base", Source: "topic", SHA: "tip", Confirm: true}
	if _, err := service.QueueMerge(t.Context(), "operator", input); err == nil {
		t.Fatal("second merge admitted while another command was running")
	}
}

func TestDerivedCommandTimeoutIsProjectLocal(t *testing.T) {
	var first, second Worker
	first.SetDerivedCommandTimeout(time.Second)
	if first.commandTimeout() != time.Second || second.commandTimeout() != DefaultDerivedCommandTimeout {
		t.Fatal("derived budget was not isolated to its worker")
	}
	first.SetDerivedCommandTimeout(0)
	if first.commandTimeout() != DefaultDerivedCommandTimeout {
		t.Fatal("default command budget was not restored")
	}
}
