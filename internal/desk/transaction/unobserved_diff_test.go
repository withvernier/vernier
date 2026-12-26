package transaction_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/transaction"
	"vernier/internal/gitcheck/factsheet"
)

func TestSubmitUnobservedDiffBlocksFullCoverageAndLeavesRunOpen(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]
	baseSHA := f.git("rev-parse", "HEAD")

	taskID := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Unobserved diff submit guard"}, 200)
	f.post(t, Command{Action: "plan", Task: taskID, Rows: []Criteria{
		{Text: "Update observed and extra files", Paths: []string{"observed.go", "unobserved.go"}},
	}}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Request}, 200)

	runID := acceptedAction(t, postFeature(f.handler, Command{
		Rev: f.Rev, Action: "start", Task: taskID, Part: "R1",
		Root: repo.Path, Branch: "feat/one", SHA: baseSHA, Holder: "agent",
	})).Run
	f.read(t)

	writeRepoFile(t, repo.Path, "observed.go", "package demo\n\nfunc Observed() int { return 1 }\n")
	writeRepoFile(t, repo.Path, "unobserved.go", "package demo\n\nfunc Unobserved() int { return 2 }\n")
	f.git("add", "observed.go", "unobserved.go")
	f.git("commit", "-m", "feat: add observed and external edit")
	headSHA := f.git("rev-parse", "HEAD")

	origLedger := `{"coverage":"full","read_files":["observed.go"],"written_files":["observed.go"],"turning_points":[]}`
	seedRunTelemetryLedger(t, f, runID, taskID, "R1", "complete", origLedger)

	q := dbgen.New(f.app.db)
	hedwigBefore := transaction.LoadLiveHedwigSignals(t.Context(), q, "a2", time.Now().UTC())

	// Direct transaction call returns sentinel ErrUnobservedDiffBlocked and structured *UnobservedDiffError.
	_, directErr := f.app.change(t.Context(), Command{
		Rev: f.Rev, Action: "submit", Task: taskID, Part: "R1",
		Run: runID, Root: repo.Path, Branch: "feat/one",
		SHA: headSHA, Holder: "agent", Body: "Direct submit with unobserved diff",
	})
	var directUnobs *transaction.UnobservedDiffError
	if !errors.Is(directErr, transaction.ErrUnobservedDiffBlocked) || !errors.As(directErr, &directUnobs) {
		t.Fatalf("expected ErrUnobservedDiffBlocked / *UnobservedDiffError, got %T: %v", directErr, directErr)
	}
	if directUnobs.GetStatus() != http.StatusUnprocessableEntity || !slices.Equal(directUnobs.UnobservedPaths, []string{"unobserved.go"}) {
		t.Fatalf("unexpected direct UnobservedDiffError: %+v", directUnobs)
	}

	// HTTP submit without accept_unobserved returns structured HTTP 422.
	rec := postFeature(f.handler, Command{
		Rev: f.Rev, Action: "submit", Task: taskID, Part: "R1",
		Run: runID, Root: repo.Path, Branch: "feat/one",
		SHA: headSHA, Holder: "agent", Body: "Submit with unobserved diff",
	})
	assertUnobserved422(t, rec.Code, rec.Body.Bytes(), runID, "R1", []string{"unobserved.go"})

	// Run stays open; no review_request or test_guard failure persisted; EpisodeTrace & Hedwig untouched.
	assertRunOpenState(t, f, runID, true)
	assertResultRequestCount(t, f, taskID, "R1", 0)
	assertTestGuardOutcomeCount(t, f, runID, 0)
	assertTelemetryLedgerUnchanged(t, f, runID, origLedger)
	hedwigAfter := transaction.LoadLiveHedwigSignals(t.Context(), q, "a2", time.Now().UTC())
	if hedwigAfter != hedwigBefore {
		t.Fatalf("Hedwig signals changed on unobserved_diff block: before=%+v after=%+v", hedwigBefore, hedwigAfter)
	}

	// Because the run remained open, stopping/returning it succeeds cleanly.
	f.read(t)
	stopRec := postFeature(f.handler, Command{
		Rev: f.Rev, Action: "stop", Task: taskID, Part: "R1", Run: runID, Holder: "agent",
	})
	if stopRec.Code != http.StatusOK {
		t.Fatalf("expected open run to stop cleanly, got %d: %s", stopRec.Code, stopRec.Body.String())
	}
	assertRunOpenState(t, f, runID, false)
}

func TestSubmitUnobservedDiffOperatorAcceptRecordsHumanDirectWithoutPollutingTraceOrHedwig(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]
	baseSHA := f.git("rev-parse", "HEAD")

	taskID := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Operator accepts unobserved remainder"}, 200)
	f.post(t, Command{Action: "plan", Task: taskID, Rows: []Criteria{
		{Text: "Update observed and manual files", Paths: []string{"observed.go", "extra_a.go", "extra_b.go"}},
	}}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Request}, 200)

	runID := acceptedAction(t, postFeature(f.handler, Command{
		Rev: f.Rev, Action: "start", Task: taskID, Part: "R1",
		Root: repo.Path, Branch: "feat/one", SHA: baseSHA, Holder: "agent",
	})).Run
	f.read(t)

	writeRepoFile(t, repo.Path, "observed.go", "package demo\n\nfunc Observed() int { return 1 }\n")
	writeRepoFile(t, repo.Path, "extra_a.go", "package demo\n\nfunc ExtraA() int { return 2 }\n")
	writeRepoFile(t, repo.Path, "extra_b.go", "package demo\n\nfunc ExtraB() int { return 3 }\n")
	f.git("add", "observed.go", "extra_a.go", "extra_b.go")
	f.git("commit", "-m", "feat: observed plus two manual edits")
	headSHA := f.git("rev-parse", "HEAD")
	blobA := f.git("rev-parse", headSHA+":extra_a.go")
	blobB := f.git("rev-parse", headSHA+":extra_b.go")

	origLedger := `{"coverage":"full","read_files":["observed.go"],"written_files":["observed.go"],"blind_edit_files":[],"turning_points":[]}`
	seedRunTelemetryLedger(t, f, runID, taskID, "R1", "complete", origLedger)

	// 1. Agent (non-operator) cannot self-accept unobserved_diff -> HTTP 403, run remains open.
	agentCtx := deskkit.WithPrincipal(t.Context(), deskkit.Principal{
		Role: deskkit.RoleAgent, ID: "agent:worker", ActorID: "agent",
	})
	_, agentErr := f.app.change(agentCtx, Command{
		Rev: f.Rev, Action: "submit", Task: taskID, Part: "R1",
		Run: runID, Root: repo.Path, Branch: "feat/one",
		SHA: headSHA, Holder: "agent", Body: "Agent tries self-waiver",
		AcceptUnobserved: true,
	})
	if !isForbiddenError(agentErr) {
		t.Fatalf("expected HTTP 403 Forbidden for agent AcceptUnobserved, got %T: %v", agentErr, agentErr)
	}
	assertRunOpenState(t, f, runID, true)

	// 2. Partial accept_unobserved_paths covering only extra_a.go still blocks with extra_b.go remaining.
	partialRec := postFeature(f.handler, Command{
		Rev: f.Rev, Action: "submit", Task: taskID, Part: "R1",
		Run: runID, Root: repo.Path, Branch: "feat/one",
		SHA: headSHA, Holder: "agent", Body: "Partial accept",
		AcceptUnobserved:      true,
		AcceptUnobservedPaths: []string{"extra_a.go"},
	})
	assertUnobserved422(t, partialRec.Code, partialRec.Body.Bytes(), runID, "R1", []string{"extra_b.go"})
	assertRunOpenState(t, f, runID, true)

	// 3. Operator explicitly accepts remainder as human_direct -> HTTP 200, immutable audit log, no EpisodeTrace/Hedwig pollution.
	q := dbgen.New(f.app.db)
	hedwigBefore := transaction.LoadLiveHedwigSignals(t.Context(), q, "a2", time.Now().UTC())

	res := acceptedAction(t, postFeature(f.handler, Command{
		Rev: f.Rev, Action: "submit", Task: taskID, Part: "R1",
		Run: runID, Root: repo.Path, Branch: "feat/one",
		SHA: headSHA, Holder: "agent", Body: "Operator accepted manual edits",
		AcceptUnobserved: true,
	}))
	if res.Request <= 0 {
		t.Fatalf("expected review request id > 0, got %+v", res)
	}
	assertRunOpenState(t, f, runID, false)

	assertUnobservedAuditRow(t, q, res.Request, runID, "local", []string{"extra_a.go", "extra_b.go"}, map[string]string{
		"extra_a.go": blobA,
		"extra_b.go": blobB,
	})
	assertTelemetryLedgerUnchanged(t, f, runID, origLedger)
	hedwigAfter := transaction.LoadLiveHedwigSignals(t.Context(), q, "a2", time.Now().UTC())
	if hedwigAfter.RecentReturns != hedwigBefore.RecentReturns ||
		hedwigAfter.EvalFailures != hedwigBefore.EvalFailures ||
		hedwigAfter.TestGuardFindings != hedwigBefore.TestGuardFindings ||
		hedwigAfter.SpecTestConflicts != hedwigBefore.SpecTestConflicts {
		t.Fatalf("Hedwig reliability counters polluted: before=%+v after=%+v", hedwigBefore, hedwigAfter)
	}
}

func TestSubmitUnobservedDiffIncompleteCoverageAndLegacyLedgerDegradeHonestly(t *testing.T) {
	cases := []struct {
		name            string
		seedTelemetry   bool
		telemetryStatus string
		ledger          string
	}{
		{name: "no telemetry row", seedTelemetry: false},
		{name: "coverage none", seedTelemetry: true, telemetryStatus: "complete", ledger: `{"coverage":"none"}`},
		{name: "coverage partial", seedTelemetry: true, telemetryStatus: "complete", ledger: `{"coverage":"partial","written_files":[]}`},
		{name: "coverage partial_no_reads", seedTelemetry: true, telemetryStatus: "complete", ledger: `{"coverage":"partial_no_reads","written_files":[]}`},
		{name: "interrupted full ledger", seedTelemetry: true, telemetryStatus: "interrupted", ledger: `{"coverage":"full","written_files":[]}`},
		{name: "legacy counter-only full ledger", seedTelemetry: true, telemetryStatus: "complete", ledger: `{"schema_version":1,"coverage":"full","files_written":1,"write_ops":2}`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newProjectFixture(t)
			repo := f.app.repos[f.app.project]
			baseSHA := f.git("rev-parse", "HEAD")

			taskID := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Degrade: " + tc.name}, 200)
			f.post(t, Command{Action: "plan", Task: taskID, Rows: []Criteria{
				{Text: "Add file", Paths: []string{"file.go"}},
			}}, 200)
			f.post(t, Command{Action: "approve", ID: f.Tasks[0].Request}, 200)

			runID := acceptedAction(t, postFeature(f.handler, Command{
				Rev: f.Rev, Action: "start", Task: taskID, Part: "R1",
				Root: repo.Path, Branch: "feat/one", SHA: baseSHA, Holder: "agent",
			})).Run
			f.read(t)

			writeRepoFile(t, repo.Path, "file.go", "package demo\n\nfunc Degraded() int { return 1 }\n")
			f.git("add", "file.go")
			f.git("commit", "-m", "feat: degraded check")
			headSHA := f.git("rev-parse", "HEAD")

			if tc.seedTelemetry {
				seedRunTelemetryLedger(t, f, runID, taskID, "R1", tc.telemetryStatus, tc.ledger)
			}

			rec := postFeature(f.handler, Command{
				Rev: f.Rev, Action: "submit", Task: taskID, Part: "R1",
				Run: runID, Root: repo.Path, Branch: "feat/one",
				SHA: headSHA, Holder: "agent", Body: "Degraded submit should succeed",
			})
			acceptedAction(t, rec)
		})
	}
}

func TestSubmitUnobservedDiffCarriedOverBlindEditAndBlobMismatch(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]
	baseSHA := f.git("rev-parse", "HEAD")

	taskID := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Carried over, blind_edit, and blob mismatch"}, 200)
	f.post(t, Command{Action: "plan", Task: taskID, Rows: []Criteria{
		{Text: "Iterate files", Paths: []string{"keep.go", "blind.go", "snap.go", "human.go"}},
	}}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Request}, 200)

	// Iteration 1: submit keep.go cleanly (no telemetry -> degraded) and return to seed review_request_git_snapshot.
	run1 := acceptedAction(t, postFeature(f.handler, Command{
		Rev: f.Rev, Action: "start", Task: taskID, Part: "R1",
		Root: repo.Path, Branch: "feat/one", SHA: baseSHA, Holder: "agent",
	})).Run
	f.read(t)
	writeRepoFile(t, repo.Path, "keep.go", "package demo\n\nfunc Keep() int { return 1 }\n")
	f.git("add", "keep.go")
	f.git("commit", "-m", "feat: iter1")
	head1 := f.git("rev-parse", "HEAD")
	req1 := acceptedAction(t, postFeature(f.handler, Command{
		Rev: f.Rev, Action: "submit", Task: taskID, Part: "R1",
		Run: run1, Root: repo.Path, Branch: "feat/one",
		SHA: head1, Holder: "agent", Body: "Iter 1",
	})).Request
	f.read(t)
	f.post(t, Command{Action: "return", ID: req1, Body: "Add blind, snap, and human files"}, 200)

	// Iteration 2: keep.go unchanged (carried_over), blind.go via TPBlindEdit, human.go via confirmed human_direct, snap.go mismatched.
	f.git("reset", "--hard", baseSHA)
	run2 := acceptedAction(t, postFeature(f.handler, Command{
		Rev: f.Rev, Action: "start", Task: taskID, Part: "R1",
		Root: repo.Path, Branch: "feat/one", SHA: baseSHA, Holder: "agent",
	})).Run
	f.read(t)

	writeRepoFile(t, repo.Path, "keep.go", "package demo\n\nfunc Keep() int { return 1 }\n")
	writeRepoFile(t, repo.Path, "blind.go", "package demo\n\nfunc Blind() int { return 2 }\n")
	writeRepoFile(t, repo.Path, "human.go", "package demo\n\nfunc Human() int { return 4 }\n")
	writeRepoFile(t, repo.Path, "snap.go", "package demo\n\nfunc Snap() int { return 3 }\n")
	f.git("add", "keep.go", "blind.go", "human.go", "snap.go")
	f.git("commit", "-m", "feat: iter2")
	head2 := f.git("rev-parse", "HEAD")
	humanBlob := f.git("rev-parse", head2+":human.go")
	actualSnapBlob := f.git("rev-parse", head2+":snap.go")
	staleSnapBlob := strings.Repeat("c", 40)
	if staleSnapBlob == actualSnapBlob {
		staleSnapBlob = strings.Repeat("d", 40)
	}

	ledgerMismatch, err := json.Marshal(map[string]any{
		"coverage": "full",
		"episode_retrospective": map[string]any{
			"coverage": "full",
			"turning_points": []map[string]any{
				{"id": "tp-1", "kind": "blind_edit", "paths": []string{"blind.go"}},
			},
		},
		"write_blob_snapshots": []map[string]any{
			{"path": "snap.go", "new_blob_oid": staleSnapBlob, "origin_kind": "agent"},
		},
		"human_direct_edits": []map[string]any{
			{"path": "human.go", "new_blob_oid": humanBlob, "actor_id": "local"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	seedRunTelemetryLedger(t, f, run2, taskID, "R1", "complete", string(ledgerMismatch))

	// Only snap.go must be flagged as unobserved_diff.
	rec := postFeature(f.handler, Command{
		Rev: f.Rev, Action: "submit", Task: taskID, Part: "R1",
		Run: run2, Root: repo.Path, Branch: "feat/one",
		SHA: head2, Holder: "agent", Body: "Iter 2 mismatch",
	})
	assertUnobserved422(t, rec.Code, rec.Body.Bytes(), run2, "R1", []string{"snap.go"})

	// Accepting snap.go explicitly completes the submit.
	acceptedAction(t, postFeature(f.handler, Command{
		Rev: f.Rev, Action: "submit", Task: taskID, Part: "R1",
		Run: run2, Root: repo.Path, Branch: "feat/one",
		SHA: head2, Holder: "agent", Body: "Iter 2 accepted",
		AcceptUnobserved:      true,
		AcceptUnobservedPaths: []string{"snap.go"},
	}))
}

func TestSubmitUnobservedDiffCommandValidationAndMultiUserRBAC(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]
	baseSHA := f.git("rev-parse", "HEAD")

	taskID := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Validation & RBAC"}, 200)

	// Non-submit action with accept_unobserved -> HTTP 400.
	code, body := postCommandRaw(t, f.handler, Command{
		Rev: f.Rev, Action: "plan", Task: taskID,
		Rows:             []Criteria{{Text: "Test", Paths: []string{"a.go"}}},
		AcceptUnobserved: true,
	})
	if code != http.StatusBadRequest {
		t.Fatalf("expected HTTP 400 for accept_unobserved on plan, got %d: %s", code, body)
	}

	f.post(t, Command{Action: "plan", Task: taskID, Rows: []Criteria{
		{Text: "Update file", Paths: []string{"a.go"}},
	}}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Request}, 200)
	runID := acceptedAction(t, postFeature(f.handler, Command{
		Rev: f.Rev, Action: "start", Task: taskID, Part: "R1",
		Root: repo.Path, Branch: "feat/one", SHA: baseSHA, Holder: "agent",
	})).Run
	f.read(t)

	writeRepoFile(t, repo.Path, "a.go", "package demo\n\nfunc A() int { return 1 }\n")
	f.git("add", "a.go")
	f.git("commit", "-m", "feat: a.go")
	headSHA := f.git("rev-parse", "HEAD")
	blobA := f.git("rev-parse", headSHA+":a.go")
	seedRunTelemetryLedger(t, f, runID, taskID, "R1", "complete", `{"coverage":"full","written_files":[]}`)

	// accept_unobserved_paths without accept_unobserved=true -> HTTP 400.
	code, body = postCommandRaw(t, f.handler, Command{
		Rev: f.Rev, Action: "submit", Task: taskID, Part: "R1",
		Run: runID, Root: repo.Path, Branch: "feat/one",
		SHA: headSHA, Holder: "agent", Body: "Missing flag",
		AcceptUnobservedPaths: []string{"a.go"},
	})
	if code != http.StatusBadRequest {
		t.Fatalf("expected HTTP 400 without accept_unobserved=true, got %d: %s", code, body)
	}

	// Path traversal in accept_unobserved_paths -> HTTP 400.
	code, body = postCommandRaw(t, f.handler, Command{
		Rev: f.Rev, Action: "submit", Task: taskID, Part: "R1",
		Run: runID, Root: repo.Path, Branch: "feat/one",
		SHA: headSHA, Holder: "agent", Body: "Bad path",
		AcceptUnobserved:      true,
		AcceptUnobservedPaths: []string{"../escape.go"},
	})
	if code != http.StatusBadRequest {
		t.Fatalf("expected HTTP 400 for traversal path, got %d: %s", code, body)
	}

	// Remote member/viewer cannot accept unobserved_diff -> 403 Forbidden.
	for _, role := range []string{deskkit.ProjectRoleMember, deskkit.ProjectRoleViewer} {
		ctx := deskkit.WithPrincipal(t.Context(), deskkit.Principal{
			Role: deskkit.RoleOperator, ID: "user:bob", ActorID: "bob", ProjectRole: role,
		})
		_, err := f.app.change(ctx, Command{
			Rev: f.Rev, Action: "submit", Task: taskID, Part: "R1",
			Run: runID, Root: repo.Path, Branch: "feat/one",
			SHA: headSHA, Holder: "agent", Body: "Low-priv accept",
			AcceptUnobserved: true,
		})
		if !isForbiddenError(err) {
			t.Fatalf("expected Forbidden for role %q, got %T: %v", role, err, err)
		}
	}

	// Remote maintainer succeeds and records authenticated actor_id (ignoring spoofed Sender).
	maintainerCtx := deskkit.WithPrincipal(t.Context(), deskkit.Principal{
		Role: deskkit.RoleOperator, ID: "user:alice", ActorID: "alice", ProjectRole: deskkit.ProjectRoleMaintainer,
	})
	res, err := f.app.change(maintainerCtx, Command{
		Rev: f.Rev, Action: "submit", Task: taskID, Part: "R1",
		Run: runID, Root: repo.Path, Branch: "feat/one",
		SHA: headSHA, Holder: "agent", Sender: "spoofed-sender", Body: "Maintainer accepts",
		AcceptUnobserved: true,
	})
	if err != nil {
		t.Fatalf("expected maintainer accept_unobserved to succeed: %v", err)
	}
	assertUnobservedAuditRow(t, dbgen.New(f.app.db), res.Request, runID, "alice", []string{"a.go"}, map[string]string{"a.go": blobA})
}

func assertUnobserved422(t *testing.T, status int, body []byte, wantRun int64, wantPart string, wantPaths []string) {
	t.Helper()
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("expected HTTP 422 for unobserved_diff, got %d: %s", status, string(body))
	}
	var errResp transaction.UnobservedDiffError
	if err := json.Unmarshal(body, &errResp); err != nil {
		t.Fatalf("decode structured error: %v (%s)", err, string(body))
	}
	if errResp.Code != transaction.UnobservedDiffErrorCode ||
		errResp.Coverage != factsheet.CoverageFull ||
		errResp.Epistemic != factsheet.EpistemicObservedFact ||
		errResp.RunID != wantRun ||
		errResp.Part != wantPart ||
		!slices.Equal(errResp.UnobservedPaths, wantPaths) {
		t.Fatalf("unexpected structured error payload: %+v (want run=%d part=%s paths=%v)", errResp, wantRun, wantPart, wantPaths)
	}
}

func assertUnobservedAuditRow(
	t *testing.T,
	q *dbgen.Queries,
	requestID, runID int64,
	wantActor string,
	wantPaths []string,
	wantBlobs map[string]string,
) {
	t.Helper()
	auditRows, err := q.IdentityListRecentSecurityAuditLog(t.Context(), 10)
	if err != nil {
		t.Fatalf("IdentityListRecentSecurityAuditLog: %v", err)
	}
	var matched *dbgen.SecurityAuditLog
	for i := range auditRows {
		if auditRows[i].Action == transaction.UnobservedDiffAuditAction &&
			auditRows[i].TargetID == strconv.FormatInt(requestID, 10) {
			matched = &auditRows[i]
			break
		}
	}
	if matched == nil {
		t.Fatalf("expected %q audit row for request %d, got %+v", transaction.UnobservedDiffAuditAction, requestID, auditRows)
	}
	if matched.ActorID != wantActor || matched.Outcome != transaction.UnobservedDiffAuditOutcome {
		t.Fatalf("unexpected audit metadata: actor=%q outcome=%q (want actor=%q)", matched.ActorID, matched.Outcome, wantActor)
	}
	var detail transaction.UnobservedDiffAuditDetail
	if err := json.Unmarshal(matched.DetailJson, &detail); err != nil {
		t.Fatalf("unmarshal audit detail: %v", err)
	}
	if detail.Origin != "human_direct" || detail.ActorKind != "operator" ||
		detail.RunID != runID || detail.RequestID != requestID ||
		!slices.Equal(detail.AcceptedPaths, wantPaths) {
		t.Fatalf("unexpected audit detail: %+v", detail)
	}
	for p, oid := range wantBlobs {
		if detail.AcceptedBlobs[p] != oid {
			t.Fatalf("audit blob[%s] = %q, want %q", p, detail.AcceptedBlobs[p], oid)
		}
	}
}

func seedRunTelemetryLedger(t *testing.T, f *projectFixture, runID int64, taskID, part, status, ledger string) {
	t.Helper()
	if _, err := dbgen.New(f.app.db).ZoneInsertTelemetry(t.Context(), dbgen.ZoneInsertTelemetryParams{
		RunID:           runID,
		TaskID:          taskID,
		Part:            part,
		Model:           "test-model",
		ActorKind:       "worker",
		TelemetryStatus: status,
		Ledger:          json.RawMessage(ledger),
	}); err != nil {
		t.Fatalf("ZoneInsertTelemetry: %v", err)
	}
}

func assertRunOpenState(t *testing.T, f *projectFixture, runID int64, wantOpen bool) {
	t.Helper()
	var open bool
	if err := f.app.db.QueryRow(t.Context(), `SELECT ended_at IS NULL FROM work_run WHERE id = $1`, runID).Scan(&open); err != nil {
		t.Fatalf("query work_run(%d): %v", runID, err)
	}
	if open != wantOpen {
		t.Fatalf("work_run(%d) open=%v, want %v", runID, open, wantOpen)
	}
}

func assertResultRequestCount(t *testing.T, f *projectFixture, taskID, part string, want int) {
	t.Helper()
	var count int
	if err := f.app.db.QueryRow(t.Context(),
		`SELECT count(*) FROM review_request WHERE task_id = $1 AND part = $2`, taskID, part,
	).Scan(&count); err != nil {
		t.Fatalf("count review_request: %v", err)
	}
	if count != want {
		t.Fatalf("review_request count = %d, want %d", count, want)
	}
}

func assertTestGuardOutcomeCount(t *testing.T, f *projectFixture, runID int64, want int) {
	t.Helper()
	var count int
	if err := f.app.db.QueryRow(t.Context(),
		`SELECT count(*) FROM test_guard_outcome WHERE run_id = $1`, runID,
	).Scan(&count); err != nil {
		t.Fatalf("count test_guard_outcome: %v", err)
	}
	if count != want {
		t.Fatalf("test_guard_outcome count = %d, want %d", count, want)
	}
}

func assertTelemetryLedgerUnchanged(t *testing.T, f *projectFixture, runID int64, want string) {
	t.Helper()
	rows, err := dbgen.New(f.app.db).ZoneListTelemetry(t.Context(), dbgen.ZoneListTelemetryParams{RunID: runID})
	if err != nil {
		t.Fatalf("ZoneListTelemetry: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("expected 1 telemetry row, got %d", len(rows))
	}
	var gotObj, wantObj any
	if err := json.Unmarshal(rows[0].Ledger, &gotObj); err != nil {
		t.Fatalf("unmarshal got ledger: %v", err)
	}
	if err := json.Unmarshal([]byte(want), &wantObj); err != nil {
		t.Fatalf("unmarshal want ledger: %v", err)
	}
	gotNorm, _ := json.Marshal(gotObj)
	wantNorm, _ := json.Marshal(wantObj)
	if !bytes.Equal(gotNorm, wantNorm) {
		t.Fatalf("run_telemetry.ledger mutated:\ngot:  %s\nwant: %s", gotNorm, wantNorm)
	}
}

func isForbiddenError(err error) bool {
	if err == nil {
		return false
	}
	mapped := mapAPIError(err)
	if se, ok := mapped.(interface{ GetStatus() int }); ok && se.GetStatus() == http.StatusForbidden {
		return true
	}
	return false
}
