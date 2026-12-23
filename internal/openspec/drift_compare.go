package openspec

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
)

type driftArchContext struct {
	pinned     Architecture
	hasPinned  bool
	current    Architecture
	hasCurrent bool
}

// CompareWorktree compares the frozen contract files in b against the worktree at dir.
// Working files tasks.md and design.md are ignored.
func (b Bundle) CompareWorktree(dir string) (Drift, error) {
	if dir == "" {
		return Drift{}, fmt.Errorf("не указан каталог рабочей копии")
	}
	if b.Change != "" && (!slug.MatchString(b.Change) || b.Change == "archive") {
		return Drift{}, fmt.Errorf("некорректное имя изменения %q", b.Change)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return Drift{}, err
	}
	defer root.Close()

	pinned, pinnedPaths := collectPinnedContractFiles(b)
	archCtx := loadDriftArchitectures(root, pinned)

	diffs := comparePinnedFiles(root, b.Change, pinned, pinnedPaths, archCtx)
	if b.Change != "" {
		added, err := scanAddedSpecFiles(root, b.Change, pinned, archCtx)
		if err != nil {
			return Drift{}, err
		}
		diffs = append(diffs, added...)
	}

	return buildDriftReport(b.Change, diffs), nil
}

type driftPinnedFile struct {
	body   string
	digest string
	slim   bool
}

func driftPinnedEntry(b *Bundle, f File) driftPinnedFile {
	if f.Body != "" {
		return driftPinnedFile{body: f.Body, digest: sha256Hex(f.Body)}
	}
	if digest := strings.ToLower(b.FileBodySHA256(f.Path)); digest != "" {
		return driftPinnedFile{digest: digest, slim: true}
	}
	return driftPinnedFile{digest: sha256Hex("")}
}

func driftPinnedMatches(want driftPinnedFile, actual string) bool {
	if want.slim {
		return strings.EqualFold(sha256Hex(actual), want.digest)
	}
	return actual == want.body
}

func collectPinnedContractFiles(b Bundle) (map[string]driftPinnedFile, []string) {
	pinned := make(map[string]driftPinnedFile, len(b.Files))
	var pinnedPaths []string
	for _, f := range b.Files {
		if isNonContractFile(f.Path, b.Change) {
			continue
		}
		if _, dup := pinned[f.Path]; dup {
			continue
		}
		pinned[f.Path] = driftPinnedEntry(&b, f)
		pinnedPaths = append(pinnedPaths, f.Path)
	}
	slices.Sort(pinnedPaths)
	return pinned, pinnedPaths
}

func loadDriftArchitectures(root *os.Root, pinned map[string]driftPinnedFile) driftArchContext {
	var ctx driftArchContext
	if entry, ok := pinned[manifest]; ok && !entry.slim {
		if decode(entry.body, &ctx.pinned) == nil {
			ctx.hasPinned = true
		}
	}
	if raw, err := sourceBytes(root, manifest); err == nil {
		if decode(string(raw), &ctx.current) == nil {
			ctx.hasCurrent = true
		}
	}
	return ctx
}

func comparePinnedFiles(root *os.Root, change string, pinned map[string]driftPinnedFile, pinnedPaths []string, archCtx driftArchContext) []FileDrift {
	var diffs []FileDrift
	for _, name := range pinnedPaths {
		want := pinned[name]
		raw, err := sourceBytes(root, name)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			fd := FileDrift{
				Path:         name,
				Kind:         "missing",
				BeforeSHA256: want.digest,
				Changes:      missingSummary(name, want.body),
			}
			enrichImpact(&fd, change, want.body, "", archCtx.pinned, archCtx.hasPinned, archCtx.current, archCtx.hasCurrent)
			diffs = append(diffs, fd)
		case err != nil:
			fd := FileDrift{
				Path:         name,
				Kind:         "modified",
				BeforeSHA256: want.digest,
				Changes:      []string{"файл недоступен или не является обычным файлом: " + err.Error()},
			}
			enrichImpact(&fd, change, want.body, "", archCtx.pinned, archCtx.hasPinned, archCtx.current, archCtx.hasCurrent)
			diffs = append(diffs, fd)
		default:
			got := string(raw)
			if driftPinnedMatches(want, got) {
				continue
			}
			var changes []string
			if want.slim {
				changes = []string{"содержимое изменилось (сокращённый снимок без текста; сравнение строк недоступно)"}
			} else {
				changes = diffSummary(name, want.body, got)
			}
			fd := FileDrift{
				Path:         name,
				Kind:         "modified",
				BeforeSHA256: want.digest,
				AfterSHA256:  sha256Hex(got),
				Changes:      changes,
			}
			enrichImpact(&fd, change, want.body, got, archCtx.pinned, archCtx.hasPinned, archCtx.current, archCtx.hasCurrent)
			diffs = append(diffs, fd)
		}
	}
	return diffs
}

func scanAddedSpecFiles(root *os.Root, change string, pinned map[string]driftPinnedFile, archCtx driftArchContext) ([]FileDrift, error) {
	specsRoot := "openspec/changes/" + change + "/specs"
	info, err := sourceInfo(root, specsRoot)
	if err != nil || !info.IsDir() {
		return nil, nil
	}
	var diffs []FileDrift
	err = fs.WalkDir(root.FS(), specsRoot, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || p == specsRoot {
			return nil
		}
		if strings.HasPrefix(d.Name(), ".") {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 {
			if strings.EqualFold(path.Ext(p), ".md") {
				if _, ok := pinned[p]; !ok && !isNonContractFile(p, change) {
					fd := FileDrift{
						Path:    p,
						Kind:    "added",
						Changes: []string{"добавлена символическая ссылка вместо обычного файла спецификации"},
					}
					enrichImpact(&fd, change, "", "", archCtx.pinned, archCtx.hasPinned, archCtx.current, archCtx.hasCurrent)
					diffs = append(diffs, fd)
				}
			}
			return nil
		}
		if d.IsDir() || !strings.EqualFold(path.Ext(p), ".md") {
			return nil
		}
		if _, ok := pinned[p]; ok || isNonContractFile(p, change) {
			return nil
		}
		raw, readErr := sourceBytes(root, p)
		body := ""
		var changes []string
		afterSHA := ""
		if readErr != nil {
			changes = []string{"добавлен файл спецификации (не удалось прочитать: " + readErr.Error() + ")"}
		} else {
			body = string(raw)
			afterSHA = sha256Hex(body)
			changes = addedSummary(p, body)
		}
		fd := FileDrift{
			Path:        p,
			Kind:        "added",
			AfterSHA256: afterSHA,
			Changes:     changes,
		}
		enrichImpact(&fd, change, "", body, archCtx.pinned, archCtx.hasPinned, archCtx.current, archCtx.hasCurrent)
		diffs = append(diffs, fd)
		return nil
	})
	return diffs, err
}

func buildDriftReport(change string, diffs []FileDrift) Drift {
	slices.SortFunc(diffs, func(a, b FileDrift) int { return strings.Compare(a.Path, b.Path) })
	out := Drift{
		Change:      change,
		Drifted:     len(diffs) > 0,
		Differences: diffs,
	}
	for _, fd := range diffs {
		out.Capabilities = appendUnique(out.Capabilities, fd.Capabilities...)
		out.Components = appendUnique(out.Components, fd.Components...)
		out.CodePaths = appendUnique(out.CodePaths, fd.CodePaths...)
		if fd.AllParts {
			out.AllParts = true
		}
	}
	slices.Sort(out.Capabilities)
	slices.Sort(out.Components)
	slices.Sort(out.CodePaths)
	return out
}

func enrichImpact(fd *FileDrift, change, before, after string, pinnedArch Architecture, hasPinned bool, currentArch Architecture, hasCurrent bool) {
	archs := make([]Architecture, 0, 2)
	if hasPinned {
		archs = append(archs, pinnedArch)
	}
	if hasCurrent {
		archs = append(archs, currentArch)
	}
	prefix := ""
	if change != "" {
		prefix = "openspec/changes/" + change + "/"
	}
	switch {
	case prefix != "" && fd.Path == prefix+"proposal.md":
		fd.AllParts = true
		return
	case fd.Path == manifest:
		mapArchitectureImpact(fd, pinnedArch, hasPinned, currentArch, hasCurrent)
		return
	case decisionPath.MatchString(fd.Path):
		mapADRImpact(fd, before, after, archs)
		return
	case prefix != "" && strings.HasPrefix(fd.Path, prefix+"specs/"):
		rest := strings.TrimPrefix(fd.Path, prefix+"specs/")
		if capName, _, hasSlash := strings.Cut(rest, "/"); hasSlash && slug.MatchString(capName) {
			fd.Capabilities = appendUnique(fd.Capabilities, capName)
			for _, arch := range archs {
				for _, comp := range arch.Components {
					if slices.Contains(comp.Capabilities, capName) {
						fd.Components = appendUnique(fd.Components, comp.ID)
						fd.CodePaths = appendUnique(fd.CodePaths, comp.Code...)
					}
				}
			}
		}
		if len(fd.Components) == 0 && len(fd.CodePaths) == 0 {
			fd.AllParts = true
		}
	default:
		fd.AllParts = true
	}
	slices.Sort(fd.Capabilities)
	slices.Sort(fd.Components)
	slices.Sort(fd.CodePaths)
}

func mapADRImpact(fd *FileDrift, before, after string, archs []Architecture) {
	var compIDs []string
	var caps []string
	match := decisionPath.FindStringSubmatch(fd.Path)
	if match == nil {
		fd.AllParts = true
		return
	}
	for _, body := range []string{before, after} {
		if adr, ok := driftADRMetadata(match[1], body); ok {
			compIDs = appendUnique(compIDs, adr.Affects...)
			caps = appendUnique(caps, adr.Capabilities...)
		}
	}
	fd.Capabilities = appendUnique(fd.Capabilities, caps...)
	if len(compIDs) > 0 {
		for _, arch := range archs {
			for _, comp := range arch.Components {
				if slices.Contains(compIDs, comp.ID) {
					fd.Components = appendUnique(fd.Components, comp.ID)
					fd.CodePaths = appendUnique(fd.CodePaths, comp.Code...)
				}
			}
		}
	}
	if len(fd.CodePaths) == 0 && len(caps) > 0 {
		for _, arch := range archs {
			for _, comp := range arch.Components {
				for _, capName := range caps {
					if slices.Contains(comp.Capabilities, capName) {
						fd.Components = appendUnique(fd.Components, comp.ID)
						fd.CodePaths = appendUnique(fd.CodePaths, comp.Code...)
						break
					}
				}
			}
		}
	}
	if len(fd.Components) == 0 && len(fd.CodePaths) == 0 {
		fd.AllParts = true
	}
	slices.Sort(fd.Capabilities)
	slices.Sort(fd.Components)
	slices.Sort(fd.CodePaths)
}

func driftADRMetadata(id, body string) (ADR, bool) {
	doc := parseContractMarkdown(body)
	var adr ADR
	if doc.frontmatter == "" || len(doc.headings) == 0 {
		return adr, false
	}
	h := doc.headings[0]
	title, hasID := strings.CutPrefix(h.Text, id+": ")
	if !h.firstBlock || h.Level != 1 || !hasID || title == "" {
		return adr, false
	}
	if err := decode(doc.yaml, &adr); err != nil {
		return adr, false
	}
	return adr, isValidADRStatus(adr.Status) && len(adr.Affects) > 0 && len(adr.Capabilities) > 0
}

func mapArchitectureImpact(fd *FileDrift, pinned Architecture, hasPinned bool, current Architecture, hasCurrent bool) {
	if !hasPinned || !hasCurrent {
		fd.AllParts = true
		return
	}
	if pinned.System != current.System ||
		!slices.Equal(pinned.People, current.People) ||
		!slices.Equal(pinned.External, current.External) ||
		!slices.Equal(pinned.Containers, current.Containers) {
		fd.AllParts = true
	}
	beforeComps := map[string]Component{}
	for _, c := range pinned.Components {
		beforeComps[c.ID] = c
	}
	afterComps := map[string]Component{}
	for _, c := range current.Components {
		afterComps[c.ID] = c
	}
	addComp := func(c Component) {
		fd.Components = appendUnique(fd.Components, c.ID)
		fd.Capabilities = appendUnique(fd.Capabilities, c.Capabilities...)
		fd.CodePaths = appendUnique(fd.CodePaths, c.Code...)
	}
	for id, b := range beforeComps {
		a, ok := afterComps[id]
		if !ok || !componentEqual(b, a) {
			addComp(b)
			if ok {
				addComp(a)
			}
		}
	}
	for id, a := range afterComps {
		if _, ok := beforeComps[id]; !ok {
			addComp(a)
		}
	}
	// Include components whose traces or component-to-component relations changed.
	traceChanged := map[string]bool{}
	for _, t := range pinned.Traces {
		if !slices.Contains(current.Traces, t) {
			traceChanged[t.Component] = true
		}
	}
	for _, t := range current.Traces {
		if !slices.Contains(pinned.Traces, t) {
			traceChanged[t.Component] = true
		}
	}
	for id := range traceChanged {
		if c, ok := beforeComps[id]; ok {
			addComp(c)
		}
		if c, ok := afterComps[id]; ok {
			addComp(c)
		}
	}
	for _, r := range pinned.Relations {
		if !slices.Contains(current.Relations, r) {
			if c, ok := beforeComps[r.From]; ok {
				addComp(c)
			}
			if c, ok := beforeComps[r.To]; ok {
				addComp(c)
			}
		}
	}
	for _, r := range current.Relations {
		if !slices.Contains(pinned.Relations, r) {
			if c, ok := afterComps[r.From]; ok {
				addComp(c)
			}
			if c, ok := afterComps[r.To]; ok {
				addComp(c)
			}
		}
	}
	if len(fd.Components) == 0 && len(fd.CodePaths) == 0 {
		fd.AllParts = true
	}
	slices.Sort(fd.Capabilities)
	slices.Sort(fd.Components)
	slices.Sort(fd.CodePaths)
}

func componentEqual(a, b Component) bool {
	return a.ID == b.ID &&
		a.Name == b.Name &&
		a.Container == b.Container &&
		slices.Equal(a.Code, b.Code) &&
		slices.Equal(a.Capabilities, b.Capabilities)
}
