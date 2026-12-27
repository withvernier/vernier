package preflight

import (
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

type repoWalkError struct {
	path string
	err  error
}

type repoTreeIndex struct {
	files       map[string]struct{}
	dirs        map[string]struct{}
	dirFiles    map[string][]string
	filesByBase map[string][]string
	allFiles    []string
	allDirs     []string
	walkErrors  []repoWalkError
}

func scanRepoTree(repoDir string) *repoTreeIndex {
	idx := &repoTreeIndex{
		files:       make(map[string]struct{}),
		dirs:        make(map[string]struct{}),
		dirFiles:    make(map[string][]string),
		filesByBase: make(map[string][]string),
	}
	walkErr := filepath.WalkDir(repoDir, func(full string, d fs.DirEntry, err error) error {
		if err != nil {
			if full != repoDir && shouldSkipPreflightDir(filepath.Base(full)) {
				if d != nil && d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			relPath := full
			if rel, relErr := filepath.Rel(repoDir, full); relErr == nil && rel != "." && rel != "" {
				relPath = filepath.ToSlash(rel)
			}
			idx.walkErrors = append(idx.walkErrors, repoWalkError{path: relPath, err: err})
			if full == repoDir {
				return err
			}
			return nil
		}
		if full == repoDir {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if shouldSkipPreflightDir(name) {
				return filepath.SkipDir
			}
			rel, relErr := filepath.Rel(repoDir, full)
			if relErr == nil {
				slash := filepath.ToSlash(rel)
				idx.dirs[slash] = struct{}{}
				idx.allDirs = append(idx.allDirs, slash)
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		rel, relErr := filepath.Rel(repoDir, full)
		if relErr != nil {
			return nil
		}
		slash := filepath.ToSlash(rel)
		idx.files[slash] = struct{}{}
		idx.allFiles = append(idx.allFiles, slash)
		dir := path.Dir(slash)
		idx.dirFiles[dir] = append(idx.dirFiles[dir], slash)
		base := strings.ToLower(path.Base(slash))
		idx.filesByBase[base] = append(idx.filesByBase[base], slash)
		return nil
	})
	if walkErr != nil && len(idx.walkErrors) == 0 {
		idx.walkErrors = append(idx.walkErrors, repoWalkError{path: repoDir, err: walkErr})
	}
	return idx
}

func (idx *repoTreeIndex) walkWarnings() []PlanPreflightWarning {
	if idx == nil || len(idx.walkErrors) == 0 {
		return nil
	}
	first := idx.walkErrors[0]
	msg := fmt.Sprintf("Предпроверка плана неполная: ошибка чтения каталога %s (%v)", first.path, first.err)
	if len(idx.walkErrors) > 1 {
		msg = fmt.Sprintf("Предпроверка плана неполная: ошибка чтения каталога %s (%v) и ещё %d ошибок обхода", first.path, first.err, len(idx.walkErrors)-1)
	}
	return []PlanPreflightWarning{{
		Code:       PreflightIncompleteCode,
		Path:       first.path,
		Message:    msg,
		Suggestion: "проверьте права доступа и целостность каталогов репозитория перед планированием",
	}}
}

func shouldSkipPreflightDir(name string) bool {
	switch name {
	case ".git", ".worktrees", "node_modules", "vendor", "dist", "build", ".next", "target":
		return true
	default:
		return false
	}
}

func normalizePreflightPath(raw string) (clean string, isDir bool) {
	trimmed := strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/"))
	isDir = strings.HasSuffix(trimmed, "/")
	clean = strings.TrimPrefix(path.Clean(strings.TrimSuffix(trimmed, "/")), "./")
	if clean == "." || clean == "" || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", false
	}
	return clean, isDir
}

func checkGhostPathTypos(idx *repoTreeIndex, parts []PlanPreflightPart) []PlanPreflightWarning {
	var warnings []PlanPreflightWarning
	for _, part := range parts {
		seen := make(map[string]bool, len(part.Paths))
		for _, raw := range part.Paths {
			clean, isDir := normalizePreflightPath(raw)
			if clean == "" || seen[raw] {
				continue
			}
			seen[raw] = true
			if isDir {
				if _, ok := idx.dirs[clean]; ok {
					continue
				}
				cands := findSimilarDirs(idx, clean)
				if len(cands) > 0 {
					warnings = append(warnings, PlanPreflightWarning{
						Code:       "ghost_path_typo",
						Part:       part.Part,
						Path:       raw,
						Candidates: cands,
						Message:    fmt.Sprintf("Проверка путей: каталог %s отсутствует в HEAD; похожие пути: %s", raw, strings.Join(cands, ", ")),
						Suggestion: fmt.Sprintf("проверьте опечатку в %s; возможно имелось в виду %s", raw, cands[0]),
					})
				}
				continue
			}
			if _, ok := idx.files[clean]; ok {
				continue
			}
			if _, ok := idx.dirs[clean]; ok {
				suggested := clean + "/"
				warnings = append(warnings, PlanPreflightWarning{
					Code:       DirectoryMissingTrailingSlashCode,
					Part:       part.Part,
					Path:       raw,
					Candidates: []string{suggested},
					Message:    fmt.Sprintf("Проверка путей: путь %s указывает на существующий каталог без завершающего '/' — без '/' запись файлов внутри каталога будет отклонена", raw),
					Suggestion: fmt.Sprintf("добавьте завершающий '/' (%s) в -path плана или перечислите конкретные файлы внутри каталога", suggested),
				})
				continue
			}
			cands := findSimilarFiles(idx, clean)
			if len(cands) > 0 {
				warnings = append(warnings, PlanPreflightWarning{
					Code:       "ghost_path_typo",
					Part:       part.Part,
					Path:       raw,
					Candidates: cands,
					Message:    fmt.Sprintf("Проверка путей: путь %s отсутствует в HEAD; похожие файлы: %s", raw, strings.Join(cands, ", ")),
					Suggestion: fmt.Sprintf("проверьте опечатку в %s; возможно имелось в виду %s", raw, cands[0]),
				})
			}
		}
	}
	return warnings
}

var genericBasenames = map[string]bool{
	"main.go": true, "doc.go": true, "types.go": true, "util.go": true, "utils.go": true,
	"init.go": true, "index.ts": true, "index.tsx": true, "index.js": true, "readme.md": true,
}

type scoredCandidate struct {
	path  string
	score int
}

func findSimilarFiles(idx *repoTreeIndex, clean string) []string {
	dir := path.Dir(clean)
	base := path.Base(clean)
	baseLower := strings.ToLower(base)
	stem := strings.TrimSuffix(baseLower, strings.ToLower(path.Ext(baseLower)))
	_, parentExists := idx.dirs[dir]
	if dir == "." {
		parentExists = true
	}

	var scored []scoredCandidate
	added := make(map[string]bool)
	addCand := func(p string, score int) {
		if added[p] {
			return
		}
		added[p] = true
		scored = append(scored, scoredCandidate{path: p, score: score})
	}

	// 1. Suffix match (e.g. desk/work.go -> internal/desk/work.go)
	suffix := "/" + strings.ToLower(clean)
	for _, f := range idx.allFiles {
		if strings.HasSuffix(strings.ToLower(f), suffix) {
			addCand(f, 1)
		}
	}

	// 2. Same-directory basename/stem Levenshtein match
	if parentExists && len(stem) >= 4 {
		for _, f := range idx.dirFiles[dir] {
			fBase := strings.ToLower(path.Base(f))
			fStem := strings.TrimSuffix(fBase, strings.ToLower(path.Ext(fBase)))
			dBase := levenshteinDistance(baseLower, fBase)
			dStem := levenshteinDistance(stem, fStem)
			if dBase <= 2 || (dStem <= 2 && strings.EqualFold(path.Ext(base), path.Ext(f))) {
				addCand(f, 10+min(dBase, dStem))
			}
		}
	}

	// 3. Exact basename in another directory when parent dir does not exist (directory typo)
	// or when basename is non-generic and unique/rare with similar directory.
	if matches := idx.filesByBase[baseLower]; len(matches) > 0 && !genericBasenames[baseLower] {
		for _, f := range matches {
			fDir := path.Dir(f)
			dirDist := levenshteinDistance(strings.ToLower(dir), strings.ToLower(fDir))
			if !parentExists {
				addCand(f, 20+dirDist)
			} else if len(matches) <= 3 && dirDist <= 3 {
				addCand(f, 25+dirDist)
			}
		}
	}

	// 4. Parent directory does not exist: check full-path edit distance <= 3.
	if !parentExists && len(scored) == 0 {
		cleanLower := strings.ToLower(clean)
		for _, f := range idx.allFiles {
			if absInt(len(f)-len(cleanLower)) > 3 {
				continue
			}
			if d := levenshteinDistance(cleanLower, strings.ToLower(f)); d <= 3 {
				addCand(f, 30+d)
			}
		}
	}

	return topCandidates(scored, 3)
}

func findSimilarDirs(idx *repoTreeIndex, clean string) []string {
	cleanLower := strings.ToLower(clean)
	suffix := "/" + cleanLower
	var scored []scoredCandidate
	for _, d := range idx.allDirs {
		dLower := strings.ToLower(d)
		if strings.HasSuffix(dLower, suffix) {
			scored = append(scored, scoredCandidate{path: d + "/", score: 1})
			continue
		}
		if absInt(len(dLower)-len(cleanLower)) <= 2 {
			if dist := levenshteinDistance(cleanLower, dLower); dist <= 2 {
				scored = append(scored, scoredCandidate{path: d + "/", score: 10 + dist})
			}
		}
	}
	return topCandidates(scored, 3)
}

func topCandidates(scored []scoredCandidate, limit int) []string {
	if len(scored) == 0 {
		return nil
	}
	slices.SortFunc(scored, func(a, b scoredCandidate) int {
		if a.score != b.score {
			return a.score - b.score
		}
		return strings.Compare(a.path, b.path)
	})
	if len(scored) > limit {
		scored = scored[:limit]
	}
	out := make([]string, len(scored))
	for i, c := range scored {
		out[i] = c.path
	}
	return out
}

func levenshteinDistance(a, b string) int {
	return LevenshteinDistance([]rune(a), []rune(b))
}

// LevenshteinDistance counts rune insertions, deletions and substitutions.
func LevenshteinDistance(ar, br []rune) int {
	la, lb := len(ar), len(br)
	if la == 0 {
		return lb
	}
	if lb == 0 {
		return la
	}
	prev := make([]int, lb+1)
	curr := make([]int, lb+1)
	for j := 0; j <= lb; j++ {
		prev[j] = j
	}
	for i := 1; i <= la; i++ {
		curr[0] = i
		for j := 1; j <= lb; j++ {
			cost := 1
			if ar[i-1] == br[j-1] {
				cost = 0
			}
			curr[j] = min(prev[j]+1, curr[j-1]+1, prev[j-1]+cost)
		}
		prev, curr = curr, prev
	}
	return prev[lb]
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

type preflightPathEntry struct {
	raw   string
	clean string
	isDir bool
}

func checkSharedDirectoryReservations(idx *repoTreeIndex, parts []PlanPreflightPart) []PlanPreflightWarning {
	if len(parts) < 2 {
		return nil
	}
	parsed := make([][]preflightPathEntry, len(parts))
	for i, part := range parts {
		entries := make([]preflightPathEntry, 0, len(part.Paths))
		for _, raw := range part.Paths {
			clean, hasSlash := normalizePreflightPath(raw)
			if clean == "" {
				continue
			}
			_, existsDir := idx.dirs[clean]
			entries = append(entries, preflightPathEntry{
				raw:   raw,
				clean: clean,
				isDir: hasSlash || existsDir,
			})
		}
		parsed[i] = entries
	}
	var warnings []PlanPreflightWarning
	for i, part := range parts {
		seenDir := make(map[string]bool)
		for _, entry := range parsed[i] {
			if !entry.isDir || seenDir[entry.clean] {
				continue
			}
			seenDir[entry.clean] = true
			overlaps := overlappingPartsForDir(entry.clean, i, parts, parsed)
			if len(overlaps) == 0 {
				continue
			}
			dirLabel := entry.clean + "/"
			warnings = append(warnings, PlanPreflightWarning{
				Code:       "shared_directory_reservation",
				Part:       part.Part,
				Path:       entry.raw,
				Overlaps:   overlaps,
				Message:    fmt.Sprintf("Резервирование общего каталога %s пересекается с частями %s и сериализует их в графе конфликтов", entry.raw, strings.Join(overlaps, ", ")),
				Suggestion: fmt.Sprintf("укажите раздельные пути файлов (например %sa.go и %sb.go), если целевые файлы известны и не пересекаются, чтобы разрешить параллельное выполнение", dirLabel, dirLabel),
			})
		}
	}
	return warnings
}

func overlappingPartsForDir(cleanDir string, selfIdx int, parts []PlanPreflightPart, parsed [][]preflightPathEntry) []string {
	var overlaps []string
	prefix := cleanDir + "/"
	for j, other := range parts {
		if j == selfIdx {
			continue
		}
		if partEntriesOverlapDir(cleanDir, prefix, parsed[j]) {
			overlaps = append(overlaps, other.Part)
		}
	}
	if len(overlaps) == 0 {
		return nil
	}
	slices.Sort(overlaps)
	return slices.Compact(overlaps)
}

func partEntriesOverlapDir(cleanDir, prefix string, entries []preflightPathEntry) bool {
	for _, entry := range entries {
		if entry.clean == cleanDir || strings.HasPrefix(entry.clean, prefix) {
			return true
		}
		if entry.isDir && strings.HasPrefix(cleanDir, entry.clean+"/") {
			return true
		}
	}
	return false
}

const (
	broadDirMinFiles   = 25
	broadDirMinSubDirs = 3
)

var broadUmbrellaDirs = map[string]bool{
	"internal": true, "cmd": true, "pkg": true,
	"web": true, "web/src": true, "src": true,
	"app": true, "apps": true, "packages": true,
	"services": true, "libs": true, "lib": true,
	"openspec": true, "docs": true,
}

func isRepoRootScope(raw string) bool {
	trimmed := strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/"))
	return trimmed == "." || trimmed == "./" || trimmed == "/"
}

func dirScopeStats(idx *repoTreeIndex, clean string) (fileCount, subDirCount int) {
	if idx == nil || clean == "" {
		return 0, 0
	}
	prefix := clean + "/"
	for _, f := range idx.allFiles {
		if strings.HasPrefix(f, prefix) {
			fileCount++
		}
	}
	for _, d := range idx.allDirs {
		if strings.HasPrefix(d, prefix) {
			subDirCount++
		}
	}
	return fileCount, subDirCount
}

func checkOverlyBroadDirectoryScopes(idx *repoTreeIndex, parts []PlanPreflightPart) []PlanPreflightWarning {
	var warnings []PlanPreflightWarning
	for _, part := range parts {
		seen := make(map[string]bool, len(part.Paths))
		for _, raw := range part.Paths {
			if isRepoRootScope(raw) {
				if seen["."] {
					continue
				}
				seen["."] = true
				fileCount := 0
				if idx != nil {
					fileCount = len(idx.allFiles)
				}
				warnings = append(warnings, PlanPreflightWarning{
					Code:       OverlyBroadDirectoryScopeCode,
					Part:       part.Part,
					Path:       raw,
					FileCount:  fileCount,
					Message:    fmt.Sprintf("Проверка путей: путь %s охватывает корень репозитория — слишком широкий scope блокирует параллельные части и ослабляет контроль записи", raw),
					Suggestion: "укажите конкретные целевые файлы или узкие листовые пакеты вместо корня репозитория",
				})
				continue
			}

			clean, hasSlash := normalizePreflightPath(raw)
			if clean == "" || seen[clean] {
				continue
			}
			existsDir := idx != nil && hasIndexedDir(idx, clean)
			if !hasSlash && !existsDir {
				continue
			}

			lower := strings.ToLower(clean)
			isUmbrella := broadUmbrellaDirs[lower]
			fileCount, subDirCount := dirScopeStats(idx, clean)
			isStructurallyBroad := fileCount >= broadDirMinFiles && subDirCount >= broadDirMinSubDirs
			if !isUmbrella && !isStructurallyBroad {
				continue
			}
			seen[clean] = true

			msg := fmt.Sprintf("Проверка путей: каталог %s слишком широкий (корневой каталог-зонтик) — блокирует параллельное выполнение и размывает границы записи", raw)
			if isStructurallyBroad {
				msg = fmt.Sprintf("Проверка путей: каталог %s слишком широкий (%d файлов в %d подкаталогах) — блокирует параллельное выполнение и размывает границы записи", raw, fileCount, subDirCount)
			} else if fileCount > 0 {
				msg = fmt.Sprintf("Проверка путей: каталог %s слишком широкий (корневой каталог-зонтик, %d файлов) — блокирует параллельное выполнение и размывает границы записи", raw, fileCount)
			}
			warnings = append(warnings, PlanPreflightWarning{
				Code:       OverlyBroadDirectoryScopeCode,
				Part:       part.Part,
				Path:       raw,
				FileCount:  fileCount,
				Message:    msg,
				Suggestion: fmt.Sprintf("сузьте %s до конкретных файлов или узкого листового каталога пакета (например %s/<pkg>/...)", raw, clean),
			})
		}
	}
	return warnings
}

func hasIndexedDir(idx *repoTreeIndex, clean string) bool {
	_, ok := idx.dirs[clean]
	return ok
}
