package runtime

import (
	"cmp"
	"path"
	"slices"
	"strings"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"

	"vernier/internal/gitcheck"
)

func detectPathOverlap(a, b string) (string, WaveOverlapKind, bool) {
	if !hasGlobMeta(a) && !hasGlobMeta(b) {
		details := gitcheck.OverlapDetails([]string{a}, []string{b})
		if len(details) == 0 {
			return "", "", false
		}
		kind := WaveOverlapNested
		if foldPath(a) == foldPath(b) {
			kind = WaveOverlapExact
		}
		return details[0].Path, kind, true
	}
	return detectGlobOverlap(a, b)
}

func detectGlobOverlap(a, b string) (string, WaveOverlapKind, bool) {
	switch aGlob, bGlob := hasGlobMeta(a), hasGlobMeta(b); {
	case aGlob && !bGlob && globMatchesConcrete(a, b):
		return b, WaveOverlapGlob, true
	case !aGlob && bGlob && globMatchesConcrete(b, a):
		return a, WaveOverlapGlob, true
	case aGlob && bGlob && globsOverlap(a, b):
		if la, lb := len(globLiteralPrefix(a)), len(globLiteralPrefix(b)); la != lb {
			if la > lb {
				return a, WaveOverlapGlob, true
			}
			return b, WaveOverlapGlob, true
		}
		return min(a, b), WaveOverlapGlob, true
	default:
		return "", "", false
	}
}

func globMatchesConcrete(pattern, target string) bool {
	p, t := foldPath(pattern), foldPath(target)
	if !strings.HasSuffix(t, "/") {
		return globsOverlap(p, t)
	}
	pDir := globBaseDir(p)
	if pDir == t || strings.HasPrefix(pDir, t) {
		return true
	}
	if !strings.HasPrefix(t, pDir) {
		return false
	}
	if strings.Contains(p, "**") {
		return true
	}
	pSegs, tSegs := strings.Split(strings.TrimSuffix(p, "/"), "/"), strings.Split(strings.TrimSuffix(t, "/"), "/")
	if len(pSegs) < len(tSegs) {
		return false
	}
	for i := range tSegs {
		if !matchGlobSegment(pSegs[i], tSegs[i]) {
			return false
		}
	}
	return true
}

func globsOverlap(a, b string) bool {
	pa, pb := foldPath(a), foldPath(b)
	if pa == pb {
		return true
	}
	aSegs := strings.Split(strings.TrimSuffix(pa, "/"), "/")
	bSegs := strings.Split(strings.TrimSuffix(pb, "/"), "/")
	dp := make([][]bool, len(aSegs)+1)
	for i := range dp {
		dp[i] = make([]bool, len(bSegs)+1)
	}
	dp[0][0] = true
	for i := 0; i <= len(aSegs); i++ {
		for j := 0; j <= len(bSegs); j++ {
			if i > 0 && aSegs[i-1] == "**" {
				dp[i][j] = dp[i][j] || dp[i-1][j] || (j > 0 && dp[i][j-1])
			}
			if j > 0 && bSegs[j-1] == "**" {
				dp[i][j] = dp[i][j] || dp[i][j-1] || (i > 0 && dp[i-1][j])
			}
			if i > 0 && j > 0 && dp[i-1][j-1] && globSegmentsOverlap(aSegs[i-1], bSegs[j-1]) {
				dp[i][j] = true
			}
		}
	}
	return dp[len(aSegs)][len(bSegs)]
}

func globSegmentsOverlap(a, b string) bool {
	aGlob, bGlob := hasGlobMeta(a), hasGlobMeta(b)
	switch {
	case !aGlob && !bGlob:
		return a == b
	case aGlob && !bGlob:
		return matchGlobSegment(a, b)
	case !aGlob && bGlob:
		return matchGlobSegment(b, a)
	default:
		preA, sufA := segmentLiteralEdges(a)
		preB, sufB := segmentLiteralEdges(b)
		return (strings.HasPrefix(preA, preB) || strings.HasPrefix(preB, preA)) &&
			(strings.HasSuffix(sufA, sufB) || strings.HasSuffix(sufB, sufA))
	}
}

func segmentLiteralEdges(seg string) (prefix, suffix string) {
	first := strings.IndexAny(seg, "*?[")
	if first < 0 {
		return seg, seg
	}
	last := max(strings.LastIndexAny(seg, "*?]"), first)
	return seg[:first], seg[last+1:]
}

func matchGlobSegment(pattern, value string) bool {
	ok, err := path.Match(pattern, value)
	return err == nil && ok
}

func hasGlobMeta(p string) bool { return strings.ContainsAny(p, "*?[") }

func globLiteralPrefix(p string) string {
	if idx := strings.IndexAny(p, "*?["); idx >= 0 {
		return p[:idx]
	}
	return p
}

func globBaseDir(p string) string {
	lit := globLiteralPrefix(p)
	if slash := strings.LastIndex(lit, "/"); slash >= 0 {
		return lit[:slash+1]
	}
	return ""
}

func pathPackageDir(p string) string {
	if hasGlobMeta(p) {
		return cmp.Or(strings.TrimSuffix(globBaseDir(p), "/"), ".")
	}
	if strings.HasSuffix(p, "/") {
		return cmp.Or(strings.TrimSuffix(p, "/"), ".")
	}
	return path.Dir(p)
}

func foldPath(p string) string { return norm.NFC.String(cases.Fold().String(p)) }

func normalizeConventionPath(raw string) string {
	p := strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/")
	for strings.HasPrefix(p, "./") {
		p = strings.TrimPrefix(p, "./")
	}
	for strings.Contains(p, "//") {
		p = strings.ReplaceAll(p, "//", "/")
	}
	return p
}

func normalizeUniqueStrings(items []string, clean func(string) string) []string {
	if len(items) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(items))
	out := make([]string, 0, len(items))
	for _, raw := range items {
		s := clean(raw)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	slices.Sort(out)
	return out
}

func shareAnyKey(a, b map[string]bool) bool {
	for k := range a {
		if b[k] {
			return true
		}
	}
	return false
}

func escapeTableCell(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "|", "\\|"), "\n", " ")
}

func nonEmptyOrDash(s string) string { return cmp.Or(s, "-") }
