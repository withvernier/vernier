package gitcheck

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCheckPinnedFile(t *testing.T) {
	r, _, git := mergeFixture(t)
	ctx := t.Context()
	file := "spec.md"
	body := " \nтребование\n"
	if err := os.WriteFile(filepath.Join(r.Path, file), []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(file, filepath.Join(r.Path, "link")); err != nil {
		t.Fatal(err)
	}
	git("add", "--", file, "link")
	git("commit", "-m", "test: snapshot")
	sha := git("rev-parse", "HEAD")
	if err := r.checkPinnedFile(ctx, sha, file, body); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct{ path, body string }{
		{"link", file}, {"missing", ""}, {"../spec.md", body}, {"*.md", body}, {file, body + "\n"}, {file, "\n" + body[1:]},
	} {
		if err := r.checkPinnedFile(ctx, sha, test.path, test.body); err == nil {
			t.Errorf("accepted %q %q", test.path, test.body)
		}
	}
	git("replace", sha, git("rev-parse", "HEAD^"))
	if err := r.checkPinnedFile(ctx, sha, file, body); err != nil {
		t.Fatal("Git replace changed pinned file", err)
	}
}
