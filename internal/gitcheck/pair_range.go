package gitcheck

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"vernier/internal/gitcheck/gitcmd"
)

const maxPairRangeCommits = 4096

// PairCommit describes one linear commit inside a verified pair result range.
type PairCommit struct {
	SHA     string   `json:"sha"`
	Parent  string   `json:"parent"`
	Subject string   `json:"subject,omitempty"`
	Paths   []string `json:"paths,omitempty"`
}

// PairCommitRange is the verified linear commit chain base..tip for a pair result.
type PairCommitRange struct {
	BaseSHA      string       `json:"base_sha"`
	TipSHA       string       `json:"tip_sha"`
	TreeSHA      string       `json:"tree_sha"`
	Commits      []string     `json:"commits"`
	Details      []PairCommit `json:"details,omitempty"`
	TouchedPaths []string     `json:"touched_paths,omitempty"`
}

// PairRangePreviewResult holds commit summaries and aggregate diff stats for operator preview.
type PairRangePreviewResult struct {
	BaseSHA  string       `json:"base_sha"`
	TipSHA   string       `json:"tip_sha"`
	Commits  []PairCommit `json:"commits"`
	DiffStat string       `json:"diff_stat"`
}

func shortPairSHA(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

// CheckCompleteHistory verifies that the local repository is not a shallow clone.
func (r Repository) CheckCompleteHistory(ctx context.Context) error {
	shallow, err := r.git(ctx, "rev-parse", "--is-shallow-repository")
	if err != nil {
		return errors.New("не удалось проверить полноту истории локального репозитория")
	}
	if shallow != "false" {
		return errors.New("неполная история локального репозитория (shallow clone): приёмка pair остановлена")
	}
	return nil
}

// InspectPairRange verifies a non-empty linear commit chain base..tip, checks allowed
// paths for every commit individually, and collects the union of touched paths and tip tree SHA.
func (r Repository) InspectPairRange(ctx context.Context, base, tip string, scope []string) (PairCommitRange, error) {
	if err := r.CheckCompleteHistory(ctx); err != nil {
		return PairCommitRange{}, err
	}
	allowed, err := exactScope(scope)
	if err != nil {
		return PairCommitRange{}, err
	}
	if err := r.CheckCommit(ctx, base); err != nil {
		return PairCommitRange{}, errors.New("не удалось подтвердить базовый коммит pair-запуска: история неполна или изменена")
	}
	if err := r.CheckCommit(ctx, tip); err != nil {
		return PairCommitRange{}, errors.New("не удалось подтвердить вершину ветки pair-запуска: история неполна или изменена")
	}
	if base == tip {
		return PairCommitRange{}, errors.New("в ветке нет новых коммитов относительно базы pair-запуска")
	}
	ancestor, err := r.isAncestor(ctx, base, tip)
	if err != nil {
		return PairCommitRange{}, errors.New("не удалось проверить происхождение вершины от базы pair-запуска")
	}
	if !ancestor {
		return PairCommitRange{}, errors.New("история ветки была изменена: HEAD не содержит исходный коммит базы pair-запуска")
	}

	commits, err := r.listLinearPairCommits(ctx, base, tip)
	if err != nil {
		return PairCommitRange{}, err
	}
	treeSHA, err := r.CommitTreeSHA(ctx, tip)
	if err != nil {
		return PairCommitRange{}, err
	}
	details, touched, err := r.checkPairCommitsScope(ctx, base, commits, allowed)
	if err != nil {
		return PairCommitRange{}, err
	}
	return PairCommitRange{
		BaseSHA:      base,
		TipSHA:       tip,
		TreeSHA:      treeSHA,
		Commits:      commits,
		Details:      details,
		TouchedPaths: touched,
	}, nil
}

func (r Repository) listLinearPairCommits(ctx context.Context, base, tip string) ([]string, error) {
	raw, err := r.git(ctx, "rev-list", "--reverse", "--parents", "--max-count="+strconv.Itoa(maxPairRangeCommits+1), base+".."+tip, "--")
	if err != nil {
		return nil, errors.New("не удалось прочитать историю коммитов диапазона pair: история неполна")
	}
	if strings.TrimSpace(raw) == "" {
		return nil, errors.New("в ветке нет новых коммитов относительно базы pair-запуска")
	}
	lines := strings.Split(raw, "\n")
	if len(lines) > maxPairRangeCommits {
		return nil, fmt.Errorf("слишком много коммитов в диапазоне pair-запуска (более %d)", maxPairRangeCommits)
	}
	parsed := make([][]string, 0, len(lines))
	for _, line := range lines {
		fields := strings.Fields(line)
		if len(fields) == 0 || !shaPattern.MatchString(fields[0]) {
			return nil, errors.New("не удалось разобрать историю коммитов диапазона pair")
		}
		sha := fields[0]
		parents := fields[1:]
		if len(parents) > 1 {
			return nil, fmt.Errorf("в диапазоне обнаружен merge-коммит %s: pair принимает только одну линейную ветку без merge-коммитов", shortPairSHA(sha))
		}
		if len(parents) == 0 {
			return nil, fmt.Errorf("в диапазоне обнаружен коммит %s без родителя: история неполна", shortPairSHA(sha))
		}
		parsed = append(parsed, fields)
	}
	commits := make([]string, 0, len(parsed))
	expectedParent := base
	for _, fields := range parsed {
		sha, parent := fields[0], fields[1]
		if !shaPattern.MatchString(parent) || parent != expectedParent {
			return nil, fmt.Errorf("история ветки не является одной линейной цепочкой от %s до %s (коммит %s)", shortPairSHA(base), shortPairSHA(tip), shortPairSHA(sha))
		}
		commits = append(commits, sha)
		expectedParent = sha
	}
	if expectedParent != tip {
		return nil, errors.New("цепочка коммитов не сходится к вершине ветки: история неполна или изменена")
	}
	return commits, nil
}

func (r Repository) checkPairCommitsScope(ctx context.Context, base string, commits []string, allowed pathSet) ([]PairCommit, []string, error) {
	details := make([]PairCommit, 0, len(commits))
	touchedSet := make(map[string]bool)
	prev := base
	for _, sha := range commits {
		paths, err := r.diffPathsAllowed(ctx, prev, sha, allowed)
		if err != nil {
			return nil, nil, fmt.Errorf("коммит %s: %w", shortPairSHA(sha), err)
		}
		for _, p := range paths {
			touchedSet[p] = true
		}
		details = append(details, PairCommit{
			SHA:    sha,
			Parent: prev,
			Paths:  paths,
		})
		prev = sha
	}
	touched := make([]string, 0, len(touchedSet))
	for p := range touchedSet {
		touched = append(touched, p)
	}
	slices.Sort(touched)
	return details, touched, nil
}

// VerifyPairRangeMatch re-checks that base..tip still forms the exact recorded linear
// commit chain and produces the same tip tree SHA before merge.
func (r Repository) VerifyPairRangeMatch(ctx context.Context, expected PairCommitRange) error {
	if err := r.CheckCompleteHistory(ctx); err != nil {
		return err
	}
	if err := r.CheckCommit(ctx, expected.BaseSHA); err != nil {
		return errors.New("базовый коммит принятого pair-диапазона недоступен")
	}
	if err := r.CheckCommit(ctx, expected.TipSHA); err != nil {
		return errors.New("вершина принятого pair-диапазона недоступна")
	}
	treeSHA, err := r.CommitTreeSHA(ctx, expected.TipSHA)
	if err != nil {
		return err
	}
	if treeSHA != expected.TreeSHA {
		return fmt.Errorf("tree_sha вершины %s не совпадает с принятым снимком (%s != %s)", shortPairSHA(expected.TipSHA), shortPairSHA(treeSHA), shortPairSHA(expected.TreeSHA))
	}
	commits, err := r.listLinearPairCommits(ctx, expected.BaseSHA, expected.TipSHA)
	if err != nil {
		return err
	}
	if !slices.Equal(commits, expected.Commits) {
		return errors.New("список коммитов диапазона pair изменился после приёмки")
	}
	return nil
}

// CommitsBeforeBase returns commits reachable from baseSHA that are not yet in targetSHA.
// When baseSHA is already in targetSHA (including after target shifted forward), it returns nil.
func (r Repository) CommitsBeforeBase(ctx context.Context, targetSHA, baseSHA string) ([]string, error) {
	if err := r.CheckCompleteHistory(ctx); err != nil {
		return nil, err
	}
	if err := r.CheckCommit(ctx, targetSHA); err != nil {
		return nil, errors.New("не удалось подтвердить вершину целевой ветки")
	}
	if err := r.CheckCommit(ctx, baseSHA); err != nil {
		return nil, errors.New("не удалось подтвердить базовый коммит pair-запуска")
	}
	ancestor, err := r.isAncestor(ctx, baseSHA, targetSHA)
	if err != nil {
		return nil, errors.New("не удалось проверить происхождение базы от целевой ветки")
	}
	if ancestor {
		return nil, nil
	}
	if _, err := r.cmd().MergeBase(ctx, targetSHA, baseSHA); err != nil {
		if errors.Is(err, gitcmd.ErrNoMergeBase) {
			return nil, errors.New("база pair-запуска не имеет общего предка с целевой веткой")
		}
		return nil, errors.New("не удалось определить общий предок базы pair-запуска и целевой ветки")
	}
	raw, err := r.git(ctx, "rev-list", "--topo-order", "--max-count="+strconv.Itoa(maxPairRangeCommits+1), baseSHA, "^"+targetSHA, "--")
	if err != nil {
		return nil, errors.New("не удалось проверить историю коммитов до базы pair-запуска")
	}
	commits := strings.Fields(raw)
	if len(commits) > maxPairRangeCommits {
		return nil, fmt.Errorf("слишком много непринятых коммитов до базы pair-запуска (более %d)", maxPairRangeCommits)
	}
	return commits, nil
}

// PairRangePreview returns ordered commit summaries and aggregate diff stats for base..tip.
func (r Repository) PairRangePreview(ctx context.Context, base, tip string) (PairRangePreviewResult, error) {
	out := PairRangePreviewResult{BaseSHA: base, TipSHA: tip}
	if !shaPattern.MatchString(base) || !shaPattern.MatchString(tip) || base == tip {
		return out, errors.New("нужны различные полные SHA базы и вершины")
	}
	rawLog, err := r.gitRaw(ctx, "log", "--reverse", "--format=%x1e%H%x1f%P%x1f%s", "-n", strconv.Itoa(maxPairRangeCommits+1), base+".."+tip, "--")
	if err != nil {
		return out, errors.New("не удалось прочитать список коммитов диапазона pair")
	}
	for rec := range strings.SplitSeq(string(rawLog), "\x1e") {
		rec = strings.TrimRight(rec, "\r\n")
		if rec == "" {
			continue
		}
		fields := strings.SplitN(rec, "\x1f", 3)
		if len(fields) != 3 {
			continue
		}
		parent := ""
		if parents := strings.Fields(fields[1]); len(parents) > 0 {
			parent = parents[0]
		}
		out.Commits = append(out.Commits, PairCommit{
			SHA:     strings.TrimSpace(fields[0]),
			Parent:  parent,
			Subject: strings.TrimSpace(fields[2]),
		})
	}
	statRaw, err := r.gitRaw(ctx, "diff", "--stat", "--no-renames", "--no-ext-diff", "--no-textconv", "--no-color", base, tip, "--")
	if err != nil {
		return out, errors.New("не удалось вычислить совокупный diff диапазона pair")
	}
	out.DiffStat = strings.TrimRight(string(statRaw), "\r\n")
	return out, nil
}
