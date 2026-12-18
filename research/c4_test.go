package research

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func runResearchGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", append([]string{
		"-C", dir,
		"-c", "core.hooksPath=/dev/null",
		"-c", "commit.gpgSign=false",
		"-c", "user.name=Test User",
		"-c", "user.email=test@example.invalid",
	}, args...)...)
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + os.Getenv("HOME"),
		"LC_ALL=C",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_NO_LAZY_FETCH=1",
	}
	data, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s: %v\n%s", args, dir, err, string(data))
	}
	return strings.TrimSuffix(string(data), "\n")
}

func writeResearchFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", rel, err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}
}

func initSyntheticRepo(t *testing.T, root, name string) string {
	t.Helper()
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	runResearchGit(t, dir, "init", "--template=", "-b", "main")
	return dir
}

func commitSyntheticFiles(t *testing.T, dir, msg string, files map[string]string) string {
	t.Helper()
	writeResearchFiles(t, dir, files)
	runResearchGit(t, dir, "add", "-A")
	runResearchGit(t, dir, "commit", "-m", msg)
	return runResearchGit(t, dir, "rev-parse", "HEAD")
}

type syntheticC4Fixture struct {
	root        string
	archBase    string
	archNewer   string
	specsRest   string
	specsLatest string
	gatewayRev  string
	harnessRev1 string
	harnessRev2 string
}

const (
	syntheticJavaBase = "order-gateway-service/src/"
	syntheticJavaPkg  = "/java/com/acme/orders/gateway/"
)

func setupSyntheticC4Fixture(t *testing.T) syntheticC4Fixture {
	t.Helper()
	root := t.TempDir()

	specsDir := initSyntheticRepo(t, root, "specs")
	archDir := initSyntheticRepo(t, root, "architecture")
	gatewayDir := initSyntheticRepo(t, root, "order-gateway")
	harnessDir := initSyntheticRepo(t, root, "harness")

	archBase := commitSyntheticFiles(t, archDir, "baseline adr set", map[string]string{
		"adr/001-overview.md":     "# Overview\n",
		"adr/002-context.md":      "# Context\n",
		"adr/002-context.puml":    "@startuml\nA -> B\n@enduml\n",
		"adr/002-context.png":     "png-v1",
		"adr/003-deployment.puml": "@startuml\nNode -> DB\n@enduml\n",
	})
	archNewer := commitSyntheticFiles(t, archDir, "update adr diagrams", map[string]string{
		"adr/002-context.md":   "# Context v2\n",
		"adr/002-context.puml": "@startuml\nA -> B : updated\n@enduml\n",
		"adr/002-context.png":  "png-v2",
	})

	specsRest := commitSyntheticFiles(t, specsDir, "add rest contract", map[string]string{
		"ORD-168/contracts/REST-order-transform.md": "# REST Order Transform Contract\n",
	})
	specsLatest := commitSyntheticFiles(t, specsDir, "copy baseline adrs", map[string]string{
		"ORD-169/ADR/001-overview.md":     "# Overview\n",
		"ORD-169/ADR/002-context.md":      "# Context\n",
		"ORD-169/ADR/002-context.puml":    "@startuml\nA -> B\n@enduml\n",
		"ORD-169/ADR/002-context.png":     "png-v1",
		"ORD-169/ADR/003-deployment.puml": "@startuml\nNode -> DB\n@enduml\n",
		"ORD-169/ADR/local-notes.md":      "# Extra local note\n",
	})

	gatewayRev := commitSyntheticFiles(t, gatewayDir, "add rest export endpoints", map[string]string{
		syntheticJavaBase + "main" + syntheticJavaPkg + "api/export/OrderExportController.java":                 "package com.acme.orders.gateway.api.export;\nclass OrderExportController { void handle(String accept) { ExportRepresentation.negotiate(accept); } }\n",
		syntheticJavaBase + "main" + syntheticJavaPkg + "api/export/ExportRepresentation.java":                  "package com.acme.orders.gateway.api.export;\nclass ExportRepresentation { static String negotiate(String accept) { return ExportXml.answer(accept); } }\n",
		syntheticJavaBase + "main" + syntheticJavaPkg + "api/export/ExportXml.java":                             "package com.acme.orders.gateway.api.export;\nclass ExportXml { static final String ANSWER_ROOT = \"ORDER_RESPONSE\"; static String answer(String s) { return s; } }\n",
		syntheticJavaBase + "main" + syntheticJavaPkg + "integration/kafka/rest/ExportBridgeConfig.java":        "package com.acme.orders.gateway.integration.kafka.rest;\nclass ExportBridgeConfig { Object bridge() { return new ExportBridge(); } }\n",
		syntheticJavaBase + "test" + syntheticJavaPkg + "integration/kafka/rest/OrderExportControllerXmlTest.java": "package com.acme.orders.gateway.integration.kafka.rest;\nclass OrderExportControllerXmlTest { void answersTextXmlWhenOnlyItIsAccepted() {} }\n",
	})

	harnessRev1 := commitSyntheticFiles(t, harnessDir, "multi-package change", map[string]string{
		"cmd/agent/main.go":      "package main\n",
		"internal/desk/app.go":   "package desk\n",
		"internal/store/db.go":   "package store\n",
		"internal/store/rows.go": "package store\n",
		"docs/readme.md":         "# ignored\n",
	})
	harnessRev2 := commitSyntheticFiles(t, harnessDir, "single-package change", map[string]string{
		"internal/desk/app.go": "package desk\n// updated\n",
	})

	return syntheticC4Fixture{
		root:        root,
		archBase:    archBase,
		archNewer:   archNewer,
		specsRest:   specsRest,
		specsLatest: specsLatest,
		gatewayRev:  gatewayRev,
		harnessRev1: harnessRev1,
		harnessRev2: harnessRev2,
	}
}

// TestC4Sources compares pinned Git objects on synthetic repositories without external workspace dependencies.
func TestC4Sources(t *testing.T) {
	t.Parallel()
	fx := setupSyntheticC4Fixture(t)

	git := func(repo string, args ...string) string {
		t.Helper()
		return runResearchGit(t, filepath.Join(fx.root, repo), args...)
	}

	tree := func(repo, rev, prefix string) map[string]string {
		t.Helper()
		files := map[string]string{}
		for _, line := range strings.Split(git(repo, "ls-tree", "-rz", rev, "--", prefix), "\x00") {
			if line == "" {
				continue
			}
			head, path, ok := strings.Cut(line, "\t")
			fields := strings.Fields(head)
			if !ok || len(fields) != 3 || !strings.HasPrefix(path, prefix) {
				t.Fatal("unexpected tree entry")
			}
			if fields[1] == "blob" {
				files[strings.TrimPrefix(path, prefix)] = fields[2]
			}
		}
		return files
	}

	t.Run("ADRComparison", func(t *testing.T) {
		copyFiles := tree("specs", fx.specsLatest, "ORD-169/ADR/")
		old := tree("architecture", fx.archBase, "adr/")
		newer := tree("architecture", fx.archNewer, "adr/")
		var same, extra, changedMD, changedPUML, changedPNG int
		for path, hash := range copyFiles {
			if old[path] == "" {
				extra++
				continue
			}
			if old[path] != hash || newer[path] == "" {
				t.Fatal("different baseline or missing file")
			}
			same++
			if newer[path] == hash {
				continue
			}
			switch filepath.Ext(path) {
			case ".md":
				changedMD++
			case ".puml":
				changedPUML++
			case ".png":
				changedPNG++
			default:
				t.Fatal("unexpected format")
			}
		}
		if same != 5 || extra != 1 || changedMD != 1 || changedPUML != 1 || changedPNG != 1 {
			t.Errorf("unexpected ADR comparison: same=%d extra=%d md=%d puml=%d png=%d", same, extra, changedMD, changedPUML, changedPNG)
		}
	})

	t.Run("RESTContractMarkers", func(t *testing.T) {
		const path = ":ORD-168/contracts/REST-order-transform.md"
		if git("specs", "rev-parse", fx.specsRest+path) != git("specs", "rev-parse", fx.specsLatest+path) {
			t.Fatal("different REST documents")
		}
		git("specs", "merge-base", "--is-ancestor", fx.specsRest, fx.specsLatest)
		for file, marker := range map[string]string{
			"main" + syntheticJavaPkg + "api/export/OrderExportController.java":                 "ExportRepresentation.negotiate(accept)",
			"main" + syntheticJavaPkg + "api/export/ExportRepresentation.java":                  "ExportXml.answer(",
			"main" + syntheticJavaPkg + "api/export/ExportXml.java":                             "ANSWER_ROOT = \"ORDER_RESPONSE\"",
			"main" + syntheticJavaPkg + "integration/kafka/rest/ExportBridgeConfig.java":        "new ExportBridge(",
			"test" + syntheticJavaPkg + "integration/kafka/rest/OrderExportControllerXmlTest.java": "answersTextXmlWhenOnlyItIsAccepted",
		} {
			if !strings.Contains(git("order-gateway", "show", fx.gatewayRev+":"+syntheticJavaBase+file), marker) {
				t.Errorf("missing marker in %s", file)
			}
		}
	})

	t.Run("PackageGroupDiff", func(t *testing.T) {
		for rev, want := range map[string]int{fx.harnessRev1: 3, fx.harnessRev2: 1} {
			files := git("harness", "diff-tree", "--no-commit-id", "-r", "--name-only", "--root", rev, "--", "cmd", "internal")
			groups := map[string]bool{}
			for _, f := range strings.Split(files, "\n") {
				if parts := strings.Split(f, "/"); len(parts) >= 3 && strings.HasSuffix(f, ".go") {
					groups[parts[0]+"/"+parts[1]] = true
				}
			}
			if len(groups) != want {
				t.Errorf("%s: Go path groups=%d, want %d", rev, len(groups), want)
			}
		}
	})
}
