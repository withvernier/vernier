package coordination

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"vernier/internal/coordinator"
	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/pgops"
	"vernier/internal/gitcheck/gitcmd"
	"vernier/internal/security"
)

const (
	retrospectiveLimit    = 250
	retrospectiveInterval = 30 * time.Minute
	retrospectiveTimeout  = 2 * time.Minute
)

// ReconcileReservedCommands is called by coordinator startup with the engine
// context. Register the refresh with the host's tracked background workers.
func (a *Services) ReconcileReservedCommands(ctx context.Context) error {
	if a.DB != nil && a.RunBackground != nil && a.Repos[a.Project].Path != "" {
		a.RunBackground(func(hostCtx context.Context) {
			workerCtx, cancel := context.WithCancel(ctx)
			defer cancel()
			stop := context.AfterFunc(hostCtx, cancel)
			defer stop()
			a.runRetrospectiveRefresh(workerCtx, retrospectiveInterval)
		})
	}
	return a.ActionExecutor.ReconcileReservedCommands(ctx)
}

func (a *Services) runRetrospectiveRefresh(ctx context.Context, interval time.Duration) {
	for ctx.Err() == nil {
		attempt, cancel := context.WithTimeout(ctx, retrospectiveTimeout)
		err := a.refreshRetrospective(attempt, time.Now().UTC())
		cancel()
		pgops.LogNonFatalErr("coordinator.retrospective_refresh", err, context.Canceled)
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

// RefreshRetrospective recomputes the public candidates for the active target branch.
func (a *Services) RefreshRetrospective(ctx context.Context) error {
	return a.refreshRetrospective(ctx, time.Now().UTC())
}

func (a *Services) retrospectiveBranch() string {
	if a.BranchResolver != nil {
		if branch := a.ActiveBranch(); branch != "" {
			return branch
		}
	}
	return a.Repos[a.Project].Branch
}

func (a *Services) refreshRetrospective(ctx context.Context, now time.Time) error {
	dir, branch := a.Repos[a.Project].Path, a.retrospectiveBranch()
	if a.DB == nil || a.Project == "" || dir == "" || branch == "" {
		return nil
	}
	err := pgx.BeginTxFunc(ctx, a.DB, pgx.TxOptions{IsoLevel: pgx.RepeatableRead}, func(tx pgx.Tx) error {
		q := dbgen.New(tx)
		scope, err := q.GetProjectIdentity(ctx, a.Project)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		since := now.Add(-coord.ChronicleTTLDays * 24 * time.Hour)
		rows, err := q.RetrospectiveListEvidence(ctx, dbgen.RetrospectiveListEvidenceParams{
			ProjectID: scope.ProjectID, RepositoryID: &scope.RepositoryID, Since: since, Until: now, RowLimit: retrospectiveLimit,
		})
		if err != nil {
			return err
		}
		rows = slices.DeleteFunc(rows, func(row dbgen.RetrospectiveListEvidenceRow) bool {
			return row.RepositoryID != scope.RepositoryID
		})
		git, err := readRetrospectiveGit(ctx, gitcmd.Repo{Path: dir}, branch)
		if err != nil {
			return err
		}
		undos, err := loadRetrospectiveUndos(ctx, q, a.Project, branch, since, now)
		if err != nil {
			return err
		}
		corrections, err := git.corrections(ctx, undos, since, now)
		if err != nil {
			return err
		}
		runs, err := loadRetrospectiveRuns(ctx, q, a.Project, branch, rows, corrections, undos)
		if err != nil {
			return err
		}
		findings, err := git.findings(ctx, rows, runs, corrections)
		if err != nil || len(findings) == 0 {
			return err
		}
		journal := coord.Journal{Queries: q, Project: a.Project, WorkDir: dir, References: coord.ReferenceVerifier{dir}}
		if err := git.publish(ctx, journal, findings, runs); err != nil {
			return err
		}
		head, err := git.repo.Head(ctx, branch)
		if err != nil {
			return err
		}
		if head != git.head || a.retrospectiveBranch() != branch {
			return errors.New("retrospective target changed during refresh")
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("refresh retrospective candidates: %w", err)
	}
	return nil
}

type retrospectiveRun struct {
	id, request, dispatch, resumedBy int64
	task, key, part, base, submitted string
}

func loadRetrospectiveRuns(ctx context.Context, q *dbgen.Queries, repo, branch string,
	rows []dbgen.RetrospectiveListEvidenceRow, corrections []retrospectiveCorrection, undos []retrospectiveUndo) (map[int64]retrospectiveRun, error) {
	bindings := make(map[int64]bool)
	for _, row := range rows {
		if row.RunID > 0 {
			bindings[row.RunID] = false
		}
	}
	for _, undo := range undos {
		bindings[undo.run] = true
	}
	shas := make(map[string]bool)
	for _, correction := range corrections {
		for _, sha := range correction.submissions {
			shas[sha] = true
		}
	}
	for _, sha := range slices.Sorted(maps.Keys(shas)) {
		submissions, err := q.AutonomyListApprovedSubmitsByCommit(ctx, dbgen.AutonomyListApprovedSubmitsByCommitParams{Repo: repo, CommitSha: sha})
		if err != nil {
			return nil, err
		}
		for _, submission := range submissions[:min(len(submissions), retrospectiveLimit)] {
			run, err := q.AutonomyGetRunByRequest(ctx, submission.ID)
			if errors.Is(err, pgx.ErrNoRows) {
				continue
			}
			if err != nil {
				return nil, err
			}
			if _, found := bindings[run.ID]; !found {
				bindings[run.ID] = false
			}
		}
	}
	runs := make(map[int64]retrospectiveRun)
	// Stable iteration also makes the cap deterministic when many submissions
	// point at a reverted SHA.
	ids := slices.Sorted(maps.Keys(bindings))
	for _, id := range ids[max(0, len(ids)-4*retrospectiveLimit):] {
		run, err := readRetrospectiveRun(ctx, q, repo, branch, id, bindings[id])
		if err != nil {
			return nil, err
		}
		if run.id > 0 {
			runs[id] = run
		}
	}
	return runs, nil
}

func readRetrospectiveRun(ctx context.Context, q *dbgen.Queries, repo, branch string, id int64, undo bool) (retrospectiveRun, error) {
	meta, err := q.CoordinatorJournalGetWorkRunExitMeta(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return retrospectiveRun{}, nil
	}
	if err != nil {
		return retrospectiveRun{}, err
	}
	number, err := strconv.ParseInt(strings.TrimPrefix(meta.TaskKey, "VRN-"), 10, 32)
	if err != nil {
		return retrospectiveRun{}, err
	}
	taskNumber := int32(number)
	// Undo records are independently bound to the task, request and target.
	inScope := undo
	binding, err := q.ReviewArtifactGetRunMeta(ctx, id)
	if err != nil {
		return retrospectiveRun{}, err
	}
	if !inScope {
		workspace, err := q.WorkspaceRuns(ctx, &taskNumber)
		if err != nil {
			return retrospectiveRun{}, err
		}
		inScope = slices.ContainsFunc(workspace, func(row dbgen.WorkspaceRunsRow) bool {
			return row.ID == id && row.Repo == repo && row.Target == branch
		})
	}
	var resumedBy int64
	if meta.DispatchID > 0 {
		dispatch, err := q.CoordinatorGetDispatchByID(ctx, meta.DispatchID)
		if err != nil {
			return retrospectiveRun{}, err
		}
		if dispatch.WorkRunID == id && dispatch.Repo == repo {
			inScope = inScope || dispatch.BaseRef == branch || dispatch.BaseRef == "refs/heads/"+branch
			if dispatch.ResumedByDispatchID != nil {
				resumedBy = *dispatch.ResumedByDispatchID
			}
		}
	}
	if !inScope && binding.RequestID > 0 {
		inScope, err = q.MergeVerifyGitProofCount(ctx, dbgen.MergeVerifyGitProofCountParams{
			Repo: repo, Branch: branch, RequestIds: []int64{binding.RequestID}, ExpectedCount: 1,
		})
	}
	if !inScope || err != nil {
		return retrospectiveRun{}, err
	}
	state := security.TaintState{Tainted: meta.Tainted, TaintedAt: meta.TaintedAt,
		EndorsedAt: meta.TaintEndorsedAt, EndorsedBy: meta.TaintEndorsedBy}
	if state.IsActiveTaint() {
		return retrospectiveRun{}, nil
	}
	peer, err := q.TaintGetActiveLineagePeer(ctx, id)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return retrospectiveRun{}, err
	}
	if err == nil && (state.EndorsedAt == nil || state.EndorsedBy == "" ||
		peer.TaintedAt == nil || !state.EndorsedAt.After(*peer.TaintedAt)) {
		return retrospectiveRun{}, nil
	}
	run := retrospectiveRun{id: id, request: binding.RequestID, task: meta.TaskID, key: meta.TaskKey,
		part: meta.PartKey, base: meta.BaseSha, dispatch: meta.DispatchID, resumedBy: resumedBy}
	if run.request > 0 {
		raw, err := q.SubmitGetReviewCommits(ctx, run.request)
		if err != nil {
			return retrospectiveRun{}, err
		}
		var commits map[string]string
		if err := json.Unmarshal(raw, &commits); err != nil {
			return retrospectiveRun{}, err
		}
		run.submitted = commits[repo]
	}
	return run, nil
}

type retrospectiveUndo struct {
	run                      int64
	before, merged, reverted string
	at                       time.Time
}

func loadRetrospectiveUndos(ctx context.Context, q *dbgen.Queries, repo, branch string, since, now time.Time) ([]retrospectiveUndo, error) {
	rows, err := q.AutonomyListAuditLog(ctx, retrospectiveLimit)
	if err != nil {
		return nil, err
	}
	var undos []retrospectiveUndo
	for _, row := range rows {
		if row.Status != "reverted" || (row.Stage != "A4" && row.Stage != "L4") || row.TargetBranch != branch ||
			row.TaskID == nil || row.RequestID <= 0 || row.UpdatedAt.Before(since) || !row.UpdatedAt.Before(now) {
			continue
		}
		taskRepo, err := q.RunGetTaskRepo(ctx, *row.TaskID)
		if errors.Is(err, pgx.ErrNoRows) || err == nil && taskRepo != repo {
			continue
		}
		if err != nil {
			return nil, err
		}
		run, err := q.AutonomyGetRunByRequest(ctx, row.RequestID)
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		meta, err := q.CoordinatorJournalGetWorkRunExitMeta(ctx, run.ID)
		if err != nil {
			return nil, err
		}
		if meta.TaskID == *row.TaskID && meta.PartKey == row.PartKey {
			undos = append(undos, retrospectiveUndo{run: run.ID, before: row.PreMergeSha,
				merged: row.MergedSha, reverted: row.RevertedSha, at: row.UpdatedAt})
		}
	}
	return undos, nil
}

type retrospectiveFinding struct {
	coord.HotspotEvidence
	anchor, code string
	at           time.Time
}

func (g *retrospectiveGit) findings(ctx context.Context, rows []dbgen.RetrospectiveListEvidenceRow,
	runs map[int64]retrospectiveRun, corrections []retrospectiveCorrection) ([]retrospectiveFinding, error) {
	var findings []retrospectiveFinding
	for _, correction := range corrections {
		for _, run := range runs {
			if correction.run != run.id && (correction.run != 0 || !slices.Contains(correction.submissions, run.submitted)) {
				continue
			}
			ref := coord.HotspotEvidenceRef{Source: coord.HotspotGit, RunID: run.id, ID: correction.anchor}
			paths := correction.paths
			if correction.run == 0 && run.submitted != correction.original {
				ok, err := g.ancestor(ctx, run.base, run.submitted)
				if err != nil {
					return nil, err
				}
				if !ok {
					continue
				}
				changed, err := g.changedPaths(ctx, run.base, run.submitted)
				if err != nil {
					return nil, err
				}
				paths = slices.DeleteFunc(slices.Clone(paths), func(name string) bool {
					_, found := slices.BinarySearch(changed, name)
					return !found
				})
			}
			for _, name := range paths {
				findings = append(findings, retrospectiveFinding{
					HotspotEvidence: coord.HotspotEvidence{Path: name, Ref: ref,
						Signature: coord.HotspotSignature{Kind: coord.HotspotRevertedEdit}},
					anchor: correction.anchor, code: correction.original, at: correction.at,
				})
			}
		}
	}
	for _, row := range rows {
		run, ok := runs[row.RunID]
		if !ok || row.TaskID != run.task || row.Part != run.part || row.Source != "worker_telemetry" {
			continue
		}
		episode, err := g.episodeFindings(ctx, run, row)
		if err != nil {
			return nil, err
		}
		findings = append(findings, episode...)
	}
	fresh, err := g.currentFindings(ctx, findings)
	if err != nil {
		return nil, err
	}
	return append(fresh, corroborateRetrospective(rows, runs, fresh)...), nil
}

func (g *retrospectiveGit) episodeFindings(ctx context.Context, run retrospectiveRun, row dbgen.RetrospectiveListEvidenceRow) ([]retrospectiveFinding, error) {
	var details struct {
		Episode json.RawMessage `json:"episode"`
	}
	if json.Unmarshal(row.Details, &details) != nil || len(details.Episode) > maxEpisodeRetrospectiveBytes {
		return nil, nil
	}
	var episode episodeRetrospective
	var trace coordinator.EpisodeTrace
	if json.Unmarshal(details.Episode, &episode) != nil || episode.SchemaVersion != episodeRetrospectiveVersion ||
		(episode.RunID != 0 && episode.RunID != run.id) || json.Unmarshal(details.Episode, &trace) != nil {
		return nil, nil
	}
	baseOK, err := g.ancestor(ctx, run.base, g.head)
	if !baseOK || err != nil || (episode.BaseSHA != "" && episode.BaseSHA != run.base) {
		return nil, err
	}
	code := row.CommitSha
	if code == "" {
		code = run.base
	}
	anchored, err := g.ancestor(ctx, run.base, code)
	if !anchored || err != nil {
		return nil, err
	}
	if err := g.fillEpisodeTestPackages(ctx, code, &trace); err != nil {
		return nil, err
	}
	var out []retrospectiveFinding
	for _, finding := range coord.RetrospectiveEpisodeEvidence(run.id, trace) {
		out = append(out, retrospectiveFinding{HotspotEvidence: finding, anchor: code, code: code, at: row.ObservedAt})
	}
	return out, nil
}

// Checks and corrections corroborate a typed finding only when they identify
// the same run and relevant code. Their stored payloads carry no failure types.
func corroborateRetrospective(rows []dbgen.RetrospectiveListEvidenceRow, runs map[int64]retrospectiveRun, findings []retrospectiveFinding) []retrospectiveFinding {
	byRun := make(map[int64][]retrospectiveFinding)
	for _, finding := range findings {
		byRun[finding.Ref.RunID] = append(byRun[finding.Ref.RunID], finding)
	}
	var out []retrospectiveFinding
	for _, row := range rows {
		run, ok := runs[row.RunID]
		if !ok || row.TaskID != run.task || row.Part != run.part || row.ID <= 0 {
			continue
		}
		var paths []string
		_ = json.Unmarshal(row.Paths, &paths)
		for _, finding := range byRun[row.RunID] {
			source := retrospectiveCorroboration(row, run, finding, paths)
			if source != "" {
				finding.Ref = coord.HotspotEvidenceRef{Source: source, RunID: row.RunID, ID: strconv.FormatInt(row.ID, 10)}
				finding.at = row.ObservedAt
				out = append(out, finding)
			}
		}
	}
	return out
}

func retrospectiveCorroboration(row dbgen.RetrospectiveListEvidenceRow, run retrospectiveRun, finding retrospectiveFinding, paths []string) coord.HotspotSource {
	sameCode := row.CommitSha != "" && row.CommitSha == finding.code
	switch row.Source {
	case "review_correction":
		if row.RequestID == run.request && run.request > 0 &&
			(sameCode || row.CommitSha == run.submitted && finding.Ref.Source == coord.HotspotGit) && slices.Contains(paths, finding.Path) {
			return coord.HotspotReview
		}
	case "arch_check", "evaluate", "test_guard":
		if row.Outcome == "failed" && sameCode && (len(paths) == 0 || slices.Contains(paths, finding.Path)) {
			return coord.HotspotCheck
		}
	case "friction":
		if sameCode && (row.Outcome == "hook_false_positive" && finding.Signature.Kind == coord.HotspotWriteScope ||
			row.Outcome == "path_conflict" && finding.Signature.Kind == coord.HotspotProtectedEdit) {
			return coord.HotspotFriction
		}
	}
	return ""
}

func (g *retrospectiveGit) publish(ctx context.Context, journal coord.Journal, findings []retrospectiveFinding, runs map[int64]retrospectiveRun) error {
	var evidence []coord.HotspotEvidence
	for _, finding := range findings {
		evidence = append(evidence, finding.HotspotEvidence)
	}
	byDispatch := make(map[int64]retrospectiveRun)
	for _, run := range runs {
		if run.dispatch > 0 {
			byDispatch[run.dispatch] = run
		}
	}
	var retries []coord.HotspotRetry
	for _, run := range runs {
		if next, ok := byDispatch[run.resumedBy]; ok && next.task == run.task && next.part == run.part {
			retries = append(retries, coord.HotspotRetry{RunID: next.id, PreviousRunID: run.id})
		}
	}
	for _, proposal := range coord.DetectRetrospectiveHotspots(g.arch, evidence, retries) {
		var at time.Time
		var anchor string
		refs := make(map[string]bool)
		for _, f := range findings {
			if f.Path != proposal.Path || f.Signature != proposal.Signature {
				continue
			}
			if f.at.After(at) || f.at.Equal(at) && f.anchor < anchor {
				at, anchor = f.at, f.anchor
			}
		}
		for _, incident := range proposal.Evidence {
			for _, ref := range incident.References {
				run := runs[ref.RunID]
				refs[run.key] = true
				switch ref.Source {
				case coord.HotspotReview:
					refs["review:"+strconv.FormatInt(run.request, 10)] = true
				case coord.HotspotGit:
					refs["commit:"+ref.ID] = true
				}
			}
		}
		_, err := journal.RecordRetrospectiveObservation(ctx, coord.RetrospectiveObservation{
			Hotspot: proposal, CommitSHA: anchor, ObservedAt: at, Refs: slices.Sorted(maps.Keys(refs)),
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func retrospectiveSafeFinding(ctx context.Context, f retrospectiveFinding) (bool, error) {
	text := strings.Join([]string{f.Path, f.Signature.Package, f.Signature.Test}, " ")
	report, err := security.AuditText(ctx, "retrospective", text)
	return err == nil && len(report.Findings) == 0, err
}
