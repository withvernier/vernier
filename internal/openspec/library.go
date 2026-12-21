package openspec

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

var specPath = regexp.MustCompile("^openspec/specs/([a-z0-9]+(-[a-z0-9]+)*)/spec[.]md$")

func IsDocument(name string) bool {
	return name == manifest || decisionPath.MatchString(name) || specPath.MatchString(name) || usageSpecPath.MatchString(name)
}

type Library struct {
	Specs        []SpecDocument      `json:"specs"`
	ADRs         []DecisionDocument  `json:"adrs"`
	UsageSpecs   []UsageSpecDocument `json:"usage_specs,omitempty"`
	Architecture Architecture        `json:"architecture"`
}
type SpecDocument struct {
	Spec
	Body       string          `json:"body"`
	Invariants []SpecInvariant `json:"invariants,omitempty"`
}
type DecisionDocument struct {
	ADR
	Body string `json:"body"`
}

// ReadLibrary parses document links only. Validation of the actual code belongs to spec validate.
func ReadLibrary(files map[string]string) (Library, error) {
	var l Library
	if err := decode(files[manifest], &l.Architecture); err != nil {
		return l, err
	}
	caps := map[string]bool{}
	ids := map[string]bool{}
	components := map[string]bool{}
	for _, c := range l.Architecture.Components {
		components[c.ID] = true
	}
	for _, name := range slices.Sorted(maps.Keys(files)) {
		body := files[name]
		if !utf8.ValidString(body) || strings.ContainsRune(body, 0) {
			return l, fmt.Errorf("некорректный текст")
		}
		file := File{name, body}
		if m := specPath.FindStringSubmatch(name); m != nil {
			reqs, err := requirements(file, false, nil)
			if err != nil {
				return l, err
			}
			caps[m[1]] = true
			l.Specs = append(l.Specs, SpecDocument{
				Spec:       Spec{m[1], name, reqs},
				Body:       body,
				Invariants: ParseSpecInvariants(m[1], body),
			})
		} else if decisionPath.MatchString(name) {
			a, err := parseADR(file)
			if err != nil {
				return l, err
			}
			if ids[a.ID] {
				return l, fmt.Errorf("повтор решения")
			}
			ids[a.ID] = true
			l.ADRs = append(l.ADRs, DecisionDocument{a, body})
		} else if usageSpecPath.MatchString(name) {
			u, err := parseUsageSpec(file, "repo")
			if err != nil {
				return l, err
			}
			l.UsageSpecs = append(l.UsageSpecs, u)
		}
	}
	if err := l.Architecture.ValidateGraph(nil, caps); err != nil {
		return l, err
	}
	for _, a := range l.ADRs {
		if err := a.check(components, caps); err != nil {
			return l, err
		}
	}
	for _, u := range l.UsageSpecs {
		if err := u.check(components); err != nil {
			return l, err
		}
	}
	return l, nil
}

var changeDeltaSpecPath = regexp.MustCompile("^specs/([a-z0-9]+(-[a-z0-9]+)*)/spec[.]md$")

// IsChecklistDocument limits optional work lists to direct, non-archived changes.
func IsChecklistDocument(name string) bool {
	rest, ok := strings.CutPrefix(name, "openspec/changes/")
	change, file, _ := strings.Cut(rest, "/")
	if !ok || change == "archive" || !slug.MatchString(change) {
		return false
	}
	return file == "proposal.md" || file == "tasks.md" || changeDeltaSpecPath.MatchString(file)
}

type Checklist struct {
	Task         string   `json:"task"`
	Body         string   `json:"body"`
	ADRs         []string `json:"adrs,omitempty"`
	Capabilities []string `json:"capabilities,omitempty"`
}

// Checklists links editable task lists to the proposal in the same Git tree.
func Checklists(files map[string]string) map[string]Checklist {
	capsByDir := make(map[string]map[string]bool)
	for name := range files {
		rest, ok := strings.CutPrefix(name, "openspec/changes/")
		if !ok {
			continue
		}
		change, file, found := strings.Cut(rest, "/")
		if !found || change == "archive" || !slug.MatchString(change) {
			continue
		}
		if m := changeDeltaSpecPath.FindStringSubmatch(file); m != nil {
			dir := "openspec/changes/" + change
			if capsByDir[dir] == nil {
				capsByDir[dir] = make(map[string]bool)
			}
			capsByDir[dir][m[1]] = true
		}
	}

	out := make(map[string]Checklist)
	for name, body := range files {
		dir, ok := strings.CutSuffix(name, "/tasks.md")
		if !ok || !IsChecklistDocument(name) || !utf8.ValidString(body) || strings.ContainsRune(body, 0) || strings.TrimSpace(body) == "" {
			continue
		}
		var p proposal
		if _, err := front(files[dir+"/proposal.md"], &p); err == nil && ticket.MatchString(p.Task) {
			var adrs []string
			if len(p.ADRs) > 0 {
				adrs = append([]string(nil), p.ADRs...)
			}
			var caps []string
			if len(capsByDir[dir]) > 0 {
				caps = slices.Sorted(maps.Keys(capsByDir[dir]))
			}
			out[strings.TrimPrefix(dir, "openspec/changes/")] = Checklist{
				Task:         p.Task,
				Body:         body,
				ADRs:         adrs,
				Capabilities: caps,
			}
		}
	}
	return out
}
