package integrations

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/desktest"
)

func TestMCPExternalStore(t *testing.T) {
	var suite desktest.Suite
	t.Cleanup(suite.Close)
	t.Run("scoped lookup and resource revisions", func(t *testing.T) {
		fixture := newExternalStoreFixture(t, &suite)
		testExternalStoreLookup(t, fixture)
	})
	t.Run("snapshot watermark and delta replay", func(t *testing.T) {
		fixture := newExternalStoreFixture(t, &suite)
		testExternalStoreFeed(t, fixture)
	})
	t.Run("cursor identity and policy", func(t *testing.T) {
		fixture := newExternalStoreFixture(t, &suite)
		testExternalStoreCursor(t, fixture)
	})
	t.Run("concurrent publication retries", func(t *testing.T) {
		fixture := newExternalStoreFixture(t, &suite)
		testExternalStorePublish(t, fixture)
	})
}

type externalStoreFixture struct {
	store   *MCPExternalStore
	pool    *pgxpool.Pool
	scope   PublishedResultScope
	policy  ExternalConsumerPolicy
	channel string
	now     time.Time
}

func newExternalStoreFixture(t *testing.T, suite *desktest.Suite) externalStoreFixture {
	t.Helper()
	_, pool := suite.Database(t, desktest.Project)
	var version int
	if err := pool.QueryRow(t.Context(), "SELECT current_setting('server_version_num')::integer / 10000").Scan(&version); err != nil || version != 17 {
		t.Fatalf("PostgreSQL major version = %d, error = %v, want 17", version, err)
	}
	scope := PublishedResultScope{ProjectID: "project-one", AudienceID: "support", ConnectionID: "tracker-one"}
	store := NewMCPExternalStore(pool)
	channel := ensureTestPublicationChannel(t, store, scope)
	return externalStoreFixture{
		store: store, pool: pool, scope: scope, channel: channel,
		policy: ExternalConsumerPolicy{
			ProjectID: scope.ProjectID, AudienceID: scope.AudienceID, ConnectionID: scope.ConnectionID,
			ConsumerKind: ConsumerKindService, RequireHumanAcceptance: true, FreshnessWindow: time.Hour,
		},
		now: time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC),
	}
}

func ensureTestPublicationChannel(t *testing.T, store *MCPExternalStore, scope PublishedResultScope) string {
	t.Helper()
	channel, err := store.EnsureChannel(t.Context(), scope)
	if err != nil || len(channel) != 32 {
		t.Fatalf("ensure channel = %q, %v", channel, err)
	}
	return channel
}

func publishTestResult(t *testing.T, store *MCPExternalStore, channel string, input PublishedResultInput) {
	t.Helper()
	if _, err := store.Publish(t.Context(), channel, input); err != nil {
		t.Fatal(err)
	}
}

func testExternalStoreLookup(t *testing.T, f externalStoreFixture) {
	if id := ensureTestPublicationChannel(t, f.store, f.scope); id != f.channel {
		t.Fatalf("channel changed across provisioning: %q, want %q", id, f.channel)
	}
	input := basePublishedResultInput(f.now)
	publishTestResult(t, f.store, f.channel, input)
	for _, scope := range []PublishedResultScope{
		{ProjectID: f.scope.ProjectID, AudienceID: "another-audience", ConnectionID: f.scope.ConnectionID},
		{ProjectID: "another-project", AudienceID: f.scope.AudienceID, ConnectionID: f.scope.ConnectionID},
		{ProjectID: f.scope.ProjectID, AudienceID: f.scope.AudienceID, ConnectionID: "tracker-two"},
	} {
		channel := ensureTestPublicationChannel(t, f.store, scope)
		other := input
		other.ResultRef, other.Revision = "QA-hidden-"+scope.ProjectID+"-"+scope.AudienceID+"-"+scope.ConnectionID, 99
		publishTestResult(t, f.store, channel, other)
		assertNeutralExternalResult(t, f.store.GetResult, f.policy, PublishedResultQuery{ResultRef: other.ResultRef}, f.now)
		got, err := f.store.GetChannelResult(t.Context(), f.policy, channel, other.ResultRef, 99, f.now)
		if got != NeutralUnavailableResultResponse() || err != nil {
			t.Fatalf("cross-scope channel lookup = %+v, %v", got, err)
		}
	}
	got, err := f.store.GetResult(t.Context(), f.policy, PublishedResultQuery{ExternalKey: input.ExternalKey}, f.now.Add(2*time.Hour))
	if err != nil || !got.Available || got.Result.ResultRef != input.ResultRef || got.Result.Revision != 1 ||
		got.Result.Deployment != DeploymentUnconfirmed || !got.Result.Aging {
		t.Fatalf("scoped key lookup = %+v, %v", got, err)
	}
	broad := f.policy
	broad.ConnectionID = ""
	assertNeutralExternalResult(t, f.store.GetResult, broad, PublishedResultQuery{ExternalKey: input.ExternalKey}, f.now)
	got, err = f.store.GetResult(t.Context(), broad, PublishedResultQuery{ResultRef: input.ResultRef}, f.now)
	if err != nil || !got.Available {
		t.Fatalf("audience reference lookup = %+v, %v", got, err)
	}

	revised := input
	revised.Revision, revised.ExternalKey, revised.StaleInput = 2, "BILL-43", true
	publishTestResult(t, f.store, f.channel, revised)
	assertNeutralExternalResult(t, f.store.GetResult, f.policy, PublishedResultQuery{ExternalKey: input.ExternalKey}, f.now)
	got, err = f.store.GetChannelResult(t.Context(), f.policy, f.channel, input.ResultRef, 1, f.now)
	if err != nil || !got.Available || got.Result.Revision != 1 || got.Result.Acceptance != AcceptanceAccepted {
		t.Fatalf("pinned resource lookup = %+v, %v", got, err)
	}
	got, err = f.store.GetChannelResult(t.Context(), f.policy, f.channel, input.ResultRef, 0, f.now)
	if err != nil || !got.Available || got.Result.Revision != 2 || got.Result.Acceptance != AcceptanceNeedsRecheck {
		t.Fatalf("current resource lookup = %+v, %v", got, err)
	}
	revised.Revision, revised.AcceptanceOrigin = 3, AcceptanceOriginDelegatedAuto
	publishTestResult(t, f.store, f.channel, revised)
	assertNeutralExternalResult(t, f.store.GetResult, f.policy, PublishedResultQuery{ResultRef: input.ResultRef}, f.now)
	got, err = f.store.GetChannelResult(t.Context(), f.policy, f.channel, input.ResultRef, 1, f.now)
	if got != NeutralUnavailableResultResponse() || err != nil {
		t.Fatalf("pinned lookup after visibility change = %+v, %v", got, err)
	}
	revised.Revision, revised.Withdrawn = 4, true
	publishTestResult(t, f.store, f.channel, revised)
	broad.RequireHumanAcceptance = false
	assertNeutralExternalResult(t, f.store.GetResult, broad, PublishedResultQuery{ResultRef: input.ResultRef}, f.now)
	got, err = f.store.GetChannelResult(t.Context(), broad, f.channel, input.ResultRef, 1, f.now)
	if got != NeutralUnavailableResultResponse() || err != nil {
		t.Fatalf("pinned lookup after withdrawal = %+v, %v", got, err)
	}
	assertNeutralExternalResult(t, f.store.GetResult, f.policy, PublishedResultQuery{ResultRef: "unknown"}, f.now)
}

func assertNeutralExternalResult(t *testing.T, read func(ctx context.Context, policy ExternalConsumerPolicy, query PublishedResultQuery, now time.Time) (ResultLookupResponse, error), policy ExternalConsumerPolicy, query PublishedResultQuery, now time.Time) {
	t.Helper()
	got, err := read(t.Context(), policy, query, now)
	if got != NeutralUnavailableResultResponse() || err != nil {
		t.Fatalf("unavailable lookup = %+v, %v", got, err)
	}
}

func testExternalStoreFeed(t *testing.T, f externalStoreFixture) {
	input := basePublishedResultInput(f.now)
	publishTestResult(t, f.store, f.channel, input)
	secondScope := f.scope
	secondScope.ConnectionID = "tracker-two"
	secondChannel := ensureTestPublicationChannel(t, f.store, secondScope)
	second := input
	second.ResultRef = "QA-20"
	publishTestResult(t, f.store, secondChannel, second)
	auto := input
	auto.ResultRef, auto.AcceptanceOrigin = "QA-21", AcceptanceOriginDelegatedAuto
	publishTestResult(t, f.store, f.channel, auto)
	other := f.scope
	other.AudienceID = "another-audience"
	publishTestResult(t, f.store, ensureTestPublicationChannel(t, f.store, other), input)

	f.policy.ConnectionID = ""
	firstPage := listTestChanges(t, f, "consumer-one", "", 1)
	assertExternalStoreEntry(t, firstPage, "snapshot", true, input.ResultRef, 1, ChangeOpUpsert)

	second.Revision, second.Withdrawn = 2, true
	publishTestResult(t, f.store, secondChannel, second)
	added := input
	added.ResultRef = "QA-18"
	publishTestResult(t, f.store, f.channel, added)
	publishTestResult(t, f.store, f.channel, added)
	nextPage := listTestChanges(t, f, "consumer-one", firstPage.NextCursor, 1)
	assertExternalStoreEntry(t, nextPage, "snapshot", false, second.ResultRef, 1, ChangeOpUpsert)
	tombstone := listTestChanges(t, f, "consumer-one", nextPage.NextCursor, 1)
	assertExternalStoreEntry(t, tombstone, "delta", true, second.ResultRef, 2, ChangeOpWithdraw)
	delta := listTestChanges(t, f, "consumer-one", tombstone.NextCursor, 1)
	assertExternalStoreEntry(t, delta, "delta", false, added.ResultRef, 1, ChangeOpUpsert)
	replay := listTestChanges(t, f, "consumer-one", tombstone.NextCursor, 1)
	if !reflect.DeepEqual(replay, delta) {
		t.Fatalf("replayed page = %+v, want %+v", replay, delta)
	}
	current := listTestChanges(t, f, "consumer-two", "", 10)
	if current.Mode != "snapshot" || current.HasMore || len(current.Entries) != 2 ||
		current.Entries[0].ResultRef != input.ResultRef || current.Entries[1].ResultRef != added.ResultRef {
		t.Fatalf("current snapshot = %+v", current)
	}
	empty := listTestChanges(t, f, "consumer-one", delta.NextCursor, 1)
	if empty.Mode != "delta" || empty.HasMore || len(empty.Entries) != 0 || empty.NextCursor != delta.NextCursor {
		t.Fatalf("idle delta = %+v", empty)
	}
}

func listTestChanges(t *testing.T, f externalStoreFixture, consumer, cursor string, limit int) ChangeFeedPage {
	t.Helper()
	page, err := f.store.ListChanges(t.Context(), f.policy, consumer, cursor, limit, f.now)
	if err != nil {
		t.Fatal(err)
	}
	return page
}

func assertExternalStoreEntry(t *testing.T, page ChangeFeedPage, mode string, hasMore bool, ref string, revision int64, op ChangeFeedOp) {
	t.Helper()
	if len(page.Entries) != 1 || page.Mode != mode || page.HasMore != hasMore || page.NextCursor == "" || page.ResetRequired {
		t.Fatalf("unexpected page: %+v", page)
	}
	entry := page.Entries[0]
	if entry.ResultRef != ref || entry.Revision != revision || entry.Op != op || (entry.Result == nil) != (op == ChangeOpWithdraw) {
		t.Fatalf("unexpected entry: %+v", entry)
	}
}

func testExternalStoreCursor(t *testing.T, f externalStoreFixture) {
	snapshot := listTestChanges(t, f, "consumer-one", "", 10)
	if snapshot.Mode != "snapshot" || snapshot.NextCursor == "" || len(snapshot.Entries) != 0 {
		t.Fatalf("empty snapshot = %+v", snapshot)
	}
	assertCursorReset(t, listTestChanges(t, f, "consumer-two", snapshot.NextCursor, 10), "cursor_expired")
	assertCursorReset(t, listTestChanges(t, f, "consumer-one", "invalid", 10), "invalid_cursor")
	changed := f
	changed.policy.PolicyEpoch = "v2"
	assertCursorReset(t, listTestChanges(t, changed, "consumer-one", snapshot.NextCursor, 10), "permissions_changed")
	changed.policy.Revoked = true
	if _, err := changed.store.ListChanges(t.Context(), changed.policy, "consumer-one", snapshot.NextCursor, 10, f.now); !errors.Is(err, ErrExternalConsumerForbidden) {
		t.Fatalf("revoked feed error = %v", err)
	}
	got, err := changed.store.GetResult(t.Context(), changed.policy, PublishedResultQuery{ResultRef: "QA-17"}, f.now)
	if got != NeutralUnavailableResultResponse() || !errors.Is(err, ErrExternalConsumerForbidden) {
		t.Fatalf("revoked result = %+v, %v", got, err)
	}
	changed.policy = f.policy
	changed.policy.Scopes = []ConsumerScope{ScopeResultRead}
	if _, err := changed.store.ListChanges(t.Context(), changed.policy, "consumer-one", "", 10, f.now); !errors.Is(err, ErrExternalConsumerForbidden) {
		t.Fatalf("feed without scope error = %v", err)
	}
	desktest.MustExec(t, t.Context(), f.pool, "UPDATE mcp_consumer_cursor SET expires_at = now() WHERE token = $1", snapshot.NextCursor)
	assertCursorReset(t, listTestChanges(t, f, "consumer-one", snapshot.NextCursor, 10), "cursor_expired")
	fresh := listTestChanges(t, f, "consumer-one", "", 10)
	if fresh.NextCursor == snapshot.NextCursor {
		t.Fatal("snapshot reused expired token")
	}
}

func assertCursorReset(t *testing.T, page ChangeFeedPage, reason string) {
	t.Helper()
	if page.Mode != "reset_required" || !page.ResetRequired || page.ResetReason != reason || len(page.Entries) != 0 || page.NextCursor != "" {
		t.Fatalf("reset for %q = %+v", reason, page)
	}
}

func testExternalStorePublish(t *testing.T, f externalStoreFixture) {
	start := listTestChanges(t, f, "consumer-one", "", 10)
	input := basePublishedResultInput(f.now)
	input.Revision = 2
	var workers sync.WaitGroup
	for range 8 {
		workers.Go(func() {
			if _, err := f.store.Publish(t.Context(), f.channel, input); err != nil {
				t.Error(err)
			}
		})
	}
	workers.Wait()
	page := listTestChanges(t, f, "consumer-one", start.NextCursor, 10)
	assertExternalStoreEntry(t, page, "delta", false, input.ResultRef, 2, ChangeOpUpsert)

	conflicting := input
	conflicting.Summary = "Different summary"
	assertPublicationError(t, f, f.channel, conflicting, ErrPublishedRevisionConflict)
	stale := input
	stale.Revision = 1
	assertPublicationError(t, f, f.channel, stale, ErrPublishedRevisionConflict)
	channelScope := f.scope
	channelScope.ConnectionID = "tracker-two"
	otherChannel := ensureTestPublicationChannel(t, f.store, channelScope)
	assertPublicationError(t, f, otherChannel, input, ErrPublishedRevisionConflict)
	assertPublicationError(t, f, "missing", input, ErrPublicationChannelNotFound)
	bad := input
	bad.Revision, bad.Summary = 3, "Changed internal/desk/private.go"
	if _, err := f.store.Publish(t.Context(), f.channel, bad); err == nil {
		t.Fatal("invalid projection was accepted")
	}
	withdrawal := input
	withdrawal.Revision, withdrawal.Withdrawn = 3, true
	publishTestResult(t, f.store, f.channel, withdrawal)
	publishTestResult(t, f.store, f.channel, input)
	var stripped bool
	if err := f.pool.QueryRow(t.Context(), `
		SELECT projection->'summary' = '""'::jsonb AND projection->'basis' = '[]'::jsonb
		FROM published_result_revision WHERE channel_id = $1 AND revision = 3
	`, f.channel).Scan(&stripped); err != nil || !stripped {
		t.Fatalf("stored withdrawal stripped = %v, error = %v", stripped, err)
	}
	page = listTestChanges(t, f, "consumer-one", page.NextCursor, 10)
	assertExternalStoreEntry(t, page, "delta", false, input.ResultRef, 3, ChangeOpWithdraw)
}

func assertPublicationError(t *testing.T, f externalStoreFixture, channel string, input PublishedResultInput, want error) {
	t.Helper()
	if _, err := f.store.Publish(t.Context(), channel, input); !errors.Is(err, want) {
		t.Fatalf("publish error = %v, want %v", err, want)
	}
}
