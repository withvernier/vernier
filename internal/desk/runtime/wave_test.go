package runtime

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/gitcheck"
)

func TestPrepareWaveScopeAndIsolation(t *testing.T) {
	parent := dbgen.RunGetActiveParentForWaveRow{AllowedPaths: []byte(`["src/","file"]`)}
	noRepo := func(string, string) (gitcheck.Repository, bool) { return gitcheck.Repository{}, false }
	one := WaveWorkerSpec{Holder: " one ", Root: " /one ", Branch: " a ", AllowedPaths: []string{"src/one/", "file"}}
	two := WaveWorkerSpec{Holder: "two", Root: "/two", Branch: "b", AllowedPaths: []string{"src/two/"}}
	workers, err := PrepareWave(t.Context(), parent, []WaveWorkerSpec{one, two}, noRepo)
	if err != nil || len(workers) != 2 || workers[0].Role != "wave_worker" || workers[0].Holder != "one" || workers[0].Root != "/one" || workers[0].Branch != "a" || !slices.Equal(workers[0].AllowedPaths, []string{"file", "src/one/"}) {
		t.Fatalf("normalized workers: %+v, %v", workers, err)
	}
	for _, tc := range []struct {
		name   string
		modify func(*WaveWorkerSpec)
	}{
		{"role", func(w *WaveWorkerSpec) { w.Role = "operator" }},
		{"holder", func(w *WaveWorkerSpec) { w.Holder = " " }},
		{"missing branch", func(w *WaveWorkerSpec) { w.Branch = "" }},
		{"same root", func(w *WaveWorkerSpec) { w.Root = "/one" }},
		{"same branch", func(w *WaveWorkerSpec) { w.Branch = "a" }},
		{"empty write scope", func(w *WaveWorkerSpec) { w.AllowedPaths = nil }},
		{"quarantine write", func(w *WaveWorkerSpec) { w.Role = "quarantine_spoke" }},
		{"overlap", func(w *WaveWorkerSpec) { w.AllowedPaths = []string{"src/one/x"} }},
		{"prefix", func(w *WaveWorkerSpec) { w.AllowedPaths = []string{"src2/x"} }},
		{"exact file", func(w *WaveWorkerSpec) { w.AllowedPaths = []string{"file/x"} }},
		{"traversal", func(w *WaveWorkerSpec) { w.AllowedPaths = []string{"src/../file"} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bad := two
			tc.modify(&bad)
			got, err := PrepareWave(t.Context(), parent, []WaveWorkerSpec{one, bad}, noRepo)
			var problem deskkit.Problem
			if !errors.As(err, &problem) || got != nil {
				t.Fatalf("partially accepted invalid wave: %+v, %v", got, err)
			}
		})
	}
	parent.SessionMode = "quarantine_spoke"
	if _, err := PrepareWave(t.Context(), parent, []WaveWorkerSpec{one}, noRepo); err == nil {
		t.Fatal("quarantine parent allowed writes")
	}
	one.Role = "quarantine_spoke"
	one.AllowedPaths = nil
	got, err := PrepareWave(t.Context(), parent, []WaveWorkerSpec{one}, noRepo)
	if err != nil || len(got) != 1 || got[0].AllowedPaths == nil || len(got[0].AllowedPaths) != 0 {
		t.Fatalf("read-only spoke: %+v, %v", got, err)
	}
}

func TestVerifyWaveParentChecksLockedScope(t *testing.T) {
	snap := dbgen.RunGetActiveParentForWaveRow{
		TaskID: "task", PlanRev: 1, Part: "R2", Repo: "repo", TargetBranch: "dev", SessionMode: "agent", AllowedPaths: []byte(`["src/"]`),
	}
	locked := dbgen.PairLockActiveRunRow{
		TaskID: snap.TaskID, PlanRev: snap.PlanRev, Part: snap.Part, Repo: snap.Repo, TargetBranch: snap.TargetBranch, SessionMode: snap.SessionMode, AllowedPaths: snap.AllowedPaths,
	}
	workers := []PreparedWorker{{Role: "quarantine_spoke"}, {Role: "wave_worker", AllowedPaths: []string{"src/task"}}}
	if err := VerifyWaveParent(locked, snap, workers); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*dbgen.PairLockActiveRunRow){
		func(p *dbgen.PairLockActiveRunRow) { p.TaskID = "other" },
		func(p *dbgen.PairLockActiveRunRow) { p.PlanRev++ },
		func(p *dbgen.PairLockActiveRunRow) { p.Part = "R1" },
		func(p *dbgen.PairLockActiveRunRow) { p.Repo = "other" },
		func(p *dbgen.PairLockActiveRunRow) { p.TargetBranch = "main" },
		func(p *dbgen.PairLockActiveRunRow) { p.SessionMode = "quarantine_spoke" },
	} {
		changed := locked
		change(&changed)
		if err := VerifyWaveParent(changed, snap, workers); !errors.Is(err, deskkit.Stale) {
			t.Fatalf("accepted stale parent %+v: %v", changed, err)
		}
	}
	for _, raw := range []string{"[]", `["src/other"]`, `["../"]`, "invalid"} {
		locked.AllowedPaths = []byte(raw)
		if err := VerifyWaveParent(locked, snap, workers); err == nil {
			t.Fatalf("accepted changed parent scope %s", raw)
		}
	}
}

func TestPrepareWaveChecksWorktreeAndBase(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = root
		cmd.Env = []string{"HOME=" + root, "PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v, %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-b", "target")
	git("-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "--allow-empty", "-m", "fixture")
	head := git("rev-parse", "HEAD")
	wt := filepath.Join(root, "worker")
	git("worktree", "add", "-b", "child", wt)
	parent := dbgen.RunGetActiveParentForWaveRow{Repo: "project", TargetBranch: "target", AllowedPaths: []byte(`["src/"]`)}
	resolve := func(key, branch string) (gitcheck.Repository, bool) {
		if key != "project" || branch != "target" {
			t.Fatalf("wrong lookup: %q, %q", key, branch)
		}
		return gitcheck.Repository{Key: key, Path: root, Branch: branch}, true
	}
	spec := WaveWorkerSpec{Holder: "worker", Root: wt, Branch: "child", AllowedPaths: []string{"src/file"}}
	got, err := PrepareWave(t.Context(), parent, []WaveWorkerSpec{spec}, resolve)
	if err != nil || len(got) != 1 || got[0].BaseSHA != head {
		t.Fatalf("worktree head: %+v, %v", got, err)
	}
	for _, bad := range []WaveWorkerSpec{
		{Holder: "worker", Root: root, Branch: "target", AllowedPaths: spec.AllowedPaths},
		{Holder: "worker", Root: wt, Branch: "other", AllowedPaths: spec.AllowedPaths},
		{Holder: "worker", Root: wt, Branch: "child", AllowedPaths: spec.AllowedPaths, BaseSHA: strings.Repeat("0", 40)},
		{Holder: "spoke", Root: wt, Branch: "child", Role: "quarantine_spoke", BaseSHA: "not-a-sha"},
	} {
		if _, err := PrepareWave(t.Context(), parent, []WaveWorkerSpec{bad}, resolve); err == nil {
			t.Fatalf("accepted invalid worktree: %+v", bad)
		}
	}
	spec.Role = "quarantine_spoke"
	spec.AllowedPaths = nil
	for _, base := range []string{"", head} {
		spec.BaseSHA = base
		got, err := PrepareWave(t.Context(), parent, []WaveWorkerSpec{spec}, resolve)
		if err != nil || len(got) != 1 || got[0].BaseSHA != head {
			t.Fatalf("quarantine head: %+v, %v", got, err)
		}
	}
}
