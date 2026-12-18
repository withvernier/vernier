package gitcheck

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestVerifiedIntegration(t *testing.T) {
	t.Parallel()
	r, p, _, _, git := divergedFixture(t)
	p.CanMerge = true
	ctx := t.Context()
	file := filepath.Join(r.Path, "local.txt")
	if err := os.WriteFile(file, []byte("mine"), 0600); err != nil {
		t.Fatal(err)
	}
	git("add", "local.txt")
	before := git("status", "--porcelain")
	var tested string
	run := func(ctx context.Context, commit string) (IntegrationProof, error) {
		tested = commit
		if git("show", commit+":main.txt") != "main-change" || git("show", commit+":feat2.txt") != "feat-2" {
			t.Fatal("missing input")
		}
		return IntegrationProof{Tree: git("rev-parse", commit+"^{tree}"), Checks: "suite", Passed: true}, nil
	}
	v, err := r.CheckIntegration(ctx, p, "suite", run)
	if err != nil {
		t.Fatal(err)
	}
	if git("rev-parse", "main") != p.TargetHead {
		t.Fatal("premature update")
	}
	if r.ApplyVerified(ctx, p, "changed", v) == nil {
		t.Fatal("wrong policy")
	}
	if err = r.ApplyVerified(ctx, p, "suite", v); err != nil {
		t.Fatal(err)
	}
	if git("rev-parse", "main") != tested || git("status", "--porcelain") != before || git("show", ":local.txt") != "mine" {
		t.Fatal("unexpected target or local change")
	}
	if r.ApplyVerified(ctx, p, "suite", v) == nil {
		t.Fatal("replay")
	}
}

func TestIntegrationRejectsMismatch(t *testing.T) {
	t.Parallel()
	r, p, _, _, git := divergedFixture(t)
	p.CanMerge = true
	for _, bad := range []string{"tree", "checks", "failure", "source", "target"} {
		t.Run(bad, func(t *testing.T) {
			ctx := t.Context()
			v, err := r.CheckIntegration(ctx, p, "suite", func(ctx context.Context, commit string) (IntegrationProof, error) {
				proof := IntegrationProof{Tree: git("rev-parse", commit+"^{tree}"), Checks: "suite", Passed: true}
				switch bad {
				case "tree":
					proof.Tree = git("rev-parse", "main^{tree}")
				case "checks":
					proof.Checks = "other"
				case "failure":
					proof.Passed = false
				case "source":
					git("update-ref", "refs/heads/"+p.Source, p.Commits[1])
				case "target":
					git("update-ref", "refs/heads/main", p.Commits[1])
				}
				return proof, nil
			})
			if bad == "source" || bad == "target" {
				if err != nil {
					t.Fatal(err)
				}
				defer git("update-ref", "refs/heads/"+p.Source, p.SHA)
				defer git("update-ref", "refs/heads/main", p.TargetHead)
			} else if err == nil {
				t.Fatal("proof accepted")
			}
			before := git("rev-parse", "main")
			if r.ApplyVerified(ctx, p, "suite", v) == nil || git("rev-parse", "main") != before {
				t.Fatal("published unverified tree")
			}
		})
	}
}
