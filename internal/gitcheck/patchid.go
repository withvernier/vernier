package gitcheck

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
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

func (r Repository) gitIsolatedCommand(ctx context.Context, args ...string) *exec.Cmd {
	cmd := r.gitCommand(ctx, append([]string{
		"-c", "core.hooksPath=/dev/null",
		"-c", "commit.gpgSign=false",
		"-c", "core.fsmonitor=false",
	}, args...)...)
	cmd.Env = append(cmd.Env, "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	return cmd
}

func (r Repository) gitPipe(ctx context.Context, leftArgs, rightArgs []string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()

	pr, pw, err := os.Pipe()
	if err != nil {
		return "", err
	}

	left := r.gitIsolatedCommand(ctx, leftArgs...)
	right := r.gitIsolatedCommand(ctx, rightArgs...)

	var out bytes.Buffer
	left.Stdout = pw
	right.Stdin = pr
	right.Stdout = &out

	if err := left.Start(); err != nil {
		_ = pw.Close()
		_ = pr.Close()
		return "", err
	}
	_ = pw.Close()

	if err := right.Start(); err != nil {
		_ = pr.Close()
		_ = left.Wait()
		return "", err
	}
	_ = pr.Close()

	leftErr := left.Wait()
	rightErr := right.Wait()
	if leftErr != nil {
		return "", leftErr
	}
	if rightErr != nil {
		return "", rightErr
	}
	return strings.TrimSpace(out.String()), nil
}

// CommitPatchID computes the stable git patch-id for one commit.
// Empty diffs and merge commits return ("", nil).
func (r Repository) CommitPatchID(ctx context.Context, sha string) (string, error) {
	if !shaPattern.MatchString(sha) {
		return "", errors.New("нужен полный SHA коммита")
	}
	out, err := r.gitPipe(
		ctx,
		[]string{"diff-tree", "-p", "--binary", "--no-ext-diff", "--no-color", "--no-renames", "--root", sha, "--"},
		[]string{"patch-id", "--stable"},
	)
	if err != nil {
		return "", err
	}
	fields := strings.Fields(out)
	if len(fields) == 0 || !shaPattern.MatchString(fields[0]) {
		return "", nil
	}
	return fields[0], nil
}

// FindPatchMatch scans up to maxScan recent commits on targetHead (default 50)
// for a distinct commit with the same stable git patch-id as acceptedSHA.
// Returns nil if acceptedSHA is already an ancestor of targetHead or no match is found.
func (r Repository) FindPatchMatch(ctx context.Context, acceptedSHA, targetHead string, maxScan int) *PatchHint {
	if !shaPattern.MatchString(acceptedSHA) || !shaPattern.MatchString(targetHead) {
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
	out, err := r.gitPipe(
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
		if candPatchID != targetPatchID || candSHA == acceptedSHA || !shaPattern.MatchString(candSHA) {
			continue
		}
		subject, _ := r.git(ctx, "show", "-s", "--format=%s", candSHA, "--")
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
