package harness

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"unicode/utf8"
)

type Repo struct {
	root  *os.Root
	state string
}

func git(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	b, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w (expected a Git worktree with a commit)", args[0], err)
	}
	return strings.TrimSuffix(string(b), "\n"), nil
}

func Open(dir string) (*Repo, error) {
	top, err := git(dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, err
	}
	g, err := git(top, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(top)
	if err != nil {
		return nil, err
	}
	return &Repo{root: root, state: filepath.Join(g, "sdd-next")}, nil
}

func (r *Repo) Close() error { return r.root.Close() }

func (r *Repo) lock() (func(), error) {
	if err := os.MkdirAll(r.state, 0700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(r.state, "lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, fmt.Errorf("worktree busy: %w", err)
	}
	return func() { f.Close() }, nil
}

func (r *Repo) save(id string, state State) error {
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(r.state, ".receipt-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(append(data, '\n')); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), filepath.Join(r.state, id+".json"))
}

func (r *Repo) receipt(id string) (State, error) {
	var s State
	b, err := os.ReadFile(filepath.Join(r.state, id+".json"))
	if os.IsNotExist(err) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(&s); err != nil {
		return s, err
	}
	if d.Decode(new(any)) != io.EOF || s.Version != 1 || !objectID.MatchString(s.Base) || len(s.Pin) != 64 {
		return s, fmt.Errorf("invalid receipt for %s", id)
	}
	return s, nil
}

type File struct {
	Path string `json:"path"`
	Mode string `json:"mode"`
	SHA  string `json:"sha256,omitempty"`
}

func (r *Repo) file(name string) (File, error) {
	f := File{Path: name}
	info, err := r.regular(name)
	if os.IsNotExist(err) {
		f.Mode = "deleted"
		return f, nil
	}
	if err != nil {
		return f, err
	}
	if !info.Mode().IsRegular() {
		return f, fmt.Errorf("%q: expected a regular file, submodules unsupported", name)
	}
	in, err := r.root.Open(name)
	if err != nil {
		return f, err
	}
	defer in.Close()
	h := sha256.New()
	if _, err = io.Copy(h, in); err != nil {
		return f, err
	}
	f.Mode = "100644"
	if info.Mode()&0111 != 0 {
		f.Mode = "100755"
	}
	f.SHA = fmt.Sprintf("%x", h.Sum(nil))
	return f, nil
}

func (r *Repo) paths(args ...string) ([]string, error) {
	s, err := git(r.root.Name(), args...)
	if err != nil {
		return nil, err
	}
	if s == "" {
		return nil, nil
	}
	if !utf8.ValidString(s) || !strings.HasSuffix(s, "\x00") {
		return nil, fmt.Errorf("expected UTF-8 Git paths")
	}
	return strings.Split(strings.TrimSuffix(s, "\x00"), "\x00"), nil
}

// Compare the complete worktree to the pinned commit, including both sides of renames.
func (r *Repo) snapshot(base string, c contract) (files []File, outside, issues []string, err error) {
	dir := r.root.Name()
	if _, err = git(dir, "merge-base", "--is-ancestor", base, "HEAD"); err != nil {
		return nil, nil, nil, fmt.Errorf("pinned base %s is not an ancestor of HEAD", base)
	}
	diff := []string{"diff", "--no-ext-diff", "--no-textconv", "--no-renames", "--ignore-submodules=none", "--name-only", "-z"}
	changed, err := r.paths(append(diff, base, "--")...)
	if err != nil {
		return nil, nil, nil, err
	}
	others, err := r.paths("ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return nil, nil, nil, err
	}
	unstaged, err := r.paths(append(diff, "--")...)
	if err != nil {
		return nil, nil, nil, err
	}
	staged, err := r.paths(append(diff, "--cached", "HEAD", "--")...)
	if err != nil {
		return nil, nil, nil, err
	}
	dirty := map[string]bool{}
	for _, p := range unstaged {
		dirty[p] = true
	}
	for _, p := range others {
		dirty[p] = true
	}
	for _, p := range staged {
		if dirty[p] {
			issues = append(issues, "index and worktree disagree on "+p)
		}
	}
	all := append(changed, others...)
	slices.Sort(all)
	for _, p := range slices.Compact(all) {
		if _, ok := c.Files[p]; ok {
			continue
		}
		if !slices.ContainsFunc(c.Paths, func(scope string) bool { return contains(scope, p) }) {
			outside = append(outside, p)
			continue
		}
		file, err := r.file(p)
		if err != nil {
			return nil, nil, nil, err
		}
		files = append(files, file)
	}
	return files, outside, issues, nil
}
