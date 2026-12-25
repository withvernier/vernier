package deskcmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"vernier/internal/agentcli/deskclient"
)

var validAttentionStatuses = map[string]bool{
	"pending":          true,
	"claimed":          true,
	"routing":          true,
	"waiting_worker":   true,
	"waiting_approval": true,
	"deferred":         true,
	"replied":          true,
	"completed":        true,
	"escalated":        true,
	"superseded":       true,
}

var validAttentionOutcomes = map[string]bool{
	"answered":            true,
	"incorporated":        true,
	"needs_clarification": true,
	"requires_replan":     true,
	"blocked":             true,
}

type AttentionListOptions struct {
	TaskArg string
	Task    string
	RunID   int64
	Status  string
}

type AttentionResolveOptions struct {
	TaskArg     string
	Task        string
	AttentionID int64
	RunID       int64
	Outcome     string
	OutcomeRef  string
	Body        string
	Reason      string
}

type attentionResolvePayload struct {
	RunID      int64  `json:"run_id"`
	Outcome    string `json:"outcome"`
	OutcomeRef string `json:"outcome_ref,omitempty"`
	Body       string `json:"body,omitempty"`
	Reason     string `json:"reason,omitempty"`
}

func resolveAttentionTaskKey(taskArg, taskFlag string) (string, error) {
	arg := strings.ToUpper(strings.TrimSpace(taskArg))
	flag := strings.ToUpper(strings.TrimSpace(taskFlag))
	if arg != "" && flag != "" && arg != flag {
		return "", fmt.Errorf("конфликтующие ключи задачи: %q и %q", arg, flag)
	}
	task := arg
	if task == "" {
		task = flag
	}
	if task == "" || !deskclient.TaskKey.MatchString(task) {
		return "", fmt.Errorf("укажите корректный ключ задачи VRN-N (получено %q)", task)
	}
	return task, nil
}

func RunAttentionList(c deskclient.Client, ctx context.Context, opts AttentionListOptions) (object, error) {
	task, err := resolveAttentionTaskKey(opts.TaskArg, opts.Task)
	if err != nil {
		return nil, err
	}
	if opts.RunID < 0 {
		return nil, errors.New("значение -run не может быть отрицательным")
	}
	status := strings.ToLower(strings.TrimSpace(opts.Status))
	if status != "" && !validAttentionStatuses[status] {
		return nil, fmt.Errorf("некорректный статус -status %q (допустимы: pending, claimed, routing, waiting_worker, waiting_approval, deferred, replied, completed, escalated, superseded)", status)
	}
	q := url.Values{}
	if opts.RunID > 0 {
		q.Set("run_id", strconv.FormatInt(opts.RunID, 10))
	}
	if status != "" {
		q.Set("status", status)
	}
	path := fmt.Sprintf("/api/tasks/%s/attention", url.PathEscape(task))
	if enc := q.Encode(); enc != "" {
		path += "?" + enc
	}
	var out object
	if err := c.RequestWithProblem(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func RunAttentionResolve(c deskclient.Client, ctx context.Context, opts AttentionResolveOptions, in io.Reader) (object, error) {
	task, payload, err := buildAttentionResolveRequest(opts, in)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	path := fmt.Sprintf("/api/tasks/%s/attention/%d/resolve", url.PathEscape(task), opts.AttentionID)
	var out object
	if err := c.RequestWithProblem(ctx, http.MethodPost, path, raw, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func buildAttentionResolveRequest(opts AttentionResolveOptions, in io.Reader) (string, attentionResolvePayload, error) {
	task, err := resolveAttentionTaskKey(opts.TaskArg, opts.Task)
	if err != nil {
		return "", attentionResolvePayload{}, err
	}
	if opts.AttentionID <= 0 {
		return "", attentionResolvePayload{}, errors.New("укажите положительный идентификатор обязательства -id")
	}
	if opts.RunID <= 0 {
		return "", attentionResolvePayload{}, errors.New("укажите положительный идентификатор активного запуска -run")
	}
	outcome := strings.ToLower(strings.TrimSpace(opts.Outcome))
	if !validAttentionOutcomes[outcome] {
		return "", attentionResolvePayload{}, errors.New("укажите допустимый исход -outcome (answered, incorporated, needs_clarification, requires_replan, blocked)")
	}
	if in == nil {
		in = strings.NewReader("")
	}
	body, err := deskclient.ReadBodyFlag(opts.Body, "", in)
	if err != nil {
		return "", attentionResolvePayload{}, err
	}
	ref := strings.TrimSpace(opts.OutcomeRef)
	reason := strings.TrimSpace(opts.Reason)
	switch outcome {
	case "answered", "incorporated":
		if ref == "" && body == "" {
			return "", attentionResolvePayload{}, fmt.Errorf("для исхода %s укажите проверяемую ссылку -ref или текст ответа -body", outcome)
		}
	case "needs_clarification", "requires_replan":
		if ref == "" && reason == "" && body == "" {
			return "", attentionResolvePayload{}, fmt.Errorf("для исхода %s укажите -ref, -reason или -body", outcome)
		}
	case "blocked":
		if reason == "" && body == "" {
			return "", attentionResolvePayload{}, errors.New("для исхода blocked укажите причину -reason или пояснение -body")
		}
	}
	return task, attentionResolvePayload{
		RunID:      opts.RunID,
		Outcome:    outcome,
		OutcomeRef: ref,
		Body:       body,
		Reason:     reason,
	}, nil
}
