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

func parseUniversalCodeFiles(rawList string) []universalCodeFile {
	var files []universalCodeFile
	for rel := range strings.SplitSeq(rawList, "\x00") {
		if rel = strings.TrimSpace(rel); rel == "" || IsUniversalNoisePath(rel) || !IsUniversalCodePath(rel) {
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
	args := []string{"grep", "-I", "-n", "-i", "-F", "-m", "3", "-e", raw}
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
		if len(order) >= 120 {
			break
		}
		rest, ok := strings.CutPrefix(line, prefix)
		rel, afterPath, ok2 := strings.Cut(rest, ":")
		lineStr, text, ok3 := strings.Cut(afterPath, ":")
		if !ok || !ok2 || !ok3 || IsUniversalNoisePath(rel) || !IsUniversalCodePath(rel) {
			continue
		}
		fm, exists := byFile[rel]
		if !exists {
			ln, _ := strconv.Atoi(lineStr)
			fm = &fileMatch{line: ln, snippet: strings.TrimSpace(text)}
			byFile[rel], order = fm, append(order, rel)
		}
		fm.joined.WriteString(" " + text)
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

func IsUniversalCodePath(name string) bool {
	return strings.Contains(" .go .ts .tsx .js .jsx .mjs .cjs .swift .py .java .kt .rs .sql .sh ", " "+strings.ToLower(path.Ext(name))+" ")
}

func isUniversalTestPath(name string) bool {
	low := strings.ToLower(path.Base(name))
	for _, s := range []string{"_test.go", ".test.ts", ".test.tsx", ".test.js", ".test.jsx", ".spec.ts", ".spec.tsx", "tests.swift", "test.swift"} {
		if strings.HasSuffix(low, s) {
			return true
		}
	}
	return false
}
