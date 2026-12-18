package agentcli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

var validCLIFricCategories = map[string]bool{
	"skill_unclear":       true,
	"cli_ergonomics":      true,
	"hook_false_positive": true,
	"path_conflict":       true,
	"missing_context":     true,
	"slow_tests":          true,
	"env_tooling":         true,
	"spec_ambiguity":      true,
	"none":                true,
}

var validCLIFricSeverities = map[string]bool{
	"low":  true,
	"med":  true,
	"high": true,
}

func init() {
	passthroughCommandHelp["friction"] = `Использование:
  vrn agent friction [VRN-N] -category <CAT> [-severity low|med|high] -summary <TEXT> [-suggestion <TEXT>] [-cmd <CMD>] [-part R1] [-run ID] [-profile NAME]
  vrn agent friction list [-status open|triaged|resolved|wontfix] [-category CAT] [-severity low|med|high] [-task VRN-N] [-limit 20]

Отправить безоценочный отчёт о трении в работе harness/CLI/скилла или просмотреть открытые отчёты.

Категории (-category):
  skill_unclear, cli_ergonomics, hook_false_positive, path_conflict,
  missing_context, slow_tests, env_tooling, spec_ambiguity, none

Правило честности: не выдумывайте проблемы. Если всё прошло гладко, используйте -category none.`

	if !slices.Contains(publicAgentCommands, "friction") {
		publicAgentCommands = append(publicAgentCommands, "friction")
	}
}

func (c client) frictionCommand(ctx context.Context, args []string) (object, error) {
	if len(args) == 0 {
		return nil, errors.New("укажите параметры friction: vrn agent friction [VRN-N] -category <CAT> [-severity low|med|high] -summary <TEXT> или vrn agent friction list")
	}
	if strings.EqualFold(strings.TrimSpace(args[0]), "list") {
		return c.frictionListCommand(ctx, args[1:])
	}
	return c.frictionSubmitCommand(ctx, args)
}

func (c client) frictionSubmitCommand(ctx context.Context, args []string) (object, error) {
	req, err := parseFrictionSubmitArgs(args)
	if err != nil {
		return nil, err
	}
	payload, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	var out object
	if err := c.requestWithProblem(ctx, http.MethodPost, "/api/agent/friction", payload, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c client) frictionListCommand(ctx context.Context, args []string) (object, error) {
	q, err := parseFrictionListArgs(args)
	if err != nil {
		return nil, err
	}
	path := "/api/agent/friction"
	if enc := q.Encode(); enc != "" {
		path += "?" + enc
	}
	var out object
	if err := c.requestWithProblem(ctx, http.MethodGet, path, nil, &out); err != nil {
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

func parseFrictionSubmitArgs(args []string) (frictionSubmitPayload, error) {
	f := flags("friction")
	taskFlag := f.String("task", "", "")
	partFlag := f.String("part", "", "")
	runFlag := f.Int64("run", 0, "")
	profileFlag := f.String("profile", "", "")
	skillFlag := f.String("skill-sha", "", "")
	catFlag := f.String("category", "", "")
	sevFlag := f.String("severity", "", "")
	sumFlag := f.String("summary", "", "")
	sugFlag := f.String("suggestion", "", "")
	cmdFlag := f.String("cmd", "", "")

	valueFlags := map[string]bool{
		"-task": true, "-part": true, "-run": true, "-profile": true, "-skill-sha": true,
		"-category": true, "-severity": true, "-summary": true, "-suggestion": true, "-cmd": true,
	}
	pos, err := parseInterspersedValueFlags(f, normalizeLegacySubFlags(args), valueFlags)
	if err != nil {
		return frictionSubmitPayload{}, err
	}
	if len(pos) > 1 {
		return frictionSubmitPayload{}, errors.New("использование: vrn agent friction [VRN-N] -category <CAT> [-severity low|med|high] -summary <TEXT>")
	}
	task := strings.TrimSpace(*taskFlag)
	if len(pos) == 1 {
		if !taskKey.MatchString(pos[0]) {
			return frictionSubmitPayload{}, fmt.Errorf("некорректный ключ задачи %q (ожидается VRN-N)", pos[0])
		}
		if task == "" {
			task = pos[0]
		}
	}
	cat := strings.ToLower(strings.TrimSpace(*catFlag))
	if !validCLIFricCategories[cat] {
		return frictionSubmitPayload{}, errors.New("укажите допустимую категорию -category (skill_unclear, cli_ergonomics, hook_false_positive, path_conflict, missing_context, slow_tests, env_tooling, spec_ambiguity, none)")
	}
	sev := strings.ToLower(strings.TrimSpace(*sevFlag))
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
	if *runFlag < 0 {
		return frictionSubmitPayload{}, errors.New("значение -run не может быть отрицательным")
	}
	summary := strings.TrimSpace(*sumFlag)
	if summary == "" && cat != "none" {
		return frictionSubmitPayload{}, errors.New("укажите описание трения -summary <TEXT> (или используйте -category none)")
	}
	return frictionSubmitPayload{
		TaskKey:       strings.ToUpper(task),
		PartKey:       strings.ToUpper(strings.TrimSpace(*partFlag)),
		RunID:         *runFlag,
		RunnerProfile: strings.TrimSpace(*profileFlag),
		SkillSHA:      strings.TrimSpace(*skillFlag),
		Category:      cat,
		Severity:      sev,
		Summary:       summary,
		Suggestion:    strings.TrimSpace(*sugFlag),
		CommandHint:   strings.TrimSpace(*cmdFlag),
	}, nil
}

func parseFrictionListArgs(args []string) (url.Values, error) {
	f := flags("friction list")
	statusFlag := f.String("status", "", "")
	catFlag := f.String("category", "", "")
	sevFlag := f.String("severity", "", "")
	taskFlag := f.String("task", "", "")
	limitFlag := f.Int("limit", 20, "")
	valueFlags := map[string]bool{
		"-status": true, "-category": true, "-severity": true, "-task": true, "-limit": true,
	}
	pos, err := parseInterspersedValueFlags(f, normalizeLegacySubFlags(args), valueFlags)
	if err != nil {
		return nil, err
	}
	if len(pos) > 0 {
		return nil, errors.New("использование: vrn agent friction list [-status S] [-category CAT] [-severity low|med|high] [-task VRN-N] [-limit 20]")
	}
	if *limitFlag <= 0 || *limitFlag > 200 {
		return nil, errors.New("значение -limit должно быть в диапазоне 1..200")
	}
	q := url.Values{}
	q.Set("limit", strconv.Itoa(*limitFlag))
	if s := strings.TrimSpace(*statusFlag); s != "" {
		q.Set("status", s)
	}
	if s := strings.TrimSpace(*catFlag); s != "" {
		q.Set("category", s)
	}
	if s := strings.TrimSpace(*sevFlag); s != "" {
		q.Set("severity", s)
	}
	if s := strings.TrimSpace(*taskFlag); s != "" {
		q.Set("task", s)
	}
	return q, nil
}

func parseInterspersedValueFlags(f interface{ Parse([]string) error }, norm []string, valueFlags map[string]bool) ([]string, error) {
	var pos []string
	for i := 0; i < len(norm); i++ {
		arg := norm[i]
		if valueFlags[arg] {
			if i+1 >= len(norm) {
				return nil, fmt.Errorf("флаг %s требует значение", arg)
			}
			if err := f.Parse(norm[i : i+2]); err != nil {
				return nil, err
			}
			i++
			continue
		}
		if eqIdx := strings.IndexByte(arg, '='); eqIdx > 0 && valueFlags[arg[:eqIdx]] {
			if err := f.Parse([]string{arg}); err != nil {
				return nil, err
			}
			continue
		}
		if strings.HasPrefix(arg, "-") {
			return nil, fmt.Errorf("неизвестный флаг %s", arg)
		}
		pos = append(pos, arg)
	}
	return pos, nil
}
