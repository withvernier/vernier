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
	caps, err := loadCatalogSpecs(root, &c)
	if err != nil {
		return c, err
	}
	components, err := validateCatalogArchitecture(root, &c, caps)
	if err != nil {
		return c, err
	}
	if err = loadCatalogADRs(root, &c, components, caps); err != nil {
		return c, err
	}
	if err = loadCatalogUsageSpecs(root, &c, components); err != nil {
		return c, err
	}
	if err = loadCatalogChanges(root, &c); err != nil {
		return c, err
	}
	return c, nil
}

func loadCatalogSpecs(root *os.Root, c *Catalog) (map[string]bool, error) {
	dirs, err := entries(root, "openspec/specs")
	if err != nil {
		return nil, err
	}
	caps := map[string]bool{}
	for _, d := range dirs {
		if strings.HasPrefix(d.Name(), ".") {
			continue
		}
		if !d.IsDir() || !slug.MatchString(d.Name()) {
			return nil, fmt.Errorf("проверьте каталог openspec/specs/%s", d.Name())
		}
		f, err := read(root, "openspec/specs/"+d.Name()+"/spec.md")
		if err != nil {
			return nil, err
		}
		reqs, err := requirements(f, false, root)
		if err != nil {
			return nil, err
		}
		c.Specs = append(c.Specs, Spec{d.Name(), f.Path, reqs})
		caps[d.Name()] = true
	}
	return caps, nil
}

func validateCatalogArchitecture(root *os.Root, c *Catalog, caps map[string]bool) (map[string]bool, error) {
	if err := c.Architecture.Validate(root, caps); err != nil {
		return nil, err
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
			return nil, fmt.Errorf("%s: нет связи с C4", s.Name)
		}
	}
	return components, nil
}

func loadCatalogADRs(root *os.Root, c *Catalog, components, caps map[string]bool) error {
	files, err := entries(root, "docs/adr")
	if err != nil {
		return err
	}
	ids := map[string]bool{}
	for _, d := range files {
		if d.Name() == "README.md" || strings.HasPrefix(d.Name(), ".") {
			continue
		}
		f, err := read(root, "docs/adr/"+d.Name())
		if err != nil {
			return err
		}
		a, err := parseADR(f)
		if err != nil {
			return err
		}
		if ids[a.ID] {
			return fmt.Errorf("повтор %s", a.ID)
		}
		ids[a.ID] = true
		if err := a.check(components, caps); err != nil {
			return err
		}
		c.ADRs = append(c.ADRs, a)
	}
	return nil
}

func loadCatalogUsageSpecs(root *os.Root, c *Catalog, components map[string]bool) error {
	usageFiles, err := entries(root, "openspec/usage")
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	usageIDs := map[string]bool{}
	for _, d := range usageFiles {
		if d.Name() == "README.md" || strings.HasPrefix(d.Name(), ".") {
			continue
		}
		f, err := read(root, "openspec/usage/"+d.Name())
		if err != nil {
			return err
		}
		u, err := parseUsageSpec(f, "repo")
		if err != nil {
			return err
		}
		if usageIDs[u.ID] {
			return fmt.Errorf("повтор usage-спека %s", u.ID)
		}
		usageIDs[u.ID] = true
		if err := u.check(components); err != nil {
			return err
		}
		c.UsageSpecs = append(c.UsageSpecs, u.UsageSpec)
	}
	return nil
}

func loadCatalogChanges(root *os.Root, c *Catalog) error {
	dirs, err := entries(root, "openspec/changes")
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	for _, d := range dirs {
		if d.Name() == "archive" || strings.HasPrefix(d.Name(), ".") {
			continue
		}
		if !d.IsDir() || !slug.MatchString(d.Name()) {
			return fmt.Errorf("проверьте имя изменения %s", d.Name())
		}
		c.Changes = append(c.Changes, d.Name())
	}
	return nil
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
	if err = appendChangeSpecs(root, prefix, &b); err != nil {
		return b, err
	}
	if err = appendChangeADRs(root, p.ADRs, &b); err != nil {
		return b, err
	}
	slices.SortFunc(b.Files, func(a, b File) int { return strings.Compare(a.Path, b.Path) })
	return b, b.Validate(task)
}

func appendChangeSpecs(root *os.Root, prefix string, b *Bundle) error {
	dirs, err := entries(root, prefix+"specs")
	if err != nil {
		return err
	}
	for _, d := range dirs {
		if strings.HasPrefix(d.Name(), ".") {
			continue
		}
		if !slug.MatchString(d.Name()) || !d.IsDir() {
			return fmt.Errorf("неверное имя спецификации %q", d.Name())
		}
		f, err := read(root, prefix+"specs/"+d.Name()+"/spec.md")
		if err != nil {
			return err
		}
		b.Files = append(b.Files, f)
	}
	return nil
}

func appendChangeADRs(root *os.Root, adrIDs []string, b *Bundle) error {
	files, err := entries(root, "docs/adr")
	if err != nil {
		return err
	}
	for _, d := range files {
		if strings.HasPrefix(d.Name(), ".") {
			continue
		}
		filename := "docs/adr/" + d.Name()
		match := decisionPath.FindStringSubmatch(filename)
		if match == nil || !slices.Contains(adrIDs, match[1]) {
			continue
		}
		f, err := read(root, filename)
		if err != nil {
			return err
		}
		b.Files = append(b.Files, f)
	}
	return nil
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
