package gitcheck

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"vernier/internal/runtimeconfig"
)

func runTestGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", append([]string{
		"-C", dir,
		"-c", "core.hooksPath=/dev/null",
		"-c", "commit.gpgSign=false",
		"-c", "user.name=Test User",
		"-c", "user.email=test@example.invalid",
	}, args...)...)
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + os.Getenv("HOME"),
		"LC_ALL=C",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s failed: %v\n%s", args, dir, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func writeTestFile(t *testing.T, dir, rel, content string) {
	t.Helper()
	full := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(full), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func setupBareAndLocalRepo(t *testing.T, defaultBranch string) (bareDir string, repo Repository) {
	t.Helper()
	bareDir = filepath.Join(t.TempDir(), "origin.git")
	if err := os.MkdirAll(bareDir, 0700); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, bareDir, "init", "--bare", "--template=", "-b", defaultBranch)

	localDir := filepath.Join(t.TempDir(), "local")
	if err := os.MkdirAll(localDir, 0700); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, localDir, "init", "--template=", "-b", defaultBranch)
	runTestGit(t, localDir, "remote", "add", "origin", bareDir)
	writeTestFile(t, localDir, "README.md", "initial\n")
	runTestGit(t, localDir, "add", "README.md")
	runTestGit(t, localDir, "commit", "-m", "initial commit")
	runTestGit(t, localDir, "push", "-u", "origin", defaultBranch)

	return bareDir, Repository{Key: "repo-1", Path: localDir, Branch: defaultBranch}
}

type prRemoteCase struct {
	name         string
	rawURL       string
	wantProvider PRProvider
	wantHost     string
	wantProject  string
	wantRepo     string
	wantSubstr   []string
}

var prRemoteCases = []prRemoteCase{
	{
		name: "gitlab ssh nested subgroup", rawURL: "git@gitlab.example.invalid:platform/orders/adapter.git",
		wantProvider: PRProviderGitLab, wantHost: "gitlab.example.invalid", wantProject: "platform/orders", wantRepo: "adapter",
		wantSubstr: []string{
			"https://gitlab.example.invalid/platform/orders/adapter/-/merge_requests/new?",
			"merge_request[source_branch]=feat%2Ford-168",
			"merge_request[target_branch]=develop",
			"merge_request[title]=ORD-168",
		},
	},
	{
		name: "gitlab https", rawURL: "https://gitlab.com/acme/service.git",
		wantProvider: PRProviderGitLab, wantHost: "gitlab.com", wantProject: "acme", wantRepo: "service",
		wantSubstr: []string{"https://gitlab.com/acme/service/-/merge_requests/new?", "merge_request[description]="},
	},
	{
		name: "bitbucket ssh port 7999", rawURL: "ssh://git@bitbucket.example.invalid:7999/PLAT/orders-adapter.git",
		wantProvider: PRProviderBitbucket, wantHost: "bitbucket.example.invalid", wantProject: "PLAT", wantRepo: "orders-adapter",
		wantSubstr: []string{
			"https://bitbucket.example.invalid/projects/PLAT/repos/orders-adapter/pull-requests?create",
			"sourceBranch=refs/heads/feat/ord-168",
			"targetBranch=refs/heads/develop",
		},
	},
	{
		name: "bitbucket https scm strips credentials", rawURL: "https://alice:topsecret@git.example.invalid/scm/PLAT/orders-adapter.git",
		wantProvider: PRProviderBitbucket, wantHost: "git.example.invalid", wantProject: "PLAT", wantRepo: "orders-adapter",
		wantSubstr: []string{"https://git.example.invalid/projects/PLAT/repos/orders-adapter/pull-requests?create"},
	},
	{
		name: "github ssh", rawURL: "git@github.com:octocat/hello-world.git",
		wantProvider: PRProviderGitHub, wantHost: "github.com", wantProject: "octocat", wantRepo: "hello-world",
		wantSubstr: []string{"https://github.com/octocat/hello-world/compare/develop...feat/ord-168?expand=1", "title=ORD-168", "body="},
	},
	{
		name: "github https", rawURL: "https://github.com/octocat/hello-world.git",
		wantProvider: PRProviderGitHub, wantHost: "github.com", wantProject: "octocat", wantRepo: "hello-world",
		wantSubstr: []string{"https://github.com/octocat/hello-world/compare/develop...feat/ord-168?expand=1"},
	},
	{name: "unknown host", rawURL: "https://code.example.org/team/repo.git", wantProvider: PRProviderUnknown, wantHost: "code.example.org"},
	{name: "local bare path", rawURL: "/tmp/bare-origin.git", wantProvider: PRProviderUnknown},
}

func TestPRPublishDetectRemoteAndBuildURL(t *testing.T) {
	t.Parallel()

	for _, tc := range prRemoteCases {
		t.Run(tc.name, func(t *testing.T) {
			info := ParsePRRemoteURL("origin", tc.rawURL)
			if info.Provider != tc.wantProvider {
				t.Fatalf("provider=%q, want %q (info=%+v)", info.Provider, tc.wantProvider, info)
			}
			if info.Host != tc.wantHost || info.Project != tc.wantProject || info.Repo != tc.wantRepo {
				t.Fatalf("parsed mismatch: got host=%q proj=%q repo=%q", info.Host, info.Project, info.Repo)
			}
			if strings.Contains(info.RemoteURL, "topsecret") {
				t.Fatalf("credentials leaked into RemoteURL: %q", info.RemoteURL)
			}
			prURL := BuildCreatePRURL(info, "feat/ord-168", "develop", "ORD-168: add cache", "Summary body")
			if tc.wantProvider == PRProviderUnknown {
				if prURL != "" {
					t.Fatalf("expected empty PR URL for unknown provider, got %q", prURL)
				}
				return
			}
			parsed, err := url.Parse(prURL)
			if err != nil || parsed.Scheme != "https" {
				t.Fatalf("invalid PR URL %q: err=%v", prURL, err)
			}
			for _, sub := range tc.wantSubstr {
				if !strings.Contains(prURL, sub) {
					t.Fatalf("PR URL %q missing %q", prURL, sub)
				}
			}
		})
	}

	dir := t.TempDir()
	runTestGit(t, dir, "init", "--template=", "-b", "main")
	runTestGit(t, dir, "remote", "add", "origin", "git@gitlab.example.invalid:team/app.git")
	info, err := DetectPRRemote(t.Context(), Repository{Key: "r", Path: dir, Branch: "main"}, "")
	if err != nil || info.Provider != PRProviderGitLab || info.RepoPath != "team/app" {
		t.Fatalf("DetectPRRemote failed: info=%+v err=%v", info, err)
	}
}

func TestPRPublishPushBranchAndProtectedGuard(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	bareDir, repo := setupBareAndLocalRepo(t, "develop")

	// Protected branches must always be rejected, even in branch mode.
	for _, protected := range []string{"main", "master", "develop"} {
		if protected != "develop" {
			runTestGit(t, repo.Path, "branch", protected)
		}
		if _, err := PushBranch(ctx, repo, "origin", protected, PushBranchOptions{Mode: "branch"}); err == nil {
			t.Fatalf("expected protected branch %q push to be refused", protected)
		}
	}

	// Non-protected target branch is refused unless mode == "branch" and not TargetBranch.
	runTestGit(t, repo.Path, "switch", "-c", "release/1.0")
	writeTestFile(t, repo.Path, "rel.txt", "rel\n")
	runTestGit(t, repo.Path, "add", "rel.txt")
	runTestGit(t, repo.Path, "commit", "-m", "release prep")
	relRepo := Repository{Key: repo.Key, Path: repo.Path, Branch: "release/1.0"}
	if _, err := PushBranch(ctx, relRepo, "origin", "release/1.0", PushBranchOptions{Mode: "task"}); err == nil {
		t.Fatal("expected pushing repo.Branch without branch mode to fail")
	}
	if _, err := PushBranch(ctx, relRepo, "origin", "release/1.0", PushBranchOptions{Mode: "branch", TargetBranch: "release/1.0"}); err == nil {
		t.Fatal("expected pushing source == target to fail")
	}
	if sha, err := PushBranch(ctx, relRepo, "origin", "release/1.0", PushBranchOptions{Mode: "branch", TargetBranch: "develop"}); err != nil || sha == "" {
		t.Fatalf("expected non-protected branch push in branch mode to succeed: sha=%q err=%v", sha, err)
	}

	// Push a feature branch to real local bare remote.
	runTestGit(t, repo.Path, "switch", "develop")
	runTestGit(t, repo.Path, "switch", "-c", "feat/ord-168-cache")
	writeTestFile(t, repo.Path, "cache.go", "package cache\n")
	runTestGit(t, repo.Path, "add", "cache.go")
	runTestGit(t, repo.Path, "commit", "-m", "ORD-168: add cache key")
	expectedSHA := runTestGit(t, repo.Path, "rev-parse", "HEAD")

	pushedSHA, err := PushBranch(ctx, repo, "origin", "feat/ord-168-cache", PushBranchOptions{TargetBranch: "develop"})
	if err != nil {
		t.Fatalf("PushBranch failed: %v", err)
	}
	if pushedSHA != expectedSHA {
		t.Fatalf("pushedSHA=%s, want %s", pushedSHA, expectedSHA)
	}
	remoteSHA := runTestGit(t, bareDir, "rev-parse", "refs/heads/feat/ord-168-cache")
	if remoteSHA != expectedSHA {
		t.Fatalf("bare remote ref=%s, want %s", remoteSHA, expectedSHA)
	}

	// Amend local commit to diverge from remote: non-force push MUST fail!
	writeTestFile(t, repo.Path, "cache.go", "package cache\n// amended\n")
	runTestGit(t, repo.Path, "add", "cache.go")
	runTestGit(t, repo.Path, "commit", "--amend", "-m", "ORD-168: amended")
	if _, err := PushBranch(ctx, repo, "origin", "feat/ord-168-cache", PushBranchOptions{TargetBranch: "develop"}); err == nil {
		t.Fatal("expected non-force push of diverged branch to fail")
	}
}

func TestPRPublishFetchAndCheckRemoteMerged(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	bareDir, repo := setupBareAndLocalRepo(t, "develop")

	// Clone a second working copy acting as the remote server merging PRs into develop.
	serverDir := filepath.Join(t.TempDir(), "server")
	runTestGit(t, filepath.Dir(serverDir), "clone", bareDir, serverDir)

	// 1. Ancestry merge (regular merge commit).
	runTestGit(t, repo.Path, "switch", "-c", "feat/merge-ancestry")
	writeTestFile(t, repo.Path, "a.txt", "alpha\n")
	runTestGit(t, repo.Path, "add", "a.txt")
	runTestGit(t, repo.Path, "commit", "-m", "add alpha")
	shaA, err := PushBranch(ctx, repo, "origin", "feat/merge-ancestry", PushBranchOptions{TargetBranch: "develop"})
	if err != nil {
		t.Fatalf("push feat/merge-ancestry: %v", err)
	}

	if err := FetchOrigin(ctx, repo, "origin"); err != nil {
		t.Fatalf("FetchOrigin before merge: %v", err)
	}
	st, err := CheckRemoteMerged(ctx, repo, "origin", "develop", shaA)
	if err != nil || st.Merged {
		t.Fatalf("expected unmerged before remote merge, got %+v err=%v", st, err)
	}

	runTestGit(t, serverDir, "fetch", "origin")
	runTestGit(t, serverDir, "checkout", "develop")
	runTestGit(t, serverDir, "merge", "--no-ff", "origin/feat/merge-ancestry", "-m", "Merge feat/merge-ancestry")
	runTestGit(t, serverDir, "push", "origin", "develop")

	if err := FetchOrigin(ctx, repo, "origin"); err != nil {
		t.Fatalf("FetchOrigin after merge: %v", err)
	}
	st, err = CheckRemoteMerged(ctx, repo, "origin", "develop", shaA)
	if err != nil || !st.Merged || st.Method != "ancestor" {
		t.Fatalf("expected merged via ancestor, got %+v err=%v", st, err)
	}

	// 2. Cherry-pick / rebase merge (different SHA, same patch-id).
	runTestGit(t, repo.Path, "switch", "develop")
	runTestGit(t, repo.Path, "switch", "-c", "feat/cherry-merge")
	writeTestFile(t, repo.Path, "b.txt", "beta\n")
	runTestGit(t, repo.Path, "add", "b.txt")
	runTestGit(t, repo.Path, "commit", "-m", "add beta")
	shaB, err := PushBranch(ctx, repo, "origin", "feat/cherry-merge", PushBranchOptions{TargetBranch: "develop"})
	if err != nil {
		t.Fatalf("push feat/cherry-merge: %v", err)
	}
	runTestGit(t, serverDir, "fetch", "origin")
	runTestGit(t, serverDir, "cherry-pick", "origin/feat/cherry-merge")
	runTestGit(t, serverDir, "push", "origin", "develop")

	if err := FetchOrigin(ctx, repo, "origin"); err != nil {
		t.Fatalf("FetchOrigin after cherry-pick: %v", err)
	}
	st, err = CheckRemoteMerged(ctx, repo, "origin", "develop", shaB)
	if err != nil || !st.Merged || (st.Method != "cherry" && st.Method != "patch_id") {
		t.Fatalf("expected merged via cherry/patch_id, got %+v err=%v", st, err)
	}

	// 3. Squash merge of two commits.
	runTestGit(t, repo.Path, "switch", "develop")
	runTestGit(t, repo.Path, "pull", "--ff-only", "origin", "develop")
	runTestGit(t, repo.Path, "switch", "-c", "feat/squash-merge")
	writeTestFile(t, repo.Path, "c1.txt", "c1\n")
	runTestGit(t, repo.Path, "add", "c1.txt")
	runTestGit(t, repo.Path, "commit", "-m", "step 1")
	writeTestFile(t, repo.Path, "c2.txt", "c2\n")
	runTestGit(t, repo.Path, "add", "c2.txt")
	runTestGit(t, repo.Path, "commit", "-m", "step 2")
	shaC, err := PushBranch(ctx, repo, "origin", "feat/squash-merge", PushBranchOptions{TargetBranch: "develop"})
	if err != nil {
		t.Fatalf("push feat/squash-merge: %v", err)
	}
	runTestGit(t, serverDir, "fetch", "origin")
	runTestGit(t, serverDir, "merge", "--squash", "origin/feat/squash-merge")
	runTestGit(t, serverDir, "commit", "-m", "squashed feature")
	runTestGit(t, serverDir, "push", "origin", "develop")

	if err := FetchOrigin(ctx, repo, "origin"); err != nil {
		t.Fatalf("FetchOrigin after squash: %v", err)
	}
	st, err = CheckRemoteMerged(ctx, repo, "origin", "develop", shaC)
	if err != nil || !st.Merged || st.Method != "patch_id" {
		t.Fatalf("expected merged via patch_id (squash), got %+v err=%v", st, err)
	}
}

func TestPRPublishBuildPreviewDataAndSanitization(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, repo := setupBareAndLocalRepo(t, "develop")
	runTestGit(t, repo.Path, "remote", "set-url", "origin", "git@gitlab.example.invalid:platform/orders-adapter.git")

	runTestGit(t, repo.Path, "switch", "-c", "feat/ord-168-cache-key")
	writeTestFile(t, repo.Path, "cache.go", "package cache\nfunc Key() string { return \"k\" }\n")
	runTestGit(t, repo.Path, "add", "cache.go")
	runTestGit(t, repo.Path, "commit", "-m", "CTX: VRN-441: add cache key isolation")

	writeTestFile(t, repo.Path, "cache_test.go", "package cache\n")
	runTestGit(t, repo.Path, "add", "cache_test.go")
	runTestGit(t, repo.Path, "commit", "-m", "test: cover cache key")

	checks := []PRPreviewCheck{
		{Name: "go test -race ./cache", Passed: true},
		{Name: "Vernier internal check", Passed: true},
	}
	preview, err := BuildPRPreviewData(ctx, repo, "origin", "feat/ord-168-cache-key", "develop", checks)
	if err != nil {
		t.Fatalf("BuildPRPreviewData failed: %v", err)
	}
	if preview.Remote.Provider != PRProviderGitLab {
		t.Fatalf("provider=%q, want gitlab", preview.Remote.Provider)
	}
	if preview.Ahead != 2 || preview.Behind != 0 {
		t.Fatalf("ahead=%d behind=%d, want 2/0", preview.Ahead, preview.Behind)
	}
	if !strings.HasPrefix(preview.Title, "ORD-168:") {
		t.Fatalf("expected ORD-168 prefix in title, got %q", preview.Title)
	}
	if !slices.Equal(preview.Files, []string{"cache.go", "cache_test.go"}) {
		t.Fatalf("unexpected files: %v", preview.Files)
	}
	if len(preview.Commits) != 2 {
		t.Fatalf("expected 2 commits, got %d", len(preview.Commits))
	}
	if len(preview.Checks) != 1 || preview.Checks[0].Name != "go test -race ./cache" {
		t.Fatalf("expected sanitized checks, got %+v", preview.Checks)
	}

	// Ensure zero internal tool/agent markers leak into title, commits, or description.
	combined := strings.ToLower(preview.Title + "\n" + preview.Description)
	for _, forbidden := range []string{"ctx:", "vrn-", "vernier", "generated with"} {
		if strings.Contains(combined, forbidden) {
			t.Fatalf("forbidden marker %q leaked into PR package:\nTITLE: %s\nDESC:\n%s", forbidden, preview.Title, preview.Description)
		}
	}
	for _, required := range []string{"## Summary", "## Changes", "## Verification", "cache.go", "- [x] go test -race ./cache"} {
		if !strings.Contains(preview.Description, required) {
			t.Fatalf("expected %q in PR description:\n%s", required, preview.Description)
		}
	}
	if !strings.HasPrefix(preview.CreatePRURL, "https://gitlab.example.invalid/platform/orders-adapter/-/merge_requests/new?") {
		t.Fatalf("unexpected CreatePRURL: %q", preview.CreatePRURL)
	}

	// Direct SanitizePRText test for multi-line noise removal.
	cleaned := SanitizePRText("CTX: [VRN-441] ORD-168: fix bug\nGenerated with Vernier\nCo-Authored-By: Claude <bot@example.com>\nClean detail line")
	if cleaned != "ORD-168: fix bug\nClean detail line" {
		t.Fatalf("unexpected SanitizePRText output: %q", cleaned)
	}
}

func setPRRuntimeConfig(t *testing.T, data string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	dir := filepath.Join(home, ".vernier")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "runtime.yaml"), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestPRRuntimeProfileAlignsPublishAndReview(t *testing.T) {
	setPRRuntimeConfig(t, `integrations:
  pr_timeout: 7s
  pr_hosts:
    code.example.invalid:8443:
      provider: github
      api_base: https://code.example.invalid:8443/enterprise/api/v3
`)
	const remoteURL = "https://code.example.invalid:8443/team/repo.git"
	dir := t.TempDir()
	runTestGit(t, dir, "init", "--template=", "-b", "main")
	runTestGit(t, dir, "remote", "add", "origin", remoteURL)
	publish, err := DetectPRRemote(t.Context(), Repository{Path: dir}, "origin")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := runtimeconfig.Load()
	if err != nil {
		t.Fatal(err)
	}
	review, err := ParsePRRemoteWithProfile(remoteURL, "gitlab", cfg.Integrations)
	if err != nil {
		t.Fatal(err)
	}
	if publish.Provider != PRProviderGitHub || review.Provider != publish.Provider || review.Host != publish.Host ||
		review.ProjectPath != publish.RepoPath || review.APIBaseURL != "https://code.example.invalid:8443/enterprise/api/v3" {
		t.Fatalf("publication %+v and review %+v did not use the same host profile", publish, review)
	}
	if link := BuildCreatePRURL(publish, "feature", "main", "", ""); !strings.Contains(link, "/team/repo/compare/main...feature") {
		t.Fatalf("expected GitHub publication URL, got %q", link)
	}
	client, err := NewPRProviderClient(review, "test-pat", PRProviderClientConfig{Timeout: cfg.Integrations.PRTimeout})
	if err != nil {
		t.Fatal(err)
	}
	if client.HTTPClient().Timeout != 7*time.Second {
		t.Fatalf("unexpected configured PR timeout: %s", client.HTTPClient().Timeout)
	}
	client.HTTPClient().Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		const want = "https://code.example.invalid:8443/enterprise/api/v3/repos/team/repo/pulls"
		if r.Method != http.MethodPost || r.URL.String() != want || r.Header.Get("Authorization") != "Bearer test-pat" {
			t.Fatalf("unexpected API destination or authorization (method %s, path %s)", r.Method, r.URL)
		}
		return &http.Response{StatusCode: http.StatusCreated, Body: io.NopCloser(strings.NewReader(`{"number":12,"state":"open"}`))}, nil
	})
	pr, err := client.CreatePR(t.Context(), CreatePRRequest{SourceBranch: "feature", TargetBranch: "main", Title: "test"})
	if err != nil || pr.Number != 12 {
		t.Fatalf("unexpected PR response %+v, error %v", pr, err)
	}
}

func TestFetchOriginUsesRuntimeRemoteTimeout(t *testing.T) {
	setPRRuntimeConfig(t, "integrations:\n  git_remote_timeout: 1s\n")
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\nexec /bin/sleep 6\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	start := time.Now()
	err := FetchOrigin(t.Context(), Repository{Path: t.TempDir()}, "origin")
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 4*time.Second {
		t.Fatalf("expected the configured remote deadline, got %v after %v", err, time.Since(start))
	}
}
