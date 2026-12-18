//go:build pagesgen

package pagesgen

import (
	"fmt"
	"path"
	"strings"
)

func rewriteMarkdownForVitePress(md, srcRepoRel string, lctx LinkContext) string {
	return rewriteMarkdownForVitePressLocale(md, srcRepoRel, "", lctx)
}

func rewriteMarkdownForVitePressLocale(md, srcRepoRel, localePrefix string, lctx LinkContext) string {
	lines := strings.Split(strings.ReplaceAll(md, "\r\n", "\n"), "\n")
	out := make([]string, len(lines))
	inFence := false
	var fenceChar byte
	fenceLen := 0

	for i, line := range lines {
		trim := strings.TrimSpace(line)
		if !inFence {
			if fc, fl, ok := parseFenceStart(trim); ok {
				inFence = true
				fenceChar = fc
				fenceLen = fl
				out[i] = line
				continue
			}
			rewritten := rewriteLineLinksVitePressLocale(line, srcRepoRel, localePrefix, lctx)
			out[i] = escapeVueTagsOutsideCodeLine(rewritten)
		} else {
			out[i] = line
			if isFenceEnd(trim, fenceChar, fenceLen) {
				inFence = false
			}
		}
	}
	return strings.Join(out, "\n")
}

func parseFenceStart(trim string) (byte, int, bool) {
	if len(trim) < 3 {
		return 0, 0, false
	}
	ch := trim[0]
	if ch != '`' && ch != '~' {
		return 0, 0, false
	}
	n := 0
	for n < len(trim) && trim[n] == ch {
		n++
	}
	if n < 3 {
		return 0, 0, false
	}
	return ch, n, true
}

func isFenceEnd(trim string, fenceChar byte, fenceLen int) bool {
	if len(trim) < fenceLen {
		return false
	}
	for i := 0; i < len(trim); i++ {
		if trim[i] != fenceChar {
			return false
		}
	}
	return true
}

func rewriteLineLinksVitePress(line, srcRepoRel string, lctx LinkContext) string {
	return rewriteLineLinksVitePressLocale(line, srcRepoRel, "", lctx)
}

func rewriteLineLinksVitePressLocale(line, srcRepoRel, localePrefix string, lctx LinkContext) string {
	var b strings.Builder
	i := 0
	for i < len(line) {
		if line[i] == '`' {
			end := consumeInlineCodeSpan(line, i)
			b.WriteString(line[i:end])
			i = end
			continue
		}
		if line[i] == '[' && (i == 0 || (line[i-1] != '\\' && line[i-1] != '!')) {
			labelEnd := findClosingBracket(line, i+1)
			if labelEnd > i && labelEnd+1 < len(line) && line[labelEnd+1] == '(' {
				urlEnd := strings.IndexByte(line[labelEnd+2:], ')')
				if urlEnd >= 0 {
					rawURL := line[labelEnd+2 : labelEnd+2+urlEnd]
					if !strings.ContainsAny(rawURL, " \t") {
						label := line[i+1 : labelEnd]
						rewritten := rewriteLinkVitePressLocale(rawURL, srcRepoRel, localePrefix, lctx)
						b.WriteByte('[')
						b.WriteString(label)
						b.WriteString("](")
						b.WriteString(rewritten)
						b.WriteByte(')')
						i = labelEnd + 2 + urlEnd + 1
						continue
					}
				}
			}
		}
		b.WriteByte(line[i])
		i++
	}
	return b.String()
}

func consumeInlineCodeSpan(s string, start int) int {
	ticks := 0
	for start+ticks < len(s) && s[start+ticks] == '`' {
		ticks++
	}
	delim := s[start : start+ticks]
	rest := s[start+ticks:]
	idx := strings.Index(rest, delim)
	if idx < 0 {
		return start + ticks
	}
	return start + ticks + idx + ticks
}

func findClosingBracket(s string, start int) int {
	depth := 1
	i := start
	for i < len(s) {
		if s[i] == '\\' && i+1 < len(s) {
			i += 2
			continue
		}
		if s[i] == '`' {
			i = consumeInlineCodeSpan(s, i)
			continue
		}
		if s[i] == '[' {
			depth++
		} else if s[i] == ']' {
			depth--
			if depth == 0 {
				return i
			}
		}
		i++
	}
	return -1
}

func isVitePressPortalRoute(target string) bool {
	if target == "/" {
		return true
	}
	for _, prefix := range []string{
		"/guide/", "/concepts/", "/research/", "/architecture/",
		"/specs/", "/adr/", "/dev/",
		"/ru/", "/zh/", "/ja/", "/de/", "/es/", "/fr/", "/ko/", "/pt/",
	} {
		if strings.HasPrefix(target, prefix) || target == strings.TrimSuffix(prefix, "/") {
			return true
		}
	}
	return false
}

func localizeVitePressRoute(route, localePrefix string) string {
	if localePrefix == "" || strings.HasPrefix(route, localePrefix+"/") || route == localePrefix {
		return route
	}
	if route == "/" {
		return localePrefix + "/"
	}
	if strings.HasPrefix(route, "/guide/") || route == "/guide" ||
		strings.HasPrefix(route, "/concepts/") || route == "/concepts" {
		return localePrefix + route
	}
	return route
}

func resolveADRID(base string, lctx LinkContext) (string, bool) {
	if id, ok := lctx.ADRByFile[base]; ok {
		return id, true
	}
	candidate := strings.TrimSuffix(base, ".md")
	if adrIDRe.MatchString(candidate) && len(candidate) == len("ADR-0000") {
		for _, id := range lctx.ADRByFile {
			if id == candidate {
				return id, true
			}
		}
	}
	return "", false
}

func rewriteLinkVitePress(rawURL, srcRepoRel string, lctx LinkContext) string {
	return rewriteLinkVitePressLocale(rawURL, srcRepoRel, "", lctx)
}

func rewriteLinkVitePressLocale(rawURL, srcRepoRel, localePrefix string, lctx LinkContext) string {
	u := strings.TrimSpace(rawURL)
	if u == "" || strings.HasPrefix(u, "#") || strings.HasPrefix(u, "mailto:") ||
		strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://") {
		return u
	}

	target := u
	frag := ""
	if hash := strings.IndexByte(u, '#'); hash >= 0 {
		target = u[:hash]
		frag = u[hash:]
	}

	if isVitePressPortalRoute(target) {
		return localizeVitePressRoute(target, localePrefix) + frag
	}

	var resolved string
	if strings.HasPrefix(target, "/") {
		resolved = path.Clean(strings.TrimPrefix(target, "/"))
	} else {
		srcDir := path.Dir(srcRepoRel)
		if srcDir == "." {
			srcDir = ""
		}
		resolved = path.Clean(path.Join(srcDir, target))
	}
	resolved = strings.TrimPrefix(resolved, "./")

	switch resolved {
	case "README.md":
		return localizeVitePressRoute("/", localePrefix) + frag
	case "README.ru.md":
		return "/ru/" + frag
	case "docs/adr", "docs/adr/README.md":
		return "/adr/" + frag
	case "openspec/architecture.yaml", "docs/c4.md", "docs/architecture", "docs/architecture/c4.md":
		return "/architecture/" + frag
	case "openspec", "openspec/README.md", "openspec/specs":
		return "/specs/" + frag
	case "docs/agent.md":
		return localizeVitePressRoute("/guide/cli", localePrefix) + frag
	case "CHANGELOG.md":
		return localizeVitePressRoute("/guide/downloads", localePrefix) + frag
	}

	if route, ok := portalRouteForRepoPath(resolved); ok {
		return localizeVitePressRoute(route, localePrefix) + frag
	}

	if strings.HasPrefix(resolved, "docs/adr/") {
		base := path.Base(resolved)
		if id, ok := resolveADRID(base, lctx); ok {
			return "/adr/" + id + frag
		}
	}

	if strings.HasPrefix(resolved, "openspec/specs/") {
		parts := strings.Split(resolved, "/")
		if len(parts) == 3 && lctx.SpecSet[parts[2]] {
			return "/specs/" + parts[2] + frag
		}
		if len(parts) == 4 && parts[3] == "spec.md" && lctx.SpecSet[parts[2]] {
			return "/specs/" + parts[2] + frag
		}
	}

	cleanRepoPath := strings.TrimPrefix(resolved, "/")
	for strings.HasPrefix(cleanRepoPath, "../") {
		cleanRepoPath = strings.TrimPrefix(cleanRepoPath, "../")
	}
	return fmt.Sprintf("https://github.com/%s/blob/main/%s%s", lctx.GitHubRepo, cleanRepoPath, frag)
}

// EscapeVueTagsOutsideCode escapes HTML-like placeholder tags (e.g. <thought>, <dir>, <cmd>)
// outside fenced code blocks and inline code spans so VitePress's Vue template compiler never fails.
func EscapeVueTagsOutsideCode(md string) string {
	lines := strings.Split(strings.ReplaceAll(md, "\r\n", "\n"), "\n")
	out := make([]string, len(lines))
	inFence := false
	var fenceChar byte
	fenceLen := 0

	for i, line := range lines {
		trim := strings.TrimSpace(line)
		if !inFence {
			if fc, fl, ok := parseFenceStart(trim); ok {
				inFence = true
				fenceChar = fc
				fenceLen = fl
				out[i] = line
				continue
			}
			out[i] = escapeVueTagsOutsideCodeLine(line)
		} else {
			out[i] = line
			if isFenceEnd(trim, fenceChar, fenceLen) {
				inFence = false
			}
		}
	}
	return strings.Join(out, "\n")
}

func escapeVueTagsOutsideCodeLine(line string) string {
	var b strings.Builder
	i := 0
	segStart := 0
	flush := func(end int) {
		if end > segStart {
			b.WriteString(escapeVueTagsSegment(line[segStart:end]))
		}
	}
	for i < len(line) {
		if line[i] == '`' {
			flush(i)
			end := consumeInlineCodeSpan(line, i)
			b.WriteString(line[i:end])
			i = end
			segStart = i
			continue
		}
		i++
	}
	flush(len(line))
	return b.String()
}

func escapeVueTagsSegment(seg string) string {
	out := vueTagRe.ReplaceAllStringFunc(seg, func(match string) string {
		m := vueTagRe.FindStringSubmatch(match)
		if len(m) != 4 {
			return match
		}
		inner := strings.TrimSpace(match[1 : len(match)-1])
		if strings.HasPrefix(inner, "http://") || strings.HasPrefix(inner, "https://") || strings.HasPrefix(inner, "mailto:") {
			return match
		}
		tagName := m[2]
		if allowedVueTags[tagName] {
			return match
		}
		return "&lt;" + match[1:len(match)-1] + "&gt;"
	})
	out = strings.ReplaceAll(out, "{{", "&#123;&#123;")
	out = strings.ReplaceAll(out, "}}", "&#125;&#125;")
	return out
}
