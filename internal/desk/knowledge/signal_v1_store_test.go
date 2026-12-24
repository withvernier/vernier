package knowledge

import (
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/desktest"
	"vernier/internal/rag"
	"vernier/internal/security"
)

func TestSignalV1Store(t *testing.T) {
	var suite desktest.Suite
	t.Cleanup(suite.Close)
	_, pool := suite.Database(t, desktest.Project)
	var version int
	if err := pool.QueryRow(t.Context(), "SELECT current_setting('server_version_num')::integer").Scan(&version); err != nil || version/10000 != 17 {
		t.Fatalf("PostgreSQL 17 required, got version %d (%v)", version, err)
	}
	store := NewSignalV1Store(pool)
	t.Run("receipt matrix", func(t *testing.T) { testSignalV1StoreReceipts(t, store) })
	t.Run("history and cascade", func(t *testing.T) { testSignalV1StoreCascade(t, store) })
	t.Run("concurrent delivery and link registration", func(t *testing.T) { testSignalV1StoreConcurrent(t, store) })
	t.Run("transaction rollback", func(t *testing.T) { testSignalV1StoreRollback(t, store, pool) })
	t.Run("decision provenance", func(t *testing.T) { testSignalV1StoreDecision(t, store, pool) })
}

func testSignalV1StoreBinding(t *testing.T, store *SignalV1Store, project, id string) (Connection, SignalV1ItemKey, SignalV1) {
	t.Helper()
	connection := signalV1TestConnection()
	connection.Project, connection.ID = project, id
	if err := store.PutConnection(t.Context(), connection); err != nil {
		t.Fatal(err)
	}
	signal := signalV1TestObservation(t)
	signal.Thread = "topic/1"
	key := SignalV1ItemKey{Project: project, Connection: id, Item: signal.Item}
	return connection, key, signal
}

func assertSignalV1StoreReceipt(t *testing.T, store *SignalV1Store, key SignalV1ItemKey, body []byte, want SignalV1Receipt) {
	t.Helper()
	got, err := store.Receive(t.Context(), key.Project, key.Connection, DeliveredByBoundConnection, body)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("receipt %+v (event %+v), want %+v (event %+v), error %v", got, got.Event, want, want.Event, err)
	}
}

func testSignalV1StoreReceipts(t *testing.T, store *SignalV1Store) {
	connection, key, first := testSignalV1StoreBinding(t, store, "receipts", "tracker")
	var ledger SignalV1Ledger
	verify := func(t *testing.T, body []byte, status SignalV1Status) {
		t.Helper()
		want, err := ledger.Receive(connection, DeliveredByBoundConnection, body)
		if err != nil || want.Status != status {
			t.Fatalf("ledger returned %+v (%v), want %s", want, err, status)
		}
		assertSignalV1StoreReceipt(t, store, key, body, want)
	}
	replay := first
	replay.Author.Kind = ""
	changed := first
	changed.Text = "Changed replay"
	next := first
	next.Revision, next.Replaces, next.Thread = "a1", first.Revision, ""
	badThread := next
	badThread.Thread = "topic/2"
	outOfOrder := next
	outOfOrder.Revision = "out-of-order"
	withdraw := SignalV1{Schema: SignalV1Schema, Op: SignalV1Withdraw, Item: key.Item, Revision: "end", Replaces: next.Revision}
	late := next
	late.Revision, late.Replaces = "late", withdraw.Revision
	verify(t, []byte(`{"schema":"signal.v1","unexpected":true}`), SignalV1InvalidRevision)
	for _, test := range []struct {
		name   string
		signal SignalV1
		status SignalV1Status
	}{
		{"initial CAS", next, SignalV1RevisionConflict},
		{"first delivery", first, SignalV1Accepted},
		{"normalized replay", replay, SignalV1Duplicate},
		{"reused key", changed, SignalV1KeyConflict},
		{"thread conflict", badThread, SignalV1ThreadConflict},
		{"update", next, SignalV1Accepted},
		{"out of order", outOfOrder, SignalV1RevisionConflict},
		{"final withdrawal", withdraw, SignalV1WithdrawalRecorded},
		{"withdrawal replay", withdraw, SignalV1Duplicate},
		{"historical replay", replay, SignalV1Duplicate},
		{"post-withdrawal write", late, SignalV1Withdrawn},
	} {
		t.Run(test.name, func(t *testing.T) { verify(t, signalV1TestBody(t, test.signal), test.status) })
	}
	for _, state := range []ConnectionState{ConnectionPaused, ConnectionRevoked} {
		connection.State = state
		if err := store.PutConnection(t.Context(), connection); err != nil {
			t.Fatal(err)
		}
		verify(t, signalV1TestBody(t, withdraw), SignalV1Paused)
	}
	if _, err := store.Receive(t.Context(), key.Project, "missing", DeliveredByBoundConnection, signalV1TestBody(t, first)); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("unknown connection: %v", err)
	}
	_, tombstoneKey, _ := testSignalV1StoreBinding(t, store, key.Project, "empty-history")
	withdraw.Replaces = ""
	assertSignalV1StoreReceipt(t, store, tombstoneKey, signalV1TestBody(t, withdraw), SignalV1Receipt{
		Status: SignalV1WithdrawalRecorded, Head: withdraw.Revision,
	})
}

func testSignalV1StoreCascade(t *testing.T, store *SignalV1Store) {
	connection, key, first := testSignalV1StoreBinding(t, store, "cascade", "tracker")
	_, otherProject, _ := testSignalV1StoreBinding(t, store, "cascade-other", key.Connection)
	_, otherConnection, _ := testSignalV1StoreBinding(t, store, key.Project, "other")
	for _, scope := range []SignalV1ItemKey{key, otherProject, otherConnection} {
		assertSignalV1StoreReceipt(t, store, scope, signalV1TestBody(t, first), SignalV1Receipt{Status: SignalV1Accepted, Head: first.Revision})
		for _, kind := range []string{"claim", "draft", "memory"} {
			if err := store.AddBasisLink(t.Context(), scope, first.Revision, kind, "version-1"); err != nil {
				t.Fatal(err)
			}
		}
	}
	connection.DefaultConfidentiality = "public"
	if err := store.PutConnection(t.Context(), connection); err != nil {
		t.Fatal(err)
	}
	second := first
	second.Revision, second.Replaces, second.Text = "a1", first.Revision, "Changed"
	got, err := store.Receive(t.Context(), key.Project, key.Connection, DeliveredByAssistantRelay, signalV1TestBody(t, second))
	want := SignalV1Event{Kind: SignalV1StaleInput, Input: key, Revision: first.Revision, NewRevision: second.Revision, Op: SignalV1Observe, Confidentiality: "private"}
	if err != nil || got.Status != SignalV1Accepted || got.Event == nil || *got.Event != want {
		t.Fatalf("replacement %+v (event %+v), error %v", got, got.Event, err)
	}
	if err := store.AddBasisLink(t.Context(), key, first.Revision, "memory", "late"); err != nil {
		t.Fatal(err)
	}
	if err := store.AddBasisLink(t.Context(), key, second.Revision, "claim", "version-2"); err != nil {
		t.Fatal(err)
	}
	if err := store.AddBasisLink(t.Context(), key, second.Revision, "claim", "version-2"); err != nil {
		t.Fatal(err)
	}
	withdraw := SignalV1{Schema: SignalV1Schema, Op: SignalV1Withdraw, Item: key.Item, Revision: "end", Replaces: second.Revision}
	want.Revision, want.NewRevision, want.Op, want.Confidentiality = second.Revision, withdraw.Revision, SignalV1Withdraw, "public"
	assertSignalV1StoreReceipt(t, store, key, signalV1TestBody(t, withdraw), SignalV1Receipt{
		Status: SignalV1WithdrawalRecorded, Head: withdraw.Revision, Event: &want,
	})
	if err := store.AddBasisLink(t.Context(), key, withdraw.Revision, "draft", "version-3"); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("withdrawal used as an observation: %v", err)
	}

	history, err := store.ListRevisions(t.Context(), key)
	if err != nil || len(history) != 3 {
		t.Fatalf("history %+v, error %v", history, err)
	}
	old, updated, tombstone := history[0], history[1], history[2]
	if old.Envelope != first || updated.Envelope != second || tombstone.Envelope != withdraw {
		t.Fatalf("unexpected revision history: %+v", history)
	}
	if old.Confidentiality != "private" || old.DeliveredBy != DeliveredByBoundConnection ||
		updated.Confidentiality != "public" || updated.DeliveredBy != DeliveredByAssistantRelay ||
		old.Integrity != security.TrustUntrustedExternal || updated.Integrity != security.TrustUntrustedExternal ||
		len(old.ContentSHA256) != 64 || old.ContentSHA256 == updated.ContentSHA256 {
		t.Fatalf("unexpected revision provenance: %+v", history)
	}
	if old.SupersededAt == nil || old.InvalidatedAt != nil || old.ValidTo == nil ||
		!old.ValidTo.Equal(*old.SupersededAt) || !old.SupersededAt.Equal(updated.RecordedAt) ||
		updated.InvalidatedAt == nil || updated.SupersededAt != nil || updated.ValidTo == nil ||
		!updated.ValidTo.Equal(*updated.InvalidatedAt) || !updated.InvalidatedAt.Equal(tombstone.ValidFrom) ||
		tombstone.ValidTo != nil {
		t.Fatalf("unexpected history times: %+v", history)
	}
	assertSignalV1StoreLinks(t, store, key, first.Revision, 4, old.ValidTo)
	assertSignalV1StoreLinks(t, store, key, second.Revision, 1, updated.ValidTo)
	assertSignalV1StoreLinks(t, store, otherProject, first.Revision, 3, nil)
	assertSignalV1StoreLinks(t, store, otherConnection, first.Revision, 3, nil)
	heads, err := store.ListSignals(t.Context(), key.Project, key.Connection)
	if err != nil || len(heads) != 1 || heads[0].Envelope != withdraw {
		t.Fatalf("heads %+v, error %v", heads, err)
	}
	if _, err := store.Revision(t.Context(), otherProject, second.Revision); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("revision read crossed project scope: %v", err)
	}
}

func assertSignalV1StoreLinks(t *testing.T, store *SignalV1Store, key SignalV1ItemKey, revision string, count int, staleAt *time.Time) {
	t.Helper()
	links, err := store.BasisLinks(t.Context(), key, revision)
	if err != nil || len(links) != count {
		t.Fatalf("basis links %+v, want %d, error %v", links, count, err)
	}
	for _, link := range links {
		if staleAt == nil && (link.Status != "active" || link.StaleAt != nil) ||
			staleAt != nil && (link.Status != SignalV1StaleInput || link.StaleAt == nil || !link.StaleAt.Equal(*staleAt)) {
			t.Fatalf("unexpected basis link %+v for stale time %v", link, staleAt)
		}
	}
}

func testSignalV1StoreConcurrent(t *testing.T, store *SignalV1Store) {
	_, key, first := testSignalV1StoreBinding(t, store, "racing", "tracker")
	// Separate store instances must use the same database lock.
	other := NewSignalV1Store(store.db)
	assertSignalV1StoreRace(t, [2]*SignalV1Store{store, other}, key, [2]SignalV1{first, first}, SignalV1Duplicate)
	second, competing := first, first
	second.Revision, second.Replaces = "a1", first.Revision
	competing.Revision, competing.Replaces = "a2", first.Revision
	var linkErr error
	var wg sync.WaitGroup
	wg.Go(func() {
		linkErr = other.AddBasisLink(t.Context(), key, first.Revision, "draft", "racing-draft")
	})
	assertSignalV1StoreRace(t, [2]*SignalV1Store{store, other}, key, [2]SignalV1{second, competing}, SignalV1RevisionConflict)
	wg.Wait()
	if linkErr != nil {
		t.Fatal(linkErr)
	}
	revision, err := other.Revision(t.Context(), key, first.Revision)
	if err != nil || revision.ValidTo == nil {
		t.Fatalf("closed revision %+v, error %v", revision, err)
	}
	assertSignalV1StoreLinks(t, other, key, first.Revision, 1, revision.ValidTo)
}

func assertSignalV1StoreRace(t *testing.T, stores [2]*SignalV1Store, key SignalV1ItemKey, signals [2]SignalV1, losingStatus SignalV1Status) {
	t.Helper()
	type result struct {
		receipt SignalV1Receipt
		err     error
	}
	start := make(chan struct{})
	results := make(chan result, len(signals))
	for i, signal := range signals {
		body := signalV1TestBody(t, signal)
		go func() {
			<-start
			receipt, err := stores[i].Receive(t.Context(), key.Project, key.Connection, DeliveredByBoundConnection, body)
			results <- result{receipt, err}
		}()
	}
	close(start)
	counts := make(map[SignalV1Status]int)
	for range signals {
		got := <-results
		if got.err != nil {
			t.Error(got.err)
		}
		counts[got.receipt.Status]++
	}
	if counts[SignalV1Accepted] != 1 || counts[losingStatus] != 1 {
		t.Fatalf("racing receipts %v, want one acceptance and one %s", counts, losingStatus)
	}
}

func testSignalV1StoreRollback(t *testing.T, store *SignalV1Store, pool *pgxpool.Pool) {
	_, key, first := testSignalV1StoreBinding(t, store, "rollback", "tracker")
	assertSignalV1StoreReceipt(t, store, key, signalV1TestBody(t, first), SignalV1Receipt{
		Status: SignalV1Accepted, Head: first.Revision,
	})
	if err := store.AddBasisLink(t.Context(), key, first.Revision, "draft", "draft"); err != nil {
		t.Fatal(err)
	}
	desktest.MustExec(t, t.Context(), pool, `
		ALTER TABLE external_signal_revision ADD CONSTRAINT signal_test_reject_insert
		CHECK (revision <> 'reject-this-insert')`)
	second := first
	second.Revision, second.Replaces = "reject-this-insert", first.Revision
	got, err := store.Receive(t.Context(), key.Project, key.Connection, DeliveredByBoundConnection, signalV1TestBody(t, second))
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.ConstraintName != "signal_test_reject_insert" || got != (SignalV1Receipt{}) {
		t.Fatalf("failed delivery returned %+v, error %v", got, err)
	}
	heads, err := store.ListSignals(t.Context(), key.Project, key.Connection)
	if err != nil || len(heads) != 1 || heads[0].Envelope != first {
		t.Fatalf("rollback heads: %+v, error %v", heads, err)
	}
	assertSignalV1StoreLinks(t, store, key, first.Revision, 1, nil)
}

func testSignalV1StoreDecision(t *testing.T, store *SignalV1Store, pool *pgxpool.Pool) {
	ctx := t.Context()
	var taskID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO task(id, kind, title, owner_id)
		VALUES (gen_random_uuid(), 'work', 'Signal provenance', 'author') RETURNING id::text`).Scan(&taskID); err != nil {
		t.Fatal(err)
	}
	desktest.MustExec(t, ctx, pool, "INSERT INTO plan (task_id, rev, body_ref) VALUES ($1, 1, 'body')", taskID)
	desktest.MustExec(t, ctx, pool, "INSERT INTO plan_part (task_id, plan_rev, part) VALUES ($1, 1, 'R1')", taskID)
	desktest.MustExec(t, ctx, pool, "INSERT INTO criterion (task_id, code, revision, meaning) VALUES ($1, 'C1', 1, 'Check')", taskID)
	desktest.MustExec(t, ctx, pool, "INSERT INTO part_criterion (task_id, plan_rev, part, code, revision) VALUES ($1, 1, 'R1', 'C1', 1)", taskID)
	var requestID int64
	if err := pool.QueryRow(ctx, `
		INSERT INTO review_request (task_id, plan_rev, reviewer, requested_by, artifact_ref)
		VALUES ($1, 1, 'reviewer', 'author', 'body') RETURNING id`, taskID).Scan(&requestID); err != nil {
		t.Fatal(err)
	}
	if err := store.RecordDecisionOrigin(ctx, requestID, rag.OriginHumanDirect); err == nil {
		t.Fatal("origin accepted before the decision existed")
	}
	desktest.MustExec(t, ctx, pool, "INSERT INTO decision (request_id, actor_id, verdict) VALUES ($1, 'reviewer', 'approve')", requestID)
	if _, err := store.DecisionOrigin(ctx, requestID); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("legacy decision origin: %v", err)
	}
	if err := store.RecordDecisionOrigin(ctx, requestID, "unsupported"); err == nil {
		t.Fatal("accepted unsupported origin")
	}
	for range 2 {
		if err := store.RecordDecisionOrigin(ctx, requestID, rag.OriginHumanDirect); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.RecordDecisionOrigin(ctx, requestID, rag.OriginDelegatedAuto); !errors.Is(err, ErrDecisionOriginConflict) {
		t.Fatalf("origin replacement: %v", err)
	}
	if _, err := pool.Exec(ctx, "UPDATE decision_origin SET origin = 'delegated_auto' WHERE request_id = $1", requestID); err == nil {
		t.Fatal("database let a recorded origin change")
	}
	if got, err := store.DecisionOrigin(ctx, requestID); err != nil || got != rag.OriginHumanDirect {
		t.Fatalf("decision origin %q, error %v", got, err)
	}
}
