package core

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"

	"vernier/internal/langast"
)

const ManifestPath = "openspec/architecture.yaml"

var (
	C4IDRegex = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)*$`)
	SlugRegex = regexp.MustCompile("^[a-z0-9]+(-[a-z0-9]+)*$")
)

type Architecture struct {
	System     Entity      `yaml:"system" json:"system"`
	People     []Entity    `yaml:"people" json:"people"`
	External   []Entity    `yaml:"external" json:"external"`
	Containers []Entity    `yaml:"containers" json:"containers"`
	Components []Component `yaml:"components" json:"components"`
	Relations  []Relation  `yaml:"relations" json:"relations"`
	Traces     []Trace     `yaml:"traces" json:"traces"`
}

type Entity struct {
	ID   string `yaml:"id" json:"id"`
	Name string `yaml:"name" json:"name"`
}

type Component struct {
	ID           string   `yaml:"id" json:"id"`
	Name         string   `yaml:"name" json:"name"`
	Container    string   `yaml:"container" json:"container"`
	Code         []string `yaml:"code" json:"code"`
	Capabilities []string `yaml:"capabilities" json:"capabilities"`
}

type Relation struct {
	From  string `yaml:"from" json:"from"`
	To    string `yaml:"to" json:"to"`
	Label string `yaml:"label" json:"label"`
	Via   string `yaml:"via,omitempty" json:"via,omitempty"`
}

type Trace struct {
	Component string `yaml:"component" json:"component"`
	File      string `yaml:"file" json:"file"`
	Symbol    string `yaml:"symbol" json:"symbol"`
	Test      string `yaml:"test" json:"test"`
}

// AllowedTargets returns the sorted list of C4 targets declared from componentID.
func (a Architecture) AllowedTargets(componentID string) []string {
	var targets []string
	for _, r := range a.Relations {
		if r.From == componentID && r.To != "" && !slices.Contains(targets, r.To) {
			targets = append(targets, r.To)
		}
	}
	slices.Sort(targets)
	return targets
}

// Validate checks local references. A declaration is not evidence that a test passed.
func (a Architecture) Validate(root *os.Root, capabilities map[string]bool) error {
	if root == nil {
		return ArchRemediationErr(
			fmt.Errorf("C4: нет каталога исходников"),
			"arch.missing-root",
			"valid repository source root",
			"Pass a valid repository directory containing openspec/architecture.yaml.",
		)
	}
	return a.ValidateGraph(root, capabilities)
}

// ArchRemediationErr attaches a structured arch-check Remediation to err.
func ArchRemediationErr(err error, ruleID, boundary, hint string) error {
	return WrapRemediation(err, Remediation{
		Violation:       err.Error(),
		RuleID:          ruleID,
		AllowedBoundary: boundary,
		RemediationHint: hint,
		NextCmd:         "vrn agent arch check",
	})
}

// ValidateGraph validates edges and, when root is non-nil, code paths and traces.
func (a Architecture) ValidateGraph(root *os.Root, capabilities map[string]bool) error {
	if len(a.People) == 0 || len(a.External) == 0 || len(a.Containers) == 0 || len(a.Components) == 0 || len(a.Relations) == 0 || len(a.Traces) == 0 {
		return ArchRemediationErr(
			fmt.Errorf("C4: укажите людей, внешние системы, контейнеры, компоненты, связи и трассы"),
			"arch.missing-sections",
			"openspec/architecture.yaml must define people, external, containers, components, relations, and traces",
			"Populate all required top-level C4 sections in openspec/architecture.yaml.",
		)
	}
	ids := map[string]bool{}
	for _, group := range [][]Entity{{a.System}, a.People, a.External, a.Containers} {
		for _, node := range group {
			if err := registerArchID(ids, node.ID, node.Name); err != nil {
				return err
			}
		}
	}
	components, err := a.validateComponents(root, capabilities, ids)
	if err != nil {
		return err
	}
	if err := a.validateRelations(ids); err != nil {
		return err
	}
	return a.validateTraces(root, components)
}

func registerArchID(ids map[string]bool, id, name string) error {
	if !C4IDRegex.MatchString(id) || strings.TrimSpace(name) == "" || ids[id] {
		return ArchRemediationErr(
			fmt.Errorf("C4: повторный или некорректный ID %q либо пустое имя", id),
			"arch.invalid-id",
			"unique lowercase kebab-case C4 IDs with non-empty names",
			fmt.Sprintf("Use a unique kebab-case ID and non-empty name for %q in openspec/architecture.yaml.", id),
		)
	}
	ids[id] = true
	return nil
}

func (a Architecture) validateComponents(root *os.Root, capabilities map[string]bool, ids map[string]bool) (map[string]Component, error) {
	components := map[string]Component{}
	for _, c := range a.Components {
		if err := registerArchID(ids, c.ID, c.Name); err != nil {
			return nil, err
		}
		if !slices.ContainsFunc(a.Containers, func(n Entity) bool { return n.ID == c.Container }) {
			return nil, ArchRemediationErr(
				fmt.Errorf("C4: компонент %q ссылается на неизвестный контейнер %q", c.ID, c.Container),
				"arch.unknown-container",
				"component container must reference a declared container ID",
				fmt.Sprintf("Assign component %q to a declared container in openspec/architecture.yaml instead of %q.", c.ID, c.Container),
			)
		}
		if len(c.Code) == 0 || len(c.Capabilities) == 0 {
			return nil, ArchRemediationErr(
				fmt.Errorf("C4: укажите пути кода и спецификации компонента %q", c.ID),
				"arch.missing-code-or-capability",
				"every component must declare at least one code path and capability",
				fmt.Sprintf("Add non-empty code paths and capabilities for component %q in openspec/architecture.yaml.", c.ID),
			)
		}
		for i, name := range c.Capabilities {
			if !capabilities[name] || slices.Contains(c.Capabilities[:i], name) {
				return nil, ArchRemediationErr(
					fmt.Errorf("C4: неизвестная или повторная спецификация %q компонента %q", name, c.ID),
					"arch.unknown-capability",
					"component capabilities must uniquely match existing openspec/specs/<cap>/spec.md entries",
					fmt.Sprintf("Fix capability %q on component %q so it uniquely matches an existing spec under openspec/specs/.", name, c.ID),
				)
			}
		}
		for i, name := range c.Code {
			if slices.Contains(c.Code[:i], name) {
				return nil, ArchRemediationErr(
					fmt.Errorf("C4: повтор пути %q компонента %q", name, c.ID),
					"arch.duplicate-code-path",
					"component code paths must be unique",
					fmt.Sprintf("Remove duplicate code path %q from component %q in openspec/architecture.yaml.", name, c.ID),
				)
			}
			if root == nil {
				continue
			}
			if _, err := SourceInfo(root, name); err != nil {
				return nil, ArchRemediationErr(
					fmt.Errorf("C4: компонент %q: %w", c.ID, err),
					"arch.invalid-code-path",
					"component code paths must resolve to existing files or directories inside the repository",
					fmt.Sprintf("Update code path %q on component %q to an existing repository path.", name, c.ID),
				)
			}
		}
		components[c.ID] = c
	}
	return components, nil
}

func (a Architecture) validateRelations(ids map[string]bool) error {
	links := map[Relation]bool{}
	for _, r := range a.Relations {
		if !ids[r.From] || !ids[r.To] || r.From == r.To || strings.TrimSpace(r.Label) == "" || links[r] {
			return ArchRemediationErr(
				fmt.Errorf("C4: проверьте связь %q с %q", r.From, r.To),
				"arch.invalid-relation",
				"relations must connect two distinct declared C4 IDs with a unique non-empty label",
				fmt.Sprintf("Fix relation %q -> %q in openspec/architecture.yaml so both endpoints exist, differ, and have a non-empty label.", r.From, r.To),
			)
		}
		switch r.Via {
		case "", "import", "embed", "http", "runtime", "messaging", "bridge":
		default:
			return ArchRemediationErr(
				fmt.Errorf("C4: недопустимый тип связи via %q для %q -> %q (допустимо: import, embed, http, runtime, messaging, bridge)", r.Via, r.From, r.To),
				"arch.invalid-relation-via",
				"relation via must be empty or one of: import, embed, http, runtime, messaging, bridge",
				fmt.Sprintf("Set via on relation %q -> %q in openspec/architecture.yaml to one of import, embed, http, runtime, messaging, bridge (or omit it).", r.From, r.To),
			)
		}
		links[r] = true
	}
	return nil
}

func (a Architecture) validateTraces(root *os.Root, components map[string]Component) error {
	seen := map[Trace]bool{}
	for _, t := range a.Traces {
		c, ok := components[t.Component]
		if !ok || seen[t] || !slices.ContainsFunc(c.Code, func(p string) bool { return t.File == p || strings.HasPrefix(t.File, p+"/") }) {
			return ArchRemediationErr(
				fmt.Errorf("C4: проверьте компонент %q и путь трассы %q", t.Component, t.File),
				"arch.invalid-trace",
				"each trace must uniquely belong to a declared component and one of its code paths",
				fmt.Sprintf("Ensure trace file %q belongs to component %q's declared code paths in openspec/architecture.yaml.", t.File, t.Component),
			)
		}
		seen[t] = true
		if !langast.IsSourcePath(t.File) || langast.IsTestPath(t.File) {
			return ArchRemediationErr(
				fmt.Errorf("C4: укажите исходный файл поддерживаемого языка для %q", t.Symbol),
				"arch.invalid-trace-file",
				"trace file must be a non-test source file in a supported language",
				fmt.Sprintf("Point trace symbol %q to a production source file instead of %q.", t.Symbol, t.File),
			)
		}
		if root == nil {
			continue
		}
		if err := sourceSymbol(root, t.File, t.Symbol); err != nil {
			return ArchRemediationErr(
				fmt.Errorf("C4: %w", err),
				"arch.missing-trace-symbol",
				"traced symbol must exist in the declared source file",
				fmt.Sprintf("Restore or update trace symbol %q in %q inside openspec/architecture.yaml.", t.Symbol, t.File),
			)
		}
		if err := CheckTest(root, t.Test); err != nil {
			return ArchRemediationErr(
				fmt.Errorf("C4: %w", err),
				"arch.missing-trace-test",
				"traced test must resolve to an existing test in a supported language",
				fmt.Sprintf("Update trace test reference %q in openspec/architecture.yaml to an existing test.", t.Test),
			)
		}
	}
	return nil
}

// SourceInfo stats a clean repository-relative path within root, rejecting symlinks and VCS dirs.
func SourceInfo(root *os.Root, name string) (fs.FileInfo, error) {
	if root == nil || name == "." || !fs.ValidPath(name) || strings.ContainsAny(name, "\\\x00\r\n") {
		return nil, fmt.Errorf("некорректный путь кода %q", name)
	}
	var info fs.FileInfo
	var err error
	var prefix string
	for part := range strings.SplitSeq(name, "/") {
		if strings.EqualFold(part, ".git") || strings.EqualFold(part, ".worktrees") {
			return nil, fmt.Errorf("служебный путь %q", name)
		}
		prefix += part
		info, err = root.Lstat(prefix)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() && !info.Mode().IsRegular() {
			return nil, fmt.Errorf("недопустимый тип файла %q", prefix)
		}
		prefix += "/"
	}
	return info, nil
}

// SourceBytes reads a regular source file up to 4 MiB within root.
func SourceBytes(root *os.Root, name string) ([]byte, error) {
	info, err := SourceInfo(root, name)
	if err != nil {
		return nil, err
	}
	const limit = 4 << 20
	if !info.Mode().IsRegular() || info.Size() > limit {
		return nil, fmt.Errorf("укажите исходный файл до 4 МиБ: %q", name)
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if len(data) > limit {
		return nil, fmt.Errorf("слишком большой исходный файл %q", name)
	}
	return data, nil
}

// ReadText reads a non-empty UTF-8 text file within root.
func ReadText(root *os.Root, name string) (string, error) {
	raw, err := SourceBytes(root, name)
	if err != nil {
		return "", err
	}
	if !utf8.Valid(raw) || strings.TrimSpace(string(raw)) == "" || slices.Contains(raw, byte(0)) {
		return "", fmt.Errorf("%s: нужен текст UTF-8", name)
	}
	return string(raw), nil
}

// DecodeStrictYAML decodes a single YAML document rejecting unknown fields.
func DecodeStrictYAML(text string, out any) error {
	dec := yaml.NewDecoder(strings.NewReader(text))
	dec.KnownFields(true)
	if err := dec.Decode(out); err != nil {
		return err
	}
	if dec.Decode(new(any)) != io.EOF {
		return fmt.Errorf("ожидался один документ YAML")
	}
	return nil
}

// CheckTest resolves a scenario's exact test in a supported language without executing code.
func CheckTest(root *os.Root, ref string) error {
	file, name, ok := strings.Cut(ref, "#")
	if !ok || strings.TrimSpace(name) == "" {
		return fmt.Errorf("укажите файл и имя теста через #: %q", ref)
	}
	if !langast.IsTestPath(file) {
		return fmt.Errorf("тест не найден: %q", ref)
	}
	data, err := SourceBytes(root, file)
	if err != nil {
		return err
	}
	found, err := langast.HasTest(file, data, name)
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("тест не найден: %q", ref)
	}
	return nil
}

func sourceSymbol(root *os.Root, file, name string) error {
	data, err := SourceBytes(root, file)
	if err != nil {
		return err
	}
	found, err := langast.HasSymbol(file, data, name)
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("не найдена функция %q в %q", name, file)
	}
	return nil
}
