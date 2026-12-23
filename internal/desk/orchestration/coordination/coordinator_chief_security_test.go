package coordination_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/tmaxmax/go-sse"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/orchestration/coordination"
)

type chiefSecurityStream []coordination.StreamEvent

func (chiefSecurityStream) Publish(coordination.StreamEvent) {}

func (events chiefSecurityStream) Subscribe(_ context.Context, sub sse.Subscription) error {
	for _, ev := range events {
		raw, err := json.Marshal(ev)
		if err != nil {
			return err
		}
		msg := &sse.Message{Type: sse.Type("update")}
		msg.AppendData(string(raw))
		if err := sub.Client.Send(msg); err != nil {
			return err
		}
	}
	return nil
}

func TestChiefSecuritySSELetterPrivacy(t *testing.T) {
	f := newChiefFixture(t)
	ctx := t.Context()
	publicID := createPendingLetter(t, f, "Public letter", "Public body")
	privateID := createPendingLetter(t, f, "Private letter", "Private body")
	mustExec(t, ctx, f.app.db, `UPDATE letter SET private = true WHERE id = $1`, privateID)

	q := dbgen.New(f.app.db)
	if _, err := q.CoordinatorChiefUpdateSettings(ctx, dbgen.CoordinatorChiefUpdateSettingsParams{
		ChiefEnabled: false, ChiefProfile: "claude", IntakeProfile: "claude",
		CoalesceWindowMs: 60000, MaxTurnsPerSession: 20, InterventionBudgetPct: 15,
	}); err != nil {
		t.Fatal(err)
	}
	events := chiefSecurityStream{
		{Kind: "mail", Letter: privateID, Rev: 1},
		{Kind: "mail", Letter: privateID + 1000000, Rev: 2},
		{Kind: "revision", Rev: 3},
		// The final P0 event flushes immediately, which shows the subscription drained the earlier events.
		{Kind: "taint", Letter: publicID, Rev: 4},
	}
	original := f.app.coordination()
	host := original.Host
	host.EventStream = events
	svc := &coordination.Services{Workspace: original.Workspace, MergeService: original.MergeService, Host: host}
	t.Cleanup(svc.StopCoordinatorChief)
	chief := svc.ChiefEngine()
	chief.Start()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for {
		stats := chief.Coalescer().Stats()
		if stats.BatchesFlushed > 0 {
			if stats.EventsIngested != 2 {
				t.Fatalf("Chief ingested %d events, want the public letter and the letterless event", stats.EventsIngested)
			}
			return
		}
		select {
		case <-deadline.C:
			t.Fatalf("public marker never flushed, coalescer stats: %+v", stats)
		case <-tick.C:
		}
	}
}

type chiefSecurityBlockingAction struct {
	coordination.ActionExecutor
	started, resume chan struct{}
	calls           atomic.Int32
}

func (a *chiefSecurityBlockingAction) Change(ctx context.Context, cmd coordination.Command) (coordination.ActionResult, error) {
	if cmd.Action == "receive" && a.calls.Add(1) == 1 {
		close(a.started)
		<-a.resume
	}
	return a.ActionExecutor.Change(ctx, cmd)
}

func TestChiefSecuritySerializesCardDecisions(t *testing.T) {
	f := newChiefFixture(t)
	card := wakeSingleChiefCard(t, f, coordinator.ActionCardDraft{
		Kind: coordinator.CardKindHarnessImprovement, RiskLevel: coordinator.RiskLow,
		DedupeKey: "card-lock-test", Title: "One proposal", Rationale: []string{"Exercise card execution"},
		ProposedAction: json.RawMessage(`{"title":"One proposal","body":"This card should create only one proposal."}`),
	})
	svc := f.app.coordination()
	action := &chiefSecurityBlockingAction{
		ActionExecutor: svc.Actions.ActionExecutor, started: make(chan struct{}), resume: make(chan struct{}),
	}
	svc.Actions.ActionExecutor = action
	var requests sync.WaitGroup
	defer requests.Wait()
	resume := sync.OnceFunc(func() { close(action.resume) })
	defer resume()

	path := fmt.Sprintf("/api/coordinator/cards/%d/decide", card.ID)
	req := coordination.CoordinatorCardDecideRequest{Decision: "accept", ExpectedStateDigest: card.StateDigest}
	// A lock held by another PostgreSQL session must also block confirmation.
	conn, err := f.app.db.Acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	if _, err := conn.Exec(t.Context(), "SELECT pg_advisory_lock($1::bigint)", card.ID); err != nil {
		t.Fatal(err)
	}
	unlock := sync.OnceFunc(func() {
		if _, err := conn.Exec(context.Background(), "SELECT pg_advisory_unlock($1::bigint)", card.ID); err != nil {
			t.Errorf("unlock test session: %v", err)
		}
	})
	defer unlock()

	first := make(chan *httptest.ResponseRecorder, 1)
	second := make(chan *httptest.ResponseRecorder, 1)
	external := make(chan *httptest.ResponseRecorder, 1)
	requests.Go(func() { external <- f.doOperator(t, http.MethodPost, path, req) })
	select {
	case rec := <-external:
		if rec.Code != http.StatusConflict || action.calls.Load() != 0 {
			t.Fatalf("database lock must cause a conflict before execution, got %d %s", rec.Code, rec.Body.String())
		}
	case <-action.started:
		t.Fatal("execution began while another session held the card lock")
	case <-time.After(5 * time.Second):
		t.Fatal("card lock should fail fast when another session holds it")
	}
	unlock()

	requests.Go(func() { first <- f.doOperator(t, http.MethodPost, path, req) })
	select {
	case <-action.started:
	case rec := <-first:
		t.Fatalf("first confirmation returned before execution: %d %s", rec.Code, rec.Body.String())
	case <-time.After(5 * time.Second):
		t.Fatal("first confirmation did not reach execution")
	}
	requests.Go(func() { second <- f.doOperator(t, http.MethodPost, path, req) })
	if rec := chiefSecurityCardResponse(t, second); rec.Code != http.StatusConflict {
		t.Fatalf("concurrent confirmation = %d %s, want conflict", rec.Code, rec.Body.String())
	}
	resume()
	if rec := chiefSecurityCardResponse(t, first); rec.Code != http.StatusOK {
		t.Fatalf("first confirmation = %d %s, want success", rec.Code, rec.Body.String())
	}
	if calls := action.calls.Load(); calls != 1 {
		t.Fatalf("Contour 3 executed %d times, want one", calls)
	}
	var locked bool
	if err := conn.QueryRow(t.Context(), "SELECT pg_try_advisory_lock($1::bigint)", card.ID).Scan(&locked); err != nil || !locked {
		t.Fatalf("confirmation left the advisory lock held: acquired=%t, err=%v", locked, err)
	}
	if _, err := conn.Exec(t.Context(), "SELECT pg_advisory_unlock($1::bigint)", card.ID); err != nil {
		t.Fatal(err)
	}
}

func chiefSecurityCardResponse(t *testing.T, response <-chan *httptest.ResponseRecorder) *httptest.ResponseRecorder {
	t.Helper()
	select {
	case rec := <-response:
		return rec
	case <-time.After(5 * time.Second):
		t.Fatal("card confirmation did not return")
		return nil
	}
}

type chiefSecurityTaintFailure struct{}

func (chiefSecurityTaintFailure) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if ctx.Value(chiefSecurityTaintFailure{}) == true && strings.HasPrefix(data.SQL, "-- name: AutonomyHasTaskTaint ") {
		failed, cancel := context.WithCancel(ctx)
		cancel()
		return failed
	}
	return ctx
}

func (chiefSecurityTaintFailure) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func TestChiefSecurityTaintLookupFailure(t *testing.T) {
	for _, stage := range []string{"A1", "A2", "A3"} {
		t.Run(stage, func(t *testing.T) {
			f, _, taskID, taskKey := setupChiefGateFixture(t)
			ctx := t.Context()
			payload := chiefSecurityGatePayload(t, f, taskID, taskKey, stage)
			putAutonomySettings(t, f, coordination.CoordinatorAutonomyUpdateRequest{
				ControlLevel: strPtr(coordination.ControlLevelA3), AuditSamplePct: intPtr(0),
			})
			cfg := f.app.db.Config()
			cfg.ConnConfig.Tracer = chiefSecurityTaintFailure{}
			pool, err := pgxpool.NewWithConfig(ctx, cfg)
			if err != nil {
				t.Fatal(err)
			}
			original := f.app.coordination()
			workspace := original.Workspace
			workspace.DB = pool
			svc := &coordination.Services{
				Workspace: workspace, Actions: original.Actions,
				MergeService: original.MergeService, Host: original.Host,
			}
			t.Cleanup(func() {
				svc.StopCoordinatorChief()
				svc.StopCoordinatorIntake()
				svc.StopCoordinator()
				pool.Close()
			})
			wake := func(ctx context.Context, key string) coordination.CoordinatorActionCardView {
				t.Helper()
				svc.SetCoordinatorChiefExecutor(fakeGateDecisionExecutor(t, "Chief taint test", key, taskKey, "Decide gate", payload, nil))
				res, err := svc.ChiefEngine().Wake(ctx, coordination.CoordinatorChiefWakeRequest{Instruction: key})
				if err != nil || len(res.Cards) != 1 {
					t.Fatalf("wake %s: err=%v cards=%+v rejected=%v", key, err, res.Cards, res.RejectedCards)
				}
				return res.Cards[0]
			}

			failed := context.WithValue(ctx, chiefSecurityTaintFailure{}, true)
			card := wake(failed, "taint-query-failed")
			if card.Status != coordinator.CardStatusPending || !strings.Contains(card.DecisionNote, "IFC taint") {
				t.Fatalf("taint lookup failure must keep the card pending, got %+v", card)
			}
			if stage == "A3" {
				mustExec(t, ctx, f.app.db, `INSERT INTO work_run (task_id, plan_rev, part, root, branch, base_sha, tainted)
					VALUES ($1, 1, 'R1', '/tmp/chief-test', 'feat/one', 'test', true)`, taskID)
				card = wake(ctx, "taint-present")
				if card.Status != coordinator.CardStatusPending || !strings.Contains(card.DecisionNote, "IFC taint") {
					t.Fatalf("active taint at A3 must keep the card pending, got %+v", card)
				}
				mustExec(t, ctx, f.app.db, `DELETE FROM work_run WHERE task_id = $1`, taskID)
			}
			if card := wake(ctx, "taint-clear"); card.Status != coordinator.CardStatusAutoExecuted {
				t.Fatalf("successful clear taint lookup should allow autoexecution, got %+v", card)
			}
		})
	}
}

func chiefSecurityGatePayload(t *testing.T, f *mergeFixture, taskID, taskKey, stage string) coordinator.GateDecisionPayload {
	t.Helper()
	if stage == "A1" {
		question := postActionRes(t, f, Command{
			Action: "ask", Task: taskID, Title: "Output format", Body: "Select a format",
			Options: []string{"CSV", "JSON"}, RecommendedOption: "JSON", RecommendReason: "Typed output",
		})
		return coordinator.GateDecisionPayload{Gate: stage, Action: coordinator.GateActionAnswerQ, LetterID: question.Letter, Answer: "JSON"}
	}
	plan := postActionRes(t, f, Command{Action: "plan", Task: taskID, Rows: []Criteria{
		{Text: "Update documentation", Paths: []string{"docs/guide.md"}, RequiredChecks: []string{"unit"}},
	}})
	if stage == "A2" {
		return coordinator.GateDecisionPayload{Gate: stage, Action: coordinator.GateActionApprovePlan, RequestID: plan.Request}
	}
	postActionRes(t, f, Command{Action: "approve", ID: plan.Request, Body: "Approved"})
	critical := postActionRes(t, f, Command{
		Action: "critical", Task: taskID, Plan: 1, Part: "R1",
		Change: "Update the documentation contract", Body: "Requires critical approval",
	})
	return coordinator.GateDecisionPayload{Gate: stage, Action: coordinator.GateActionApproveCritical, LetterID: critical.Letter, TaskKey: taskKey}
}
