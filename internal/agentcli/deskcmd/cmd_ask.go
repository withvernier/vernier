package deskcmd

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
	"vernier/internal/agentcli/deskclient"
)

const AskReasonSpecTestConflict = "spec_test_conflict"

var validAskReasons = map[string]bool{
	AskReasonSpecTestConflict: true,
}

type AskCmd struct {
	Task            string   `arg:"" help:"Ключ задачи VRN-N."`
	Rev             int64    `help:"Ревизия состояния vrn-desk."`
	Part            string   `help:"Ключ части плана (например R1)."`
	Title           string   `help:"Заголовок вопроса."`
	Body            string   `help:"Текст вопроса или '-' для чтения из stdin."`
	Reason          string   `name:"reason" help:"Причина эскалации (поддерживается: spec_test_conflict — конфликт между OpenSpec, тестом и задачей; ADR-0033)."`
	Option          []string `name:"option" sep:"none" help:"Вариант ответа (повторяемый флаг)."`
	Recommend       string   `name:"recommend" help:"Рекомендуемый вариант ответа (должен точно совпадать с одним из -option)."`
	RecommendReason string   `name:"recommend-reason" help:"Причина рекомендации (одна строка до 240 символов)."`
	Affects         []string `name:"affects" sep:"none" help:"Влияние на задачу (VRN-M[=OPTION][:REASON])."`
}

// NormalizeAskReason validates and normalizes the optional -reason flag for ask.
func NormalizeAskReason(raw string) (string, error) {
	reason := strings.ToLower(strings.TrimSpace(raw))
	if reason == "" {
		return "", nil
	}
	if !validAskReasons[reason] {
		return "", fmt.Errorf("недопустимая причина -reason %q (поддерживается: %s)", strings.TrimSpace(raw), AskReasonSpecTestConflict)
	}
	return reason, nil
}

func formatAskBodyWithReason(body, reason string) string {
	if reason == "" {
		return body
	}
	tag := "[" + reason + "]"
	trimmed := strings.TrimSpace(body)
	if strings.HasPrefix(trimmed, tag) {
		return trimmed
	}
	if trimmed == "" {
		return tag
	}
	return tag + "\n\n" + trimmed
}

func (c *AskCmd) Run(r *Context) error {
	if err := deskclient.ValidateTaskRevFlags("ask", c.Task, c.Rev); err != nil {
		return err
	}
	reason, err := NormalizeAskReason(c.Reason)
	if err != nil {
		return err
	}
	options, affects, err := parseAskFlags(c.Option, c.Affects)
	if err != nil {
		return err
	}
	s, t, err := r.ReadTask(c.Task)
	if err != nil {
		return err
	}
	if err := deskclient.CheckTaskRev(s, t, c.Rev); err != nil {
		return err
	}
	title, body, err := deskclient.ReadTitleBody("ask", c.Title, c.Body, r.In)
	if err != nil {
		return err
	}
	if len(options) < 2 || len(options) > 8 {
		return errors.New("укажите разные варианты -option")
	}
	recommend := strings.TrimSpace(c.Recommend)
	recommendReason := strings.TrimSpace(c.RecommendReason)
	if recommendReason != "" && recommend == "" {
		return errors.New("укажите -recommend вместе с -recommend-reason")
	}
	if recommend != "" && !slices.Contains(options, recommend) {
		return errors.New("рекомендуемый вариант -recommend должен точно совпадать с одним из -option")
	}
	if recommendReason != "" && (utf8.RuneCountInString(recommendReason) > 240 || strings.ContainsAny(recommendReason, "\r\n")) {
		return errors.New("причина рекомендации -recommend-reason должна быть одной строкой до 240 символов")
	}
	msg := object{
		"action":  "ask",
		"rev":     c.Rev,
		"task":    t.ID,
		"title":   title,
		"body":    formatAskBodyWithReason(body, reason),
		"options": options,
	}
	if recommend != "" {
		msg["recommended_option"] = recommend
	}
	if recommendReason != "" {
		msg["recommend_reason"] = recommendReason
	}
	if c.Part != "" {
		if !deskclient.PartKey.MatchString(c.Part) || t.Plan < 1 || !slices.ContainsFunc(t.Parts, func(p part) bool { return p.Key == c.Part }) {
			return errors.New("укажите существующую часть текущего плана в виде R1")
		}
		msg["part"] = c.Part
	}
	impacts, err := deskclient.ResolveAffects(s, affects, options)
	if err != nil {
		return err
	}
	if len(impacts) > 0 {
		msg["impacts"] = impacts
	}
	return postWriteAction(r, "ask", deskclient.EffectiveWriteRev(s, c.Rev), t, "", "", msg)
}

func parseAskFlags(rawOptions, rawAffects []string) ([]string, []affectSpec, error) {
	options := make([]string, 0, len(rawOptions))
	for _, raw := range rawOptions {
		v := strings.TrimSpace(raw)
		if v == "" || utf8.RuneCountInString(v) > 120 || strings.ContainsAny(v, "\r\n") || slices.ContainsFunc(options, func(item string) bool { return strings.EqualFold(item, v) }) {
			return nil, nil, errors.New("пустой или повторный вариант")
		}
		options = append(options, v)
	}
	affects := make([]affectSpec, 0, len(rawAffects))
	for _, raw := range rawAffects {
		spec, err := deskclient.ParseAffectsFlag(raw)
		if err != nil {
			return nil, nil, err
		}
		affects = append(affects, spec)
	}
	return options, affects, nil
}
