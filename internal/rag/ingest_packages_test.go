package rag

import (
	"archive/zip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPackageIngestGoAndNPM(t *testing.T) {
	project, cache := t.TempDir(), t.TempDir()
	writePackageIngestFixture(t, project, "go.mod", `module example.test/app
go 1.26
require (
	example.test/Upper v1.2.3
	example.test/old v1.0.0
	example.test/missing v1.0.0
	example.test/indirect v1.0.0 // indirect
)
replace example.test/old => example.test/new v1.5.0
`)
	writePackageIngestFixture(t, cache, "example.test/!upper@v1.2.3/README.md", "---\ntitle: Old metadata\n---\n\n# Go README")
	writePackageIngestFixture(t, cache, "example.test/!upper@v1.2.3/docs/guide.md", "# Go guide\n\nInstall it.")
	writePackageIngestFixture(t, cache, "example.test/!upper@v1.2.3/other/no.md", "# Not documentation")
	writePackageIngestFixture(t, cache, "example.test/new@v1.5.0/README", "# Replacement")
	writePackageIngestFixture(t, cache, "example.test/indirect@v1.0.0/README.md", "# Indirect")
	writePackageIngestFixture(t, project, "package.json", `{
		"dependencies":{"@scope/tool":"^2.0.0","missing":"*","../outside":"*"},
		"devDependencies":{"dev-tool":"*"},
		"optionalDependencies":{"@scope/tool":"^2.0.0"}
	}`)
	writePackageIngestFixture(t, project, "node_modules/.store/tool/package.json", `{"version":"2.3.4"}`)
	writePackageIngestFixture(t, project, "node_modules/.store/tool/README.md", "# npm package")
	writePackageIngestFixture(t, project, "node_modules/dev-tool/package.json", `{"version":"0.4.0"}`)
	writePackageIngestFixture(t, project, "node_modules/dev-tool/CHANGELOG.md", "# npm changelog")
	if err := os.MkdirAll(filepath.Join(project, "node_modules/@scope"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../.store/tool", filepath.Join(project, "node_modules/@scope/tool")); err != nil {
		t.Fatal(err)
	}

	t.Setenv("GOMODCACHE", cache)
	docs, err := IngestPackages(t.Context(), project, PackageIngestOptions{})
	if err != nil {
		t.Fatal(err)
	}
	want := []PackageDocument{
		{Package: "example.test/Upper", Version: "v1.2.3", Ecosystem: "go", Markdown: "# Go README"},
		{Package: "example.test/Upper", Version: "v1.2.3", Ecosystem: "go", Markdown: "# Go guide"},
		{Package: "example.test/old", Version: "v1.5.0", Ecosystem: "go", Markdown: "# Replacement"},
		{Package: "@scope/tool", Version: "2.3.4", Ecosystem: "npm", Markdown: "# npm package"},
		{Package: "dev-tool", Version: "0.4.0", Ecosystem: "npm", Markdown: "# npm changelog"},
	}
	assertPackageIngestDocuments(t, docs, want)
	if strings.Contains(docs[0].Markdown, "Old metadata") {
		t.Fatalf("nested frontmatter: %s", docs[0].Markdown)
	}
}

func TestPackageIngestMavenAndGradle(t *testing.T) {
	project, maven, gradle := t.TempDir(), t.TempDir(), t.TempDir()
	writePackageIngestFixture(t, project, "pom.xml", `<project xmlns="http://maven.apache.org/POM/4.0.0">
		<groupId>example.app</groupId><artifactId>app</artifactId><version>1.0</version>
		<properties><widget.version>2.1.0</widget.version></properties>
		<dependencyManagement><dependencies>
		<dependency><groupId>example.libs</groupId><artifactId>widget</artifactId><version>${widget.version}</version></dependency>
		</dependencies></dependencyManagement>
		<dependencies><dependency><groupId>example.libs</groupId><artifactId>widget</artifactId></dependency></dependencies>
	</project>`)
	writePackageIngestFixture(t, project, "build.gradle", `
		another("example.libs:ignored:1.0")
		dependencies { implementation 'example.libs:gradle-widget:3.0' }
		dependencies {
			// implementation 'example.libs:ignored:1.0'
			testImplementation group: 'example.libs', name: 'test-widget', version: '4.0'
		}`)
	writePackageIngestFixture(t, project, "build.gradle.kts", `dependencies {
		implementation("example.libs:kotlin-widget:5.0")
	}`)
	writePackageIngestArchive(t, maven, "example/libs/widget/2.1.0/widget-2.1.0-javadoc.jar", "example/Widget.html",
		`<nav>Skip</nav><h1>Widget API</h1><pre>new Widget()</pre>`)
	writePackageIngestArchive(t, gradle, "caches/modules-2/files-2.1/example.libs/gradle-widget/3.0/checksum/gradle-widget-3.0-javadoc.jar",
		"example/GradleWidget.html", `<h1>Gradle API</h1>`)
	writePackageIngestArchive(t, maven, "example/libs/test-widget/4.0/test-widget-4.0-sources.jar", "README.md", "# Test widget")
	writePackageIngestFixture(t, maven, "example/libs/kotlin-widget/5.0/docs/setup.md", "# Kotlin DSL")
	writePackageIngestFixture(t, maven, "example/libs/ignored/1.0/README.md", "# Ignored")
	docs, err := IngestPackages(t.Context(), project, PackageIngestOptions{MavenRepository: maven, GradleUserHome: gradle})
	if err != nil {
		t.Fatal(err)
	}
	assertPackageIngestDocuments(t, docs, []PackageDocument{
		{Package: "example.libs:gradle-widget", Version: "3.0", Ecosystem: "gradle", Markdown: "# Gradle API"},
		{Package: "example.libs:kotlin-widget", Version: "5.0", Ecosystem: "gradle", Markdown: "# Kotlin DSL"},
		{Package: "example.libs:test-widget", Version: "4.0", Ecosystem: "gradle", Markdown: "# Test widget"},
		{Package: "example.libs:widget", Version: "2.1.0", Ecosystem: "maven", Markdown: "# Widget API"},
	})
	if strings.Contains(docs[3].Markdown, "Skip") || !strings.Contains(docs[3].Markdown, "```\nnew Widget()\n```") {
		t.Fatalf("unexpected Javadoc: %s", docs[3].Markdown)
	}
}

func TestPackageIngestEmptyAndManifestErrors(t *testing.T) {
	project := t.TempDir()
	if docs, err := IngestPackages(t.Context(), project, PackageIngestOptions{}); err != nil || len(docs) != 0 {
		t.Fatalf("empty project = (%v, %v)", docs, err)
	}
	writePackageIngestFixture(t, project, "package.json", "{broken")
	if _, err := IngestPackages(t.Context(), project, PackageIngestOptions{}); err == nil || !strings.Contains(err.Error(), "parse package.json") {
		t.Fatalf("malformed package manifest error = %v", err)
	}
}

func assertPackageIngestDocuments(t *testing.T, docs, want []PackageDocument) {
	t.Helper()
	if len(docs) != len(want) {
		t.Fatalf("got %d documents, want %d: %+v", len(docs), len(want), docs)
	}
	for i, doc := range docs {
		expected := want[i]
		if doc.Package != expected.Package || doc.Version != expected.Version || doc.Ecosystem != expected.Ecosystem ||
			doc.SourcePath == "" || !strings.Contains(doc.Markdown, expected.Markdown) {
			t.Errorf("document %d = %+v, want %+v", i, doc, expected)
		}
		for key, value := range map[string]string{"package": expected.Package, "version": expected.Version, "ecosystem": expected.Ecosystem} {
			if !strings.HasPrefix(doc.Markdown, "---\n") || !strings.Contains(doc.Markdown, key+": \""+value+"\"\n") {
				t.Errorf("missing frontmatter field %s in %s", key, doc.Markdown)
			}
		}
	}
}

func writePackageIngestFixture(t *testing.T, base, rel, data string) {
	t.Helper()
	name := filepath.Join(base, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

func writePackageIngestArchive(t *testing.T, base, rel, member, body string) {
	t.Helper()
	writePackageIngestFixture(t, base, rel, "")
	file, err := os.OpenFile(filepath.Join(base, filepath.FromSlash(rel)), os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	archive := zip.NewWriter(file)
	entry, err := archive.Create(member)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := entry.Write([]byte(body)); err != nil {
		t.Fatal(err)
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
}
