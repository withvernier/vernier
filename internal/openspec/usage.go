package openspec

import (
	"cmp"
	"embed"
	"fmt"
	"io/fs"
	"regexp"
	"slices"
	"strings"
	"sync"
)

//go:embed usage_specs/*.md
var builtinUsageSpecsFS embed.FS

var (
	usageSpecPath    = regexp.MustCompile(`^openspec/usage/([a-z0-9]+(-[a-z0-9]+)*)\.md$`)
	builtinUsagePath = regexp.MustCompile(`^usage_specs/([a-z0-9]+(-[a-z0-9]+)*)\.md$`)

	builtinUsageOnce sync.Once
	builtinUsageDocs []UsageSpecDocument
)

// IsUsageSpecPath reports whether name points to a repository-local dependency usage spec.
func IsUsageSpecPath(name string) bool {
	return usageSpecPath.MatchString(name)
}

// UsageSpec describes a local dependency usage specification scoped to C4 components.
type UsageSpec struct {
	ID         string   `json:"id" yaml:"-"`
	Dependency string   `json:"dependency" yaml:"dependency"`
	DepVersion string   `json:"dependency_version,omitempty" yaml:"version"`
	Title      string   `json:"title" yaml:"-"`
	Path       string   `json:"path" yaml:"-"`
	Components []string `json:"components" yaml:"components"`
	Summary    string   `json:"summary,omitempty" yaml:"summary"`
	Guidelines []string `json:"guidelines,omitempty" yaml:"-"`
	Source     string   `json:"source,omitempty" yaml:"-"`
}

// UsageSpecDocument pairs UsageSpec metadata with its markdown content.
type UsageSpecDocument struct {
	UsageSpec
	Body string `json:"body"`
}

// UsageSpecHint is a context-selected local usage spec with C4 provenance.
type UsageSpecHint struct {
	UsageSpec
	Body    string `json:"body"`
	Reason  string `json:"reason"`
	Version string `json:"version"`
}

func parseUsageSpec(f File, source string) (UsageSpecDocument, error) {
	var id string
	switch {
	case usageSpecPath.MatchString(f.Path):
		id = usageSpecPath.FindStringSubmatch(f.Path)[1]
	case builtinUsagePath.MatchString(f.Path):
		id = builtinUsagePath.FindStringSubmatch(f.Path)[1]
	default:
		return UsageSpecDocument{}, fmt.Errorf("некорректное имя usage-спека %q", f.Path)
	}
	var spec UsageSpec
	body, err := front(f.Body, &spec)
	if err != nil {
		return UsageSpecDocument{}, fmt.Errorf("%s: %w", f.Path, err)
	}
	spec.ID = id
	spec.Path = f.Path
	if source == "builtin" && strings.HasPrefix(f.Path, "usage_specs/") {
		spec.Path = "builtin:" + f.Path
	}
	spec.Source = source
	spec.Dependency = strings.TrimSpace(spec.Dependency)
	spec.DepVersion = strings.TrimSpace(spec.DepVersion)
	spec.Summary = strings.TrimSpace(spec.Summary)
	spec.Components = uniqueClean(spec.Components)
	line, _, _ := strings.Cut(body, "\n")
	title := strings.TrimSpace(strings.TrimPrefix(line, "# "))
	if spec.Dependency == "" || title == "" || len(spec.Components) == 0 {
		return UsageSpecDocument{}, fmt.Errorf("%s: проверьте dependency, заголовок и components usage-спека", f.Path)
	}
	spec.Title = title
	if spec.Summary == "" {
		spec.Summary = title
	}
	spec.Guidelines = extractUsageGuidelines(body)
	return UsageSpecDocument{UsageSpec: spec, Body: body}, nil
}

func extractUsageGuidelines(body string) []string {
	var out []string
	fence := ""
	for line := range strings.SplitSeq(body, "\n") {
		s := strings.TrimSpace(line)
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
		if rest, ok := strings.CutPrefix(s, "- "); ok {
			if item := strings.TrimSpace(rest); item != "" {
				out = append(out, item)
				if len(out) == 8 {
					break
				}
			}
		}
	}
	return out
}

func (u UsageSpec) check(components map[string]bool) error {
	for _, id := range u.Components {
		if !components[id] {
			return fmt.Errorf("usage-спек %s: неизвестный компонент C4 %s", u.ID, id)
		}
	}
	return nil
}

// BuiltinUsageSpecs returns embedded local usage specs for Vernier's core stack dependencies.
func BuiltinUsageSpecs() []UsageSpecDocument {
	builtinUsageOnce.Do(func() {
		entries, err := fs.ReadDir(builtinUsageSpecsFS, "usage_specs")
		if err != nil {
			return
		}
		var docs []UsageSpecDocument
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
				continue
			}
			rel := "usage_specs/" + e.Name()
			raw, err := builtinUsageSpecsFS.ReadFile(rel)
			if err != nil {
				continue
			}
			doc, err := parseUsageSpec(File{Path: rel, Body: string(raw)}, "builtin")
			if err != nil {
				continue
			}
			docs = append(docs, doc)
		}
		slices.SortFunc(docs, func(a, b UsageSpecDocument) int {
			return cmp.Compare(a.ID, b.ID)
		})
		builtinUsageDocs = docs
	})
	out := make([]UsageSpecDocument, len(builtinUsageDocs))
	for i, d := range builtinUsageDocs {
		cp := d
		cp.Components = slices.Clone(d.Components)
		cp.Guidelines = slices.Clone(d.Guidelines)
		out[i] = cp
	}
	return out
}

// SelectUsageSpecs resolves local dependency usage specs relevant to the selected C4 components.
// Repository-local openspec/usage/<slug>.md documents override built-in defaults by ID.
func (l Library) SelectUsageSpecs(components []string, version string) []UsageSpecHint {
	target := uniqueClean(components)
	if len(target) == 0 {
		return nil
	}
	want := make(map[string]bool, len(target))
	for _, c := range target {
		want[c] = true
	}
	known := make(map[string]bool, len(l.Architecture.Components))
	for _, c := range l.Architecture.Components {
		known[c.ID] = true
	}

	byID := make(map[string]UsageSpecDocument)
	for _, doc := range BuiltinUsageSpecs() {
		byID[doc.ID] = doc
	}
	for _, doc := range l.UsageSpecs {
		if doc.Source == "" {
			doc.Source = "repo"
		}
		byID[doc.ID] = doc
	}

	var out []UsageSpecHint
	for _, doc := range byID {
		var matched []string
		for _, compID := range doc.Components {
			if !want[compID] {
				continue
			}
			if doc.Source == "builtin" && len(known) > 0 && !known[compID] {
				continue
			}
			matched = append(matched, compID)
		}
		if len(matched) == 0 {
			continue
		}
		slices.Sort(matched)
		ver := strings.TrimSpace(version)
		if doc.Source == "builtin" {
			ver = "builtin"
		} else if ver == "" {
			ver = "catalog"
		}
		u := doc.UsageSpec
		u.Components = matched
		u.Guidelines = slices.Clone(doc.Guidelines)
		out = append(out, UsageSpecHint{
			UsageSpec: u,
			Body:      doc.Body,
			Reason:    fmt.Sprintf("локальный usage-спек зависимости %s для компонента C4 %s", u.Dependency, strings.Join(matched, ", ")),
			Version:   ver,
		})
	}
	slices.SortFunc(out, func(a, b UsageSpecHint) int {
		return cmp.Compare(a.ID, b.ID)
	})
	return out
}
