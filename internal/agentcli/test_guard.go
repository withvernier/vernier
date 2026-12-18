package agentcli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"vernier/internal/gitcheck"
)

func testGuardCommand(ctx context.Context, args []string, out io.Writer) error {
	f := flags("test-guard")
	baseRef := f.String("base", "", "")
	headRef := f.String("head", "", "")
	worktree := f.Bool("worktree", false, "")
	dir := f.String("dir", ".", "")
	if err := f.Parse(args); err != nil || f.NArg() != 0 {
		return errors.New(usage)
	}

	base := strings.TrimSpace(*baseRef)
	head := strings.TrimSpace(*headRef)
	if *worktree && head != "" {
		return errors.New("укажите либо -head, либо -worktree")
	}
	if !*worktree && base == "" && head != "" {
		return errors.New("укажите -base SHA для сравнения с -head")
	}

	targetDir := strings.TrimSpace(*dir)
	if targetDir == "" {
		targetDir = "."
	}
	absDir, err := filepath.Abs(targetDir)
	if err != nil {
		return err
	}
	root, err := gitResolveTopLevel(ctx, absDir)
	if err != nil {
		return err
	}

	repo := gitcheck.Repository{Path: root}

	var report gitcheck.TestWeakeningReport
	useWorktree := *worktree || (base == "" && head == "")
	if useWorktree {
		if base == "" {
			base = "HEAD"
		}
		baseSHA, err := gitResolveCommit(ctx, root, base)
		if err != nil {
			return err
		}
		report, err = repo.CheckWorktreeTestWeakening(ctx, baseSHA, root)
		if err != nil {
			return err
		}
	} else {
		if head == "" {
			head = "HEAD"
		}
		baseSHA, err := gitResolveCommit(ctx, root, base)
		if err != nil {
			return err
		}
		headSHA, err := gitResolveCommit(ctx, root, head)
		if err != nil {
			return err
		}
		report, err = repo.CheckTestWeakening(ctx, baseSHA, headSHA)
		if err != nil {
			return err
		}
	}

	if !report.Passed && report.Remediation == nil && len(report.Findings) > 0 {
		report.Remediation = report.Findings[0].Remediation
	}
	if err := json.NewEncoder(out).Encode(report); err != nil {
		return err
	}
	if !report.Passed {
		return fmt.Errorf("обнаружено ослабление тестов (%d): test-guard:%s", len(report.Findings), report.Digest)
	}
	return nil
}

func gitResolveTopLevel(ctx context.Context, dir string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "-C", dir, "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "rev-parse", "--show-toplevel")
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "LC_ALL=C", "GIT_TERMINAL_PROMPT=0", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
	raw, err := cmd.Output()
	if err != nil {
		return "", errors.New("репозиторий Git не найден")
	}
	root := strings.TrimSpace(string(raw))
	if physical, err := filepath.EvalSymlinks(root); err == nil {
		root = physical
	}
	return root, nil
}

func gitResolveCommit(ctx context.Context, root, ref string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "-C", root, "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "rev-parse", "--verify", ref+"^{commit}")
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "LC_ALL=C", "GIT_TERMINAL_PROMPT=0", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
	raw, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("коммит %q не найден в репозитории", ref)
	}
	return strings.TrimSpace(string(raw)), nil
}
