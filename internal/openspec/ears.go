package openspec

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"unicode"
)

// EARSSeverity classifies an EARS verifiability finding.
type EARSSeverity string

const (
	EARSSeverityError   EARSSeverity = "error"
	EARSSeverityWarning EARSSeverity = "warning"
)

// EARSPattern classifies an EARS (Easy Approach to Requirements Syntax) requirement shape.
type EARSPattern string

const (
	EARSPatternUbiquitous  EARSPattern = "ubiquitous"
	EARSPatternEventDriven EARSPattern = "event-driven"
	EARSPatternStateDriven EARSPattern = "state-driven"
	EARSPatternOptional    EARSPattern = "optional-feature"
	EARSPatternUnwanted    EARSPattern = "unwanted-behavior"
)

// EARSIssue describes one unverifiable or ambiguous requirement/scenario formulation.
type EARSIssue struct {
	File        string       `json:"file"`
	Line        int          `json:"line,omitempty"`
	Requirement string       `json:"requirement,omitempty"`
	Scenario    string       `json:"scenario,omitempty"`
	RuleID      string       `json:"rule_id"`
	Severity    EARSSeverity `json:"severity"`
	Term        string       `json:"term,omitempty"`
	Message     string       `json:"message"`
	Suggestion  string       `json:"suggestion,omitempty"`
}

// EARSReport summarizes EARS verifiability linting across one or more OpenSpec documents.
type EARSReport struct {
	OK       bool        `json:"ok"`
	Checked  int         `json:"checked"`
	Errors   int         `json:"errors"`
	Warnings int         `json:"warnings"`
	Issues   []EARSIssue `json:"issues"`
}

type vagueRule struct {
	pattern     *regexp.Regexp
	allowMetric bool
	suggestion  string
}

var (
	inlineCodeSpanRe     = regexp.MustCompile("`[^`]*`")
	measurableRe         = regexp.MustCompile(`(?i)(\b\d+([.,]\d+)?\s*(%|ms|мс|s|с|sec|сек|min|мин|h|ч|kb|кб|kib|киб|mb|мб|mib|миб|gb|гб|rps|qps|ops|req|bytes?|байт|строк|мс\b)|[<>]=?\s*\d+)`)
	weakModalRe          = regexp.MustCompile(`(?i)(^|[^\p{L}\p{N}])(может быть|возможно|might|could|maybe|perhaps)([^\p{L}\p{N}]|$)`)
	placeholderClauseSet = map[string]bool{
		"tbd": true, "todo": true, "fixme": true, "n/a": true,
	}
	minimalClauseSet = map[string]bool{
		"ok": true, "ок": true, "works": true, "работает": true,
		"да": true, "нет": true, "yes": true, "no": true, "done": true, "готово": true,
	}
	vagueRules = []vagueRule{
		{
			pattern:    regexp.MustCompile(`(?i)(^|[^\p{L}\p{N}])(tbd|todo|fixme)([^\p{L}\p{N}]|$)`),
			suggestion: "Замените заглушку на конкретное наблюдаемое условие или ожидаемый результат.",
		},
		{
			pattern:    regexp.MustCompile(`(?i)(^|[^\p{L}\p{N}])(и\s+т\.?\s*д\.?|и\s+т\.?\s*п\.?|etc\.|and\s+so\s+on)([^\p{L}\p{N}]|$)`),
			suggestion: "Перечислите закрытый проверяемый список элементов вместо открытого «и т.д.» / «etc.».",
		},
		{
			pattern:    regexp.MustCompile(`(?i)(^|[^\p{L}\p{N}])(как\s+правило|по\s+возможности|по\s+мере\s+возможности|при\s+необходимости|as\s+needed|as\s+appropriate)([^\p{L}\p{N}]|$)`),
			suggestion: "Укажите точное триггерное условие (WHEN/IF), при котором срабатывает поведение.",
		},
		{
			pattern:    regexp.MustCompile(`(?i)(^|[^\p{L}\p{N}])(достаточно\s+(быстр\p{L}*|над[её]жн\p{L}*|хорош\p{L}*|прост\p{L}*|удобн\p{L}*)|fast\s+enough|reasonably\s+fast)([^\p{L}\p{N}]|$)`),
			suggestion: "Задайте измеримый порог или проверяемый критерий вместо «достаточно ...».",
		},
		{
			pattern:     regexp.MustCompile(`(?i)(^|[^\p{L}\p{N}-])(в\s+разумн\p{L}*\s+(сроки|время|предел\p{L}*)|максимально\s+быстр\p{L}*|работать\s+быстро|быстро\s+работать|быстро\s+и\s+(над[её]жно|удобно)|in\s+a\s+timely\s+manner|as\s+fast\s+as\s+possible|(be|run|respond|work)\s+fast|very\s+fast|quickly)([^\p{L}\p{N}-]|$)`),
			allowMetric: true,
			suggestion:  "Укажите измеримый SLA/лимит времени (например, <= 200ms) или конкретный наблюдаемый артефакт.",
		},
		{
			pattern:    regexp.MustCompile(`(?i)(^|[^\p{L}\p{N}])(интуитивно\s+понятн\p{L}*|удобн\p{L}*\s+интерфейс\p{L}*|удобно\s+для\s+пользовател\p{L}*|красиво|адекватно|нормально|качественно|без\s+проблем|хорошо\s+работать|работать\s+хорошо)([^\p{L}\p{N}]|$)`),
			suggestion: "Опишите конкретное наблюдаемое состояние UI/API или проверяемый инвариант вместо субъективной оценки.",
		},
		{
			pattern:     regexp.MustCompile(`(?i)(^|[^\p{L}\p{N}])(эффективно|оптимально|efficiently|scalable)([^\p{L}\p{N}]|$)`),
			allowMetric: true,
			suggestion:  "Уточните количественную метрику (время, память, число запросов) или проверяемое ограничение.",
		},
		{
			pattern:    regexp.MustCompile(`(?i)(^|[^\p{L}\p{N}])(user[- ]friendly|easy\s+to\s+use|seamless\p{L}*|intuitive\p{L}*|high\s+quality|appropriately|adequately|properly|robust|flexible)([^\p{L}\p{N}]|$)`),
			suggestion: "Замените субъективный эпитет на проверяемое наблюдаемое поведение или конкретный контракт.",
		},
	}
)

// ClassifyEARSPattern identifies the EARS template pattern of a normative requirement statement.
func ClassifyEARSPattern(text string) EARSPattern {
	upper := strings.ToUpper(text)
	switch {
	case strings.Contains(upper, "SHALL NOT") || strings.Contains(upper, "MUST NOT") ||
		strings.Contains(upper, "IF ") || strings.Contains(upper, "ЕСЛИ "):
		return EARSPatternUnwanted
	case strings.Contains(upper, "WHILE ") || strings.Contains(upper, "ПОКА "):
		return EARSPatternStateDriven
	case strings.Contains(upper, "WHERE ") || strings.Contains(upper, "ГДЕ "):
		return EARSPatternOptional
	case strings.Contains(upper, "WHEN ") || strings.Contains(upper, "КОГДА ") || strings.Contains(upper, "ПРИ "):
		return EARSPatternEventDriven
	default:
		return EARSPatternUbiquitous
	}
}

// LintFileEARS checks requirement and scenario formulations in one OpenSpec markdown file
// for EARS verifiability (rejecting vague weasel words, placeholders, and empty clauses).
func LintFileEARS(f File) EARSReport {
	report := EARSReport{OK: true, Issues: []EARSIssue{}}
	var (
		section    bool
		reqName    string
		reqLine    int
		reqLines   []string
		scenName   string
		fence      string
		inScenario bool
	)

	addIssue := func(issue EARSIssue) {
		report.Issues = append(report.Issues, issue)
		if issue.Severity == EARSSeverityError {
			report.Errors++
			report.OK = false
		} else {
			report.Warnings++
		}
	}

	flushReq := func() {
		if reqName == "" {
			return
		}
		report.Checked++
		body := strings.Join(reqLines, " ")
		if issue, ok := checkRequirementBody(f.Path, reqLine, reqName, body); ok {
			addIssue(issue)
		}
		if modals := countNormativeModals(body); modals >= 3 {
			addIssue(EARSIssue{
				File:        f.Path,
				Line:        reqLine,
				Requirement: reqName,
				RuleID:      "spec.ears-compound-requirement",
				Severity:    EARSSeverityWarning,
				Message:     fmt.Sprintf("требование %q содержит %d конструкций SHALL/MUST; рекомендуется разбить на атомарные требования", reqName, modals),
				Suggestion:  "Разделите сложное требование на отдельные атомарные блоки `### Requirement:` по одному SHALL/MUST.",
			})
		}
		reqName = ""
		reqLines = nil
	}

	lines := strings.Split(strings.ReplaceAll(f.Body, "\r\n", "\n"), "\n")
	for idx, raw := range lines {
		lineNo := idx + 1
		s := strings.TrimSpace(raw)
		if fence != "" {
			if strings.HasPrefix(s, fence) {
				fence = ""
			}
			continue
		}
		if strings.HasPrefix(s, "```") || strings.HasPrefix(s, "~~~") {
			fence = s[:3]
			continue
		}
		switch {
		case strings.HasPrefix(s, "## "):
			flushReq()
			inScenario, scenName = false, ""
			section = s == "## Requirements" || s == "## ADDED Requirements" || s == "## MODIFIED Requirements"
		case strings.HasPrefix(s, "### Requirement:"):
			flushReq()
			inScenario, scenName = false, ""
			if section {
				reqName = strings.TrimSpace(strings.TrimPrefix(s, "### Requirement:"))
				reqLine = lineNo
			}
		case strings.HasPrefix(s, "#### Scenario:"):
			if reqName != "" {
				inScenario = true
				scenName = strings.TrimSpace(strings.TrimPrefix(s, "#### Scenario:"))
			}
		case inScenario && reqName != "":
			lintScenarioLine(f.Path, lineNo, reqName, scenName, s, addIssue)
		case reqName != "" && s != "":
			reqLines = append(reqLines, s)
			lintVagueLine(f.Path, lineNo, reqName, "", s, addIssue)
		}
	}
	flushReq()
	return report
}

func lintScenarioLine(file string, lineNo int, reqName, scenName, line string, add func(EARSIssue)) {
	var clauseKind, body string
	switch {
	case strings.HasPrefix(line, "- **WHEN**"):
		clauseKind = "WHEN"
		body = strings.TrimSpace(strings.TrimPrefix(line, "- **WHEN**"))
	case strings.HasPrefix(line, "- **THEN**"):
		clauseKind = "THEN"
		body = strings.TrimSpace(strings.TrimPrefix(line, "- **THEN**"))
	default:
		return
	}
	words := meaningfulWords(stripInlineCode(body))
	if len(words) == 0 || (len(words) == 1 && placeholderClauseSet[strings.ToLower(words[0])]) {
		add(EARSIssue{
			File:        file,
			Line:        lineNo,
			Requirement: reqName,
			Scenario:    scenName,
			RuleID:      "spec.ears-empty-clause",
			Severity:    EARSSeverityError,
			Term:        clauseKind,
			Message:     fmt.Sprintf("пустая или заглушечная клауза %s в сценарии %q", clauseKind, scenName),
			Suggestion:  fmt.Sprintf("Заполните клаузу %s конкретным проверяемым действием или наблюдаемым результатом.", clauseKind),
		})
		return
	}
	if len(words) == 1 && minimalClauseSet[strings.ToLower(words[0])] {
		add(EARSIssue{
			File:        file,
			Line:        lineNo,
			Requirement: reqName,
			Scenario:    scenName,
			RuleID:      "spec.ears-minimal-clause",
			Severity:    EARSSeverityWarning,
			Term:        words[0],
			Message:     fmt.Sprintf("слишком общая однословная клауза %s (%q) в сценарии %q", clauseKind, words[0], scenName),
			Suggestion:  fmt.Sprintf("Уточните клаузу %s конкретным проверяемым действием или наблюдаемым результатом.", clauseKind),
		})
	}
	lintVagueLine(file, lineNo, reqName, scenName, body, add)
	if clauseKind == "THEN" {
		cleaned := stripInlineCode(body)
		if m := weakModalRe.FindStringSubmatch(cleaned); len(m) >= 3 {
			add(EARSIssue{
				File:        file,
				Line:        lineNo,
				Requirement: reqName,
				Scenario:    scenName,
				RuleID:      "spec.ears-weak-modal",
				Severity:    EARSSeverityWarning,
				Term:        m[2],
				Message:     fmt.Sprintf("неопределённая модальность %q в THEN сценария %q", m[2], scenName),
				Suggestion:  "Формулируйте ожидаемый результат THEN детерминированно, без предположений.",
			})
		}
	}
}

func lintVagueLine(file string, lineNo int, reqName, scenName, text string, add func(EARSIssue)) {
	cleaned := stripInlineCode(text)
	hasMetric := measurableRe.MatchString(cleaned)
	for _, rule := range vagueRules {
		if rule.allowMetric && hasMetric {
			continue
		}
		m := rule.pattern.FindStringSubmatch(cleaned)
		if len(m) < 3 {
			continue
		}
		term := strings.TrimSpace(m[2])
		loc := fmt.Sprintf("требовании %q", reqName)
		if scenName != "" {
			loc = fmt.Sprintf("сценарии %q требования %q", scenName, reqName)
		}
		add(EARSIssue{
			File:        file,
			Line:        lineNo,
			Requirement: reqName,
			Scenario:    scenName,
			RuleID:      "spec.ears-vague-term",
			Severity:    EARSSeverityError,
			Term:        term,
			Message:     fmt.Sprintf("непроверяемая расплывчатая формулировка %q в %s", term, loc),
			Suggestion:  rule.suggestion,
		})
		return
	}
}

func checkRequirementBody(file string, lineNo int, reqName, body string) (EARSIssue, bool) {
	cleaned := stripInlineCode(body)
	words := meaningfulWords(cleaned)
	nonModal := 0
	concrete := 0
	for _, w := range words {
		lw := strings.ToLower(w)
		switch lw {
		case "shall", "must", "not":
			continue
		case "the", "system", "система", "сервис", "клиент", "должен", "должна", "должно", "должны", "работать", "work", "works":
			nonModal++
			continue
		default:
			nonModal++
			concrete++
		}
	}
	if nonModal < 2 {
		return EARSIssue{
			File:        file,
			Line:        lineNo,
			Requirement: reqName,
			RuleID:      "spec.ears-trivial-requirement",
			Severity:    EARSSeverityError,
			Message:     fmt.Sprintf("требование %q не содержит субъекта и проверяемого поведения с SHALL/MUST", reqName),
			Suggestion:  "Сформулируйте требование по EARS: [WHEN/WHILE/IF условие] <система> SHALL <конкретное наблюдаемое действие и результат>.",
		}, true
	}
	if concrete < 2 {
		return EARSIssue{
			File:        file,
			Line:        lineNo,
			Requirement: reqName,
			RuleID:      "spec.ears-minimal-requirement",
			Severity:    EARSSeverityWarning,
			Message:     fmt.Sprintf("требование %q сформулировано слишком кратко; уточните наблюдаемое поведение после SHALL/MUST", reqName),
			Suggestion:  "Сформулируйте требование по EARS: [WHEN/WHILE/IF условие] <система> SHALL <конкретное наблюдаемое действие и результат>.",
		}, true
	}
	return EARSIssue{}, false
}

func stripInlineCode(s string) string {
	return inlineCodeSpanRe.ReplaceAllString(s, " ")
}

func meaningfulWords(s string) []string {
	var out []string
	var cur []rune
	flush := func() {
		if len(cur) >= 2 {
			out = append(out, string(cur))
		}
		cur = cur[:0]
	}
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_' {
			cur = append(cur, r)
		} else {
			flush()
		}
	}
	flush()
	return out
}

func countNormativeModals(body string) int {
	n := 0
	for _, word := range strings.Fields(stripInlineCode(body)) {
		trimmed := strings.Trim(word, ".,;:!?()[]\"'")
		if trimmed == "SHALL" || trimmed == "MUST" {
			n++
		}
	}
	return n
}

// LintCatalogEARS runs the EARS verifiability linter across all baseline specs and active change specs in dir.
func LintCatalogEARS(dir string) (EARSReport, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return EARSReport{}, err
	}
	defer root.Close()
	combined := EARSReport{OK: true, Issues: []EARSIssue{}}
	merge := func(rep EARSReport) {
		combined.Checked += rep.Checked
		combined.Errors += rep.Errors
		combined.Warnings += rep.Warnings
		combined.Issues = append(combined.Issues, rep.Issues...)
		if !rep.OK {
			combined.OK = false
		}
	}

	specDirs, err := entries(root, "openspec/specs")
	if err != nil {
		return EARSReport{}, err
	}
	for _, d := range specDirs {
		if strings.HasPrefix(d.Name(), ".") || !d.IsDir() || !slug.MatchString(d.Name()) {
			continue
		}
		f, err := read(root, "openspec/specs/"+d.Name()+"/spec.md")
		if err != nil {
			return EARSReport{}, err
		}
		merge(LintFileEARS(f))
	}

	changeDirs, err := entries(root, "openspec/changes")
	if err != nil && !os.IsNotExist(err) {
		return EARSReport{}, err
	}
	for _, cd := range changeDirs {
		if cd.Name() == "archive" || strings.HasPrefix(cd.Name(), ".") || !cd.IsDir() || !slug.MatchString(cd.Name()) {
			continue
		}
		deltaDirs, err := entries(root, "openspec/changes/"+cd.Name()+"/specs")
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return EARSReport{}, err
		}
		for _, sd := range deltaDirs {
			if strings.HasPrefix(sd.Name(), ".") || !sd.IsDir() || !slug.MatchString(sd.Name()) {
				continue
			}
			f, err := read(root, "openspec/changes/"+cd.Name()+"/specs/"+sd.Name()+"/spec.md")
			if err != nil {
				return EARSReport{}, err
			}
			merge(LintFileEARS(f))
		}
	}
	return combined, nil
}
