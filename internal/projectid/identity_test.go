package projectid

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestProjectIDOutsideGit(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	want, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{dir, link, " " + link + " "} {
		if root, ok := Resolve(path); ok || root != want {
			t.Fatalf("outside Git: got %q, %t, want %q, false", root, ok, want)
		}
	}
	if root, ok := Resolve("  "); ok || root != "" {
		t.Fatalf("blank path: %q, %t", root, ok)
	}
	if root, ok := WorktreeRoot(dir); ok || root != "" {
		t.Fatalf("unexpected checkout: %q, %t", root, ok)
	}
}

func initIdentityRepo(t *testing.T) string {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	root := filepath.Join(t.TempDir(), "local-checkout-with-a-very-long-name")
	if out, err := exec.Command("git", "init", "--template=", root).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}
	return root
}

func TestCanonicalRepoFullName(t *testing.T) {
	root := initIdentityRepo(t)
	subdir := filepath.Join(root, "subdir")
	if err := os.Mkdir(subdir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, origin, fullName, host string
	}{
		{"scp", "git@Code.Example:Team/Sub/App.git", "Team/Sub/App", "code.example"},
		{"ssh alias", "work-alias:Team/Sub/App.git", "Team/Sub/App", "work-alias"},
		{"ssh port", "ssh://git@work-alias:2222/Team/Sub/App.git/", "Team/Sub/App", "work-alias"},
		{"https", "https://alice:secret%40key@code.example/Team/Sub/App.git?key=private#fragment", "Team/Sub/App", "code.example"},
		{"bitbucket https", "https://alice:secret@bb.example:8443/scm/PLAT/orders.git", "PLAT/orders", "bb.example"},
		{"bitbucket ssh", "ssh://git@bb.example:7999/PLAT/orders.git", "PLAT/orders", "bb.example"},
		{"no suffix", "https://code.example/dept/team/group/long-repository-name", "dept/team/group/long-repository-name", "code.example"},
		{"scm namespace", "git@work:scm/orders.git", "scm/orders", "work"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := exec.Command("git", "-C", root, "config", "remote.origin.url", tc.origin).Run(); err != nil {
				t.Fatal(err)
			}
			if got := CanonicalRepoFullName(subdir); got != tc.fullName {
				t.Fatalf("full name = %q, want %q", got, tc.fullName)
			}
			rec := IdentifyRepo(subdir)
			if rec.RepoHost != tc.host || rec.RepoName != filepath.Base(tc.fullName) ||
				rec.Repo != CleanPath(root) || rec.RepoHash != Hash(rec.Repo) {
				t.Fatalf("wrong repository identity: %+v", rec)
			}
		})
	}
}

func TestCanonicalRepoFullNameUsesFetchURL(t *testing.T) {
	root := initIdentityRepo(t)
	for _, origin := range []string{"git@work:team/app.git", "https://mirror.example/other/copy.git"} {
		if err := exec.Command("git", "-C", root, "config", "--add", "remote.origin.url", origin).Run(); err != nil {
			t.Fatal(err)
		}
	}
	rec := IdentifyRepo(root)
	if rec.RepoFullName != "team/app" || rec.RepoHost != "work" {
		t.Fatalf("expected the first fetch URL to identify the repository, got %+v", rec)
	}
}

func TestCanonicalRepoFullNameFallback(t *testing.T) {
	root := initIdentityRepo(t)
	for _, dir := range []string{root, t.TempDir()} {
		if got := CanonicalRepoFullName(dir); got != filepath.Base(dir) {
			t.Fatalf("full name without origin = %q, want %q", got, filepath.Base(dir))
		}
	}
	if got := IdentifyRepo("  "); got != (RepoRecord{}) {
		t.Fatalf("blank directory has identity: %+v", got)
	}
	for _, origin := range []string{
		"/local/clone.git", "file:///local/clone.git", "../local.git", "https://alice:secret@host",
		"https://host/team/../repo.git", "https://host/team/%0d%0aHeader.git", "user:secret@alias:team/app.git",
		"ssh://host:invalid/group/app.git", "ext::command", "https://host/team/.git",
	} {
		if err := exec.Command("git", "-C", root, "config", "remote.origin.url", origin).Run(); err != nil {
			t.Fatal(err)
		}
		rec := IdentifyRepo(root)
		if rec.RepoFullName != filepath.Base(root) || rec.RepoName != rec.RepoFullName || rec.RepoHost != "" {
			t.Fatalf("unusable origin should fall back to the full root name: %+v", rec)
		}
	}
}

func TestProjectIDPortContract(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("VRN_RUNTIME_PORTS_DIR", "")
	if got := PortsDir(); got != filepath.Join(home, ".vernier", "runtime", "ports") {
		t.Fatalf("default ports: %q", got)
	}
	t.Setenv("VRN_RUNTIME_PORTS_DIR", " /tmp/ports ")
	if got := PortsDir(); got != "/tmp/ports" {
		t.Fatalf("ports override: %q", got)
	}
	if Hash(" ") != "" || Hash(" abc ") != "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" {
		t.Fatal("repository digest changed")
	}
	got, err := json.Marshal(PortRecord{Repo: "/repo", RepoHash: "abc", Port: 9456, PID: 42})
	if err != nil || string(got) != `{"repo":"/repo","repo_hash":"abc","port":9456,"pid":42}` || HeaderRepoHash != "X-VRN-Repo-Hash" {
		t.Fatalf("invalid record %s: %v", got, err)
	}
}
