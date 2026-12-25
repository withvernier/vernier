package merge

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"vernier/internal/desk/deskkit"
	"vernier/internal/gitcheck"
)

func TestMigrationVersionsCombinedCandidates(t *testing.T) {
	t.Setenv("VRN_MERGE_CHECKS", `{"*":"true"}`)
	repo, git, commit := initSuiteGitRepo(t)
	base := commit(migrationDirsPath, "db/migrations\n")
	paths := []string{"db/migrations/027_left.sql", "db/migrations/27_right.sql"}
	plans := make([]gitcheck.Integration, 0, len(paths))
	for i, branch := range []string{"left", "right"} {
		git("switch", "-c", branch, base)
		tip := commit(paths[i], "not executable SQL\n")
		p := gitcheck.Integration{
			Repo: repo.Key, Target: repo.Branch, TargetHead: base, Source: branch,
			SHA: tip, Commits: []string{tip}, CanMerge: true, MergeMode: gitcheck.MergeModeFastForward,
		}
		plans = append(plans, p)
		suite := migrationTestSuite(t, repo, base, []gitcheck.Integration{p}, false)
		proof, err := suite.FastForwardProofCancelable(t.Context(), repo, p)
		if err != nil || !proof.Passed {
			t.Fatalf("%s alone: proof = %+v, error = %v", branch, proof, err)
		}
	}

	t.Run("batch", func(t *testing.T) {
		suite := migrationTestSuite(t, repo, base, plans, true)
		_, compat, err := repo.CheckBatchIntegration(t.Context(), base, plans, suite.ID, suite.Run(repo))
		if len(compat.Compatible) != 2 || compat.CombinedTreeOID == "" {
			t.Fatalf("expected a Git-compatible batch: %+v, %v", compat, err)
		}
		requireMigrationConflict(t, err, "27", paths...)
		if got := git("rev-parse", "main"); got != base {
			t.Fatalf("main moved to %s", got)
		}
	})

	t.Run("three way", func(t *testing.T) {
		git("switch", "main")
		git("merge", "--ff-only", "left")
		p := plans[1]
		p.TargetHead, p.MergeMode, p.UpdateCheckout = plans[0].SHA, gitcheck.MergeModeThreeWay, true
		suite := migrationTestSuite(t, repo, p.TargetHead, []gitcheck.Integration{p}, false)
		_, err := repo.CheckIntegration(t.Context(), p, suite.ID, suite.Run(repo))
		requireMigrationConflict(t, err, "27", paths...)
		if got := git("rev-parse", "main"); got != p.TargetHead {
			t.Fatalf("main moved to %s", got)
		}
	})
}

func TestMigrationVersionsFastForward(t *testing.T) {
	t.Setenv("VRN_MERGE_CHECKS", `{"*":"true"}`)
	repo, git, commit := initSuiteGitRepo(t)
	base := commit(migrationDirsPath, "# One directory per line\n\n db/migrations \r\ndb/migrations/archive\n")
	git("switch", "-c", "incoming")
	for _, file := range []string{
		"db/migrations/27.sql",
		"db/migrations/00046_create.sql",
		"db/migrations/9223372036854775807_limit.sql",
		"db/migrations/probe_46.sql",
		"db/migrations/nested.sql/invalid.sql",
		"db/migrations/archive/46_history.sql",
		"other/46_a.sql",
		"other/046_b.sql",
	} {
		commit(file, "not executable SQL\n")
	}
	tip := commit(migrationDirsPath, "other\n")
	plan := gitcheck.Integration{TargetHead: base, SHA: tip}
	suite := migrationTestSuite(t, repo, base, []gitcheck.Integration{plan}, false)
	dirty := filepath.Join(repo.Path, "db/migrations/046_dirty.sql")
	if err := os.WriteFile(dirty, []byte("dirty\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	proof, err := suite.FastForwardProof(t.Context(), repo, plan, gitcheck.IntegrationProof{})
	if err != nil || !proof.Passed {
		t.Fatalf("valid tip: proof = %+v, error = %v", proof, err)
	}

	plan.SyncHead = commit("db/migrations/46_sync.sql", "new collision\n")
	got, err := suite.FastForwardProof(t.Context(), repo, plan, proof)
	requireMigrationConflict(t, err, "46", "db/migrations/00046_create.sql", "db/migrations/46_sync.sql")
	if got.Passed {
		t.Fatalf("accepted conflicting sync tree: %+v", got)
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	plan.SyncHead = ""
	got, err = suite.FastForwardProof(ctx, repo, plan, proof)
	if !errors.Is(err, context.Canceled) || got.Passed {
		t.Fatalf("reused supplied proof after cancellation: %+v, %v", got, err)
	}
	got, err = suite.RunCancelable(repo)(ctx, tip)
	if !errors.Is(err, context.Canceled) || got.Passed {
		t.Fatalf("reused cached proof after cancellation: %+v, %v", got, err)
	}
}

func TestMigrationVersionsConfigChangesInvalidateProof(t *testing.T) {
	repo, git, commit := initSuiteGitRepo(t)
	base := git("rev-parse", "main")
	git("switch", "-c", "incoming")
	const first, second = "db/migrations/00027_a.sql", "db/migrations/27_b.sql"
	commit(first, "one\n")
	commit(second, "two\n")
	tip := commit(migrationDirsPath, "db/migrations\n")

	suite := Suite{ID: "migration-config-cache", Commands: []string{"true"}}
	proof, err := suite.Run(repo)(t.Context(), tip)
	if err != nil || !proof.Passed {
		t.Fatalf("target without config: proof = %+v, error = %v", proof, err)
	}
	git("switch", "main")
	target := commit(migrationDirsPath, "db/migrations\n")
	got, err := suite.Run(repo)(t.Context(), tip)
	requireMigrationConflict(t, err, "27", first, second)
	if got.Passed {
		t.Fatalf("reused cached proof after target enabled migrations: %+v", got)
	}
	p := gitcheck.Integration{TargetHead: target, SHA: tip}
	got, err = suite.FastForwardProof(t.Context(), repo, p, proof)
	requireMigrationConflict(t, err, "27", first, second)
	if got.Passed {
		t.Fatalf("reused supplied proof after target enabled migrations: %+v", got)
	}

	p.TargetHead = base
	t.Setenv("VRN_MERGE_CHECKS", `{"*":"true"}`)
	old := migrationTestSuite(t, repo, base, []gitcheck.Integration{p}, false)
	oldProof, err := old.Run(repo)(t.Context(), tip)
	if err != nil || !old.Confirms(oldProof, proof.Tree) {
		t.Fatalf("pinned target without config: proof = %+v, error = %v", oldProof, err)
	}
	p.TargetHead = target
	current := migrationTestSuite(t, repo, target, []gitcheck.Integration{p}, false)
	got, err = current.FastForwardProof(t.Context(), repo, p, oldProof)
	requireMigrationConflict(t, err, "27", first, second)
	if got.Passed || current.ID == old.ID {
		t.Fatalf("built suite reused another target's proof: %+v", got)
	}
}

func TestMigrationVersionsRejectInvalidNamesAndConfig(t *testing.T) {
	repo, git, commit := initSuiteGitRepo(t)
	base := commit(migrationDirsPath, "db/migrations\n")
	suite := Suite{ID: "migration-name-validation", Commands: []string{"true"}}
	for _, name := range []string{"0_zero.sql", "9223372036854775808_overflow.sql", "27-invalid.sql", "invalid.sql"} {
		t.Run(name, func(t *testing.T) {
			git("switch", "--detach", base)
			tip := commit("db/migrations/"+name, "invalid version\n")
			proof, err := suite.Run(repo)(t.Context(), tip)
			if err == nil || !strings.Contains(err.Error(), name) || proof.Passed {
				t.Fatalf("invalid name %q: proof = %+v, error = %v", name, proof, err)
			}
		})
	}
	git("switch", "main")
	commit(migrationDirsPath, "../outside\n")
	proof, err := suite.Run(repo)(t.Context(), base)
	if err == nil || !strings.Contains(err.Error(), "invalid repository-relative migration directory") || proof.Passed {
		t.Fatalf("invalid config: proof = %+v, error = %v", proof, err)
	}
}

func TestMigrationVersionsCancellationDuringProof(t *testing.T) {
	repo, _, commit := initSuiteGitRepo(t)
	commit(migrationDirsPath, "db/migrations\n")
	tip := commit("db/migrations/27.sql", "not executable SQL\n")
	started := filepath.Join(t.TempDir(), "started")
	t.Setenv("VRN_TEST_MIGRATION_PROOF_STARTED", started)
	suite := Suite{ID: "migration-cancel", Commands: []string{`touch "$VRN_TEST_MIGRATION_PROOF_STARTED" && sleep 10`}}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		proof, err := suite.RunCancelable(repo)(ctx, tip)
		if proof.Passed {
			done <- errors.New("proof passed after cancellation")
			return
		}
		done <- err
	}()
	waitForFile(t, started, 5*time.Second)
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) && (err == nil || !strings.Contains(err.Error(), "прервана")) {
			t.Fatalf("expected cancellation, got %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("canceled proof did not return")
	}
}

func migrationTestSuite(t *testing.T, repo gitcheck.Repository, target string, plans []gitcheck.Integration, batch bool) Suite {
	t.Helper()
	suite, err := buildTestSuite(t, repo, target, plans, []byte(`{}`), batch)
	if err != nil {
		t.Fatal(err)
	}
	return suite
}

func requireMigrationConflict(t *testing.T, err error, version string, paths ...string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), "duplicate extra migration version "+version+" (") {
		t.Fatalf("expected migration conflict, got %v", err)
	}
	requireHTTPStatus(t, err, http.StatusConflict)
	for _, path := range paths {
		if !strings.Contains(err.Error(), path) {
			t.Errorf("missing %q in %v", path, err)
		}
	}
}

func requireHTTPStatus(t *testing.T, err error, wantStatus int) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error with HTTP %d, got nil", wantStatus)
	}
	var statusErr huma.StatusError
	if !errors.As(deskkit.ToHumaError(err), &statusErr) {
		t.Fatalf("ToHumaError(%v) did not return huma.StatusError", err)
	}
	if statusErr.GetStatus() != wantStatus {
		t.Fatalf("ToHumaError(%v) status = %d, want %d", err, statusErr.GetStatus(), wantStatus)
	}
}

func TestMigrationVersionsStructuredErrorStatuses(t *testing.T) {
	repo, git, commit := initSuiteGitRepo(t)
	base := commit(migrationDirsPath, "db/migrations\n")

	t.Run("invalid target sha maps to 400", func(t *testing.T) {
		_, err := readMigrationConfig(t.Context(), repo, "not-a-sha")
		requireHTTPStatus(t, err, http.StatusBadRequest)
	})

	t.Run("non-regular migration-dirs entry maps to 400", func(t *testing.T) {
		git("switch", "--detach", base)
		git("rm", migrationDirsPath)
		dirTarget := commit(migrationDirsPath+"/nested", "dir\n")
		_, err := readMigrationConfig(t.Context(), repo, dirTarget)
		requireHTTPStatus(t, err, http.StatusBadRequest)
	})

	t.Run("invalid migration dir path maps to 400", func(t *testing.T) {
		git("switch", "--detach", base)
		badTarget := commit(migrationDirsPath, "../escape\n")
		_, err := readMigrationConfig(t.Context(), repo, badTarget)
		requireHTTPStatus(t, err, http.StatusBadRequest)
	})

	t.Run("non-directory target in final tree maps to 400", func(t *testing.T) {
		git("switch", "--detach", base)
		fileTip := commit("db/migrations", "not a dir\n")
		cfg, err := readMigrationConfig(t.Context(), repo, base)
		if err != nil {
			t.Fatal(err)
		}
		err = cfg.checkVersions(t.Context(), repo, fileTip)
		requireHTTPStatus(t, err, http.StatusBadRequest)
	})

	t.Run("invalid migration filename maps to 400", func(t *testing.T) {
		git("switch", "--detach", base)
		badNameTip := commit("db/migrations/invalid.sql", "bad\n")
		cfg, err := readMigrationConfig(t.Context(), repo, base)
		if err != nil {
			t.Fatal(err)
		}
		err = cfg.checkVersions(t.Context(), repo, badNameTip)
		requireHTTPStatus(t, err, http.StatusBadRequest)
	})

	t.Run("git failure maps to 400", func(t *testing.T) {
		missingRepo := gitcheck.Repository{Key: "missing", Path: filepath.Join(t.TempDir(), "absent"), Branch: "main"}
		_, err := readMigrationConfig(t.Context(), missingRepo, base)
		requireHTTPStatus(t, err, http.StatusBadRequest)
	})

	t.Run("deadline exceeded maps to 504 and preserves sentinel", func(t *testing.T) {
		ctx, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
		defer cancel()
		_, err := readMigrationConfig(ctx, repo, base)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected context.DeadlineExceeded, got %v", err)
		}
		requireHTTPStatus(t, err, http.StatusGatewayTimeout)
	})

	t.Run("canceled maps to 408 and preserves sentinel", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		cfg, err := readMigrationConfig(t.Context(), repo, base)
		if err != nil {
			t.Fatal(err)
		}
		err = cfg.checkVersions(ctx, repo, base)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
		requireHTTPStatus(t, err, http.StatusRequestTimeout)
	})
}
