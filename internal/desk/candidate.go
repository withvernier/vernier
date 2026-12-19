package desk

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path"
	"sort"
	"strings"
	"sync"
	"time"

	"vernier/internal/desk/dbgen"
	"vernier/internal/gitcheck"
	"vernier/internal/schedule"
)

type pendingPart struct {
	task             string
	number           int
	part, state, sha string
	paths            []string
}

type acceptedDiffCacheKey struct {
	repoPath  string
	targetSHA string
	commitSHA string
}

var acceptedDiffCache struct {
	mu      sync.RWMutex
	entries map[acceptedDiffCacheKey][]string
}

const maxAcceptedDiffCacheEntries = 1024

func loadPendingParts(ctx context.Context, q *dbgen.Queries, r gitcheck.Repository) ([]pendingPart, error) {
	rows, err := q.CandidateListPendingParts(ctx, dbgen.CandidateListPendingPartsParams{
		Repo:   r.Key,
		Branch: r.Branch,
	})
	if err != nil {
		return nil, err
	}
	parts := make([]pendingPart, len(rows))
	for i, row := range rows {
		var num int
		if row.Number != nil {
			num = int(*row.Number)
		}
		parts[i] = pendingPart{
			task:   row.TaskID,
			number: num,
			part:   row.Part,
			state:  row.State,
			sha:    row.Sha,
			paths:  jsonPathsToStrings(row.Paths),
		}
	}
	return parts, nil
}

func pendingPartsDigest(parts []pendingPart) string {
	h := sha256.New()
	for _, p := range parts {
		h.Write([]byte(p.task))
		h.Write([]byte{0})
		h.Write([]byte(p.part))
		h.Write([]byte{0})
		h.Write([]byte(p.state))
		h.Write([]byte{0})
		h.Write([]byte(p.sha))
		h.Write([]byte{0})
		for _, path := range p.paths {
			h.Write([]byte(path))
			h.Write([]byte{1})
		}
		h.Write([]byte{2})
	}
	return hex.EncodeToString(h.Sum(nil))
}

func preflightCandidate(ctx context.Context, q *dbgen.Queries, c Command, r gitcheck.Repository, scope []string, submitting bool) (gitcheck.Divergence, string, error) {
	parts, err := loadPendingParts(ctx, q, r)
	if err != nil {
		return gitcheck.Divergence{}, "", err
	}
	digest := pendingPartsDigest(parts)
	d, err := evaluateCandidate(ctx, c, r, scope, parts, submitting)
	return d, digest, err
}

func evaluateCandidate(ctx context.Context, c Command, r gitcheck.Repository, scope []string, parts []pendingPart, submitting bool) (gitcheck.Divergence, error) {
	accepted := map[string]bool{}
	for _, p := range parts {
		// A second outstanding review of the same commit also blocks integration.
		if _, seen := accepted[p.sha]; !seen || p.state == "review" {
			accepted[p.sha] = p.state == "accepted"
		}
	}
	d, err := r.CheckCandidate(ctx, c.Branch, c.SHA, accepted, submitting)
	if err != nil {
		return d, problem(c.Part + ": " + err.Error())
	}
	effectiveScope := scope
	if submitting && c.SHA != "" && hasOtherPendingParts(parts, c) {
		effectiveScope = acceptedCommitPaths(ctx, r, d.TargetSHA, c.SHA, scope)
	}
	// Only a start may share generated outputs. Submissions still compare
	// the actual changed files, including those outputs. Pin the policy to
	// the same target commit as the divergence check and fail closed.
	var derived []string
	if !submitting && c.Action == "start" && hasOtherPendingParts(parts, c) {
		rules, err := schedule.LoadDerivedRules(ctx, schedule.Repo{Path: r.Path, Branch: r.Branch}, d.TargetSHA)
		if err == nil {
			for _, rule := range rules {
				derived = append(derived, rule.Paths...)
			}
		}
	}
	for _, p := range parts {
		if p.task == c.Task && p.part == c.Part {
			continue
		}
		paths := schedule.NonDerivedOverlappingPaths(effectiveScope, p.paths, derived)
		if len(paths) == 0 {
			continue
		}
		outside, err := r.PendingOutside(ctx, p.sha, d.TargetSHA, c.SHA)
		if err != nil {
			return d, problem(fmt.Sprintf("%s: VRN-%d %s (%.7s): %s", c.Part, p.number, p.part, p.sha, err))
		}
		if !outside {
			continue
		}
		if p.state == "accepted" {
			actual := acceptedCommitPaths(ctx, r, d.TargetSHA, p.sha, p.paths)
			paths = schedule.NonDerivedOverlappingPaths(effectiveScope, actual, derived)
			if len(paths) == 0 {
				continue
			}
		}
		return d, problem(fmt.Sprintf("%s: пересечение с VRN-%d %s. Коммит %.7s. %s Дождитесь включения результата или уточните область работы.", c.Part, p.number, p.part, p.sha, overlapReason(paths)))
	}
	if !r.StillCurrent(ctx, d) {
		return d, stale
	}
	return d, nil
}

func hasOtherPendingParts(parts []pendingPart, c Command) bool {
	for _, p := range parts {
		if p.task != c.Task || p.part != c.Part {
			return true
		}
	}
	return false
}

func (w work) checkCandidate(c Command, r gitcheck.Repository, scope []string, submitting bool) error {
	parts, err := loadPendingParts(w.Context, dbgen.New(w.Tx), r)
	if err != nil {
		return err
	}
	if pf := actionPreflightFromContext(w.Context); pf.matchesCandidate(c, r.Key, scope, submitting) {
		if pf.candDigest == pendingPartsDigest(parts) {
			if pf.candErr != nil {
				return pf.candErr
			}
			if !r.StillCurrent(w.Context, pf.candDiv) {
				return stale
			}
			return nil
		}
	}
	_, err = evaluateCandidate(w.Context, c, r, scope, parts, submitting)
	return err
}

// acceptedCommitPaths resolves the actual changed file list for a commit
// from merge-base(targetSHA, commitSHA)..commitSHA. Any Git failure or empty diff
// falls back fail-closed to the declared scope paths.
func acceptedCommitPaths(ctx context.Context, r gitcheck.Repository, targetSHA, commitSHA string, declared []string) []string {
	if !gitSHAPattern.MatchString(targetSHA) || !gitSHAPattern.MatchString(commitSHA) || strings.TrimSpace(r.Path) == "" {
		return declared
	}
	key := acceptedDiffCacheKey{
		repoPath:  r.Path,
		targetSHA: targetSHA,
		commitSHA: commitSHA,
	}
	acceptedDiffCache.mu.RLock()
	if cached, ok := acceptedDiffCache.entries[key]; ok {
		acceptedDiffCache.mu.RUnlock()
		return cached
	}
	acceptedDiffCache.mu.RUnlock()

	baseRaw, err := runReadOnlyGit(ctx, r.Path, "merge-base", targetSHA, commitSHA)
	if err != nil {
		return declared
	}
	baseSHA := strings.TrimSpace(baseRaw)
	if !gitSHAPattern.MatchString(baseSHA) {
		return declared
	}
	raw, err := runReadOnlyGit(ctx, r.Path,
		"diff", "--name-only", "-z", "--no-renames",
		"--no-ext-diff", "--no-textconv", "--no-relative", "--ignore-submodules=none",
		baseSHA, commitSHA, "--",
	)
	if err != nil {
		return declared
	}
	var changed []string
	for raw != "" {
		name, tail, ok := strings.Cut(raw, "\x00")
		if !ok {
			return declared
		}
		raw = tail
		if name == "" {
			continue
		}
		changed = append(changed, name)
	}
	if len(changed) == 0 {
		return declared
	}
	norm, err := gitcheck.NormalizeScope(changed)
	if err != nil || len(norm) == 0 {
		return declared
	}

	acceptedDiffCache.mu.Lock()
	if acceptedDiffCache.entries == nil || len(acceptedDiffCache.entries) >= maxAcceptedDiffCacheEntries {
		acceptedDiffCache.entries = make(map[acceptedDiffCacheKey][]string, 64)
	}
	acceptedDiffCache.entries[key] = norm
	acceptedDiffCache.mu.Unlock()
	return norm
}

func runReadOnlyGit(ctx context.Context, dir string, args ...string) (string, error) {
	base := []string{"-C", dir, "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false"}
	cmd := exec.CommandContext(ctx, "git", append(base, args...)...)
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"LC_ALL=C",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_ALLOW_PROTOCOL=",
		"GIT_NO_LAZY_FETCH=1",
		"GIT_NO_REPLACE_OBJECTS=1",
		"GIT_OPTIONAL_LOCKS=0",
	}
	cmd.WaitDelay = 250 * time.Millisecond
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return string(out), nil
}

func overlapReason(paths []string) string {
	var files, outputs []string
	for _, p := range paths {
		if isDerivedArtifactPath(p) {
			outputs = append(outputs, p)
		} else {
			files = append(files, p)
		}
	}
	var why string
	if len(files) > 0 {
		why = "Общие пути: " + formatOverlapPaths(files) + "."
	}
	if len(outputs) > 0 {
		if why != "" {
			why += " "
		}
		why += "Общие файлы сборки: " + formatArtifactOverlaps(outputs) + ". Пересоберите их из согласованных исходников."
	}
	return why
}

func artifactDirRoot(p string) string {
	trimmed := strings.TrimSuffix(p, "/")
	if trimmed == "" {
		return ""
	}
	parts := strings.Split(trimmed, "/")
	for i, seg := range parts {
		switch seg {
		case "generated", "dist", "build", "dbgen", "gen":
			if i < len(parts)-1 || strings.HasSuffix(p, "/") {
				return strings.Join(parts[:i+1], "/") + "/"
			}
		}
	}
	return ""
}

func isDerivedArtifactPath(p string) bool {
	if artifactDirRoot(p) != "" {
		return true
	}
	switch p {
	case "internal/desk/ui/app.js", "internal/desk/ui/style.css", "internal/desk/ui/index.html":
		return true
	}
	base := path.Base(strings.TrimSuffix(p, "/"))
	switch base {
	case "openapi.json", "swagger.json":
		return true
	}
	for _, suffix := range []string{".pb.go", "_gen.go", ".gen.go", ".gen.ts", ".generated.ts", ".generated.go", ".sql.go"} {
		if strings.HasSuffix(base, suffix) {
			return true
		}
	}
	return false
}

func formatArtifactOverlaps(outputs []string) string {
	dirGroups := map[string][]string{}
	standaloneByDir := map[string][]string{}
	var rootStandalone []string

	for _, p := range outputs {
		if root := artifactDirRoot(p); root != "" {
			dirGroups[root] = append(dirGroups[root], p)
			continue
		}
		dir := path.Dir(p)
		if dir == "." || dir == "" {
			rootStandalone = append(rootStandalone, p)
			continue
		}
		standaloneByDir[dir+"/"] = append(standaloneByDir[dir+"/"], p)
	}

	var tokens []string
	for root, items := range dirGroups {
		if len(items) == 1 {
			tokens = append(tokens, items[0])
		} else {
			tokens = append(tokens, fmt.Sprintf("%s (%d %s)", root, len(items), russianFileWord(len(items))))
		}
	}
	for dir, items := range standaloneByDir {
		if len(items) >= 3 {
			tokens = append(tokens, fmt.Sprintf("%s (%d %s)", dir, len(items), russianFileWord(len(items))))
		} else {
			tokens = append(tokens, items...)
		}
	}
	tokens = append(tokens, rootStandalone...)
	sort.Strings(tokens)
	return formatOverlapPaths(tokens)
}

func russianFileWord(n int) string {
	mod100 := n % 100
	if mod100 >= 11 && mod100 <= 14 {
		return "файлов"
	}
	switch n % 10 {
	case 1:
		return "файл"
	case 2, 3, 4:
		return "файла"
	default:
		return "файлов"
	}
}
