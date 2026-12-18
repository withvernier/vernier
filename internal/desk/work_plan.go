package desk

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"vernier/internal/desk/dbgen"
	"vernier/internal/gitcheck"
	"vernier/internal/openspec"
)

func (w work) presentPlan(task string, rows []Criteria) (int64, error) {
	return w.plan(Command{Task: task, Rows: rows})
}

func (w work) plan(c Command) (int64, error) {
	id, _, err := w.planWithWarnings(c)
	return id, err
}

func (w work) planWithWarnings(c Command) (int64, []openspec.PlanPreflightWarning, error) {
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

func (w work) validatePlanSpec(c *Command, repo string, number int) error {
	if c.OpenSpec == nil {
		return nil
	}
	if repo == "" || repo != w.app.project {
		return problem("Для OpenSpec нужна задача с кодом рабочего проекта")
	}
	if c.Spec != "" {
		return problem("Выберите OpenSpec или отдельный Markdown, укажите только один источник")
	}
	if err := c.OpenSpec.Validate(fmt.Sprintf("VRN-%d", number)); err != nil {
		return problem(err.Error())
	}
	c.Spec = c.OpenSpec.Markdown()
	return nil
}

func (w work) normalizePlanCriteria(task, repo string, number int, rows []Criteria) error {
	for i := range rows {
		if len(rows[i].Paths) > 0 && (repo == "" || w.app.project == "") {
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
	return normalizeDepends(rows, number)
}

func (w work) savePlanParts(task string, rev int, repo, branch string, rows []Criteria, impact map[string]bool) error {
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
		if len(row.Inputs) > 0 && !slices.Contains(reqChecks, inputCheckKey) {
			reqChecks = append(reqChecks, inputCheckKey)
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

func (w work) savePlanSubmission(c Command, task string, rev int, ref string, blob []byte, files []attachment) (int64, error) {
	q := dbgen.New(w.Tx)
	id, err := q.PlanInsertReviewRequest(w.Context, dbgen.PlanInsertReviewRequestParams{
		TaskID:      task,
		PlanRev:     int32(rev),
		ArtifactRef: ref,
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
			Content:   file.content,
		})
	}
	return id, err
}

var (
	depPartPattern     = regexp.MustCompile(`^R[1-9][0-9]?$`)
	depTaskPattern     = regexp.MustCompile(`^VRN-[1-9][0-9]*$`)
	depTaskPartPattern = regexp.MustCompile(`^VRN-[1-9][0-9]*:R[1-9][0-9]?$`)
)

func normalizeDepends(rows []Criteria, taskNumber int) error {
	selfTask := fmt.Sprintf("VRN-%d", taskNumber)
	edges := make(map[int][]int, len(rows))
	for i := range rows {
		if len(rows[i].Depends) == 0 {
			rows[i].Depends = nil
			continue
		}
		selfPart := fmt.Sprintf("R%d", i+1)
		seen := make(map[string]bool, len(rows[i].Depends))
		norm := make([]string, 0, len(rows[i].Depends))
		for _, raw := range rows[i].Depends {
			dep := strings.ToUpper(strings.TrimSpace(raw))
			if dep == "" {
				return problem(fmt.Sprintf("%s: пустая зависимость", selfPart))
			}
			if depTaskPartPattern.MatchString(dep) {
				taskKey, partKey, _ := strings.Cut(dep, ":")
				if taskKey == selfTask {
					dep = partKey
				}
			}
			switch {
			case depPartPattern.MatchString(dep):
				target, _ := strconv.Atoi(dep[1:])
				if target < 1 || target > len(rows) {
					return problem(fmt.Sprintf("%s: зависимость %s отсутствует в текущем плане", selfPart, dep))
				}
				if dep == selfPart {
					return problem(fmt.Sprintf("%s: часть не может зависеть сама от себя", selfPart))
				}
				edges[i+1] = append(edges[i+1], target)
			case depTaskPattern.MatchString(dep):
				if dep == selfTask {
					return problem(fmt.Sprintf("%s: часть не может зависеть от своей задачи %s", selfPart, dep))
				}
			case depTaskPartPattern.MatchString(dep):
				// Valid cross-task part dependency.
			default:
				return problem(fmt.Sprintf("%s: недопустимая зависимость %q. Укажите R1, VRN-101 или VRN-101:R1", selfPart, raw))
			}
			if !seen[dep] {
				seen[dep] = true
				norm = append(norm, dep)
			}
		}
		slices.Sort(norm)
		rows[i].Depends = norm
	}
	// Detect circular intra-task dependencies via 3-color DFS.
	color := make([]int, len(rows)+1)
	var visit func(int) bool
	visit = func(u int) bool {
		color[u] = 1
		for _, v := range edges[u] {
			if color[v] == 1 || (color[v] == 0 && visit(v)) {
				return true
			}
		}
		color[u] = 2
		return false
	}
	for i := 1; i <= len(rows); i++ {
		if color[i] == 0 && visit(i) {
			return problem("Обнаружена циклическая зависимость между частями плана")
		}
	}
	return nil
}
