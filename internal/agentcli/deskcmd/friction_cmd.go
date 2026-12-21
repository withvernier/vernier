package deskcmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"vernier/internal/agentcli/deskclient"
)

// FrictionCategorySpecTestConflict marks a blameless conflict between OpenSpec, tests, and task requirements (ADR-0033).
const FrictionCategorySpecTestConflict = "spec_test_conflict"

var validCLIFricCategories = map[string]bool{
	"skill_unclear":                  true,
	"cli_ergonomics":                 true,
	"hook_false_positive":            true,
	"path_conflict":                  true,
	"missing_context":                true,
	"slow_tests":                     true,
	"env_tooling":                    true,
	"spec_ambiguity":                 true,
	FrictionCategorySpecTestConflict: true,
	"none":                           true,
}

var validCLIFricSeverities = map[string]bool{
	"low":  true,
	"med":  true,
	"high": true,
}

type FrictionSubmitOptions struct {
	TaskArg    string
	Task       string
	Part       string
	RunID      int64
	Profile    string
	SkillSHA   string
	// Category must be one of the supported blameless friction categories,
	// including spec_test_conflict (ADR-0033) or none.
	Category   string
	Severity   string
	Summary    string
	Suggestion string
	Cmd        string
}

type FrictionListOptions struct {
	Status   string
	Category string
	Severity string
	Task     string
	Limit    int
}

func RunFrictionSubmit(c deskclient.Client, ctx context.Context, opts FrictionSubmitOptions) (object, error) {
	req, err := buildFrictionSubmitPayload(opts)
	if err != nil {
		return nil, err
	}
	payload, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	var out object
	if err := c.RequestWithProblem(ctx, http.MethodPost, "/api/agent/friction", payload, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func RunFrictionList(c deskclient.Client, ctx context.Context, opts FrictionListOptions) (object, error) {
	limit := opts.Limit
	if limit <= 0 || limit > 200 {
		return nil, errors.New("значение -limit должно быть в диапазоне 1..200")
	}
	q := url.Values{}
	q.Set("limit", strconv.Itoa(limit))
	if s := strings.TrimSpace(opts.Status); s != "" {
		q.Set("status", s)
	}
	if s := strings.TrimSpace(opts.Category); s != "" {
		q.Set("category", s)
	}
	if s := strings.TrimSpace(opts.Severity); s != "" {
		q.Set("severity", s)
	}
	if s := strings.TrimSpace(opts.Task); s != "" {
		q.Set("task", s)
	}
	path := "/api/agent/friction"
	if enc := q.Encode(); enc != "" {
		path += "?" + enc
	}
	var out object
	if err := c.RequestWithProblem(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

type frictionSubmitPayload struct {
	TaskKey       string `json:"task_key,omitempty"`
	PartKey       string `json:"part_key,omitempty"`
	RunID         int64  `json:"run_id,omitempty"`
	RunnerProfile string `json:"runner_profile,omitempty"`
	SkillSHA      string `json:"skill_sha,omitempty"`
	Category      string `json:"category"`
	Severity      string `json:"severity,omitempty"`
	Summary       string `json:"summary,omitempty"`
	Suggestion    string `json:"suggestion,omitempty"`
	CommandHint   string `json:"command_hint,omitempty"`
}

func buildFrictionSubmitPayload(opts FrictionSubmitOptions) (frictionSubmitPayload, error) {
	task := strings.TrimSpace(opts.Task)
	if arg := strings.TrimSpace(opts.TaskArg); arg != "" {
		if !deskclient.TaskKey.MatchString(arg) {
			return frictionSubmitPayload{}, fmt.Errorf("некорректный ключ задачи %q (ожидается VRN-N)", arg)
		}
		if task == "" {
			task = arg
		}
	}
	cat := strings.ToLower(strings.TrimSpace(opts.Category))
	if !validCLIFricCategories[cat] {
		return frictionSubmitPayload{}, errors.New("укажите допустимую категорию -category (skill_unclear, cli_ergonomics, hook_false_positive, path_conflict, missing_context, slow_tests, env_tooling, spec_ambiguity, spec_test_conflict, none)")
	}
	sev := strings.ToLower(strings.TrimSpace(opts.Severity))
	if sev == "" {
		if cat == "none" {
			sev = "low"
		} else {
			sev = "med"
		}
	}
	if !validCLIFricSeverities[sev] {
		return frictionSubmitPayload{}, errors.New("значение -severity должно быть low, med или high")
	}
	if opts.RunID < 0 {
		return frictionSubmitPayload{}, errors.New("значение -run не может быть отрицательным")
	}
	summary := strings.TrimSpace(opts.Summary)
	if summary == "" && cat != "none" {
		return frictionSubmitPayload{}, errors.New("укажите описание трения -summary <TEXT> (или используйте -category none)")
	}
	return frictionSubmitPayload{
		TaskKey:       strings.ToUpper(task),
		PartKey:       strings.ToUpper(strings.TrimSpace(opts.Part)),
		RunID:         opts.RunID,
		RunnerProfile: strings.TrimSpace(opts.Profile),
		SkillSHA:      strings.TrimSpace(opts.SkillSHA),
		Category:      cat,
		Severity:      sev,
		Summary:       summary,
		Suggestion:    strings.TrimSpace(opts.Suggestion),
		CommandHint:   strings.TrimSpace(opts.Cmd),
	}, nil
}
