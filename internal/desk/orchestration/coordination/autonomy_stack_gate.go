package coordination

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/reviewpolicy"
	"vernier/internal/desk/riskpath"
	"vernier/internal/desk/transaction"
	"vernier/internal/gitcheck"
)

type stackGateResolution struct {
	Input          AutonomyGateInput
	Candidate      transaction.AutoCandidate
	MissingCommits []string
	Blockers       []string
}

func collectPlanCommitSHAs(plan gitcheck.Integration, fallbackSHA string) []string {
	commits := canonicalPlanCommits(plan, fallbackSHA)
	if head := strings.TrimSpace(plan.SHA); head != "" && !slices.Contains(commits, head) {
		commits = append(commits, head)
		slices.Sort(commits)
		commits = slices.Compact(commits)
	}
	return commits
}

// AggregateStackGateInputs merges per-commit A0/A2 submit gate inputs fail-closed for A4 auto-merge.
func AggregateStackGateInputs(inputs []AutonomyGateInput, primary AutonomyGateInput) (AutonomyGateInput, bool) {
	if len(inputs) == 0 {
		no := false
		out := primary
		out.Stage, out.ItemKind, out.Risk = "A4", "merge", reviewpolicy.RiskHigh
		out.EvaluatorPassed, out.TreeSHAMatched = &no, &no
		out.TestGuardPassed, out.ReflexionPassed, out.ErosionPassed = &no, &no, &no
		return out, false
	}
	agg := primary
	if strings.TrimSpace(agg.TaskID) == "" {
		agg.TaskID = inputs[0].TaskID
		agg.TaskKey = inputs[0].TaskKey
		agg.PartKey = inputs[0].PartKey
		agg.PlanVersion = inputs[0].PlanVersion
		agg.RequestID = inputs[0].RequestID
	}
	agg.Stage, agg.ItemKind = "A4", "merge"
	maxRank, maxTier := 0, reviewpolicy.RiskLow
	var allPaths, allDirty []string
	totalLOC, totalWarnings := 0, 0
	tainted, hasOpenA1, untrusted, preflightFailed := false, false, false, false
	coordActor := primary.CoordinatorActor
	evalOK, treeOK, tgOK, refOK, eroOK := true, true, true, true, true
	for _, in := range inputs {
		if r, tier := riskTierRank(in.Risk); r > maxRank {
			maxRank, maxTier = r, tier
		}
		allPaths = append(allPaths, in.Paths...)
		allDirty = append(allDirty, in.DirtyPaths...)
		if in.DiffLOC > 0 {
			totalLOC += in.DiffLOC
		}
		if in.PreflightWarnings > 0 {
			totalWarnings += in.PreflightWarnings
		}
		tainted = tainted || in.Tainted
		hasOpenA1 = hasOpenA1 || in.HasOpenA1 || in.HasOpenL1
		untrusted = untrusted || in.SourceUntrusted
		preflightFailed = preflightFailed || in.PreflightFailed
		coordActor = coordActor || in.CoordinatorActor
		evalOK = evalOK && boolPtrTrue(in.EvaluatorPassed)
		treeOK = treeOK && boolPtrTrue(in.TreeSHAMatched)
		tgOK = tgOK && boolPtrTrue(in.TestGuardPassed)
		refOK = refOK && boolPtrTrue(in.ReflexionPassed)
		eroOK = eroOK && boolPtrTrue(in.ErosionPassed)
	}
	agg.Risk = maxTier
	agg.Paths = riskpath.Normalize(allPaths)
	agg.DirtyPaths = riskpath.Normalize(allDirty)
	agg.DiffLOC = totalLOC
	agg.PreflightWarnings = totalWarnings
	agg.Tainted = tainted
	agg.HasOpenA1, agg.HasOpenL1 = hasOpenA1, hasOpenA1
	agg.SourceUntrusted = untrusted
	agg.PreflightFailed = preflightFailed
	agg.CoordinatorActor = coordActor
	agg.EvaluatorPassed = &evalOK
	agg.TreeSHAMatched = &treeOK
	agg.TestGuardPassed = &tgOK
	agg.ReflexionPassed = &refOK
	agg.ErosionPassed = &eroOK
	return agg, true
}

func riskTierRank(tier deskkit.RiskTier) (int, deskkit.RiskTier) {
	switch strings.ToLower(strings.TrimSpace(string(tier))) {
	case string(reviewpolicy.RiskLow):
		return 1, reviewpolicy.RiskLow
	case string(reviewpolicy.RiskMedium):
		return 2, reviewpolicy.RiskMedium
	case string(reviewpolicy.RiskHigh):
		return 3, reviewpolicy.RiskHigh
	default:
		return 4, reviewpolicy.RiskHigh
	}
}

func boolPtrTrue(v *bool) bool {
	return v != nil && *v
}

func dedupeSubmitsByTaskPart(rows []dbgen.AutonomyListApprovedSubmitsByCommitRow) []dbgen.AutonomyListApprovedSubmitsByCommitRow {
	if len(rows) <= 1 {
		return rows
	}
	type key struct {
		taskID string
		part   string
	}
	seen := make(map[key]struct{}, len(rows))
	out := make([]dbgen.AutonomyListApprovedSubmitsByCommitRow, 0, len(rows))
	for _, r := range rows {
		k := key{taskID: r.TaskID, part: r.Part}
		if _, exists := seen[k]; exists {
			continue
		}
		seen[k] = struct{}{}
		out = append(out, r)
	}
	return out
}

func (e *Autonomy) resolveStackGateInput(
	ctx context.Context, plan gitcheck.Integration, cand transaction.AutoCandidate,
) stackGateResolution {
	commits := collectPlanCommitSHAs(plan, cand.CommitSHA)
	if len(commits) == 0 {
		agg, _ := AggregateStackGateInputs(nil, cand.GateInput)
		return stackGateResolution{
			Input:     agg,
			Candidate: cand,
			Blockers:  []string{"В плане слияния отсутствуют коммиты для проверки A4 (fail-closed)"},
		}
	}
	tx, err := e.app.DB.Begin(ctx)
	if err != nil {
		agg, _ := AggregateStackGateInputs(nil, cand.GateInput)
		return stackGateResolution{
			Input:     agg,
			Candidate: cand,
			Blockers:  []string{"Не удалось открыть транзакцию проверки стека A4: " + err.Error()},
		}
	}
	defer func() { _ = tx.Rollback(ctx) }()
	qTx := dbgen.New(tx)
	w := e.app.NewWork(ctx, tx)
	repoKey := strings.TrimSpace(plan.Repo)
	if repoKey == "" {
		repoKey = e.app.Project
	}
	headSHA := strings.TrimSpace(plan.SHA)
	if headSHA == "" {
		headSHA = strings.TrimSpace(cand.CommitSHA)
	}
	var perCommit []AutonomyGateInput
	var missing []string
	var primary AutonomyGateInput
	resolvedCand := cand
	if headSHA != "" {
		resolvedCand.CommitSHA = headSHA
	}
	hasTip := false
	for _, sha := range commits {
		rows, qErr := qTx.AutonomyListApprovedSubmitsByCommit(ctx, dbgen.AutonomyListApprovedSubmitsByCommitParams{
			Repo:      repoKey,
			CommitSha: sha,
		})
		if qErr != nil {
			agg, _ := AggregateStackGateInputs(nil, cand.GateInput)
			return stackGateResolution{
				Input:     agg,
				Candidate: resolvedCand,
				Blockers:  []string{"Не удалось загрузить submit-контекст коммита " + shortSHA(sha) + " (fail-closed)"},
			}
		}
		rows = dedupeSubmitsByTaskPart(rows)
		if len(rows) == 0 {
			missing = append(missing, sha)
			continue
		}
		for _, row := range rows {
			in, _ := w.BuildSubmitAutonomyInput(row.TaskID, Command{}, dbgen.AutonomyGetSubmitContextRow(row))
			perCommit = append(perCommit, in)
			isExactCand := sha == headSHA && cand.RequestID > 0 && row.ID == cand.RequestID
			if sha == headSHA && (!hasTip || isExactCand) {
				hasTip = true
				primary = in
				resolvedCand.TaskID = row.TaskID
				resolvedCand.TaskKey = in.TaskKey
				resolvedCand.PartKey = row.Part
				resolvedCand.PlanVersion = int(row.PlanRev)
				resolvedCand.RequestID = row.ID
			}
		}
	}
	primary.CoordinatorActor = cand.GateInput.CoordinatorActor
	agg, ok := AggregateStackGateInputs(perCommit, primary)
	var blockers []string
	if len(missing) > 0 || !ok {
		for _, sha := range missing {
			blockers = append(blockers, fmt.Sprintf("В плане слияния коммит %s не имеет подтверждённого submit-контекста A0/A2 (fail-closed)", shortSHA(sha)))
		}
		if len(blockers) == 0 {
			blockers = append(blockers, "Отсутствует подтверждённый submit-контекст коммитов плана A4 (fail-closed)")
		}
		no := false
		agg.EvaluatorPassed, agg.TreeSHAMatched = &no, &no
		agg.TestGuardPassed, agg.ReflexionPassed, agg.ErosionPassed = &no, &no, &no
	}
	resolvedCand.GateInput = agg
	return stackGateResolution{
		Input:          agg,
		Candidate:      resolvedCand,
		MissingCommits: missing,
		Blockers:       blockers,
	}
}

func (e *Autonomy) resolveBaseBranch(ctx context.Context, q *dbgen.Queries) string {
	if e == nil || e.app == nil {
		return ""
	}
	if q != nil && strings.TrimSpace(e.app.Project) != "" {
		if base, err := q.AutonomyGetProjectBaseBranch(ctx, e.app.Project); err == nil {
			if trimmed := strings.TrimSpace(base); trimmed != "" {
				return trimmed
			}
		}
	}
	if repo, ok := e.app.Repos[e.app.Project]; ok {
		if trimmed := strings.TrimSpace(repo.Branch); trimmed != "" {
			return trimmed
		}
	}
	if len(e.app.Repos) == 1 {
		for _, repo := range e.app.Repos {
			if trimmed := strings.TrimSpace(repo.Branch); trimmed != "" {
				return trimmed
			}
		}
	}
	return ""
}

func (e *Autonomy) repoForTargetBranch(target string) (gitcheck.Repository, bool) {
	if e == nil || e.app == nil {
		return gitcheck.Repository{}, false
	}
	if e.app.BranchResolver != nil {
		return e.app.RepoForBranch(e.app.Project, target)
	}
	r, ok := e.app.Repos[e.app.Project]
	if !ok {
		return gitcheck.Repository{}, false
	}
	if br := strings.TrimSpace(target); br != "" {
		r.Branch = br
	}
	return r, true
}

func applyStackBlockers(dec AutonomyDecision, blockers []string) AutonomyDecision {
	if len(blockers) == 0 {
		return dec
	}
	wasAllowed := dec.Allowed
	dec.Allowed = false
	dec.Blockers = append(dec.Blockers, blockers...)
	dec.GateSnapshot.Blockers = append(dec.GateSnapshot.Blockers, blockers...)
	if wasAllowed || strings.TrimSpace(dec.Reason) == "" {
		dec.Reason = strings.Join(blockers, "; ")
	} else {
		dec.Reason = strings.Join(dec.Blockers, "; ")
	}
	return dec
}
