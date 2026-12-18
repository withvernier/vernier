package harness

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const change = "filter"
const prefix = changes + "/" + change + "/"

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func write(t *testing.T, r *Repo, name, body string) {
	t.Helper()
	must(t, r.root.MkdirAll(filepath.Dir(name), 0755))
	must(t, r.root.WriteFile(name, []byte(body), 0644))
}

func gitOK(t *testing.T, dir string, args ...string) {
	t.Helper()
	_, err := git(dir, args...)
	must(t, err)
}
func project(t *testing.T, command string) *Repo {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	for _, key := range []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR"} {
		t.Setenv(key, "")
		os.Unsetenv(key)
	}
	gitOK(t, dir, "init", "-b", "main")
	gitOK(t, dir, "config", "user.name", "Test")
	gitOK(t, dir, "config", "user.email", "test@example.invalid")
	r, err := Open(dir)
	must(t, err)
	t.Cleanup(func() { r.Close() })
	write(t, r, "src/base", "one")
	write(t, r, "README.md", "read")
	gitOK(t, dir, "add", "src/base", "README.md")
	gitOK(t, dir, "commit", "-m", "base")
	must(t, r.New(Proposal{ID: change, Goal: "Фильтрация", Paths: []string{"src"}}))
	write(t, r, prefix+"checks.yaml", "filter/1: "+command+"\n")
	return r
}

func phase(t *testing.T, r *Repo, want string) Report {
	t.Helper()
	a, err := r.Show(change)
	must(t, err)
	if a.Phase != want {
		t.Fatalf("expected %s, got %+v", want, a)
	}
	return a
}
func pin(t *testing.T, r *Repo) Report {
	t.Helper()
	a := phase(t, r, "draft")
	b, err := r.Decide("pin", change, a.Plan, false)
	must(t, err)
	if b.Phase != "implement" {
		t.Fatal(b)
	}
	return b
}
func accept(t *testing.T, r *Repo) Report {
	t.Helper()
	a, err := r.Check(t.Context(), change, io.Discard)
	must(t, err)
	if a.Review == "" {
		t.Fatal(a)
	}
	_, err = r.Decide("accept", change, a.Review, false)
	must(t, err)
	return phase(t, r, "accepted")
}

func TestLifecycle(t *testing.T) {
	r := project(t, "[grep, -q, two, src/base]")
	a := pin(t, r)
	write(t, r, "src/base", "two")
	first := accept(t, r)
	dir := r.root.Name()
	gitOK(t, dir, "add", "src/base", prefix)
	gitOK(t, dir, "commit", "-m", "feature")
	if phase(t, r, "accepted").Base != a.Base {
		t.Fatal("base moved")
	}
	write(t, r, "src/base", "three")
	phase(t, r, "stale")
	if _, err := r.Decide("accept", change, first.Review, false); err == nil {
		t.Fatal("accepted stale run")
	}
	if _, err := r.Check(t.Context(), change, io.Discard); err == nil {
		t.Fatal("failed grep was accepted")
	}
	phase(t, r, "failed")
	write(t, r, "src/base", "two")
	phase(t, r, "stale")
	b, err := r.Check(t.Context(), change, io.Discard)
	must(t, err)
	if _, err := r.Decide("accept", change, first.Review, false); err == nil {
		t.Fatal("old review was accepted")
	}
	if b.Review == first.Review {
		t.Fatal("rerun reused the review")
	}
	write(t, r, prefix+"design.md", "new design")
	repin := phase(t, r, "repin")
	if _, err := r.Decide("pin", change, a.Plan, false); err == nil {
		t.Fatal("accepted stale pin")
	}
	_, err = r.Decide("pin", change, repin.Plan, false)
	must(t, err)
	c := phase(t, r, "unchecked")
	if c.Base != a.Base || c.Run != nil {
		t.Fatal(c)
	}
}

func TestContractAndRisk(t *testing.T) {
	r := project(t, "[true]")
	pin(t, r)
	write(t, r, "src/auth/login", "new")
	a := phase(t, r, "repin")
	if a.Risk != "L3" {
		t.Fatal(a)
	}
	if _, err := r.Decide("pin", change, a.Plan, false); err == nil {
		t.Fatal("L3 pin")
	}
	_, err := r.Decide("pin", change, a.Plan, true)
	must(t, err)
	b, err := r.Check(t.Context(), change, io.Discard)
	must(t, err)
	if _, err := r.Decide("accept", change, b.Review, false); err == nil {
		t.Fatal("L3 accept")
	}
	_, err = r.Decide("accept", change, b.Review, true)
	must(t, err)
	write(t, r, prefix+"checks.yaml", "filter/1: [false]\n")
	phase(t, r, "repin")
	if _, err := r.Check(t.Context(), change, io.Discard); err == nil {
		t.Fatal("ran unpinned test")
	}
}

func TestScopeAndIndex(t *testing.T) {
	r := project(t, "[true]")
	write(t, r, "src/base", "premature")
	phase(t, r, "blocked")
	write(t, r, "src/base", "one")
	pin(t, r)
	write(t, r, "src/new file", "new")
	accept(t, r)
	write(t, r, "src2/new file", "x")
	if a := phase(t, r, "blocked"); len(a.Outside) != 1 || a.Outside[0] != "src2/new file" {
		t.Fatal(a)
	}
	must(t, r.root.Remove("src2/new file"))
	must(t, r.root.Rename("README.md", "src/new.md"))
	if a := phase(t, r, "blocked"); len(a.Outside) != 1 || a.Outside[0] != "README.md" {
		t.Fatal(a)
	}
	must(t, r.root.Rename("src/new.md", "README.md"))
	phase(t, r, "accepted")
	write(t, r, "src/base", "staged")
	gitOK(t, r.root.Name(), "add", "src/base")
	write(t, r, "src/base", "one")
	phase(t, r, "blocked")
}

func TestCheckRejectsMutation(t *testing.T) {
	r := project(t, "[touch, src/side-effect]")
	pin(t, r)
	write(t, r, "src/base", "new")
	_, err := r.Check(t.Context(), change, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "inputs changed") {
		t.Fatal(err)
	}
	if a := phase(t, r, "unchecked"); a.Run != nil {
		t.Fatal(a)
	}
}

func TestCancelledRunRevokesAcceptance(t *testing.T) {
	r := project(t, "[true]")
	pin(t, r)
	write(t, r, "src/base", "new")
	accept(t, r)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := r.Check(ctx, change, io.Discard); err == nil {
		t.Fatal("cancelled check succeeded")
	}
	phase(t, r, "unchecked")
}

func TestDedupAndScopeOfEvidence(t *testing.T) {
	r := project(t, "[echo, demo-output]")
	write(t, r, prefix+"specs/filter/spec.md", "#### Scenario: a\n~~~md\n#### Scenario: skip\n~~~\n#### Scenario: б\n")
	phase(t, r, "blocked")
	write(t, r, prefix+"checks.yaml", "filter/1: [echo, demo-output]\nfilter/2: [echo, demo-output]\n")
	pin(t, r)
	write(t, r, "src/base", "new")
	var buf bytes.Buffer
	a, err := r.Check(t.Context(), change, &buf)
	must(t, err)
	if strings.Count(buf.String(), "demo-output") != 1 || len(a.Run.Results) != 2 {
		t.Fatal(buf.String(), a)
	}
	raw, err := os.ReadFile(filepath.Join(r.state, change+".json"))
	must(t, err)
	if bytes.Contains(raw, []byte("demo-output")) {
		t.Fatal("stored raw command or output")
	}
}

func TestLockAndSymlink(t *testing.T) {
	r := project(t, "[true]")
	unlock, err := r.lock()
	must(t, err)
	_, err = r.Decide("pin", change, phase(t, r, "draft").Plan, false)
	unlock()
	if err == nil {
		t.Fatal("overlapping operation")
	}
	pin(t, r)
	must(t, r.root.Symlink("../README.md", "src/link"))
	if _, err := r.Show(change); err == nil {
		t.Fatal("symlink accepted")
	}
}

func TestPlan(t *testing.T) {
	r := project(t, "[true]")
	for _, p := range []Proposal{
		{ID: "metrics", Paths: []string{"src/sub/**"}},
		{ID: "ui", Paths: []string{"src-ui"}, Dependencies: []string{"old"}},
		{ID: "report", Paths: []string{"db"}, Dependencies: []string{"metrics"}},
		{ID: "loop", Paths: []string{"x"}, Dependencies: []string{"back"}},
		{ID: "back", Paths: []string{"y"}, Dependencies: []string{"loop"}},
		{ID: "unknown", Paths: []string{"z"}, Dependencies: []string{"missing"}},
	} {
		p.Goal = "example"
		must(t, r.New(p))
	}
	must(t, r.root.MkdirAll(changes+"/archive/2026-03-01-old", 0755))
	steps, err := r.Plan()
	must(t, err)
	waves := map[string]int{"filter": 1, "ui": 1, "metrics": 2, "report": 3, "loop": 0, "back": 0, "unknown": 0}
	if len(steps) != len(waves) {
		t.Fatal(steps)
	}
	for _, s := range steps {
		if s.Wave != waves[s.ID] || (s.Wave == 0 && len(s.Blocked) == 0) || (s.ID == "metrics" && len(s.Conflict) != 1) {
			t.Fatal(s)
		}
	}
}

func TestValidation(t *testing.T) {
	for _, s := range []string{".", "..", "/root", "./src", "src/../file", ".git/config", "*.go", "dir/*", "openspec/changes", "a\\b", ".worktrees/test"} {
		p := Proposal{ID: "test", Paths: []string{s}}
		if p.validate() == nil {
			t.Error(s)
		}
	}
	for _, raw := range []string{"owned_path: [x]", "owned_paths: [x]\nowned_paths: [y]", "owned_paths: [a]\nextra: true"} {
		if _, err := parseProposal("id", "---\n"+raw+"\n---\n"); err == nil {
			t.Error(raw)
		}
	}
}
