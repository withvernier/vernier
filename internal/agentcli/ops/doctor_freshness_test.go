package ops_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"vernier/internal/agentcli/ops"
)

var doctorFixtureBuildTime = time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)

func doctorFixtureGit(t *testing.T, dir string, date time.Time, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", append([]string{
		"-c", "user.name=Doctor Test", "-c", "user.email=doctor@example.invalid",
		"-c", "commit.gpgSign=false", "-c", "core.hooksPath=/dev/null",
	}, args...)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_DATE="+date.Format(time.RFC3339),
		"GIT_COMMITTER_DATE="+date.Format(time.RFC3339),
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func newDoctorFreshnessFixture(t *testing.T, files ...string) (repo string, binary string) {
	t.Helper()
	repo = t.TempDir()
	binaryDir := t.TempDir()
	binary = filepath.Join(binaryDir, "vrn")
	writeTestFile(t, binaryDir, "vrn", "test executable")
	setDoctorFileTime(t, binary, doctorFixtureBuildTime)
	old := doctorFixtureBuildTime.Add(-time.Hour)
	doctorFixtureGit(t, repo, old, "init", "-b", "main")
	for _, path := range files {
		writeTestFile(t, repo, path, "baseline source")
		setDoctorFileTime(t, filepath.Join(repo, path), old)
	}
	if len(files) > 0 {
		doctorFixtureGit(t, repo, old, "add", "--", ".")
		doctorFixtureGit(t, repo, old, "commit", "-m", "baseline")
	}
	return repo, binary
}

func setDoctorFileTime(t *testing.T, path string, at time.Time) {
	t.Helper()
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
}

func assertDoctorFreshness(t *testing.T, res object, ok bool, status string, reason string) {
	t.Helper()
	if ok != (status == "fresh" || status == "external_repo") || res["ok"] != ok ||
		res["status"] != status || res["stale"] != (status == "stale") {
		t.Fatalf("expected %s, got %+v (ok=%v)", status, res, ok)
	}
	if reason != "" {
		actual, _ := res["reason"].(string)
		if !strings.Contains(actual, reason) {
			t.Fatalf("expected reason containing %q, got %+v", reason, res)
		}
	}
}

func TestDoctorFreshnessIgnoresTestsAndAdministrativeHead(t *testing.T) {
	repo, binary := newDoctorFreshnessFixture(t, "cmd/vrn/main.go", "web/src/App.tsx")
	newer := doctorFixtureBuildTime.Add(time.Hour)
	for _, path := range []string{
		"internal/agentcli/doctor_test.go",
		"web/src/App.test.tsx",
		"web/src/hooks/list.spec.ts",
		"web/src/__tests__/fixture.ts",
		"web/src/lib/reality-graph/graph-test-fixtures.ts",
	} {
		writeTestFile(t, repo, path, "synthetic test")
		setDoctorFileTime(t, filepath.Join(repo, path), newer)
	}
	res, ok := ops.CheckBinaryFreshness(t.Context(), repo, true, binary)
	assertDoctorFreshness(t, res, ok, "fresh", "")

	doctorFixtureGit(t, repo, newer, "add", "--", "internal", "web")
	doctorFixtureGit(t, repo, newer, "commit", "-m", "test-only change")
	res, ok = ops.CheckBinaryFreshness(t.Context(), repo, true, binary)
	assertDoctorFreshness(t, res, ok, "fresh", "")

	writeTestFile(t, repo, "README.md", "updated docs")
	doctorFixtureGit(t, repo, newer, "add", "--", "README.md")
	doctorFixtureGit(t, repo, newer, "commit", "-m", "administrative change")
	head := doctorFixtureGit(t, repo, newer, "rev-parse", "HEAD")
	res, ok = ops.CheckBinaryFreshness(t.Context(), repo, true, binary)
	assertDoctorFreshness(t, res, ok, "fresh", "")
	if res["head_sha"] != head || res["head_time"] != newer.Format(time.RFC3339) {
		t.Fatalf("reported HEAD metadata does not identify the administrative commit: %+v", res)
	}
}

func TestDoctorFreshnessDetectsRuntimeCommitsAndDependencies(t *testing.T) {
	for _, path := range []string{
		"cmd/vrn-desk/main.go", "web/src/App.tsx", "go.sum", "web/bun.lock",
		"internal/desk/state.sql", "internal/desk/sql/migrations/extra/099_example.sql",
		"internal/openspec/usage_specs/example.md", "web/public/boot-init.js",
	} {
		t.Run(path, func(t *testing.T) {
			repo, binary := newDoctorFreshnessFixture(t, "cmd/vrn/main.go", path)
			newer := doctorFixtureBuildTime.Add(time.Hour)
			writeTestFile(t, repo, path, "updated source")
			setDoctorFileTime(t, filepath.Join(repo, path), newer)
			res, ok := ops.CheckBinaryFreshness(t.Context(), repo, true, binary)
			assertDoctorFreshness(t, res, ok, "stale", path)
			doctorFixtureGit(t, repo, newer, "add", "--", path)
			doctorFixtureGit(t, repo, newer, "commit", "-m", "update runtime or dependencies")
			// Old filesystem times must not hide a commit that changed the build input.
			setDoctorFileTime(t, filepath.Join(repo, path), doctorFixtureBuildTime.Add(-time.Hour))
			res, ok = ops.CheckBinaryFreshness(t.Context(), repo, true, binary)
			assertDoctorFreshness(t, res, ok, "stale", "последнего коммита")
		})
	}
}

func TestDoctorFreshnessDetectsSourceDeletion(t *testing.T) {
	repo, binary := newDoctorFreshnessFixture(t, "cmd/vrn/main.go")
	path := filepath.Join(repo, "cmd", "vrn")
	if err := os.Remove(filepath.Join(path, "main.go")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	res, ok := ops.CheckBinaryFreshness(t.Context(), repo, true, binary)
	assertDoctorFreshness(t, res, ok, "stale", "удалён: cmd/vrn/main.go")
	newer := doctorFixtureBuildTime.Add(time.Hour)
	doctorFixtureGit(t, repo, newer, "add", "-u", "--", "cmd/vrn")
	res, ok = ops.CheckBinaryFreshness(t.Context(), repo, true, binary)
	assertDoctorFreshness(t, res, ok, "stale", "удалён: cmd/vrn/main.go")
	doctorFixtureGit(t, repo, newer, "commit", "-m", "delete CLI source")
	res, ok = ops.CheckBinaryFreshness(t.Context(), repo, true, binary)
	assertDoctorFreshness(t, res, ok, "stale", "последнего коммита")
}

func TestDoctorFreshnessReportsUnknownMetadataAndExternalRepo(t *testing.T) {
	repo, binary := newDoctorFreshnessFixture(t)
	res, ok := ops.CheckBinaryFreshness(t.Context(), repo, true, binary)
	assertDoctorFreshness(t, res, ok, "external_repo", "")

	writeTestFile(t, repo, "cmd/vrn/main.go", "uncommitted source")
	setDoctorFileTime(t, filepath.Join(repo, "cmd/vrn/main.go"), doctorFixtureBuildTime.Add(-time.Hour))
	res, ok = ops.CheckBinaryFreshness(t.Context(), repo, true, binary)
	assertDoctorFreshness(t, res, ok, "unknown", "метаданным Git")
	if _, exists := res["head_sha"]; exists {
		t.Fatalf("unborn HEAD must not have a fabricated SHA: %+v", res)
	}
}

func TestDoctorFreshnessKeepsMergeWithRuntimeChanges(t *testing.T) {
	const runtimePath = "cmd/vrn/main.go"
	repo, binary := newDoctorFreshnessFixture(t, runtimePath)
	older := doctorFixtureBuildTime.Add(-time.Hour)
	newer := doctorFixtureBuildTime.Add(time.Hour)

	doctorFixtureGit(t, repo, older, "switch", "-c", "runtime")
	writeTestFile(t, repo, runtimePath, "runtime from branch")
	doctorFixtureGit(t, repo, older, "add", "--", runtimePath)
	doctorFixtureGit(t, repo, older, "commit", "-m", "change runtime before build time")
	doctorFixtureGit(t, repo, newer, "switch", "main")
	doctorFixtureGit(t, repo, newer, "merge", "--no-ff", "-m", "bring runtime to main", "runtime")
	setDoctorFileTime(t, filepath.Join(repo, runtimePath), older)

	res, ok := ops.CheckBinaryFreshness(t.Context(), repo, true, binary)
	assertDoctorFreshness(t, res, ok, "stale", "последнего коммита")
}
