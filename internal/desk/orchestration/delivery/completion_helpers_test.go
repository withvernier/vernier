package delivery_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/completion"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/desktest"
	"vernier/internal/desk/knowledge"
	"vernier/internal/desk/orchestration/delivery"
	"vernier/internal/desk/transaction"
	"vernier/internal/gitcheck"
)

const (
	CodeFactPending     = delivery.CodeFactPending
	CodeFactIncluded    = delivery.CodeFactIncluded
	SpecFactUnknown     = delivery.SpecFactUnknown
	SpecFactNeedsUpdate = delivery.SpecFactNeedsUpdate
	SpecFactPublished   = delivery.SpecFactPublished
	SearchFactLagging   = delivery.SearchFactLagging
	SearchFactFresh     = delivery.SearchFactFresh
	SearchFactFailed    = delivery.SearchFactFailed
)

var (
	ErrPublicationOutcomeUnknown = delivery.ErrPublicationOutcomeUnknown
	BuildCodeCompletionFact      = delivery.BuildCodeCompletionFact
	NormalizeSpecPublicationFact = delivery.NormalizeSpecPublicationFact
	ComputeSearchIndexFact       = delivery.ComputeSearchIndexFact
	BuildTaskCompletionFacts     = delivery.BuildTaskCompletionFacts
	assertRowInt                 = desktest.AssertRowInt
)

type (
	SpecPublicationFact   = delivery.SpecPublicationFact
	SpecPublicationTarget = delivery.SpecPublicationTarget
	SpecPublisher         = delivery.SpecPublisher
	TaskCompletionFacts   = delivery.TaskCompletionFacts
	SearchIndexFact       = delivery.SearchIndexFact
	SearchIssue           = knowledge.SearchIssue
	card                  = desktest.Card
)

func (a *App) TaskCompletionFacts(ctx context.Context, taskIDOrKey string) (TaskCompletionFacts, bool, error) {
	return deliveryFor(a).TaskCompletionFacts(ctx, taskIDOrKey)
}

func (a *App) PublishSpecRevision(ctx context.Context, target SpecPublicationTarget, publish SpecPublisher) (SpecPublicationFact, error) {
	return deliveryFor(a).PublishSpecRevision(ctx, target, publish)
}

func (a *App) ResolveUnknownPublication(taskKey string, requestID int64, reviewedSHA, change, revision, publishedSHA string) SpecPublicationFact {
	return deliveryFor(a).ResolveUnknownPublication(taskKey, requestID, reviewedSHA, change, revision, publishedSHA)
}

func (a *App) hybridIndex() *knowledge.HybridIndex {
	return &knowledge.HybridIndex{DB: a.db, IndexLock: &a.indexMu}
}

func (a *App) verifiedIndexedSHA(ctx context.Context, repoKey, branch, candidate string) string {
	candidate = strings.TrimSpace(candidate)
	if candidate == "" || a.db == nil {
		return candidate
	}
	exists, err := a.hybridIndex().HasIndexedChunks(ctx, repoKey, branch, candidate)
	if err != nil {
		return candidate
	}
	if !exists {
		return ""
	}
	return candidate
}

func (a *App) resolveSearchFact(ctx context.Context, repoKey, branch string) SearchIndexFact {
	store := deliveryFor(a).CompletionStore()
	repo, ok := a.repos[repoKey]
	if !ok {
		if stored, has := store.GetSearchFact(repoKey, branch); has {
			return stored
		}
		return ComputeSearchIndexFact(repoKey, branch, "", "", nil, nil)
	}
	if branch == "" {
		if repoKey == a.project {
			branch = a.activeBranchName()
		} else {
			branch = repo.Branch
		}
	}
	stored, hasStored := store.GetSearchFact(repoKey, branch)
	now := time.Now().UTC()
	targetSHA, headErr := repo.Head(ctx, branch)
	if headErr != nil {
		return ComputeSearchIndexFact(repoKey, branch, stored.TargetSHA, stored.IndexedSHA, headErr, &now)
	}
	if a.db != nil && targetSHA != "" {
		exists, err := a.hybridIndex().HasIndexedChunks(ctx, repoKey, branch, targetSHA)
		if err != nil {
			return ComputeSearchIndexFact(repoKey, branch, targetSHA, stored.IndexedSHA, err, &now)
		}
		if exists {
			return store.RecordSearchFact(repoKey, branch, targetSHA, targetSHA, nil, false, now)
		}
		prevSHA := ""
		if hasStored && stored.IndexedSHA != "" && stored.IndexedSHA != targetSHA {
			prevSHA = a.verifiedIndexedSHA(ctx, repoKey, branch, stored.IndexedSHA)
		}
		var prevErr error
		if hasStored && stored.TargetSHA == targetSHA && stored.LastError != "" {
			prevErr = errors.New(stored.LastError)
		}
		return ComputeSearchIndexFact(repoKey, branch, targetSHA, prevSHA, prevErr, &now)
	}
	return ComputeSearchIndexFact(repoKey, branch, targetSHA, stored.IndexedSHA, nil, &now)
}

type deliveryMergeHarness struct{ app *App }

func (a *App) mergeService() *deliveryMergeHarness { return &deliveryMergeHarness{app: a} }

func (m *deliveryMergeHarness) ObserveGit(ctx context.Context) error {
	repo, ok := m.app.repos[m.app.project]
	if !ok || m.app.db == nil {
		return nil
	}
	commits, err := dbgen.New(m.app.db).GitWatchListPendingCommits(ctx, dbgen.GitWatchListPendingCommitsParams{
		Repo: repo.Key, Branch: repo.Branch,
	})
	if err != nil {
		return err
	}
	var reviewed, heads []string
	for _, sha := range commits {
		if head, verifyErr := repo.Verify(ctx, sha); verifyErr == nil {
			reviewed = append(reviewed, sha)
			heads = append(heads, head)
		}
	}
	if len(reviewed) == 0 {
		return nil
	}
	var nextRev int64
	err = pgx.BeginFunc(ctx, m.app.db, func(tx pgx.Tx) error {
		q := dbgen.New(tx)
		if _, err := q.LockDeskRevForUpdate(ctx); err != nil {
			return err
		}
		inserted, err := q.GitWatchInsertGitProofs(ctx, dbgen.GitWatchInsertGitProofsParams{
			Repo: repo.Key, Branch: repo.Branch, Reviewed: reviewed, Heads: heads,
		})
		if err != nil || inserted == 0 {
			return err
		}
		nextRev, err = q.BumpDeskRev(ctx)
		return err
	})
	if err == nil {
		now := time.Now().UTC()
		store := deliveryFor(m.app).CompletionStore()
		for i, sha := range reviewed {
			store.RecordCodeFact("", completion.BuildCodeCompletionFact(sha, repo.Branch, heads[i], true, &now))
		}
		if nextRev > 0 {
			m.app.stream.Publish(deskkit.StreamEvent{Rev: nextRev, Kind: "git"})
		}
	}
	return err
}

func (m *deliveryMergeHarness) ObserveSearchIndex(ctx context.Context) error {
	repo, ok := m.app.repos[m.app.project]
	if !ok || repo.Key == "" {
		return nil
	}
	now := time.Now().UTC()
	store := deliveryFor(m.app).CompletionStore()
	targetSHA, err := repo.Head(ctx, repo.Branch)
	if err != nil {
		store.RecordSearchFact(repo.Key, repo.Branch, "", "", err, true, now)
		return err
	}
	if targetSHA == "" || m.app.db == nil {
		store.RecordSearchFact(repo.Key, repo.Branch, targetSHA, "", nil, true, now)
		return nil
	}
	exists, err := m.app.hybridIndex().HasIndexedChunks(ctx, repo.Key, repo.Branch, targetSHA)
	if err != nil {
		store.RecordSearchFact(repo.Key, repo.Branch, targetSHA, "", err, true, now)
		return err
	}
	if exists {
		store.RecordSearchFact(repo.Key, repo.Branch, targetSHA, targetSHA, nil, false, now)
		return nil
	}
	prevSHA := m.app.verifiedIndexedSHA(ctx, repo.Key, repo.Branch, store.PrevIndexedSHA(repo.Key, repo.Branch))
	store.RecordSearchFact(repo.Key, repo.Branch, targetSHA, prevSHA, nil, false, now)
	return nil
}

func (m *deliveryMergeHarness) ReindexSearch(ctx context.Context) (SearchIndexFact, error) {
	return m.ReindexSearchWith(ctx, m.app.hybridIndex().Sync)
}

func (m *deliveryMergeHarness) ReindexSearchWith(ctx context.Context, syncFn func(context.Context, gitcheck.Repository, string, string) (bool, []SearchIssue, error)) (SearchIndexFact, error) {
	repo, ok := m.app.repos[m.app.project]
	if !ok || repo.Key == "" {
		return SearchIndexFact{}, errors.New("репозиторий для переиндексации не настроен")
	}
	now := time.Now().UTC()
	store := deliveryFor(m.app).CompletionStore()
	targetSHA, err := repo.Head(ctx, repo.Branch)
	if err != nil {
		return store.RecordSearchFact(repo.Key, repo.Branch, "", "", err, true, now), err
	}
	if targetSHA == "" {
		err = errors.New("не удалось определить целевой SHA для индексации")
		return store.RecordSearchFact(repo.Key, repo.Branch, "", "", err, true, now), err
	}
	indexed, _, syncErr := syncFn(ctx, repo, targetSHA, "viking://resources/"+repo.Key)
	if syncErr != nil {
		prevSHA := m.app.verifiedIndexedSHA(ctx, repo.Key, repo.Branch, store.PrevIndexedSHA(repo.Key, repo.Branch))
		return store.RecordSearchFact(repo.Key, repo.Branch, targetSHA, prevSHA, syncErr, false, now), syncErr
	}
	if indexed {
		return store.RecordSearchFact(repo.Key, repo.Branch, targetSHA, targetSHA, nil, false, now), nil
	}
	prevSHA := m.app.verifiedIndexedSHA(ctx, repo.Key, repo.Branch, store.PrevIndexedSHA(repo.Key, repo.Branch))
	return store.RecordSearchFact(repo.Key, repo.Branch, targetSHA, prevSHA, nil, false, now), nil
}

type projectFixture struct {
	client
	app *App
	git func(...string) string
}

func newProjectFixture(t *testing.T) *projectFixture {
	t.Helper()
	t.Setenv("VRN_OV_HUB_REPO", "")
	a := featureProject(t, "")
	root := a.repos[a.project].Path
	desktest.RunGit(t, root, "commit", "--allow-empty", "-m", "test: baseline")
	desktest.RunGit(t, root, "switch", "-c", "feat/one")
	f := &projectFixture{
		client: client{handler: a.Handler(testHost)},
		app:    a,
		git: func(args ...string) string {
			t.Helper()
			return desktest.RunGit(t, root, args...)
		},
	}
	f.read(t)
	return f
}

func criticalAccept(t *testing.T, c *client, cmd Command) transaction.Result {
	t.Helper()
	cmd.Rev = c.Rev
	result := acceptedAction(t, postFeature(c.handler, cmd))
	c.read(t)
	return result
}

func assertTablesExist(t *testing.T, ctx context.Context, db *pgxpool.Pool, tables ...string) {
	t.Helper()
	for _, tbl := range tables {
		var exists bool
		if err := db.QueryRow(ctx, "SELECT to_regclass($1) IS NOT NULL", tbl).Scan(&exists); err != nil {
			t.Fatal(err)
		}
		if !exists {
			t.Fatalf("expected table %s to exist after migrations", tbl)
		}
	}
}

func assertRepeatMigrateNoop(t *testing.T, ctx context.Context, app *App) {
	t.Helper()
	results, trace, err := migrationsFor(app).migrateWithTrace(ctx)
	if err != nil {
		t.Fatalf("repeat migrateWithTrace failed: %v", err)
	}
	if len(results) != 0 {
		t.Fatalf("expected 0 goose migrations on repeat run, got %d", len(results))
	}
	seen := make(map[string]int, len(trace))
	allowed := map[string]bool{"000_create_schema.sql": true, "011_trgm_extension.sql": true, "012_search_trgm_index.sql": true}
	for _, name := range trace {
		if seen[name]++; seen[name] > 1 {
			t.Fatalf("migration %s executed %d times in a single migrate run: %v", name, seen[name], trace)
		}
		if !allowed[name] {
			t.Fatalf("unexpected schema migration %s re-applied on already-migrated DB: %v", name, trace)
		}
	}
}

func doCloseTaskReq(t *testing.T, handler http.Handler, host, method, path, actor string, body map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatalf("marshal: %v", err)
		}
	}
	req := httptest.NewRequest(method, "http://"+host+path, &buf)
	req.Host = host
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("Origin", "http://"+host)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if actor == "" || actor == "operator" {
		attachOperatorSession(req, handler, host)
	} else {
		req.Header.Set("X-VRN-Actor", actor)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}
