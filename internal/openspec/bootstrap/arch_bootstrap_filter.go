package bootstrap

import (
	"bytes"
	"cmp"
	"context"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"vernier/internal/langast"
	"vernier/internal/openspec/core"
)

const bootstrapGitTimeout = 5 * time.Second

var (
	bootstrapSkipDirs = map[string]bool{
		"_bmad":             true,
		"node_modules":      true,
		"build":             true,
		"target":            true,
		"dist":              true,
		"vendor":            true,
		"__pycache__":       true,
		"DerivedData":       true,
		"openspec":          true,
		"out":               true,
		"generated-sources": true,
	}
	markerBuildTool = map[string]string{
		"gradlew": "gradle", "build.gradle": "gradle", "build.gradle.kts": "gradle", "settings.gradle": "gradle", "settings.gradle.kts": "gradle",
		"mvnw": "maven", "pom.xml": "maven", "go.mod": "go", "bun.lock": "bun", "bun.lockb": "bun",
		"package.json": "node", "package-lock.json": "node", "yarn.lock": "node", "pnpm-lock.yaml": "node",
		"Package.swift": "swiftpm", "Cargo.toml": "cargo", "Cargo.lock": "cargo", "pyproject.toml": "python", "uv.lock": "python", "poetry.lock": "python",
	}
)

func scanBootstrapRepo(dir string, maxFileLines int) (*bootstrapScan, error) {
	scan := &bootstrapScan{langCounts: map[string]int{}, oversizedFiles: []BootstrapOversizedFile{}}
	matches, _ := filepath.Glob(filepath.Join(dir, "openspec", "specs", "*", "spec.md"))
	for _, m := range matches {
		if n := filepath.Base(filepath.Dir(m)); core.SlugRegex.MatchString(n) {
			scan.existingCaps = append(scan.existingCaps, n)
		}
	}
	files, err := collectBootstrapFiles(dir)
	if err != nil {
		return nil, err
	}
	for _, slash := range files {
		if langast.IsBuildMarker(slash) || markerBuildTool[path.Base(slash)] != "" {
			scan.markers = append(scan.markers, slash)
		}
		lang := langast.DetectByPath(slash)
		if lang == langast.LangUnknown {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(slash)))
		if err != nil {
			return nil, err
		}
		lines := bytes.Count(data, []byte{'\n'})
		if len(data) > 0 && data[len(data)-1] != '\n' {
			lines++
		}
		scan.totalFiles++
		scan.langCounts[string(lang)]++
		if lines > maxFileLines {
			scan.oversizedFiles = append(scan.oversizedFiles, BootstrapOversizedFile{Path: slash, Lines: lines, Language: string(lang)})
		}
		if langast.IsTestPath(slash) {
			scan.testFiles = append(scan.testFiles, slash)
		} else {
			scan.prodFiles = append(scan.prodFiles, slash)
		}
	}
	for _, list := range [][]string{scan.existingCaps, scan.prodFiles, scan.testFiles, scan.markers} {
		slices.Sort(list)
	}
	slices.SortFunc(scan.oversizedFiles, func(a, b BootstrapOversizedFile) int {
		return cmp.Or(cmp.Compare(b.Lines, a.Lines), cmp.Compare(a.Path, b.Path))
	})
	return scan, nil
}

func detectBootstrapStack(scan *bootstrapScan) BootstrapStack {
	tools := map[string]bool{}
	for _, m := range scan.markers {
		if t := markerBuildTool[path.Base(m)]; t != "" {
			tools[t] = true
		}
	}
	return BootstrapStack{
		BuildTools: sortedBoolKeys(tools),
		Markers:    nonNil(slices.Clone(scan.markers)),
		Languages:  nonNil(slices.Sorted(maps.Keys(scan.langCounts))),
	}
}

func collectBootstrapFiles(dir string) ([]string, error) {
	ignore, err := core.LoadCtxIgnore(dir)
	if err != nil {
		return nil, err
	}
	if files, ok := listBootstrapGitFiles(dir, ignore); ok {
		return files, nil
	}
	return walkBootstrapFiles(dir, ignore)
}

func listBootstrapGitFiles(dir string, ignore *core.CtxIgnore) ([]string, bool) {
	inside, err := runBootstrapGit(dir, "rev-parse", "--is-inside-work-tree")
	if err != nil || strings.TrimSpace(string(inside)) != "true" {
		return nil, false
	}
	raw, err := runBootstrapGit(dir, "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	if err != nil {
		return nil, false
	}
	var files []string
	for entry := range bytes.SplitSeq(raw, []byte{0}) {
		if len(entry) == 0 {
			continue
		}
		norm := core.NormalizeIgnorePath(string(entry))
		if norm == "" || isBootstrapExcludedPath(norm, ignore) {
			continue
		}
		info, statErr := os.Lstat(filepath.Join(dir, filepath.FromSlash(norm)))
		if statErr != nil || !info.Mode().IsRegular() {
			continue
		}
		files = append(files, norm)
	}
	slices.Sort(files)
	return slices.Compact(files), true
}

func runBootstrapGit(dir string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), bootstrapGitTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"LC_ALL=C",
		"HOME=" + os.Getenv("HOME"),
		"GIT_TERMINAL_PROMPT=0",
		"GIT_NO_LAZY_FETCH=1",
		"GIT_NO_REPLACE_OBJECTS=1",
		"GIT_OPTIONAL_LOCKS=0",
	}
	return cmd.Output()
}

func walkBootstrapFiles(dir string, ignore *core.CtxIgnore) ([]string, error) {
	var files []string
	err := filepath.WalkDir(dir, func(full string, d fs.DirEntry, werr error) error {
		if werr != nil || full == dir {
			return werr
		}
		rel, err := filepath.Rel(dir, full)
		if err != nil {
			return err
		}
		slash := filepath.ToSlash(rel)
		if d.IsDir() {
			if isBootstrapSkippedDir(d.Name()) || (ignore != nil && ignore.Match(slash, true)) {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || isBootstrapExcludedPath(slash, ignore) {
			return nil
		}
		files = append(files, slash)
		return nil
	})
	if err != nil {
		return nil, err
	}
	slices.Sort(files)
	return files, nil
}

func isBootstrapSkippedDir(segment string) bool {
	if segment == "" || segment == "." || segment == ".." {
		return false
	}
	if strings.HasPrefix(segment, ".") {
		return true
	}
	return langast.IsExcludedDir(segment) || bootstrapSkipDirs[segment]
}

func isBootstrapExcludedPath(relSlash string, ignore *core.CtxIgnore) bool {
	norm := core.NormalizeIgnorePath(relSlash)
	if norm == "" {
		return true
	}
	segs := strings.Split(norm, "/")
	for _, dirSeg := range segs[:len(segs)-1] {
		if isBootstrapSkippedDir(dirSeg) {
			return true
		}
	}
	return ignore != nil && ignore.Match(norm, false)
}
