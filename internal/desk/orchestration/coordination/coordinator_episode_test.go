package coordination

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"vernier/internal/coordinator"
)

func runEpisodeGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", append([]string{
		"-C", dir,
		"-c", "user.name=test",
		"-c", "user.email=test@example.invalid",
		"-c", "core.hooksPath=/dev/null",
		"-c", "commit.gpgSign=false",
	}, args...)...)
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func writeEpisodeFile(t *testing.T, dir, rel, content string) {
	t.Helper()
	full := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestCoordinatorEpisodeEndToEndWithGitRepo(t *testing.T) {
	t.Parallel()
	repoDir := t.TempDir()
	runEpisodeGit(t, repoDir, "init", "-b", "main", "--template=")
	writeEpisodeFile(t, repoDir, "go.mod", "module example.com/ep\n\ngo 1.24\n")
	writeEpisodeFile(t, repoDir, "pkg/a.go", "package pkg\n\nfunc A() int { return 1 }\n")
	writeEpisodeFile(t, repoDir, "pkg/b.go", "package pkg\n\nfunc B() int { return 2 }\n")
	writeEpisodeFile(t, repoDir, "pkg/reverted.go", "package pkg\n\nfunc Reverted() int { return 0 }\n")
	runEpisodeGit(t, repoDir, "add", "-A")
	runEpisodeGit(t, repoDir, "commit", "-m", "base")
	baseSHA := runEpisodeGit(t, repoDir, "rev-parse", "HEAD")

	// Simulate worker filesystem mutations:
	// - pkg/a.go and pkg/b.go end up modified and committed in HEAD.
	// - pkg/reverted.go was modified then restored back to baseSHA -> abandoned_edit (reverted_tracked).
	// - pkg/scratch_proto.go was created then deleted before commit -> abandoned_edit (deleted_new).
	writeEpisodeFile(t, repoDir, "pkg/a.go", "package pkg\n\nfunc A() int { return 10 }\n")
	writeEpisodeFile(t, repoDir, "pkg/b.go", "package pkg\n\nfunc B() int { return 20 }\n")
	writeEpisodeFile(t, repoDir, "pkg/reverted.go", "package pkg\n\nfunc Reverted() int { return 99 }\n")
	writeEpisodeFile(t, repoDir, "pkg/scratch_proto.go", "package pkg\n\nfunc Proto() {}\n")
	runEpisodeGit(t, repoDir, "checkout", "--", "pkg/reverted.go")
	if err := os.Remove(filepath.Join(repoDir, "pkg/scratch_proto.go")); err != nil {
		t.Fatal(err)
	}
	runEpisodeGit(t, repoDir, "add", "-A")
	runEpisodeGit(t, repoDir, "commit", "-m", "worker final commit")

	sup := &DeskCoordinatorSupervisor{
		active: make(map[int64]*ActiveDispatch),
	}
	profile := coordinator.RunnerProfile{
		Label:  "claude",
		Binary: "claude",
		Parser: coordinator.ParserClaudeJSONL,
	}
	d := CoordinatorDispatch{
		ID:           701,
		TaskKey:      "VRN-912",
		PartKey:      "R1",
		ProfileID:    "claude",
		WorktreePath: repoDir,
	}
	ad := sup.TrackDispatch(d, profile, 1206)
	ad.ConfigureEpisodeRepo(repoDir, baseSHA)

	parser := coordinator.NewLineParser(coordinator.ParserClaudeJSONL)
	var sessionRecorded atomic.Bool
	stream := strings.Join([]string{
		`{"type":"assistant","message":{"id":"m1","content":[{"type":"tool_use","id":"tu1","name":"Read","input":{"file_path":"pkg/a.go"}},{"type":"tool_use","id":"tu2","name":"Edit","input":{"file_path":"pkg/a.go"}}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"tu1","is_error":false,"content":"ok"},{"type":"tool_result","tool_use_id":"tu2","is_error":false,"content":"ok"}]}}`,
		`{"type":"assistant","message":{"id":"m2","content":[{"type":"tool_use","id":"tu3","name":"Bash","input":{"command":"go test ./pkg/..."}}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"tu3","is_error":true,"content":"--- FAIL: TestA (0.00s)\n    a_test.go:11: want 20 got 10\nFAIL\texample.com/ep/pkg\t0.01s\nexit status 1"}]}}`,
		`{"type":"assistant","message":{"id":"m3","content":[{"type":"tool_use","id":"tu4","name":"Read","input":{"file_path":"pkg/b.go"}},{"type":"tool_use","id":"tu5","name":"Edit","input":{"file_path":"pkg/b.go"}}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"tu4","is_error":false,"content":"ok"},{"type":"tool_result","tool_use_id":"tu5","is_error":false,"content":"ok"}]}}`,
		`{"type":"assistant","message":{"id":"m4","content":[{"type":"tool_use","id":"tu6","name":"Edit","input":{"file_path":"pkg/reverted.go"}},{"type":"tool_use","id":"tu7","name":"Write","input":{"file_path":"pkg/scratch_proto.go"}}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"tu6","is_error":false,"content":"ok"},{"type":"tool_result","tool_use_id":"tu7","is_error":false,"content":"ok"}]}}`,
		`{"type":"assistant","message":{"id":"m5","content":[{"type":"tool_use","id":"tu8","name":"Bash","input":{"command":"go test ./pkg/..."}}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"tu8","is_error":false,"content":"ok example.com/ep/pkg 0.01s"}]}}`,
	}, "\n")

	if err := coordinator.ScanStream(strings.NewReader(stream), coordinator.StreamStdout, parser, coordinator.DefaultMaxLineBytes, func(ev coordinator.ParsedEvent) {
		sup.HandleDispatchEvent(ad, d.ID, "", &sessionRecorded, ev)
	}); err != nil {
		t.Fatalf("ScanStream: %v", err)
	}

	now := time.Now().UTC()
	sup.FinalizeDispatchTelemetry(ad, coordinator.RunResult{StartedAt: now.Add(-2 * time.Second), EndedAt: now}, coordinator.DispatchCompleted, "")

	trace, ok := ad.FinalizedEpisode()
	if !ok {
		t.Fatalf("expected finalized episode after FinalizeDispatchTelemetry")
	}
	if !slices.Equal(trace.FinalDiffFiles, []string{"pkg/a.go", "pkg/b.go"}) {
		t.Fatalf("unexpected FinalDiffFiles: %v", trace.FinalDiffFiles)
	}
	if len(trace.TestArcs) != 1 {
		t.Fatalf("expected 1 test arc, got %+v", trace.TestArcs)
	}
	arc := trace.TestArcs[0]
	if arc.Status != coordinator.ArcStatusResolved || arc.PivotKind != coordinator.PivotFocusShift {
		t.Fatalf("expected resolved focus_shift arc, got %+v", arc)
	}
	if arc.Failure == nil || !slices.Contains(arc.Failure.FailedTests, "TestA") {
		t.Fatalf("expected TestA failure digest in arc, got %+v", arc.Failure)
	}
	if len(trace.AbandonedEdits) != 2 {
		t.Fatalf("expected 2 abandoned edits, got %+v", trace.AbandonedEdits)
	}
	abByPath := map[string]coordinator.AbandonedEdit{}
	for _, ae := range trace.AbandonedEdits {
		abByPath[ae.Path] = ae
	}
	if abByPath["pkg/reverted.go"].Kind != coordinator.AbandonedRevertedTracked || abByPath["pkg/reverted.go"].AfterFailTP == "" {
		t.Fatalf("unexpected reverted_tracked abandoned edit: %+v", abByPath["pkg/reverted.go"])
	}
	if abByPath["pkg/scratch_proto.go"].Kind != coordinator.AbandonedDeletedNew {
		t.Fatalf("unexpected deleted_new abandoned edit: %+v", abByPath["pkg/scratch_proto.go"])
	}

	// Verify compact JSON helper and explicit FinalizeEpisode idempotency.
	raw, err := MarshalEpisodeTraceJSON(trace)
	if err != nil || len(raw) == 0 || len(raw) > coordinator.MaxEpisodeTraceBytes {
		t.Fatalf("unexpected MarshalEpisodeTraceJSON len=%d err=%v", len(raw), err)
	}
	trace2, ok := ad.FinalizeEpisode(context.Background())
	if !ok || len(trace2.AbandonedEdits) != 2 {
		t.Fatalf("FinalizeEpisode should be idempotent, got ok=%v trace=%+v", ok, trace2)
	}
}
