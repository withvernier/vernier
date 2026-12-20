package codecheck

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"vernier/internal/agentcli/deskclient"
	"vernier/internal/gitcheck"
)

type TestGuardOptions struct {
	Base     string
	Head     string
	Worktree bool
	Dir      string
}

func RunTestGuard(ctx context.Context, opts TestGuardOptions, out io.Writer) error {
	base := strings.TrimSpace(opts.Base)
	head := strings.TrimSpace(opts.Head)
	if opts.Worktree && head != "" {
		return errors.New("укажите либо -head, либо -worktree")
	}
	if !opts.Worktree && base == "" && head != "" {
		return errors.New("укажите -base SHA для сравнения с -head")
	}

	targetDir := strings.TrimSpace(opts.Dir)
	if targetDir == "" {
		targetDir = "."
	}
	absDir, err := filepath.Abs(targetDir)
	if err != nil {
		return err
	}
	root, err := deskclient.GitResolveTopLevel(ctx, absDir)
	if err != nil {
		return err
	}

	repo := gitcheck.Repository{Path: root}

	var report gitcheck.TestWeakeningReport
	useWorktree := opts.Worktree || (base == "" && head == "")
	if useWorktree {
		if base == "" {
			base = "HEAD"
		}
		baseSHA, err := deskclient.GitResolveCommit(ctx, root, base)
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
		baseSHA, err := deskclient.GitResolveCommit(ctx, root, base)
		if err != nil {
			return err
		}
		headSHA, err := deskclient.GitResolveCommit(ctx, root, head)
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
