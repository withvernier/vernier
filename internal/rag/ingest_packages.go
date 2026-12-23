package rag

import (
	"archive/zip"
	"cmp"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/mod/modfile"
	"golang.org/x/mod/module"
)

// PackageIngestOptions overrides local cache locations. Empty values use the
// conventional environment variables and cache paths.
type PackageIngestOptions struct {
	GoModCache, MavenRepository, GradleUserHome string
}

// PackageDocument describes one Markdown document from an installed dependency.
type PackageDocument struct {
	Package, Version, Ecosystem string
	SourcePath, Markdown        string
}

type ingestDependency struct {
	name, version, ecosystem string
	location                 string
}

// IngestPackages reads direct dependencies and their local documentation. An
// absent manifest, dependency installation, or documentation file is skipped.
func IngestPackages(ctx context.Context, projectDir string, opts PackageIngestOptions) ([]PackageDocument, error) {
	root, err := os.OpenRoot(projectDir)
	if err != nil {
		return nil, err
	}
	defer root.Close()

	dependencies, err := ingestProjectDeps(root)
	if err != nil {
		return nil, err
	}
	home, _ := os.UserHomeDir()
	goPath, _, _ := strings.Cut(os.Getenv("GOPATH"), string(os.PathListSeparator))
	modCache := cmp.Or(opts.GoModCache, os.Getenv("GOMODCACHE"), filepath.Join(cmp.Or(goPath, filepath.Join(home, "go")), "pkg", "mod"))
	mavenRepo := cmp.Or(opts.MavenRepository, os.Getenv("MAVEN_REPO_LOCAL"), filepath.Join(home, ".m2", "repository"))
	gradleHome := cmp.Or(opts.GradleUserHome, os.Getenv("GRADLE_USER_HOME"), filepath.Join(home, ".gradle"))
	var docs []PackageDocument
	seen := make(map[[3]string]bool)
	for _, dep := range dependencies {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var found []PackageDocument
		switch dep.ecosystem {
		case "go":
			found, err = ingestPackageDir(ctx, dep, modCache)
		case "npm":
			found, err = ingestInstalledNPM(ctx, dep, root)
		case "maven", "gradle":
			found, err = ingestJavaDocs(ctx, dep, mavenRepo, gradleHome)
		}
		if err != nil {
			return nil, fmt.Errorf("rag: ingest %s %s: %w", dep.ecosystem, dep.name, err)
		}
		if len(found) > 0 {
			key := [3]string{found[0].Ecosystem, found[0].Package, found[0].Version}
			if !seen[key] {
				docs = append(docs, found...)
				seen[key] = true
			}
		}
	}
	return docs, ctx.Err()
}

func ingestProjectDeps(root *os.Root) ([]ingestDependency, error) {
	var deps []ingestDependency
	for _, name := range []string{"go.mod", "package.json", "pom.xml", "build.gradle", "build.gradle.kts"} {
		data, err := readIngestPackageFile(root.FS(), name)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		var parsed []ingestDependency
		switch name {
		case "go.mod":
			parsed, err = ingestGoDeps(data)
		case "package.json":
			parsed, err = ingestNPMDeps(data)
		case "pom.xml":
			parsed, err = ingestMavenDeps(data)
		default:
			parsed = ingestGradleDeps(data)
		}
		if err != nil {
			return nil, fmt.Errorf("rag: parse %s: %w", name, err)
		}
		deps = append(deps, parsed...)
	}
	slices.SortFunc(deps, func(a, b ingestDependency) int {
		return cmp.Or(cmp.Compare(a.ecosystem, b.ecosystem), cmp.Compare(a.name, b.name), cmp.Compare(a.version, b.version))
	})
	return deps, nil
}

func ingestGoDeps(data []byte) ([]ingestDependency, error) {
	file, err := modfile.Parse("go.mod", data, nil)
	if err != nil {
		return nil, err
	}
	var deps []ingestDependency
	replacements := make(map[module.Version]module.Version)
	for _, rep := range file.Replace {
		replacements[rep.Old] = rep.New
	}
	for _, req := range file.Require {
		if req.Indirect {
			continue
		}
		mod := req.Mod
		if replacement, ok := replacements[mod]; ok {
			mod = replacement
		} else if replacement, ok := replacements[module.Version{Path: mod.Path}]; ok {
			mod = replacement
		}
		name, pathErr := module.EscapePath(mod.Path)
		version, versionErr := module.EscapeVersion(mod.Version)
		if mod.Version == "" || pathErr != nil || versionErr != nil {
			continue
		}
		deps = append(deps, ingestDependency{req.Mod.Path, mod.Version, "go", name + "@" + version})
	}
	return deps, nil
}

func ingestNPMDeps(data []byte) ([]ingestDependency, error) {
	var pkg struct {
		Dependencies         map[string]string `json:"dependencies"`
		DevDependencies      map[string]string `json:"devDependencies"`
		OptionalDependencies map[string]string `json:"optionalDependencies"`
		PeerDependencies     map[string]string `json:"peerDependencies"`
	}
	if err := json.Unmarshal(data, &pkg); err != nil {
		return nil, err
	}
	seen := make(map[string]bool)
	var deps []ingestDependency
	for _, group := range []map[string]string{pkg.OptionalDependencies, pkg.Dependencies, pkg.DevDependencies, pkg.PeerDependencies} {
		for name := range group {
			if validIngestNPMName(name) && !seen[name] {
				deps = append(deps, ingestDependency{name, "", "npm", path.Join("node_modules", name)})
				seen[name] = true
			}
		}
	}
	return deps, nil
}

var ingestNamePart = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]*$`)

func validIngestNPMName(name string) bool {
	if scope, short, ok := strings.Cut(name, "/"); ok {
		return strings.HasPrefix(scope, "@") && ingestNamePart.MatchString(scope[1:]) && ingestNamePart.MatchString(short)
	}
	return ingestNamePart.MatchString(name)
}

func ingestInstalledNPM(ctx context.Context, dep ingestDependency, project *os.Root) ([]PackageDocument, error) {
	root, err := project.OpenRoot(filepath.FromSlash(dep.location))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer root.Close()
	data, err := readIngestPackageFile(root.FS(), "package.json")
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var installed struct{ Version string }
	if err := json.Unmarshal(data, &installed); err != nil {
		return nil, err
	}
	dep.version = strings.TrimSpace(installed.Version)
	if dep.version == "" {
		return nil, nil
	}
	return ingestPackageFiles(ctx, dep, root.FS())
}

type ingestMavenCoordinate struct {
	Group    string `xml:"groupId"`
	Artifact string `xml:"artifactId"`
	Version  string `xml:"version"`
}

var ingestVersionProperty = regexp.MustCompile(`\$\{([^{}]+)\}`)

func ingestMavenDeps(data []byte) ([]ingestDependency, error) {
	var pom struct {
		XMLName xml.Name `xml:"project"`
		ingestMavenCoordinate
		Parent     ingestMavenCoordinate `xml:"parent"`
		Properties struct {
			Values []struct {
				XMLName xml.Name
				Value   string `xml:",chardata"`
			} `xml:",any"`
		} `xml:"properties"`
		Managed      []ingestMavenCoordinate `xml:"dependencyManagement>dependencies>dependency"`
		Dependencies []ingestMavenCoordinate `xml:"dependencies>dependency"`
	}
	if err := xml.Unmarshal(data, &pom); err != nil {
		return nil, err
	}
	properties := make(map[string]string)
	for _, property := range pom.Properties.Values {
		if value := strings.TrimSpace(property.Value); len(value) <= 512 {
			properties[property.XMLName.Local] = value
		}
	}
	properties["project.version"] = cmp.Or(strings.TrimSpace(pom.Version), strings.TrimSpace(pom.Parent.Version))
	properties["project.groupId"] = cmp.Or(strings.TrimSpace(pom.Group), strings.TrimSpace(pom.Parent.Group))
	properties["pom.version"] = properties["project.version"]
	properties["pom.groupId"] = properties["project.groupId"]
	resolve := func(value string) string {
		value = strings.TrimSpace(value)
		for range 8 {
			if len(value) > 512 {
				return ""
			}
			next := ingestVersionProperty.ReplaceAllStringFunc(value, func(match string) string {
				return cmp.Or(properties[match[2:len(match)-1]], match)
			})
			if value == next {
				break
			}
			value = next
		}
		if len(value) > 512 {
			return ""
		}
		return value
	}
	managed := make(map[string]string)
	for _, dep := range pom.Managed {
		managed[resolve(dep.Group)+":"+resolve(dep.Artifact)] = resolve(dep.Version)
	}
	var deps []ingestDependency
	for _, dep := range pom.Dependencies {
		group, artifact := resolve(dep.Group), resolve(dep.Artifact)
		version := cmp.Or(resolve(dep.Version), managed[group+":"+artifact])
		if d, ok := ingestJavaDep(group, artifact, version, "maven"); ok {
			deps = append(deps, d)
		}
	}
	return deps, nil
}

var (
	ingestGradleToken   = regexp.MustCompile(`(?s)/\*.*?\*/|//[^\n]*|"(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*'|[a-zA-Z_][a-zA-Z0-9_]*|[{}]`)
	ingestGradleLiteral = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9]*\s*\(?\s*["']([^"'\s:]+):([^"'\s:]+):([^"'\s:]+)["']`)
	ingestGradleMap     = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9]*\s*\(?\s*group\s*[:=]\s*["']([^"']+)["']\s*,\s*name\s*[:=]\s*["']([^"']+)["']\s*,\s*version\s*[:=]\s*["']([^"']+)["']`)
)

func ingestGradleDeps(data []byte) []ingestDependency {
	var deps []ingestDependency
	var previous string
	depth, block := 0, 0
	for _, pos := range ingestGradleToken.FindAllIndex(data, -1) {
		token := string(data[pos[0]:pos[1]])
		switch token {
		case "{":
			depth++
			if previous == "dependencies" {
				block = depth
			}
		case "}":
			if block == depth {
				block = 0
			}
			depth = max(0, depth-1)
		default:
			if block != 0 && block == depth {
				for _, pattern := range []*regexp.Regexp{ingestGradleLiteral, ingestGradleMap} {
					if match := pattern.FindSubmatch(data[pos[0]:]); len(match) == 4 {
						if dep, ok := ingestJavaDep(string(match[1]), string(match[2]), string(match[3]), "gradle"); ok {
							deps = append(deps, dep)
						}
					}
				}
			}
		}
		if token[0] != '/' {
			previous = token
		}
	}
	return deps
}

func ingestJavaDep(group, artifact, version, ecosystem string) (ingestDependency, bool) {
	for _, part := range strings.Split(group, ".") {
		if !ingestNamePart.MatchString(part) {
			return ingestDependency{}, false
		}
	}
	if !ingestNamePart.MatchString(artifact) || !ingestNamePart.MatchString(version) {
		return ingestDependency{}, false
	}
	dir := path.Join(strings.ReplaceAll(group, ".", "/"), artifact, version)
	return ingestDependency{group + ":" + artifact, version, ecosystem, dir}, true
}

func ingestJavaDocs(ctx context.Context, dep ingestDependency, mavenRepo, gradleHome string) ([]PackageDocument, error) {
	docs, err := ingestPackageDir(ctx, dep, mavenRepo)
	if err != nil || len(docs) > 0 {
		return docs, err
	}
	_, artifact, _ := strings.Cut(dep.name, ":")
	stem := artifact + "-" + dep.version
	docs, err = ingestJavaArchive(ctx, dep, mavenRepo, dep.location, stem)
	if err != nil || len(docs) > 0 || dep.ecosystem != "gradle" {
		return docs, err
	}
	group, _, _ := strings.Cut(dep.name, ":")
	dep.location = path.Join("caches/modules-2/files-2.1", group, artifact, dep.version)
	cache, err := openIngestPackageRoot(gradleHome, dep.location)
	if cache == nil {
		return nil, err
	}
	defer cache.Close()
	entries, err := fs.ReadDir(cache.FS(), ".")
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		docs, err = ingestJavaArchive(ctx, dep, gradleHome, path.Join(dep.location, entry.Name()), stem)
		if err != nil || len(docs) > 0 {
			return docs, err
		}
	}
	return nil, nil
}

func ingestJavaArchive(ctx context.Context, dep ingestDependency, base, dir, stem string) ([]PackageDocument, error) {
	root, err := openIngestPackageRoot(base, dir)
	if root == nil {
		return nil, err
	}
	defer root.Close()
	for _, suffix := range []string{"-javadoc.jar", "-sources.jar", ".jar"} {
		name := stem + suffix
		file, err := root.Open(name)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		info, err := file.Stat()
		if err != nil {
			file.Close()
			return nil, err
		}
		if !info.Mode().IsRegular() || info.Size() > ingestTotalBytes {
			file.Close()
			continue
		}
		jar, err := zip.NewReader(file, info.Size())
		if err != nil {
			file.Close()
			return nil, err
		}
		docs, err := ingestArchiveFiles(ctx, dep, jar, path.Join(dir, name), suffix == "-javadoc.jar")
		file.Close()
		if err != nil || len(docs) > 0 {
			return docs, err
		}
	}
	return nil, nil
}

func ingestArchiveFiles(ctx context.Context, dep ingestDependency, jar *zip.Reader, archive string, javadoc bool) ([]PackageDocument, error) {
	var docs []PackageDocument
	files := slices.Clone(jar.File)
	slices.SortFunc(files, func(a, b *zip.File) int { return strings.Compare(a.Name, b.Name) })
	var remaining uint64 = ingestTotalBytes
	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		kind := strings.ToLower(path.Ext(file.Name))
		isJavadoc := javadoc && (kind == ".html" || kind == ".htm")
		if !file.Mode().IsRegular() || !fs.ValidPath(file.Name) || (!isJavadoc && !isIngestPackageDoc(file.Name)) {
			continue
		}
		if file.UncompressedSize64 > min(ingestPageBytes, remaining) {
			continue
		}
		remaining -= file.UncompressedSize64
		data, err := readIngestPackageFile(jar, file.Name)
		if err != nil {
			return nil, err
		}
		if doc, ok := makePackageDocument(dep, archive+"!/"+file.Name, data); ok {
			docs = append(docs, doc)
		}
	}
	return docs, nil
}

func openIngestPackageRoot(base, dir string) (*os.Root, error) {
	root, err := os.OpenRoot(base)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer root.Close()
	sub, err := root.OpenRoot(filepath.FromSlash(dir))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return sub, err
}

func ingestPackageDir(ctx context.Context, dep ingestDependency, base string) ([]PackageDocument, error) {
	root, err := openIngestPackageRoot(base, dep.location)
	if root == nil {
		return nil, err
	}
	defer root.Close()
	return ingestPackageFiles(ctx, dep, root.FS())
}

func ingestPackageFiles(ctx context.Context, dep ingestDependency, files fs.FS) ([]PackageDocument, error) {
	var docs []PackageDocument
	err := fs.WalkDir(files, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if entry.IsDir() {
			first, _, _ := strings.Cut(name, "/")
			switch strings.ToLower(first) {
			case ".", "docs", "doc", "documentation", "guides":
				return nil
			default:
				return fs.SkipDir
			}
		}
		if !entry.Type().IsRegular() || !isIngestPackageDoc(name) {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if info.Size() > ingestPageBytes {
			return nil
		}
		data, err := readIngestPackageFile(files, name)
		if err != nil {
			return err
		}
		if doc, ok := makePackageDocument(dep, path.Join(dep.location, name), data); ok {
			docs = append(docs, doc)
		}
		return nil
	})
	return docs, err
}

func isIngestPackageDoc(name string) bool {
	base := strings.ToLower(path.Base(name))
	ext := path.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	if stem == "readme" && ext == "" {
		return true
	}
	switch ext {
	case ".md", ".markdown", ".txt", ".rst", ".adoc", ".html", ".htm":
	default:
		return false
	}
	for _, prefix := range []string{"readme", "changelog", "changes", "history"} {
		if stem == prefix || strings.HasPrefix(stem, prefix+".") {
			return true
		}
	}
	first, _, _ := strings.Cut(strings.ToLower(name), "/")
	return first == "docs" || first == "doc" || first == "documentation" || first == "guides"
}

func makePackageDocument(dep ingestDependency, source string, data []byte) (PackageDocument, bool) {
	kind := strings.ToLower(path.Ext(source))
	body := normalizeText(string(data))
	if kind == ".html" || kind == ".htm" {
		_, body, _ = ingestHTML(data, dep.name, nil, nil, 0)
	}
	if strings.TrimSpace(body) == "" {
		return PackageDocument{}, false
	}
	if hasClosedFrontmatter([]byte(body)) {
		lines := strings.Split(body, "\n")
		if end := frontmatterEnd(lines); end >= 0 {
			body = strings.Join(lines[end+1:], "\n")
		}
	}
	return PackageDocument{
		Package: dep.name, Version: dep.version, Ecosystem: dep.ecosystem, SourcePath: source,
		Markdown: ingestMarkdown(body, "package", dep.name, "version", dep.version, "ecosystem", dep.ecosystem),
	}, true
}

func readIngestPackageFile(files fs.FS, name string) ([]byte, error) {
	info, err := fs.Stat(files, name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > ingestPageBytes {
		return nil, fmt.Errorf("rag: unsupported package file type or size: %s", name)
	}
	file, err := files.Open(name)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, ingestPageBytes+1))
	if len(data) > ingestPageBytes {
		return nil, fmt.Errorf("rag: package file exceeds byte limit: %s", name)
	}
	return data, err
}
