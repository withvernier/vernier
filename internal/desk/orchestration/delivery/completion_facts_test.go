package delivery_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"vernier/internal/desk/orchestration/delivery"
	"vernier/internal/gitcheck"
)

func TestCompletionFactsPureIndependence(t *testing.T) {
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)

	code := BuildCodeCompletionFact("sha-code", "main", "sha-head", true, &now)
	if code.Status != CodeFactIncluded || !code.AncestorOfTarget || code.ObservedHead != "sha-head" {
		t.Fatalf("unexpected included code fact: %+v", code)
	}
	pendingCode := BuildCodeCompletionFact("sha-code", "main", "", false, nil)
	if pendingCode.Status != CodeFactPending || pendingCode.AncestorOfTarget {
		t.Fatalf("unexpected pending code fact: %+v", pendingCode)
	}

	unknownSpec := NormalizeSpecPublicationFact(SpecPublicationFact{
		Status:       SpecFactUnknown,
		Revision:     "spec@plan-1",
		ReviewedSHA:  "sha-code",
		CanAutoRetry: true, // must be forced false
		LastError:    "timeout",
	})
	if unknownSpec.CanAutoRetry || unknownSpec.AllowsAutoRetry() {
		t.Fatalf("unknown publication must never allow auto-retry: %+v", unknownSpec)
	}

	laggingSearch := ComputeSearchIndexFact("repo-1", "main", "sha-new", "sha-prev", errors.New("embedder down"), &now)
	if laggingSearch.Status != SearchFactLagging || !laggingSearch.Lagging || !laggingSearch.CanReindex {
		t.Fatalf("expected lagging search fact with reindex allowed: %+v", laggingSearch)
	}
	if laggingSearch.IndexedSHA != "sha-prev" || laggingSearch.TargetSHA != "sha-new" || laggingSearch.LastError != "embedder down" {
		t.Fatalf("unexpected lagging search details: %+v", laggingSearch)
	}

	facts := BuildTaskCompletionFacts("task-1", "VRN-334", "approve", code, unknownSpec, laggingSearch)
	if !facts.AcceptanceValid || facts.AcceptanceVerdict != "approve" {
		t.Fatalf("search lag and unknown spec must not invalidate acceptance: %+v", facts)
	}
	if !facts.Code.AncestorOfTarget || facts.Code.Status != CodeFactIncluded {
		t.Fatalf("code fact changed unexpectedly: %+v", facts.Code)
	}
	if facts.Spec.CanAutoRetry || !facts.Search.Lagging || !facts.Search.CanReindex {
		t.Fatalf("independent fact invariants violated: %+v", facts)
	}

	freshSearch := ComputeSearchIndexFact("repo-1", "main", "sha-new", "sha-new", nil, &now)
	if freshSearch.Status != SearchFactFresh || freshSearch.Lagging || freshSearch.CanReindex {
		t.Fatalf("expected fresh search fact: %+v", freshSearch)
	}
	returned := BuildTaskCompletionFacts("task-2", "VRN-335", "return", pendingCode, SpecPublicationFact{}, freshSearch)
	if returned.AcceptanceValid || returned.Code.AncestorOfTarget {
		t.Fatalf("fresh search must not mark returned/unmerged work as accepted: %+v", returned)
	}
}

func TestCompletionFactsSearchLagKeepsAcceptanceAndAllowsReindex(t *testing.T) {
	f := newProjectFixture(t)
	ctx := t.Context()
	repo := f.app.repos[f.app.project]

	// 1. Seed and index an initial target-branch revision (sha1).
	writeCompletionFactFile(t, repo.Path, "docs/guide.md", "# Guide\nInitial indexed revision.\n")
	f.git("add", "--", "docs/guide.md")
	f.git("commit", "-m", "test: initial docs")
	sha1 := f.git("rev-parse", "HEAD")
	f.git("update-ref", "refs/heads/main", sha1)

	initialSearch, err := f.app.mergeService().ReindexSearch(ctx)
	if err != nil {
		t.Fatalf("initial reindex failed: %v", err)
	}
	if initialSearch.Status != SearchFactFresh || initialSearch.IndexedSHA != sha1 || initialSearch.TargetSHA != sha1 || initialSearch.Lagging || initialSearch.CanReindex {
		t.Fatalf("expected fresh search at sha1, got %+v", initialSearch)
	}

	// 2. Accept and merge a new task commit (sha2) onto main without reindexing yet.
	sha2 := submitKnowledge(t, f, "search-lag-change")
	f.git("update-ref", "refs/heads/main", sha2)
	if err := f.app.mergeService().ObserveGit(ctx); err != nil {
		t.Fatalf("observeGit: %v", err)
	}
	if err := f.app.mergeService().ObserveSearchIndex(ctx); err != nil {
		t.Fatalf("observeSearchIndex: %v", err)
	}
	f.read(t)
	if len(f.Tasks) == 0 || f.Tasks[0].State != "evidence_complete" {
		t.Fatalf("expected accepted task in evidence_complete, got %+v", f.Tasks)
	}
	taskKey := fmt.Sprintf("VRN-%d", f.Tasks[0].Number)

	lagFacts, found, err := f.app.TaskCompletionFacts(ctx, taskKey)
	if err != nil || !found {
		t.Fatalf("TaskCompletionFacts(%s): found=%v err=%v", taskKey, found, err)
	}
	if !lagFacts.AcceptanceValid || lagFacts.Code.Status != CodeFactIncluded || !lagFacts.Code.AncestorOfTarget || lagFacts.Code.ReviewedSHA != sha2 || lagFacts.Code.ObservedHead != sha2 {
		t.Fatalf("acceptance/code fact must remain valid while index lags: %+v", lagFacts)
	}
	if lagFacts.Search.Status != SearchFactLagging || !lagFacts.Search.Lagging || !lagFacts.Search.CanReindex || lagFacts.Search.TargetSHA != sha2 || lagFacts.Search.IndexedSHA != sha1 {
		t.Fatalf("expected lagging search fact showing previous SHA %s vs target %s, got %+v", sha1, sha2, lagFacts.Search)
	}

	// 3. Indexing failure records error on search fact while keeping acceptance and previous indexed SHA intact.
	boom := errors.New("search index write timeout")
	failedSearch, err := f.app.mergeService().ReindexSearchWith(ctx, func(context.Context, gitcheck.Repository, string, string) (bool, []SearchIssue, error) {
		return false, nil, boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("expected boom error, got %v", err)
	}
	if failedSearch.Status != SearchFactLagging || failedSearch.IndexedSHA != sha1 || failedSearch.TargetSHA != sha2 || !failedSearch.CanReindex || !strings.Contains(failedSearch.LastError, boom.Error()) {
		t.Fatalf("unexpected failed search fact: %+v", failedSearch)
	}
	afterFail, found, err := f.app.TaskCompletionFacts(ctx, taskKey)
	if err != nil || !found {
		t.Fatalf("TaskCompletionFacts after failure: found=%v err=%v", found, err)
	}
	if !afterFail.AcceptanceValid || !afterFail.Code.AncestorOfTarget || !strings.Contains(afterFail.Search.LastError, boom.Error()) || !afterFail.Search.CanReindex {
		t.Fatalf("index failure must stay separate from acceptance: %+v", afterFail)
	}

	// 4. Explicit re-indexing catches up to sha2 and clears lag + error.
	recovered, err := f.app.mergeService().ReindexSearch(ctx)
	if err != nil {
		t.Fatalf("ReindexSearch recovery: %v", err)
	}
	if recovered.Status != SearchFactFresh || recovered.IndexedSHA != sha2 || recovered.TargetSHA != sha2 || recovered.Lagging || recovered.CanReindex || recovered.LastError != "" {
		t.Fatalf("expected fresh recovered search fact, got %+v", recovered)
	}
	afterRecovery, found, err := f.app.TaskCompletionFacts(ctx, taskKey)
	if err != nil || !found {
		t.Fatalf("TaskCompletionFacts after recovery: found=%v err=%v", found, err)
	}
	if !afterRecovery.AcceptanceValid || afterRecovery.Search.Status != SearchFactFresh || afterRecovery.Search.IndexedSHA != sha2 {
		t.Fatalf("unexpected facts after recovery: %+v", afterRecovery)
	}
}

func TestCompletionFactsSearchFailureWithNoPriorIndex(t *testing.T) {
	f := newProjectFixture(t)
	ctx := t.Context()

	sha := submitKnowledge(t, f, "no-prior-index")
	f.git("update-ref", "refs/heads/main", sha)
	if err := f.app.mergeService().ObserveGit(ctx); err != nil {
		t.Fatalf("observeGit: %v", err)
	}
	f.read(t)
	taskKey := fmt.Sprintf("VRN-%d", f.Tasks[0].Number)

	boom := errors.New("postgres disk full")
	fact, err := f.app.mergeService().ReindexSearchWith(ctx, func(context.Context, gitcheck.Repository, string, string) (bool, []SearchIssue, error) {
		return false, nil, boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("expected error %v, got %v", boom, err)
	}
	if fact.Status != SearchFactFailed || fact.IndexedSHA != "" || fact.TargetSHA != sha || !fact.Lagging || !fact.CanReindex || !strings.Contains(fact.LastError, boom.Error()) {
		t.Fatalf("unexpected failed search fact without prior index: %+v", fact)
	}
	cardFacts, found, err := f.app.TaskCompletionFacts(ctx, taskKey)
	if err != nil || !found {
		t.Fatalf("TaskCompletionFacts: found=%v err=%v", found, err)
	}
	if !cardFacts.AcceptanceValid || !cardFacts.Code.AncestorOfTarget || cardFacts.Search.Status != SearchFactFailed || !cardFacts.Search.CanReindex {
		t.Fatalf("index failure without prior index must not erase acceptance: %+v", cardFacts)
	}
}

func TestCompletionFactsSpecPublicationLifecycleFromRefresh(t *testing.T) {
	t.Run("gaps_recorded_as_needs_update", func(t *testing.T) {
		f := newProjectFixture(t)
		ctx := t.Context()
		sha := submitKnowledge(t, f, "facts-gap")
		f.git("update-ref", "refs/heads/main", sha)
		if err := f.app.mergeService().ObserveGit(ctx); err != nil {
			t.Fatalf("observeGit: %v", err)
		}
		if err := deliveryFor(f.app).RefreshKnowledge(ctx); err != nil {
			t.Fatalf("refreshKnowledge: %v", err)
		}
		f.read(t)
		taskKey := fmt.Sprintf("VRN-%d", f.Tasks[0].Number)
		facts, found, err := f.app.TaskCompletionFacts(ctx, taskKey)
		if err != nil || !found {
			t.Fatalf("TaskCompletionFacts: found=%v err=%v", found, err)
		}
		if !facts.Code.AncestorOfTarget || facts.Spec.Status != SpecFactNeedsUpdate || facts.Spec.Change != "facts-gap" || facts.Spec.LetterID == 0 || facts.Spec.PublishedSHA != "" {
			t.Fatalf("expected spec needs_update with letter, got %+v", facts)
		}
	})

	t.Run("promoted_and_archived_recorded_as_published_with_revision_and_sha", func(t *testing.T) {
		f := newProjectFixture(t)
		ctx := t.Context()
		reviewedSHA := submitKnowledge(t, f, "facts-done")
		repo := f.app.repos[f.app.project]
		writeCompletionFactFile(t, repo.Path, "openspec/specs/mail/spec.md", "## Requirements\n### Requirement: facts-done\nSystem SHALL export.\n#### Scenario: Example\n- **WHEN** asked\n- **THEN** export\n- Test: example.go#TestExport\n")
		archiveDir := filepath.Join(repo.Path, "openspec/changes/archive")
		if err := os.MkdirAll(archiveDir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(filepath.Join(repo.Path, "openspec/changes/facts-done"), filepath.Join(archiveDir, "facts-done")); err != nil {
			t.Fatal(err)
		}
		f.git("add", "-A", "--", "openspec")
		f.git("commit", "-m", "test: promote and archive facts-done")
		headSHA := f.git("rev-parse", "HEAD")
		f.git("update-ref", "refs/heads/main", headSHA)
		if err := f.app.mergeService().ObserveGit(ctx); err != nil {
			t.Fatalf("observeGit: %v", err)
		}
		if err := deliveryFor(f.app).RefreshKnowledge(ctx); err != nil {
			t.Fatalf("refreshKnowledge: %v", err)
		}
		f.read(t)
		taskKey := fmt.Sprintf("VRN-%d", f.Tasks[0].Number)
		facts, found, err := f.app.TaskCompletionFacts(ctx, taskKey)
		if err != nil || !found {
			t.Fatalf("TaskCompletionFacts: found=%v err=%v", found, err)
		}
		if facts.Spec.Status != SpecFactPublished || facts.Spec.PublishedSHA != headSHA || facts.Spec.ReviewedSHA != reviewedSHA || facts.Spec.Change != "facts-done" || !strings.Contains(facts.Spec.Revision, "facts-done") || facts.Spec.CanAutoRetry {
			t.Fatalf("expected published spec fact with revision and SHA %s, got %+v", headSHA, facts.Spec)
		}
	})
}

func TestCompletionFactsPublicationUnknownNeverAutoRetries(t *testing.T) {
	t.Run("spec_revision_publisher_blocks_auto_retry_on_unknown", func(t *testing.T) {
		app := &App{}
		var calls atomic.Int32
		target := SpecPublicationTarget{
			TaskKey:     "VRN-334",
			RequestID:   77,
			Change:      "completion-facts",
			Revision:    "completion-facts@plan-1",
			ReviewedSHA: "aaaa1111",
		}
		pubErr := errors.New("connection reset after write")
		fact1, err := app.PublishSpecRevision(t.Context(), target, func(context.Context, SpecPublicationTarget) (string, error) {
			calls.Add(1)
			return "", pubErr
		})
		if !errors.Is(err, pubErr) {
			t.Fatalf("expected %v, got %v", pubErr, err)
		}
		if fact1.Status != SpecFactUnknown || fact1.CanAutoRetry || fact1.AllowsAutoRetry() || calls.Load() != 1 {
			t.Fatalf("unexpected unknown spec fact: %+v calls=%d", fact1, calls.Load())
		}

		// Automatic retry must be refused without invoking the publisher again.
		fact2, err := app.PublishSpecRevision(t.Context(), target, func(context.Context, SpecPublicationTarget) (string, error) {
			calls.Add(1)
			return "bbbb2222", nil
		})
		if !errors.Is(err, ErrPublicationOutcomeUnknown) {
			t.Fatalf("expected ErrPublicationOutcomeUnknown, got %v", err)
		}
		if fact2.Status != SpecFactUnknown || fact2.CanAutoRetry || calls.Load() != 1 {
			t.Fatalf("unknown publication must not auto-retry: %+v calls=%d", fact2, calls.Load())
		}

		// Explicit manual confirmation resolves the unknown outcome cleanly.
		resolved := app.ResolveUnknownPublication(target.TaskKey, target.RequestID, target.ReviewedSHA, target.Change, target.Revision, "bbbb2222")
		if resolved.Status != SpecFactPublished || resolved.PublishedSHA != "bbbb2222" || resolved.Revision != target.Revision || resolved.CanAutoRetry {
			t.Fatalf("unexpected resolved fact: %+v", resolved)
		}
		idempotent, err := app.PublishSpecRevision(t.Context(), target, func(context.Context, SpecPublicationTarget) (string, error) {
			calls.Add(1)
			return "cccc3333", nil
		})
		if err != nil || idempotent.PublishedSHA != "bbbb2222" || calls.Load() != 1 {
			t.Fatalf("expected idempotent published fact without extra calls, got %+v err=%v calls=%d", idempotent, err, calls.Load())
		}
	})

	t.Run("jira_publish_comment_blocks_auto_retry_after_unknown", func(t *testing.T) {
		var calls atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
		}))
		t.Cleanup(server.Close)

		app := featureProject(t, server.URL)
		c := client{handler: app.Handler(testHost)}
		c.read(t)
		taskID := c.post(t, Command{Action: "create", Title: "Publication guard", Repo: "none"}, 200)
		c.post(t, Command{Action: "plan", Task: taskID, Rows: []Criteria{{Text: "Publish once"}}}, 200)
		c.post(t, Command{Action: "approve", ID: c.Tasks[0].Request}, 200)

		submit := Command{Action: "submit", Task: taskID, Part: "R1", Body: "Done", Issue: "TEST-500", JiraBody: "Release note", Rev: c.Rev}
		res := acceptedAction(t, postFeature(c.handler, submit))
		c.read(t)

		approve := Command{Action: "approve", ID: res.Request, Publish: true, Rev: c.Rev}
		approved := acceptedAction(t, postFeature(c.handler, approve))
		if approved.Delivery != "unknown" || calls.Load() != 1 {
			t.Fatalf("expected unknown delivery after 1 call, got %+v calls=%d", approved, calls.Load())
		}

		// Direct automatic retry of publishComment must NOT call Jira a second time.
		if retry := deliveryFor(app).PublishComment(t.Context(), res.Request); retry != "unknown" || calls.Load() != 1 {
			t.Fatalf("expected blocked retry with 1 total call, got %q calls=%d", retry, calls.Load())
		}

		facts, found, err := app.TaskCompletionFacts(t.Context(), taskID)
		if err != nil || !found {
			t.Fatalf("TaskCompletionFacts: found=%v err=%v", found, err)
		}
		if !facts.AcceptanceValid || facts.Spec.Status != SpecFactUnknown || facts.Spec.CanAutoRetry {
			t.Fatalf("expected valid acceptance with non-retrying unknown spec fact, got %+v", facts)
		}
	})
}

func TestCompletionFactsConcurrentAccess(t *testing.T) {
	app := &App{}
	store := deliveryFor(app).CompletionStore()
	now := time.Now().UTC()
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			key := fmt.Sprintf("VRN-%d", 100+idx)
			sha := fmt.Sprintf("sha-%d", idx)
			store.RecordCodeFact(key, BuildCodeCompletionFact(sha, "main", "head-1", true, &now))
			store.RecordSpecFact(key, int64(idx+1), sha, SpecPublicationFact{
				Status:       SpecFactPublished,
				Revision:     fmt.Sprintf("plan-%d", idx+1),
				PublishedSHA: "head-1",
				ReviewedSHA:  sha,
			})
			store.RecordSearchFact("repo", "main", "head-2", "head-1", nil, false, now)
			_, _ = store.GetCodeFactForBranch(key, "main", sha)
			_, _ = store.GetSpecFact(key, int64(idx+1), sha)
			_, _ = store.GetSearchFact("repo", "main")
		}(i)
	}
	wg.Wait()
}

func writeCompletionFactFile(t *testing.T, repoPath, relPath, content string) {
	t.Helper()
	full := filepath.Join(repoPath, relPath)
	if err := os.MkdirAll(filepath.Dir(full), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestCompletionStoreConcurrentFirstUse(t *testing.T) {
	var app App
	if app.facts.Load() != nil {
		t.Fatal("new App already has a store")
	}
	const workers = 32
	start := make(chan struct{})
	stores := make(chan *delivery.CompletionFactsStore, workers)
	for i := range workers {
		go func() {
			<-start
			store := deliveryFor(&app).CompletionStore()
			store.RecordSpecFact("", int64(i+1), "", SpecPublicationFact{Status: SpecFactPublished})
			stores <- store
		}()
	}
	close(start)
	for range workers {
		if store := <-stores; store == nil || store != app.facts.Load() {
			t.Fatal("concurrent caller received a detached store")
		}
	}
	var other App
	if deliveryFor(&other).CompletionStore() == deliveryFor(&app).CompletionStore() {
		t.Fatal("different apps share a store")
	}
	for i := range workers {
		id := int64(i + 1)
		if fact, ok := deliveryFor(&app).CompletionStore().GetSpecFact("", id, ""); !ok || fact.RequestID != id {
			t.Fatalf("missing concurrent write for request %d", id)
		}
		if _, ok := deliveryFor(&other).CompletionStore().GetSpecFact("", id, ""); ok {
			t.Fatalf("request %d leaked into another App", id)
		}
	}
}
