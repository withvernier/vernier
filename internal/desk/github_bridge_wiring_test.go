package desk

import (
	"context"
	"encoding/json"
	"testing"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/knowledge"
	"vernier/internal/desk/plugindesk"
)

const testGitHubPluginID = "vrn-plugin-github"

func readSignalHeadRevision(t *testing.T, app *App, project, item string) string {
	t.Helper()
	row, err := dbgen.New(app.db).GetSignalV1ItemHead(t.Context(), dbgen.GetSignalV1ItemHeadParams{
		ProjectID:    project,
		ConnectionID: SourceSignalConnectionID(testGitHubPluginID),
		Item:         item,
	})
	if err != nil {
		t.Fatalf("GetSignalV1ItemHead(%s): %v", item, err)
	}
	var env knowledge.SignalV1
	if err := json.Unmarshal(row.Envelope, &env); err != nil {
		t.Fatalf("unmarshal signal head envelope: %v", err)
	}
	return env.Revision
}

func TestGitHubSignalSinkDeliversToSignalStorePipelineAndIntake(t *testing.T) {
	requireDeskPostgres(t)
	app := openSharedProjectApp(t, newTempDeskDir(t, "github-bridge-"), initTestGitRepo(t), "main")
	ctx := t.Context()

	sink := NewAppSourceSignalSink(app)
	if sink == nil {
		t.Fatal("NewAppSourceSignalSink returned nil")
	}

	// 1. First observe signal registers connection, persists Signal v1, and enqueues Coordinator Intake.
	sig1 := plugindesk.SourceSignalV1{
		Schema:   "signal.v1",
		Op:       "observe",
		Item:     "github:org/app:issue:42",
		Revision: "sha256:rev-issue-42-v1",
		Thread:   "github:org/app#42",
		Title:    "org/app#42: Fix webhook retries",
		Text:     "Retries should only run before request write.",
		Author:   plugindesk.SourceSignalAuthor{Label: "alice", Kind: "human"},
		Path:     "org/app/issues/42#issuecomment-5001",
	}
	delivery := plugindesk.SourceSignalDelivery{
		PluginID:   testGitHubPluginID,
		Scope:      "org/app",
		OriginHost: "api.github.com",
		Signal:     sig1,
	}
	if err := sink.DeliverSourceSignal(ctx, delivery); err != nil {
		t.Fatalf("DeliverSourceSignal(v1): %v", err)
	}

	store := knowledge.NewSignalV1Store(app.db)
	project := projectIDForIdentity(app)
	connID := SourceSignalConnectionID(testGitHubPluginID)
	conn, err := store.Connection(ctx, project, connID)
	if err != nil {
		t.Fatalf("signal connection not created: %v", err)
	}
	if conn.State != knowledge.ConnectionEnabled || conn.OriginHost != "api.github.com" {
		t.Fatalf("unexpected connection: %+v", conn)
	}

	if gotRev := readSignalHeadRevision(t, app, project, sig1.Item); gotRev != sig1.Revision {
		t.Fatalf("signal head revision = %q, want %q", gotRev, sig1.Revision)
	}

	jobs, err := dbgen.New(app.db).CoordinatorIntakeListQueuedJobs(ctx, 20)
	if err != nil {
		t.Fatalf("CoordinatorIntakeListQueuedJobs: %v", err)
	}
	if len(jobs) != 1 || jobs[0].SourceRef != sig1.Item || jobs[0].SourceKind != coordinator.IntakeSourceMCP {
		t.Fatalf("unexpected intake jobs after v1: %+v", jobs)
	}

	// 2. Duplicate delivery is idempotent and does NOT create another intake job.
	if err := sink.DeliverSourceSignal(ctx, delivery); err != nil {
		t.Fatalf("DeliverSourceSignal(dup): %v", err)
	}
	jobsAfterDup, err := dbgen.New(app.db).CoordinatorIntakeListQueuedJobs(ctx, 20)
	if err != nil || len(jobsAfterDup) != 1 {
		t.Fatalf("duplicate must not add intake job: len=%d err=%v", len(jobsAfterDup), err)
	}

	// 3. Updated revision without explicit Replaces automatically chains onto head.Revision.
	sig2 := sig1
	sig2.Revision = "sha256:rev-issue-42-v2"
	sig2.Text = "Updated issue body with reproduction steps."
	delivery2 := delivery
	delivery2.Signal = sig2
	if err := sink.DeliverSourceSignal(ctx, delivery2); err != nil {
		t.Fatalf("DeliverSourceSignal(v2): %v", err)
	}
	if gotRev := readSignalHeadRevision(t, app, project, sig1.Item); gotRev != sig2.Revision {
		t.Fatalf("updated head revision = %q, want %q", gotRev, sig2.Revision)
	}

	// 4. SignalPipeline propagates the accepted observation into local shared context.
	if processed, err := NewSignalPipeline(app.db).ProcessPending(ctx, 10); err != nil || processed == 0 {
		t.Fatalf("SignalPipeline.ProcessPending = (%d, %v), want >0", processed, err)
	}

	// 5. Operator-paused connection is respected fail-closed (no intake job added while paused).
	conn.State = knowledge.ConnectionPaused
	if err := store.PutConnection(ctx, conn); err != nil {
		t.Fatalf("PutConnection(paused): %v", err)
	}
	sig3 := sig1
	sig3.Item = "github:org/app:issue:99"
	sig3.Revision = "sha256:rev-issue-99-v1"
	delivery3 := delivery
	delivery3.Signal = sig3
	if err := sink.DeliverSourceSignal(ctx, delivery3); err != nil {
		t.Fatalf("DeliverSourceSignal(paused): %v", err)
	}
	if _, err := dbgen.New(app.db).GetSignalV1ItemHead(ctx, dbgen.GetSignalV1ItemHeadParams{
		ProjectID:    project,
		ConnectionID: connID,
		Item:         sig3.Item,
	}); err == nil {
		t.Fatal("paused connection must not persist new signal items")
	}
}

func TestNormalizeGitHubSignalEnvelopeStripsFragmentAndLeadingSlash(t *testing.T) {
	env := normalizeSourceSignalEnvelope(plugindesk.SourceSignalV1{
		Schema:   "signal.v1",
		Op:       "observe",
		Item:     "github:org/app:issue:1:comment:5",
		Revision: "sha256:abc",
		Path:     "/org/app/issues/1#issuecomment-5",
		Author:   plugindesk.SourceSignalAuthor{Label: "octocat", Kind: "human"},
	})
	if env.Path != "org/app/issues/1" {
		t.Fatalf("Path = %q, want org/app/issues/1", env.Path)
	}
	if env.Author.Label != "octocat" || env.Author.Kind != "human" {
		t.Fatalf("Author = %+v", env.Author)
	}
	if err := (appSourceSignalSink{}).DeliverSourceSignal(context.Background(), plugindesk.SourceSignalDelivery{PluginID: testGitHubPluginID}); err == nil {
		t.Fatal("nil app sink must fail closed")
	}
}
