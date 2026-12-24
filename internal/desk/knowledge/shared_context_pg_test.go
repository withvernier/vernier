package knowledge

import (
	"context"
	"errors"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/desktest"
	"vernier/internal/desk/pgops"
	"vernier/internal/rag"
)

func TestLocalPG17SharedContext(t *testing.T) {
	db := openSharedContextPG17(t)
	p := NewLocalPG17Provider(db)
	t.Run("recall IFC and budget", func(t *testing.T) { testPGSharedContextRecall(t, p) })
	t.Run("brief CAS and audit history", func(t *testing.T) { testPGPinnedBriefCAS(t, p, db) })
	t.Run("source invalidation cascade", func(t *testing.T) { testPGSharedContextCascade(t, p, db) })
	t.Run("retain races with invalidation", func(t *testing.T) { testPGSharedContextInvalidationRace(t, p) })
}

func TestSharedContextSignalRecallBeforePropagation(t *testing.T) {
	var suite desktest.Suite
	t.Cleanup(suite.Close)
	_, db := suite.Database(t, desktest.Project)
	p, store := NewLocalPG17Provider(db), NewSignalV1Store(db)
	_, key, first := testSignalV1StoreBinding(t, store, "signal-recall", "tracker/primary")
	operator, agent := pgSharedContextPrincipals(t)
	deliver := func(signal SignalV1, status SignalV1Status) SharedContextRecord {
		t.Helper()
		receipt, err := store.Receive(t.Context(), key.Project, key.Connection, DeliveredByBoundConnection, signalV1TestBody(t, signal))
		if err != nil || receipt.Status != status {
			t.Fatalf("deliver %q: receipt %+v, error %v", signal.Revision, receipt, err)
		}
		stored, err := store.Revision(t.Context(), key, signal.Revision)
		if err != nil {
			t.Fatal(err)
		}
		record := pgSharedRecord(key.Project, "signal")
		record.Anchor = SharedContextAnchor{
			SourceURI: "urn:vernier:signal-v1:" + key.Project + "/" + url.PathEscape(key.Connection) + "/" + url.PathEscape(key.Item),
			Revision:  signal.Revision, ContentSHA256: stored.ContentSHA256,
		}
		record.Provenance.TrustLevel = rag.TrustUntrustedExternal
		return record
	}

	local := pgSharedRecord(key.Project, "local")
	retainPGEntry(t, p, agent, local, SharedContextEpisode)

	original := deliver(first, SignalV1Accepted)
	retainPGEntry(t, p, operator, original, SharedContextUntrustedObservation)
	endorsed := original
	endorsed.Provenance.TrustLevel = rag.TrustEndorsed
	retainPGBrief(t, p, operator, endorsed, 1)

	summary := pgSharedRecord(key.Project, "summary")
	summary.Provenance = original.Provenance
	summary.DerivedFrom = []SharedContextInput{pgSharedInput(original)}
	retainPGEntry(t, p, operator, summary, SharedContextUntrustedObservation)

	query := SharedContextQuery{ProjectID: key.Project, Scope: SharedContextGlobal}
	result := recallPGShared(t, p, agent, query)
	if len(result.PinnedBriefs) != 1 || result.PinnedBriefs[0].Anchor != endorsed.Anchor {
		t.Fatalf("brief recall before replacement: %+v", result)
	}
	query.Limit, query.IncludeUntrustedObservations = 3, true
	result = recallPGShared(t, p, agent, query)
	if len(result.UntrustedObservations) != 2 || result.UntrustedObservations[0].Anchor != summary.Anchor ||
		result.UntrustedObservations[1].Anchor != original.Anchor || len(result.Entries) != 1 {
		t.Fatalf("recall before replacement: %+v", result)
	}

	replacement := first
	replacement.Revision, replacement.Replaces = "updated", first.Revision
	current := deliver(replacement, SignalV1Accepted)
	retainPGEntry(t, p, operator, current, SharedContextUntrustedObservation)
	query.Limit = 2
	result = recallPGShared(t, p, agent, query)
	if len(result.PinnedBriefs) != 0 || len(result.UntrustedObservations) != 1 || result.UntrustedObservations[0].Anchor != current.Anchor ||
		len(result.Entries) != 1 || result.Entries[0].Anchor != local.Anchor {
		t.Fatalf("recall after replacement: %+v", result)
	}

	withdrawal := SignalV1{Schema: SignalV1Schema, Op: SignalV1Withdraw, Item: key.Item, Revision: "withdrawn", Replaces: replacement.Revision}
	deliver(withdrawal, SignalV1WithdrawalRecorded)
	result = recallPGShared(t, p, agent, query)
	if len(result.UntrustedObservations) != 0 || len(result.Entries) != 1 || result.Entries[0].Anchor != local.Anchor {
		t.Fatalf("recall after withdrawal: %+v", result)
	}
	var pending int
	err := db.QueryRow(t.Context(), `
		SELECT count(*) FROM signal_propagation_outbox WHERE project_id = $1 AND status = 'pending'
	`, key.Project).Scan(&pending)
	if err != nil || pending != 3 {
		t.Fatalf("expected all three deliveries to be pending propagation, got %d: %v", pending, err)
	}
}

func testPGSharedContextRecall(t *testing.T, p *LocalPG17Provider) {
	const project = "recall"
	operator, agent := pgSharedContextPrincipals(t)
	globalBrief := pgSharedRecord(project, "project-brief")
	workerBrief := pgSharedRecord(project, "worker-brief")
	workerBrief.Scope = SharedContextWorker
	planBrief := pgSharedRecord(project, "plan-brief")
	planBrief.Scope = SharedContextPlan
	for _, r := range []SharedContextRecord{globalBrief, workerBrief, planBrief} {
		retainPGBrief(t, p, operator, r, 1)
	}

	visible := pgSharedRecord(project, "visible")
	visible.ActorID, visible.RunID, visible.Status = "caller-supplied", 37, SharedContextInvalidated
	visible.RecordedAt = time.Unix(1, 0)
	retainPGEntry(t, p, agent, visible, SharedContextEpisode)
	private := pgSharedRecord(project, "private")
	private.Provenance.Confidentiality = rag.ConfidentialityPrivate
	retainPGEntry(t, p, operator, private, SharedContextObservation)
	quarantine := pgSharedRecord(project, "external")
	quarantine.Provenance.TrustLevel = rag.TrustUntrustedExternal
	quarantine.Provenance.Endorsed = true
	retainPGEntry(t, p, operator, quarantine, SharedContextUntrustedObservation)

	future := pgSharedRecord(project, "future")
	future.ValidFrom = time.Now().Add(time.Hour)
	retainPGEntry(t, p, operator, future, SharedContextEpisode)
	ended := pgSharedRecord(project, "ended")
	ended.ValidFrom = time.Now().Add(-2 * time.Hour)
	end := time.Now().Add(-time.Hour)
	ended.ValidTo = &end
	retainPGEntry(t, p, operator, ended, SharedContextEpisode)

	entry := SharedContextEntry{SharedContextRecord: pgSharedRecord(project, "laundered"), Kind: SharedContextObservation, Body: "laundered"}
	err := p.Retain(operator, SharedContextWrite{Entry: &entry, SessionProvenance: quarantine.Provenance})
	if !errors.Is(err, rag.ErrProvenanceDenied) {
		t.Fatalf("retain from external session = %v", err)
	}

	query := SharedContextQuery{ProjectID: project, Scope: SharedContextWorker, Limit: 1}
	result := recallPGShared(t, p, agent, query)
	if len(result.PinnedBriefs) != 2 || result.PinnedBriefs[0].Anchor != globalBrief.Anchor || result.PinnedBriefs[1].Anchor != workerBrief.Anchor {
		t.Fatalf("wrong pinned slices: %+v", result.PinnedBriefs)
	}
	if len(result.Entries) != 1 || result.Entries[0].Anchor != visible.Anchor || len(result.UntrustedObservations) != 0 {
		t.Fatalf("hidden entries affected the agent's budget: %+v", result)
	}
	got := result.Entries[0]
	if got.ActorID != "worker-42" || got.RunID != 37 || got.Status != SharedContextActive ||
		got.RecordedAt.Equal(visible.RecordedAt) || !got.ValidFrom.Equal(got.RecordedAt) {
		t.Fatalf("wrong persisted audit metadata: %+v", got)
	}
	if result := recallPGShared(t, p, operator, query); len(result.Entries) != 1 || result.Entries[0].Anchor != private.Anchor {
		t.Fatalf("operator did not see private entry: %+v", result)
	}
	query.IncludeUntrustedObservations = true
	query.Limit = 2
	result = recallPGShared(t, p, agent, query)
	if len(result.Entries) != 1 || len(result.UntrustedObservations) != 1 || result.UntrustedObservations[0].Anchor != quarantine.Anchor {
		t.Fatalf("quarantine recall: %+v", result)
	}
	query.Limit = 0
	if result := recallPGShared(t, p, agent, query); len(result.PinnedBriefs) != 2 || len(result.Entries)+len(result.UntrustedObservations) != 0 {
		t.Fatalf("zero-budget recall: %+v", result)
	}
	if _, err := p.Recall(t.Context(), query); !errors.Is(err, ErrSharedContextAccess) {
		t.Fatalf("unauthenticated recall = %v", err)
	}
}

func testPGPinnedBriefCAS(t *testing.T, p *LocalPG17Provider, db *pgxpool.Pool) {
	const project = "cas"
	operator, agent := pgSharedContextPrincipals(t)
	query := SharedContextQuery{ProjectID: project, Scope: SharedContextGlobal, Limit: 5}
	first := pgSharedRecord(project, "initial")
	retainPGBrief(t, p, operator, first, 1)
	dependent := pgSharedRecord(project, "dependent")
	dependent.DerivedFrom = []SharedContextInput{pgSharedInput(first)}
	retainPGEntry(t, p, agent, dependent, SharedContextObservation)
	retainPGBrief(t, p, operator, first, 2)
	if result := recallPGShared(t, p, agent, query); len(result.Entries) != 1 {
		t.Fatalf("unchanged anchor invalidated consumer: %+v", result)
	}

	bad := pgSharedRecord(project, "bad-replacement")
	bad.ValidFrom = time.Now().Add(time.Hour)
	end := time.Now()
	bad.ValidTo = &end
	if err := p.Retain(operator, pgBriefWrite(bad, 3)); err == nil {
		t.Fatal("invalid temporal interval accepted")
	}
	result := recallPGShared(t, p, agent, query)
	if len(result.PinnedBriefs) != 1 || result.PinnedBriefs[0].Revision != 2 || len(result.Entries) != 1 {
		t.Fatalf("failed insert lost revision or dependency: %+v", result)
	}

	results := make(chan error, 2)
	start := make(chan struct{})
	for _, source := range []string{"replacement-one", "replacement-two"} {
		go func() {
			<-start
			results <- p.Retain(operator, pgBriefWrite(pgSharedRecord(project, source), 3))
		}()
	}
	close(start)
	a, b := <-results, <-results
	if a == nil {
		a, b = b, a
	}
	if b != nil || !errors.Is(a, ErrPinnedBriefRevisionConflict) {
		t.Fatalf("concurrent writers got %v and %v", a, b)
	}
	result = recallPGShared(t, p, agent, query)
	if len(result.PinnedBriefs) != 1 || result.PinnedBriefs[0].Revision != 3 || len(result.Entries) != 0 {
		t.Fatalf("replacement recall: %+v", result)
	}
	var superseded int
	if err := db.QueryRow(t.Context(), `SELECT count(*) FROM shared_context_brief
		WHERE project_id = $1 AND revision IN (1, 2) AND status = 'superseded'
		  AND recorded_at <= superseded_at AND invalidated_at IS NULL`, project).Scan(&superseded); err != nil || superseded != 2 {
		t.Fatalf("expected two superseded revisions, got %d: %v", superseded, err)
	}
}

func testPGSharedContextCascade(t *testing.T, p *LocalPG17Provider, db *pgxpool.Pool) {
	const project = "cascade"
	operator, agent := pgSharedContextPrincipals(t)
	root := pgSharedRecord(project, "source")
	rootVariant := root
	rootVariant.Anchor.ContentSHA256 = "alternate-hash"
	updatedRoot := root
	updatedRoot.Anchor.Revision = "2"
	brief := pgSharedRecord(project, "brief")
	brief.DerivedFrom = []SharedContextInput{pgSharedInput(root)}
	derived := pgSharedRecord(project, "derived")
	derivedVariant := derived
	derivedVariant.Anchor.ContentSHA256 = "still-current"
	derived.DerivedFrom = []SharedContextInput{pgSharedInput(brief), pgSharedInput(rootVariant)}
	leaf := pgSharedRecord(project, "leaf")
	leaf.DerivedFrom = []SharedContextInput{pgSharedInput(derived)}
	// Closing a cycle still visits each version only once.
	derived.DerivedFrom = append(derived.DerivedFrom, pgSharedInput(leaf))
	for _, record := range []SharedContextRecord{root, rootVariant, updatedRoot, derived, derivedVariant, leaf} {
		retainPGEntry(t, p, agent, record, SharedContextObservation)
	}
	retainPGBrief(t, p, operator, brief, 1)
	other := leaf
	other.ProjectID = "other-project"
	retainPGEntry(t, p, agent, other, SharedContextObservation)

	event := SharedContextInvalidation{ProjectID: project, SourceURI: root.Anchor.SourceURI, Revision: root.Anchor.Revision, Reason: "withdrawn"}
	if err := p.Invalidate(operator, event); err != nil {
		t.Fatal(err)
	}
	query := SharedContextQuery{ProjectID: project, Scope: SharedContextGlobal, Limit: 10}
	result := recallPGShared(t, p, agent, query)
	if len(result.PinnedBriefs) != 0 || len(result.Entries) != 2 ||
		result.Entries[0].Anchor != derivedVariant.Anchor || result.Entries[1].Anchor != updatedRoot.Anchor {
		t.Fatalf("unexpected survivors: %+v", result)
	}
	query.ProjectID = other.ProjectID
	if result := recallPGShared(t, p, agent, query); len(result.Entries) != 1 {
		t.Fatalf("cascade crossed a project boundary: %+v", result)
	}

	event.Reason = "retried"
	if err := p.Invalidate(operator, event); err != nil {
		t.Fatal(err)
	}
	var roots, dependents int
	if err := db.QueryRow(t.Context(), `
		WITH closed AS (
			SELECT status, invalidated_at, valid_to FROM shared_context_entry WHERE project_id = $1
			UNION ALL
			SELECT status, invalidated_at, valid_to FROM shared_context_brief WHERE project_id = $1
		)
		SELECT count(*) FILTER (WHERE status = 'invalidated'), count(*) FILTER (WHERE status = 'stale_input')
		FROM closed JOIN shared_context_invalidation i USING (invalidated_at)
		WHERE i.project_id = $1 AND i.reason = 'withdrawn' AND i.actor_id = 'reviewer-42' AND valid_to IS NULL`,
		project).Scan(&roots, &dependents); err != nil || roots != 2 || dependents != 3 {
		t.Fatalf("invalidation history roots=%d dependents=%d: %v", roots, dependents, err)
	}
	late := pgSharedRecord(project, "late")
	late.DerivedFrom = []SharedContextInput{pgSharedInput(leaf)}
	if err := p.Retain(agent, pgEntryWrite(late, SharedContextObservation)); !errors.Is(err, ErrSharedContextStaleInput) {
		t.Fatalf("late dependent retain = %v", err)
	}
	brief.Anchor.Revision = "2"
	brief.DerivedFrom = nil
	retainPGBrief(t, p, operator, brief, 2)
}

func testPGSharedContextInvalidationRace(t *testing.T, p *LocalPG17Provider) {
	const project = "external-cascade"
	operator, agent := pgSharedContextPrincipals(t)
	root := pgSharedRecord(project, "external-anchor")
	dependent := pgSharedRecord(project, "derived")
	dependent.DerivedFrom = []SharedContextInput{pgSharedInput(root)}
	event := SharedContextInvalidation{ProjectID: project, SourceURI: root.Anchor.SourceURI, Revision: root.Anchor.Revision}

	retained := make(chan error, 1)
	go func() { retained <- p.Retain(agent, pgEntryWrite(dependent, SharedContextObservation)) }()
	invalidateErr := p.Invalidate(operator, event)
	retainErr := <-retained
	if invalidateErr != nil || (retainErr != nil && !errors.Is(retainErr, ErrSharedContextStaleInput)) {
		t.Fatalf("concurrent invalidation = %v, retain = %v", invalidateErr, retainErr)
	}
	query := SharedContextQuery{ProjectID: project, Scope: SharedContextGlobal, Limit: 5}
	if result := recallPGShared(t, p, agent, query); len(result.Entries) != 0 {
		t.Fatalf("external invalidation lost concurrent dependent: %+v", result)
	}
	if err := p.Retain(agent, pgEntryWrite(root, SharedContextObservation)); !errors.Is(err, ErrSharedContextStaleInput) {
		t.Fatalf("retain closed external revision = %v", err)
	}
}

func openSharedContextPG17(t *testing.T) *pgxpool.Pool {
	t.Helper()
	runtime, err := pgops.ResolveLocal(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	// Keep the socket path below the platform's Unix socket length limit.
	dir, err := os.MkdirTemp("/tmp", "vrn-shared-pg-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	server := pgops.Server{Root: dir, PGResolution: runtime}
	if err := server.StartContext(t.Context(), pgops.WriteFileDurable, pgops.LogNonFatalErr); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := server.Stop(); err != nil {
			t.Error(err)
		}
	})
	cfg, err := pgxpool.ParseConfig(pgops.LocalDSN)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.Host, cfg.ConnConfig.Fallbacks = dir, nil
	db, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	var version int
	if err := db.QueryRow(t.Context(), `SELECT current_setting('server_version_num')::integer`).Scan(&version); err != nil || version/10000 != 17 {
		t.Fatalf("expected PostgreSQL 17, got %d: %v", version, err)
	}
	sql, err := os.ReadFile("../sql/migrations/extra/050_shared_context_and_pinned_brief.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(t.Context(), string(sql)); err != nil {
		t.Fatal(err)
	}
	return db
}

func pgSharedContextPrincipals(t *testing.T) (operator, agent context.Context) {
	return deskkit.WithPrincipal(t.Context(), deskkit.Principal{
			Role: deskkit.RoleOperator, ActorID: "reviewer-42", ProjectRole: deskkit.ProjectRoleMaintainer,
		}), deskkit.WithPrincipal(t.Context(), deskkit.Principal{
			Role: deskkit.RoleAgent, ID: "worker-42",
		})
}

func pgSharedRecord(project, source string) SharedContextRecord {
	return SharedContextRecord{
		ProjectID: project, Scope: SharedContextGlobal,
		Anchor:     SharedContextAnchor{SourceURI: "local:" + source, Revision: "1", ContentSHA256: source + "-hash"},
		Provenance: rag.Provenance{TrustLevel: rag.TrustTrustedLocal, Confidentiality: rag.ConfidentialityPublic},
	}
}

func pgSharedInput(record SharedContextRecord) SharedContextInput {
	return SharedContextInput{SharedContextAnchor: record.Anchor, Provenance: record.Provenance}
}

func pgBriefWrite(record SharedContextRecord, revision int64) SharedContextWrite {
	brief := PinnedBrief{SharedContextRecord: record, Revision: revision, Body: record.Anchor.SourceURI}
	return SharedContextWrite{Brief: &brief, SessionProvenance: record.Provenance}
}

func pgEntryWrite(record SharedContextRecord, kind SharedContextEntryKind) SharedContextWrite {
	entry := SharedContextEntry{SharedContextRecord: record, Kind: kind, Body: record.Anchor.SourceURI}
	return SharedContextWrite{Entry: &entry, SessionProvenance: record.Provenance}
}

func retainPGBrief(t *testing.T, p *LocalPG17Provider, ctx context.Context, record SharedContextRecord, revision int64) {
	t.Helper()
	if err := p.Retain(ctx, pgBriefWrite(record, revision)); err != nil {
		t.Fatal(err)
	}
}

func retainPGEntry(t *testing.T, p *LocalPG17Provider, ctx context.Context, record SharedContextRecord, kind SharedContextEntryKind) {
	t.Helper()
	if err := p.Retain(ctx, pgEntryWrite(record, kind)); err != nil {
		t.Fatal(err)
	}
}

func recallPGShared(t *testing.T, p *LocalPG17Provider, ctx context.Context, q SharedContextQuery) SharedContextRecall {
	t.Helper()
	result, err := p.Recall(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	return result
}
