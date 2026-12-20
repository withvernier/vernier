package core

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// PathHint summarizes the C4 component owning one or more checked paths
// along with its canonical code roots and declared trace tests.
type PathHint struct {
	Component string   `json:"component"`
	Name      string   `json:"name,omitempty"`
	Container string   `json:"container,omitempty"`
	Matched   []string `json:"matched"`
	Code      []string `json:"code"`
	Tests     []string `json:"tests,omitempty"`
}

// CleanRelPath strips leading "./", trailing "/", and surrounding whitespace.
func CleanRelPath(p string) string {
	p = strings.TrimSpace(p)
	p = strings.TrimPrefix(p, "./")
	p = strings.TrimSuffix(p, "/")
	return p
}

// LoadArchitecture reads and parses only openspec/architecture.yaml under dir.
func LoadArchitecture(dir string) (Architecture, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return Architecture{}, fmt.Errorf("пустой каталог репозитория")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return Architecture{}, err
	}
	defer root.Close()
	body, err := ReadText(root, ManifestPath)
	if err != nil {
		return Architecture{}, err
	}
	var arch Architecture
	if err := DecodeStrictYAML(body, &arch); err != nil {
		return Architecture{}, fmt.Errorf("%s: %w", ManifestPath, err)
	}
	return arch, nil
}

// ResolvePathHints maps candidate relative paths to their owning C4 components.
// When multiple components overlap a path, the most specific match wins.
func ResolvePathHints(arch Architecture, paths []string) []PathHint {
	if len(arch.Components) == 0 || len(paths) == 0 {
		return nil
	}
	testsByComp := traceTestsByComponent(arch.Traces)
	traceFilesByComp := traceFilesByComponent(arch.Traces)

	matchedByComp := make(map[string]map[string]struct{})
	compByID := make(map[string]Component, len(arch.Components))
	for _, comp := range arch.Components {
		compByID[comp.ID] = comp
	}

	for _, raw := range paths {
		clean := normalizeHintPath(raw)
		if clean == "" {
			continue
		}
		owners := MatchComponentsForPath(arch.Components, traceFilesByComp, clean)
		for _, id := range owners {
			set := matchedByComp[id]
			if set == nil {
				set = map[string]struct{}{}
				matchedByComp[id] = set
			}
			set[clean] = struct{}{}
		}
	}
	if len(matchedByComp) == 0 {
		return nil
	}

	ids := make([]string, 0, len(matchedByComp))
	for id := range matchedByComp {
		ids = append(ids, id)
	}
	slices.Sort(ids)

	hints := make([]PathHint, 0, len(ids))
	for _, id := range ids {
		comp := compByID[id]
		matched := sortedMapKeys(matchedByComp[id])
		code := uniqueCleanPaths(comp.Code)
		tests := testsByComp[id]
		hints = append(hints, PathHint{
			Component: comp.ID,
			Name:      comp.Name,
			Container: comp.Container,
			Matched:   matched,
			Code:      code,
			Tests:     tests,
		})
	}
	return hints
}

// ResolvePathHintsFromDir loads openspec/architecture.yaml under dir (best-effort)
// and resolves C4 path_hints for the given paths (relative or absolute inside dir).
func ResolvePathHintsFromDir(dir string, paths []string) []PathHint {
	if strings.TrimSpace(dir) == "" || len(paths) == 0 {
		return nil
	}
	arch, err := LoadArchitecture(dir)
	if err != nil {
		return nil
	}
	relPaths := relativizeHintPaths(dir, paths)
	return ResolvePathHints(arch, relPaths)
}

// FormatPathHintsSummary renders a compact single-line summary for refusal reasons and hook messages.
func FormatPathHintsSummary(hints []PathHint) string {
	if len(hints) == 0 {
		return ""
	}
	parts := make([]string, 0, len(hints))
	for _, h := range hints {
		entry := h.Component
		if len(h.Code) > 0 {
			entry += " [" + strings.Join(h.Code, ", ") + "]"
		}
		if len(h.Tests) > 0 {
			const maxTests = 3
			shown := h.Tests
			suffix := ""
			if len(shown) > maxTests {
				shown = shown[:maxTests]
				suffix = fmt.Sprintf(", +%d", len(h.Tests)-maxTests)
			}
			entry += " (tests: " + strings.Join(shown, ", ") + suffix + ")"
		}
		parts = append(parts, entry)
	}
	return "path_hints: " + strings.Join(parts, "; ")
}

// MatchComponentsForPath returns the IDs of the most specific C4 components matching clean.
func MatchComponentsForPath(components []Component, traceFiles map[string]map[string]struct{}, clean string) []string {
	bestScore := 0
	var owners []string
	for _, comp := range components {
		score := componentMatchScore(comp, traceFiles[comp.ID], clean)
		if score == 0 {
			continue
		}
		if score > bestScore {
			bestScore = score
			owners = []string{comp.ID}
		} else if score == bestScore {
			owners = append(owners, comp.ID)
		}
	}
	return owners
}

func componentMatchScore(comp Component, traceFiles map[string]struct{}, clean string) int {
	best := 0
	for _, rawCode := range comp.Code {
		code := normalizeHintPath(rawCode)
		if code == "" {
			continue
		}
		switch {
		case clean == code:
			if s := 10000 + len(code); s > best {
				best = s
			}
		case strings.HasPrefix(clean, code+"/"):
			if s := 1000 + len(code); s > best {
				best = s
			}
		case strings.HasPrefix(code, clean+"/"):
			if s := 100 + len(clean); s > best {
				best = s
			}
		}
	}
	if _, ok := traceFiles[clean]; ok {
		if s := 10000 + len(clean); s > best {
			best = s
		}
	}
	return best
}

func traceTestsByComponent(traces []Trace) map[string][]string {
	sets := map[string]map[string]struct{}{}
	for _, tr := range traces {
		testFile := normalizeHintPath(traceTestFile(tr.Test))
		if tr.Component == "" || testFile == "" {
			continue
		}
		if sets[tr.Component] == nil {
			sets[tr.Component] = map[string]struct{}{}
		}
		sets[tr.Component][testFile] = struct{}{}
	}
	out := make(map[string][]string, len(sets))
	for id, set := range sets {
		out[id] = sortedMapKeys(set)
	}
	return out
}

func traceFilesByComponent(traces []Trace) map[string]map[string]struct{} {
	out := map[string]map[string]struct{}{}
	for _, tr := range traces {
		if tr.Component == "" {
			continue
		}
		for _, candidate := range []string{tr.File, traceTestFile(tr.Test)} {
			clean := normalizeHintPath(candidate)
			if clean == "" {
				continue
			}
			if out[tr.Component] == nil {
				out[tr.Component] = map[string]struct{}{}
			}
			out[tr.Component][clean] = struct{}{}
		}
	}
	return out
}

func traceTestFile(spec string) string {
	file, _, _ := strings.Cut(strings.TrimSpace(spec), "#")
	return file
}

func relativizeHintPaths(dir string, paths []string) []string {
	absDir, err := filepath.Abs(dir)
	if err != nil {
		absDir = dir
	}
	resolvedDir := absDir
	if eval, evalErr := filepath.EvalSymlinks(absDir); evalErr == nil {
		resolvedDir = eval
	}
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		trimmed := strings.TrimSpace(p)
		if trimmed == "" {
			continue
		}
		if filepath.IsAbs(trimmed) {
			rel, relErr := filepath.Rel(absDir, trimmed)
			if relErr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				if evalPath, eErr := filepath.EvalSymlinks(trimmed); eErr == nil {
					rel, relErr = filepath.Rel(resolvedDir, evalPath)
				} else if evalParent, pErr := filepath.EvalSymlinks(filepath.Dir(trimmed)); pErr == nil {
					rel, relErr = filepath.Rel(resolvedDir, filepath.Join(evalParent, filepath.Base(trimmed)))
				}
			}
			if relErr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				continue
			}
			trimmed = filepath.ToSlash(rel)
		}
		out = append(out, trimmed)
	}
	return out
}

func normalizeHintPath(raw string) string {
	clean := CleanRelPath(raw)
	if clean == "" || clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return ""
	}
	return clean
}

func uniqueCleanPaths(raw []string) []string {
	set := make(map[string]struct{}, len(raw))
	for _, item := range raw {
		if clean := normalizeHintPath(item); clean != "" {
			set[clean] = struct{}{}
		}
	}
	return sortedMapKeys(set)
}

func sortedMapKeys(set map[string]struct{}) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}
