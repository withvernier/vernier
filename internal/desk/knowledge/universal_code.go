package knowledge

import (
	"context"
	"path"
	"strconv"
	"strings"
	"unicode/utf8"
)

var universalGitGrepPathspecs = []string{
	":(icase)*.go",
	":(icase)*.ts",
	":(icase)*.tsx",
	":(icase)*.js",
	":(icase)*.jsx",
	":(icase)*.mjs",
	":(icase)*.cjs",
	":(icase)*.swift",
	":(icase)*.py",
	":(icase)*.java",
	":(icase)*.kt",
	":(icase)*.rs",
	":(icase)*.sql",
	":(icase)*.sh",
	":(glob,exclude)**/node_modules/**",
	":(glob,exclude)**/dist/**",
	":(glob,exclude)**/build/**",
	":(glob,exclude)**/.worktrees/**",
	":(glob,exclude)**/vendor/**",
	":(exclude)web/src/api/generated",
	":(exclude)internal/desk/dbgen",
	":(exclude)web/src/lib/i18n/locales",
	":(exclude)internal/i18n/locales",
	":(exclude)*.min.js",
}

// AddGitCode uses the caller's restricted Git runner on the selected commit.
func (uq *OperatorSearch) AddGitCode(ctx context.Context, dir, sha string, runReadOnlyGit func(context.Context, string, ...string) (string, error)) {
	if runReadOnlyGit == nil {
		return
	}
	if files, err := loadUniversalCodeFiles(ctx, dir, sha, runReadOnlyGit); err == nil {
		uq.AddCodeFiles(files)
	}
	if rawGrep := runUniversalGitGrep(ctx, dir, sha, uq.raw, uq.tokens, runReadOnlyGit); rawGrep != "" {
		uq.addGitGrepOutput(sha, rawGrep)
	}
}

func loadUniversalCodeFiles(ctx context.Context, dir, sha string, runReadOnlyGit func(context.Context, string, ...string) (string, error)) ([]universalCodeFile, error) {
	rawList, err := runReadOnlyGit(ctx, dir, "ls-tree", "-rz", "--name-only", sha)
	if err != nil {
		return nil, err
	}
	return parseUniversalCodeFiles(rawList), nil
}

const maxGitGrepFiles = 120

func parseUniversalCodeFiles(rawList string) []universalCodeFile {
	var files []universalCodeFile
	for rel := range strings.SplitSeq(rawList, "\x00") {
		if rel == "" || IsUniversalNoisePath(rel) || !IsUniversalCodePath(rel) {
			continue
		}
		files = append(files, universalCodeFile{
			rel:    rel,
			base:   path.Base(rel),
			isTest: isUniversalTestPath(rel),
		})
	}
	return files
}

func (uq *OperatorSearch) AddCodeFiles(files []universalCodeFile) {
	for _, f := range files {
		uq.addHit(UniversalSearchHit{
			Kind: "code", ID: "code:" + f.rel, Code: f.base, Title: f.base, Path: f.rel,
			Status: "active", TargetKind: "code", TargetID: f.rel,
		}, "", universalHitOpts{isTestCode: f.isTest})
	}
}

func runUniversalGitGrep(ctx context.Context, dir, sha, raw string, tokens []string, runReadOnlyGit func(context.Context, string, ...string) (string, error)) string {
	args := []string{"grep", "-z", "-I", "-n", "-i", "-F", "-m", "3", "-e", raw}
	for i, tok := range tokens {
		if len(tokens) > 1 && i < 4 && utf8.RuneCountInString(tok) >= 3 {
			args = append(args, "-e", tok)
		}
	}
	args = append(args, sha, "--")
	args = append(args, universalGitGrepPathspecs...)
	rawGrep, _ := runReadOnlyGit(ctx, dir, args...)
	return rawGrep
}

func (uq *OperatorSearch) addGitGrepOutput(sha, rawGrep string) {
	type fileMatch struct {
		line    int
		snippet string
		joined  strings.Builder
	}
	byFile, order, prefix := map[string]*fileMatch{}, []string{}, sha+":"
	for line := range strings.SplitSeq(rawGrep, "\n") {
		rel, ln, text, ok := parseGitGrepLine(line, prefix)
		if !ok || IsUniversalNoisePath(rel) || !IsUniversalCodePath(rel) {
			continue
		}
		fm, exists := byFile[rel]
		if !exists {
			if len(order) >= maxGitGrepFiles {
				continue
			}
			fm = &fileMatch{line: ln, snippet: strings.TrimSpace(text)}
			byFile[rel], order = fm, append(order, rel)
		}
		if fm.joined.Len() > 0 {
			fm.joined.WriteByte('\n')
		}
		fm.joined.WriteString(text)
	}
	for _, rel := range order {
		fm, base := byFile[rel], path.Base(rel)
		uq.addHit(UniversalSearchHit{
			Kind: "code", ID: "code:" + rel, Code: base, Title: base, Path: rel, Line: fm.line,
			Status: "active", TargetKind: "code", TargetID: rel,
		}, fm.joined.String(), universalHitOpts{
			preferredSnippet: fm.snippet,
			minBodyScore:     4.0,
			isTestCode:       isUniversalTestPath(rel),
			forceBodySnippet: true,
		})
	}
}

func parseGitGrepLine(line, prefix string) (rel string, lineNum int, text string, ok bool) {
	if strings.ContainsRune(line, 0) {
		rest, hasPrefix := strings.CutPrefix(line, prefix)
		if !hasPrefix {
			return "", 0, "", false
		}
		rel, afterPath, ok2 := strings.Cut(rest, "\x00")
		lineStr, body, ok3 := strings.Cut(afterPath, "\x00")
		ln, err := strconv.Atoi(lineStr)
		if !ok2 || !ok3 || err != nil {
			return "", 0, "", false
		}
		return rel, ln, body, true
	}
	var afterPath string
	if strings.HasPrefix(line, `"`) {
		full, rest, quotedOK := parseGitQuotedPath(line)
		if !quotedOK || !strings.HasPrefix(rest, ":") {
			return "", 0, "", false
		}
		var hasPrefix bool
		rel, hasPrefix = strings.CutPrefix(full, prefix)
		if !hasPrefix {
			return "", 0, "", false
		}
		afterPath = rest[1:]
	} else {
		rest, hasPrefix := strings.CutPrefix(line, prefix)
		if !hasPrefix {
			return "", 0, "", false
		}
		if strings.HasPrefix(rest, `"`) {
			var tail string
			var quotedOK bool
			rel, tail, quotedOK = parseGitQuotedPath(rest)
			if !quotedOK || !strings.HasPrefix(tail, ":") {
				return "", 0, "", false
			}
			afterPath = tail[1:]
		} else {
			var ok2 bool
			rel, afterPath, ok2 = strings.Cut(rest, ":")
			if !ok2 {
				return "", 0, "", false
			}
		}
	}
	lineStr, body, ok3 := strings.Cut(afterPath, ":")
	ln, err := strconv.Atoi(lineStr)
	if !ok3 || err != nil {
		return "", 0, "", false
	}
	return rel, ln, body, true
}

func parseGitQuotedPath(s string) (unquoted, rest string, ok bool) {
	if len(s) < 2 || s[0] != '"' {
		return "", "", false
	}
	buf := make([]byte, 0, len(s))
	for i := 1; i < len(s); i++ {
		c := s[i]
		if c == '"' {
			return string(buf), s[i+1:], true
		}
		if c != '\\' {
			buf = append(buf, c)
			continue
		}
		if i+1 >= len(s) {
			return "", "", false
		}
		i++
		if b, okEsc := decodeGitEscapeByte(s, &i); okEsc {
			buf = append(buf, b)
			continue
		}
		return "", "", false
	}
	return "", "", false
}

func decodeGitEscapeByte(s string, idx *int) (byte, bool) {
	c := s[*idx]
	if c >= '0' && c <= '7' {
		if *idx+2 >= len(s) {
			return 0, false
		}
		d1, d2 := s[*idx+1], s[*idx+2]
		if d1 < '0' || d1 > '7' || d2 < '0' || d2 > '7' {
			return 0, false
		}
		val := int(c-'0')<<6 | int(d1-'0')<<3 | int(d2-'0')
		if val > 255 {
			return 0, false
		}
		*idx += 2
		return byte(val), true
	}
	switch c {
	case 'a':
		return '\a', true
	case 'b':
		return '\b', true
	case 'f':
		return '\f', true
	case 'n':
		return '\n', true
	case 'r':
		return '\r', true
	case 't':
		return '\t', true
	case 'v':
		return '\v', true
	case '\\', '"':
		return c, true
	default:
		return 0, false
	}
}

func IsUniversalCodePath(name string) bool {
	return strings.Contains(" .go .ts .tsx .js .jsx .mjs .cjs .swift .py .java .kt .rs .sql .sh ", " "+strings.ToLower(path.Ext(name))+" ")
}

func isUniversalTestPath(name string) bool {
	base := path.Base(name)
	low := strings.ToLower(base)
	for _, s := range []string{"_test.go", ".test.ts", ".test.tsx", ".test.js", ".test.jsx", ".spec.ts", ".spec.tsx"} {
		if strings.HasSuffix(low, s) {
			return true
		}
	}
	return isSwiftTestFile(base)
}

func isSwiftTestFile(base string) bool {
	if !strings.EqualFold(path.Ext(base), ".swift") {
		return false
	}
	stem := base[:len(base)-len(".swift")]
	for _, suf := range []string{"Tests", "Test"} {
		if strings.EqualFold(stem, suf) {
			return true
		}
		if len(stem) <= len(suf) {
			continue
		}
		tail := stem[len(stem)-len(suf):]
		prev := stem[len(stem)-len(suf)-1]
		if (prev == '_' || prev == '.' || prev == '-') && strings.EqualFold(tail, suf) {
			return true
		}
		if tail == suf {
			return true
		}
	}
	return false
}
