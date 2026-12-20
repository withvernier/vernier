package merge

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"vernier/internal/gitcheck/gitcmd"
)

const (
	defaultPatchMatchScan = 50
	patchMatchMethod      = "patch_id"
	patchMatchNote        = "Патч с тем же patch-id уже есть в целевой ветке (вероятно, после rebase/squash). Для строгого A0 git_proof подайте новый SHA или слейте исходный коммит."
)

// PatchHint describes a read-only heuristic match found via git patch-id --stable.
// It is strictly informational and never satisfies A0 git_proof or enables merging.
type PatchHint struct {
	Commit  string `json:"commit"`
	Subject string `json:"subject,omitempty"`
	PatchID string `json:"patchId"`
	Method  string `json:"method"`
	Note    string `json:"note"`
}

// CommitPatchID computes the stable git patch-id for one commit.
// Empty diffs and merge commits return ("", nil).
func (r Engine) CommitPatchID(ctx context.Context, sha string) (string, error) {
	if !gitcmd.SHAPattern.MatchString(sha) {
		return "", errors.New("нужен полный SHA коммита")
	}
	out, err := r.Pipe(
		ctx,
		[]string{"diff-tree", "-p", "--binary", "--no-ext-diff", "--no-color", "--no-renames", "--root", sha, "--"},
		[]string{"patch-id", "--stable"},
	)
	if err != nil {
		return "", err
	}
	fields := strings.Fields(out)
	if len(fields) == 0 || !gitcmd.SHAPattern.MatchString(fields[0]) {
		return "", nil
	}
	return fields[0], nil
}

// FindPatchMatch scans up to maxScan recent commits on targetHead (default 50)
// for a distinct commit with the same stable git patch-id as acceptedSHA.
// Returns nil if acceptedSHA is already an ancestor of targetHead or no match is found.
func (r Engine) FindPatchMatch(ctx context.Context, acceptedSHA, targetHead string, maxScan int) *PatchHint {
	if !gitcmd.SHAPattern.MatchString(acceptedSHA) || !gitcmd.SHAPattern.MatchString(targetHead) {
		return nil
	}
	if acceptedSHA == targetHead || r.Contains(ctx, acceptedSHA, targetHead) {
		return nil
	}
	if maxScan <= 0 {
		maxScan = defaultPatchMatchScan
	}
	targetPatchID, err := r.CommitPatchID(ctx, acceptedSHA)
	if err != nil || targetPatchID == "" {
		return nil
	}
	out, err := r.Pipe(
		ctx,
		[]string{
			"log", "-p", "--binary", "--no-ext-diff", "--no-color", "--no-renames", "--root",
			fmt.Sprintf("--max-count=%d", maxScan),
			targetHead, "--",
		},
		[]string{"patch-id", "--stable"},
	)
	if err != nil || out == "" {
		return nil
	}
	for line := range strings.SplitSeq(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		candPatchID, candSHA := fields[0], fields[1]
		if candPatchID != targetPatchID || candSHA == acceptedSHA || !gitcmd.SHAPattern.MatchString(candSHA) {
			continue
		}
		subject, _ := r.Run(ctx, "show", "-s", "--format=%s", candSHA, "--")
		return &PatchHint{
			Commit:  candSHA,
			Subject: subject,
			PatchID: targetPatchID,
			Method:  patchMatchMethod,
			Note:    patchMatchNote,
		}
	}
	return nil
}
