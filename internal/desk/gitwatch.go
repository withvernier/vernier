package desk

import (
	"context"
	"errors"
	"fmt"
	"log"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/gitcheck"
)

// WatchGit records inclusion in the local target branch until ctx is canceled.
func (a *App) WatchGit(ctx context.Context) {
	if a.project == "" {
		return
	}
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	seen := make(map[watchedBranch]branchPair)
	for ctx.Err() == nil {
		if err := a.observeGit(ctx); err != nil && ctx.Err() == nil {
			log.Printf("Не удалось сохранить результат проверки Git: %T", err)
		}
		if err := a.observeOutOfBandCommits(ctx); err != nil && ctx.Err() == nil {
			log.Printf("Проверка прямых коммитов в целевую ветку отложена: %T", err)
		}
		if err := a.checkBranches(ctx, seen); err != nil && ctx.Err() == nil {
			log.Printf("Проверка конфликтов Git отложена: %T", err)
		}
		if err := a.refreshKnowledge(ctx); err != nil && ctx.Err() == nil {
			log.Printf("Проверка знаний после слияния отложена: %T", err)
		}
		if err := a.observeSearchIndex(ctx); err != nil && ctx.Err() == nil {
			log.Printf("Проверка свежести поискового индекса отложена: %T", err)
		}
		a.triggerHybridWarmup()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (a *App) watchedRepos(ctx context.Context, includeOpenTaskBranches bool) []gitcheck.Repository {
	baseRepo, ok := a.primaryRepo()
	if !ok || a.project == "" {
		return nil
	}
	seen := make(map[string]bool, 4)
	out := make([]gitcheck.Repository, 0, 4)
	add := func(branch string) {
		branch = strings.TrimSpace(branch)
		if branch == "" || seen[branch] {
			return
		}
		seen[branch] = true
		r := baseRepo
		r.Branch = branch
		out = append(out, r)
	}
	if active := a.activeBranch(); active != "" {
		add(active)
	} else {
		add(baseRepo.Branch)
	}
	if base := a.baseBranch(); base != "" {
		add(base)
	}
	if includeOpenTaskBranches && a.db != nil {
		if rows, err := dbgen.New(a.db).CountOpenTasksByBranch(ctx, baseRepo.Key); err == nil {
			for _, row := range rows {
				add(row.Branch)
			}
		}
	}
	return out
}

// A working project observes its active branch, base branch, and any branch with open tasks.
func (a *App) observeGit(ctx context.Context) error {
	for _, repo := range a.watchedRepos(ctx, true) {
		if err := a.observeGitRepo(ctx, repo); err != nil {
			return err
		}
	}
	return nil
}

func (a *App) observeGitRepo(ctx context.Context, repo gitcheck.Repository) error {
	commits, err := dbgen.New(a.db).GitWatchListPendingCommits(ctx, dbgen.GitWatchListPendingCommitsParams{
		Repo:   repo.Key,
		Branch: repo.Branch,
	})
	if err != nil {
		return err
	}

	// Run Git outside the write lock. Only positive ancestry checks are evidence.
	var reviewed, heads []string
	for _, sha := range commits {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		head, err := repo.Verify(ctx, sha)
		if err == nil {
			reviewed = append(reviewed, sha)
			heads = append(heads, head)
		}
	}
	if len(reviewed) == 0 {
		return nil
	}
	var nextRev int64
	err = pgx.BeginFunc(ctx, a.db, func(tx pgx.Tx) error {
		q := dbgen.New(tx)
		if _, err := q.LockDeskRevForUpdate(ctx); err != nil {
			return err
		}
		// Recheck eligibility after acquiring the same lock as interactive changes.
		inserted, err := q.GitWatchInsertGitProofs(ctx, dbgen.GitWatchInsertGitProofsParams{
			Repo:     repo.Key,
			Branch:   repo.Branch,
			Reviewed: reviewed,
			Heads:    heads,
		})
		if err != nil || inserted == 0 {
			return err
		}
		nextRev, err = q.BumpDeskRev(ctx)
		return err
	})
	if err == nil {
		now := time.Now().UTC()
		store := a.completionStore()
		for i, sha := range reviewed {
			store.RecordCodeFact("", BuildCodeCompletionFact(sha, repo.Branch, heads[i], true, &now))
		}
		if nextRev > 0 {
			a.publishEvent(StreamEvent{Rev: nextRev, Kind: "git"})
		}
	}
	return err
}

func (a *App) observeOutOfBandCommits(ctx context.Context) error {
	for _, repo := range a.watchedRepos(ctx, false) {
		if err := a.observeOutOfBandCommitsRepo(ctx, repo); err != nil {
			return err
		}
	}
	return nil
}

func (a *App) observeOutOfBandCommitsRepo(ctx context.Context, repo gitcheck.Repository) error {
	headSHA, err := repo.Head(ctx, repo.Branch)
	if err != nil || headSHA == "" {
		return nil
	}

	q := dbgen.New(a.db)
	lastSeenSHA, err := q.GitWatchGetMainCursor(ctx, dbgen.GitWatchGetMainCursorParams{
		Repo:   repo.Key,
		Branch: repo.Branch,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return q.GitWatchInsertMainCursor(ctx, dbgen.GitWatchInsertMainCursorParams{
			Repo:        repo.Key,
			Branch:      repo.Branch,
			LastSeenSha: headSHA,
		})
	}
	if err != nil || lastSeenSHA == headSHA {
		return err
	}

	walkRes, err := repo.WalkFirstParentCommits(ctx, lastSeenSHA, headSHA, 50)
	if err != nil {
		return err
	}
	whitelisted, harnessSources, existingOOB, err := a.loadOOBFilterSets(ctx, repo.Key, repo.Branch)
	if err != nil {
		return err
	}

	var candidates []gitcheck.MainCommit
	for _, c := range walkRes.Commits {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if c.SHA == "" || whitelisted[c.SHA] || existingOOB[c.SHA] || isAncestorOfAny(ctx, repo, c.SHA, harnessSources) {
			continue
		}
		candidates = append(candidates, c)
	}
	slices.Reverse(candidates)

	if len(candidates) == 0 {
		return q.GitWatchUpdateMainCursor(ctx, dbgen.GitWatchUpdateMainCursorParams{
			Repo:        repo.Key,
			Branch:      repo.Branch,
			LastSeenSha: headSHA,
		})
	}

	knowledge, kErr := a.readKnowledge(ctx)
	activeScopes, err := a.loadActiveTaskScopes(ctx, repo.Key)
	if err != nil {
		return err
	}
	prepared := make([]preparedOOBCommit, 0, len(candidates))
	for _, c := range candidates {
		prepared = append(prepared, a.prepareOOBCommit(ctx, repo, c, knowledge, kErr == nil, activeScopes))
	}

	var nextRev int64
	err = pgx.BeginFunc(ctx, a.db, func(tx pgx.Tx) error {
		tq := dbgen.New(tx)
		if _, err := tq.LockDeskRevForUpdate(ctx); err != nil {
			return err
		}
		w := work{ctx, tx, a}
		inserted := 0
		for _, item := range prepared {
			ok, err := w.insertOOBCommit(repo, item)
			if err != nil {
				return err
			}
			if ok {
				inserted++
			}
		}
		if err := tq.GitWatchUpsertMainCursor(ctx, dbgen.GitWatchUpsertMainCursorParams{
			Repo:        repo.Key,
			Branch:      repo.Branch,
			LastSeenSha: headSHA,
		}); err != nil {
			return err
		}
		if inserted > 0 {
			var bumpErr error
			nextRev, bumpErr = tq.BumpDeskRev(ctx)
			return bumpErr
		}
		return nil
	})
	if err == nil && nextRev > 0 {
		a.publishEvent(StreamEvent{Rev: nextRev, Kind: "git"})
	}
	return err
}

func (a *App) loadOOBFilterSets(ctx context.Context, repoKey, branch string) (map[string]bool, []string, map[string]bool, error) {
	whitelisted := make(map[string]bool)
	existing := make(map[string]bool)
	var harnessSources []string

	rows, err := dbgen.New(a.db).GitWatchListOOBFilterSHAs(ctx, dbgen.GitWatchListOOBFilterSHAsParams{
		Repo:   repoKey,
		Branch: branch,
	})
	if err != nil {
		return nil, nil, nil, err
	}
	for _, r := range rows {
		if r.Sha == "" {
			continue
		}
		switch r.Kind {
		case "oob":
			existing[r.Sha] = true
		case "merge_source":
			if !whitelisted[r.Sha] {
				harnessSources = append(harnessSources, r.Sha)
			}
			whitelisted[r.Sha] = true
		default:
			whitelisted[r.Sha] = true
		}
	}
	return whitelisted, harnessSources, existing, nil
}

func isAncestorOfAny(ctx context.Context, repo gitcheck.Repository, sha string, sources []string) bool {
	for _, src := range sources {
		if src == sha || repo.Contains(ctx, sha, src) {
			return true
		}
	}
	return false
}

type searchIndexSyncFunc func(ctx context.Context, repo gitcheck.Repository, sha, scope string) (bool, []SearchIssue, error)

// observeSearchIndex checks the active (and base, if distinct) branch HEAD against the SHA actually stored
// in the local search index and records any lag or failure as a search fact.
func (a *App) observeSearchIndex(ctx context.Context) error {
	repo, ok := a.activeSearchRepo()
	if !ok || repo.Key == "" {
		return nil
	}
	err := a.observeSearchIndexRepo(ctx, repo)
	if base := strings.TrimSpace(a.baseBranch()); base != "" && base != strings.TrimSpace(repo.Branch) {
		baseRepo := repo
		baseRepo.Branch = base
		if baseErr := a.observeSearchIndexRepo(ctx, baseRepo); err == nil {
			err = baseErr
		}
	}
	return err
}

func (a *App) observeSearchIndexRepo(ctx context.Context, repo gitcheck.Repository) error {
	now := time.Now().UTC()
	store := a.completionStore()
	targetSHA, err := repo.Head(ctx, repo.Branch)
	if err != nil {
		store.RecordSearchFact(repo.Key, repo.Branch, "", "", err, true, now)
		return err
	}
	if targetSHA == "" {
		store.RecordSearchFact(repo.Key, repo.Branch, "", "", nil, true, now)
		return nil
	}
	if a.db == nil {
		store.RecordSearchFact(repo.Key, repo.Branch, targetSHA, "", nil, true, now)
		return nil
	}
	exists, err := a.hybridIndex().HasIndexedChunks(ctx, repo.Key, repo.Branch, targetSHA)
	if err != nil {
		store.RecordSearchFact(repo.Key, repo.Branch, targetSHA, "", err, true, now)
		return err
	}
	if exists {
		store.RecordSearchFact(repo.Key, repo.Branch, targetSHA, targetSHA, nil, false, now)
		return nil
	}
	prevSHA := a.verifiedIndexedSHA(ctx, repo.Key, repo.Branch, store.PrevIndexedSHA(repo.Key, repo.Branch))
	store.RecordSearchFact(repo.Key, repo.Branch, targetSHA, prevSHA, nil, false, now)
	return nil
}

func (a *App) verifiedIndexedSHA(ctx context.Context, repoKey, branch, candidateSHA string) string {
	candidateSHA = strings.TrimSpace(candidateSHA)
	if candidateSHA == "" || a.db == nil {
		return candidateSHA
	}
	exists, err := a.hybridIndex().HasIndexedChunks(ctx, repoKey, branch, candidateSHA)
	if err != nil {
		return candidateSHA
	}
	if !exists {
		return ""
	}
	return candidateSHA
}

// ReindexSearch explicitly re-indexes the current target branch HEAD and updates
// the search index freshness fact without affecting acceptance or code facts.
func (a *App) ReindexSearch(ctx context.Context) (SearchIndexFact, error) {
	return a.reindexSearchWith(ctx, a.syncHybridIndex)
}

func (a *App) reindexSearchWith(ctx context.Context, syncFn searchIndexSyncFunc) (SearchIndexFact, error) {
	repo, ok := a.activeSearchRepo()
	if !ok || repo.Key == "" {
		return SearchIndexFact{}, errors.New("репозиторий для переиндексации не настроен")
	}
	now := time.Now().UTC()
	store := a.completionStore()
	targetSHA, err := repo.Head(ctx, repo.Branch)
	if err != nil {
		return store.RecordSearchFact(repo.Key, repo.Branch, "", "", err, true, now), err
	}
	if targetSHA == "" {
		err = errors.New("не удалось определить целевой SHA для индексации")
		return store.RecordSearchFact(repo.Key, repo.Branch, "", "", err, true, now), err
	}
	indexed, _, syncErr := syncFn(ctx, repo, targetSHA, a.defaultFallbackScope())
	if syncErr != nil {
		prevSHA := a.verifiedIndexedSHA(ctx, repo.Key, repo.Branch, store.PrevIndexedSHA(repo.Key, repo.Branch))
		return store.RecordSearchFact(repo.Key, repo.Branch, targetSHA, prevSHA, syncErr, false, now), syncErr
	}
	if indexed {
		return store.RecordSearchFact(repo.Key, repo.Branch, targetSHA, targetSHA, nil, false, now), nil
	}
	prevSHA := a.verifiedIndexedSHA(ctx, repo.Key, repo.Branch, store.PrevIndexedSHA(repo.Key, repo.Branch))
	return store.RecordSearchFact(repo.Key, repo.Branch, targetSHA, prevSHA, nil, false, now), nil
}

// SearchIndexFact returns the current search index freshness fact for the active repository.
func (a *App) SearchIndexFact(ctx context.Context) SearchIndexFact {
	repo, ok := a.activeSearchRepo()
	if !ok || repo.Key == "" {
		return ComputeSearchIndexFact("", "", "", "", nil, nil)
	}
	return a.resolveSearchFactForRepo(ctx, repo.Key, repo.Branch)
}

func (a *App) resolveSearchFactForRepo(ctx context.Context, repoKey, branch string) SearchIndexFact {
	store := a.completionStore()
	repo, ok := a.repos[repoKey]
	if !ok {
		if stored, hasStored := store.GetSearchFact(repoKey, branch); hasStored {
			return stored
		}
		return ComputeSearchIndexFact(repoKey, branch, "", "", nil, nil)
	}
	if branch == "" {
		if active := a.activeBranch(); active != "" && repoKey == a.project {
			branch = active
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
	var prevErr error
	if hasStored && stored.TargetSHA == targetSHA && stored.LastError != "" {
		prevErr = errors.New(stored.LastError)
	}
	return ComputeSearchIndexFact(repoKey, branch, targetSHA, stored.IndexedSHA, prevErr, &now)
}

type watchedBranch struct{ Task, Branch string }
type branchPair struct{ targetBranch, target, tip string }

// Cache only successful checks of live pairs. Persistent deduplication lives in message.
func (a *App) checkBranches(ctx context.Context, seen map[watchedBranch]branchPair) error {
	repos := a.watchedRepos(ctx, true)
	if len(repos) == 0 {
		clear(seen)
		return nil
	}
	live := make(map[watchedBranch]branchPair)
	for _, r := range repos {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		rows, err := dbgen.New(a.db).BranchNoticeListWatched(ctx, dbgen.BranchNoticeListWatchedParams{
			Repo:   r.Key,
			Branch: r.Branch,
		})
		if err != nil {
			return err
		}
		if len(rows) == 0 {
			continue
		}
		target, err := r.Head(ctx, r.Branch)
		if err != nil {
			return err
		}
		for _, row := range rows {
			b := watchedBranch{Task: row.Task, Branch: row.Branch}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			tip, err := r.Head(ctx, b.Branch)
			if err != nil {
				continue
			}
			pair := branchPair{targetBranch: r.Branch, target: target, tip: tip}
			if seen[b] != pair {
				d := r.CheckDivergence(ctx, target, b.Branch, tip)
				if d.Status == gitcheck.DivergenceUnverified {
					continue
				}
				if d.Status == gitcheck.DivergenceConflict {
					if err := a.recordConflictForRepo(ctx, r, b, d); err != nil {
						return err
					}
				}
			}
			live[b] = pair
		}
	}
	clear(seen)
	maps.Copy(seen, live)
	return nil
}

func (a *App) recordConflict(ctx context.Context, b watchedBranch, d gitcheck.Divergence) error {
	r, ok := a.repoForBranch(a.project, d.Target)
	if !ok {
		return nil
	}
	return a.recordConflictForRepo(ctx, r, b, d)
}

func (a *App) recordConflictForRepo(ctx context.Context, r gitcheck.Repository, b watchedBranch, d gitcheck.Divergence) error {
	if d.Status != gitcheck.DivergenceConflict || b.Branch != d.Branch || !r.StillCurrent(ctx, d) {
		return nil
	}
	const account = "git-conflict"
	key := b.Task + "/" + d.TargetSHA + "/" + d.BranchSHA
	return pgx.BeginFunc(ctx, a.db, func(tx pgx.Tx) error {
		q := dbgen.New(tx)
		w := work{ctx, tx, a}
		if _, err := q.LockDeskRevForUpdate(ctx); err != nil {
			return err
		}
		state, err := q.BranchNoticeCheckConflictState(ctx, dbgen.BranchNoticeCheckConflictStateParams{
			Repo:       r.Key,
			Branch:     r.Branch,
			TaskID:     b.Task,
			WorkBranch: b.Branch,
			Account:    account,
			ExternalID: key,
		})
		if err != nil || !state.Active || state.Exists {
			return err
		}
		if !r.StillCurrent(ctx, d) {
			return nil
		}
		msg := Command{Task: b.Task, ID: state.Root, Sender: "Git", Title: "Конфликты с целевой веткой",
			Body: fmt.Sprintf("Ветка %s (%.7s) конфликтует с %s (%.7s). Проверьте файлы до сдачи или слияния.\n\n%s", d.Branch, d.BranchSHA, d.Target, d.TargetSHA, formatOverlapPaths(d.Conflicts))}
		if _, _, err = w.receiveID(msg, account, key); err != nil {
			return err
		}
		_, err = q.BumpDeskRev(ctx)
		return err
	})
}
