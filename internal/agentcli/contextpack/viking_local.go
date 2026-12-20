package contextpack

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"vernier/internal/agentcli/deskclient"
	"vernier/internal/hook"
	"vernier/internal/security"
)

func resolveLocalVikingURI(ctx context.Context, uri string) (scope, repoRoot, relPath string, isLocalPrefix bool, err error) {
	decoded, err := decodeVikingURI(uri, "")
	if err != nil {
		return "", "", "", false, err
	}
	rest, ok := strings.CutPrefix(decoded, vernierResourcePrefix+"git/")
	if !ok {
		return "", "", "", false, nil
	}
	projectID, tail, _ := strings.Cut(rest, "/")
	if !strings.HasPrefix(projectID, "local-") {
		return "", "", "", false, nil
	}
	topLevel, err := deskclient.GitResolveTopLevel(ctx, ".")
	if err != nil {
		return "", "", "", true, errors.New("локальное чтение vernier:// доступно только внутри Git-репозитория проекта")
	}
	if !matchesLocalRepoProjectID(ctx, topLevel, projectID) {
		return "", "", "", true, errors.New("доступ к ресурсу vernier:// запрещён: project_id не соответствует текущему репозиторию")
	}
	return vernierResourcePrefix + "git/" + projectID + "/", topLevel, strings.TrimSuffix(tail, "/"), true, nil
}

func matchesLocalRepoProjectID(ctx context.Context, topLevel, projectID string) bool {
	roots := []string{topLevel}
	tCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	gitOut := func(args ...string) string {
		cmd := exec.CommandContext(tCtx, "git", append([]string{"-C", topLevel, "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false"}, args...)...)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "LC_ALL=C", "GIT_TERMINAL_PROMPT=0", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
		raw, _ := cmd.Output()
		return strings.TrimSpace(string(raw))
	}
	if commonDir := gitOut("rev-parse", "--git-common-dir"); commonDir != "" {
		if !filepath.IsAbs(commonDir) {
			commonDir = filepath.Join(topLevel, commonDir)
		}
		if resolved, err := filepath.EvalSymlinks(commonDir); err == nil {
			commonDir = resolved
		}
		if filepath.Base(commonDir) == ".git" {
			if mainRoot := filepath.Dir(commonDir); mainRoot != "" && !slices.Contains(roots, mainRoot) {
				roots = append(roots, mainRoot)
			}
		}
	}
	branches := []string{"main", "master"}
	for line := range strings.SplitSeq(gitOut("for-each-ref", "--format=%(refname:short)", "refs/heads"), "\n") {
		if b := strings.TrimSpace(line); b != "" && !slices.Contains(branches, b) {
			branches = append(branches, b)
		}
	}
	if cur := gitOut("symbolic-ref", "--short", "-q", "HEAD"); cur != "" && !slices.Contains(branches, cur) {
		branches = append(branches, cur)
	}
	for _, r := range roots {
		for _, b := range branches {
			if fmt.Sprintf("local-%x", sha256.Sum256([]byte(r+"\x00"+b))) == projectID {
				return true
			}
		}
	}
	return false
}

const maxLocalVikingReadBytes = 256 << 10

func localVikingResource(ctx context.Context, mode, uri string) (object, bool, error) {
	scope, repoRoot, relPath, isLocal, err := resolveLocalVikingURI(ctx, uri)
	if !isLocal || err != nil {
		return nil, isLocal, err
	}
	canonicalURI := NormalizeResourceURI(uri)
	absRoot, absPath, cleanRel, info, err := resolveSafeLocalVikingPath(repoRoot, relPath)
	if err != nil {
		return nil, true, err
	}
	switch mode {
	case "ls", "tree":
		if !info.IsDir() {
			return nil, true, fmt.Errorf("для режима %s требуется URI каталога", mode)
		}
		entries, err := listLocalVikingEntries(absRoot, absPath, scope, mode == "tree")
		if err != nil {
			return nil, true, err
		}
		return object{"uri": canonicalURI, "scope": scope, "mode": mode, "source": "local", "entries": entries}, true, nil
	case "read":
		if info.IsDir() {
			return nil, true, errors.New("некорректный URI ресурса vernier://resources/: для чтения L2 требуется URI файла")
		}
		content, err := readLocalVikingFile(ctx, absPath, info)
		if err != nil {
			return nil, true, err
		}
		return object{"uri": canonicalURI, "scope": scope, "level": "L2", "mode": mode, "source": "local", "content": content}, true, nil
	default:
		level := "L1"
		if mode == "abstract" {
			level = "L0"
		}
		if info.IsDir() {
			entries, err := listLocalVikingEntries(absRoot, absPath, scope, false)
			if err != nil {
				return nil, true, err
			}
			return object{"uri": canonicalURI, "scope": scope, "level": level, "mode": mode, "source": "local", "content": formatLocalDirTier(cleanRel, entries, mode == "abstract")}, true, nil
		}
		body, err := readLocalVikingFile(ctx, absPath, info)
		if err != nil {
			return nil, true, err
		}
		absText, ovText := formatLocalVikingTiers(cleanRel, body)
		content := ovText
		if mode == "abstract" {
			content = absText
		}
		return object{"uri": canonicalURI, "scope": scope, "level": level, "mode": mode, "source": "local", "content": content}, true, nil
	}
}

func checkLocalVikingRelPath(rel string) error {
	if !fs.ValidPath(rel) {
		return errors.New("некорректный путь ресурса vernier://")
	}
	for seg := range strings.SplitSeq(rel, "/") {
		if seg == "" || seg == "." || seg == ".." || seg == ".git" || seg == ".worktrees" {
			return errors.New("доступ к служебному пути репозитория запрещён")
		}
	}
	lower := strings.ToLower(rel)
	base := path.Base(lower)
	if base == "operator.token" || base == "connector.token" || lower == ".agents/hooks.json" || lower == ".codex/hooks.json" {
		return errors.New("доступ к чувствительному файлу запрещён")
	}
	if _, sensitive := hook.CheckSensitivePath(rel); sensitive {
		return errors.New("доступ к чувствительному файлу запрещён")
	}
	return nil
}

func resolveSafeLocalVikingPath(repoRoot, relPath string) (string, string, string, os.FileInfo, error) {
	absRoot, err := filepath.EvalSymlinks(repoRoot)
	if err != nil {
		return "", "", "", nil, errors.New("не удалось разрешить корень репозитория")
	}
	candidate := absRoot
	if relPath != "" {
		if err := checkLocalVikingRelPath(relPath); err != nil {
			return "", "", "", nil, err
		}
		candidate = filepath.Join(absRoot, filepath.FromSlash(relPath))
	}
	if _, err := os.Lstat(candidate); err != nil {
		return "", "", "", nil, errors.New("ресурс не найден в локальном репозитории")
	}
	resolved, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		return "", "", "", nil, errors.New("не удалось безопасно разрешить путь ресурса")
	}
	rel, err := filepath.Rel(absRoot, resolved)
	if err != nil || !filepath.IsLocal(rel) {
		return "", "", "", nil, errors.New("доступ к пути вне корня репозитория запрещён")
	}
	cleanRel := filepath.ToSlash(rel)
	if cleanRel == "." {
		cleanRel = ""
	} else if err := checkLocalVikingRelPath(cleanRel); err != nil {
		return "", "", "", nil, err
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return "", "", "", nil, errors.New("ресурс недоступен для чтения")
	}
	return absRoot, resolved, cleanRel, info, nil
}

func readLocalVikingFile(ctx context.Context, absPath string, info os.FileInfo) (string, error) {
	if !info.Mode().IsRegular() {
		return "", errors.New("чтение доступно только для обычных файлов")
	}
	f, err := os.Open(absPath)
	if err != nil {
		return "", errors.New("не удалось открыть локальный ресурс")
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxLocalVikingReadBytes+1))
	if err != nil {
		return "", errors.New("не удалось прочитать локальный ресурс")
	}
	truncated := len(raw) > maxLocalVikingReadBytes
	if truncated {
		raw = raw[:maxLocalVikingReadBytes]
		for len(raw) > 0 && !utf8.Valid(raw) {
			raw = raw[:len(raw)-1]
		}
	}
	if bytes.IndexByte(raw, 0) >= 0 || !utf8.Valid(raw) {
		return "", errors.New("бинарные файлы не поддерживаются для текстового чтения vernier://")
	}
	text := string(raw)
	if truncated {
		text += "\n...[truncated]"
	}
	redacted, _, err := security.Redact(ctx, text)
	if err != nil {
		return "", errors.New("не удалось проверить содержимое файла на секреты")
	}
	return redacted, nil
}

func listLocalVikingEntries(absRoot, dirPath, scope string, recursive bool) ([]VikingBrowseEntry, error) {
	const maxTreeDepth, maxTreeNodes = 8, 1000
	entries := []VikingBrowseEntry{}
	var walk func(cur string, depth int) error
	walk = func(cur string, depth int) error {
		items, err := os.ReadDir(cur)
		if err != nil {
			return err
		}
		for _, it := range items {
			if len(entries) >= maxTreeNodes {
				return nil
			}
			full := filepath.Join(cur, it.Name())
			rel, err := filepath.Rel(absRoot, full)
			slash := filepath.ToSlash(rel)
			if err != nil || !filepath.IsLocal(rel) || checkLocalVikingRelPath(slash) != nil || (recursive && it.Name() == "node_modules") {
				continue
			}
			resolved, err := filepath.EvalSymlinks(full)
			if err != nil {
				continue
			}
			resRel, err := filepath.Rel(absRoot, resolved)
			st, stErr := os.Stat(resolved)
			if err != nil || !filepath.IsLocal(resRel) || checkLocalVikingRelPath(filepath.ToSlash(resRel)) != nil || stErr != nil {
				continue
			}
			entryURI := scope + slash
			if st.IsDir() {
				entryURI += "/"
			}
			entries = append(entries, VikingBrowseEntry{URI: entryURI, Name: it.Name(), IsDir: st.IsDir()})
			if recursive && st.IsDir() && depth < maxTreeDepth {
				if err := walk(resolved, depth+1); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err := walk(dirPath, 0); err != nil {
		return nil, errors.New("не удалось прочитать каталог локального репозитория")
	}
	slices.SortFunc(entries, func(a, b VikingBrowseEntry) int { return strings.Compare(a.URI, b.URI) })
	return entries, nil
}

func formatLocalDirTier(cleanRel string, entries []VikingBrowseEntry, isAbstract bool) string {
	label := cleanRel
	if label == "" {
		label = "/"
	}
	header := fmt.Sprintf("Directory %s (%d entries)", label, len(entries))
	if isAbstract || len(entries) == 0 {
		return header
	}
	var b strings.Builder
	b.WriteString(header)
	for _, e := range entries[:min(len(entries), 50)] {
		b.WriteString("\n- " + e.Name)
		if e.IsDir {
			b.WriteByte('/')
		}
	}
	if len(entries) > 50 {
		fmt.Fprintf(&b, "\n... (+%d more)", len(entries)-50)
	}
	return b.String()
}

func formatLocalVikingTiers(relPath, content string) (string, string) {
	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	start := 0
	if len(lines) >= 2 && strings.TrimSpace(lines[0]) == "---" {
		for i := 1; i < min(len(lines), 40); i++ {
			if strings.TrimSpace(lines[i]) == "---" {
				start = i + 1
				break
			}
		}
	}
	var title, first string
	var outline []string
	inFence, sectionLines := false, 0
	for _, raw := range lines[start:] {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			inFence = !inFence
			continue
		}
		if inFence || line == "" || line == "---" || line == "***" {
			continue
		}
		if strings.HasPrefix(line, "#") && strings.Contains(line, " ") {
			if title == "" && strings.HasPrefix(line, "# ") {
				title = strings.TrimSpace(strings.TrimPrefix(line, "# "))
			}
			outline, sectionLines = append(outline, line), 0
			continue
		}
		if first == "" {
			first = line
		}
		if sectionLines < 2 && len(outline) < 40 {
			outline = append(outline, line)
			sectionLines++
		}
	}
	if title == "" {
		title = relPath
	}
	absText := title
	if first != "" && !strings.HasPrefix(strings.ToLower(first), strings.ToLower(title)) {
		absText = title + " — " + first
	} else if first != "" {
		absText = first
	}
	ovText := strings.Join(outline, "\n")
	if ovText == "" {
		ovText = absText
	}
	return excerpt(absText, 280), excerpt(ovText, 2000)
}
