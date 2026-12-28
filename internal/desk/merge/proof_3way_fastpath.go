package merge

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"vernier/internal/eval"
	"vernier/internal/gitcheck"
	"vernier/internal/openspec"
)

const maxFastPathGoFileBytes = 16 << 20

func (s Suite) commandsToEvaluateThreeWayFastPath(
	ctx context.Context,
	repo gitcheck.Repository,
	commit, tree, targetHead, policyBlob string,
) ([]string, []string, error) {
	if len(s.VerifiedEvidence) == 0 || len(s.Commands) == 0 ||
		strings.TrimSpace(repo.Path) == "" ||
		!isValidGitOID(commit) || !isValidGitOID(tree) || !isValidGitOID(targetHead) {
		return s.Commands, s.Scenarios, nil
	}
	if err := wrapMergeContextError(ctx, ctx.Err()); err != nil {
		return s.Commands, s.Scenarios, err
	}
	if blob, err := resolvePolicyBlob(ctx, repo, commit); err != nil || blob != policyBlob {
		return s.Commands, s.Scenarios, err
	}
	proofCommit, ok, err := resolveThreeWayProofParent(ctx, repo, commit, targetHead)
	if err != nil {
		return s.Commands, s.Scenarios, err
	}
	if !ok {
		return s.narrowCommandsByImpact(ctx, repo, commit, targetHead, policyBlob, false, nil, s.Commands, s.Scenarios, nil)
	}
	if blob, err := resolvePolicyBlob(ctx, repo, proofCommit); err != nil || blob != policyBlob {
		return s.Commands, s.Scenarios, err
	}
	proofTree, err := repo.CommitTreeSHA(ctx, proofCommit)
	if err != nil {
		return s.Commands, s.Scenarios, wrapMergeContextError(ctx, err)
	}
	if !isValidGitOID(proofTree) || (strings.TrimSpace(s.SubmittedTreeSHA) != "" && strings.TrimSpace(s.SubmittedTreeSHA) != proofTree) {
		return s.Commands, s.Scenarios, nil
	}
	changedPaths, ok, err := collectThreeWayChangedPaths(ctx, repo.Path, targetHead, proofCommit, commit)
	if err != nil || !ok || hasGlobalFastPathInvalidator(changedPaths) {
		return s.Commands, s.Scenarios, err
	}

	var idx *commitGoIndex
	var idxLoaded bool
	var commands, scenarios []string
	for i, cmd := range s.Commands {
		scenario := ""
		if i < len(s.Scenarios) {
			scenario = s.Scenarios[i]
		}
		reused, loadErr := s.tryReuseThreeWayCommand(ctx, repo, commit, proofCommit, proofTree, policyBlob, cmd, scenario, changedPaths, &idx, &idxLoaded)
		if loadErr != nil {
			return s.Commands, s.Scenarios, loadErr
		}
		if reused {
			continue
		}
		commands = append(commands, cmd)
		if len(s.Scenarios) > 0 {
			scenarios = append(scenarios, scenario)
		}
	}
	return s.narrowCommandsByImpact(ctx, repo, commit, targetHead, policyBlob, true, changedPaths, commands, scenarios, idx)
}

func (s Suite) tryReuseThreeWayCommand(
	ctx context.Context,
	repo gitcheck.Repository,
	commit, proofCommit, proofTree, policyBlob, cmd, scenario string,
	changedPaths []string,
	idx **commitGoIndex,
	idxLoaded *bool,
) (bool, error) {
	if _, ok := s.findThreeWayVerifiedProof(cmd, scenario, proofCommit, proofTree, policyBlob); !ok {
		return false, nil
	}
	pkgSpecs, ok := parseGoTestPackageSpecs(cmd)
	if !ok {
		return false, nil
	}
	if !*idxLoaded {
		loaded, okLoad, err := loadCommitGoIndex(ctx, repo.Path, commit)
		if err != nil {
			return false, err
		}
		*idxLoaded = true
		if okLoad {
			*idx = loaded
		}
	}
	if *idx == nil {
		return false, nil
	}
	affected, err := (*idx).isAffectedByChanges(ctx, pkgSpecs, changedPaths)
	if err != nil || affected {
		return false, err
	}
	slog.InfoContext(ctx, "reused verified scenario proof via package-scoped 3-way fast path",
		"repo", repo.Key, "scenario", scenario, "proof_commit", proofCommit, "merged_commit", commit, "packages", len(pkgSpecs))
	return true, nil
}

func (s Suite) findThreeWayVerifiedProof(cmd, scenario, proofCommit, proofTree, policyBlob string) (VerifiedScenarioProof, bool) {
	sc, trimmedCmd := strings.TrimSpace(scenario), strings.TrimSpace(cmd)
	if sc == "" || sc == "*" || trimmedCmd == "" || isDiffCheckCommand(trimmedCmd, sc) || isAlwaysRunCommand(sc, trimmedCmd, s.AlwaysRunScenarios) {
		return VerifiedScenarioProof{}, false
	}
	for _, ev := range s.VerifiedEvidence {
		if matchesThreeWayProof(trimmedCmd, proofCommit, proofTree, policyBlob, ev) {
			return ev, true
		}
	}
	return VerifiedScenarioProof{}, false
}

func matchesThreeWayProof(cmd, proofCommit, proofTree, policyBlob string, ev VerifiedScenarioProof) bool {
	if !ev.AcceptVerified || ev.Dirty || strings.TrimSpace(ev.Status) != openspec.EvidencePassed || strings.TrimSpace(ev.Command) != cmd {
		return false
	}
	evCommit, evTree, digest := strings.TrimSpace(ev.CommitSHA), strings.TrimSpace(ev.TreeSHA), strings.TrimSpace(ev.EvidenceSHA256)
	if evCommit != proofCommit || evTree != proofTree || !isHexSHA256(digest) {
		return false
	}
	if evPolicy := strings.TrimSpace(ev.PolicyBlob); evPolicy != "" && evPolicy != policyBlob {
		return false
	}
	if report := strings.TrimSpace(ev.Report); report != "" {
		if reportDigest, err := eval.ValidateIsolatedScenarioReport(report, evCommit, evTree); err != nil || reportDigest != digest {
			return false
		}
	}
	return true
}

func resolveThreeWayProofParent(ctx context.Context, repo gitcheck.Repository, commit, targetHead string) (string, bool, error) {
	raw, err := RunReadOnlyGit(ctx, repo.Path, "rev-list", "--parents", "-n", "1", commit)
	if err != nil {
		return "", false, wrapMergeContextError(ctx, err)
	}
	fields := strings.Fields(raw)
	if len(fields) != 3 || fields[0] != commit || !isValidGitOID(fields[1]) || !isValidGitOID(fields[2]) || fields[1] == fields[2] {
		return "", false, nil
	}
	if fields[1] == targetHead {
		return fields[2], true, nil
	}
	if fields[2] == targetHead {
		return fields[1], true, nil
	}
	return "", false, nil
}

func collectThreeWayChangedPaths(ctx context.Context, repoDir, targetHead, proofCommit, mergedCommit string) ([]string, bool, error) {
	mbRaw, err := RunReadOnlyGit(ctx, repoDir, "merge-base", targetHead, proofCommit)
	if err != nil {
		return nil, false, wrapMergeContextError(ctx, err)
	}
	mergeBase := strings.TrimSpace(mbRaw)
	if !isValidGitOID(mergeBase) {
		return nil, false, nil
	}
	mainPaths, ok, err := readGitDiffPaths(ctx, repoDir, mergeBase, targetHead)
	if err != nil || !ok {
		return nil, false, err
	}
	deltaPaths, ok, err := readGitDiffPaths(ctx, repoDir, proofCommit, mergedCommit)
	if err != nil || !ok {
		return nil, false, err
	}
	merged := append(mainPaths, deltaPaths...)
	slices.Sort(merged)
	return slices.Compact(merged), true, nil
}

func readGitDiffPaths(ctx context.Context, repoDir, fromRef, toRef string) ([]string, bool, error) {
	raw, err := RunReadOnlyGit(ctx, repoDir, "diff", "--name-only", "--no-renames", "-z", fromRef, toRef)
	if err != nil {
		return nil, false, wrapMergeContextError(ctx, err)
	}
	if raw == "" {
		return nil, true, nil
	}
	var out []string
	for _, entry := range strings.Split(raw, "\x00") {
		if entry != "" {
			out = append(out, path.Clean(strings.ReplaceAll(entry, "\\", "/")))
		}
	}
	return out, true, nil
}

type commitGoIndex struct {
	repoDir       string
	commit        string
	modulePath    string
	pkgGoFiles    map[string][]string
	pkgTestFiles  map[string][]string
	allPkgDirs    map[string]struct{}
	nestedGoMods  map[string]struct{}
	parsedImports map[string]parsedPkgImports
}

type parsedPkgImports struct {
	localDeps []string
	hasEmbed  bool
}

func loadCommitGoIndex(ctx context.Context, repoDir, commit string) (*commitGoIndex, bool, error) {
	goModRaw, err := RunReadOnlyGit(ctx, repoDir, "show", commit+":go.mod")
	if err != nil {
		return nil, false, wrapMergeContextError(ctx, err)
	}
	modulePath, hasLocalReplace := parseGoModInfo(goModRaw)
	if modulePath == "" || hasLocalReplace {
		return nil, false, nil
	}
	treeRaw, err := RunReadOnlyGit(ctx, repoDir, "ls-tree", "-r", "--name-only", "-z", commit)
	if err != nil {
		return nil, false, wrapMergeContextError(ctx, err)
	}
	idx := &commitGoIndex{
		repoDir: repoDir, commit: commit, modulePath: modulePath,
		pkgGoFiles: make(map[string][]string), pkgTestFiles: make(map[string][]string),
		allPkgDirs: make(map[string]struct{}), nestedGoMods: make(map[string]struct{}),
		parsedImports: make(map[string]parsedPkgImports),
	}
	for _, entry := range strings.Split(treeRaw, "\x00") {
		if entry == "" {
			continue
		}
		p := path.Clean(strings.ReplaceAll(entry, "\\", "/"))
		dir := path.Dir(p)
		if dir == "." {
			dir = ""
		}
		if p != "go.mod" && path.Base(p) == "go.mod" {
			idx.nestedGoMods[dir] = struct{}{}
			continue
		}
		if !strings.HasSuffix(p, ".go") {
			continue
		}
		idx.allPkgDirs[dir] = struct{}{}
		if strings.HasSuffix(p, "_test.go") {
			idx.pkgTestFiles[dir] = append(idx.pkgTestFiles[dir], p)
		} else {
			idx.pkgGoFiles[dir] = append(idx.pkgGoFiles[dir], p)
		}
	}
	return idx, true, nil
}

func parseGoModInfo(raw string) (modulePath string, hasLocalReplace bool) {
	inReplace := false
	for _, line := range strings.Split(raw, "\n") {
		line, _, _ = strings.Cut(line, "//")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(trimmed, "module ") {
			if fields := strings.Fields(trimmed); len(fields) >= 2 {
				modulePath = strings.Trim(fields[1], `"`)
			}
			continue
		}
		if strings.HasPrefix(trimmed, "replace ") && strings.HasSuffix(trimmed, "(") {
			inReplace = true
			continue
		}
		if inReplace {
			if trimmed == ")" {
				inReplace = false
			} else if replaceLineIsLocal(trimmed) {
				hasLocalReplace = true
			}
			continue
		}
		if rest, ok := strings.CutPrefix(trimmed, "replace "); ok && replaceLineIsLocal(rest) {
			hasLocalReplace = true
		}
	}
	return modulePath, hasLocalReplace
}

func replaceLineIsLocal(expr string) bool {
	_, rhs, ok := strings.Cut(expr, "=>")
	if !ok {
		return false
	}
	fields := strings.Fields(strings.TrimSpace(rhs))
	if len(fields) == 0 {
		return false
	}
	first := strings.Trim(fields[0], `"`)
	return strings.HasPrefix(first, "./") || strings.HasPrefix(first, "../") || strings.HasPrefix(first, "/")
}

func isIgnoredGoPatternDir(dir string) bool {
	if dir == "" {
		return false
	}
	for _, seg := range strings.Split(dir, "/") {
		if seg == "" || seg == "testdata" || seg == "vendor" || strings.HasPrefix(seg, ".") || strings.HasPrefix(seg, "_") {
			return true
		}
	}
	return false
}

func (idx *commitGoIndex) expandSpecs(specs []goTestPackageSpec) ([]string, bool) {
	seen := make(map[string]struct{})
	var targets []string
	for _, spec := range specs {
		matched := 0
		for dir := range idx.allPkgDirs {
			if !spec.recursive && dir != spec.dir {
				continue
			}
			if spec.recursive && ((dir != spec.dir && !strings.HasPrefix(dir, spec.dir+"/")) || isIgnoredGoPatternDir(dir)) {
				continue
			}
			matched++
			if _, dup := seen[dir]; !dup {
				seen[dir] = struct{}{}
				targets = append(targets, dir)
			}
		}
		if matched == 0 {
			return nil, false
		}
	}
	slices.Sort(targets)
	return targets, true
}

func (idx *commitGoIndex) isAffectedByChanges(ctx context.Context, specs []goTestPackageSpec, changedPaths []string) (bool, error) {
	for _, spec := range specs {
		if !spec.recursive {
			continue
		}
		prefix := spec.dir + "/"
		for _, ch := range changedPaths {
			if ch == spec.dir || strings.HasPrefix(ch, prefix) {
				return true, nil
			}
		}
	}
	targets, ok := idx.expandSpecs(specs)
	if !ok {
		return true, nil
	}
	watched, ok, err := idx.resolveTransitiveDeps(ctx, targets)
	if err != nil || !ok {
		return true, err
	}
	for _, ch := range changedPaths {
		if pathIntersectsWatchedDirs(ch, watched) {
			return true, nil
		}
	}
	return false, nil
}

func (idx *commitGoIndex) resolveTransitiveDeps(ctx context.Context, targets []string) (map[string]bool, bool, error) {
	watched := make(map[string]bool)
	targetSet := make(map[string]struct{}, len(targets))
	queue := slices.Clone(targets)
	for _, t := range targets {
		targetSet[t] = struct{}{}
	}
	for len(queue) > 0 {
		batch := make([]string, 0, len(queue))
		for _, dir := range queue {
			if _, seen := watched[dir]; seen {
				continue
			}
			if idx.hasNestedGoMod(dir) {
				return nil, false, nil
			}
			watched[dir] = false
			batch = append(batch, dir)
		}
		queue = queue[:0]
		if len(batch) == 0 {
			break
		}
		if ok, err := idx.loadBatchImports(ctx, batch, targetSet); err != nil || !ok {
			return nil, false, err
		}
		for _, dir := range batch {
			_, includeTests := targetSet[dir]
			info := idx.parsedImports[cacheKeyForPkg(dir, includeTests)]
			watched[dir] = info.hasEmbed
			for _, dep := range info.localDeps {
				if _, seen := watched[dep]; !seen {
					queue = append(queue, dep)
				}
			}
		}
	}
	return watched, true, nil
}

func cacheKeyForPkg(dir string, includeTests bool) string {
	if includeTests {
		return "T:" + dir
	}
	return "P:" + dir
}

func (idx *commitGoIndex) hasNestedGoMod(dir string) bool {
	if len(idx.nestedGoMods) == 0 {
		return false
	}
	for cur := dir; cur != ""; {
		if _, ok := idx.nestedGoMods[cur]; ok {
			return true
		}
		next := path.Dir(cur)
		if next == "." || next == cur {
			break
		}
		cur = next
	}
	return false
}

func (idx *commitGoIndex) loadBatchImports(ctx context.Context, dirs []string, targetSet map[string]struct{}) (bool, error) {
	type fileRef struct{ cacheKey, relPath string }
	var toRead []fileRef
	for _, dir := range dirs {
		_, includeTests := targetSet[dir]
		key := cacheKeyForPkg(dir, includeTests)
		if _, cached := idx.parsedImports[key]; cached {
			continue
		}
		files := idx.pkgGoFiles[dir]
		if includeTests {
			files = append(slices.Clone(files), idx.pkgTestFiles[dir]...)
		}
		if len(files) == 0 {
			return false, nil
		}
		idx.parsedImports[key] = parsedPkgImports{}
		for _, f := range files {
			toRead = append(toRead, fileRef{key, f})
		}
	}
	if len(toRead) == 0 {
		return true, nil
	}
	paths := make([]string, len(toRead))
	for i, ref := range toRead {
		paths[i] = ref.relPath
	}
	blobs, ok, err := readGitBlobsBatch(ctx, idx.repoDir, idx.commit, paths)
	if err != nil || !ok || len(blobs) != len(toRead) {
		return false, err
	}
	fset, modPrefix := token.NewFileSet(), idx.modulePath+"/"
	for i, ref := range toRead {
		parsed, parseErr := parser.ParseFile(fset, ref.relPath, blobs[i], parser.ImportsOnly|parser.ParseComments)
		if parseErr != nil {
			return false, nil
		}
		entry := idx.parsedImports[ref.cacheKey]
		entry.hasEmbed = entry.hasEmbed || hasGoEmbedComment(parsed.Comments)
		for _, imp := range parsed.Imports {
			impPath, unqErr := strconv.Unquote(imp.Path.Value)
			if unqErr != nil {
				return false, nil
			}
			if depDir, local := localImportDir(impPath, idx.modulePath, modPrefix); local && !slices.Contains(entry.localDeps, depDir) {
				entry.localDeps = append(entry.localDeps, depDir)
			}
		}
		idx.parsedImports[ref.cacheKey] = entry
	}
	return true, nil
}

func hasGoEmbedComment(groups []*ast.CommentGroup) bool {
	for _, cg := range groups {
		for _, c := range cg.List {
			if strings.HasPrefix(c.Text, "//go:embed ") || strings.HasPrefix(c.Text, "//go:embed\t") {
				return true
			}
		}
	}
	return false
}

func localImportDir(impPath, modulePath, modPrefix string) (string, bool) {
	if impPath == modulePath {
		return "", true
	}
	if depDir, ok := strings.CutPrefix(impPath, modPrefix); ok {
		return depDir, true
	}
	return "", false
}

func readGitBlobsBatch(ctx context.Context, repoDir, commit string, relPaths []string) ([][]byte, bool, error) {
	cmd := exec.CommandContext(ctx, "git", "-C", repoDir, "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "cat-file", "--batch")
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"), "LC_ALL=C", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
		"GIT_TERMINAL_PROMPT=0", "GIT_ALLOW_PROTOCOL=", "GIT_NO_LAZY_FETCH=1", "GIT_NO_REPLACE_OBJECTS=1", "GIT_OPTIONAL_LOCKS=0",
	}
	cmd.WaitDelay = 250 * time.Millisecond
	var input bytes.Buffer
	for _, p := range relPaths {
		fmt.Fprintf(&input, "%s:%s\n", commit, p)
	}
	cmd.Stdin = &input
	out, err := cmd.Output()
	if err != nil {
		return nil, false, wrapMergeContextError(ctx, err)
	}
	reader := bufio.NewReader(bytes.NewReader(out))
	blobs := make([][]byte, 0, len(relPaths))
	for range relPaths {
		header, readErr := reader.ReadString('\n')
		if readErr != nil {
			return nil, false, nil
		}
		fields := strings.Fields(header)
		if len(fields) != 3 || fields[1] != "blob" {
			return nil, false, nil
		}
		size, convErr := strconv.Atoi(fields[2])
		if convErr != nil || size < 0 || size > maxFastPathGoFileBytes {
			return nil, false, nil
		}
		buf := make([]byte, size)
		if _, fullErr := io.ReadFull(reader, buf); fullErr != nil {
			return nil, false, nil
		}
		if nl, nlErr := reader.ReadByte(); nlErr != nil || nl != '\n' {
			return nil, false, nil
		}
		blobs = append(blobs, buf)
	}
	return blobs, true, nil
}

func pathIntersectsWatchedDirs(changedPath string, watched map[string]bool) bool {
	p := strings.TrimPrefix(path.Clean(strings.ReplaceAll(changedPath, "\\", "/")), "./")
	if p == "" || p == "." {
		return true
	}
	dir := path.Dir(p)
	if dir == "." {
		dir = ""
	}
	if _, exact := watched[dir]; exact {
		return true
	}
	for wDir, hasEmbed := range watched {
		if wDir == "" {
			if hasEmbed || strings.HasPrefix(p, "testdata/") {
				return true
			}
			continue
		}
		if strings.HasPrefix(p, wDir+"/testdata/") || (hasEmbed && strings.HasPrefix(p, wDir+"/")) {
			return true
		}
	}
	return false
}
