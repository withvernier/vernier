package transaction

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/core/action"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/merge"
)

const InputCheckKey = merge.InputCheckKey

var inputPartPattern = regexp.MustCompile(`^R([1-9][0-9]?)$`)

// InputRef declares a mandatory upstream dependency on a specific task part.
type InputRef = action.InputRef

type InputSnapshot = merge.InputSnapshot

func InputSetDigest(in []InputSnapshot) string { return merge.InputSetDigest(in) }
func ShouldCutoffRecheck(prev, curr []InputSnapshot) (bool, []string) {
	return merge.ShouldCutoffRecheck(prev, curr)
}
func (w Work) recheck() merge.Recheck {
	return merge.Recheck{Context: w.Context, Queries: dbgen.New(w.Tx)}
}

func (w Work) normalizePlanInputs(task string, rows []Criteria) error {
	for i := range rows {
		if len(rows[i].Inputs) == 0 {
			rows[i].Inputs = nil
			continue
		}
		if len(rows[i].Inputs) > 16 {
			return problem("Для одной части можно указать до 16 входных зависимостей")
		}
		partKey := "R" + strconv.Itoa(i+1)
		seen := make(map[InputRef]bool, len(rows[i].Inputs))
		normalized := make([]InputRef, 0, len(rows[i].Inputs))
		for _, in := range rows[i].Inputs {
			in.Task = strings.TrimSpace(in.Task)
			in.Part = strings.TrimSpace(in.Part)
			m := inputPartPattern.FindStringSubmatch(in.Part)
			if in.Task == "" || m == nil {
				return problem(fmt.Sprintf("%s: укажите входную зависимость с задачей и частью R1..R24", partKey))
			}
			partNum, _ := strconv.Atoi(m[1])
			if partNum < 1 || partNum > 24 {
				return problem(fmt.Sprintf("%s: укажите часть входной зависимости от R1 до R24", partKey))
			}
			if in.Task == task && in.Part == partKey {
				return problem(fmt.Sprintf("%s: часть не может зависеть сама от себя", partKey))
			}
			if in.Task == task && partNum > len(rows) {
				return problem(fmt.Sprintf("%s: внутренняя зависимость %s отсутствует в плане", partKey, in.Part))
			}
			ok, err := dbgen.New(w.Tx).RecheckWorkTaskExists(w.Context, in.Task)
			if err != nil {
				return err
			}
			if !ok {
				return problem(fmt.Sprintf("%s: входная зависимость должна указывать на существующую рабочую задачу", partKey))
			}
			if seen[in] {
				return problem(fmt.Sprintf("%s: укажите входные зависимости без повторов", partKey))
			}
			seen[in] = true
			normalized = append(normalized, in)
		}
		slices.SortFunc(normalized, func(a, b InputRef) int {
			if a.Task != b.Task {
				return strings.Compare(a.Task, b.Task)
			}
			return strings.Compare(a.Part, b.Part)
		})
		rows[i].Inputs = normalized
	}
	return nil
}

func (w Work) planInputsChanged(task, part string, inputs []InputRef) (bool, error) {
	q := dbgen.New(w.Tx)
	hasApproved, err := q.RecheckApprovedPlanExists(w.Context, task)
	if err != nil {
		return false, err
	}
	if !hasApproved {
		return false, nil
	}
	rows, err := q.RecheckListApprovedPlanInputs(w.Context, dbgen.RecheckListApprovedPlanInputsParams{
		TaskID: task,
		Part:   part,
	})
	if err != nil {
		return false, err
	}
	prev := make([]InputRef, len(rows))
	for i, r := range rows {
		prev[i] = InputRef{Task: r.TaskID, Part: r.Part}
	}
	return !slices.Equal(prev, inputs), nil
}

func (w Work) savePlanInputs(task string, rev int, part string, inputs []InputRef) error {
	q := dbgen.New(w.Tx)
	for _, in := range inputs {
		if err := q.RecheckInsertPlanInput(w.Context, dbgen.RecheckInsertPlanInputParams{
			TaskID:      task,
			PlanRev:     int32(rev),
			Part:        part,
			InputTaskID: in.Task,
			InputPart:   in.Part,
		}); err != nil {
			return err
		}
	}
	return nil
}

func (w Work) AfterApprove(requestID int64) error {
	return w.afterApproveBatch([]int64{requestID})
}

func (w Work) afterApproveBatch(requestIDs []int64) error {
	if len(requestIDs) == 0 {
		return nil
	}
	type approvedItem struct {
		TaskID string
		Part   string
	}
	rows, err := dbgen.New(w.Tx).RecheckListApprovedReviewRequests(w.Context, requestIDs)
	if err != nil {
		return err
	}
	hasPlanApproval := false
	items := make([]approvedItem, len(rows))
	for i, r := range rows {
		items[i] = approvedItem{TaskID: r.TaskID, Part: r.Part}
		if r.Part == "" {
			hasPlanApproval = true
		}
	}
	if hasPlanApproval {
		if err := w.reconcileActiveRunsOnApprovedPlans(requestIDs); err != nil {
			return err
		}
	}
	seenTasks := map[string]bool{}
	for _, it := range items {
		if !seenTasks[it.TaskID] {
			seenTasks[it.TaskID] = true
			if _, err := w.recheck().SyncTaskInputChecks(it.TaskID); err != nil {
				return err
			}
		}
	}
	seenParts := map[approvedItem]bool{}
	for _, it := range items {
		if it.Part == "" || seenParts[it] {
			continue
		}
		seenParts[it] = true
		if _, err := w.recheck().SyncDependentInputChecks(it.TaskID, it.Part); err != nil {
			return err
		}
	}
	return nil
}

func (w Work) recordInputCheck(c Command, out *Result) (string, error) {
	if c.ID <= 0 || c.Passed == nil {
		return "", problem("Укажите номер проверки и результат (пройдена или нет)")
	}
	evidence := strings.TrimSpace(c.Body)
	if !*c.Passed && evidence == "" {
		return "", problem("Укажите причину непройденной проверки")
	}
	if *c.Passed && evidence == "" {
		evidence = "Подтверждено"
	}
	if len([]rune(evidence)) > 2000 {
		return "", problem("Укажите результат проверки до 2000 символов")
	}

	q := dbgen.New(w.Tx)
	view, err := q.RecheckGetInputCheckView(w.Context, c.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", problem("Проверка набора входов не найдена")
	}
	if err != nil {
		return "", err
	}
	taskID := view.TaskID
	planRev := int(view.PlanRev)
	part := view.Part
	digest := view.InputSetDigest
	isLatest := view.IsLatest
	checkInputsRaw := []byte(view.Inputs)
	if c.Task != "" && c.Task != taskID {
		return "", problem("Проверка относится к другой задаче")
	}
	if c.Digest != "" && c.Digest != digest {
		return "", problem("Отпечаток набора входных версий не совпадает с указанной проверкой")
	}

	approvedRev32, err := q.RecheckGetApprovedPlanRev(w.Context, taskID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", problem("План задачи сверки не утверждён")
		}
		return "", err
	}
	if !isLatest || int(approvedRev32) != planRev {
		return "", problem("Эта проверка относится к устаревшему набору версий. Проверьте актуальную пару входов.")
	}
	snaps, ready, err := w.recheck().CurrentPartInputSnapshots(taskID, planRev, part)
	if err != nil {
		return "", err
	}
	if !ready {
		return "", problem("Актуальный набор входных версий изменился. Обновите снимок и проверьте новую пару.")
	}
	if InputSetDigest(snaps) != digest {
		var prevSnaps []InputSnapshot
		cutoff := false
		if json.Unmarshal(checkInputsRaw, &prevSnaps) == nil {
			cutoff, _ = ShouldCutoffRecheck(prevSnaps, snaps)
		}
		if !cutoff {
			return "", problem("Актуальный набор входных версий изменился. Обновите снимок и проверьте новую пару.")
		}
	}

	if err := q.RecheckInsertInputCheckOutcome(w.Context, dbgen.RecheckInsertInputCheckOutcomeParams{
		CheckID:     c.ID,
		Passed:      *c.Passed,
		EvidenceRef: evidence,
		ActorID:     currentActorID(w.Context),
	}); err != nil {
		return "", err
	}

	reqID, err := q.RecheckGetCurrentPartRequestID(w.Context, dbgen.RecheckGetCurrentPartRequestIDParams{
		TaskID:  taskID,
		PlanRev: view.PlanRev,
		Part:    part,
	})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", err
	}
	if reqID > 0 {
		if err := w.recheck().RecordPartCheckOutcome(reqID, *c.Passed, evidence); err != nil {
			return "", err
		}
	}
	out.Check = c.ID
	return taskID, nil
}

func (w Work) syncInputChecksCmd(c Command, out *Result) (string, error) {
	if c.Task == "" {
		return "", problem("Укажите задачу для синхронизации проверок входов")
	}
	q := dbgen.New(w.Tx)
	ok, err := q.RecheckWorkTaskExists(w.Context, c.Task)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", problem("Укажите существующую рабочую задачу")
	}
	var lastID int64
	id, err := w.recheck().SyncTaskInputChecks(c.Task)
	if err != nil {
		return "", err
	}
	if id > 0 {
		lastID = id
	}
	if c.Part != "" {
		id, err = w.recheck().SyncDependentInputChecks(c.Task, c.Part)
		if err != nil {
			return "", err
		}
		if id > 0 {
			lastID = id
		}
	} else {
		parts, err := q.RecheckListApprovedPlanParts(w.Context, c.Task)
		if err != nil {
			return "", err
		}
		for _, part := range parts {
			id, err = w.recheck().SyncDependentInputChecks(c.Task, part)
			if err != nil {
				return "", err
			}
			if id > 0 {
				lastID = id
			}
		}
	}
	out.Check = lastID
	return c.Task, nil
}
