package hook

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode"
)

func isRemovedWorktreePath(root, rel string) bool {
	if !strings.HasPrefix(rel, ".worktrees/") {
		return false
	}
	rest := strings.TrimPrefix(rel, ".worktrees/")
	wtName, _, ok := strings.Cut(rest, "/")
	if !ok || wtName == "" || wtName == "." || wtName == ".." {
		return false
	}
	_, err := os.Stat(filepath.Join(root, ".worktrees", wtName))
	return errors.Is(err, os.ErrNotExist)
}

func validateWorkRoot(workRoot string) (string, error) {
	if strings.TrimSpace(workRoot) == "" {
		return "", errors.New("не задан корень рабочей копии")
	}
	abs, err := filepath.Abs(workRoot)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", fmt.Errorf("не удалось подтвердить корень рабочей копии %q: %w", workRoot, err)
	}
	info, err := os.Lstat(resolved)
	if err != nil || !info.IsDir() {
		return "", fmt.Errorf("корень рабочей копии %q не является каталогом", workRoot)
	}
	return resolved, nil
}

func canonicalWorkRoot(workRoot string) string {
	if r, err := validateWorkRoot(workRoot); err == nil {
		return r
	}
	abs, err := filepath.Abs(workRoot)
	if err != nil {
		return workRoot
	}
	return filepath.Clean(abs)
}

// resolveSafeWorkPath verifies that rawPath stays strictly inside root without symlinks or traversal.
func resolveSafeWorkPath(root, rawPath string) (string, string, error) {
	if strings.TrimSpace(rawPath) == "" || strings.ContainsAny(rawPath, "\x00\r\n\\") {
		return "", "", fmt.Errorf("недопустимый путь %q", rawPath)
	}

	var rel string
	if filepath.IsAbs(rawPath) {
		slashRoot := filepath.ToSlash(root)
		slashRaw := filepath.ToSlash(rawPath)
		var ok bool
		if rel, ok = strings.CutPrefix(slashRaw, slashRoot+"/"); !ok {
			// Also check if the raw absolute path uses a symlinked prefix of root (e.g. /var -> /private/var on macOS).
			if rawAbsRoot, err := filepath.Abs(root); err == nil {
				slashAbsRoot := filepath.ToSlash(rawAbsRoot)
				rel, ok = strings.CutPrefix(slashRaw, slashAbsRoot+"/")
			}
			if !ok {
				// Try resolving parent symlinks only if the prefix itself matches root's un-evaled path.
				if matchedRel, matched := cutSymlinkedRootPrefix(root, rawPath); matched {
					rel, ok = matchedRel, true
				}
			}
			if !ok {
				return "", "", fmt.Errorf("путь %q выходит за пределы рабочей копии", rawPath)
			}
		}
	} else {
		rel = filepath.ToSlash(rawPath)
		rel = strings.TrimPrefix(rel, "./")
	}

	if rel == "" || rel == "." || !fs.ValidPath(rel) {
		return "", "", fmt.Errorf("путь %q выходит за пределы рабочей копии или некорректен", rawPath)
	}

	current := root
	parts := strings.Split(rel, "/")
	for i, part := range parts {
		if part == "" || part == "." || part == ".." || strings.EqualFold(part, ".git") {
			return "", "", fmt.Errorf("недопустимый сегмент пути %q в %q", part, rawPath)
		}
		for _, r := range part {
			if unicode.IsControl(r) {
				return "", "", fmt.Errorf("недопустимый символ в пути %q", rawPath)
			}
		}
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", "", fmt.Errorf("не удалось проверить путь %q: %w", rel, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return "", "", fmt.Errorf("путь %q содержит символическую ссылку", rel)
		}
		if i < len(parts)-1 && !info.IsDir() {
			return "", "", fmt.Errorf("часть пути %q не является каталогом", rel)
		}
	}

	return rel, filepath.Join(root, filepath.FromSlash(rel)), nil
}

// cutSymlinkedRootPrefix handles OS-level root aliases (such as /var -> /private/var)
// without following symlinks inside workRoot itself.
func cutSymlinkedRootPrefix(evalRoot, rawAbs string) (string, bool) {
	parts := strings.Split(filepath.ToSlash(rawAbs), "/")
	prefix := ""
	for i := 1; i < len(parts); i++ {
		prefix += "/" + parts[i]
		resolved, err := filepath.EvalSymlinks(prefix)
		if err != nil {
			continue
		}
		if resolved == evalRoot {
			rest := strings.Join(parts[i+1:], "/")
			if rest != "" {
				return rest, true
			}
			return "", false
		}
	}
	return "", false
}

func sanitizeKey(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	var b strings.Builder
	for _, r := range raw {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		}
	}
	res := b.String()
	if res == "" || len(res) > 48 || res != raw {
		sum := sha256.Sum256([]byte(raw))
		return hex.EncodeToString(sum[:8])
	}
	return res
}

func collectShellSyncTargets(root string, tracked map[string]TrackedFile, explicitTargets, allowedPaths []string, syncAllowedTracked bool, pre map[string]bool) map[string]string {
	canSync := func(rel string) bool {
		return !pre[rel] && (len(allowedPaths) == 0 || pathAllowedByScope(rel, allowedPaths))
	}
	refresh := make(map[string]string)
	addTracked := func(match func(string) bool) {
		for rel := range tracked {
			if match(rel) && canSync(rel) {
				if _, exists := refresh[rel]; !exists {
					refresh[rel] = ""
				}
			}
		}
	}
	for _, raw := range explicitTargets {
		switch trimmed := strings.TrimSpace(raw); {
		case trimmed == "":
		case trimmed == "." || trimmed == "./" || trimmed == "./...":
			addTracked(func(string) bool { return true })
		case strings.HasSuffix(trimmed, "/..."):
			pref := strings.TrimPrefix(strings.TrimSuffix(trimmed, "/..."), "./")
			addTracked(func(rel string) bool { return rel == pref || strings.HasPrefix(rel, pref+"/") })
		case strings.ContainsAny(trimmed, "*?["):
			pat := strings.TrimPrefix(filepath.ToSlash(trimmed), "./")
			addTracked(func(rel string) bool {
				if ok, _ := path.Match(pat, rel); ok {
					return true
				}
				before, _, hasDouble := strings.Cut(pat, "**")
				pref := strings.TrimSuffix(before, "/")
				return hasDouble && (pref == "" || rel == pref || strings.HasPrefix(rel, pref+"/"))
			})
		default:
			rel, abs, err := resolveSafeWorkPath(root, trimmed)
			if err != nil || !canSync(rel) {
				continue
			}
			if info, statErr := os.Lstat(abs); statErr == nil && info.IsDir() {
				addTracked(func(tRel string) bool { return tRel == rel || strings.HasPrefix(tRel, rel+"/") })
			} else {
				refresh[rel] = abs
			}
		}
	}
	if syncAllowedTracked {
		if len(allowedPaths) > 0 {
			addTracked(func(rel string) bool { return pathAllowedByScope(rel, allowedPaths) })
		} else {
			addTracked(func(string) bool { return true })
		}
	}
	return refresh
}
