package gitcheck

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestVerifiedSyncWithOpenTarget(t *testing.T) {
	t.Parallel()
	for _, open := range []bool{false, true} {
		t.Run(map[bool]string{true: "open", false: "free"}[open], func(t *testing.T) {
			t.Parallel()
			r, p, git := mergeFixture(t)
			ctx := t.Context()
			git("switch", "main")
			git("commit", "--allow-empty", "-m", "rebuild")
			target := git("rev-parse", "HEAD")
			git("switch", p.Source)
			git("merge", "--no-ff", "-m", "sync", "main")
			tip := git("rev-parse", "HEAD")
			if open {
				git("switch", "main")
			}
			pending := map[string]*Candidate{p.SHA: {Branches: []string{p.Source}}, p.Commits[1]: {}}
			plans := r.Integrations(ctx, pending, nil)
			if len(plans) != 1 || plans[0].SyncHead != tip || plans[0].SHA != p.SHA || len(plans[0].Warnings) > 0 {
				t.Fatal(plans)
			}
			plan := plans[0]
			plan.UpdateCheckout = open
			if err := r.Integrate(ctx, plan); err != nil {
				t.Fatal(err)
			}
			if git("rev-parse", "main") != tip || !r.Contains(ctx, p.SHA, tip) || target == tip {
				t.Fatal("wrong head")
			}
			if r.Integrate(ctx, plan) == nil {
				t.Fatal("replayed merge")
			}
		})
	}
}

func TestRefuseOtherSynchronization(t *testing.T) {
	t.Parallel()
	r, p, git := mergeFixture(t)
	git("switch", "main")
	git("commit", "--allow-empty", "-m", "target")
	base := git("rev-parse", "HEAD")
	tree := git("rev-parse", p.SHA+"^{tree}")
	if err := os.WriteFile(filepath.Join(r.Path, "extra"), []byte("different"), 0600); err != nil {
		t.Fatal(err)
	}
	git("add", "extra")
	other := git("write-tree")
	for _, tip := range []string{
		git("commit-tree", other, "-p", p.SHA, "-p", base, "-m", "changed"),
		git("commit-tree", tree, "-p", base, "-p", p.SHA, "-m", "reversed"),
		git("commit-tree", tree, "-p", p.SHA, "-m", "extra"),
		git("commit-tree", tree, "-p", p.SHA, "-p", p.TargetHead, "-m", "old"),
	} {
		git("branch", "-f", p.Source, tip)
		plans := r.Integrations(t.Context(), map[string]*Candidate{p.SHA: {Branches: []string{p.Source}}}, nil)
		if len(plans) != 1 || plans[0].SyncHead != "" || len(plans[0].Warnings) == 0 {
			t.Fatal(plans)
		}
	}
}

func TestOpenTargetFiles(t *testing.T) {
	t.Parallel()
	for _, state := range []string{"clean", "staged", "modified", "untracked", "ignored", "moved", "other", "diverged"} {
		t.Run(state, func(t *testing.T) {
			t.Parallel()
			r, p, git := mergeFixture(t)
			ctx := t.Context()
			path := filepath.Join(r.Path, "file")
			write := func(contents string) {
				if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
					t.Fatal(err)
				}
			}
			write("accepted")
			git("add", "file")
			git("commit", "-m", "file")
			p.SHA = git("rev-parse", "HEAD")
			p.Commits = append([]string{p.SHA}, p.Commits...)
			git("switch", "main")
			p.UpdateCheckout = true
			switch state {
			case "untracked":
				write("mine")
			case "ignored":
				if err := os.MkdirAll(filepath.Join(r.Path, ".git", "info"), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(r.Path, ".git", "info", "exclude"), []byte("file\n"), 0600); err != nil {
					t.Fatal(err)
				}
				write("mine")
			case "staged", "modified":
				write("mine")
				git("add", "file")
				if state == "modified" {
					git("commit", "-m", "main")
					p.TargetHead = git("rev-parse", "HEAD")
					write("edits")
				}
			case "other":
				git("switch", "-c", "other")
				git("worktree", "add", t.TempDir(), "main")
			case "moved":
				git("branch", "-f", p.Source, p.Commits[1])
			case "diverged":
				git("commit", "--allow-empty", "-m", "main")
				p.TargetHead = git("rev-parse", "main")
				p.MergeMode = MergeModeThreeWay
			case "clean":
				if err := os.WriteFile(filepath.Join(r.Path, "local"), []byte("private"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			before := git("status", "--porcelain")
			err := r.Integrate(ctx, p)
			if state == "clean" || state == "diverged" {
				if err != nil {
					t.Fatal(err)
				}
				if got, _ := os.ReadFile(path); string(got) != "accepted" || git("status", "--porcelain") != before || !r.Contains(ctx, p.SHA, git("rev-parse", "main")) {
					t.Fatal("worktree not synchronized")
				}
			} else {
				if err == nil || git("rev-parse", "main") != p.TargetHead || git("status", "--porcelain") != before {
					t.Fatal("unsafe update", err)
				}
				if state == "untracked" || state == "ignored" {
					if got, _ := os.ReadFile(path); string(got) != "mine" {
						t.Fatal("overwritten")
					}
				}
			}
		})
	}
}

func TestSyncCannotDropIndependentTargetFile(t *testing.T) {
	t.Parallel()
	r, p, git := mergeFixture(t)
	git("switch", "main")
	if err := os.WriteFile(filepath.Join(r.Path, "independent"), []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	git("add", "independent")
	git("commit", "-m", "independent work")
	target := git("rev-parse", "HEAD")
	tip := git("commit-tree", p.SHA+"^{tree}", "-p", p.SHA, "-p", target, "-m", "drop target file")
	if r.sameReviewedTree(t.Context(), p.SHA, target, tip) {
		t.Fatal("dropped independent change")
	}
}

func TestSyncAfterConflictingRebuild(t *testing.T) {
	t.Parallel()
	r, p, git := mergeFixture(t)
	ctx := t.Context()
	file := filepath.Join(r.Path, "style.css")
	commit := func(value string) string {
		if err := os.WriteFile(file, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
		git("add", "style.css")
		git("commit", "-m", "build")
		return git("rev-parse", "HEAD")
	}
	accepted := commit("accepted")
	git("switch", "main")
	main := commit("rebuilt")
	sync := git("commit-tree", accepted+"^{tree}", "-p", accepted, "-p", main, "-m", "sync")
	git("branch", "-f", p.Source, sync)
	pending := map[string]*Candidate{accepted: {Branches: []string{p.Source}}, p.SHA: {}, p.Commits[1]: {}}
	plans := r.Integrations(ctx, pending, nil)
	if len(plans) != 1 || plans[0].SyncHead != sync || len(plans[0].Commits) != 3 {
		t.Fatal(plans)
	}
	plan := plans[0]
	plan.UpdateCheckout = true
	if err := r.Integrate(ctx, plan); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(file); err != nil || string(got) != "accepted" || git("rev-parse", "HEAD") != sync || git("status", "--porcelain") != "" {
		t.Fatal("wrong checkout after sync")
	}
}

func TestCheckoutTargetDirtyErrorListsPaths(t *testing.T) {
	t.Parallel()
	r, _, git := mergeFixture(t)
	ctx := t.Context()
	git("switch", "main")

	for i := 1; i <= 7; i++ {
		name := fmt.Sprintf("file-%02d.txt", i)
		if err := os.WriteFile(filepath.Join(r.Path, name), []byte("base\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	git("add", ".")
	git("commit", "-m", "track files")

	// Modify 2 files -> both listed in CheckoutTarget error (used as mergeBlocked).
	for i := 1; i <= 2; i++ {
		name := fmt.Sprintf("file-%02d.txt", i)
		if err := os.WriteFile(filepath.Join(r.Path, name), []byte("dirty\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.CheckoutTarget(ctx); err == nil {
		t.Fatal("expected CheckoutTarget to block on dirty tracked files")
	} else {
		msg := err.Error()
		if !strings.Contains(msg, "file-01.txt") || !strings.Contains(msg, "file-02.txt") {
			t.Fatalf("expected dirty paths in mergeBlocked error, got %q", msg)
		}
		if strings.Contains(msg, "и ещё") {
			t.Fatalf("unexpected truncation for 2 dirty paths: %q", msg)
		}
	}

	// Modify all 7 files -> first 5 listed + "и ещё 2".
	for i := 3; i <= 7; i++ {
		name := fmt.Sprintf("file-%02d.txt", i)
		if err := os.WriteFile(filepath.Join(r.Path, name), []byte("dirty\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.CheckoutTarget(ctx); err == nil {
		t.Fatal("expected CheckoutTarget to block on 7 dirty tracked files")
	} else {
		msg := err.Error()
		for i := 1; i <= 5; i++ {
			want := fmt.Sprintf("file-%02d.txt", i)
			if !strings.Contains(msg, want) {
				t.Fatalf("expected %q in mergeBlocked error, got %q", want, msg)
			}
		}
		if strings.Contains(msg, "file-06.txt") || !strings.Contains(msg, "и ещё 2") {
			t.Fatalf("expected compact truncation 'и ещё 2' in mergeBlocked error, got %q", msg)
		}
	}
}
