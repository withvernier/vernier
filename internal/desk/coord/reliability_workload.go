package coord

import (
	"path"
	"strings"

	"vernier/internal/desk/riskpath"
	"vernier/internal/langast"
)

const (
	ReliabilityUnknown = "unknown"
	ReliabilityMixed   = "mixed"

	ReliabilityDiffSmall  = "small"
	ReliabilityDiffMedium = "medium"
	ReliabilityDiffLarge  = "large"
)

// ReliabilityWorkload is shared by historical observations and recommendation queries.
type ReliabilityWorkload struct {
	Subsystem string `json:"subsystem"`
	Language  string `json:"language"`
	TaskKind  string `json:"task_kind"`
	DiffSize  string `json:"diff_size"`
}

// ClassifyReliabilityWorkload uses repository-relative paths (typically the plan
// scope) and explicit leading title markers. Measured lines are additions plus
// deletions: small is 0–50, medium is 51–200, and large is 201 or more.
// Pass nil when the diff has no complete line measurement.
func ClassifyReliabilityWorkload(paths []string, title string, measuredLines *int) ReliabilityWorkload {
	var subsystem, language string
	for _, p := range riskpath.Normalize(paths) {
		subsystem = combineReliabilityClasses(subsystem, reliabilitySubsystem(p))
		language = combineReliabilityClasses(language, reliabilityLanguage(p))
	}
	size := ReliabilityUnknown
	switch {
	case measuredLines == nil || *measuredLines < 0:
	case *measuredLines <= 50:
		size = ReliabilityDiffSmall
	case *measuredLines <= 200:
		size = ReliabilityDiffMedium
	default:
		size = ReliabilityDiffLarge
	}
	return ReliabilityWorkload{
		Subsystem: subsystem,
		Language:  language,
		TaskKind:  reliabilityTaskKind(title),
		DiffSize:  size,
	}.normalized()
}

func (w ReliabilityWorkload) normalized() ReliabilityWorkload {
	return ReliabilityWorkload{
		Subsystem: reliabilityClass(w.Subsystem),
		Language:  reliabilityClass(w.Language),
		TaskKind:  reliabilityClass(w.TaskKind),
		DiffSize:  reliabilityClass(w.DiffSize),
	}
}

func reliabilityClass(value string) string {
	if value == "" {
		return ReliabilityUnknown
	}
	return value
}

// A scope containing both classified and unclassified paths is also mixed.
func combineReliabilityClasses(current, next string) string {
	if current == "" || current == next {
		return next
	}
	return ReliabilityMixed
}

func reliabilitySubsystem(p string) string {
	root, rest, nested := strings.Cut(p, "/")
	switch root {
	case "internal", "cmd":
		if nested {
			component, _, _ := strings.Cut(rest, "/")
			return root + "/" + component
		}
	case "docs", "docs-site":
		return "docs"
	case "web", "macos", "openspec", "scripts", "deploy", ".github", ".vernier", "skills", "e2e":
		return root
	}
	return ReliabilityUnknown
}

func reliabilityLanguage(p string) string {
	switch lang := langast.DetectByPath(p); lang {
	case langast.LangTSX:
		return string(langast.LangTS)
	case langast.LangJSX:
		return string(langast.LangJS)
	case langast.LangUnknown:
		switch path.Ext(strings.ToLower(p)) {
		case ".md", ".mdx":
			return "markdown"
		case ".yaml", ".yml":
			return "yaml"
		case ".sh", ".bash", ".zsh":
			return "shell"
		case ".sql", ".json", ".css", ".html":
			return strings.TrimPrefix(path.Ext(strings.ToLower(p)), ".")
		}
		return ReliabilityUnknown
	default:
		return string(lang)
	}
}

// Recognize leading [kind] markers and Conventional Commit-style
// kind(scope): or kind!: prefixes. Free text carries no task kind.
func reliabilityTaskKind(title string) string {
	var kind string
	rest := strings.ToLower(strings.TrimSpace(title))
	for strings.HasPrefix(rest, "[") {
		marker, after, ok := strings.Cut(rest[1:], "]")
		if !ok {
			break
		}
		if next := taskKindMarker(strings.TrimSpace(marker)); next != "" {
			kind = combineReliabilityClasses(kind, next)
		}
		rest = strings.TrimSpace(after)
	}
	if prefix, _, ok := strings.Cut(rest, ":"); ok {
		prefix = strings.TrimSuffix(prefix, "!")
		if marker, scope, scoped := strings.Cut(prefix, "("); scoped && strings.HasSuffix(scope, ")") {
			prefix = marker
		}
		if next := taskKindMarker(prefix); next != "" {
			kind = combineReliabilityClasses(kind, next)
		}
	}
	return reliabilityClass(kind)
}

func taskKindMarker(marker string) string {
	switch marker {
	case "feat", "feature":
		return "feature"
	case "fix", "bug", "bugfix":
		return "fix"
	case "docs", "documentation":
		return "docs"
	case "test", "tests":
		return "test"
	case "refactor", "perf", "build", "ci", "chore", "revert", "research":
		return marker
	}
	return ""
}
