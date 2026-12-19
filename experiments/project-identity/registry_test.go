package identity

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"
	"vernier/internal/gitcheck"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func fixture(t *testing.T) (string, registry) {
	t.Helper()
	dir := t.TempDir()
	file := filepath.Join(dir, "projects.json")
	r := registry{map[string]project{}, map[string]string{}}
	for _, id := range []string{"north", "south"} {
		dir := filepath.Join(dir, id)
		_, err := gitcheck.Demo(t.Context(), dir)
		must(t, err)
		must(t, os.WriteFile(filepath.Join(dir, ".git", "fixture-id"), []byte("repo-"+id), 0600))
		b, err := inspect(t.Context(), dir, "main")
		must(t, err)
		r.Projects[id] = project{Current: b, Epoch: 1, Write: true, Merge: true, Journal: []event{
			{"task", "42", id + " task"}, {"decision", "1", id + " plan v1"},
			{"letter", "7", id + " reply"}, {"git", "1", b.Key + " main " + b.Head},
		}}
		r.Owners[b.Key] = id
	}
	must(t, r.save(file))
	return file, r
}

func load(t *testing.T, file string) registry {
	t.Helper()
	r, err := readRegistry(file)
	must(t, err)
	return r
}

func proposal(t *testing.T, file, path, branch string) change {
	t.Helper()
	c, err := load(t, file).preview(t.Context(), "north", path, branch)
	must(t, err)
	return c
}

func reject(t *testing.T, file string, c change, approved bool) {
	t.Helper()
	before := load(t, file)
	if err := confirm(t.Context(), file, c, approved); err == nil {
		t.Fatal("unexpected confirmation")
	}
	if diff := cmp.Diff(before, load(t, file)); diff != "" {
		t.Fatalf("registry (-want +got):\n%s", diff)
	}
}

func TestRelocationAndRollback(t *testing.T) {
	file, original := fixture(t)
	initial := original.Projects["north"].Current
	moved := filepath.Join(filepath.Dir(file), "moved")
	must(t, os.Rename(initial.Path, moved))
	keys := []string{initial.Key}
	var first change
	for i, target := range []struct{ path, branch string }{
		{moved, "main"}, {moved, "export-csv"}, {moved, "main"}, {initial.Path, "main"},
	} {
		if i == 3 {
			must(t, os.Rename(moved, initial.Path))
		}
		c := proposal(t, file, target.path, target.branch)
		if i == 0 {
			first = c
		}
		if c.Before.Key == c.After.Key || c.After.RepoID != initial.RepoID {
			t.Fatal("wrong identity")
		}
		if i == 1 && c.Before.Head == c.After.Head {
			t.Fatal("expected a different target commit")
		}
		must(t, confirm(t.Context(), file, c, true))
		after := load(t, file)
		p := after.Projects["north"]
		if p.Current != c.After || p.Write || p.Merge || p.Epoch != i+2 {
			t.Fatal("wrong binding or retained rights")
		}
		if len(after.Projects) != 2 {
			t.Fatal("project history mismatch")
		}
		if diff := cmp.Diff(original.Projects["north"].Journal, p.Journal); diff != "" {
			t.Fatalf("north journal (-want +got):\n%s", diff)
		}
		if diff := cmp.Diff(original.Projects["south"], after.Projects["south"]); diff != "" {
			t.Fatalf("south project (-want +got):\n%s", diff)
		}
		keys = append(keys, p.Current.Key)
		for _, key := range keys {
			if after.Owners[key] != "north" {
				t.Fatal("lost original link owner")
			}
		}
		if after.Owners[original.Projects["south"].Current.Key] != "south" {
			t.Fatal("foreign link redirected")
		}
		for owner, prior := range original.Projects {
			for _, record := range prior.Journal {
				got, found := after.legacy(prior.Current.Key, record.Kind, record.ID)
				if !found || got != record {
					t.Fatalf("wrong legacy link for %s / %s", owner, record.Kind)
				}
			}
		}
		if _, ok := after.legacy("unbound", "task", "42"); ok {
			t.Fatal("guessed legacy project")
		}
		t.Logf("step %d: %s to %s, %d events unchanged", i+1, c.Before.Branch, c.After.Branch, len(p.Journal))
	}
	if load(t, file).Projects["north"].Current != initial {
		t.Fatal("rollback incomplete")
	}
	// Recreate the first target. An old confirmation cannot be reused after rollback.
	must(t, os.Rename(initial.Path, moved))
	reject(t, file, first, true)
}

func TestBindingSubstitution(t *testing.T) {
	file, r := fixture(t)
	a := r.Projects["north"].Current
	b := r.Projects["south"].Current
	c := proposal(t, file, a.Path, "export-csv")
	reject(t, file, c, false)
	if _, err := r.preview(t.Context(), "north", b.Path, "main"); err == nil {
		t.Fatal("foreign checkout accepted")
	}
	if _, err := r.preview(t.Context(), "unknown", a.Path, "export-csv"); err == nil {
		t.Fatal("unknown project")
	}
	if _, err := r.preview(t.Context(), "north", a.Path, "missing"); err == nil {
		t.Fatal("missing branch")
	}
	// The branch now points to another existing commit in the same fixture.
	cmd := exec.CommandContext(t.Context(), "git", "-C", a.Path, "-c", "core.hooksPath=/dev/null", "update-ref", "refs/heads/export-csv", a.Head, c.After.Head)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
	must(t, cmd.Run())
	reject(t, file, c, true)
	fresh := proposal(t, file, a.Path, "export-csv")
	if fresh.After.Head != a.Head {
		t.Fatal("fixture target did not change")
	}
	r.Owners[fresh.After.Key] = "south"
	must(t, r.save(file))
	reject(t, file, fresh, true)
}
