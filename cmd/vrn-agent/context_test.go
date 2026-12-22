package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

func decodeTestCursorPayload(t *testing.T, token string) (string, contextCursor) {
	t.Helper()
	_, payload, ok := strings.Cut(token, ".")
	if !ok {
		t.Fatalf("invalid cursor format: %q", token)
	}
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		t.Fatalf("decode cursor payload: %v", err)
	}
	var cur contextCursor
	if err := json.Unmarshal(raw, &cur); err != nil {
		t.Fatalf("unmarshal cursor: %v", err)
	}
	return string(raw), cur
}

func TestContextRepeatedUncommittedFileEdits(t *testing.T) {
	stateDir := t.TempDir()
	t.Setenv("VRN_AGENT_STATE_DIR", stateDir)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	writeFile := func(rel, body string) {
		t.Helper()
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}

	git := func(args ...string) string { return checkoutGit(t, root, args...) }
	git("init", "--template=", "-b", "main")
	writeFile("app/report.go", "package app // initial-secret-v0")
	writeFile("other/outside.txt", "outside-v0")
	git("add", "--", "app/report.go", "other/outside.txt")
	git("commit", "-m", "base")
	git("switch", "-c", "feature")

	var s state
	if err := json.Unmarshal([]byte(sample), &s); err != nil {
		t.Fatal(err)
	}
	s.Repos = map[string]struct{ Path, Branch string }{"local": {root, "main"}}
	item := &s.Data.Tasks[0]
	item.Repo, item.Branch = "local", "main"
	item.Parts[0].Paths = []string{"app/"}
	item.Runs = []binding{{Root: root, Branch: "feature", ID: 50, Part: "R1", Plan: 2}}

	payload, _ := json.Marshal(s)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(payload)
	}))
	defer server.Close()
	port := strings.TrimPrefix(server.URL, "http://127.0.0.1:")

	assertCursorHasOnlyHashes := func(token string, forbidden ...string) contextCursor {
		t.Helper()
		rawJSON, cur := decodeTestCursorPayload(t, token)
		for _, secret := range forbidden {
			if strings.Contains(token, secret) || strings.Contains(rawJSON, secret) {
				t.Fatalf("cursor leaked file content %q: %s", secret, rawJSON)
			}
		}
		for path, digest := range cur.Files {
			if len(digest) != contextFileDigestLength {
				t.Fatalf("unexpected digest length for %s: %q", path, digest)
			}
		}
		return cur
	}
	getChangedFiles := func(resp object) ([]string, string) {
		t.Helper()
		gitMap, ok := resp["git"].(map[string]any)
		if !ok {
			t.Fatalf("missing git section in %v", resp)
		}
		rawList, ok := gitMap["changed_files"].([]any)
		if !ok {
			t.Fatalf("missing changed_files in git section: %v", gitMap)
		}
		out := make([]string, 0, len(rawList))
		for _, v := range rawList {
			out = append(out, v.(string))
		}
		hint, _ := gitMap["read"].(string)
		return out, hint
	}

	// Initial read establishes baseline fingerprints without emitting changed_files.
	first := readContext(t, port, "")
	if first["mode"] != "full" {
		t.Fatalf("expected full mode, got %v", first)
	}
	cur0 := assertCursorHasOnlyHashes(first["cursor"].(string), "initial-secret-v0", "outside-v0")
	if _, leaked := cur0.Files["other/outside.txt"]; leaked {
		t.Fatalf("cursor tracked out-of-scope file: %v", cur0.Files)
	}
	if cur0.Files["app/report.go"] == "" {
		t.Fatalf("expected app/report.go in cursor: %v", cur0.Files)
	}

	// Edit 1 (uncommitted) to app/report.go: dirty flips false -> true and file fingerprint changes.
	assertContextTracksScopedFileChanges(t, writeFile, port, first, getChangedFiles, assertCursorHasOnlyHashes, root)

	if entries, err := os.ReadDir(stateDir); err != nil || len(entries) != 0 {
		t.Fatalf("context touched inbox state dir: %v %v", entries, err)
	}
}

func assertContextTracksScopedFileChanges(t *testing.T, writeFile func(rel string, body string), port string, first object, getChangedFiles func(resp object) ([]string, string), assertCursorHasOnlyHashes func(token string, forbidden ...string) contextCursor, root string) {
	t.Helper()
	writeFile("app/report.go", "package app // first-secret-v1")
	second := readContext(t, port, "--since "+first["cursor"].(string))
	if second["mode"] != "delta" || second["work"] != nil || second["mail"] != nil {
		t.Fatalf("edit1 unexpected response: %v", second)
	}
	changed1, hint1 := getChangedFiles(second)
	if !slices.Equal(changed1, []string{"app/report.go"}) || !strings.Contains(hint1, "Перечитайте") {
		t.Fatalf("edit1 changed=%q hint=%q", changed1, hint1)
	}
	assertCursorHasOnlyHashes(second["cursor"].(string), "first-secret-v1")

	// Edit 2 (uncommitted) to the SAME already-dirty file: dirty stays true, HEAD stays same,
	// yet context --since MUST still report app/report.go as changed.
	writeFile("app/report.go", "package app // second-secret-v2")
	third := readContext(t, port, "--since "+second["cursor"].(string))
	if third["mode"] != "delta" || third["work"] != nil || third["mail"] != nil {
		t.Fatalf("edit2 unexpected response: %v", third)
	}
	changed2, hint2 := getChangedFiles(third)
	if !slices.Equal(changed2, []string{"app/report.go"}) || !strings.Contains(hint2, "Перечитайте") {
		t.Fatalf("edit2 changed=%q hint=%q", changed2, hint2)
	}
	assertCursorHasOnlyHashes(third["cursor"].(string), "second-secret-v2")

	// 3rd read without further edits MUST return an empty delta.
	fourth := readContext(t, port, "--since "+third["cursor"].(string))
	if fourth["mode"] != "delta" || fourth["work"] != nil || fourth["mail"] != nil || fourth["git"] != nil {
		t.Fatalf("unchanged 3rd read must be empty delta, got %v", fourth)
	}

	// Editing an out-of-scope file while already dirty must not appear in changed_files.
	writeFile("other/outside.txt", "outside-v1")
	fifth := readContext(t, port, "--since "+fourth["cursor"].(string))
	if fifth["mode"] != "delta" || fifth["git"] != nil {
		t.Fatalf("out-of-scope edit on dirty worktree should not trigger git delta: %v", fifth)
	}

	// Creating and deleting a file inside scope are both reported cleanly.
	writeFile("app/new.go", "package app // created-secret")
	sixth := readContext(t, port, "--since "+fifth["cursor"].(string))
	changedCreate, _ := getChangedFiles(sixth)
	if !slices.Equal(changedCreate, []string{"app/new.go"}) {
		t.Fatalf("create diff=%q want [app/new.go]", changedCreate)
	}
	assertCursorHasOnlyHashes(sixth["cursor"].(string), "created-secret")

	if err := os.Remove(filepath.Join(root, "app/new.go")); err != nil {
		t.Fatal(err)
	}
	seventh := readContext(t, port, "--since "+sixth["cursor"].(string))
	changedDelete, _ := getChangedFiles(seventh)
	if !slices.Equal(changedDelete, []string{"app/new.go"}) {
		t.Fatalf("delete diff=%q want [app/new.go]", changedDelete)
	}
}

func TestContextBranchDivergenceNonFastForwardAndSync(t *testing.T) {
	stateDir := t.TempDir()
	t.Setenv("VRN_AGENT_STATE_DIR", stateDir)

	repoDir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	checkoutGit(t, repoDir, "init", "--template=", "-b", "main")
	writeTestFile(t, repoDir, "base.txt", "base\n")
	checkoutGit(t, repoDir, "add", "base.txt")
	checkoutGit(t, repoDir, "commit", "-m", "base")
	baseSHA := checkoutGit(t, repoDir, "rev-parse", "main")

	// Branch 1 edits file1.txt from base.
	checkoutGit(t, repoDir, "switch", "-c", "branch-1")
	writeTestFile(t, repoDir, "file1.txt", "branch 1 work\n")
	checkoutGit(t, repoDir, "add", "file1.txt")
	checkoutGit(t, repoDir, "commit", "-m", "branch 1 commit")
	b1SHA := checkoutGit(t, repoDir, "rev-parse", "HEAD")

	// Branch 2 starts from the same base in a linked worktree and edits file2.txt.
	checkoutGit(t, repoDir, "switch", "main")
	wtParent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	wt2 := filepath.Join(wtParent, "wt-b2")
	checkoutGit(t, repoDir, "worktree", "add", "-b", "branch-2", wt2, baseSHA)
	writeTestFile(t, wt2, "file2.txt", "branch 2 work\n")
	checkoutGit(t, wt2, "add", "file2.txt")
	checkoutGit(t, wt2, "commit", "-m", "branch 2 commit")
	b2SHA := checkoutGit(t, wt2, "rev-parse", "HEAD")

	var s state
	if err := json.Unmarshal([]byte(sample), &s); err != nil {
		t.Fatal(err)
	}
	s.Repos = map[string]struct{ Path, Branch string }{"local": {repoDir, "main"}}
	item := &s.Data.Tasks[0]
	item.Repo, item.Branch = "local", "main"
	item.Runs = []binding{{Root: wt2, Branch: "branch-2", Base: baseSHA, ID: 71, Part: "R1", Plan: 2}}
	// Simulate an already-accepted part pointing to the pre-rebase SHA to ensure acceptance is never transferred.
	item.Parts = append(item.Parts, part{Key: "R2", State: "accepted", Commits: map[string]string{"local": b2SHA}})

	payload, _ := json.Marshal(s)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(payload)
	}))
	defer server.Close()
	port := strings.TrimPrefix(server.URL, "http://127.0.0.1:")

	t.Chdir(wt2)

	// 1. Before branch-1 merges into main: branch-2 is synced, no divergence warning.
	first := readContext(t, port, "")
	if first["mode"] != "full" || first["next"] != "resume" || first["divergence_warning"] != nil {
		t.Fatalf("unexpected initial context: %+v", first)
	}
	run1 := firstGitRun(t, first)
	if run1["status"] != "synced" || run1["diverged"] != false ||
		run1["target"] != "main" || run1["target_sha"] != baseSHA ||
		run1["branch"] != "branch-2" || run1["branch_sha"] != b2SHA ||
		run1["base_sha"] != baseSHA || run1["merge_base"] != baseSHA ||
		run1["behind"] != float64(0) || run1["ahead"] != float64(1) ||
		run1["current"] != true || run1["warning"] != nil || run1["action"] != nil {
		t.Fatalf("unexpected synced run: %+v", run1)
	}

	// 2. Merge branch-1 into main; keep an untracked file in wt2 and verify context is strictly read-only.
	checkoutGit(t, repoDir, "merge", "--ff-only", "branch-1")
	if got := checkoutGit(t, repoDir, "rev-parse", "main"); got != b1SHA {
		t.Fatalf("main = %s, want %s", got, b1SHA)
	}
	writeTestFile(t, wt2, "notes.tmp", "uncommitted local note\n")
	beforeGit := captureGitState(t, repoDir, wt2)

	second := readContext(t, port, "--since "+first["cursor"].(string))
	afterGit := captureGitState(t, repoDir, wt2)
	if beforeGit != afterGit {
		t.Fatalf("context mutated Git state:\nbefore:\n%s\nafter:\n%s", beforeGit, afterGit)
	}
	if second["mode"] != "delta" || second["rev"] != first["rev"] ||
		second["work"] != nil || second["mail"] != nil || second["next"] != "resume" {
		t.Fatalf("unexpected diverged delta: %+v", second)
	}
	warn, _ := second["divergence_warning"].(string)
	if warn == "" || !strings.Contains(warn, "branch-2") || !strings.Contains(warn, "main") ||
		!strings.Contains(warn, b2SHA) || !strings.Contains(warn, b1SHA) {
		t.Fatalf("unexpected divergence_warning: %q", warn)
	}
	run2 := firstGitRun(t, second)
	if run2["status"] != "non_fast_forward" || run2["diverged"] != true ||
		run2["target"] != "main" || run2["target_sha"] != b1SHA ||
		run2["branch"] != "branch-2" || run2["branch_sha"] != b2SHA ||
		run2["merge_base"] != baseSHA || run2["behind"] != float64(1) || run2["ahead"] != float64(1) ||
		run2["conflicts"] != nil || run2["warning"] == nil || run2["action"] == nil {
		t.Fatalf("unexpected non_fast_forward run: %+v", run2)
	}

	// 3. Rebase branch-2 onto main -> warning disappears in --since delta even at same Desk rev,
	//    and previously accepted SHA (b2SHA) is NOT transferred to the new rebased commit.
	assertRebasedContextDoesNotTransferAcceptance(t, wt2, b2SHA, port, second, first, b1SHA)

	// Context read must never touch inbox state.
	if entries, err := os.ReadDir(stateDir); err != nil || len(entries) != 0 {
		t.Fatalf("context touched inbox state: %v %v", entries, err)
	}
}

func assertRebasedContextDoesNotTransferAcceptance(t *testing.T, wt2 string, b2SHA string, port string, second object, first object, b1SHA string) {
	t.Helper()
	if err := os.Remove(filepath.Join(wt2, "notes.tmp")); err != nil {
		t.Fatal(err)
	}
	checkoutGit(t, wt2, "rebase", "main")
	rebasedSHA := checkoutGit(t, wt2, "rev-parse", "HEAD")
	if rebasedSHA == b2SHA {
		t.Fatal("expected rebase to create a new commit SHA")
	}

	third := readContext(t, port, "--since "+second["cursor"].(string))
	if third["mode"] != "delta" || third["rev"] != first["rev"] ||
		third["work"] != nil || third["mail"] != nil || third["next"] != "resume" ||
		third["divergence_warning"] != nil {
		t.Fatalf("unexpected synced delta: %+v", third)
	}
	run3 := firstGitRun(t, third)
	if run3["status"] != "synced" || run3["diverged"] != false ||
		run3["target_sha"] != b1SHA || run3["branch_sha"] != rebasedSHA ||
		run3["merge_base"] != b1SHA || run3["behind"] != float64(0) || run3["ahead"] != float64(1) ||
		run3["warning"] != nil || run3["action"] != nil {
		t.Fatalf("unexpected synced run after rebase: %+v", run3)
	}
	gitSection := third["git"].(map[string]any)
	commits := gitSection["commits"].([]any)
	if len(commits) != 1 {
		t.Fatalf("expected 1 accepted commit proof, got %+v", commits)
	}
	proof := commits[0].(map[string]any)
	if proof["part"] != "R2" || proof["sha"] != b2SHA || proof["status"] != "unverified" || gitSection["verified"] != false {
		t.Fatalf("accepted SHA was altered or transferred: %+v (git=%+v)", proof, gitSection)
	}
}

func TestContextBranchDivergenceConflict(t *testing.T) {
	stateDir := t.TempDir()
	t.Setenv("VRN_AGENT_STATE_DIR", stateDir)

	repoDir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	checkoutGit(t, repoDir, "init", "--template=", "-b", "main")
	writeTestFile(t, repoDir, "shared.txt", "line1\nline2\n")
	checkoutGit(t, repoDir, "add", "shared.txt")
	checkoutGit(t, repoDir, "commit", "-m", "base")
	baseSHA := checkoutGit(t, repoDir, "rev-parse", "main")

	checkoutGit(t, repoDir, "switch", "-c", "branch-1")
	writeTestFile(t, repoDir, "shared.txt", "branch-1\nline2\n")
	checkoutGit(t, repoDir, "add", "shared.txt")
	checkoutGit(t, repoDir, "commit", "-m", "branch 1 conflict edit")
	b1SHA := checkoutGit(t, repoDir, "rev-parse", "HEAD")

	checkoutGit(t, repoDir, "switch", "main")
	wtParent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	wt2 := filepath.Join(wtParent, "wt-conflict")
	checkoutGit(t, repoDir, "worktree", "add", "-b", "branch-2", wt2, baseSHA)
	writeTestFile(t, wt2, "shared.txt", "branch-2\nline2\n")
	checkoutGit(t, wt2, "add", "shared.txt")
	checkoutGit(t, wt2, "commit", "-m", "branch 2 conflict edit")
	b2SHA := checkoutGit(t, wt2, "rev-parse", "HEAD")

	// Merge branch-1 into main so branch-2 now conflicts with main.
	checkoutGit(t, repoDir, "merge", "--ff-only", "branch-1")

	var s state
	if err := json.Unmarshal([]byte(sample), &s); err != nil {
		t.Fatal(err)
	}
	s.Repos = map[string]struct{ Path, Branch string }{"local": {repoDir, "main"}}
	item := &s.Data.Tasks[0]
	item.Repo, item.Branch = "local", "main"
	item.Runs = []binding{{Root: wt2, Branch: "branch-2", Base: baseSHA, ID: 72, Part: "R1", Plan: 2}}

	payload, _ := json.Marshal(s)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(payload)
	}))
	defer server.Close()
	port := strings.TrimPrefix(server.URL, "http://127.0.0.1:")

	t.Chdir(wt2)
	beforeGit := captureGitState(t, repoDir, wt2)
	got := readContext(t, port, "")
	afterGit := captureGitState(t, repoDir, wt2)
	if beforeGit != afterGit {
		t.Fatalf("context mutated Git state on conflict:\nbefore:\n%s\nafter:\n%s", beforeGit, afterGit)
	}

	if got["next"] != "resume" {
		t.Fatalf("next changed unexpectedly: %+v", got)
	}
	warn, _ := got["divergence_warning"].(string)
	if warn == "" || !strings.Contains(warn, "shared.txt") || !strings.Contains(warn, b1SHA) || !strings.Contains(warn, b2SHA) {
		t.Fatalf("unexpected conflict warning: %q", warn)
	}
	run := firstGitRun(t, got)
	if run["status"] != "conflict" || run["diverged"] != true ||
		run["target"] != "main" || run["target_sha"] != b1SHA ||
		run["branch"] != "branch-2" || run["branch_sha"] != b2SHA ||
		run["merge_base"] != baseSHA || run["behind"] != float64(1) || run["ahead"] != float64(1) ||
		run["action"] == nil {
		t.Fatalf("unexpected conflict run: %+v", run)
	}
	conflicts, ok := run["conflicts"].([]any)
	if !ok || len(conflicts) != 1 || conflicts[0] != "shared.txt" {
		t.Fatalf("unexpected conflicts list: %+v", run["conflicts"])
	}
	if entries, err := os.ReadDir(stateDir); err != nil || len(entries) != 0 {
		t.Fatalf("context touched inbox state: %v %v", entries, err)
	}
}

func TestContextBranchDivergenceUnverifiedGit(t *testing.T) {
	stateDir := t.TempDir()
	t.Setenv("VRN_AGENT_STATE_DIR", stateDir)

	repoDir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	checkoutGit(t, repoDir, "init", "--template=", "-b", "main")
	checkoutGit(t, repoDir, "commit", "--allow-empty", "-m", "base")
	mainSHA := checkoutGit(t, repoDir, "rev-parse", "main")

	var snapshot atomic.Value
	buildState := func(targetBranch, runBranch string) string {
		var s state
		if err := json.Unmarshal([]byte(sample), &s); err != nil {
			t.Fatal(err)
		}
		s.Repos = map[string]struct{ Path, Branch string }{"local": {repoDir, targetBranch}}
		item := &s.Data.Tasks[0]
		item.Repo, item.Branch = "local", targetBranch
		item.Runs = []binding{{Root: repoDir, Branch: runBranch, Base: mainSHA, ID: 73, Part: "R1", Plan: 2}}
		raw, _ := json.Marshal(s)
		return string(raw)
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, snapshot.Load().(string))
	}))
	defer server.Close()
	port := strings.TrimPrefix(server.URL, "http://127.0.0.1:")

	// Case A: working branch is missing locally.
	snapshot.Store(buildState("main", "missing-work-branch"))
	t.Chdir(repoDir)
	missingWork := readContext(t, port, "VRN-102")
	if missingWork["task"] != "VRN-102" || missingWork["work"] == nil || missingWork["divergence_warning"] != nil {
		t.Fatalf("unexpected context for missing work branch: %+v", missingWork)
	}
	runA := firstGitRun(t, missingWork)
	if runA["status"] != "unverified" || runA["diverged"] != false ||
		runA["target"] != "main" || runA["target_sha"] != mainSHA ||
		runA["branch"] != "missing-work-branch" || runA["warning"] == nil {
		t.Fatalf("unexpected unverified run A: %+v", runA)
	}
	if missingWork["git"].(map[string]any)["verified"] != false {
		t.Fatalf("expected git.verified=false: %+v", missingWork["git"])
	}

	// Case B: target branch is missing locally.
	snapshot.Store(buildState("missing-target", "main"))
	missingTarget := readContext(t, port, "VRN-102")
	if missingTarget["task"] != "VRN-102" || missingTarget["work"] == nil || missingTarget["divergence_warning"] != nil {
		t.Fatalf("unexpected context for missing target branch: %+v", missingTarget)
	}
	runB := firstGitRun(t, missingTarget)
	if runB["status"] != "unverified" || runB["diverged"] != false || runB["warning"] == nil {
		t.Fatalf("unexpected unverified run B: %+v", runB)
	}
	if entries, err := os.ReadDir(stateDir); err != nil || len(entries) != 0 {
		t.Fatalf("context touched inbox state: %v %v", entries, err)
	}
}

func TestContextSearchDiagnosticsAndInvariants(t *testing.T) {
	stateDir := t.TempDir()
	t.Setenv("VRN_AGENT_STATE_DIR", stateDir)

	var s state
	if err := json.Unmarshal([]byte(sample), &s); err != nil {
		t.Fatal(err)
	}
	// Ensure both private and public mail texts exist so we can assert they never leak into search queries.
	s.Data.Letters = append(s.Data.Letters,
		letter{ID: 50, Task: "u", Private: new(true), Body: "PRIVATE_MAIL_SHOULD_NEVER_BE_SEARCHED", Status: "linked"},
		letter{ID: 51, Task: "u", Private: new(false), Body: "PUBLIC_MAIL_SHOULD_NEVER_BE_SEARCHED", Status: "linked"},
	)
	snapshotJSON, _ := json.Marshal(s)

	var nextReply atomic.Value
	var searchCalls atomic.Int32
	var lastQuery atomic.Value

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /api/state":
			io.WriteString(w, string(snapshotJSON))
		case "GET /api/agent/coordinator/journal":
			_ = json.NewEncoder(w).Encode(map[string]any{"entries": []any{}})
		case "POST /api/search":
			searchCalls.Add(1)
			raw, _ := io.ReadAll(r.Body)
			lastQuery.Store(string(raw))
			rep := nextReply.Load().(contextSearchReply)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(rep.code)
			io.WriteString(w, rep.body)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	port := strings.TrimPrefix(server.URL, "http://127.0.0.1:")

	// Without --search, context must never query the index.
	baseline := readContext(t, port, "VRN-102")
	if searchCalls.Load() != 0 || baseline["search"] != nil {
		t.Fatalf("context without --search touched index: calls=%d search=%v", searchCalls.Load(), baseline["search"])
	}

	for _, sc := range contextSearchScenarios() {
		t.Run(sc.name, func(t *testing.T) {
			beforeCalls := searchCalls.Load()
			nextReply.Store(sc.reply)
			var buf strings.Builder
			if err := run(t.Context(), []string{"-port", port, "context", "VRN-102", "--search", sc.query}, strings.NewReader(""), &buf); err != nil {
				t.Fatalf("context --search failed: %v", err)
			}
			var got object
			if err := json.Unmarshal([]byte(buf.String()), &got); err != nil {
				t.Fatal(err)
			}
			// Approved plan version, work summary, and mail MUST stay intact regardless of search outcome.
			if got["plan"] != baseline["plan"] || got["verdict"] != baseline["verdict"] || got["work"] == nil || got["mail"] == nil {
				t.Fatalf("plan/work/mail altered: %v", got)
			}
			searchObj, ok := got["search"].(map[string]any)
			if !ok {
				t.Fatalf("missing search diagnostics: %v", got)
			}
			if searchObj["status"] != sc.wantStatus || searchObj["available"] != sc.wantAvail {
				t.Fatalf("unexpected search status/avail: %+v", searchObj)
			}
			if sc.wantMode != "" && searchObj["mode"] != sc.wantMode {
				t.Fatalf("got mode %v, want %q", searchObj["mode"], sc.wantMode)
			}
			if sc.wantSubstr != "" && !strings.Contains(buf.String(), sc.wantSubstr) {
				t.Fatalf("missing %q in %s", sc.wantSubstr, buf.String())
			}
			if sc.wantCalls {
				if searchCalls.Load() != beforeCalls+1 {
					t.Fatalf("expected 1 search call, got %d", searchCalls.Load()-beforeCalls)
				}
				sent := lastQuery.Load().(string)
				wantBody := fmt.Sprintf(`{"query":%q}`, strings.TrimSpace(sc.query))
				if sent != wantBody {
					t.Fatalf("unexpected search body %s, want %s", sent, wantBody)
				}
				if strings.Contains(sent, "PRIVATE_MAIL_SHOULD_NEVER_BE_SEARCHED") || strings.Contains(sent, "PUBLIC_MAIL_SHOULD_NEVER_BE_SEARCHED") {
					t.Fatalf("mail body leaked into search request: %s", sent)
				}
			} else if searchCalls.Load() != beforeCalls {
				t.Fatalf("bad query must not call server")
			}
		})
	}

	// Verify inbox position directory was never touched by context --search.
	if entries, err := os.ReadDir(stateDir); err != nil || len(entries) != 0 {
		t.Fatalf("context --search modified inbox state dir: %v %v", entries, err)
	}
}

func firstGitRun(t *testing.T, got object) map[string]any {
	t.Helper()
	gitSection, ok := got["git"].(map[string]any)
	if !ok {
		t.Fatalf("missing git section: %+v", got)
	}
	runs, ok := gitSection["runs"].([]any)
	if !ok || len(runs) != 1 {
		t.Fatalf("expected 1 run in git.runs, got: %+v", gitSection)
	}
	run, ok := runs[0].(map[string]any)
	if !ok {
		t.Fatalf("unexpected run entry: %+v", runs[0])
	}
	return run
}
