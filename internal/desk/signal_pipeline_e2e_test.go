package desk

import (
	"context"
	"encoding/json"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/desktest"
	"vernier/internal/desk/integrations"
	"vernier/internal/desk/knowledge"
	"vernier/internal/rag"
)

func TestSignalPipelineE2E(t *testing.T) {
	requireDeskPostgres(t)
	_, pool := createSharedTestDB(t, testPGTemplateProj)
	f := newSignalPipelineFixture(t, pool)
	var version int
	if err := pool.QueryRow(t.Context(), "SELECT current_setting('server_version_num')::integer / 10000").
		Scan(&version); err != nil || version != 17 {
		t.Fatalf("PostgreSQL major version = %d, error = %v, want 17", version, err)
	}

	f.deliver(t, knowledge.SignalV1Observe, "first", "", knowledge.SignalV1Accepted)
	f.deliver(t, knowledge.SignalV1Observe, "first", "", knowledge.SignalV1Duplicate)
	f.assertOutbox(t, "first", "pending", 0, false)
	f.process(t, 1)

	beforePublication := f.changes(t, "")
	taskID, initial := f.publishFirst(t)
	snapshot := f.changes(t, "")
	assertSignalChange(t, snapshot, integrations.ChangeOpUpsert, 1, integrations.AcceptanceAccepted)

	// If queuing fails, the new signal and the synchronous basis closure roll back together.
	desktest.MustExec(t, t.Context(), f.db, `ALTER TABLE signal_propagation_outbox ADD CONSTRAINT
		test_reject_second_event CHECK (revision <> 'second')`)
	if receipt, err := f.receive(t, knowledge.SignalV1Observe, "second", "first"); err == nil || receipt.Head != "" {
		t.Fatalf("delivery with unavailable outbox: receipt=%+v err=%v", receipt, err)
	}
	heads, err := f.signals.ListSignals(t.Context(), f.key.Project, f.key.Connection)
	if err != nil || len(heads) != 1 || heads[0].Envelope.Revision != "first" {
		t.Fatalf("heads after aborted receive: %+v, %v", heads, err)
	}
	f.assertBasis(t, "first", "active", 3)
	desktest.MustExec(t, t.Context(), f.db, "ALTER TABLE signal_propagation_outbox DROP CONSTRAINT test_reject_second_event")

	f.deliver(t, knowledge.SignalV1Observe, "second", "first", knowledge.SignalV1Accepted)
	f.deliver(t, knowledge.SignalV1Observe, "second", "first", knowledge.SignalV1Duplicate)
	f.assertBasis(t, "first", "stale_input", 3)
	f.assertOutbox(t, "second", "pending", 0, false)
	got, err := f.publications.GetResult(t.Context(), f.policy, integrations.PublishedResultQuery{ExternalKey: initial.ExternalKey}, f.now)
	if err != nil || !got.Available || got.Result == nil || got.Result.Revision != 1 ||
		got.Result.Acceptance != integrations.AcceptanceNeedsRecheck {
		t.Fatalf("replacement before propagation: %+v, %v", got, err)
	}
	assertSignalChange(t, f.changes(t, ""), integrations.ChangeOpUpsert, 1, integrations.AcceptanceNeedsRecheck)
	assertSignalChange(t, f.changes(t, beforePublication.NextCursor), integrations.ChangeOpUpsert, 1, integrations.AcceptanceNeedsRecheck)
	f.assertRecall(t, 0)
	f.restart(t)

	// Fail publication after the real SharedContext transaction commits.
	// A new worker must replay the pending event without a second invalidation.
	desktest.MustExec(t, t.Context(), f.db, `ALTER TABLE published_result_revision ADD CONSTRAINT
		test_reject_followup CHECK (result_ref <> 'release-e2e' OR revision = 1)`)
	if n, err := f.pipeline.ProcessPending(t.Context(), 10); n != 0 || err == nil {
		t.Fatalf("publication failure: processed=%d err=%v", n, err)
	}
	f.assertOutbox(t, "second", "pending", 1, true)
	f.assertRecall(t, 0)
	assertSignalChange(t, f.changes(t, snapshot.NextCursor), "", 0, "")
	desktest.MustExec(t, t.Context(), f.db, "ALTER TABLE published_result_revision DROP CONSTRAINT test_reject_followup")

	f.restart(t)
	f.processConcurrently(t)
	f.assertOutbox(t, "second", "processed", 2, false)
	f.assertBasis(t, "second", "active", 1)
	delta := f.changes(t, snapshot.NextCursor)
	assertSignalChange(t, delta, integrations.ChangeOpUpsert, 2, integrations.AcceptanceNeedsRecheck)
	if got := delta.Entries[0].Result; got.Summary != initial.Summary || got.Checks != initial.Checks ||
		got.Deployment != initial.Deployment || got.AcceptanceOrigin != initial.AcceptanceOrigin ||
		!reflect.DeepEqual(got.Basis, initial.Basis) {
		t.Fatalf("replacement changed confirmed facts: %+v", got)
	}
	old, err := f.publications.GetChannelResult(t.Context(), f.policy, f.channel, initial.ResultRef, 1, f.now)
	if err != nil || !old.Available || !reflect.DeepEqual(*old.Result, initial) {
		t.Fatalf("historical projection changed: %+v, %v", old, err)
	}
	assertSignalChange(t, f.changes(t, delta.NextCursor), "", 0, "")

	f.retainSummary(t, "second")
	f.assertRecall(t, 1)
	f.deliver(t, knowledge.SignalV1Withdraw, "tombstone", "second", knowledge.SignalV1WithdrawalRecorded)
	f.deliver(t, knowledge.SignalV1Withdraw, "tombstone", "second", knowledge.SignalV1Duplicate)
	f.assertOutbox(t, "tombstone", "pending", 0, false)
	f.assertUnavailable(t, initial.ResultRef)
	assertSignalChange(t, f.changes(t, ""), "", 0, "")
	assertSignalChange(t, f.changes(t, beforePublication.NextCursor), "", 0, "")
	f.restart(t)
	f.process(t, 1)
	f.process(t, 0)
	f.assertOutbox(t, "tombstone", "processed", 1, false)
	f.assertBasis(t, "second", "stale_input", 1)
	f.assertRecall(t, 0)
	withdrawal := f.changes(t, delta.NextCursor)
	assertSignalChange(t, withdrawal, integrations.ChangeOpWithdraw, 3, "")
	assertSignalChange(t, f.changes(t, withdrawal.NextCursor), "", 0, "")
	f.assertHistory(t, taskID, initial)
}

func TestSignalPipelineWithdrawalWithPendingReplacement(t *testing.T) {
	requireDeskPostgres(t)
	_, pool := createSharedTestDB(t, testPGTemplateProj)
	f := newSignalPipelineFixture(t, pool)
	f.deliver(t, knowledge.SignalV1Observe, "first", "", knowledge.SignalV1Accepted)
	_, initial := f.publishFirst(t)
	f.deliver(t, knowledge.SignalV1Observe, "second", "first", knowledge.SignalV1Accepted)
	f.deliver(t, knowledge.SignalV1Withdraw, "tombstone", "second", knowledge.SignalV1WithdrawalRecorded)
	f.assertOutbox(t, "second", "pending", 0, false)
	f.assertOutbox(t, "tombstone", "pending", 0, false)
	f.assertUnavailable(t, initial.ResultRef)
	assertSignalChange(t, f.changes(t, ""), "", 0, "")
}

type signalPipelineFixture struct {
	db           *pgxpool.Pool
	signals      *knowledge.SignalV1Store
	memory       *knowledge.LocalPG17Provider
	publications *integrations.MCPExternalStore
	pipeline     *SignalPipeline
	key          knowledge.SignalV1ItemKey
	policy       integrations.ExternalConsumerPolicy
	channel      string
	now          time.Time
}

func newSignalPipelineFixture(t *testing.T, pool *pgxpool.Pool) *signalPipelineFixture {
	t.Helper()
	key := knowledge.SignalV1ItemKey{Project: "pipeline", Connection: "tracker", Item: "milestones/launch"}
	f := &signalPipelineFixture{key: key, now: time.Now().UTC().Truncate(time.Second)}
	f.attach(pool)
	if err := f.signals.PutConnection(t.Context(), knowledge.Connection{
		Project: key.Project, ID: key.Connection, State: knowledge.ConnectionEnabled,
		Mode: knowledge.ConnectionWatch, DefaultConfidentiality: "private",
	}); err != nil {
		t.Fatal(err)
	}
	scope := integrations.PublishedResultScope{ProjectID: key.Project, AudienceID: "support", ConnectionID: key.Connection}
	var err error
	f.channel, err = f.publications.EnsureChannel(t.Context(), scope)
	if err != nil {
		t.Fatal(err)
	}
	f.policy = integrations.ExternalConsumerPolicy{
		ProjectID: scope.ProjectID, AudienceID: scope.AudienceID, ConnectionID: scope.ConnectionID,
		ConsumerKind: integrations.ConsumerKindService, RequireHumanAcceptance: true,
	}
	return f
}

func (f *signalPipelineFixture) attach(pool *pgxpool.Pool) {
	f.db = pool
	f.signals = knowledge.NewSignalV1Store(pool)
	f.memory = knowledge.NewLocalPG17Provider(pool)
	f.publications = integrations.NewMCPExternalStore(pool)
	f.pipeline = NewSignalPipeline(pool)
}

func (f *signalPipelineFixture) restart(t *testing.T) {
	t.Helper()
	config := f.db.Config()
	f.db.Close()
	pool, err := pgxpool.NewWithConfig(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	f.attach(pool)
}

func (f *signalPipelineFixture) receive(t *testing.T, op knowledge.SignalV1Op, revision, replaces string) (knowledge.SignalV1Receipt, error) {
	t.Helper()
	signal := knowledge.SignalV1{Schema: knowledge.SignalV1Schema, Op: op, Item: f.key.Item, Revision: revision, Replaces: replaces}
	if op == knowledge.SignalV1Observe {
		signal.Title = "Launch update"
		signal.Text = "Private tracker observation " + revision
		signal.Author = knowledge.SignalV1Author{Label: "Relay", Kind: "external_ai"}
	}
	body, err := json.Marshal(signal)
	if err != nil {
		t.Fatal(err)
	}
	return f.signals.Receive(t.Context(), f.key.Project, f.key.Connection, knowledge.DeliveredByBoundConnection, body)
}

func (f *signalPipelineFixture) deliver(t *testing.T, op knowledge.SignalV1Op, revision, replaces string, want knowledge.SignalV1Status) {
	t.Helper()
	got, err := f.receive(t, op, revision, replaces)
	if err != nil || got.Status != want || got.Head != revision {
		t.Fatalf("deliver %s: receipt=%+v err=%v, want %s", revision, got, err, want)
	}
}

func (f *signalPipelineFixture) publishFirst(t *testing.T) (string, integrations.PublishedResult) {
	t.Helper()
	ctx := t.Context()
	var taskID string
	if err := f.db.QueryRow(ctx, `
		INSERT INTO task (id, kind, title, owner_id)
		VALUES (gen_random_uuid(), 'work', 'Signal rollout', 'author') RETURNING id::text`).Scan(&taskID); err != nil {
		t.Fatal(err)
	}
	desktest.MustExec(t, ctx, f.db, "INSERT INTO plan (task_id, rev, body_ref) VALUES ($1, 1, 'original-plan')", taskID)
	desktest.MustExec(t, ctx, f.db, "INSERT INTO plan_part (task_id, plan_rev, part) VALUES ($1, 1, 'R1')", taskID)
	desktest.MustExec(t, ctx, f.db, "INSERT INTO criterion (task_id, code, revision, meaning) VALUES ($1, 'C1', 1, 'Check')", taskID)
	desktest.MustExec(t, ctx, f.db, "INSERT INTO part_criterion (task_id, plan_rev, part, code, revision) VALUES ($1, 1, 'R1', 'C1', 1)", taskID)
	var planRequest int64
	if err := f.db.QueryRow(ctx, `
		INSERT INTO review_request (task_id, plan_rev, reviewer, requested_by, artifact_ref)
		VALUES ($1, 1, 'reviewer', 'author', 'original-plan') RETURNING id`, taskID).Scan(&planRequest); err != nil {
		t.Fatal(err)
	}

	f.retainSummary(t, "first")
	for kind, dependent := range map[string]string{"task": taskID, "summary": "launch-summary/1"} {
		if err := f.signals.AddBasisLink(ctx, f.key, "first", kind, dependent); err != nil {
			t.Fatal(err)
		}
	}
	input := integrations.PublishedResultInput{
		ResultRef: "release-e2e", ExternalKey: "launch", Revision: 1, Summary: "Launch checks completed.",
		Checks: integrations.ChecksPassed, AcceptanceOrigin: integrations.AcceptanceOriginDelegatedAuto,
		ObservedAt: f.now, LastVerifiedAt: f.now,
		Basis: []integrations.PublishedBasisInput{
			{Ref: "checks", Kind: "verification", Tier: integrations.TrustTierT0, Allowed: true},
			{Ref: "private-tracker", Kind: "signal", Tier: integrations.TrustTierT5, Private: true},
		},
	}
	approve := func(requestID int64) {
		t.Helper()
		desktest.MustExec(t, ctx, f.db, "INSERT INTO decision (request_id, actor_id, verdict) VALUES ($1, 'reviewer', 'approve')", requestID)
		if err := f.signals.RecordDecisionOrigin(ctx, requestID, rag.OriginHumanDirect); err != nil {
			t.Fatal(err)
		}
	}
	desktest.MustExec(t, ctx, f.db, "INSERT INTO submission (request_id, body) VALUES ($1, 'Launch plan')", planRequest)
	approve(planRequest)
	if _, err := f.pipeline.Publish(ctx, f.key, "first", f.channel, planRequest, input); err == nil {
		t.Fatal("published using an approved plan")
	}
	submit := func(body string) int64 {
		t.Helper()
		var requestID int64
		if err := f.db.QueryRow(ctx, `
			INSERT INTO review_request (task_id, plan_rev, part, reviewer, requested_by, artifact_ref)
			VALUES ($1, 1, 'R1', 'reviewer', 'author', 'launch-result') RETURNING id`, taskID).Scan(&requestID); err != nil {
			t.Fatal(err)
		}
		desktest.MustExec(t, ctx, f.db, "INSERT INTO submission (request_id, body) VALUES ($1, $2)", requestID, body)
		return requestID
	}
	blankRequest := submit(" \n\t")
	approve(blankRequest)
	if _, err := f.pipeline.Publish(ctx, f.key, "first", f.channel, blankRequest, input); err == nil {
		t.Fatal("published using an empty approved result")
	}
	resultRequest := submit(input.Summary)
	if _, err := f.pipeline.Publish(ctx, f.key, "first", f.channel, resultRequest, input); err == nil {
		t.Fatal("published before approval")
	}
	approve(resultRequest)
	result, err := f.pipeline.Publish(ctx, f.key, "first", f.channel, resultRequest, input)
	if err != nil || result.AcceptanceOrigin != integrations.AcceptanceOriginHumanDirect ||
		len(result.Basis) != 1 || result.Basis[0].Ref != "checks" {
		t.Fatalf("confirmed projection: %+v, %v", result, err)
	}
	if retry, err := f.pipeline.Publish(ctx, f.key, "first", f.channel, resultRequest, input); err != nil || !reflect.DeepEqual(retry, result) {
		t.Fatalf("publish retry: %+v, %v", retry, err)
	}
	f.assertBasis(t, "first", "active", 3)
	f.assertRecall(t, 1)
	return taskID, result
}

func signalPipelineOperator(t *testing.T) context.Context {
	return deskkit.WithPrincipal(t.Context(), deskkit.Principal{Role: deskkit.RoleOperator, ID: "operator"})
}

func (f *signalPipelineFixture) retainSummary(t *testing.T, revision string) {
	t.Helper()
	ctx := signalPipelineOperator(t)
	stored, err := f.signals.Revision(ctx, f.key, revision)
	if err != nil {
		t.Fatal(err)
	}
	provenance := rag.Provenance{TrustLevel: rag.TrustUntrustedExternal, Confidentiality: rag.ConfidentialityPrivate}
	input := knowledge.SharedContextInput{
		SharedContextAnchor: knowledge.SharedContextAnchor{
			SourceURI: SignalSourceURI(f.key), Revision: stored.Envelope.Revision, ContentSHA256: stored.ContentSHA256,
		},
		Provenance: provenance,
	}
	entry := knowledge.SharedContextEntry{
		SharedContextRecord: knowledge.SharedContextRecord{
			ProjectID: f.key.Project, Scope: knowledge.SharedContextWorker,
			Anchor:     knowledge.SharedContextAnchor{SourceURI: "urn:summary:launch", Revision: revision, ContentSHA256: "summary-digest"},
			Provenance: provenance, DerivedFrom: []knowledge.SharedContextInput{input},
		},
		Kind: knowledge.SharedContextUntrustedObservation,
		Body: "Summary of a private tracker observation.",
	}
	if err := f.memory.Retain(ctx, knowledge.SharedContextWrite{Entry: &entry, SessionProvenance: provenance}); err != nil {
		t.Fatal(err)
	}
}

func (f *signalPipelineFixture) assertRecall(t *testing.T, count int) {
	t.Helper()
	got, err := f.memory.Recall(signalPipelineOperator(t), knowledge.SharedContextQuery{
		ProjectID: f.key.Project, Scope: knowledge.SharedContextWorker, Limit: 10, IncludeUntrustedObservations: true,
	})
	if err != nil || len(got.Entries) != 0 || len(got.UntrustedObservations) != count {
		t.Fatalf("recall: %+v, %v, want %d quarantined summaries", got, err, count)
	}
}

func (f *signalPipelineFixture) assertBasis(t *testing.T, revision, status string, count int) {
	t.Helper()
	links, err := f.signals.BasisLinks(t.Context(), f.key, revision)
	if err != nil || len(links) != count {
		t.Fatalf("basis links for %s: %+v, %v, want %d", revision, links, err, count)
	}
	for _, link := range links {
		if link.Status != status || (link.StaleAt != nil) != (status == "stale_input") {
			t.Fatalf("basis link for %s: %+v, want %s", revision, link, status)
		}
	}
}

func (f *signalPipelineFixture) assertOutbox(t *testing.T, revision, status string, attempts int, failed bool) {
	t.Helper()
	var gotStatus string
	var gotAttempts int
	var hasError, hasProcessedAt bool
	err := f.db.QueryRow(t.Context(), `
		SELECT status, attempts, last_error IS NOT NULL, processed_at IS NOT NULL
		FROM signal_propagation_outbox
		WHERE (project_id, connection_id, external_object_id, revision) = ($1, $2, $3, $4)`,
		f.key.Project, f.key.Connection, f.key.Item, revision).Scan(&gotStatus, &gotAttempts, &hasError, &hasProcessedAt)
	if err != nil || gotStatus != status || gotAttempts != attempts || hasError != failed || hasProcessedAt != (status == "processed") {
		t.Fatalf("outbox for %s: status=%q attempts=%d hasError=%v processedAt=%v err=%v", revision, gotStatus, gotAttempts, hasError, hasProcessedAt, err)
	}
}

func (f *signalPipelineFixture) process(t *testing.T, want int) {
	t.Helper()
	if n, err := f.pipeline.ProcessPending(t.Context(), 10); err != nil || n != want {
		t.Fatalf("process pending: processed=%d err=%v, want %d", n, err, want)
	}
}

func (f *signalPipelineFixture) processConcurrently(t *testing.T) {
	t.Helper()
	var workers sync.WaitGroup
	counts := make(chan int, 2)
	for range cap(counts) {
		workers.Go(func() {
			n, err := f.pipeline.ProcessPending(t.Context(), 10)
			if err != nil {
				t.Error(err)
			}
			counts <- n
		})
	}
	workers.Wait()
	close(counts)
	total := 0
	for n := range counts {
		total += n
	}
	if total != 1 {
		t.Fatalf("concurrent recovery processed %d events, want 1", total)
	}
}

func (f *signalPipelineFixture) changes(t *testing.T, cursor string) integrations.ChangeFeedPage {
	t.Helper()
	page, err := f.publications.ListChanges(t.Context(), f.policy, "e2e-consumer", cursor, 10, f.now)
	if err != nil || page.NextCursor == "" || page.HasMore {
		t.Fatalf("consumer page: %+v, %v", page, err)
	}
	return page
}

func assertSignalChange(t *testing.T, page integrations.ChangeFeedPage, op integrations.ChangeFeedOp, revision int64, acceptance integrations.AcceptanceStatus) {
	t.Helper()
	if op == "" && len(page.Entries) == 0 {
		return
	}
	if len(page.Entries) != 1 || op == "" {
		t.Fatalf("consumer entries %+v, want one %q at revision %d", page.Entries, op, revision)
	}
	entry := page.Entries[0]
	if entry.Op != op || entry.Revision != revision || entry.ResultRef != "release-e2e" {
		t.Fatalf("consumer change %+v, want %s at revision %d", entry, op, revision)
	}
	if op == integrations.ChangeOpWithdraw {
		if entry.Result != nil {
			t.Fatalf("withdrawal exposed the projection: %+v", entry.Result)
		}
	} else if entry.Result == nil || entry.Result.Acceptance != acceptance {
		t.Fatalf("projection %+v, want acceptance %s", entry.Result, acceptance)
	}
}

func (f *signalPipelineFixture) assertUnavailable(t *testing.T, resultRef string) {
	t.Helper()
	got, err := f.publications.GetResult(t.Context(), f.policy, integrations.PublishedResultQuery{ResultRef: resultRef}, f.now)
	if err != nil || got != integrations.NeutralUnavailableResultResponse() {
		t.Fatalf("withdrawn result is available: %+v, %v", got, err)
	}
	got, err = f.publications.GetChannelResult(t.Context(), f.policy, f.channel, resultRef, 1, f.now)
	if err != nil || got != integrations.NeutralUnavailableResultResponse() {
		t.Fatalf("withdrawn historical resource is available: %+v, %v", got, err)
	}
}

func (f *signalPipelineFixture) assertHistory(t *testing.T, taskID string, initial integrations.PublishedResult) {
	t.Helper()
	f.assertUnavailable(t, initial.ResultRef)
	var plan, summaryStatus string
	var events, invalidations, results int
	var tombstone integrations.PublishedResult
	err := f.db.QueryRow(t.Context(), `
		SELECT (SELECT body_ref FROM plan WHERE task_id = $1 AND rev = 1),
		       (SELECT status FROM shared_context_entry WHERE project_id = $2 AND source_uri = 'urn:summary:launch' AND source_revision = 'first'),
		       (SELECT count(*) FROM signal_propagation_outbox WHERE project_id = $2),
		       (SELECT count(*) FROM shared_context_invalidation WHERE project_id = $2 AND source_uri = $3),
		       (SELECT count(*) FROM published_result_revision WHERE channel_id = $4),
		       (SELECT projection FROM published_result_revision WHERE channel_id = $4 AND revision = 3)`,
		taskID, f.key.Project, SignalSourceURI(f.key), f.channel).
		Scan(&plan, &summaryStatus, &events, &invalidations, &results, &tombstone)
	if err != nil || plan != "original-plan" || summaryStatus != "stale_input" || events != 3 || invalidations != 2 || results != 3 {
		t.Fatalf("history: plan=%q summary=%s events=%d invalidations=%d results=%d err=%v",
			plan, summaryStatus, events, invalidations, results, err)
	}
	if tombstone.Acceptance != integrations.AcceptanceWithdrawn || tombstone.AcceptanceOrigin != initial.AcceptanceOrigin ||
		tombstone.Summary != "" || len(tombstone.Basis) != 0 {
		t.Fatalf("stored tombstone: %+v", tombstone)
	}
}
