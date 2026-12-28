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

const testConfluencePluginID = "vrn-plugin-confluence"

func readConfluenceSignalHead(t *testing.T, app *App, project, item string) knowledge.SignalV1 {
	t.Helper()
	row, err := dbgen.New(app.db).GetSignalV1ItemHead(t.Context(), dbgen.GetSignalV1ItemHeadParams{
		ProjectID:    project,
		ConnectionID: SourceSignalConnectionID(testConfluencePluginID),
		Item:         item,
	})
	if err != nil {
		t.Fatalf("GetSignalV1ItemHead(%s): %v", item, err)
	}
	var env knowledge.SignalV1
	if err := json.Unmarshal(row.Envelope, &env); err != nil {
		t.Fatalf("unmarshal signal head envelope: %v", err)
	}
	return env
}

type fakeConfluenceBridgeClient struct {
	res plugindesk.SourcePollResult
}

func (f fakeConfluenceBridgeClient) PollSignals(_ context.Context, _ string, _ plugindesk.SourcePollParams) (plugindesk.SourcePollResult, error) {
	return f.res, nil
}

func TestConfluenceSignalSinkDeliversToSignalStorePipelineAndIntake(t *testing.T) {
	requireDeskPostgres(t)
	app := openSharedProjectApp(t, newTempDeskDir(t, "confluence-bridge-"), initTestGitRepo(t), "main")
	ctx := t.Context()

	if NewAppSourceSignalSink(nil) != nil {
		t.Fatal("NewAppSourceSignalSink(nil) must return nil")
	}
	sink := NewAppSourceSignalSink(app)
	if sink == nil {
		t.Fatal("NewAppSourceSignalSink returned nil")
	}

	const baseURL = "https://confluence.corp.example.com/wiki"

	// 1. First observe signal registers connection, persists Signal v1, and enqueues Coordinator Intake.
	sig1 := plugindesk.SourceSignalV1{
		Schema:   "signal.v1",
		Op:       "observe",
		Item:     "confluence:ARCH:page:42",
		Revision: "sha256:rev-page-42-v1",
		Thread:   "confluence:ARCH:42",
		Title:    "ARCH/42: System Architecture",
		Text:     "Updated architecture overview for Confluence Server integration.",
		Author:   plugindesk.SourceSignalAuthor{Label: "alice", Kind: "human"},
		Path:     "/wiki/pages/42?focusedCommentId=5001#comment-5001",
	}
	deliver := func(sig plugindesk.SourceSignalV1) error {
		return sink.DeliverSourceSignal(ctx, plugindesk.SourceSignalDelivery{
			PluginID:   testConfluencePluginID,
			Scope:      "ARCH",
			OriginHost: baseURL,
			Signal:     sig,
		})
	}
	if err := deliver(sig1); err != nil {
		t.Fatalf("DeliverSourceSignal(v1): %v", err)
	}

	store := knowledge.NewSignalV1Store(app.db)
	project := projectIDForIdentity(app)
	connID := SourceSignalConnectionID(testConfluencePluginID)
	conn, err := store.Connection(ctx, project, connID)
	if err != nil {
		t.Fatalf("signal connection not created: %v", err)
	}
	if conn.State != knowledge.ConnectionEnabled || conn.Mode != knowledge.ConnectionWatch || conn.OriginHost != "confluence.corp.example.com" {
		t.Fatalf("unexpected connection: %+v", conn)
	}

	head1 := readConfluenceSignalHead(t, app, project, sig1.Item)
	if head1.Revision != sig1.Revision || head1.Path != "wiki/pages/42" {
		t.Fatalf("signal head = %+v, want rev=%q path=%q", head1, sig1.Revision, "wiki/pages/42")
	}

	jobs, err := dbgen.New(app.db).CoordinatorIntakeListQueuedJobs(ctx, 20)
	if err != nil {
		t.Fatalf("CoordinatorIntakeListQueuedJobs: %v", err)
	}
	if len(jobs) != 1 || jobs[0].SourceRef != sig1.Item || jobs[0].SourceKind != coordinator.IntakeSourceMCP || jobs[0].Confidentiality != coordinator.IntakeConfidentialityPublic {
		t.Fatalf("unexpected intake jobs after v1: %+v", jobs)
	}

	// 2. Duplicate delivery is idempotent and does NOT create another intake job.
	if err := deliver(sig1); err != nil {
		t.Fatalf("DeliverSourceSignal(dup): %v", err)
	}
	jobsAfterDup, err := dbgen.New(app.db).CoordinatorIntakeListQueuedJobs(ctx, 20)
	if err != nil || len(jobsAfterDup) != 1 {
		t.Fatalf("duplicate must not add intake job: len=%d err=%v", len(jobsAfterDup), err)
	}

	// 3. Updated revision without explicit Replaces automatically chains onto head.Revision.
	sig2 := sig1
	sig2.Revision = "sha256:rev-page-42-v2"
	sig2.Text = "Added retry budget and PAT secret channel details."
	if err := deliver(sig2); err != nil {
		t.Fatalf("DeliverSourceSignal(v2): %v", err)
	}
	head2 := readConfluenceSignalHead(t, app, project, sig1.Item)
	if head2.Revision != sig2.Revision || head2.Replaces != sig1.Revision {
		t.Fatalf("updated head = %+v, want rev=%q replaces=%q", head2, sig2.Revision, sig1.Revision)
	}

	// 4. SignalPipeline propagates the accepted observation into local shared context.
	if processed, err := NewSignalPipeline(app.db).ProcessPending(ctx, 10); err != nil || processed == 0 {
		t.Fatalf("SignalPipeline.ProcessPending = (%d, %v), want >0", processed, err)
	}

	// 5-6. Withdraw tombstone chains without enqueueing intake; paused connection fails closed.
	assertConfluenceWithdrawAndPausedFailClosed(t, app, store, sink, project, baseURL, sig1, sig2.Revision, conn)
}

func assertConfluenceWithdrawAndPausedFailClosed(
	t *testing.T,
	app *App,
	store *knowledge.SignalV1Store,
	sink plugindesk.SourceSignalSink,
	project, baseURL string,
	baseSig plugindesk.SourceSignalV1,
	prevRev string,
	conn knowledge.Connection,
) {
	t.Helper()
	ctx := t.Context()

	jobsBeforeWithdraw, err := dbgen.New(app.db).CoordinatorIntakeListQueuedJobs(ctx, 20)
	if err != nil {
		t.Fatalf("CoordinatorIntakeListQueuedJobs(before withdraw): %v", err)
	}
	withdrawSig := plugindesk.SourceSignalV1{
		Schema:   "signal.v1",
		Op:       "withdraw",
		Item:     baseSig.Item,
		Revision: "sha256:rev-page-42-withdraw",
		Path:     "wiki/pages/42",
	}
	if err := sink.DeliverSourceSignal(ctx, plugindesk.SourceSignalDelivery{
		PluginID: testConfluencePluginID, Scope: "ARCH", OriginHost: baseURL, Signal: withdrawSig,
	}); err != nil {
		t.Fatalf("DeliverSourceSignal(withdraw): %v", err)
	}
	headWithdraw := readConfluenceSignalHead(t, app, project, baseSig.Item)
	if headWithdraw.Op != knowledge.SignalV1Withdraw || headWithdraw.Revision != withdrawSig.Revision || headWithdraw.Replaces != prevRev {
		t.Fatalf("withdraw head = %+v, want op=withdraw rev=%q replaces=%q", headWithdraw, withdrawSig.Revision, prevRev)
	}
	jobsAfterWithdraw, err := dbgen.New(app.db).CoordinatorIntakeListQueuedJobs(ctx, 20)
	if err != nil || len(jobsAfterWithdraw) != len(jobsBeforeWithdraw) {
		t.Fatalf("withdraw must not enqueue intake: before=%d after=%d err=%v", len(jobsBeforeWithdraw), len(jobsAfterWithdraw), err)
	}

	conn.State = knowledge.ConnectionPaused
	if err := store.PutConnection(ctx, conn); err != nil {
		t.Fatalf("PutConnection(paused): %v", err)
	}
	sig3 := baseSig
	sig3.Item = "confluence:ARCH:page:99"
	sig3.Revision = "sha256:rev-page-99-v1"
	if err := sink.DeliverSourceSignal(ctx, plugindesk.SourceSignalDelivery{
		PluginID: testConfluencePluginID, Scope: "ARCH", OriginHost: baseURL, Signal: sig3,
	}); err != nil {
		t.Fatalf("DeliverSourceSignal(paused): %v", err)
	}
	if _, err := dbgen.New(app.db).GetSignalV1ItemHead(ctx, dbgen.GetSignalV1ItemHeadParams{
		ProjectID:    project,
		ConnectionID: SourceSignalConnectionID(testConfluencePluginID),
		Item:         sig3.Item,
	}); err == nil {
		t.Fatal("paused connection must not persist new signal items")
	}
}

func TestConfluenceBridgeEndToEndWithDeskSinkAndPluginsFor(t *testing.T) {
	requireDeskPostgres(t)
	app := openSharedProjectApp(t, newTempDeskDir(t, "confluence-e2e-"), initTestGitRepo(t), "main")
	ctx := t.Context()

	// Verify pluginsFor wires SourceSignalBridgeManager without error.
	rt, err := pluginsFor(app)
	if err != nil || rt == nil || rt.SourceSignalManager() == nil {
		t.Fatalf("pluginsFor: rt=%v err=%v", rt, err)
	}

	client := fakeConfluenceBridgeClient{
		res: plugindesk.SourcePollResult{
			Scope:      "ENG",
			OriginHost: "https://wiki.internal.example:8443/wiki",
			NextSince:  "2026-12-27T15:00:00Z",
			Signals: []plugindesk.SourceSignalV1{
				{
					Schema:   "signal.v1",
					Op:       "observe",
					Item:     "confluence:ENG:page:108:comment:7",
					Revision: "sha256:rev-comment-7",
					Thread:   "confluence:ENG:108",
					Title:    "ENG/108: Deployment Checklist",
					Text:     "Please rotate the staging PAT before cutover.",
					Author:   plugindesk.SourceSignalAuthor{Label: "bob", Kind: "human"},
					Path:     "wiki/pages/108",
				},
			},
		},
	}
	poller, err := plugindesk.NewSourceSignalPoller(client, NewAppSourceSignalSink(app), plugindesk.ManagedSourcePlugin{
		PluginID:   testConfluencePluginID,
		Scope:      "ENG",
		OriginHost: "https://wiki.internal.example:8443/wiki",
	}, plugindesk.SourceSignalBridgeManagerOptions{})
	if err != nil {
		t.Fatalf("NewSourceSignalPoller: %v", err)
	}
	delivered, err := poller.PollOnce(ctx)
	if err != nil || delivered != 1 {
		t.Fatalf("PollOnce = (%d, %v), want (1, nil)", delivered, err)
	}

	project := projectIDForIdentity(app)
	conn, err := knowledge.NewSignalV1Store(app.db).Connection(ctx, project, SourceSignalConnectionID(testConfluencePluginID))
	if err != nil || conn.OriginHost != "wiki.internal.example:8443" {
		t.Fatalf("connection = (%+v, %v), want origin_host=wiki.internal.example:8443", conn, err)
	}
	if head := readConfluenceSignalHead(t, app, project, "confluence:ENG:page:108:comment:7"); head.Revision != "sha256:rev-comment-7" {
		t.Fatalf("unexpected head after PollOnce: %+v", head)
	}
	if processed, err := NewSignalPipeline(app.db).ProcessPending(ctx, 10); err != nil || processed == 0 {
		t.Fatalf("SignalPipeline.ProcessPending = (%d, %v), want >0", processed, err)
	}
}

func TestConfluenceSignalWiringOriginHostAndNormalize(t *testing.T) {
	env := normalizeSourceSignalEnvelope(plugindesk.SourceSignalV1{
		Op:       " OBSERVE ",
		Item:     " confluence:ARCH:page:1:comment:5 ",
		Revision: " sha256:abc ",
		Path:     "/wiki/pages/1?focusedCommentId=5#comment-5",
		Author:   plugindesk.SourceSignalAuthor{Label: "alice", Kind: "human"},
	})
	if env.Schema != knowledge.SignalV1Schema || env.Op != knowledge.SignalV1Observe {
		t.Fatalf("unexpected schema/op: %+v", env)
	}
	if env.Path != "wiki/pages/1" {
		t.Fatalf("Path = %q, want wiki/pages/1", env.Path)
	}
	if env.Author.Label != "alice" || env.Author.Kind != "human" {
		t.Fatalf("Author = %+v", env.Author)
	}

	fallback := fallbackSourceOriginHost(testConfluencePluginID)
	cases := []struct {
		raw  string
		want string
	}{
		{"https://Confluence.Corp.Example.com/wiki", "confluence.corp.example.com"},
		{"https://confluence.corp.example.com:443/wiki", "confluence.corp.example.com"},
		{"https://confluence.corp.example.com:8443/wiki", "confluence.corp.example.com:8443"},
		{"http://127.0.0.1:8090/confluence", "127.0.0.1:8090"},
		{"https://[::1]:8443/wiki", "[::1]:8443"},
		{"", fallback},
		{"https://user:pass@confluence.corp.example.com/wiki", fallback},
	}
	for _, tc := range cases {
		got := resolveSourceOriginHost(nil, testConfluencePluginID, tc.raw)
		if got != tc.want {
			t.Fatalf("resolveSourceOriginHost(%q) = %q, want %q", tc.raw, got, tc.want)
		}
		if _, err := (knowledge.Connection{OriginHost: got}).ResolveSignalV1Path("wiki/pages/42"); err != nil {
			t.Fatalf("ResolveSignalV1Path failed for origin %q: %v", got, err)
		}
	}
	// Note: plugindesk.NormalizeOriginHost (outside R2 AllowedPaths) returns bare IPv6 without brackets when port is omitted.
	if got := resolveSourceOriginHost(nil, testConfluencePluginID, "https://[::1]/wiki"); got != "::1" {
		t.Fatalf("resolveSourceOriginHost(ipv6 no port) = %q, want ::1", got)
	}

	if err := (appSourceSignalSink{}).DeliverSourceSignal(context.Background(), plugindesk.SourceSignalDelivery{PluginID: testConfluencePluginID}); err == nil {
		t.Fatal("nil app sink must fail closed")
	}
}
