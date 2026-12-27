package transaction

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/gitcheck"
)

type actionPreflightKey struct{}

type ActionPreflight struct {
	action             string
	task               string
	part               string
	plan               int
	run                int64
	repo               string
	root               string
	branch             string
	base               string
	sha                string
	scope              []string
	remote             bool
	remoteRef          string
	head               string
	headErr            error
	contains           bool
	diffChecked        bool
	diffErr            error
	candChecked        bool
	candDigest         string
	candDiv            gitcheck.Divergence
	candErr            error
	testGuardChecked   bool
	testGuardReport    gitcheck.TestWeakeningReport
	testGuardErr       error
	diffBlobsChecked   bool
	diffBlobs          map[string]string
	diffBlobsErr       error
	baseTreeSHA        string
	diffStatsChecked   bool
	diffStats          gitcheck.DiffStats
	diffStatsErr       error
	factSheet          json.RawMessage
	factSheetAttempted bool
}

func WithActionPreflight(ctx context.Context, pf *ActionPreflight) context.Context {
	if pf == nil {
		return ctx
	}
	return context.WithValue(ctx, actionPreflightKey{}, pf)
}

func ActionPreflightFromContext(ctx context.Context) *ActionPreflight {
	pf, _ := ctx.Value(actionPreflightKey{}).(*ActionPreflight)
	return pf
}

func (pf *ActionPreflight) Repository() string { return pf.repo }

func (pf *ActionPreflight) matchesStart(c Command, plan int, repo string, scope []string) bool {
	return pf != nil && pf.action == "start" &&
		pf.task == c.Task && pf.part == c.Part && pf.plan == plan &&
		pf.repo == repo && pf.root == c.Root && pf.branch == c.Branch &&
		pf.sha == c.SHA && pf.remote == isRemoteStartCommand(c) && slices.Equal(pf.scope, scope)
}

func (pf *ActionPreflight) matchesSubmit(c Command, b runScope) bool {
	return pf != nil && pf.action == "submit" &&
		pf.run == c.Run && pf.task == c.Task && pf.part == c.Part &&
		pf.plan == b.plan && pf.repo == b.repo && pf.root == b.root &&
		pf.branch == b.branch && pf.base == b.base && pf.sha == c.SHA &&
		pf.remote == isRemoteSubmitCommand(c) && pf.remoteRef == commandRemoteRef(c) &&
		slices.Equal(pf.scope, b.paths)
}

func (pf *ActionPreflight) matchesCandidate(c Command, repo string, scope []string, submitting bool) bool {
	if pf == nil || !pf.candChecked {
		return false
	}
	wantAction := "start"
	wantRemote := isRemoteStartCommand(c)
	wantRemoteRef := ""
	if submitting {
		wantAction = "submit"
		wantRemote = isRemoteSubmitCommand(c)
		wantRemoteRef = commandRemoteRef(c)
	}
	return pf.action == wantAction && pf.task == c.Task && pf.part == c.Part &&
		pf.repo == repo && pf.branch == c.Branch && pf.sha == c.SHA &&
		pf.remote == wantRemote && pf.remoteRef == wantRemoteRef &&
		slices.Equal(pf.scope, scope)
}

func (pf *ActionPreflight) matchesTestGuard(c Command, repoKey, baseSHA string) bool {
	return pf != nil && pf.action == "submit" && pf.testGuardChecked &&
		pf.run == c.Run && pf.task == c.Task && pf.part == c.Part &&
		pf.repo == repoKey && pf.base == baseSHA && pf.sha == c.SHA
}

func (pf *ActionPreflight) matchesDiffBlobs(repoKey, baseSHA, headSHA string) bool {
	return pf != nil && pf.action == "submit" && pf.diffBlobsChecked &&
		strings.EqualFold(strings.TrimSpace(pf.repo), strings.TrimSpace(repoKey)) &&
		strings.EqualFold(strings.TrimSpace(pf.base), strings.TrimSpace(baseSHA)) &&
		strings.EqualFold(strings.TrimSpace(pf.sha), strings.TrimSpace(headSHA))
}

func (pf *ActionPreflight) matchesDiffStats(c Command, repoKey, baseSHA string) bool {
	return pf != nil && pf.action == "submit" && pf.diffStatsChecked &&
		pf.run == c.Run && pf.task == c.Task && pf.part == c.Part &&
		pf.repo == repoKey && pf.base == baseSHA && pf.sha == c.SHA
}

func (a *Services) PreflightAction(ctx context.Context, c Command) (*ActionPreflight, error) {
	if c.Rev < 1 {
		return nil, stale
	}
	q := dbgen.New(a.DB)
	itemRev, err := q.GetItemRev(ctx, c.Task)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if itemRev.UpdatedRev > c.Rev {
		return nil, stale
	}
	switch c.Action {
	case "start":
		return a.PreflightStart(ctx, q, c)
	case "submit":
		return a.PreflightSubmit(ctx, q, c)
	default:
		return nil, nil
	}
}

func (a *Services) PreflightStart(ctx context.Context, q *dbgen.Queries, c Command) (*ActionPreflight, error) {
	cand, err := q.RunGetStartCandidate(ctx, dbgen.RunGetStartCandidateParams{
		TaskID: c.Task,
		Part:   c.Part,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if cand.Repo == "" || a.Project != cand.Repo {
		return nil, nil
	}
	r, ok := a.RepoForBranch(cand.Repo, cand.TargetBranch)
	if !ok {
		return nil, nil
	}
	scope, err := DecodeRunPaths(cand.Paths)
	if err != nil {
		return nil, err
	}
	isRemote := isRemoteStartCommand(c)
	pf := &ActionPreflight{
		action: "start", task: c.Task, part: c.Part, plan: int(cand.PlanRev),
		repo: cand.Repo, root: c.Root, branch: c.Branch, sha: c.SHA, scope: scope, remote: isRemote,
	}
	if isRemote {
		pf.head, pf.headErr = verifyRemoteStartCommit(ctx, r, c)
	} else {
		pf.head, pf.headErr = r.WorktreeHead(ctx, c.Root, c.Branch)
	}
	if pf.headErr == nil && pf.head == c.SHA {
		pf.candDiv, pf.candDigest, pf.candErr = preflightCandidateForCommand(ctx, q, c, r, scope, false, isRemote, "")
		pf.candChecked = true
	}
	return pf, nil
}

func (a *Services) PreflightSubmit(ctx context.Context, q *dbgen.Queries, c Command) (*ActionPreflight, error) {
	if c.Run <= 0 {
		return nil, nil
	}
	row, err := q.RunGetActiveBinding(ctx, dbgen.RunGetActiveBindingParams{
		ID:     c.Run,
		TaskID: c.Task,
		Part:   c.Part,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if row.Repo == "" || a.Project != row.Repo || row.Root != c.Root || row.Branch != c.Branch {
		return nil, nil
	}
	r, ok := a.RepoForBranch(row.Repo, row.TargetBranch)
	if !ok {
		return nil, nil
	}
	paths, err := DecodeRunPaths(row.Paths)
	if err != nil {
		return nil, err
	}
	isRemote, remoteRef := isRemoteSubmitCommand(c), commandRemoteRef(c)
	pf := &ActionPreflight{
		action: "submit", task: c.Task, part: c.Part, plan: int(row.PlanRev), run: c.Run,
		repo: row.Repo, root: row.Root, branch: row.Branch, base: row.BaseSha, sha: c.SHA,
		scope: paths, remote: isRemote, remoteRef: remoteRef,
	}
	if isRemote {
		pf.head, pf.headErr = verifyRemoteRunSubmitCommit(ctx, r, runScope{base: row.BaseSha}, c.Run, c.Part, c.SHA, remoteRef)
		pf.contains = pf.headErr == nil
	} else {
		pf.head, pf.headErr = r.WorktreeHead(ctx, row.Root, row.Branch)
		if pf.headErr == nil && pf.head == c.SHA {
			pf.contains = r.Contains(ctx, row.BaseSha, pf.head)
		}
	}
	if pf.headErr == nil && pf.head == c.SHA && pf.contains {
		pf.diffErr = r.CheckDiff(ctx, row.BaseSha, c.SHA, paths)
		pf.diffChecked = true
		if pf.diffErr == nil {
			pf.candDiv, pf.candDigest, pf.candErr = preflightCandidateForCommand(ctx, q, c, r, paths, true, isRemote, remoteRef)
			pf.candChecked = true
			pf.testGuardReport, pf.testGuardErr = r.CheckTestWeakening(ctx, row.BaseSha, c.SHA)
			pf.testGuardChecked = true
			pf.diffBlobs, pf.diffBlobsErr = r.DiffFileBlobs(ctx, row.BaseSha, c.SHA)
			pf.diffBlobsChecked = true
			if baseSHA := strings.ToLower(strings.TrimSpace(row.BaseSha)); snapshotFullSHAPattern.MatchString(baseSHA) {
				if resolvedBaseTree, err := r.CommitTreeSHA(ctx, baseSHA); err == nil {
					resolvedBaseTree = strings.ToLower(strings.TrimSpace(resolvedBaseTree))
					if snapshotFullSHAPattern.MatchString(resolvedBaseTree) {
						pf.baseTreeSHA = resolvedBaseTree
					}
				}
			}
			pf.diffStats, pf.diffStatsErr = r.DiffStats(ctx, row.BaseSha, c.SHA)
			pf.diffStatsChecked = true
			pf.factSheet = preflightCommitFactSheet(ctx, q, c, r, row.BaseSha)
			pf.factSheetAttempted = true
		}
	}
	return pf, nil
}
