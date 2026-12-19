package knowledge

import (
	"context"
	"path"
	"strconv"
	"strings"
	"unicode/utf8"
)

// AddGitCode uses the caller's restricted Git runner on the selected commit.
func (uq *OperatorSearch) AddGitCode(ctx context.Context, dir, sha string, runReadOnlyGit func(context.Context, string, ...string) (string, error)) {
	if rawList, lErr := runReadOnlyGit(ctx, dir, "ls-tree", "-rz", "--name-only", sha); lErr == nil {
		for rel := range strings.SplitSeq(rawList, "\x00") {
			if rel = strings.TrimSpace(rel); rel == "" || IsUniversalNoisePath(rel) || !IsUniversalCodePath(rel) {
				continue
			}
			base := path.Base(rel)
			uq.addHit(UniversalSearchHit{Kind: "code", ID: "code:" + rel, Code: base, Title: base, Path: rel, Status: "active", TargetKind: "code", TargetID: rel}, "", universalHitOpts{isTestCode: isUniversalTestPath(rel)})
		}
	}
	args := []string{"grep", "-I", "-n", "-i", "-F", "-m", "3", "-e", uq.raw}
	for i, tok := range uq.tokens {
		if len(uq.tokens) > 1 && i < 4 && utf8.RuneCountInString(tok) >= 3 {
			args = append(args, "-e", tok)
		}
	}
	rawGrep, _ := runReadOnlyGit(ctx, dir, append(args, sha)...)
	if rawGrep == "" {
		return
	}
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
		uq.addHit(UniversalSearchHit{Kind: "code", ID: "code:" + rel, Code: base, Title: base, Path: rel, Line: fm.line, Status: "active", TargetKind: "code", TargetID: rel}, fm.joined.String(), universalHitOpts{preferredSnippet: fm.snippet, minBodyScore: 4.0, isTestCode: isUniversalTestPath(rel), forceBodySnippet: true})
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
