package main

import (
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"vernier/internal/viking"
)

type repository string

func (dir repository) git(args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = string(dir)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + string(dir), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_AUTHOR_NAME=Lab", "GIT_COMMITTER_NAME=Lab", "GIT_AUTHOR_EMAIL=lab@example.invalid", "GIT_COMMITTER_EMAIL=lab@example.invalid", "GIT_AUTHOR_DATE=2026-01-01T00:00:00Z", "GIT_COMMITTER_DATE=2026-01-01T00:00:00Z"}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", args[0], err, out)
	}
	return string(out), nil
}

func (dir repository) commit(files map[string]string) (string, error) {
	paths := slices.Sorted(maps.Keys(files))
	for _, p := range paths {
		file := filepath.Join(string(dir), p)
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			return "", err
		}
		if err := os.WriteFile(file, []byte(files[p]+"\n"), 0600); err != nil {
			return "", err
		}
	}
	if _, err := dir.git(append([]string{"add", "--"}, paths...)...); err != nil {
		return "", err
	}
	if _, err := dir.git("commit", "-qm", "fixture"); err != nil {
		return "", err
	}
	sha, err := dir.git("rev-parse", "HEAD")
	return strings.TrimSpace(sha), err
}

type event struct {
	seq  int
	refs map[string]string
}
type catalog struct {
	repos   map[string]repository
	current event
	grants  map[string]map[string]bool
}

func seed(root string) (*catalog, error) {
	c := &catalog{repos: map[string]repository{}, grants: map[string]map[string]bool{}, current: event{1, map[string]string{}}}
	for _, id := range []string{"shared", "north"} {
		dir := repository(filepath.Join(root, id))
		if err := os.Mkdir(string(dir), 0700); err != nil {
			return nil, err
		}
		if _, err := dir.git("init", "-q", "-b", "main", "--object-format=sha1"); err != nil {
			return nil, err
		}
		files := map[string]string{}
		for key, body := range originals {
			if name, ok := strings.CutPrefix(key, id+"/"); ok {
				files[name] = body
			}
		}
		sha, err := dir.commit(files)
		if err != nil {
			return nil, err
		}
		c.repos[id] = dir
		c.current.refs[id] = sha
	}
	for _, project := range []string{"north", "south"} {
		g := map[string]bool{"shared/" + project + ".md": true}
		for _, name := range strings.Fields("ADR-01 export clock prices retry language stock images returns") {
			g["shared/"+name+".md"] = true
		}
		c.grants[project] = g
	}
	for _, name := range strings.Fields("ADR-01 login batch search cancel receipt units draft id pickup") {
		c.grants["north"]["north/"+name+".md"] = true
	}
	return c, nil
}

// Grants are independent of publication events and apply to pinned reads too.
func (c *catalog) read(project, path string, e event) (viking.Document, error) {
	if !c.grants[project][path] {
		return viking.Document{}, fmt.Errorf("section unavailable")
	}
	repo, file, _ := strings.Cut(path, "/")
	sha := e.refs[repo]
	body, err := c.repos[repo].git("show", sha+":"+file)
	if err != nil {
		return viking.Document{}, err
	}
	heading, _, _ := strings.Cut(body, "\n")
	return viking.Document{Path: path, URI: path, Title: strings.TrimPrefix(heading, "# "), Body: body, Version: sha}, nil
}

func (c *catalog) publish(e event) {
	if e.seq > c.current.seq {
		c.current = event{e.seq, maps.Clone(e.refs)}
	}
}

func (c *catalog) rebuild(project string) ([]viking.Document, error) {
	var docs []viking.Document
	for _, path := range slices.Sorted(maps.Keys(c.grants[project])) {
		doc, err := c.read(project, path, c.current)
		if err != nil {
			return nil, err
		}
		docs = append(docs, doc)
	}
	return docs, nil
}
