package transaction

import (
	_ "embed"
	"errors"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
)

func (w Work) ask(c Command, out *Result) (string, error) {
	if c.Task == "" || c.ID != 0 || len(c.Options) < 2 || len(c.Options) > 8 {
		return "", problem("Для вопроса нужны задача и от двух до восьми вариантов")
	}
	seen := map[string]bool{}
	for i, value := range c.Options {
		value = strings.TrimSpace(value)
		key := strings.ToLower(value)
		if key == "" || seen[key] || len([]rune(value)) > 120 || strings.ContainsAny(value, "\r\n") {
			return "", problem("Укажите разные варианты длиной до 120 символов")
		}
		seen[key] = true
		c.Options[i] = value
	}
	c.RecommendedOption = strings.TrimSpace(c.RecommendedOption)
	c.RecommendReason = strings.TrimSpace(c.RecommendReason)
	if c.RecommendReason != "" && c.RecommendedOption == "" {
		return "", problem("Укажите рекомендуемый вариант вместе с причиной рекомендации")
	}
	if c.RecommendedOption != "" && !slices.Contains(c.Options, c.RecommendedOption) {
		return "", problem("Рекомендуемый вариант должен точно совпадать с одним из вариантов вопроса")
	}
	if c.RecommendReason != "" && (len([]rune(c.RecommendReason)) > 240 || strings.ContainsAny(c.RecommendReason, "\r\n")) {
		return "", problem("Причина рекомендации должна быть одной строкой до 240 символов")
	}
	secretInputs := append([]string{c.Title, c.Body, c.RecommendedOption, c.RecommendReason}, c.Options...)
	if err := CheckNoSecrets(w.Context, secretInputs...); err != nil {
		return "", err
	}
	type impactKey struct{ task, option string }
	seenImpact := map[impactKey]bool{}
	impacts := make([]QuestionImpact, 0, len(c.Impacts))
	for _, imp := range c.Impacts {
		imp.Task = strings.TrimSpace(imp.Task)
		imp.Option = strings.TrimSpace(imp.Option)
		imp.Reason = strings.TrimSpace(imp.Reason)
		if imp.Task == "" {
			return "", problem("Для связи ожидания укажите рабочую задачу")
		}
		if len([]rune(imp.Reason)) > 240 || strings.ContainsAny(imp.Reason, "\r\n") {
			return "", problem("Причина ожидания должна быть одной строкой до 240 символов")
		}
		if err := CheckNoSecrets(w.Context, imp.Reason); err != nil {
			return "", err
		}
		if imp.Option != "" && !slices.Contains(c.Options, imp.Option) {
			return "", problem("Вариант в связи ожидания должен совпадать с одним из вариантов вопроса")
		}
		k := impactKey{imp.Task, imp.Option}
		if seenImpact[k] {
			return "", problem("Повторяющаяся связь ожидания для задачи и варианта")
		}
		seenImpact[k] = true
		kind, err := dbgen.New(w.Tx).QuestionGetTaskKind(w.Context, imp.Task)
		if errors.Is(err, pgx.ErrNoRows) {
			return "", problem("Для связи ожидания укажите существующую рабочую задачу")
		}
		if err != nil {
			return "", err
		}
		if kind != "work" {
			return "", problem("Связь ожидания допускается только для рабочей задачи")
		}
		impacts = append(impacts, imp)
	}
	if c.Sender == "" {
		c.Sender = "Vernier"
	}
	task, id, err := w.ReceiveID(c, "local", "")
	if err != nil {
		return "", err
	}
	out.Letter = id
	q := dbgen.New(w.Tx)
	if err := q.QuestionInsert(w.Context, dbgen.QuestionInsertParams{
		LetterID:          id,
		TaskID:            task,
		Options:           c.Options,
		RecommendedOption: c.RecommendedOption,
		RecommendReason:   c.RecommendReason,
	}); err != nil {
		return "", err
	}
	for _, imp := range impacts {
		if err := q.QuestionInsertImpact(w.Context, dbgen.QuestionInsertImpactParams{
			LetterID:    id,
			Column2:     imp.Task,
			OptionValue: imp.Option,
			Reason:      imp.Reason,
		}); err != nil {
			return "", err
		}
	}
	return task, nil
}

func (w Work) answer(c Command) (string, error) {
	answeredBy := "operator"
	p := deskkit.PrincipalFromContext(w.Context)
	if actorID := strings.TrimSpace(p.ActorID); actorID != "" {
		answeredBy = actorID
	} else if strings.TrimSpace(c.Sender) == AutonomyActorCoordinator {
		answeredBy = AutonomyActorCoordinator
	}
	q := dbgen.New(w.Tx)
	answerText := strings.TrimSpace(c.Answer)
	taskID, err := q.QuestionAnswer(w.Context, dbgen.QuestionAnswerParams{
		Answer:     answerText,
		AnsweredBy: answeredBy,
		LetterID:   c.ID,
	})
	if errors.Is(err, pgx.ErrNoRows) && p.ID == "operator:telegram" && answerText != "" {
		if secErr := CheckNoSecrets(w.Context, answerText); secErr != nil {
			return "", secErr
		}
		if len([]rune(answerText)) > 500 {
			return "", problem("Свободный ответ на вопрос не должен превышать 500 символов")
		}
		return q.QuestionAnswerFreeText(w.Context, dbgen.QuestionAnswerFreeTextParams{
			Answer:     answerText,
			AnsweredBy: answeredBy,
			LetterID:   c.ID,
		})
	}
	return taskID, err
}
