package merge

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"sort"
	"strings"

	"vernier/internal/gitcheck/gitcmd"
)

// BatchConflict records a branch that cannot be combined into the contactless batch merge.
type BatchConflict struct {
	Plan      Integration `json:"plan"`
	Conflicts []string    `json:"conflicts,omitempty"`
	Reason    string      `json:"reason,omitempty"`
}

// BatchCompatibility describes the maximal conflict-free subset of accepted merge plans
// computed via contactless git merge-tree chaining without mutating refs or the working tree.
type BatchCompatibility struct {
	TargetHead      string          `json:"targetHead,omitempty"`
	Compatible      []Integration   `json:"compatible"`
	Conflicts       []BatchConflict `json:"conflicts,omitempty"`
	CombinedTreeOID string          `json:"combinedTreeOid,omitempty"`
	CombinedCommit  string          `json:"combinedCommit,omitempty"`
	AppliedCommits  []string        `json:"appliedCommits,omitempty"`
}

// CheckBatchCompatibility chains contactless merge-tree checks across mergeable plans.
// It never touches refs, the index, or the working copy.
func (r Engine) CheckBatchCompatibility(ctx context.Context, targetHead string, plans []Integration) BatchCompatibility {
	res, _, _ := r.checkBatchCompatibility(ctx, targetHead, plans)
	return res
}

func (r Engine) checkBatchCompatibility(ctx context.Context, targetHead string, plans []Integration) (BatchCompatibility, string, string) {
	res := BatchCompatibility{
		TargetHead: targetHead,
		Compatible: []Integration{},
	}
	if !gitcmd.SHAPattern.MatchString(targetHead) || len(plans) == 0 {
		return res, "", ""
	}
	ordered := make([]Integration, 0, len(plans))
	for _, p := range plans {
		if !p.CanMerge || len(p.Warnings) > 0 || p.MergeBlocked != "" || !gitcmd.SHAPattern.MatchString(p.SHA) {
			continue
		}
		if p.TargetHead != "" && p.TargetHead != targetHead {
			continue
		}
		ordered = append(ordered, p)
	}
	sort.Slice(ordered, func(i, j int) bool {
		if ordered[i].SHA != ordered[j].SHA {
			return ordered[i].SHA < ordered[j].SHA
		}
		return ordered[i].Source < ordered[j].Source
	})

	curCommit := targetHead
	curTree := ""
	lastParent1 := ""
	lastParent2 := ""
	for _, p := range ordered {
		tip := p.sourceTip()
		if _, err := r.MergeBase(ctx, curCommit, tip); err != nil {
			res.Conflicts = append(res.Conflicts, BatchConflict{
				Plan:   p,
				Reason: "у целевой и исходной веток нет общего предка для пакетного слияния",
			})
			continue
		}
		treeOID, conflicts, err := r.mergeTreeContactless(ctx, curCommit, tip)
		if err != nil {
			res.Conflicts = append(res.Conflicts, BatchConflict{
				Plan:      p,
				Conflicts: conflicts,
				Reason:    err.Error(),
			})
			continue
		}
		nextCommit, err := r.createBatchTempCommit(ctx, treeOID, curCommit, tip, batchMergeMessage(p, r.Branch))
		if err != nil {
			res.Conflicts = append(res.Conflicts, BatchConflict{
				Plan:   p,
				Reason: err.Error(),
			})
			continue
		}
		lastParent1 = curCommit
		lastParent2 = tip
		curCommit = nextCommit
		curTree = treeOID
		res.Compatible = append(res.Compatible, p)
		res.AppliedCommits = append(res.AppliedCommits, nextCommit)
	}
	if len(res.Compatible) > 0 {
		res.CombinedTreeOID = curTree
		res.CombinedCommit = curCommit
	}
	return res, lastParent1, lastParent2
}

func (r Engine) safeMergeTreeArgs(ctx context.Context, leftSHA, rightSHA string) ([]string, error) {
	args := []string{
		"-c", "core.hooksPath=/dev/null",
		"-c", "core.fsmonitor=false",
	}
	// Disable any local executable merge drivers or content filters (mirrors writeMergeTree).
	keys, err := r.Run(ctx, "config", "--name-only", "--null", "--list")
	if err != nil {
		return nil, errors.New("не удалось прочитать конфигурацию Git перед пакетным слиянием")
	}
	for key := range strings.SplitSeq(keys, "\x00") {
		if isExecutableGitConfig(key) {
			args = append(args, "-c", key+"=")
		}
	}
	return append(args, "merge-tree", "--write-tree", "--name-only", "--no-messages", "-z", leftSHA, rightSHA), nil
}

func (r Engine) mergeTreeContactless(ctx context.Context, leftSHA, rightSHA string) (string, []string, error) {
	args, err := r.safeMergeTreeArgs(ctx, leftSHA, rightSHA)
	if err != nil {
		return "", nil, err
	}
	cmd := r.Command(ctx, args...)
	cmd.Env = append(cmd.Env,
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_ALLOW_PROTOCOL=",
	)
	out, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
			conflicts := parseMergeTreeConflicts(out)
			return "", conflicts, errors.New("конфликт при пакетной проверке 3-way слияния")
		}
		return "", nil, errors.New("не удалось вычислить дерево пакетного слияния")
	}
	treeOID, _, ok := bytes.Cut(out, []byte{0})
	if !ok || !gitcmd.SHAPattern.MatchString(string(treeOID)) {
		return "", nil, errors.New("Git вернул некорректный OID дерева пакетного слияния")
	}
	return string(treeOID), nil, nil
}

func parseMergeTreeConflicts(out []byte) []string {
	parts := bytes.Split(out, []byte{0})
	if len(parts) < 2 {
		return nil
	}
	var paths []string
	for _, raw := range parts[1:] {
		if len(raw) == 0 {
			break
		}
		paths = append(paths, string(raw))
	}
	slices.Sort(paths)
	return slices.Compact(paths)
}

func batchMergeMessage(plan Integration, defaultTarget string) string {
	source := strings.TrimSpace(plan.Source)
	target := strings.TrimSpace(plan.Target)
	if target == "" {
		target = strings.TrimSpace(defaultTarget)
	}
	if source != "" && target != "" {
		return fmt.Sprintf("merge %s into %s", source, target)
	}
	if source != "" {
		return fmt.Sprintf("merge %s", source)
	}
	if target != "" {
		return fmt.Sprintf("merge into %s", target)
	}
	return "merge batch step"
}

func (r Engine) createBatchTempCommit(ctx context.Context, treeOID, parent1, parent2, message string) (string, error) {
	authorName := strings.TrimSpace(os.Getenv("GIT_AUTHOR_NAME"))
	if authorName == "" {
		authorName = "Vernier Desk"
	}
	authorEmail := strings.TrimSpace(os.Getenv("GIT_AUTHOR_EMAIL"))
	if authorEmail == "" {
		authorEmail = "vrn-desk@local"
	}
	message = strings.TrimSpace(message)
	if message == "" {
		message = "merge batch step"
	}
	cmd := r.Command(ctx,
		"-c", "core.hooksPath=/dev/null",
		"-c", "commit.gpgSign=false",
		"-c", "core.fsmonitor=false",
		"-c", "user.name="+authorName,
		"-c", "user.email="+authorEmail,
		"commit-tree", treeOID,
		"-p", parent1, "-p", parent2,
		"-m", message,
	)
	cmd.Env = append(cmd.Env,
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_ALLOW_PROTOCOL=",
	)
	out, err := cmd.Output()
	if err != nil {
		return "", errors.New("не удалось создать временный коммит пакетной проверки")
	}
	sha := strings.TrimSpace(string(out))
	if !gitcmd.SHAPattern.MatchString(sha) {
		return "", errors.New("Git вернул некорректный SHA пакетного коммита")
	}
	return sha, nil
}
