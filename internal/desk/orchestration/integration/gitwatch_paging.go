package integration

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/knowledge"
	"vernier/internal/gitcheck"
	"vernier/internal/gitcheck/gitcmd"
)

const oobCommitPageSize = 50

type oobCommitPage struct {
	Commits        []gitcheck.MainCommit
	CursorSHA      string
	NonFastForward bool
}

func (a *Service) observeOutOfBandCommitsRepo(ctx context.Context, repo gitcheck.Repository) error {
	headSHA, err := repo.Head(ctx, repo.Branch)
	if err != nil || headSHA == "" {
		return nil
	}

	q := dbgen.New(a.DB)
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

	whitelisted, harnessSources, existingOOB, err := a.loadOOBFilterSets(ctx, repo.Key, repo.Branch)
	if err != nil {
		return err
	}

	var (
		hasContext   bool
		kSnap        knowledge.KnowledgeResponse
		hasKnowledge bool
		activeScopes []activeTaskScope
	)

	return walkOOBCommitPages(ctx, repo, lastSeenSHA, headSHA, oobCommitPageSize, func(pageCtx context.Context, page oobCommitPage) error {
		candidates, err := filterOOBCandidates(pageCtx, repo, page.Commits, whitelisted, harnessSources, existingOOB)
		if err != nil {
			return err
		}
		if len(candidates) == 0 {
			return q.GitWatchUpdateMainCursor(pageCtx, dbgen.GitWatchUpdateMainCursorParams{
				Repo:        repo.Key,
				Branch:      repo.Branch,
				LastSeenSha: page.CursorSHA,
			})
		}
		if !hasContext {
			var kErr error
			kSnap, kErr = a.ReadKnowledge(pageCtx)
			if pageCtx.Err() != nil {
				return pageCtx.Err()
			}
			hasKnowledge = kErr == nil
			activeScopes, err = a.loadActiveTaskScopes(pageCtx, repo.Key)
			if err != nil {
				return err
			}
			hasContext = true
		}
		prepared, err := a.prepareOOBCommitPage(pageCtx, repo, candidates, kSnap, hasKnowledge, activeScopes)
		if err != nil {
			return err
		}
		if err := a.persistOOBCommitPage(pageCtx, repo, prepared, page.CursorSHA); err != nil {
			return err
		}
		for _, item := range prepared {
			existingOOB[item.commit.SHA] = true
		}
		return nil
	})
}

func filterOOBCandidates(
	ctx context.Context,
	repo gitcheck.Repository,
	commits []gitcheck.MainCommit,
	whitelisted map[string]bool,
	harnessSources []string,
	existingOOB map[string]bool,
) ([]gitcheck.MainCommit, error) {
	var candidates []gitcheck.MainCommit
	for _, c := range commits {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if c.SHA == "" || whitelisted[c.SHA] || existingOOB[c.SHA] || isAncestorOfAny(ctx, repo, c.SHA, harnessSources) {
			continue
		}
		candidates = append(candidates, c)
	}
	return candidates, nil
}

func (a *Service) prepareOOBCommitPage(
	ctx context.Context,
	repo gitcheck.Repository,
	candidates []gitcheck.MainCommit,
	kSnap knowledge.KnowledgeResponse,
	hasKnowledge bool,
	activeScopes []activeTaskScope,
) ([]preparedOOBCommit, error) {
	prepared := make([]preparedOOBCommit, 0, len(candidates))
	for _, c := range candidates {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		prepared = append(prepared, a.prepareOOBCommit(ctx, repo, c, kSnap, hasKnowledge, activeScopes))
	}
	return prepared, nil
}

func (a *Service) persistOOBCommitPage(ctx context.Context, repo gitcheck.Repository, prepared []preparedOOBCommit, cursorSHA string) error {
	var nextRev int64
	err := pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		tq := dbgen.New(tx)
		if _, err := tq.LockDeskRevForUpdate(ctx); err != nil {
			return err
		}

		inserted := 0
		for _, item := range prepared {
			ok, err := a.insertOOBCommit(ctx, tx, repo, item)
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
			LastSeenSha: cursorSHA,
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
		a.PublishEvent(deskkit.StreamEvent{Rev: nextRev, Kind: "git"})
	}
	return err
}

// walkOOBCommitPages traverses first-parent history between fromSHA and headSHA oldest-to-newest
// in bounded pages so cursor advancement never skips commits beyond a single page.
// Non-ancestor rewrites (force-push/rewind) preserve the existing bounded non-fast-forward walk.
func walkOOBCommitPages(
	ctx context.Context,
	repo gitcheck.Repository,
	fromSHA, headSHA string,
	pageSize int,
	handlePage func(context.Context, oobCommitPage) error,
) error {
	fromSHA = strings.TrimSpace(fromSHA)
	headSHA = strings.TrimSpace(headSHA)
	if fromSHA == "" || fromSHA == headSHA {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if pageSize <= 0 {
		pageSize = oobCommitPageSize
	}
	if err := repo.CheckCommit(ctx, headSHA); err != nil {
		return err
	}

	cmdRepo := gitcmd.Repo{
		Key:     repo.Key,
		Path:    repo.Path,
		Branch:  repo.Branch,
		Timeout: gitcmd.DefaultTimeout,
	}
	isAncestor, err := isOOBCursorAncestor(ctx, repo, cmdRepo, fromSHA, headSHA)
	if err != nil {
		return err
	}
	if !isAncestor {
		walkRes, err := repo.WalkFirstParentCommits(ctx, fromSHA, headSHA, pageSize)
		if err != nil {
			return err
		}
		commits := slices.Clone(walkRes.Commits)
		slices.Reverse(commits)
		return handlePage(ctx, oobCommitPage{
			Commits:        commits,
			CursorSHA:      headSHA,
			NonFastForward: walkRes.NonFastForward,
		})
	}

	shas, err := listFirstParentCommitsReverse(ctx, cmdRepo, fromSHA, headSHA)
	if err != nil || len(shas) == 0 {
		return err
	}

	cursor := fromSHA
	for start := 0; start < len(shas); start += pageSize {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		end := min(start+pageSize, len(shas))
		pageSHAs := shas[start:end]
		pageEnd := pageSHAs[len(pageSHAs)-1]

		commits, err := readFirstParentCommitPage(ctx, cmdRepo, cursor, pageEnd, pageSHAs)
		if err != nil {
			return err
		}
		if err := handlePage(ctx, oobCommitPage{
			Commits:        commits,
			CursorSHA:      pageEnd,
			NonFastForward: false,
		}); err != nil {
			return err
		}
		cursor = pageEnd
	}
	return nil
}

func isOOBCursorAncestor(ctx context.Context, repo gitcheck.Repository, cmdRepo gitcmd.Repo, fromSHA, headSHA string) (bool, error) {
	if !gitcmd.SHAPattern.MatchString(fromSHA) {
		return false, nil
	}
	ok, err := cmdRepo.IsAncestor(ctx, fromSHA, headSHA)
	if err == nil {
		return ok, nil
	}
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	// Missing/pruned cursor commits fall through to the non-fast-forward path.
	if checkErr := repo.CheckCommit(ctx, fromSHA); checkErr == nil {
		return false, err
	}
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	return false, nil
}

func listFirstParentCommitsReverse(ctx context.Context, cmdRepo gitcmd.Repo, fromSHA, headSHA string) ([]string, error) {
	raw, err := cmdRepo.Raw(ctx, "rev-list", "--first-parent", "--reverse", fromSHA+".."+headSHA)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("не удалось прочитать список коммитов Git")
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	shas := make([]string, 0, len(lines))
	for _, line := range lines {
		if sha := strings.TrimSpace(line); sha != "" {
			shas = append(shas, sha)
		}
	}
	return shas, nil
}

func readFirstParentCommitPage(ctx context.Context, cmdRepo gitcmd.Repo, cursor, pageEnd string, pageSHAs []string) ([]gitcheck.MainCommit, error) {
	raw, err := cmdRepo.Raw(ctx,
		"log",
		"--first-parent",
		"-m",
		"-n", strconv.Itoa(len(pageSHAs)),
		"--format=%x1e%H%x1f%P%x1f%an%x1f%cI%x1f%s",
		"--name-only",
		"-z",
		cursor+".."+pageEnd,
	)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("не удалось прочитать историю коммитов Git")
	}
	commits, err := parseFirstParentLogPage(string(raw))
	if err != nil {
		return nil, err
	}
	slices.Reverse(commits)
	if len(commits) != len(pageSHAs) {
		return nil, errors.New("несогласованная страница истории коммитов Git")
	}
	for i, sha := range pageSHAs {
		if commits[i].SHA != sha {
			return nil, errors.New("нарушен порядок страницы истории коммитов Git")
		}
	}
	return commits, nil
}

func parseFirstParentLogPage(raw string) ([]gitcheck.MainCommit, error) {
	if raw == "" {
		return nil, nil
	}
	records := strings.Split(raw, "\x1e")
	commits := make([]gitcheck.MainCommit, 0, len(records))
	for _, rec := range records {
		if rec == "" {
			continue
		}
		header, rest, _ := strings.Cut(rec, "\x00")
		fields := strings.Split(header, "\x1f")
		if len(fields) != 5 {
			return nil, errors.New("не удалось разобрать запись git log")
		}
		parentSHA := ""
		if parents := strings.Fields(fields[1]); len(parents) > 0 {
			parentSHA = parents[0]
		}
		commits = append(commits, gitcheck.MainCommit{
			SHA:         strings.TrimSpace(fields[0]),
			ParentSHA:   parentSHA,
			Author:      fields[2],
			CommittedAt: fields[3],
			Subject:     fields[4],
			Files:       parseNullFileListPage(rest),
		})
	}
	return commits, nil
}

func parseNullFileListPage(rest string) []string {
	trimmed := strings.TrimLeft(rest, "\n")
	if trimmed == "" {
		return []string{}
	}
	seen := make(map[string]struct{})
	files := make([]string, 0)
	for name := range strings.SplitSeq(trimmed, "\x00") {
		name = strings.TrimPrefix(name, "\n")
		if name == "" {
			continue
		}
		if _, dup := seen[name]; dup {
			continue
		}
		seen[name] = struct{}{}
		files = append(files, name)
	}
	slices.Sort(files)
	return files
}
