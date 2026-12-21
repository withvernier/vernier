package deskclient

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"unicode/utf8"

	"vernier/internal/openspec"
)

func ReadEvidence(source string, in io.Reader) ([]openspec.ScenarioEvidence, error) {
	const maxEvidence = 64 << 10
	var raw []byte
	var err error
	if source == "-" {
		raw, err = io.ReadAll(io.LimitReader(in, maxEvidence+1))
	} else {
		info, statErr := os.Lstat(source)
		if statErr != nil || !info.Mode().IsRegular() {
			return nil, errors.New("для -evidence нужен обычный JSON-файл или - для stdin")
		}
		f, openErr := os.Open(source)
		if openErr != nil {
			return nil, openErr
		}
		defer f.Close()
		raw, err = io.ReadAll(io.LimitReader(f, maxEvidence+1))
	}
	if err != nil || len(raw) == 0 || len(raw) > maxEvidence || !utf8.Valid(raw) || strings.ContainsRune(string(raw), 0) {
		return nil, errors.New("ожидается непустой JSON UTF-8 доказательств до 64 КиБ")
	}

	var items []openspec.ScenarioEvidence
	trimmed := strings.TrimSpace(string(raw))
	if strings.HasPrefix(trimmed, "[") {
		if err := json.Unmarshal([]byte(trimmed), &items); err != nil {
			return nil, fmt.Errorf("некорректный JSON доказательств: %w", err)
		}
	} else {
		var wrapper struct {
			Evidence []openspec.ScenarioEvidence `json:"evidence"`
		}
		if err := json.Unmarshal([]byte(trimmed), &wrapper); err != nil {
			return nil, fmt.Errorf("некорректный JSON доказательств: %w", err)
		}
		items = wrapper.Evidence
	}
	if len(items) == 0 {
		return nil, errors.New("укажите хотя бы одно доказательство сценария в -evidence")
	}
	seen := make(map[string]bool, len(items))
	for i := range items {
		ev := &items[i]
		ev.Scenario = strings.TrimSpace(ev.Scenario)
		ev.Capability = strings.TrimSpace(ev.Capability)
		ev.Requirement = strings.TrimSpace(ev.Requirement)
		ev.RequirementVersion = strings.TrimSpace(ev.RequirementVersion)
		ev.C4Test = strings.TrimSpace(ev.C4Test)
		ev.Test = strings.TrimSpace(ev.Test)
		ev.Status = strings.TrimSpace(ev.Status)
		ev.SHA = strings.TrimSpace(ev.SHA)
		ev.TreeSHA = strings.TrimSpace(ev.TreeSHA)
		ev.Report = strings.TrimSpace(ev.Report)
		if ev.Scenario == "" {
			return nil, errors.New("у каждого доказательства должно быть указано имя сценария")
		}
		if seen[ev.Scenario] {
			return nil, fmt.Errorf("повтор доказательства сценария %q", ev.Scenario)
		}
		if !openspec.ValidEvidenceStatus(ev.Status) {
			return nil, fmt.Errorf("сценарий %q: допустимы статусы passed, failed, skipped или missing", ev.Scenario)
		}
		if ev.Status == openspec.EvidencePassed && ev.Test == "" {
			return nil, fmt.Errorf("сценарий %q: для статуса passed укажите фактически выполненный тест", ev.Scenario)
		}
		if ev.TreeSHA != "" && !FullSHAPattern.MatchString(ev.TreeSHA) {
			return nil, fmt.Errorf("сценарий %q: некорректный формат tree_sha %q", ev.Scenario, ev.TreeSHA)
		}
		seen[ev.Scenario] = true
	}
	return items, nil
}

func nonEmptyRawJSON(raw json.RawMessage) json.RawMessage {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	return trimmed
}

func AttachReviewEvidence(out Object, r Review, planRows []Row) {
	if r.Key != "" && strings.HasPrefix(r.Key, "R") {
		if n, err := strconv.Atoi(r.Key[1:]); err == nil && n >= 1 && n <= len(planRows) {
			if checks := planRows[n-1].RequiredChecks; len(checks) > 0 {
				out["required_checks"] = checks
			}
		}
	}
	if sheet := nonEmptyRawJSON(r.FactSheet); sheet != nil {
		out["fact_sheet"] = sheet
	}
	if len(r.Evidence) == 0 {
		return
	}
	summary := openspec.SummarizeEvidence(r.Evidence)
	out["evidence"] = r.Evidence
	out["evidence_summary"] = Object{
		"label":            summary.Label(),
		"ready":            summary.Ready,
		"required_total":   summary.RequiredTotal,
		"required_passed":  summary.RequiredPassed,
		"required_failed":  summary.RequiredFailed,
		"required_skipped": summary.RequiredSkipped,
		"required_missing": summary.RequiredMissing,
		"optional_total":   summary.OptionalTotal,
		"optional_passed":  summary.OptionalPassed,
		"optional_failed":  summary.OptionalFailed,
		"optional_skipped": summary.OptionalSkipped,
		"optional_missing": summary.OptionalMissing,
	}
	scenarios := make([]Object, 0, len(r.Evidence))
	for _, ev := range r.Evidence {
		foundation := Object{
			"test":                ev.Test,
			"requirement_version": ev.RequirementVersion,
			"sha":                 ev.SHA,
			"report":              ev.Report,
		}
		if ev.TreeSHA != "" {
			foundation["tree_sha"] = ev.TreeSHA
		}
		entry := Object{
			"scenario":     ev.Scenario,
			"required":     ev.Required,
			"status":       ev.Status,
			"status_label": openspec.EvidenceStatusLabel(ev.Status),
			"c4_test":      ev.C4Test,
			"foundation":   foundation,
		}
		if ev.Capability != "" {
			entry["capability"] = ev.Capability
		}
		if ev.Requirement != "" {
			entry["requirement"] = ev.Requirement
		}
		scenarios = append(scenarios, entry)
	}
	out["scenarios"] = scenarios
}
