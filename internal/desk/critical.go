package desk

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
)

const missingConfirmation = problem("Подтвердите, что ознакомились с последствиями изменения")

// A critical request never occupies the plan or result review slot.
func (w work) requestCritical(c Command, out *actionResult) (string, error) {
	change := strings.TrimSpace(c.Change)
	if c.Task == "" || c.Plan <= 0 || c.Part == "" || c.ID != 0 || change == "" || c.Body == "" ||
		len([]rune(change)) > 4000 || len([]rune(c.Body)) > 4000 {
		return "", problem("Укажите часть, изменение и последствия до 4000 символов каждое")
	}
	q := dbgen.New(w.Tx)
	base, err := q.CriticalGetRequestBaseline(w.Context, dbgen.CriticalGetRequestBaselineParams{
		TaskID:  c.Task,
		PlanRev: int32(c.Plan),
		Part:    c.Part,
	})
	if err != nil {
		return "", err
	}
	criterion, title, ref := base.Meaning, base.Title, base.ArtifactRef
	subject := "Изменение " + c.Part + " · " + title
	if len([]rune(subject)) > 160 {
		subject = string([]rune(subject)[:157]) + "..."
	}
	task, id, err := w.receiveID(Command{Task: c.Task, Title: subject, Sender: "Vernier", Body: c.Body}, "local", "")
	if err != nil {
		return "", err
	}
	page, err := json.Marshal([]any{id, task, c.Plan, ref, c.Part, criterion, change, c.Body})
	if err != nil {
		return "", err
	}
	out.Letter = id
	return task, q.CriticalInsertRequest(w.Context, dbgen.CriticalInsertRequestParams{
		LetterID:   id,
		TaskID:     task,
		PlanRev:    int32(c.Plan),
		Part:       c.Part,
		Baseline:   criterion,
		ChangeText: change,
		PageSha256: fmt.Sprintf("%x", sha256.Sum256(page)),
	})
}

func (w work) decideCritical(c Command) error {
	if c.Task == "" || c.Part == "" || c.Plan <= 0 || c.ID <= 0 || (c.Verdict != "approve" && c.Verdict != "return") || c.Publish || len(c.Decisions) > 0 {
		return problem("Выберите решение для одной части")
	}
	if !c.ConfirmL3 {
		return missingConfirmation
	}
	if c.Verdict == "return" && c.Body == "" {
		return problem("Укажите, что доработать")
	}
	_, err := dbgen.New(w.Tx).CriticalInsertDecisionFromGate(w.Context, dbgen.CriticalInsertDecisionFromGateParams{
		Verdict:    c.Verdict,
		Reason:     c.Body,
		LetterID:   c.ID,
		TaskID:     c.Task,
		PlanRev:    int32(c.Plan),
		Part:       c.Part,
		PageSha256: c.PageSHA256,
	})
	return err
}

// Recheck on submit even for runs opened before the change was raised.
func (w work) checkCritical(task, part string) error {
	if task == "" || part == "" {
		return problem("Укажите задачу и часть")
	}
	status, err := dbgen.New(w.Tx).CriticalGetGateStatus(w.Context, dbgen.CriticalGetGateStatusParams{
		TaskID: task,
		Part:   part,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if status != "approved" {
		return problem("Сначала согласуйте критическое изменение для " + part)
	}
	return nil
}
