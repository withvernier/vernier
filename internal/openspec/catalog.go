package openspec

import (
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
	"unicode/utf8"
)

type Spec struct {
	Name         string        `json:"name"`
	Path         string        `json:"path"`
	Requirements []Requirement `json:"requirements"`
}
type Catalog struct {
	Specs        []Spec
	ADRs         []ADR
	UsageSpecs   []UsageSpec
	Architecture Architecture
	Changes      []string
}

func read(root *os.Root, name string) (File, error) {
	raw, err := sourceBytes(root, name)
	if err != nil {
		return File{}, err
	}
	if !utf8.Valid(raw) || strings.TrimSpace(string(raw)) == "" || slices.Contains(raw, byte(0)) {
		return File{}, fmt.Errorf("%s: нужен текст UTF-8", name)
	}
	return File{name, string(raw)}, nil
}

func entries(root *os.Root, name string) ([]fs.DirEntry, error) {
	if _, err := sourceInfo(root, name); err != nil {
		return nil, err
	}
	return fs.ReadDir(root.FS(), name)
}

// Load validates the current baseline. Drafts are checked independently by Change.
func Load(dir string) (Catalog, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return Catalog{}, err
	}
	defer root.Close()
	var c Catalog
	m, err := read(root, manifest)
	if err != nil {
		return c, err
	}
	if err = decode(m.Body, &c.Architecture); err != nil {
		return c, fmt.Errorf("%s: %w", manifest, err)
	}
	dirs, err := entries(root, "openspec/specs")
	if err != nil {
		return c, err
	}
	caps := map[string]bool{}
	for _, d := range dirs {
		if strings.HasPrefix(d.Name(), ".") {
			continue
		}
		if !d.IsDir() || !slug.MatchString(d.Name()) {
			return c, fmt.Errorf("проверьте каталог openspec/specs/%s", d.Name())
		}
		f, err := read(root, "openspec/specs/"+d.Name()+"/spec.md")
		if err != nil {
			return c, err
		}
		reqs, err := requirements(f, false, root)
		if err != nil {
			return c, err
		}
		c.Specs = append(c.Specs, Spec{d.Name(), f.Path, reqs})
		caps[d.Name()] = true
	}
	if err = c.Architecture.Validate(root, caps); err != nil {
		return c, err
	}
	components, used := map[string]bool{}, map[string]bool{}
	for _, component := range c.Architecture.Components {
		components[component.ID] = true
		for _, cap := range component.Capabilities {
			used[cap] = true
		}
	}
	for _, s := range c.Specs {
		if !used[s.Name] {
			return c, fmt.Errorf("%s: нет связи с C4", s.Name)
		}
	}
	files, err := entries(root, "docs/adr")
	if err != nil {
		return c, err
	}
	ids := map[string]bool{}
	for _, d := range files {
		if d.Name() == "README.md" || strings.HasPrefix(d.Name(), ".") {
			continue
		}
		f, err := read(root, "docs/adr/"+d.Name())
		if err != nil {
			return c, err
		}
		a, err := parseADR(f)
		if err != nil {
			return c, err
		}
		if ids[a.ID] {
			return c, fmt.Errorf("повтор %s", a.ID)
		}
		ids[a.ID] = true
		if err := a.check(components, caps); err != nil {
			return c, err
		}
		c.ADRs = append(c.ADRs, a)
	}
	if usageFiles, err := entries(root, "openspec/usage"); err == nil {
		usageIDs := map[string]bool{}
		for _, d := range usageFiles {
			if d.Name() == "README.md" || strings.HasPrefix(d.Name(), ".") {
				continue
			}
			f, err := read(root, "openspec/usage/"+d.Name())
			if err != nil {
				return c, err
			}
			u, err := parseUsageSpec(f, "repo")
			if err != nil {
				return c, err
			}
			if usageIDs[u.ID] {
				return c, fmt.Errorf("повтор usage-спека %s", u.ID)
			}
			usageIDs[u.ID] = true
			if err := u.check(components); err != nil {
				return c, err
			}
			c.UsageSpecs = append(c.UsageSpecs, u.UsageSpec)
		}
	} else if !os.IsNotExist(err) {
		return c, err
	}
	dirs, err = entries(root, "openspec/changes")
	if err != nil && !os.IsNotExist(err) {
		return c, err
	}
	for _, d := range dirs {
		if d.Name() == "archive" || strings.HasPrefix(d.Name(), ".") {
			continue
		}
		if !d.IsDir() || !slug.MatchString(d.Name()) {
			return c, fmt.Errorf("проверьте имя изменения %s", d.Name())
		}
		c.Changes = append(c.Changes, d.Name())
	}
	return c, nil
}

// Change reads only conventional paths. The proposal cannot name arbitrary files.
func Change(dir, name, task string) (Bundle, error) {
	var b Bundle
	if !slug.MatchString(name) || name == "archive" {
		return b, fmt.Errorf("некорректное имя изменения")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return b, err
	}
	defer root.Close()
	b.Change = name
	prefix := "openspec/changes/" + name + "/"
	pfile, err := read(root, prefix+"proposal.md")
	if err != nil {
		return b, err
	}
	var p proposal
	if _, err = front(pfile.Body, &p); err != nil {
		return b, err
	}
	if task == "" {
		task = p.Task
	}
	b.Files = append(b.Files, pfile)
	for _, file := range []string{"design.md", "tasks.md"} {
		if _, err := read(root, prefix+file); err != nil {
			return b, err
		}
	}
	m, err := read(root, manifest)
	if err != nil {
		return b, err
	}
	b.Files = append(b.Files, m)
	dirs, err := entries(root, prefix+"specs")
	if err != nil {
		return b, err
	}
	for _, d := range dirs {
		if strings.HasPrefix(d.Name(), ".") {
			continue
		}
		if !slug.MatchString(d.Name()) || !d.IsDir() {
			return b, fmt.Errorf("неверное имя спецификации %q", d.Name())
		}
		f, err := read(root, prefix+"specs/"+d.Name()+"/spec.md")
		if err != nil {
			return b, err
		}
		b.Files = append(b.Files, f)
	}
	files, err := entries(root, "docs/adr")
	if err != nil {
		return b, err
	}
	for _, d := range files {
		if strings.HasPrefix(d.Name(), ".") {
			continue
		}
		filename := "docs/adr/" + d.Name()
		if match := decisionPath.FindStringSubmatch(filename); match != nil && slices.Contains(p.ADRs, match[1]) {
			f, err := read(root, filename)
			if err != nil {
				return b, err
			}
			b.Files = append(b.Files, f)
		}
	}
	slices.SortFunc(b.Files, func(a, b File) int { return strings.Compare(a.Path, b.Path) })
	return b, b.Validate(task)
}

func (c Catalog) Document(dir, id string) (File, error) {
	name := ""
	for _, a := range c.ADRs {
		if a.ID == id {
			name = a.Path
		}
	}
	for _, s := range c.Specs {
		if s.Name == id {
			name = s.Path
		}
	}
	if name == "" {
		return File{}, fmt.Errorf("нет такого документа %q", id)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return File{}, err
	}
	defer root.Close()
	return read(root, name)
}
