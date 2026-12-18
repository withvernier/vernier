package openspec

import (
	"crypto/sha256"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

var evidenceSHAPattern = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)

const (
	EvidencePassed  = "passed"
	EvidenceFailed  = "failed"
	EvidenceSkipped = "skipped"
	EvidenceMissing = "missing"
)

// ScenarioSpec describes a scenario extracted from a pinned OpenSpec bundle
// along with its requirement fingerprint and separate declarative C4 test links.
type ScenarioSpec struct {
	Capability         string   `json:"capability"`
	Requirement        string   `json:"requirement"`
	Scenario           string   `json:"scenario"`
	RequirementVersion string   `json:"requirement_version"`
	SpecTests          []string `json:"spec_tests,omitempty"`
	C4Tests            []string `json:"c4_tests,omitempty"`
}

// ScenarioEvidence records immutable execution evidence for one scenario on a submission.
// C4Test is a declarative architecture trace and is kept strictly separate from Test (executed test).
type ScenarioEvidence struct {
	Capability         string `json:"capability,omitempty"`
	Requirement        string `json:"requirement,omitempty"`
	Scenario           string `json:"scenario"`
	Required           bool   `json:"required"`
	RequirementVersion string `json:"requirement_version,omitempty"`
	C4Test             string `json:"c4_test,omitempty"`
	Test               string `json:"test,omitempty"`
	Status             string `json:"status"`
	SHA                string `json:"sha,omitempty"`
	TreeSHA            string `json:"tree_sha,omitempty"`
	Report             string `json:"report,omitempty"`
}

// EvidenceSummary counts readiness strictly from required checks declared in the plan.
type EvidenceSummary struct {
	RequiredTotal   int  `json:"required_total"`
	RequiredPassed  int  `json:"required_passed"`
	RequiredFailed  int  `json:"required_failed"`
	RequiredSkipped int  `json:"required_skipped"`
	RequiredMissing int  `json:"required_missing"`
	OptionalTotal   int  `json:"optional_total"`
	OptionalPassed  int  `json:"optional_passed"`
	OptionalFailed  int  `json:"optional_failed"`
	OptionalSkipped int  `json:"optional_skipped"`
	OptionalMissing int  `json:"optional_missing"`
	Ready           bool `json:"ready"`
}

// Label returns the human-readable required scenario summary ("Проверен N из M").
func (s EvidenceSummary) Label() string {
	return fmt.Sprintf("Проверен %d из %d", s.RequiredPassed, s.RequiredTotal)
}

// ValidEvidenceStatus reports whether status is one of the four allowed scenario verification states.
func ValidEvidenceStatus(status string) bool {
	switch status {
	case EvidencePassed, EvidenceFailed, EvidenceSkipped, EvidenceMissing:
		return true
	default:
		return false
	}
}

// EvidenceStatusLabel returns the Russian display label for a scenario verification status.
func EvidenceStatusLabel(status string) string {
	switch status {
	case EvidencePassed:
		return "Проверен"
	case EvidenceFailed:
		return "Ошибка"
	case EvidenceSkipped:
		return "Пропущен"
	case EvidenceMissing:
		return "Нет данных"
	default:
		return status
	}
}

// Scenarios extracts scenarios, requirement versions (SHA-256), and separate C4 test traces
// from a pinned OpenSpec bundle without treating declarative links as executed evidence.
func (b *Bundle) Scenarios() ([]ScenarioSpec, error) {
	if b == nil {
		return nil, nil
	}
	c4ByCap := map[string][]string{}
	for _, f := range b.Files {
		if f.Path != manifest {
			continue
		}
		var arch Architecture
		if err := decode(f.Body, &arch); err != nil {
			return nil, fmt.Errorf("%s: %w", manifest, err)
		}
		compCaps := make(map[string][]string, len(arch.Components))
		for _, comp := range arch.Components {
			compCaps[comp.ID] = comp.Capabilities
		}
		for _, tr := range arch.Traces {
			testRef := strings.TrimSpace(tr.Test)
			if testRef == "" {
				continue
			}
			for _, capName := range compCaps[tr.Component] {
				if !slices.Contains(c4ByCap[capName], testRef) {
					c4ByCap[capName] = append(c4ByCap[capName], testRef)
				}
			}
		}
	}

	prefix := "openspec/changes/" + b.Change + "/specs/"
	var out []ScenarioSpec
	for _, f := range b.Files {
		if !strings.HasPrefix(f.Path, prefix) || !strings.HasSuffix(f.Path, "/spec.md") {
			continue
		}
		capName := path.Base(path.Dir(f.Path))
		if !slug.MatchString(capName) || f.Path != prefix+capName+"/spec.md" {
			continue
		}
		reqs, err := requirements(f, true, nil)
		if err != nil {
			return nil, err
		}
		versions := requirementVersions(f.Body)
		c4Tests := c4ByCap[capName]
		for _, req := range reqs {
			reqVer := versions[req.Name]
			for _, sc := range req.Scenarios {
				spec := ScenarioSpec{
					Capability:         capName,
					Requirement:        req.Name,
					Scenario:           sc.Name,
					RequirementVersion: reqVer,
				}
				if len(sc.Tests) > 0 {
					spec.SpecTests = append([]string(nil), sc.Tests...)
				}
				if len(c4Tests) > 0 {
					spec.C4Tests = append([]string(nil), c4Tests...)
				}
				out = append(out, spec)
			}
		}
	}
	return out, nil
}

// requirementVersions hashes each "### Requirement: <name>" block in spec.md deterministically.
func requirementVersions(body string) map[string]string {
	normalized := strings.ReplaceAll(body, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	out := map[string]string{}

	var currentName string
	var currentLines []string
	flush := func() {
		if currentName == "" {
			return
		}
		block := strings.TrimSpace(strings.Join(currentLines, "\n"))
		sum := sha256.Sum256([]byte(block))
		out[currentName] = fmt.Sprintf("sha256:%x", sum)
		currentName = ""
		currentLines = nil
	}

	fence := ""
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if fence != "" {
			if currentName != "" {
				currentLines = append(currentLines, line)
			}
			if strings.HasPrefix(trimmed, fence) {
				fence = ""
			}
			continue
		}
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			fence = trimmed[:3]
			if currentName != "" {
				currentLines = append(currentLines, line)
			}
			continue
		}
		switch {
		case strings.HasPrefix(trimmed, "## "):
			flush()
		case strings.HasPrefix(trimmed, "### Requirement:"):
			flush()
			currentName = strings.TrimSpace(strings.TrimPrefix(trimmed, "### Requirement:"))
			currentLines = []string{line}
		default:
			if currentName != "" {
				currentLines = append(currentLines, line)
			}
		}
	}
	flush()
	return out
}

// NormalizeRequiredChecks validates and cleans required scenario check names declared in a plan.
func NormalizeRequiredChecks(checks []string) ([]string, error) {
	if len(checks) > 64 {
		return nil, fmt.Errorf("слишком много обязательных проверок (максимум 64)")
	}
	out := make([]string, 0, len(checks))
	seen := make(map[string]bool, len(checks))
	for _, raw := range checks {
		name := strings.TrimSpace(raw)
		if name == "" || strings.ContainsAny(name, "\r\n\x00") || utf8.RuneCountInString(name) > 200 {
			return nil, fmt.Errorf("некорректное имя обязательной проверки %q", raw)
		}
		if seen[name] {
			return nil, fmt.Errorf("повтор обязательной проверки %q", name)
		}
		seen[name] = true
		out = append(out, name)
	}
	return out, nil
}

type scenarioSpecIndex struct {
	byScenario    map[string]ScenarioSpec
	byCapScenario map[string]ScenarioSpec
}

func newScenarioSpecIndex(specs []ScenarioSpec) scenarioSpecIndex {
	idx := scenarioSpecIndex{
		byScenario:    make(map[string]ScenarioSpec, len(specs)),
		byCapScenario: make(map[string]ScenarioSpec, len(specs)),
	}
	for _, sp := range specs {
		if _, exists := idx.byScenario[sp.Scenario]; !exists {
			idx.byScenario[sp.Scenario] = sp
		}
		idx.byCapScenario[sp.Capability+"/"+sp.Scenario] = sp
	}
	return idx
}

func (idx scenarioSpecIndex) find(scenario, capability string) (ScenarioSpec, bool) {
	if capability != "" {
		if sp, ok := idx.byCapScenario[capability+"/"+scenario]; ok {
			return sp, true
		}
	}
	if sp, ok := idx.byCapScenario[scenario]; ok {
		return sp, true
	}
	sp, ok := idx.byScenario[scenario]
	return sp, ok
}

// NormalizeEvidence validates scenario execution evidence, attaches requirement versions and
// declarative C4 references from specs, enforces code SHA alignment, and reconciles required checks
// strictly against the plan's requiredChecks list.
func NormalizeEvidence(items []ScenarioEvidence, requiredChecks []string, specs []ScenarioSpec, expectedSHA string) ([]ScenarioEvidence, error) {
	reqChecks, err := NormalizeRequiredChecks(requiredChecks)
	if err != nil {
		return nil, err
	}
	if len(items) > 100 {
		return nil, fmt.Errorf("слишком много записей доказательств сценариев (максимум 100)")
	}

	specIdx := newScenarioSpecIndex(specs)
	reqSet := make(map[string]bool, len(reqChecks))
	for _, rc := range reqChecks {
		reqSet[rc] = true
	}

	expectedSHA = strings.TrimSpace(expectedSHA)
	seen := make(map[string]bool, len(items))
	byScenario := make(map[string]ScenarioEvidence, len(items))
	order := make([]string, 0, len(items))

	for _, raw := range items {
		ev, err := normalizeEvidenceItem(raw, seen, specIdx, expectedSHA)
		if err != nil {
			return nil, err
		}
		if len(reqChecks) > 0 {
			ev.Required = reqSet[ev.Scenario]
		}
		seen[ev.Scenario] = true
		byScenario[ev.Scenario] = ev
		order = append(order, ev.Scenario)
	}

	return reconcileRequiredEvidence(reqChecks, reqSet, byScenario, order, specIdx), nil
}

func normalizeEvidenceItem(raw ScenarioEvidence, seen map[string]bool, specIdx scenarioSpecIndex, expectedSHA string) (ScenarioEvidence, error) {
	ev := ScenarioEvidence{
		Capability:         strings.TrimSpace(raw.Capability),
		Requirement:        strings.TrimSpace(raw.Requirement),
		Scenario:           strings.TrimSpace(raw.Scenario),
		Required:           raw.Required,
		RequirementVersion: strings.TrimSpace(raw.RequirementVersion),
		C4Test:             strings.TrimSpace(raw.C4Test),
		Test:               strings.TrimSpace(raw.Test),
		Status:             strings.TrimSpace(raw.Status),
		SHA:                strings.TrimSpace(raw.SHA),
		TreeSHA:            strings.TrimSpace(raw.TreeSHA),
		Report:             strings.TrimSpace(raw.Report),
	}
	if ev.Scenario == "" || strings.ContainsAny(ev.Scenario, "\r\n\x00") || utf8.RuneCountInString(ev.Scenario) > 200 {
		return ScenarioEvidence{}, fmt.Errorf("укажите корректное имя сценария в доказательстве")
	}
	if seen[ev.Scenario] {
		return ScenarioEvidence{}, fmt.Errorf("повтор доказательства для сценария %q", ev.Scenario)
	}
	if !ValidEvidenceStatus(ev.Status) {
		return ScenarioEvidence{}, fmt.Errorf("сценарий %q: допустимы статусы passed, failed, skipped или missing", ev.Scenario)
	}
	if utf8.RuneCountInString(ev.Report) > 4000 {
		return ScenarioEvidence{}, fmt.Errorf("сценарий %q: отчёт запуска превышает 4000 символов", ev.Scenario)
	}
	if strings.ContainsRune(ev.Report, 0) || strings.ContainsAny(ev.Test, "\r\n\x00") || strings.ContainsAny(ev.C4Test, "\r\n\x00") || strings.ContainsAny(ev.SHA, "\r\n\x00") || strings.ContainsAny(ev.TreeSHA, "\r\n\x00") {
		return ScenarioEvidence{}, fmt.Errorf("сценарий %q: проверьте формат полей доказательства", ev.Scenario)
	}
	// Declarative C4 link never counts as an executed passing test.
	if ev.Status == EvidencePassed && ev.Test == "" {
		return ScenarioEvidence{}, fmt.Errorf("сценарий %q: для статуса passed укажите фактически выполненный тест", ev.Scenario)
	}
	if expectedSHA != "" {
		if ev.Status == EvidencePassed {
			if ev.SHA == "" {
				return ScenarioEvidence{}, fmt.Errorf("сценарий %q: для статуса passed укажите SHA кода", ev.Scenario)
			}
			if ev.TreeSHA == "" {
				return ScenarioEvidence{}, fmt.Errorf("сценарий %q: для статуса passed укажите tree_sha", ev.Scenario)
			}
		}
		if ev.SHA != "" && ev.SHA != expectedSHA {
			return ScenarioEvidence{}, fmt.Errorf("сценарий %q: SHA кода %q не совпадает с предъявленным коммитом %q", ev.Scenario, ev.SHA, expectedSHA)
		}
		if ev.TreeSHA != "" && !evidenceSHAPattern.MatchString(ev.TreeSHA) {
			return ScenarioEvidence{}, fmt.Errorf("сценарий %q: некорректный формат tree_sha %q", ev.Scenario, ev.TreeSHA)
		}
	} else {
		if ev.SHA != "" {
			return ScenarioEvidence{}, fmt.Errorf("сценарий %q: для отчёта без кода SHA не нужен", ev.Scenario)
		}
		if ev.TreeSHA != "" {
			return ScenarioEvidence{}, fmt.Errorf("сценарий %q: для отчёта без кода tree_sha не нужен", ev.Scenario)
		}
	}

	if sp, ok := specIdx.find(ev.Scenario, ev.Capability); ok {
		if ev.Capability == "" {
			ev.Capability = sp.Capability
		}
		if ev.Requirement == "" {
			ev.Requirement = sp.Requirement
		}
		if ev.RequirementVersion == "" {
			ev.RequirementVersion = sp.RequirementVersion
		} else if sp.RequirementVersion == "" {
			return ScenarioEvidence{}, fmt.Errorf("сценарий %q: версия требования %q не может быть сверена без закреплённой версии в OpenSpec", ev.Scenario, ev.RequirementVersion)
		} else if ev.RequirementVersion != sp.RequirementVersion {
			return ScenarioEvidence{}, fmt.Errorf("сценарий %q: версия требования %q не совпадает с закреплённым OpenSpec %q", ev.Scenario, ev.RequirementVersion, sp.RequirementVersion)
		}
		if ev.C4Test == "" && len(sp.C4Tests) > 0 {
			ev.C4Test = strings.Join(sp.C4Tests, ", ")
		}
	} else if ev.RequirementVersion != "" {
		return ScenarioEvidence{}, fmt.Errorf("сценарий %q: версия требования %q не может быть сверена без закреплённого OpenSpec", ev.Scenario, ev.RequirementVersion)
	}
	return ev, nil
}

func reconcileRequiredEvidence(reqChecks []string, reqSet map[string]bool, byScenario map[string]ScenarioEvidence, order []string, specIdx scenarioSpecIndex) []ScenarioEvidence {
	if len(reqChecks) == 0 {
		out := make([]ScenarioEvidence, 0, len(order))
		for _, name := range order {
			out = append(out, byScenario[name])
		}
		return out
	}

	// Place required checks first in plan order (synthesizing missing entries for omitted ones),
	// followed by optional checks in submission order.
	out := make([]ScenarioEvidence, 0, len(reqChecks)+len(order))
	for _, rc := range reqChecks {
		if ev, ok := byScenario[rc]; ok {
			out = append(out, ev)
			continue
		}
		missing := ScenarioEvidence{
			Scenario: rc,
			Required: true,
			Status:   EvidenceMissing,
		}
		if sp, ok := specIdx.find(rc, ""); ok {
			missing.Capability = sp.Capability
			missing.Requirement = sp.Requirement
			missing.RequirementVersion = sp.RequirementVersion
			if len(sp.C4Tests) > 0 {
				missing.C4Test = strings.Join(sp.C4Tests, ", ")
			}
		}
		out = append(out, missing)
	}
	for _, name := range order {
		if !reqSet[name] {
			out = append(out, byScenario[name])
		}
	}
	return out
}

// SummarizeEvidence calculates readiness strictly from required checks declared in the plan.
// Optional checks are counted separately and never block or inflate required readiness.
func SummarizeEvidence(items []ScenarioEvidence) EvidenceSummary {
	var s EvidenceSummary
	for _, item := range items {
		if item.Required {
			s.RequiredTotal++
			switch item.Status {
			case EvidencePassed:
				s.RequiredPassed++
			case EvidenceFailed:
				s.RequiredFailed++
			case EvidenceSkipped:
				s.RequiredSkipped++
			default:
				s.RequiredMissing++
			}
		} else {
			s.OptionalTotal++
			switch item.Status {
			case EvidencePassed:
				s.OptionalPassed++
			case EvidenceFailed:
				s.OptionalFailed++
			case EvidenceSkipped:
				s.OptionalSkipped++
			default:
				s.OptionalMissing++
			}
		}
	}
	s.Ready = s.RequiredTotal == s.RequiredPassed
	return s
}
