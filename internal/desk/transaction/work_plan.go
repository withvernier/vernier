package transaction

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"

	"vernier/internal/desk/coord"
	"vernier/internal/desk/core/planning"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/reviewpolicy"
	"vernier/internal/gitcheck"
	"vernier/internal/openspec"
)

func (w Work) presentPlan(task string, rows []Criteria) (int64, error) {
	return w.plan(Command{Task: task, Rows: rows})
}

func (w Work) plan(c Command) (int64, error) {
	id, _, err := w.planWithWarnings(c)
	return id, err
}

func (w Work) planWithWarnings(c Command) (int64, []openspec.PlanPreflightWarning, error) {
	if err := ensureTaskOpenForWork(w.Context, w.Tx, c.Task); err != nil {
		return 0, nil, err
	}
	task, rows := c.Task, c.Rows
	q := dbgen.New(w.Tx)
	pending, err := q.PlanHasPendingReview(w.Context, task)
	if err != nil {
		return 0, nil, err
	}
	if pending != c.Replace {
		return 0, nil, problem("Проверьте текущий план. Для замены открытой версии укажите -replace")
	}
	if len(rows) < 1 || len(rows) > 24 {
		return 0, nil, problem("Нужно от 1 до 24 критериев")
	}
	nextCtx, err := q.PlanGetNextRevContext(w.Context, task)
	if err != nil {
		return 0, nil, err
	}
	rev := int(nextCtx.NextRev)
	count := int(nextCtx.PrevPartCount)
	repo, branch := nextCtx.Repo, nextCtx.Branch
	var number int
	if nextCtx.Number != nil {
		number = int(*nextCtx.Number)
	}
	if len(rows) < count {
		return 0, nil, problem("Удаление принятых обязательств запрещено")
	}
	if err = w.validatePlanSpec(&c, repo, number); err != nil {
		return 0, nil, err
	}
	if err = w.normalizePlanCriteria(task, repo, number, rows); err != nil {
		return 0, nil, err
	}
	if err = w.validatePlanOpenSpecDependencies(repo, branch, c.OpenSpec, rows); err != nil {
		return 0, nil, err
	}
	warnings, err := w.evaluatePlanPreflightForTask(repo, branch, task, rows)
	if err != nil {
		return 0, warnings, err
	}
	blob, _ := json.Marshal(rows)
	ref, files, err := w.freeze(c, blob)
	if err != nil {
		return 0, nil, err
	}
	impact, err := w.materialImpact(c, files)
	if err != nil {
		return 0, nil, err
	}
	if len(impact) > 0 {
		blob = markedRows(rows, impact)
		ref = fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(ref+"\x00"+string(blob))))
	}
	if err = q.PlanInsert(w.Context, dbgen.PlanInsertParams{
		TaskID:  task,
		Rev:     int32(rev),
		BodyRef: ref,
	}); err != nil {
		return 0, nil, err
	}
	if err = w.savePlanParts(task, rev, repo, branch, rows, impact); err != nil {
		return 0, nil, err
	}
	id, err := w.savePlanSubmission(c, task, rev, ref, blob, files)
	return id, warnings, err
}

func (w Work) validatePlanSpec(c *Command, repo string, number int) error {
	if c.OpenSpec == nil {
		return nil
	}
	if repo == "" || w.Services == nil || repo != w.Services.Project {
		return problem("Для OpenSpec нужна задача с кодом рабочего проекта")
	}
	if c.Spec != "" {
		return problem("Выберите OpenSpec или отдельный Markdown, укажите только один источник")
	}
	if err := c.OpenSpec.Validate(fmt.Sprintf("%s-%d", w.effectiveTaskPrefix(repo), number)); err != nil {
		return problem(err.Error())
	}
	c.Spec = c.OpenSpec.Markdown()
	return nil
}

func (w Work) normalizePlanCriteria(task, repo string, number int, rows []Criteria) error {
	for i := range rows {
		if len(rows[i].Paths) > 0 && (repo == "" || w.Services == nil || w.Services.Project == "") {
			return problem("Пути доступны только для кода рабочего проекта")
		}
		paths, e := gitcheck.NormalizeScope(rows[i].Paths)
		if e != nil {
			return problem(fmt.Sprintf("R%d: %s. Исправьте пути плана.", i+1, e))
		}
		rows[i].Paths = append([]string{}, paths...)
		checks, e := openspec.NormalizeRequiredChecks(rows[i].RequiredChecks)
		if e != nil {
			return problem(fmt.Sprintf("R%d: %s.", i+1, e))
		}
		if len(checks) > 0 {
			rows[i].RequiredChecks = checks
		} else {
			rows[i].RequiredChecks = nil
		}
		rows[i].Text = strings.TrimSpace(rows[i].Text)
		if rows[i].Text == "" || len([]rune(rows[i].Text)) > 2000 {
			return problem("Укажите проверяемый критерий до 2000 символов")
		}
	}
	if err := w.normalizePlanInputs(task, rows); err != nil {
		return err
	}
	return planning.NormalizeDependsWithPrefix(rows, number, w.taskPrefixForRepo(repo))
}

func (w Work) taskPrefixForRepo(repo string) string {
	if w.Services == nil {
		return ""
	}
	repoKey := strings.TrimSpace(repo)
	if repoKey == "" {
		repoKey = strings.TrimSpace(w.Services.Project)
	}
	if r, ok := w.Services.Repos[repoKey]; ok && strings.TrimSpace(r.Path) != "" {
		return reviewpolicy.LoadRepoPolicy(r.Path).EffectiveTaskPrefix()
	}
	if w.Services.BranchResolver != nil {
		return w.Services.LoadActivePolicy().EffectiveTaskPrefix()
	}
	return ""
}

func (w Work) effectiveTaskPrefix(repo string) string {
	if prefix := strings.TrimSpace(w.taskPrefixForRepo(repo)); prefix != "" {
		return prefix
	}
	return "VRN"
}

type openSpecRequirement struct {
	providers []int
	covered   []bool
}

func (w Work) validatePlanOpenSpecDependencies(repo, branch string, bundle *openspec.Bundle, rows []Criteria) error {
	if bundle == nil || len(bundle.Files) == 0 || len(rows) == 0 {
		return nil
	}
	baseMatched, baseExtra, baseVerified := w.matchPlanOpenSpecOnBase(repo, branch, bundle)
	return validatePlanOpenSpecDependenciesWithBase(bundle, rows, baseMatched, baseExtra, baseVerified)
}

func (w Work) matchPlanOpenSpecOnBase(repoKey, branch string, bundle *openspec.Bundle) (map[string]bool, []string, bool) {
	if w.Services == nil || bundle == nil || len(bundle.Files) == 0 {
		return nil, nil, false
	}
	repoKey = strings.TrimSpace(repoKey)
	if repoKey == "" {
		repoKey = strings.TrimSpace(w.Services.Project)
	}
	if repoKey == "" {
		return nil, nil, false
	}
	branch = strings.TrimSpace(branch)
	repo, ok := w.Services.Repos[repoKey]
	if w.Services.BranchResolver != nil && branch != "" {
		if br, brOK := w.Services.RepoForBranch(repoKey, branch); brOK && strings.TrimSpace(br.Path) != "" {
			repo = br
			ok = true
		}
	}
	if !ok || strings.TrimSpace(repo.Path) == "" {
		return nil, nil, false
	}
	if branch == "" {
		branch = strings.TrimSpace(repo.Branch)
		if w.Services.BranchResolver != nil {
			if activeRepo, activeOK := w.Services.ActiveRepo(); activeOK && activeRepo.Key == repoKey && strings.TrimSpace(activeRepo.Branch) != "" {
				branch = activeRepo.Branch
			}
		}
	}
	if branch == "" {
		return nil, nil, false
	}
	ctx := w.Context
	if ctx == nil {
		ctx = context.Background()
	}
	head, err := repo.Head(ctx, branch)
	if err != nil || head == "" {
		return nil, nil, false
	}
	paths := make([]string, 0, len(bundle.Files)+1)
	want := make(map[string]string, len(bundle.Files))
	for _, f := range bundle.Files {
		paths = append(paths, f.Path)
		want[f.Path] = f.Body
	}
	specsPrefix := ""
	if change := strings.TrimSpace(bundle.Change); change != "" {
		specsPrefix = "openspec/changes/" + change + "/specs/"
		paths = append(paths, specsPrefix)
	}
	docs, err := repo.Documents(ctx, head, func(p string) bool {
		if _, exists := want[p]; exists {
			return true
		}
		return specsPrefix != "" && strings.HasPrefix(p, specsPrefix) && strings.EqualFold(path.Ext(p), ".md")
	}, paths...)
	if err != nil {
		return nil, nil, false
	}
	matched := make(map[string]bool, len(bundle.Files))
	for _, f := range bundle.Files {
		if body, exists := docs[f.Path]; exists && body == f.Body {
			matched[f.Path] = true
		}
	}
	var extra []string
	if specsPrefix != "" {
		for p := range docs {
			if _, pinned := want[p]; !pinned && strings.HasPrefix(p, specsPrefix) && strings.EqualFold(path.Ext(p), ".md") {
				extra = append(extra, p)
			}
		}
		slices.Sort(extra)
	}
	return matched, extra, true
}

func validatePlanOpenSpecDependencies(bundle *openspec.Bundle, rows []Criteria) error {
	return validatePlanOpenSpecDependenciesWithBase(bundle, rows, nil, nil, false)
}

func validatePlanOpenSpecDependenciesWithBase(bundle *openspec.Bundle, rows []Criteria, baseMatched map[string]bool, baseExtra []string, baseVerified bool) error {
	if bundle == nil || len(bundle.Files) == 0 || len(rows) == 0 {
		return nil
	}
	var missing []string
	var extraMissing []string
	reqs := make([]openSpecRequirement, 0, len(bundle.Files)+len(baseExtra))
	for _, f := range bundle.Files {
		if baseVerified && baseMatched[f.Path] {
			continue
		}
		owners, covered := openSpecOwners(rows, f.Path)
		if len(owners) > 0 {
			reqs = append(reqs, openSpecRequirement{
				providers: owners,
				covered:   covered,
			})
		} else if baseVerified {
			missing = append(missing, f.Path)
		}
	}
	if baseVerified {
		for _, extraPath := range baseExtra {
			owners, covered := openSpecOwners(rows, extraPath)
			if len(owners) > 0 {
				reqs = append(reqs, openSpecRequirement{
					providers: owners,
					covered:   covered,
				})
			} else {
				extraMissing = append(extraMissing, extraPath)
			}
		}
	}
	if len(missing) > 0 {
		slices.Sort(missing)
		missing = slices.Compact(missing)
		return problem(fmt.Sprintf("Закреплённый файл OpenSpec %s отсутствует на целевой ветке и не покрыт ни одной частью плана: добавьте путь в одну из частей плана", strings.Join(missing, ", ")))
	}
	if len(extraMissing) > 0 {
		slices.Sort(extraMissing)
		extraMissing = slices.Compact(extraMissing)
		return problem(fmt.Sprintf("Лишний файл OpenSpec %s присутствует на целевой ветке вне утверждённого пакета и не покрыт ни одной частью плана: добавьте путь в одну из частей плана для удаления", strings.Join(extraMissing, ", ")))
	}
	if len(rows) < 2 {
		return nil
	}
	explicitDeps := make([][]int, len(rows))
	for i, row := range rows {
		for _, dep := range row.Depends {
			if planning.IsPart(dep) {
				if target, err := strconv.Atoi(dep[1:]); err == nil && target >= 1 && target <= len(rows) {
					explicitDeps[i] = append(explicitDeps[i], target-1)
				}
			}
		}
	}
	done := make([]bool, len(rows))
	doneCount := 0
	for {
		progressed := false
		for i := range rows {
			if done[i] || !partDepsSatisfied(explicitDeps[i], done) || !partOpenSpecSatisfied(i, reqs, done) {
				continue
			}
			done[i] = true
			doneCount++
			progressed = true
		}
		if !progressed {
			break
		}
	}
	if doneCount < len(rows) {
		return problem("Обнаружена циклическая зависимость между частями плана с учётом файлов OpenSpec: объедините владение закреплёнными файлами OpenSpec в одной части или уберите встречную зависимость")
	}
	return nil
}

func partDepsSatisfied(deps []int, done []bool) bool {
	for _, dep := range deps {
		if !done[dep] {
			return false
		}
	}
	return true
}

func partOpenSpecSatisfied(partIdx int, reqs []openSpecRequirement, done []bool) bool {
	for _, req := range reqs {
		if req.covered[partIdx] {
			continue
		}
		satisfied := false
		for _, owner := range req.providers {
			if done[owner] {
				satisfied = true
				break
			}
		}
		if !satisfied {
			return false
		}
	}
	return true
}

func openSpecOwners(rows []Criteria, target string) ([]int, []bool) {
	var owners []int
	covered := make([]bool, len(rows))
	for i, row := range rows {
		if scopeCoversPath(row.Paths, target) {
			owners = append(owners, i)
			covered[i] = true
		}
	}
	return owners, covered
}

func scopeCoversPath(scope []string, target string) bool {
	for _, entry := range scope {
		if entry == target || (strings.HasSuffix(entry, "/") && strings.HasPrefix(target, entry)) {
			return true
		}
	}
	return false
}

func (w Work) savePlanParts(task string, rev int, repo, branch string, rows []Criteria, impact map[string]bool) error {
	q := dbgen.New(w.Tx)
	targets := map[string]string{}
	if repo != "" {
		targets[repo] = branch
	}
	targetsJSON, err := json.Marshal(targets)
	if err != nil {
		return err
	}
	for n, row := range rows {
		key := "R" + strconv.Itoa(n+1)
		paths := append([]string{}, row.Paths...)
		if paths == nil {
			paths = []string{}
		}
		pathsJSON, err := json.Marshal(paths)
		if err != nil {
			return err
		}
		deps := append([]string{}, row.Depends...)
		if deps == nil {
			deps = []string{}
		}
		depsJSON, err := json.Marshal(deps)
		if err != nil {
			return err
		}
		reqChecks := append([]string{}, row.RequiredChecks...)
		if reqChecks == nil {
			reqChecks = []string{}
		}
		if len(row.Inputs) > 0 && !slices.Contains(reqChecks, InputCheckKey) {
			reqChecks = append(reqChecks, InputCheckKey)
		}
		revRow, err := q.PlanFindCriterionRevision(w.Context, dbgen.PlanFindCriterionRevisionParams{
			TaskID:          task,
			Code:            key,
			Meaning:         row.Text,
			SourceVersionID: row.Source,
			Paths:           pathsJSON,
			Depends:         depsJSON,
			RequiredChecks:  reqChecks,
		})
		if err != nil {
			return err
		}
		v, latest := revRow.MatchedRevision, revRow.LatestRevision
		inputsChanged, err := w.planInputsChanged(task, key, row.Inputs)
		if err != nil {
			return err
		}
		if v == 0 || impact[key] || inputsChanged {
			v = latest + 1
			if err = q.PlanInsertCriterion(w.Context, dbgen.PlanInsertCriterionParams{
				TaskID:          task,
				Code:            key,
				Revision:        v,
				Meaning:         row.Text,
				SourceVersionID: row.Source,
			}); err != nil {
				return err
			}
		}
		if err = q.PlanInsertPart(w.Context, dbgen.PlanInsertPartParams{
			TaskID:         task,
			PlanRev:        int32(rev),
			Part:           key,
			TargetBranches: targetsJSON,
			RequiredChecks: reqChecks,
		}); err != nil {
			return err
		}
		if err = q.PlanInsertPartCriterion(w.Context, dbgen.PlanInsertPartCriterionParams{
			TaskID:   task,
			PlanRev:  int32(rev),
			Part:     key,
			Revision: v,
		}); err != nil {
			return err
		}
		if err = w.savePlanInputs(task, rev, key, row.Inputs); err != nil {
			return err
		}
	}
	return nil
}

func (w Work) savePlanSubmission(c Command, task string, rev int, ref string, blob []byte, files []attachment) (int64, error) {
	q := dbgen.New(w.Tx)
	id, err := q.PlanInsertReviewRequest(w.Context, dbgen.PlanInsertReviewRequestParams{
		TaskID:      task,
		PlanRev:     int32(rev),
		ArtifactRef: ref,
		Reviewer:    defaultReviewAssignee(),
		RequestedBy: currentActorID(w.Context),
	})
	if err == nil {
		err = q.WorkInsertSubmission(w.Context, dbgen.WorkInsertSubmissionParams{
			RequestID: id,
			Body:      string(blob),
		})
	}
	if err == nil && c.Spec != "" {
		err = q.PlanInsertDeskSpec(w.Context, dbgen.PlanInsertDeskSpecParams{
			RequestID: id,
			Body:      c.Spec,
		})
	}
	if err == nil && c.OpenSpec != nil {
		var bundleJSON []byte
		bundleJSON, err = json.Marshal(c.OpenSpec)
		if err == nil {
			err = q.PlanInsertDeskOpenSpec(w.Context, dbgen.PlanInsertDeskOpenSpecParams{
				RequestID: id,
				Bundle:    bundleJSON,
			})
		}
	}
	for _, file := range files {
		if err != nil {
			break
		}
		err = q.PlanInsertDeskPDF(w.Context, dbgen.PlanInsertDeskPDFParams{
			RequestID: id,
			Name:      file.Name,
			Digest:    file.Digest,
			Content:   file.Content,
		})
	}
	return id, err
}

func (w Work) maybeAutoAcceptPlan(taskID string, c Command, out *Result) {
	if out == nil || out.Request <= 0 || w.Services == nil {
		return
	}
	q := dbgen.New(w.Tx)
	cfg, chiefEnabled, ok := LoadAutonomySettingsWithChief(w.Context, q)
	if !ok || chiefEnabled || coord.ControlLevelRank(cfg.ControlLevel) < coord.ControlLevelRank(coord.ControlLevelA2) {
		return
	}
	planCtx, err := q.AutonomyGetPlanContext(w.Context, out.Request)
	if err != nil {
		return
	}
	var allPaths []string
	for _, r := range c.Rows {
		allPaths = append(allPaths, r.Paths...)
	}
	risk := reviewpolicy.AssessRiskWithPolicy(allPaths, 0, w.Services.LoadActivePolicy())
	hasA1, _ := q.AutonomyHasOpenA1Blocker(w.Context, taskID)
	tainted, _ := q.AutonomyHasTaskTaint(w.Context, dbgen.AutonomyHasTaskTaintParams{TaskID: taskID, RunID: c.Run})
	taskKey := fmt.Sprintf("%s-%d", w.effectiveTaskPrefix(""), planCtx.Number)
	dec, _ := evaluateAutonomyGateWithLiveHedwig(w.Context, q, cfg, coord.AutonomyGateInput{
		Stage: "A2", ItemKind: "plan", TaskID: taskID, TaskKey: taskKey,
		PlanVersion: int(planCtx.PlanRev), RequestID: out.Request,
		Risk: risk.Tier, Paths: allPaths, Tainted: tainted, HasOpenA1: hasA1, HasOpenL1: hasA1,
		PreflightWarnings: planning.CountBlockingWarnings(out.Warnings),
	}, allPaths)
	RecordAutonomyDecisionLog(w.Context, q, taskID, taskKey, "", int(planCtx.PlanRev), out.Request, "A2", "", "", planCtx.Branch, cfg.AutonomyMode, risk.Tier, dec)
	if !dec.Allowed {
		return
	}
	reason := dec.Reason
	if err := q.AutonomyInsertDecision(w.Context, dbgen.AutonomyInsertDecisionParams{
		RequestID: out.Request, ActorID: AutonomyActorSystem, Verdict: "approve", Reason: &reason,
	}); err != nil {
		return
	}
	_ = w.AfterApprove(out.Request)
}
