package desk

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/security"
)

// HandoffSummary carries uncommitted working tree observations supplied by the caller.
type HandoffSummary struct {
	Dirty  bool     `json:"dirty"`
	Staged bool     `json:"staged"`
	Paths  []string `json:"paths,omitempty"`
}

func parseHolder(raw string, allowDefault bool) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" {
		if allowDefault {
			return "agent", nil
		}
		return "", problem("Укажите исполнителя")
	}
	if utf8.RuneCountInString(name) > 64 {
		return "", problem("Имя исполнителя не должно превышать 64 символа")
	}
	for _, r := range name {
		if !unicode.IsPrint(r) {
			return "", problem("Имя исполнителя содержит недопустимые символы")
		}
	}
	return name, nil
}

func rejectAuthorityEscalation(c Command) error {
	if len(c.Rows) > 0 || len(c.Decisions) > 0 || c.ConfirmL3 || c.Publish || c.Verdict != "" ||
		c.Private || c.Answer != "" || len(c.Options) > 0 || c.OpenSpec != nil || c.Spec != "" ||
		len(c.Impact) > 0 || len(c.PDF) > 0 || c.Issue != "" || c.JiraBody != "" ||
		c.Change != "" || c.PageSHA256 != "" || c.Group || c.Replace {
		return problem("Консультация и передача не меняют границы плана, приватность переписки и полномочия L0-L4")
	}
	return nil
}

func sanitizeUncommitted(in *HandoffSummary) map[string]any {
	out := map[string]any{"dirty": false, "staged": false, "paths": []string{}}
	if in == nil {
		return out
	}
	out["dirty"] = in.Dirty
	out["staged"] = in.Staged
	seen := map[string]bool{}
	paths := make([]string, 0, len(in.Paths))
	for _, raw := range in.Paths {
		p := strings.TrimSpace(raw)
		if p == "" || seen[p] || utf8.RuneCountInString(p) > 512 || !utf8.ValidString(p) || strings.ContainsAny(p, "\x00\r\n") {
			continue
		}
		seen[p] = true
		paths = append(paths, p)
		if len(paths) >= 256 {
			break
		}
	}
	slices.Sort(paths)
	out["paths"] = paths
	return out
}

// consult records a public task consultation message without creating or altering any work_run.
func (w work) consult(c Command, out *actionResult) (string, error) {
	if err := rejectAuthorityEscalation(c); err != nil {
		return "", err
	}
	if c.Task == "" || c.Body == "" || utf8.RuneCountInString(c.Body) > 4000 {
		return "", problem("Для консультации укажите задачу и текст до 4000 символов")
	}
	holder, err := parseHolder(c.Holder, true)
	if err != nil {
		return "", err
	}
	var recipient string
	if strings.TrimSpace(c.Recipient) != "" {
		recipient, err = parseHolder(c.Recipient, false)
		if err != nil {
			return "", err
		}
	}
	q := dbgen.New(w.Tx)
	if _, err := q.HandoffGetTaskTitle(w.Context, c.Task); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", problem("Задача для консультации не найдена")
		}
		return "", err
	}
	subject := strings.TrimSpace(c.Title)
	if c.ID != 0 {
		parentTitle, err := q.HandoffGetPublicTaskLetterTitle(w.Context, dbgen.HandoffGetPublicTaskLetterTitleParams{
			ID:     c.ID,
			TaskID: c.Task,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return "", problem("Для консультации выберите публичное письмо этой задачи")
		}
		if err != nil {
			return "", err
		}
		if subject == "" {
			subject = parentTitle
		}
	}
	if subject == "" {
		subject = "Консультация"
		if c.Part != "" {
			subject += " " + c.Part
		}
		if recipient != "" {
			subject += " · " + recipient
		}
	}
	if utf8.RuneCountInString(subject) > 160 {
		subject = string([]rune(subject)[:157]) + "..."
	}
	sender := strings.TrimSpace(c.Sender)
	if sender == "" {
		sender = holder
	}
	task, letterID, err := w.receiveID(Command{
		Task:    c.Task,
		ID:      c.ID,
		Title:   subject,
		Body:    c.Body,
		Sender:  sender,
		Private: false,
	}, "local", "")
	if err != nil {
		return "", err
	}
	out.Letter = letterID
	return task, nil
}

func (w work) handoffOffer(c Command, out *actionResult) (string, error) {
	if err := rejectAuthorityEscalation(c); err != nil {
		return "", err
	}
	if c.Task == "" || c.Run <= 0 || c.Part == "" {
		return "", problem("Укажите задачу, активный запуск и часть плана для передачи")
	}
	if utf8.RuneCountInString(c.Body) > 2000 {
		return "", problem("Сопроводительное сообщение не должно превышать 2000 символов")
	}
	from, err := parseHolder(c.Holder, true)
	if err != nil {
		return "", err
	}
	to, err := parseHolder(c.Recipient, false)
	if err != nil {
		return "", problem("Укажите получателя передачи")
	}
	if from == to {
		return "", problem("Получатель передачи должен отличаться от текущего владельца запуска")
	}
	q := dbgen.New(w.Tx)
	run, err := q.HandoffLockRunForOffer(w.Context, dbgen.HandoffLockRunForOfferParams{
		ID:     c.Run,
		TaskID: c.Task,
		Part:   c.Part,
	})
	if err != nil {
		return "", err
	}
	scope, err := decodeRunPaths(run.Paths)
	if err != nil {
		return "", err
	}
	plan := int(run.PlanRev)
	curHolder, root, branch, base, repo, ownerID, reviewer := run.Holder, run.Root, run.Branch, run.BaseSha, run.Repo, run.OwnerID, run.Reviewer
	if ownerID != "local" || reviewer != "local" {
		return "", problem("Нет полномочий на передачу запуска в этой задаче")
	}
	if repo == "" || w.app.project != repo {
		return "", problem("Нужна задача с кодом рабочего проекта")
	}
	if from != curHolder {
		return "", problem("Передать запуск может только его текущий владелец")
	}
	if c.Root != "" && c.Root != root || c.Branch != "" && c.Branch != branch {
		return "", problem(c.Part + ": проверьте рабочий каталог и ветку запуска через next.")
	}
	if err := w.checkCritical(c.Task, c.Part); err != nil {
		return "", err
	}
	r, ok := w.app.repoForBranch(repo, run.TargetBranch)
	if !ok {
		return "", problem("Нужна задача с кодом рабочего проекта")
	}
	head, err := r.WorktreeHead(w.Context, root, branch)
	if err != nil {
		return "", problem(c.Part + ": " + err.Error() + ". Проверьте next.")
	}
	if c.SHA != "" && head != c.SHA {
		return "", stale
	}
	if !r.Contains(w.Context, base, head) {
		return "", problem(c.Part + ": HEAD не содержит исходный коммит запуска. Сверьте ветку и SHA.")
	}
	if err := w.checkOverlap(repo, c.Part, scope, c.Run); err != nil {
		return "", err
	}
	summary, err := w.buildHandoffSummary(c.Task, c.Run, plan, c.Part, curHolder, to, root, branch, base, head, scope, c.HandoffSummary, c.Body)
	if err != nil {
		return "", err
	}
	rawSummary, err := json.Marshal(summary)
	if err != nil {
		return "", err
	}
	handoffID, err := q.HandoffInsertOffer(w.Context, dbgen.HandoffInsertOfferParams{
		RunID:      c.Run,
		TaskID:     c.Task,
		PlanRev:    run.PlanRev,
		Part:       c.Part,
		FromHolder: curHolder,
		ToHolder:   to,
		Summary:    json.RawMessage(rawSummary),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", problem("Для этого запуска уже открыто предложение передачи")
	}
	if err != nil {
		return "", err
	}
	out.Run = c.Run
	out.Handoff = handoffID
	return c.Task, nil
}

func (w work) buildHandoffSummary(
	taskID string,
	runID int64,
	plan int,
	part, from, to, root, branch, base, head string,
	scope []string,
	uncommitted *HandoffSummary,
	note string,
) (map[string]any, error) {
	q := dbgen.New(w.Tx)
	runRows, err := q.HandoffListActiveRunsByTask(w.Context, taskID)
	if err != nil {
		return nil, err
	}
	activeRuns := make([]map[string]any, 0, len(runRows))
	for _, r := range runRows {
		activeRuns = append(activeRuns, map[string]any{
			"id": r.ID, "part": r.Part, "holder": r.Holder, "root": r.Root, "branch": r.Branch, "current": r.ID == runID,
		})
	}

	critRows, err := q.HandoffListOpenCriticalGates(w.Context, taskID)
	if err != nil {
		return nil, err
	}
	critical := make([]map[string]any, 0, len(critRows))
	for _, r := range critRows {
		critical = append(critical, map[string]any{"part": r.Part, "letter": r.LetterID, "status": r.Status})
	}

	// Strictly exclude private letters (l.private = false) from handoff blockers.
	qRows, err := q.HandoffListOpenPublicQuestions(w.Context, taskID)
	if err != nil {
		return nil, err
	}
	questions := make([]map[string]any, 0, len(qRows))
	for _, r := range qRows {
		questions = append(questions, map[string]any{"letter": r.ID, "title": r.Title})
	}

	paths := scope
	if paths == nil {
		paths = []string{}
	}
	summary := map[string]any{
		"recipient": to,
		"from":      from,
		"part":      part,
		"plan":      plan,
		"paths":     paths,
		"worktree": map[string]any{
			"root":   root,
			"branch": branch,
			"base":   base,
			"head":   head,
		},
		"uncommitted": sanitizeUncommitted(uncommitted),
		"blockers": map[string]any{
			"active_runs": activeRuns,
			"critical":    critical,
			"questions":   questions,
		},
	}
	if note != "" {
		summary["note"] = note
	}
	return summary, nil
}

func (w work) handoffDecline(c Command, out *actionResult) (string, error) {
	if err := rejectAuthorityEscalation(c); err != nil {
		return "", err
	}
	if c.Task == "" || c.Handoff <= 0 {
		return "", problem("Укажите задачу и номер предложения передачи")
	}
	if utf8.RuneCountInString(c.Body) > 2000 {
		return "", problem("Причина отказа не должна превышать 2000 символов")
	}
	actor, err := parseHolder(c.Holder, false)
	if err != nil {
		return "", err
	}
	q := dbgen.New(w.Tx)
	pending, err := q.HandoffLockPending(w.Context, dbgen.HandoffLockPendingParams{ID: c.Handoff, TaskID: c.Task})
	if err != nil {
		return "", err
	}
	if actor != pending.ToHolder {
		return "", problem("Отклонить передачу может только указанный получатель")
	}
	if err := q.HandoffDecline(w.Context, dbgen.HandoffDeclineParams{ID: c.Handoff, Reason: c.Body}); err != nil {
		return "", err
	}
	out.Handoff = c.Handoff
	out.Run = pending.RunID
	return c.Task, nil
}

func (w work) handoffCancel(c Command, out *actionResult) (string, error) {
	if err := rejectAuthorityEscalation(c); err != nil {
		return "", err
	}
	if c.Task == "" || c.Handoff <= 0 {
		return "", problem("Укажите задачу и номер предложения передачи")
	}
	if utf8.RuneCountInString(c.Body) > 2000 {
		return "", problem("Причина отмены не должна превышать 2000 символов")
	}
	actor, err := parseHolder(c.Holder, false)
	if err != nil {
		return "", err
	}
	q := dbgen.New(w.Tx)
	pending, err := q.HandoffLockPending(w.Context, dbgen.HandoffLockPendingParams{ID: c.Handoff, TaskID: c.Task})
	if err != nil {
		return "", err
	}
	if actor != pending.FromHolder {
		return "", problem("Отменить передачу может только текущий владелец запуска")
	}
	if err := q.HandoffCancel(w.Context, dbgen.HandoffCancelParams{ID: c.Handoff, Reason: c.Body}); err != nil {
		return "", err
	}
	out.Handoff = c.Handoff
	out.Run = pending.RunID
	return c.Task, nil
}

// handoffAccept atomically revokes the old work_run and registers the recipient's new work_run
// in one PostgreSQL transaction while holding desk_meta FOR UPDATE.
func (w work) handoffAccept(c Command, out *actionResult) (string, error) {
	if err := rejectAuthorityEscalation(c); err != nil {
		return "", err
	}
	if c.Task == "" || c.Handoff <= 0 {
		return "", problem("Укажите задачу и номер предложения передачи")
	}
	if !c.Accept {
		return "", problem("Для принятия передачи требуется явное подтверждение получателя")
	}
	if utf8.RuneCountInString(c.Body) > 2000 {
		return "", problem("Комментарий принятия не должен превышать 2000 символов")
	}
	actor, err := parseHolder(c.Holder, false)
	if err != nil {
		return "", err
	}
	q := dbgen.New(w.Tx)
	pending, err := q.HandoffLockPending(w.Context, dbgen.HandoffLockPendingParams{ID: c.Handoff, TaskID: c.Task})
	if err != nil {
		return "", err
	}
	oldRunID, planRev, part, fromHolder, toHolder := pending.RunID, int(pending.PlanRev), pending.Part, pending.FromHolder, pending.ToHolder
	if actor != toHolder {
		return "", problem("Принять передачу может только указанный получатель с подтверждёнными полномочиями")
	}
	if c.Run > 0 && c.Run != oldRunID {
		return "", problem("Номер исходного запуска не совпадает с предложением передачи")
	}
	if c.Part != "" && c.Part != part {
		return "", problem("Часть задачи не совпадает с предложением передачи")
	}
	if c.Plan > 0 && c.Plan != planRev {
		return "", stale
	}

	run, err := q.HandoffLockRunForAccept(w.Context, dbgen.HandoffLockRunForAcceptParams{
		ID:      oldRunID,
		TaskID:  c.Task,
		PlanRev: pending.PlanRev,
		Part:    part,
	})
	if err != nil {
		return "", err
	}
	scope, err := decodeRunPaths(run.Paths)
	if err != nil {
		return "", err
	}
	if run.OwnerID != "local" || run.Reviewer != "local" {
		return "", problem("Нет полномочий на передачу запуска в этой задаче")
	}
	if run.Holder != fromHolder {
		return "", stale
	}
	if run.Repo == "" || w.app.project != run.Repo {
		return "", problem("Нужна задача с кодом рабочего проекта")
	}
	if err := w.checkCritical(c.Task, part); err != nil {
		return "", err
	}
	newBase, err := w.resolveHandoffBase(run.Repo, run.TargetBranch, c, part, run.Root, run.Branch, run.BaseSha)
	if err != nil {
		return "", err
	}
	newRunID, err := w.commitHandoffTransfer(c, oldRunID, planRev, part, run.Repo, scope, newBase, toHolder)
	if err != nil {
		return "", err
	}
	out.Run = newRunID
	out.Handoff = c.Handoff
	return c.Task, nil
}

func (w work) resolveHandoffBase(repo, targetBranch string, c Command, part, oldRoot, oldBranch, oldBase string) (string, error) {
	if c.Root == "" || c.Branch == "" || c.SHA == "" {
		return "", problem("Укажите рабочий каталог, ветку и HEAD получателя для принятия передачи")
	}
	r, ok := w.app.repoForBranch(repo, targetBranch)
	if !ok {
		return "", problem("Нужна задача с кодом рабочего проекта")
	}
	head, err := r.WorktreeHead(w.Context, c.Root, c.Branch)
	if err != nil {
		return "", problem(part + ": " + err.Error() + ". Проверьте next.")
	}
	if head != c.SHA {
		return "", stale
	}
	if c.Root == oldRoot && c.Branch == oldBranch {
		if !r.Contains(w.Context, oldBase, head) {
			return "", problem(part + ": HEAD не содержит исходный коммит передаваемого запуска. Сверьте ветку и SHA.")
		}
		return oldBase, nil
	}
	if r.Contains(w.Context, oldBase, head) {
		return oldBase, nil
	}
	return head, nil
}

func (w work) commitHandoffTransfer(c Command, oldRunID int64, planRev int, part, repo string, scope []string, newBase, toHolder string) (int64, error) {
	if err := w.checkOverlap(repo, part, scope, oldRunID); err != nil {
		return 0, err
	}
	q := dbgen.New(w.Tx)
	occupied, err := q.HandoffIsTargetOccupied(w.Context, dbgen.HandoffIsTargetOccupiedParams{
		ID:     oldRunID,
		Root:   c.Root,
		Branch: c.Branch,
		TaskID: c.Task,
		Part:   part,
	})
	if err != nil {
		return 0, err
	}
	if occupied {
		return 0, problem("Часть, рабочий каталог или ветка уже заняты другим исполнителем")
	}

	// Atomically revoke the old run and register the new run in the exact same transaction,
	// propagating any active unendorsed IFC taint so handoff cannot launder taint.
	revoked, err := q.HandoffRevokeOldRun(w.Context, dbgen.HandoffRevokeOldRunParams{
		ID:     oldRunID,
		TaskID: c.Task,
	})
	if err != nil {
		return 0, err
	}
	oldTaint := security.TaintState{
		Tainted:    revoked.Tainted,
		Source:     revoked.TaintSource,
		TaintedAt:  revoked.TaintedAt,
		EndorsedAt: revoked.TaintEndorsedAt,
		EndorsedBy: revoked.TaintEndorsedBy,
	}
	var inheritTainted bool
	var inheritSource string
	var inheritTaintedAt *time.Time
	if oldTaint.IsActiveTaint() {
		inheritTainted = true
		inheritSource = oldTaint.Source
		inheritTaintedAt = oldTaint.TaintedAt
		if inheritTaintedAt == nil {
			now := time.Now().UTC()
			inheritTaintedAt = &now
		}
	}
	newRunID, err := q.RunInsertWithTaint(w.Context, dbgen.RunInsertWithTaintParams{
		TaskID:      c.Task,
		PlanRev:     int32(planRev),
		Part:        part,
		Root:        c.Root,
		Branch:      c.Branch,
		BaseSha:     newBase,
		Holder:      toHolder,
		Tainted:     inheritTainted,
		TaintSource: inheritSource,
		TaintedAt:   inheritTaintedAt,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, problem("Часть, рабочий каталог или ветка уже заняты другим исполнителем")
	}
	if err != nil {
		return 0, err
	}
	if _, err := q.HandoffAccept(w.Context, dbgen.HandoffAcceptParams{
		NewRunID: newRunID,
		Reason:   c.Body,
		ID:       c.Handoff,
	}); err != nil {
		return 0, err
	}
	return newRunID, nil
}
