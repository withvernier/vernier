package coordination

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bluekeyes/go-gitdiff/gitdiff"
	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"

	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/routes"
	"vernier/internal/gitcheck/gitcmd"
)

func TestLiveDiffWorktreeSnapshot(t *testing.T) {
	repo, base := newLiveDiffTestWorktree(t)
	writeLiveDiffTestFile(t, repo.Path, "committed.txt", "already committed\n")
	runLiveDiffTestGit(t, repo.Path, "add", "committed.txt")
	runLiveDiffTestGit(t, repo.Path, "commit", "-qm", "agent commit")

	writeLiveDiffTestFile(t, repo.Path, "tracked.txt", "edited\n")
	writeLiveDiffTestFile(t, repo.Path, "staged.txt", "index addition\n")
	runLiveDiffTestGit(t, repo.Path, "add", "staged.txt")
	writeLiveDiffTestFile(t, repo.Path, "untracked\tfile.txt", "new text\nno final newline")
	index := strings.TrimSpace(runLiveDiffTestGit(t, repo.Path, "rev-parse", "--path-format=absolute", "--git-path", "index"))
	indexBefore, err := os.ReadFile(index)
	if err != nil {
		t.Fatal(err)
	}
	snapshot := mustCollectLiveDiff(t, repo, base)
	want := map[string]liveDiffFile{
		"committed.txt":       {Path: "committed.txt", Status: "added", Added: 1},
		"staged.txt":          {Path: "staged.txt", Status: "added", Added: 1},
		"tracked.txt":         {Path: "tracked.txt", Status: "modified", Added: 1, Deleted: 1},
		"untracked\tfile.txt": {Path: "untracked\tfile.txt", Status: "untracked", Added: 2},
	}
	if len(*snapshot.Files) != len(want) || snapshot.Truncated {
		t.Fatalf("unexpected snapshot: %+v", snapshot)
	}
	for _, file := range *snapshot.Files {
		if file != want[file.Path] {
			t.Errorf("file summary = %+v, want %+v", file, want[file.Path])
		}
	}
	for _, part := range []string{"+already committed\n", "+index addition\n", "-initial\n+edited\n", "+new text\n+no final newline\n\\ No newline"} {
		if !strings.Contains(*snapshot.Patch, part) {
			t.Errorf("patch missing %q", part)
		}
	}
	parsed, _, err := gitdiff.Parse(strings.NewReader(*snapshot.Patch))
	if err != nil || len(parsed) != len(want) {
		t.Fatalf("returned patch parsed as %d files, error %v", len(parsed), err)
	}

	poll := mustCollectLiveDiff(t, repo, base)
	poll.complete(17, false, snapshot.DiffSHA)
	assertLiveDiffUnchanged(t, poll, snapshot.DiffSHA)
	indexAfter, err := os.ReadFile(index)
	if err != nil || !bytes.Equal(indexBefore, indexAfter) {
		t.Fatalf("live diff changed the linked worktree index, read error %v", err)
	}
	writeLiveDiffTestFile(t, repo.Path, "untracked\tfile.txt", "changed untracked content")
	changed := mustCollectLiveDiff(t, repo, base)
	changed.complete(17, true, snapshot.DiffSHA)
	if changed.DiffSHA == snapshot.DiffSHA || changed.Unchanged || !changed.Running || !strings.Contains(*changed.Patch, "changed untracked content") {
		t.Fatalf("edited worktree returned a stale snapshot: %+v", changed)
	}
}

func assertLiveDiffUnchanged(t *testing.T, res liveDiffResponse, wantSHA string) {
	t.Helper()
	data, err := json.Marshal(res)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Unchanged || res.DiffSHA != wantSHA || res.DispatchID != 17 || res.Running || res.UpdatedAt.IsZero() {
		t.Fatalf("unexpected since_sha response: %s", data)
	}
	if strings.Contains(string(data), `"files"`) || strings.Contains(string(data), `"patch"`) {
		t.Fatalf("since_sha response repeated the diff: %s", data)
	}
}

func TestLiveDiffRedactsPatchAndPaths(t *testing.T) {
	repo, _ := newLiveDiffTestWorktree(t)
	pat := "ghp_" + "9xK2mPqR7vN4wL8sT3bF6hJ1cD5zA0yE2uW4"
	pemPayload := "MIIEowIBAAKCAQEA0Z3VS5JJcds3xfn/ygWyF8PbnGy0AHB7Mhgw5n8s9k2l3m4n"
	pem := "-----BEGIN RSA PRIVATE KEY-----\n" + pemPayload + "\n-----END RSA PRIVATE KEY-----\n"
	writeLiveDiffTestFile(t, repo.Path, "tracked.txt", "token="+pat+"\n"+pem)
	runLiveDiffTestGit(t, repo.Path, "add", "tracked.txt")
	runLiveDiffTestGit(t, repo.Path, "commit", "-qm", "test fixture")
	base := strings.TrimSpace(runLiveDiffTestGit(t, repo.Path, "rev-parse", "HEAD"))
	writeLiveDiffTestFile(t, repo.Path, "tracked.txt", "replacement\n")
	writeLiveDiffTestFile(t, repo.Path, pat, "token="+pat+"\n")
	writeLiveDiffTestFile(t, repo.Path, "key.txt", pem)

	res := mustCollectLiveDiff(t, repo, base)
	data, err := json.Marshal(res)
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{pat, pemPayload} {
		if bytes.Contains(data, []byte(value)) {
			t.Fatal("snapshot contained a raw synthetic secret")
		}
	}
	if !strings.Contains(*res.Patch, "[REDACTED") || !strings.Contains(*res.Patch, "+replacement") {
		t.Fatalf("missing redaction marker or benign edit")
	}
	if files, _, err := gitdiff.Parse(strings.NewReader(*res.Patch)); err != nil || len(files) != 3 {
		t.Fatalf("sanitized patch parsed as %d files, error %v", len(files), err)
	}
}

func TestLiveDiffCapsOutputAndDoesNotFollowUntrackedLinks(t *testing.T) {
	repo, base := newLiveDiffTestWorktree(t)
	outside := filepath.Join(t.TempDir(), "outside.txt")
	writeLiveDiffTestFile(t, filepath.Dir(outside), filepath.Base(outside), "external contents")
	if err := os.Symlink(outside, filepath.Join(repo.Path, "link.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(outside, filepath.Join(repo.Path, "hardlink.txt")); err != nil {
		t.Fatal(err)
	}
	writeLiveDiffTestFile(t, repo.Path, "binary.txt", "binary\x00contents")
	writeLiveDiffTestFile(t, repo.Path, "large.txt", strings.Repeat("x", liveDiffUntrackedSize+1))
	writeLiveDiffTestFile(t, repo.Path, "small.txt", "ordinary untracked file\n")
	writeLiveDiffTestFile(t, repo.Path, "tracked.txt", strings.Repeat("large line\n", liveDiffGitLimit/8))
	res := mustCollectLiveDiff(t, repo, base)
	if !res.Truncated || len(*res.Files) != 1 || (*res.Files)[0].Path != "small.txt" || !strings.Contains(*res.Patch, "+ordinary untracked file") {
		t.Fatalf("expected a bounded snapshot containing only small.txt, got %+v", *res.Files)
	}
}

func TestLiveDiffDisablesGitDrivers(t *testing.T) {
	repo, base := newLiveDiffTestWorktree(t)
	marker := filepath.Join(repo.Path, "driver-ran")
	writeLiveDiffTestFile(t, repo.Path, ".gitattributes", "tracked.txt filter=preview diff=preview\n")
	runLiveDiffTestGit(t, repo.Path, "config", "filter.preview.required", "true")
	runLiveDiffTestGit(t, repo.Path, "config", "filter.preview.clean", fmt.Sprintf("touch %q; cat", marker))
	runLiveDiffTestGit(t, repo.Path, "config", "diff.preview.textconv", fmt.Sprintf("touch %q", marker))
	runLiveDiffTestGit(t, repo.Path, "config", "diff.external", fmt.Sprintf("touch %q", marker))
	writeLiveDiffTestFile(t, repo.Path, "tracked.txt", "new text\n")
	res := mustCollectLiveDiff(t, repo, base)
	if !strings.Contains(*res.Patch, "+new text") {
		t.Fatalf("missing tracked edit in patch")
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("Git driver ran or marker could not be checked: %v", err)
	}
}

func TestLiveDiffRouteAndACL(t *testing.T) {
	const path = "/api/coordinator/dispatches/17/live-diff"
	router := chi.NewRouter()
	api := humachi.New(router, huma.DefaultConfig("test", "1.0.0"))
	registerCoordinatorLiveDiff(api, &Engine{})
	spec := api.OpenAPI().Paths["/api/coordinator/dispatches/{id}/live-diff"]
	if spec == nil || spec.Get == nil || spec.Get.OperationID != "get-coordinator-dispatch-live-diff" {
		t.Fatalf("missing live diff OpenAPI operation")
	}
	req := httptest.NewRequest(http.MethodGet, path+"?since_sha=HEAD", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid since_sha status = %d, want 400", rec.Code)
	}
	reg := routes.DefaultACLRegistry()
	for _, role := range []deskkit.PrincipalRole{deskkit.RoleOperator, deskkit.RoleAgent, deskkit.RoleConnector, deskkit.RoleUnknown} {
		allowed, matched := reg.Authorize(role, http.MethodGet, path)
		if !matched || allowed != (role == deskkit.RoleOperator) {
			t.Errorf("GET live diff role %s: allowed=%v matched=%v", role, allowed, matched)
		}
		if reg.CanAccess(role, http.MethodPost, path) {
			t.Errorf("POST live diff allowed for %s", role)
		}
	}
}

func newLiveDiffTestWorktree(t *testing.T) (gitcmd.Repo, string) {
	t.Helper()
	dir := t.TempDir()
	runLiveDiffTestGit(t, dir, "init", "-q", "-b", "main")
	writeLiveDiffTestFile(t, dir, "tracked.txt", "initial\n")
	runLiveDiffTestGit(t, dir, "add", "tracked.txt")
	runLiveDiffTestGit(t, dir, "commit", "-qm", "base")
	base := strings.TrimSpace(runLiveDiffTestGit(t, dir, "rev-parse", "HEAD"))
	wt := filepath.Join(t.TempDir(), "worktree")
	runLiveDiffTestGit(t, dir, "worktree", "add", "-qb", "coord/test", wt, base)
	return gitcmd.Repo{Path: wt}, base
}

func runLiveDiffTestGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	repo := gitcmd.Repo{Path: dir}
	configured := append([]string{"-c", "user.name=Test", "-c", "user.email=test@example.invalid"}, args...)
	cmd := repo.IsolatedCommand(t.Context(), configured...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return string(out)
}

func writeLiveDiffTestFile(t *testing.T, dir, path, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, path), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func mustCollectLiveDiff(t *testing.T, repo gitcmd.Repo, base string) liveDiffResponse {
	t.Helper()
	res, err := collectLiveDiff(t.Context(), repo, base)
	if err != nil {
		t.Fatal(err)
	}
	if res.Patch == nil || res.Files == nil {
		t.Fatal("full snapshot omitted its patch or file list")
	}
	return res
}
