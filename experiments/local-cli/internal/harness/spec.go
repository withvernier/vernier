package harness

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"
)

const changes = "openspec/changes"

var slug = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,95}$`)

type Proposal struct {
	ID           string   `yaml:"-" json:"id"`
	Paths        []string `yaml:"owned_paths" json:"owned_paths"`
	Dependencies []string `yaml:"depends_on,omitempty" json:"depends_on,omitempty"`
	Goal         string   `yaml:"-" json:"goal"`
}

type Scenario struct {
	ID      string   `json:"id"`
	Title   string   `json:"title"`
	Command []string `json:"argv"`
}

type contract struct {
	Proposal
	Scenarios []Scenario
	Files     map[string]string
	Problems  []string
}

func digest(value any) string {
	b, err := json.Marshal(value)
	if err != nil {
		panic(err)
	} // Only JSON values built by the harness are hashed.
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

func validID(id string) error {
	if !slug.MatchString(id) || id == "archive" {
		return fmt.Errorf("invalid change ID %q", id)
	}
	return nil
}

func contains(parent, child string) bool {
	return parent == child || strings.HasPrefix(child, parent+"/")
}

func (p *Proposal) validate() error {
	if err := validID(p.ID); err != nil {
		return err
	}
	if len(p.Paths) == 0 {
		return fmt.Errorf("%s: owned_paths is empty", p.ID)
	}
	for i, raw := range p.Paths {
		s := strings.TrimSuffix(raw, "/**")
		if !fs.ValidPath(s) || s == "." || strings.TrimSpace(s) != s || strings.ContainsAny(s, "\\*?[]") ||
			strings.IndexFunc(s, unicode.IsControl) >= 0 || contains(".git", strings.ToLower(s)) || contains(".worktrees", s) ||
			contains(s, changes) || contains(changes, s) {
			return fmt.Errorf("%s: unsupported owned path %q, use a relative file or directory", p.ID, raw)
		}
		p.Paths[i] = s
	}
	for _, dep := range p.Dependencies {
		if err := validID(dep); err != nil {
			return err
		}
	}
	slices.Sort(p.Paths)
	slices.Sort(p.Dependencies)
	return nil
}

func decodeYAML(raw string, v any) error {
	d := yaml.NewDecoder(strings.NewReader(raw))
	d.KnownFields(true)
	if err := d.Decode(v); err != nil {
		return err
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return fmt.Errorf("expected a single YAML document")
	}
	return nil
}

func parseProposal(id, raw string) (Proposal, error) {
	p := Proposal{ID: id}
	header, body, ok := strings.Cut(strings.TrimPrefix(raw, "---\n"), "\n---\n")
	if !ok || !strings.HasPrefix(raw, "---\n") {
		return p, fmt.Errorf("%s: missing proposal front matter", id)
	}
	if err := decodeYAML(header, &p); err != nil {
		return p, fmt.Errorf("%s/proposal.md: %w", id, err)
	}
	for line := range strings.SplitSeq(body, "\n") {
		s := strings.TrimSpace(line)
		if s != "" && !strings.HasPrefix(s, "#") {
			p.Goal = s
			break
		}
	}
	return p, p.validate()
}

func (r *Repo) regular(name string) (fs.FileInfo, error) {
	for dir := name; dir != "."; dir = path.Dir(dir) {
		info, err := r.root.Lstat(dir)
		if err != nil {
			return nil, err
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return nil, fmt.Errorf("symbolic link %q is unsupported", dir)
		}
	}
	return r.root.Stat(name)
}

func (r *Repo) read(name string) (string, error) {
	info, err := r.regular(name)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Size() > 1024*1024 {
		return "", fmt.Errorf("%s: expected regular file up to 1 MiB", name)
	}
	b, err := r.root.ReadFile(name)
	if err != nil {
		return "", err
	}
	s := strings.TrimPrefix(strings.ReplaceAll(string(b), "\r\n", "\n"), "\uFEFF")
	if !utf8.ValidString(s) || strings.TrimSpace(s) == "" || strings.ContainsRune(s, 0) {
		return "", fmt.Errorf("%s: expected nonempty UTF-8", name)
	}
	return s, nil
}

func (r *Repo) list(dir string) ([]fs.DirEntry, error) {
	if _, err := r.regular(dir); err != nil {
		return nil, err
	}
	return fs.ReadDir(r.root.FS(), dir)
}

func scenarios(capability, raw string) ([]Scenario, error) {
	var result []Scenario
	var fence string
	for line := range strings.SplitSeq(raw, "\n") {
		s := strings.TrimSpace(line)
		if fence != "" {
			if strings.HasPrefix(s, fence) && strings.Trim(s, fence[:1]) == "" {
				fence = ""
			}
			continue
		}
		if strings.HasPrefix(s, "```") || strings.HasPrefix(s, "~~~") {
			fence = s[:len(s)-len(strings.TrimLeft(s, s[:1]))]
			continue
		}
		if title, ok := strings.CutPrefix(s, "#### Scenario:"); ok {
			title = strings.TrimSpace(title)
			if title == "" {
				return nil, fmt.Errorf("%s: blank scenario", capability)
			}
			result = append(result, Scenario{ID: fmt.Sprintf("%s/%d", capability, len(result)+1), Title: title})
		}
	}
	if fence != "" || len(result) == 0 {
		return nil, fmt.Errorf("%s: check code fences and #### Scenario: headings", capability)
	}
	return result, nil
}

func (r *Repo) load(id string) (contract, error) {
	c := contract{Files: map[string]string{}}
	if err := validID(id); err != nil {
		return c, err
	}
	dir := changes + "/" + id + "/"
	files := []string{"proposal.md", "design.md", "tasks.md"}
	entries, err := r.list(dir + "specs")
	if err != nil {
		return c, err
	}
	for _, e := range entries {
		if !e.IsDir() || !slug.MatchString(e.Name()) {
			return c, fmt.Errorf("invalid capability %q", e.Name())
		}
		files = append(files, "specs/"+e.Name()+"/spec.md")
	}
	if len(entries) == 0 {
		return c, fmt.Errorf("%s: no specs", id)
	}
	for _, name := range files {
		raw, err := r.read(dir + name)
		if err != nil {
			return c, err
		}
		c.Files[dir+name] = digest(raw)
		if name == "proposal.md" {
			c.Proposal, err = parseProposal(id, raw)
			if err != nil {
				return c, err
			}
		}
		if strings.HasPrefix(name, "specs/") {
			items, err := scenarios(path.Base(path.Dir(name)), raw)
			if err != nil {
				return c, err
			}
			c.Scenarios = append(c.Scenarios, items...)
		}
	}
	commands := map[string][]string{}
	raw, err := r.read(dir + "checks.yaml")
	if err == nil {
		if err := decodeYAML(raw, &commands); err != nil {
			return c, fmt.Errorf("checks.yaml: %w", err)
		}
		c.Files[dir+"checks.yaml"] = digest(raw)
	} else if !os.IsNotExist(err) {
		return c, err
	}
	for i, s := range c.Scenarios {
		argv := commands[s.ID]
		if len(argv) == 0 || strings.TrimSpace(argv[0]) == "" {
			c.Problems = append(c.Problems, "set argv for "+s.ID+" in checks.yaml")
		}
		c.Scenarios[i].Command = argv
		delete(commands, s.ID)
	}
	for key := range commands {
		c.Problems = append(c.Problems, "unknown scenario in checks.yaml: "+key)
	}
	slices.Sort(c.Problems)
	return c, nil
}

func (r *Repo) New(p Proposal) error {
	if err := p.validate(); err != nil {
		return err
	}
	if strings.TrimSpace(p.Goal) == "" || strings.ContainsAny(p.Goal, "\r\n") || strings.HasPrefix(strings.TrimSpace(p.Goal), "#") {
		return fmt.Errorf("expected one line of goal text")
	}
	header, err := yaml.Marshal(p)
	if err != nil {
		return err
	}
	dir := changes + "/" + p.ID
	if err := r.root.MkdirAll(changes, 0755); err != nil {
		return err
	}
	if _, err := r.regular(changes); err != nil {
		return err
	}
	if err := r.root.Mkdir(dir, 0755); err != nil {
		return err
	}
	if err := r.root.MkdirAll(dir+"/specs/"+p.ID, 0755); err != nil {
		return err
	}
	files := map[string]string{
		"proposal.md":                "---\n" + string(header) + "---\n# " + p.ID + "\n\n## Why\n\n" + p.Goal + "\n",
		"design.md":                  "# Design\n\nОпишите решение и ограничения.\n",
		"tasks.md":                   "# Tasks\n\n- Реализовать сценарии и проверить границы изменения.\n",
		"specs/" + p.ID + "/spec.md": "## ADDED Requirements\n\n### Requirement: " + p.Goal + "\n\n#### Scenario: " + p.Goal + "\n- **WHEN** ...\n- **THEN** ...\n",
		"checks.yaml":                p.ID + "/1: []\n",
	}
	for name, body := range files {
		if err := r.root.WriteFile(dir+"/"+name, []byte(body), 0644); err != nil {
			return err
		}
	}
	return nil
}
