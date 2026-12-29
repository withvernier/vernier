package merge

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
	"vernier/internal/desk/deskkit"
	"vernier/internal/gitcheck"
	"vernier/internal/schedule"
)

// Candidate is the portion of a start or submit command used for divergence checks.
type Candidate struct{ Action, Task, Part, Branch, SHA string }

type PendingPart struct {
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

func LoadPendingParts(ctx context.Context, q *dbgen.Queries, r gitcheck.Repository, decodePaths func(any) []string) ([]PendingPart, error) {
	rows, err := q.CandidateListPendingParts(ctx, dbgen.CandidateListPendingPartsParams{
		Repo:   r.Key,
		Branch: r.Branch,
	})
	if err != nil {
		return nil, err
	}
	parts := make([]PendingPart, len(rows))
	for i, row := range rows {
		var num int
		if row.Number != nil {
			num = int(*row.Number)
		}
		parts[i] = PendingPart{
			task:   row.TaskID,
			number: num,
			part:   row.Part,
			state:  row.State,
			sha:    row.Sha,
			paths:  decodePaths(row.Paths),
		}
	}
	return parts, nil
}

func PendingPartsDigest(parts []PendingPart) string {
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

func EvaluateCandidate(ctx context.Context, c Candidate, r gitcheck.Repository, scope []string, parts []PendingPart, submitting bool) (gitcheck.Divergence, error) {
	accepted := map[string]bool{}
	for _, p := range parts {
		// A second outstanding review of the same commit also blocks integration.
		if _, seen := accepted[p.sha]; !seen || p.state == "review" {
			accepted[p.sha] = p.state == "accepted"
		}
	}
	d, err := r.CheckCandidate(ctx, c.Branch, c.SHA, accepted, submitting)
	if err != nil {
		return d, deskkit.BadRequest(c.Part+": "+err.Error(), err)
	}
	// Both start and submit may share generated outputs when a valid
	// derived_paths policy is pinned to the target commit. Fail closed
	// when the policy is missing or invalid.
	var derived []string
	if (submitting || c.Action == "start") && hasOtherPendingParts(parts, c) {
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
		if !submitting {
			if len(schedule.NonDerivedOverlappingPaths(scope, p.paths, derived)) == 0 {
				continue
			}
		}
		outside, err := r.PendingOutside(ctx, p.sha, d.TargetSHA, c.SHA)
		if err != nil {
			return d, deskkit.BadRequest(fmt.Sprintf("%s: VRN-%d %s (%.7s): %s", c.Part, p.number, p.part, p.sha, err), err)
		}
		if !outside {
			continue
		}
		candScope := scope
		if submitting && c.SHA != "" {
			candScope = resolveDeltaPaths(ctx, r, d.TargetSHA, p.sha, c.SHA, accepted, scope)
		}
		peerScope := p.paths
		if p.state == "accepted" {
			if submitting && c.SHA != "" && len(p.paths) > 0 && len(schedule.NonDerivedOverlappingPaths(candScope, p.paths, derived)) == 0 {
				continue
			}
			peerScope = acceptedPeerScope(ctx, r, d.TargetSHA, c.SHA, p, accepted)
		}
		paths := schedule.NonDerivedOverlappingPaths(candScope, peerScope, derived)
		if len(paths) == 0 {
			continue
		}
		return d, deskkit.Problem(fmt.Sprintf("%s: пересечение с VRN-%d %s. Коммит %.7s. %s Дождитесь включения результата или уточните область работы.", c.Part, p.number, p.part, p.sha, OverlapReason(paths)))
	}
	if !r.StillCurrent(ctx, d) {
		return d, deskkit.Stale
	}
	return d, nil
}

func acceptedPeerScope(ctx context.Context, r gitcheck.Repository, targetSHA, candSHA string, p PendingPart, accepted map[string]bool) []string {
	actual := resolveDeltaPaths(ctx, r, targetSHA, candSHA, p.sha, accepted, p.paths)
	if len(p.paths) == 0 {
		return actual
	}
	return gitcheck.OverlappingPaths(actual, p.paths)
}

func hasOtherPendingParts(parts []PendingPart, c Candidate) bool {
	for _, p := range parts {
		if p.task != c.Task || p.part != c.Part {
			return true
		}
	}
	return false
}

// AcceptedCommitPaths resolves the actual changed file list for a commit
// from merge-base(targetSHA, commitSHA)..commitSHA. Any Git failure or empty diff
// falls back fail-closed to the declared scope paths.
func AcceptedCommitPaths(ctx context.Context, r gitcheck.Repository, targetSHA, commitSHA string, declared []string) []string {
	if !isGitObjectID(targetSHA) || !isGitObjectID(commitSHA) || strings.TrimSpace(r.Path) == "" {
		return declared
	}
	baseSHA := gitMergeBase(ctx, r.Path, targetSHA, commitSHA)
	if baseSHA == "" {
		return declared
	}
	return commitDiffPaths(ctx, r, baseSHA, commitSHA, declared)
}

const maxStackDeltaCommits = 4096

type deltaTarget struct {
	baseSHA      string
	excludeBases []string
	useRange     bool
}

func resolveDeltaPaths(ctx context.Context, r gitcheck.Repository, targetSHA, otherSHA, subjectSHA string, accepted map[string]bool, declared []string) []string {
	dt := resolveDeltaBase(ctx, r, targetSHA, otherSHA, subjectSHA, accepted)
	if dt.baseSHA == "" {
		return declared
	}
	if dt.useRange {
		return stackRangeDiffPaths(ctx, r, targetSHA, dt.baseSHA, subjectSHA, dt.excludeBases, accepted, declared)
	}
	return commitDiffPaths(ctx, r, dt.baseSHA, subjectSHA, declared)
}

func resolveDeltaBase(ctx context.Context, r gitcheck.Repository, targetSHA, otherSHA, subjectSHA string, accepted map[string]bool) deltaTarget {
	if !isGitObjectID(targetSHA) || !isGitObjectID(subjectSHA) || strings.TrimSpace(r.Path) == "" {
		return deltaTarget{}
	}
	targetMBs := gitMergeBases(ctx, r.Path, targetSHA, subjectSHA)
	if len(targetMBs) == 0 {
		return deltaTarget{}
	}
	mbTarget := targetMBs[0]
	multiTargetMB := len(targetMBs) > 1
	if !isGitObjectID(otherSHA) || otherSHA == targetSHA {
		return deltaTarget{baseSHA: mbTarget, useRange: multiTargetMB}
	}
	mbs := gitMergeBases(ctx, r.Path, otherSHA, subjectSHA)
	if len(mbs) == 0 {
		return deltaTarget{baseSHA: mbTarget, useRange: multiTargetMB}
	}
	var verified, descendants []string
	for _, mb := range mbs {
		if mb == mbTarget || mb == subjectSHA {
			continue
		}
		if !isVerifiedDeltaBase(ctx, r, targetSHA, mb, accepted) {
			continue
		}
		if !multiTargetMB && r.Contains(ctx, mb, mbTarget) {
			continue
		}
		verified = append(verified, mb)
		if !multiTargetMB && r.Contains(ctx, mbTarget, mb) {
			descendants = append(descendants, mb)
		}
	}
	if len(verified) == 0 {
		return deltaTarget{baseSHA: mbTarget, useRange: multiTargetMB}
	}
	if !multiTargetMB && len(verified) == 1 && len(descendants) == 1 {
		return deltaTarget{baseSHA: descendants[0]}
	}
	return deltaTarget{baseSHA: mbTarget, excludeBases: verified, useRange: true}
}

func isVerifiedDeltaBase(ctx context.Context, r gitcheck.Repository, targetSHA, baseSHA string, accepted map[string]bool) bool {
	if ok, listed := accepted[baseSHA]; listed {
		return ok
	}
	if baseSHA == targetSHA || r.Contains(ctx, baseSHA, targetSHA) {
		return true
	}
	return r.VerifiedStack(ctx, baseSHA, targetSHA, accepted)
}

func stackRangeDiffPaths(ctx context.Context, r gitcheck.Repository, targetSHA, fallbackBase, subjectSHA string, excludeBases []string, accepted map[string]bool, declared []string) []string {
	args := make([]string, 0, 7+len(excludeBases))
	args = append(args, "rev-list", "--parents", "--topo-order", fmt.Sprintf("--max-count=%d", maxStackDeltaCommits+1), subjectSHA, "^"+targetSHA)
	for _, base := range excludeBases {
		args = append(args, "^"+base)
	}
	args = append(args, "--")
	raw, err := RunReadOnlyGit(ctx, r.Path, args...)
	if err != nil {
		return commitDiffPaths(ctx, r, fallbackBase, subjectSHA, declared)
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return commitDiffPaths(ctx, r, fallbackBase, subjectSHA, declared)
	}
	lines := strings.Split(trimmed, "\n")
	if len(lines) > maxStackDeltaCommits {
		return commitDiffPaths(ctx, r, fallbackBase, subjectSHA, declared)
	}
	var allChanged []string
	for _, line := range lines {
		fields := strings.Fields(line)
		if len(fields) < 2 || !isGitObjectID(fields[0]) {
			return commitDiffPaths(ctx, r, fallbackBase, subjectSHA, declared)
		}
		commitSHA := fields[0]
		parents := fields[1:]
		if len(parents) > 1 {
			if r.VerifiedStack(ctx, commitSHA, targetSHA, accepted) {
				continue
			}
			return commitDiffPaths(ctx, r, fallbackBase, subjectSHA, declared)
		}
		if !isGitObjectID(parents[0]) {
			return commitDiffPaths(ctx, r, fallbackBase, subjectSHA, declared)
		}
		changed, ok := rawCommitDiffPaths(ctx, r, parents[0], commitSHA)
		if !ok {
			return commitDiffPaths(ctx, r, fallbackBase, subjectSHA, declared)
		}
		allChanged = append(allChanged, changed...)
	}
	if len(allChanged) == 0 {
		return declared
	}
	norm, err := gitcheck.NormalizeScope(allChanged)
	if err != nil || len(norm) == 0 {
		return declared
	}
	return norm
}

func gitMergeBases(ctx context.Context, repoPath, a, b string) []string {
	baseRaw, err := RunReadOnlyGit(ctx, repoPath, "merge-base", "--all", a, b)
	if err != nil {
		return nil
	}
	fields := strings.Fields(baseRaw)
	out := make([]string, 0, len(fields))
	for _, sha := range fields {
		if !isGitObjectID(sha) {
			return nil
		}
		out = append(out, sha)
	}
	return out
}

func gitMergeBase(ctx context.Context, repoPath, a, b string) string {
	baseRaw, err := RunReadOnlyGit(ctx, repoPath, "merge-base", a, b)
	if err != nil {
		return ""
	}
	baseSHA := strings.TrimSpace(baseRaw)
	if !isGitObjectID(baseSHA) {
		return ""
	}
	return baseSHA
}

func rawCommitDiffPaths(ctx context.Context, r gitcheck.Repository, baseSHA, commitSHA string) ([]string, bool) {
	raw, err := RunReadOnlyGit(ctx, r.Path,
		"diff", "--name-only", "-z", "--no-renames",
		"--no-ext-diff", "--no-textconv", "--no-relative", "--ignore-submodules=none",
		baseSHA, commitSHA, "--",
	)
	if err != nil {
		return nil, false
	}
	var changed []string
	for raw != "" {
		name, tail, ok := strings.Cut(raw, "\x00")
		if !ok {
			return nil, false
		}
		raw = tail
		if name == "" {
			continue
		}
		changed = append(changed, name)
	}
	return changed, true
}

func commitDiffPaths(ctx context.Context, r gitcheck.Repository, baseSHA, commitSHA string, declared []string) []string {
	if !isGitObjectID(baseSHA) || !isGitObjectID(commitSHA) || strings.TrimSpace(r.Path) == "" {
		return declared
	}
	key := acceptedDiffCacheKey{
		repoPath:  r.Path,
		targetSHA: baseSHA,
		commitSHA: commitSHA,
	}
	acceptedDiffCache.mu.RLock()
	if cached, ok := acceptedDiffCache.entries[key]; ok {
		acceptedDiffCache.mu.RUnlock()
		return cached
	}
	acceptedDiffCache.mu.RUnlock()

	changed, ok := rawCommitDiffPaths(ctx, r, baseSHA, commitSHA)
	if !ok || len(changed) == 0 {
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

func RunReadOnlyGit(ctx context.Context, dir string, args ...string) (string, error) {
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

func OverlapReason(paths []string) string {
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
		why = "Общие пути: " + deskkit.FormatOverlapPaths(files) + "."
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
	return deskkit.FormatOverlapPaths(tokens)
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
