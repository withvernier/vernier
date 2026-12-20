package openspec

import "vernier/internal/openspec/core"

type PathHint = core.PathHint

func LoadArchitecture(dir string) (Architecture, error) {
	return core.LoadArchitecture(dir)
}

func ResolvePathHints(arch Architecture, paths []string) []PathHint {
	return core.ResolvePathHints(arch, paths)
}

func ResolvePathHintsFromDir(dir string, paths []string) []PathHint {
	return core.ResolvePathHintsFromDir(dir, paths)
}

func FormatPathHintsSummary(hints []PathHint) string {
	return core.FormatPathHintsSummary(hints)
}

func matchComponentsForPath(components []Component, traceFiles map[string]map[string]struct{}, clean string) []string {
	return core.MatchComponentsForPath(components, traceFiles, clean)
}
