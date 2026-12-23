package coordination

import (
	"context"
	"errors"
	"os/exec"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/mod/modfile"

	"vernier/internal/coordinator"
	"vernier/internal/gitcheck/gitcmd"
	"vernier/internal/openspec"
)

type retrospectiveCommit struct {
	sha     string
	parents []string
	at      time.Time
	reverts string
}

type retrospectiveCorrection struct {
	run                int64
	anchor, original   string
	submissions, paths []string
	at                 time.Time
}

type retrospectiveGit struct {
	repo     gitcmd.Repo
	head     string
	arch     openspec.Architecture
	commits  []retrospectiveCommit
	objects  map[string]bool
	ancestry map[[2]string]bool
}

const retrospectiveArchitecture = "openspec/architecture.yaml"

var retrospectiveRevert = regexp.MustCompile(`(?m)^This reverts commit ([0-9a-f]{40}(?:[0-9a-f]{24})?)(?:\.$|, reversing$)`)

func readRetrospectiveGit(ctx context.Context, repo gitcmd.Repo, branch string) (*retrospectiveGit, error) {
	head, err := repo.Head(ctx, branch)
	if err != nil {
		return nil, err
	}
	g := &retrospectiveGit{repo: repo, head: head, objects: map[string]bool{head: true}, ancestry: make(map[[2]string]bool)}
	blobs, err := g.blobs(ctx, head, []string{retrospectiveArchitecture})
	if err != nil || blobs[retrospectiveArchitecture] == "" {
		return g, err
	}
	body, err := repo.Raw(ctx, "cat-file", "blob", blobs[retrospectiveArchitecture])
	if err != nil {
		return nil, err
	}
	g.arch, err = openspec.ParseArchitecture(string(body))
	if err != nil {
		return nil, err
	}
	raw, err := repo.Raw(ctx, "log", "--first-parent", "-z", "--max-count="+strconv.Itoa(retrospectiveLimit),
		"--format=%H%x00%P%x00%ct%x00%B", head, "--")
	if err != nil {
		return nil, err
	}
	fields := strings.Split(strings.TrimSuffix(string(raw), "\x00"), "\x00")
	if len(fields)%4 != 0 {
		return nil, errors.New("invalid retrospective Git history")
	}
	for i := 0; i < len(fields); i += 4 {
		sec, err := strconv.ParseInt(fields[i+2], 10, 64)
		if err != nil || !gitcmd.SHAPattern.MatchString(fields[i]) {
			return nil, errors.New("invalid retrospective Git commit record")
		}
		c := retrospectiveCommit{sha: fields[i], parents: strings.Fields(fields[i+1]), at: time.Unix(sec, 0).UTC()}
		if match := retrospectiveRevert.FindStringSubmatch(fields[i+3]); match != nil {
			c.reverts = match[1]
		}
		g.commits = append(g.commits, c)
		g.objects[c.sha] = true
	}
	return g, nil
}

func (g *retrospectiveGit) corrections(ctx context.Context, undos []retrospectiveUndo, since, now time.Time) ([]retrospectiveCorrection, error) {
	bySHA := make(map[string]retrospectiveCommit, len(g.commits))
	for _, c := range g.commits {
		bySHA[c.sha] = c
	}
	var out []retrospectiveCorrection
	recorded := make(map[string]bool)
	for _, undo := range undos {
		correction, err := g.undoCorrection(ctx, undo, bySHA[undo.reverted])
		if err != nil {
			return nil, err
		}
		if len(correction.paths) > 0 {
			out = append(out, correction)
			recorded[undo.reverted] = true
		}
	}
	for _, c := range g.commits {
		if c.reverts == "" || c.at.Before(since) || !c.at.Before(now) || len(c.parents) == 0 || recorded[c.sha] {
			continue
		}
		old, err := g.explicitCorrection(ctx, c, bySHA[c.reverts])
		if err != nil {
			return nil, err
		}
		if len(old.paths) > 0 {
			out = append(out, old)
		}
	}
	return out, nil
}

func (g *retrospectiveGit) explicitCorrection(ctx context.Context, c, old retrospectiveCommit) (retrospectiveCorrection, error) {
	ok, err := g.ancestor(ctx, c.reverts, c.parents[0])
	if !ok || err != nil {
		return retrospectiveCorrection{}, err
	}
	if old.sha == "" {
		record, err := g.repo.Run(ctx, "rev-list", "--parents", "-1", c.reverts)
		if err != nil {
			return retrospectiveCorrection{}, err
		}
		details := strings.Fields(record)
		if len(details) == 0 {
			return retrospectiveCorrection{}, errors.New("missing retrospective reverted commit")
		}
		old = retrospectiveCommit{sha: details[0], parents: details[1:]}
	}
	if len(old.parents) == 0 {
		return retrospectiveCorrection{}, nil
	}
	paths, err := g.correctionPaths(ctx, old.parents[0], old.sha, c.parents[0], c.sha)
	return retrospectiveCorrection{anchor: c.sha, original: old.sha, paths: paths, at: c.at,
		submissions: append([]string{old.sha}, old.parents[1:]...)}, err
}

func (g *retrospectiveGit) undoCorrection(ctx context.Context, undo retrospectiveUndo, c retrospectiveCommit) (retrospectiveCorrection, error) {
	if c.sha == "" || undo.before == undo.merged || (undo.reverted != undo.before && len(c.parents) == 0) {
		return retrospectiveCorrection{}, nil
	}
	ok, err := g.ancestor(ctx, undo.before, undo.merged)
	if !ok || err != nil {
		return retrospectiveCorrection{}, err
	}
	from := undo.merged
	if undo.reverted != undo.before {
		from = c.parents[0]
		ok, err = g.ancestor(ctx, undo.merged, from)
		if !ok || err != nil {
			return retrospectiveCorrection{}, err
		}
	}
	paths, err := g.correctionPaths(ctx, undo.before, undo.merged, from, undo.reverted)
	return retrospectiveCorrection{run: undo.run, anchor: c.sha, original: undo.merged, paths: paths, at: undo.at}, err
}

func (g *retrospectiveGit) correctionPaths(ctx context.Context, before, original, parent, correction string) ([]string, error) {
	affected, err := g.changedPaths(ctx, before, original)
	if err != nil || len(affected) == 0 {
		return nil, err
	}
	changed, err := g.changedPaths(ctx, parent, correction)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(changed, func(name string) bool {
		_, found := slices.BinarySearch(affected, name)
		return !found
	}), nil
}

func (g *retrospectiveGit) changedPaths(ctx context.Context, from, to string) ([]string, error) {
	raw, err := g.repo.Raw(ctx, "diff", "--name-only", "--no-renames", "--no-ext-diff", "-z", from, to, "--")
	if err != nil {
		return nil, err
	}
	paths := strings.Split(string(raw), "\x00")
	paths = slices.DeleteFunc(paths, func(name string) bool { return !validRetrospectivePath(name) })
	slices.Sort(paths)
	return slices.Compact(paths), nil
}

func validRetrospectivePath(name string) bool {
	return len(name) <= maxRetrospectivePathBytes && gitcmd.ValidPath(name) && strings.TrimSpace(name) == name
}

func (g *retrospectiveGit) hasCommit(ctx context.Context, sha string) (bool, error) {
	if !gitcmd.SHAPattern.MatchString(sha) {
		return false, nil
	}
	if exists, found := g.objects[sha]; found {
		return exists, nil
	}
	resolved, err := g.repo.Run(ctx, "rev-parse", "--verify", "--quiet", sha+"^{commit}")
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		err = nil // The object has been pruned or is not a commit.
	}
	if err != nil {
		return false, err
	}
	g.objects[sha] = resolved == sha
	return resolved == sha, nil
}

func (g *retrospectiveGit) ancestor(ctx context.Context, base, head string) (bool, error) {
	key := [2]string{base, head}
	if value, ok := g.ancestry[key]; ok {
		return value, nil
	}
	for _, sha := range key {
		if exists, err := g.hasCommit(ctx, sha); !exists || err != nil {
			return false, err
		}
	}
	ok, err := g.repo.IsAncestor(ctx, base, head)
	if err == nil {
		g.ancestry[key] = ok
	}
	return ok, err
}

func (g *retrospectiveGit) blobs(ctx context.Context, rev string, paths []string) (map[string]string, error) {
	result := make(map[string]string)
	if len(paths) == 0 {
		return result, nil
	}
	raw, err := g.repo.Raw(ctx, append([]string{"--literal-pathspecs", "ls-tree", "-z", "--full-tree", rev, "--"}, paths...)...)
	if err != nil {
		return nil, err
	}
	for entry := range strings.SplitSeq(string(raw), "\x00") {
		meta, name, ok := strings.Cut(entry, "\t")
		fields := strings.Fields(meta)
		if ok && len(fields) == 3 && (fields[0] == "100644" || fields[0] == "100755") {
			result[name] = fields[2]
		}
	}
	return result, nil
}

func (g *retrospectiveGit) currentFindings(ctx context.Context, findings []retrospectiveFinding) ([]retrospectiveFinding, error) {
	paths := make(map[string]bool)
	for _, f := range findings {
		if validRetrospectivePath(f.Path) {
			paths[f.Path] = true
		}
	}
	if len(paths) == 0 {
		return nil, nil
	}
	names := []string{retrospectiveArchitecture}
	for name := range paths {
		names = append(names, name)
	}
	slices.Sort(names)
	current, err := g.blobs(ctx, g.head, slices.Compact(names))
	if err != nil {
		return nil, err
	}
	byAnchor := make(map[string][]string)
	for _, f := range findings {
		if current[f.Path] != "" {
			byAnchor[f.anchor] = append(byAnchor[f.anchor], f.Path)
		}
	}
	observed := map[string]map[string]string{g.head: current}
	for anchor, paths := range byAnchor {
		if anchor == g.head {
			continue
		}
		paths = append(paths, retrospectiveArchitecture)
		slices.Sort(paths)
		blobs, err := g.blobs(ctx, anchor, slices.Compact(paths))
		if err != nil {
			return nil, err
		}
		observed[anchor] = blobs
	}
	architectures := map[string]openspec.Architecture{current[retrospectiveArchitecture]: g.arch}
	var fresh []retrospectiveFinding
	for _, f := range findings {
		when := observed[f.anchor]
		if current[f.Path] != "" && current[f.Path] == when[f.Path] && when[retrospectiveArchitecture] != "" {
			same, err := g.samePathOwner(ctx, architectures, when[retrospectiveArchitecture], f.Path)
			if err != nil {
				return nil, err
			}
			if !same {
				continue
			}
			safe, err := retrospectiveSafeFinding(ctx, f)
			if err != nil {
				return nil, err
			}
			if safe {
				fresh = append(fresh, f)
			}
		}
	}
	return fresh, nil
}

func (g *retrospectiveGit) samePathOwner(ctx context.Context, architectures map[string]openspec.Architecture, blob, name string) (bool, error) {
	before, ok := architectures[blob]
	if !ok {
		raw, err := g.repo.Raw(ctx, "cat-file", "blob", blob)
		if err != nil {
			return false, err
		}
		before, err = openspec.ParseArchitecture(string(raw))
		if err != nil {
			return false, nil
		}
		architectures[blob] = before
	}
	current := openspec.ResolvePathHints(g.arch, []string{name})
	historical := openspec.ResolvePathHints(before, []string{name})
	return len(current) == 1 && len(historical) == 1 && current[0].Component == historical[0].Component, nil
}

// Older episode projections omit the package. Recover it only for a named
// test declared in the single path-attributed Go package at the observed SHA.
func (g *retrospectiveGit) fillEpisodeTestPackages(ctx context.Context, sha string, trace *coordinator.EpisodeTrace) error {
	points := make(map[string]*coordinator.TurningPoint)
	for i := range trace.TurningPoints {
		point := &trace.TurningPoints[i]
		if point.Kind == coordinator.TPTestFail {
			points[point.ID] = point
			if len(point.Paths) == 1 {
				if err := g.fillTestPackage(ctx, sha, point.Paths[0], point.Failure); err != nil {
					return err
				}
			}
		}
	}
	for i := range trace.TestArcs {
		arc := &trace.TestArcs[i]
		if point := points[arc.FailTP]; point != nil && len(point.Paths) == 0 && len(arc.EditsBefore) == 1 {
			if err := g.fillTestPackage(ctx, sha, arc.EditsBefore[0], point.Failure); err != nil {
				return err
			}
			if point.Failure == nil && arc.Attempts == 1 {
				if err := g.fillTestPackage(ctx, sha, arc.EditsBefore[0], arc.Failure); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (g *retrospectiveGit) fillTestPackage(ctx context.Context, sha, name string, failure *coordinator.TestFailureDigest) error {
	if failure == nil || len(failure.Packages) != 0 || len(failure.FailedTests) != 1 ||
		!validRetrospectivePath(name) || !strings.HasSuffix(name, ".go") {
		return nil
	}
	baseTest, _, _ := strings.Cut(failure.FailedTests[0], "/")
	if !strings.HasPrefix(baseTest, "Test") || !retrospectiveTestSymbol.MatchString(baseTest) {
		return nil
	}
	dir := path.Dir(name)
	decl, err := g.repo.Run(ctx, "--literal-pathspecs", "grep", "-l", "-F", "-e", "func "+baseTest+"(", sha, "--", dir)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return nil
	}
	if err != nil {
		return err
	}
	for _, match := range strings.Split(decl, "\n") {
		file := strings.TrimPrefix(match, sha+":")
		if path.Dir(file) != dir || !strings.HasSuffix(file, "_test.go") {
			continue
		}
		mod, err := g.blobs(ctx, sha, []string{"go.mod"})
		if err != nil || mod["go.mod"] == "" {
			return err
		}
		raw, err := g.repo.Raw(ctx, "cat-file", "blob", mod["go.mod"])
		if err != nil {
			return err
		}
		if module := modfile.ModulePath(raw); module != "" {
			failure.Packages = []string{path.Join(module, dir)}
		}
		break
	}
	return nil
}
