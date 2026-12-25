package merge

import (
	"context"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"vernier/internal/gitcheck"
)

func TestIntegrationProofCacheIsolation(t *testing.T) {
	repo := gitcheck.Repository{Key: "app", Path: t.TempDir(), Branch: "main"}
	key := integrationProofKey{repo: repo, tree: "tree", checks: "suite", policyBlob: "policy-blob"}
	proof := gitcheck.IntegrationProof{Passed: true, Tree: key.tree, Checks: key.checks}
	storeIntegrationProof(key, proof)
	if got, ok := lookupIntegrationProof(key); !ok || got != proof {
		t.Fatalf("cached proof = %+v, found = %v", got, ok)
	}
	for _, change := range []func(*integrationProofKey){
		func(k *integrationProofKey) { k.repo.Path += "-other" },
		func(k *integrationProofKey) { k.repo.Branch = "other" },
		func(k *integrationProofKey) { k.tree = "other" },
		func(k *integrationProofKey) { k.checks = "other" },
		func(k *integrationProofKey) { k.policyBlob = "other" },
	} {
		other := key
		change(&other)
		if _, ok := lookupIntegrationProof(other); ok {
			t.Errorf("reused proof for changed key %+v", other)
		}
	}
}

func TestSuiteConfirmsOnlySuccessfulMatchingProof(t *testing.T) {
	suite := Suite{ID: "suite"}
	proof := gitcheck.IntegrationProof{Passed: true, Tree: "tree", Checks: suite.ID}
	if !suite.Confirms(proof, proof.Tree) {
		t.Fatal("matching proof was rejected")
	}
	if suite.Confirms(proof, "other") || (Suite{ID: "other"}).Confirms(proof, proof.Tree) {
		t.Fatal("accepted proof for another tree or suite")
	}
	proof.Passed = false
	if suite.Confirms(proof, proof.Tree) {
		t.Fatal("accepted failed proof")
	}
	proof.Passed = true
	proof.Tree = ""
	if suite.Confirms(proof, "") {
		t.Fatal("accepted empty tree")
	}
	proof.Tree, proof.Checks = "tree", ""
	if (Suite{}).Confirms(proof, proof.Tree) {
		t.Fatal("accepted empty suite")
	}
}

func TestIntegrationProofCacheKeyedByPolicyBlob(t *testing.T) {
	dir := t.TempDir()
	runGit := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	writeFile := func(rel, body string) {
		t.Helper()
		full := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	runGit("init", "-b", "main")
	writeFile(".vernier/policy.yaml", "worktree:\n  bootstrap_cmd: none\n")
	writeFile("README.md", "base\n")
	runGit("add", ".")
	runGit("commit", "-m", "init with policy")
	candSHA := runGit("rev-parse", "HEAD")

	evalLog := filepath.Join(t.TempDir(), "proof-policy-blob.log")
	t.Setenv("VRN_TEST_PROOF_BLOB_LOG", evalLog)
	repo := gitcheck.Repository{Key: "app", Path: dir, Branch: "main"}
	suite := Suite{
		ID:        "suite-policy-blob-test",
		Commands:  []string{`echo hit >> "$VRN_TEST_PROOF_BLOB_LOG"`},
		Scenarios: []string{"*"},
	}
	countRuns := func() int {
		raw, err := os.ReadFile(evalLog)
		if err != nil {
			return 0
		}
		trimmed := strings.TrimSpace(string(raw))
		if trimmed == "" {
			return 0
		}
		return len(strings.Split(trimmed, "\n"))
	}

	// First run populates cache.
	if _, err := suite.Run(repo)(t.Context(), candSHA); err != nil {
		t.Fatalf("initial run failed: %v", err)
	}
	if got := countRuns(); got != 1 {
		t.Fatalf("initial run count = %d, want 1", got)
	}

	// Unrelated commit on main changes HEAD, but .vernier/policy.yaml blob is unchanged -> cache HIT.
	writeFile("unrelated.txt", "change\n")
	runGit("add", "unrelated.txt")
	runGit("commit", "-m", "unrelated commit")
	if _, err := suite.Run(repo)(t.Context(), candSHA); err != nil {
		t.Fatalf("run after unrelated commit failed: %v", err)
	}
	if got := countRuns(); got != 1 {
		t.Fatalf("expected cache hit after unrelated main commit, got %d runs", got)
	}

	// Modifying .vernier/policy.yaml changes its blob SHA -> strict cache MISS.
	writeFile(".vernier/policy.yaml", "# updated\nworktree:\n  bootstrap_cmd: none\n")
	runGit("add", ".vernier/policy.yaml")
	runGit("commit", "-m", "update policy")
	if _, err := suite.Run(repo)(t.Context(), candSHA); err != nil {
		t.Fatalf("run after policy update failed: %v", err)
	}
	if got := countRuns(); got != 2 {
		t.Fatalf("expected cache miss after policy.yaml change, got %d runs", got)
	}

	// Removing .vernier/policy.yaml changes blob to "" -> strict cache MISS.
	runGit("rm", ".vernier/policy.yaml")
	runGit("commit", "-m", "remove policy")
	if _, err := suite.Run(repo)(t.Context(), candSHA); err != nil {
		t.Fatalf("run after policy removal failed: %v", err)
	}
	if got := countRuns(); got != 3 {
		t.Fatalf("expected cache miss after policy.yaml removal, got %d runs", got)
	}

	// Another unrelated commit while policy is absent keeps policyBlob="" -> cache HIT.
	writeFile("unrelated2.txt", "change2\n")
	runGit("add", "unrelated2.txt")
	runGit("commit", "-m", "unrelated commit without policy")
	if _, err := suite.Run(repo)(t.Context(), candSHA); err != nil {
		t.Fatalf("run after second unrelated commit failed: %v", err)
	}
	if got := countRuns(); got != 3 {
		t.Fatalf("expected cache hit with absent policy after unrelated commit, got %d runs", got)
	}
}

func TestProofStructuredErrorsAvoidHTTP500(t *testing.T) {
	repo, runGit, _ := initSuiteGitRepo(t)
	head := runGit("rev-parse", "HEAD")
	suite := Suite{ID: "proof-structured-errors", Commands: []string{"true"}}

	t.Run("missing commit in Run maps to 400", func(t *testing.T) {
		_, err := suite.Run(repo)(t.Context(), strings.Repeat("0", 40))
		requireHTTPStatus(t, err, http.StatusBadRequest)
	})

	t.Run("missing target branch in Run maps to 400", func(t *testing.T) {
		badBranchRepo := repo
		badBranchRepo.Branch = "nonexistent-branch"
		_, err := suite.Run(badBranchRepo)(t.Context(), head)
		requireHTTPStatus(t, err, http.StatusBadRequest)
	})

	t.Run("missing target branch in FastForwardProof maps to 400", func(t *testing.T) {
		badBranchRepo := repo
		badBranchRepo.Branch = "nonexistent-branch"
		_, err := suite.FastForwardProof(t.Context(), badBranchRepo, gitcheck.Integration{SHA: head}, gitcheck.IntegrationProof{})
		requireHTTPStatus(t, err, http.StatusBadRequest)
	})

	t.Run("resolvePolicyBlob git failure maps to 400", func(t *testing.T) {
		_, err := resolvePolicyBlob(t.Context(), repo, strings.Repeat("0", 40))
		requireHTTPStatus(t, err, http.StatusBadRequest)
	})

	t.Run("deadline exceeded in Run maps to 504 and preserves sentinel", func(t *testing.T) {
		ctx, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
		defer cancel()
		_, err := suite.Run(repo)(ctx, head)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected context.DeadlineExceeded, got %v", err)
		}
		if !strings.Contains(err.Error(), "прервана") {
			t.Fatalf("expected interrupted message, got %v", err)
		}
		requireHTTPStatus(t, err, http.StatusGatewayTimeout)
	})

	t.Run("canceled in FastForwardProof maps to 408 and preserves sentinel", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		_, err := suite.FastForwardProof(ctx, repo, gitcheck.Integration{SHA: head}, gitcheck.IntegrationProof{})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
		requireHTTPStatus(t, err, http.StatusRequestTimeout)
	})
}
