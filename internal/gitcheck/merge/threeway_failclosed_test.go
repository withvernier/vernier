package merge

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"vernier/internal/gitcheck/gitcmd"
)

func TestThreeWayMergeFailClosedOnCorruptGitConfig(t *testing.T) {
	eng, plan := initDivergedAuthorTestRepo(t)
	commonDir, err := eng.CommonDir(t.Context())
	if err != nil {
		t.Fatalf("CommonDir: %v", err)
	}

	// Corrupt .git/config so `git config --name-only --null --list` fails.
	cfgPath := filepath.Join(commonDir, "config")
	if err := os.WriteFile(cfgPath, []byte("[core\n\tbroken\n"), 0o600); err != nil {
		t.Fatalf("corrupt config: %v", err)
	}

	if args, err := eng.isolatedMergeConfigArgs(t.Context()); err == nil || args != nil {
		t.Fatalf("expected isolatedMergeConfigArgs to fail closed on corrupt config, got args=%v err=%v", args, err)
	}

	treeOID, err := eng.WriteMergeTreeWithStructural(t.Context(), plan.TargetHead, plan.SHA, nil)
	if err == nil || treeOID != "" {
		t.Fatalf("expected WriteMergeTreeWithStructural to fail closed on corrupt config, got treeOID=%q err=%v", treeOID, err)
	}
	var opErr gitcmd.OpError
	if !errors.As(err, &opErr) || !strings.Contains(err.Error(), "конфигурацию Git") {
		t.Fatalf("expected config-read OpError before merge-tree, got %T: %v", err, err)
	}

	idxFile := filepath.Join(t.TempDir(), "index")
	if runner, err := eng.isolatedIndexRunner(t.Context(), commonDir, eng.Path, idxFile); err == nil || runner != nil {
		t.Fatalf("expected isolatedIndexRunner to fail closed on corrupt config, got runner=%v err=%v", runner != nil, err)
	}
}

func TestIsolatedMergeConfigArgsDisablesExecutableDriversAndRespectsCancel(t *testing.T) {
	eng, plan := initDivergedAuthorTestRepo(t)
	marker := filepath.Join(t.TempDir(), "driver-ran")

	if _, err := eng.Run(t.Context(), "config", "merge.evil.driver", "touch "+marker); err != nil {
		t.Fatalf("set merge driver: %v", err)
	}
	if _, err := eng.Run(t.Context(), "config", "filter.evil.clean", "touch "+marker); err != nil {
		t.Fatalf("set filter clean: %v", err)
	}

	args, err := eng.isolatedMergeConfigArgs(t.Context())
	if err != nil {
		t.Fatalf("isolatedMergeConfigArgs: %v", err)
	}
	if !slices.Contains(args, "merge.evil.driver=") {
		t.Fatalf("expected merge.evil.driver to be cleared in args: %v", args)
	}
	if !slices.Contains(args, "filter.evil.clean=") {
		t.Fatalf("expected filter.evil.clean to be cleared in args: %v", args)
	}

	treeOID, err := eng.WriteMergeTreeWithStructural(t.Context(), plan.TargetHead, plan.SHA, nil)
	if err != nil || !gitcmd.SHAPattern.MatchString(treeOID) {
		t.Fatalf("WriteMergeTreeWithStructural failed: treeOID=%q err=%v", treeOID, err)
	}
	if _, statErr := os.Stat(marker); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("executable merge driver or filter must not run, marker stat err=%v", statErr)
	}

	canceledCtx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := eng.WriteMergeTreeWithStructural(canceledCtx, plan.TargetHead, plan.SHA, nil); err == nil {
		t.Fatal("expected WriteMergeTreeWithStructural to fail on canceled context")
	}
}
