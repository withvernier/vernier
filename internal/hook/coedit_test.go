package hook

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCoEditUnchangedAndManualEditAndDelete(t *testing.T) {
	workRoot := t.TempDir()
	stateFile := filepath.Join(t.TempDir(), "coedit.json")
	tracker := NewCoEditTracker(stateFile)

	target := filepath.Join(workRoot, "pkg", "service.go")
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("package pkg\n// agent v1\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// post_tool records SHA-256 of agent write.
	if err := tracker.RecordWrites(workRoot, []string{"pkg/service.go"}); err != nil {
		t.Fatalf("RecordWrites: %v", err)
	}

	// Ensure state file permissions are 0600 and outside workRoot.
	info, err := os.Stat(stateFile)
	if err != nil {
		t.Fatalf("state file missing: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("state file perm = %o, want 0600", perm)
	}

	// Unchanged file -> zero conflicts.
	conflicts, err := tracker.DetectConflicts(workRoot)
	if err != nil {
		t.Fatalf("DetectConflicts(unchanged): %v", err)
	}
	if len(conflicts) != 0 {
		t.Fatalf("expected no conflicts for unchanged file, got %+v", conflicts)
	}

	// Human manually modifies the file on disk.
	if err := os.WriteFile(target, []byte("package pkg\n// human manual edit\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	conflicts, err = tracker.DetectConflicts(workRoot)
	if err != nil {
		t.Fatalf("DetectConflicts(edited): %v", err)
	}
	if len(conflicts) != 1 {
		t.Fatalf("expected 1 conflict, got %+v", conflicts)
	}
	c := conflicts[0]
	if c.Path != "pkg/service.go" || c.Deleted || c.ExpectedSHA256 == "" || c.ActualSHA256 == "" || c.ExpectedSHA256 == c.ActualSHA256 {
		t.Fatalf("unexpected conflict details: %+v", c)
	}
	warning := FormatConflicts(conflicts)
	if !strings.Contains(warning, "pkg/service.go") || !strings.Contains(warning, "изменён") {
		t.Fatalf("unexpected warning: %q", warning)
	}

	// Check targeted pre_tool check via absolute path too.
	pathConflicts, err := tracker.DetectConflictsForPaths(workRoot, []string{target})
	if err != nil || len(pathConflicts) != 1 || pathConflicts[0].Path != "pkg/service.go" {
		t.Fatalf("DetectConflictsForPaths: %+v, %v", pathConflicts, err)
	}

	// Human manually deletes the file on disk.
	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}
	conflicts, err = tracker.DetectConflicts(workRoot)
	if err != nil {
		t.Fatalf("DetectConflicts(deleted): %v", err)
	}
	if len(conflicts) != 1 || !conflicts[0].Deleted || conflicts[0].Path != "pkg/service.go" {
		t.Fatalf("expected deleted conflict, got %+v", conflicts)
	}
	delWarning := FormatConflicts(conflicts)
	if !strings.Contains(delWarning, "pkg/service.go") || !strings.Contains(delWarning, "удалён") {
		t.Fatalf("unexpected delete warning: %q", delWarning)
	}

	// If the agent explicitly deletes the file in post_tool, it is removed from tracker.
	if err := tracker.RecordWrites(workRoot, []string{"pkg/service.go"}); err != nil {
		t.Fatalf("RecordWrites(deleted): %v", err)
	}
	conflicts, err = tracker.DetectConflicts(workRoot)
	if err != nil || len(conflicts) != 0 {
		t.Fatalf("expected no conflicts after agent delete, got %+v, %v", conflicts, err)
	}
}

func TestCoEditRejectsSymlinksAndOutsideWorkRoot(t *testing.T) {
	workRoot := t.TempDir()
	outsideDir := t.TempDir()
	outsideFile := filepath.Join(outsideDir, "secret.txt")
	if err := os.WriteFile(outsideFile, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	linkPath := filepath.Join(workRoot, "link.txt")
	if err := os.Symlink(outsideFile, linkPath); err != nil {
		t.Fatal(err)
	}
	subLinkDir := filepath.Join(workRoot, "linked-dir")
	if err := os.Symlink(outsideDir, subLinkDir); err != nil {
		t.Fatal(err)
	}

	tracker := NewCoEditTracker(filepath.Join(t.TempDir(), "state.json"))

	for _, bad := range []string{
		"../outside.txt",
		outsideFile,
		"link.txt",
		"linked-dir/secret.txt",
		".git/config",
	} {
		if err := tracker.RecordWrites(workRoot, []string{bad}); err == nil {
			t.Errorf("RecordWrites(%q) unexpectedly succeeded", bad)
		}
	}
}

func TestDefaultCoEditStateFileOutsideWorktree(t *testing.T) {
	stateRoot := t.TempDir()
	t.Setenv("XDG_STATE_HOME", stateRoot)
	workRoot := t.TempDir()

	path, err := DefaultCoEditStateFile(workRoot, "sess-42")
	if err != nil {
		t.Fatalf("DefaultCoEditStateFile: %v", err)
	}
	if !strings.HasPrefix(path, filepath.Join(stateRoot, "vrn-agent", "coedit")) {
		t.Fatalf("unexpected state path: %s", path)
	}
	if strings.HasPrefix(path, workRoot) {
		t.Fatalf("state file must be outside workRoot: %s", path)
	}
}

func TestCoEditIgnoresAndPrunesRemovedWorktree(t *testing.T) {
	workRoot := t.TempDir()
	tracker := NewCoEditTracker(filepath.Join(t.TempDir(), "state.json"))

	wtRemoved := filepath.Join(workRoot, ".worktrees", "pair-old-1")
	wtActive := filepath.Join(workRoot, ".worktrees", "pair-active-2")
	for _, dir := range []string{wtRemoved, wtActive} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	fOld := filepath.Join(wtRemoved, "a.go")
	fActive := filepath.Join(wtActive, "b.go")
	fMain := filepath.Join(workRoot, "c.go")
	for _, f := range []string{fOld, fActive, fMain} {
		if err := os.WriteFile(f, []byte("package main\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	if err := tracker.RecordWrites(workRoot, []string{
		".worktrees/pair-old-1/a.go",
		".worktrees/pair-active-2/b.go",
		"c.go",
	}); err != nil {
		t.Fatalf("RecordWrites: %v", err)
	}

	// Removing the entire worktree directory must NOT report phantom co-edit conflicts.
	if err := os.RemoveAll(wtRemoved); err != nil {
		t.Fatal(err)
	}
	conflicts, err := tracker.DetectConflicts(workRoot)
	if err != nil {
		t.Fatalf("DetectConflicts after worktree removal: %v", err)
	}
	if len(conflicts) != 0 {
		t.Fatalf("expected 0 conflicts after removing worktree dir, got %+v", conflicts)
	}

	// Deleting a file inside a still-existing worktree MUST still report a genuine conflict.
	if err := os.Remove(fActive); err != nil {
		t.Fatal(err)
	}
	conflicts, err = tracker.DetectConflicts(workRoot)
	if err != nil {
		t.Fatalf("DetectConflicts after file removal in active worktree: %v", err)
	}
	if len(conflicts) != 1 || conflicts[0].Path != ".worktrees/pair-active-2/b.go" || !conflicts[0].Deleted {
		t.Fatalf("expected 1 deleted conflict in active worktree, got %+v", conflicts)
	}

	// Next RecordWrites prunes stale entries from the removed worktree.
	if err := tracker.RecordWrites(workRoot, []string{"c.go"}); err != nil {
		t.Fatalf("RecordWrites prune pass: %v", err)
	}
	raw, err := os.ReadFile(tracker.StateFile)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "pair-old-1") {
		t.Fatalf("expected removed worktree entry to be pruned from state file, got:\n%s", raw)
	}
}

func TestCoEditAcknowledgeReadsTrackedOnlyAndDeleted(t *testing.T) {
	workRoot := t.TempDir()
	outsideFile := filepath.Join(t.TempDir(), "skill.md")
	if err := os.WriteFile(outsideFile, []byte("skill\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tracker := NewCoEditTracker(filepath.Join(t.TempDir(), "coedit.json"))

	tracked := filepath.Join(workRoot, "app.go")
	untracked := filepath.Join(workRoot, "notes.go")
	if err := os.WriteFile(tracked, []byte("package app\n// v1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(untracked, []byte("package app\n// untracked\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := tracker.RecordWrites(workRoot, []string{"app.go"}); err != nil {
		t.Fatalf("RecordWrites: %v", err)
	}

	// Human modifies tracked file.
	if err := os.WriteFile(tracked, []byte("package app\n// human\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Reading an untracked file and an outside path must succeed without adding them or clearing app.go.
	if err := tracker.AcknowledgeReads(workRoot, []string{"notes.go", outsideFile}); err != nil {
		t.Fatalf("AcknowledgeReads(untracked+outside): %v", err)
	}
	raw, err := os.ReadFile(tracker.StateFile)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "notes.go") || strings.Contains(string(raw), "skill.md") {
		t.Fatalf("AcknowledgeReads must not add untracked files: %s", raw)
	}
	if conflicts, err := tracker.DetectConflicts(workRoot); err != nil || len(conflicts) != 1 {
		t.Fatalf("expected app.go conflict preserved, got %+v err=%v", conflicts, err)
	}

	// Explicit read of tracked file updates SHA-256 and resolves conflict.
	if err := tracker.AcknowledgeReads(workRoot, []string{"app.go"}); err != nil {
		t.Fatalf("AcknowledgeReads(app.go): %v", err)
	}
	if conflicts, err := tracker.DetectConflicts(workRoot); err != nil || len(conflicts) != 0 {
		t.Fatalf("expected 0 conflicts after AcknowledgeReads, got %+v err=%v", conflicts, err)
	}

	// If tracked file is deleted on disk, AcknowledgeReads drops it from snapshot.
	if err := os.Remove(tracked); err != nil {
		t.Fatal(err)
	}
	if conflicts, err := tracker.DetectConflicts(workRoot); err != nil || len(conflicts) != 1 || !conflicts[0].Deleted {
		t.Fatalf("expected deleted conflict, got %+v err=%v", conflicts, err)
	}
	if err := tracker.AcknowledgeReads(workRoot, []string{"app.go"}); err != nil {
		t.Fatalf("AcknowledgeReads(deleted): %v", err)
	}
	if conflicts, err := tracker.DetectConflicts(workRoot); err != nil || len(conflicts) != 0 {
		t.Fatalf("expected 0 conflicts after acknowledging delete, got %+v err=%v", conflicts, err)
	}
}

func TestLifecycleEditGofmtEditAndHumanConflictRecovery(t *testing.T) {
	workRoot := t.TempDir()
	tracker := NewCoEditTracker(filepath.Join(t.TempDir(), "coedit.json"))
	appFile := filepath.Join(workRoot, "app.go")
	if err := os.WriteFile(appFile, []byte("package app\nfunc  A(){}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := LifecycleConfig{
		WorkDir:      workRoot,
		Phase:        PhaseImplement,
		AllowedPaths: []string{"app.go"},
		CoEdit:       tracker,
	}

	// 1. Agent edits app.go -> post_tool records fingerprint.
	if _, err := HandleEvent(context.Background(), cfg, HookEvent{
		Harness: HarnessAgy, Event: EventPostTool, ToolName: "edit_file",
		FilePaths: []string{"app.go"}, ToolSucceeded: true,
	}); err != nil {
		t.Fatalf("post_tool edit: %v", err)
	}

	// 2. Agent runs allowed `gofmt -w app.go`: pre_tool -> formatted on disk -> post_tool.
	preFmt, err := HandleEvent(context.Background(), cfg, HookEvent{
		Harness: HarnessAgy, Event: EventPreTool, ToolName: "run_command", Command: "gofmt -w app.go",
	})
	if err != nil || !preFmt.Allowed {
		t.Fatalf("pre_tool gofmt expected allowed, got %+v err=%v", preFmt, err)
	}
	if err := os.WriteFile(appFile, []byte("package app\n\nfunc A() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := HandleEvent(context.Background(), cfg, HookEvent{
		Harness: HarnessAgy, Event: EventPostTool, ToolName: "run_command",
		Command: "gofmt -w app.go", ToolSucceeded: true,
	}); err != nil {
		t.Fatalf("post_tool gofmt: %v", err)
	}

	// 3. Subsequent edit_file passes without co-edit block.
	preEdit, err := HandleEvent(context.Background(), cfg, HookEvent{
		Harness: HarnessAgy, Event: EventPreTool, ToolName: "edit_file", FilePaths: []string{"app.go"},
	})
	if err != nil || !preEdit.Allowed {
		t.Fatalf("edit after gofmt -w must pass, got %+v err=%v", preEdit, err)
	}

	// 4. Human manually edits app.go -> edit_file is blocked.
	if err := os.WriteFile(appFile, []byte("package app\n\n// human edit\nfunc A() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	blocked, err := HandleEvent(context.Background(), cfg, HookEvent{
		Harness: HarnessAgy, Event: EventPreTool, ToolName: "edit_file", FilePaths: []string{"app.go"},
	})
	if err != nil || blocked.Allowed || len(blocked.CoEdits) != 1 {
		t.Fatalf("manual human edit must block edit_file, got %+v err=%v", blocked, err)
	}

	// 5. Non-explicit read tools (grep, list_dir, find) and failed read_file must NOT clear the conflict.
	for _, tool := range []string{"grep", "list_dir", "find"} {
		if _, err := HandleEvent(context.Background(), cfg, HookEvent{
			Harness: HarnessAgy, Event: EventPostTool, ToolName: tool,
			FilePaths: []string{"app.go"}, ToolSucceeded: true,
		}); err != nil {
			t.Fatalf("post_tool %s: %v", tool, err)
		}
	}
	if _, err := HandleEvent(context.Background(), cfg, HookEvent{
		Harness: HarnessAgy, Event: EventPostTool, ToolName: "read_file",
		FilePaths: []string{"app.go"}, ToolSucceeded: false,
	}); err != nil {
		t.Fatalf("failed read_file: %v", err)
	}

	// 6. Running gofmt -w after a pre-existing human edit must NOT swallow the pre-shell conflict.
	if res, err := HandleEvent(context.Background(), cfg, HookEvent{
		Harness: HarnessAgy, Event: EventPreTool, ToolName: "run_command", Command: "gofmt -w app.go",
	}); err != nil || !res.Allowed {
		t.Fatalf("pre_tool gofmt: %+v err=%v", res, err)
	}
	if err := os.WriteFile(appFile, []byte("package app\n\n// human edit formatted\nfunc A() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := HandleEvent(context.Background(), cfg, HookEvent{
		Harness: HarnessAgy, Event: EventPostTool, ToolName: "run_command",
		Command: "gofmt -w app.go", ToolSucceeded: true,
	}); err != nil {
		t.Fatalf("post_tool gofmt after human edit: %v", err)
	}
	stillBlocked, err := HandleEvent(context.Background(), cfg, HookEvent{
		Harness: HarnessAgy, Event: EventPreTool, ToolName: "edit_file", FilePaths: []string{"app.go"},
	})
	if err != nil || stillBlocked.Allowed || len(stillBlocked.CoEdits) != 1 {
		t.Fatalf("pre-shell human edit must remain blocked after gofmt -w, got %+v err=%v", stillBlocked, err)
	}

	// 7. Explicit read_file resolves the conflict and unblocks edit_file.
	if _, err := HandleEvent(context.Background(), cfg, HookEvent{
		Harness: HarnessAgy, Event: EventPostTool, ToolName: "read_file",
		FilePaths: []string{"app.go"}, ToolSucceeded: true,
	}); err != nil {
		t.Fatalf("post_tool read_file: %v", err)
	}
	unblocked, err := HandleEvent(context.Background(), cfg, HookEvent{
		Harness: HarnessAgy, Event: EventPreTool, ToolName: "edit_file", FilePaths: []string{"app.go"},
	})
	if err != nil || !unblocked.Allowed {
		t.Fatalf("edit_file must be allowed after explicit read_file, got %+v err=%v", unblocked, err)
	}
}

func TestExtractWriteTargetsFormattersAndGeneratorSync(t *testing.T) {
	cases := []struct {
		cmd    string
		want   []string
		opaque bool
	}{
		{"prettier --write web/src/app.tsx", []string{"web/src/app.tsx"}, false},
		{"npx prettier -w web/src/a.tsx", []string{"web/src/a.tsx"}, false},
		{"prettier --check web/src/app.tsx", nil, false},
		{"biome format --write web/src/a.ts", []string{"web/src/a.ts"}, false},
		{"biome check --write", nil, true},
		{"biome check web/src/a.ts", nil, false},
		{"eslint --fix web/src/a.ts", []string{"web/src/a.ts"}, false},
		{"eslint web/src/a.ts", nil, false},
		{"sqlc generate", nil, true},
		{"sqlc vet", nil, false},
		{"orval --config orval.config.ts", nil, true},
		{"orval --version", nil, false},
		{"go generate ./...", nil, true},
		{"go test ./...", nil, false},
	}
	for _, tc := range cases {
		parsed, err := TokenizeShell(tc.cmd)
		if err != nil || len(parsed) != 1 {
			t.Fatalf("TokenizeShell(%q): %v", tc.cmd, err)
		}
		got, opaque := extractWriteTargets(parsed[0])
		if opaque != tc.opaque || strings.Join(got, ",") != strings.Join(tc.want, ",") {
			t.Errorf("extractWriteTargets(%q) = (%v, %v), want (%v, %v)", tc.cmd, got, opaque, tc.want, tc.opaque)
		}
	}

	// Generator (sqlc generate) updates tracked files in AllowedPaths without swallowing pre-shell human edits.
	workRoot := t.TempDir()
	tracker := NewCoEditTracker(filepath.Join(t.TempDir(), "coedit.json"))
	genFile := filepath.Join(workRoot, "internal", "dbgen", "queries.go")
	humanFile := filepath.Join(workRoot, "internal", "dbgen", "models.go")
	if err := os.MkdirAll(filepath.Dir(genFile), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{genFile, humanFile} {
		if err := os.WriteFile(f, []byte("package dbgen\n// v1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := tracker.RecordWrites(workRoot, []string{"internal/dbgen/queries.go", "internal/dbgen/models.go"}); err != nil {
		t.Fatal(err)
	}
	// Human edits models.go BEFORE sqlc generate runs.
	if err := os.WriteFile(humanFile, []byte("package dbgen\n// human\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := LifecycleConfig{
		WorkDir:      workRoot,
		Phase:        PhaseImplement,
		AllowedPaths: []string{"internal/dbgen/"},
		CoEdit:       tracker,
	}
	if res, err := HandleEvent(context.Background(), cfg, HookEvent{
		Harness: HarnessCodex, Event: EventPreTool, ToolName: "run_command", Command: "sqlc generate",
	}); err != nil || !res.Allowed {
		t.Fatalf("pre_tool sqlc generate: %+v err=%v", res, err)
	}
	if err := os.WriteFile(genFile, []byte("package dbgen\n// generated v2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := HandleEvent(context.Background(), cfg, HookEvent{
		Harness: HarnessCodex, Event: EventPostTool, ToolName: "run_command",
		Command: "sqlc generate", ToolSucceeded: true,
	}); err != nil {
		t.Fatalf("post_tool sqlc generate: %v", err)
	}
	conflicts, err := tracker.DetectConflicts(workRoot)
	if err != nil {
		t.Fatal(err)
	}
	if len(conflicts) != 1 || conflicts[0].Path != "internal/dbgen/models.go" {
		t.Fatalf("expected only pre-shell human edit conflict on models.go, got %+v", conflicts)
	}
}

func TestCoEditShellSyncPreservesUnrelatedAndAskHumanEdits(t *testing.T) {
	workRoot := t.TempDir()
	tracker := NewCoEditTracker(filepath.Join(t.TempDir(), "coedit.json"))
	fileA := filepath.Join(workRoot, "a.go")
	fileB := filepath.Join(workRoot, "b.go")
	for _, f := range []string{fileA, fileB} {
		if err := os.WriteFile(f, []byte("package p\nfunc  F(){}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := tracker.RecordWrites(workRoot, []string{"a.go", "b.go"}); err != nil {
		t.Fatalf("RecordWrites: %v", err)
	}

	// 1. Explicit target `gofmt -w a.go` (syncAllowedTracked=false) must NOT sync unrelated tracked file b.go
	// even when AllowedPaths includes both a.go and b.go and human edits b.go during shell execution.
	cfg := LifecycleConfig{
		WorkDir:      workRoot,
		Phase:        PhaseImplement,
		AllowedPaths: []string{"a.go", "b.go"},
		CoEdit:       tracker,
	}
	if pre, err := HandleEvent(context.Background(), cfg, HookEvent{
		Harness: HarnessAgy, Event: EventPreTool, ToolName: "run_command", Command: "gofmt -w a.go",
	}); err != nil || !pre.Allowed {
		t.Fatalf("pre_tool gofmt a.go: %+v err=%v", pre, err)
	}
	if err := os.WriteFile(fileA, []byte("package p\n\nfunc F() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fileB, []byte("package p\n\n// human concurrent edit\nfunc F() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := HandleEvent(context.Background(), cfg, HookEvent{
		Harness: HarnessAgy, Event: EventPostTool, ToolName: "run_command",
		Command: "gofmt -w a.go", ToolSucceeded: true,
	}); err != nil {
		t.Fatalf("post_tool gofmt a.go: %v", err)
	}
	conflicts, err := tracker.DetectConflicts(workRoot)
	if err != nil {
		t.Fatal(err)
	}
	if len(conflicts) != 1 || conflicts[0].Path != "b.go" {
		t.Fatalf("unrelated human edit on b.go must not be swallowed, got %+v", conflicts)
	}

	// 2. When PreToolFunc returns Ask=true, PrepareShellConflicts must still snapshot prior human edits
	// so approving the prompted shell command does not swallow the human edit on a.go.
	if err := os.WriteFile(fileA, []byte("package p\n\n// human edit before ask\nfunc F() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	askCfg := LifecycleConfig{
		WorkDir:      workRoot,
		Phase:        PhaseImplement,
		AllowedPaths: []string{"a.go", "b.go"},
		CoEdit:       tracker,
		PreToolFunc: func(context.Context, HookEvent) (LifecycleResult, error) {
			return LifecycleResult{Allowed: false, Ask: true, Reason: "confirm shell"}, nil
		},
	}
	askPre, err := HandleEvent(context.Background(), askCfg, HookEvent{
		Harness: HarnessAgy, Event: EventPreTool, ToolName: "run_command", Command: "gofmt -w a.go",
	})
	if err != nil || !askPre.Ask {
		t.Fatalf("expected Ask=true pre_tool result, got %+v err=%v", askPre, err)
	}
	if _, err := HandleEvent(context.Background(), askCfg, HookEvent{
		Harness: HarnessAgy, Event: EventPostTool, ToolName: "run_command",
		Command: "gofmt -w a.go", ToolSucceeded: true,
	}); err != nil {
		t.Fatalf("post_tool after Ask: %v", err)
	}
	conflicts, err = tracker.DetectConflicts(workRoot)
	if err != nil {
		t.Fatal(err)
	}
	if len(conflicts) != 2 || conflicts[0].Path != "a.go" || conflicts[1].Path != "b.go" {
		t.Fatalf("pre-shell human edit before Ask=true was swallowed, got %+v", conflicts)
	}
}

func TestToolchainCommandsSyncCoEditAndPatchSecretScanOnlyAddedLines(t *testing.T) {
	workRoot := t.TempDir()
	tracker := NewCoEditTracker(filepath.Join(t.TempDir(), "coedit.json"))
	goMod := filepath.Join(workRoot, "go.mod")
	if err := os.WriteFile(goMod, []byte("module demo\n\ngo 1.26\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := tracker.RecordWrites(workRoot, []string{"go.mod"}); err != nil {
		t.Fatal(err)
	}
	for _, cmd := range []string{"go mod tidy", "bun remove @dagrejs/dagre", "make sqlc", "bunx orval", "npm install"} {
		if targets, opaque := shellCommandMutationTargets(cmd, workRoot); len(targets) == 0 && !opaque {
			t.Fatalf("command %q must be classified as mutating/opaque for co-edit sync", cmd)
		}
	}
	cfg := LifecycleConfig{WorkDir: workRoot, Phase: PhaseImplement, AllowedPaths: []string{"go.mod"}, CoEdit: tracker}
	if res, err := HandleEvent(context.Background(), cfg, HookEvent{Harness: HarnessAgy, Event: EventPreTool, ToolName: "run_command", Command: "go mod tidy"}); err != nil || !res.Allowed {
		t.Fatalf("pre_tool go mod tidy: res=%+v err=%v", res, err)
	}
	if err := os.WriteFile(goMod, []byte("module demo\n\ngo 1.26.10\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := HandleEvent(context.Background(), cfg, HookEvent{Harness: HarnessAgy, Event: EventPostTool, ToolName: "run_command", Command: "go mod tidy", ToolSucceeded: true}); err != nil {
		t.Fatalf("post_tool go mod tidy: %v", err)
	}
	if conflicts, err := tracker.DetectConflicts(workRoot); err != nil || len(conflicts) != 0 {
		t.Fatalf("go mod tidy must not leave false co-edit conflict, got conflicts=%+v err=%v", conflicts, err)
	}
	delPatch := "*** Begin Patch\n*** Update File: a.go\n@@\n-token=" + "ghp_" + "9xK2mPqR7vN4wL8sT3bF6hJ1cD5zA0yE2uW4\n+token=redacted\n*** End Patch"
	if got := extractAddedSecretScanText(delPatch); strings.Contains(got, "ghp_") || got != "token=redacted" {
		t.Fatalf("extractAddedSecretScanText leaked deleted line: %q", got)
	}
}
