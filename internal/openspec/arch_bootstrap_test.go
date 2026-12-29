package openspec

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

func writeBootstrapFixture(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", rel, err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}
}

func assertStrictPolicyYAML(t *testing.T, raw string) starterPolicyDoc {
	t.Helper()
	var doc starterPolicyDoc
	dec := yaml.NewDecoder(strings.NewReader(raw))
	dec.KnownFields(true)
	if err := dec.Decode(&doc); err != nil {
		t.Fatalf("decode policy yaml: %v\n%s", err, raw)
	}
	if doc.Version != 1 || doc.Profile != "standard" {
		t.Fatalf("unexpected policy header: %+v", doc)
	}
	for _, r := range doc.DerivedPaths {
		if strings.TrimSpace(r.Regen) == "" || len(r.Paths) == 0 {
			t.Fatalf("invalid derived_paths rule: %+v", r)
		}
		for _, p := range r.Paths {
			if strings.ContainsAny(p, "*?[]") || strings.HasPrefix(p, "/") || strings.Contains(p, "..") {
				t.Fatalf("derived_paths entry %q must be a clean non-glob relative path", p)
			}
		}
	}
	return doc
}

func TestBootstrapArchitectureGoRepo(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeBootstrapFixture(t, dir, map[string]string{
		"go.mod": "module example.com/orders\n\ngo 1.24\n",
		"cmd/server/main.go": `package main

import "example.com/orders/internal/api"

func main() {
	_ = api.HandleOrder("ord-1")
}
`,
		"internal/api/handler.go": `package api

import "example.com/orders/internal/service"

func HandleOrder(id string) string {
	return service.LoadOrder(id)
}
`,
		"internal/service/order.go": `package service

import "example.com/orders/internal/store"

func LoadOrder(id string) string {
	return store.Find(id)
}
`,
		"internal/service/order_test.go": `package service

import "testing"

func TestLoadOrder(t *testing.T) {
	if LoadOrder("1") == "" {
		t.Fatal("empty order")
	}
}
`,
		"internal/store/repo.go": `package store

func Find(id string) string {
	return "order:" + id
}
`,
		"internal/store/repo_test.go": `package store

import "testing"

func TestFind(t *testing.T) {
	if Find("1") != "order:1" {
		t.Fatal("unexpected")
	}
}
`,
		"vendor/ignored/skip.go": "package ignored\nfunc Skip() {}\n",
	})

	res, err := BootstrapArchitecture(dir, BootstrapOptions{})
	if err != nil {
		t.Fatalf("BootstrapArchitecture(Go): %v", err)
	}
	if !slices.Contains(res.Stack.BuildTools, "go") || !slices.Contains(res.Stack.Languages, "go") {
		t.Fatalf("expected go build tool and language, got %+v", res.Stack)
	}

	var decoded Architecture
	if err := decode(res.ArchitectureYAML, &decoded); err != nil {
		t.Fatalf("decode ArchitectureYAML: %v\n%s", err, res.ArchitectureYAML)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := decoded.Validate(root, map[string]bool{"core": true}); err != nil {
		t.Fatalf("Architecture.Validate failed: %v\n%s", err, res.ArchitectureYAML)
	}

	report, err := CheckReflexion(dir, decoded)
	if err != nil {
		t.Fatalf("CheckReflexion failed: %v", err)
	}
	if !report.OK || len(report.Divergences) != 0 || len(report.Absences) != 0 {
		t.Fatalf("expected strict reflexion pass, got ok=%v divergences=%+v absences=%+v", report.OK, report.Divergences, report.Absences)
	}
	if len(report.Convergences) < 3 {
		t.Fatalf("expected >= 3 converged Go import edges, got %+v", report.Convergences)
	}
	if len(decoded.Traces) < 2 {
		t.Fatalf("expected >= 2 verified *_test.go traces, got %+v", decoded.Traces)
	}
	for _, tr := range decoded.Traces {
		if !strings.Contains(tr.Test, "_test.go#Test") {
			t.Fatalf("unexpected Go trace test ref: %+v", tr)
		}
	}

	pol := assertStrictPolicyYAML(t, res.PolicyYAML)
	if !slices.ContainsFunc(pol.DerivedPaths, func(r starterDerivedRule) bool {
		return slices.Contains(r.Paths, "go.sum") && r.Regen == "go mod tidy"
	}) {
		t.Fatalf("expected go.sum derived rule in policy, got %+v", pol.DerivedPaths)
	}
}

func setupJavaSpringBootstrapFixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	var bigJava strings.Builder
	bigJava.WriteString("package com.acme.app.repo;\n\npublic class LegacyLedger {\n")
	for i := range 610 {
		fmt.Fprintf(&bigJava, "    public int line%d() { return %d; }\n", i, i)
	}
	bigJava.WriteString("}\n")

	writeBootstrapFixture(t, dir, map[string]string{
		"gradlew":          "#!/bin/sh\nexit 0\n",
		"build.gradle.kts": "plugins { java }\n",
		"src/main/java/com/acme/app/api/OrderController.java": `package com.acme.app.api;

import com.acme.app.service.OrderService;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.RestController;

@RestController
public class OrderController {
    private final OrderService orderService;

    public OrderController(OrderService orderService) {
        this.orderService = orderService;
    }

    @GetMapping("/orders")
    public String getOrder() {
        return orderService.loadOrder("42");
    }
}
`,
		"src/main/java/com/acme/app/service/OrderService.java": `package com.acme.app.service;

import com.acme.app.repo.OrderRepository;
import org.springframework.stereotype.Service;

@Service
public class OrderService {
    private final OrderRepository repository;

    public OrderService(OrderRepository repository) {
        this.repository = repository;
    }

    public String loadOrder(String id) {
        return repository.findById(id);
    }
}
`,
		"src/main/java/com/acme/app/repo/OrderRepository.java": `package com.acme.app.repo;

public class OrderRepository {
    public String findById(String id) {
        return "order-" + id;
    }
}
`,
		"src/main/java/com/acme/app/repo/LegacyLedger.java": bigJava.String(),
		"src/test/java/com/acme/app/service/OrderServiceTest.java": `package com.acme.app.service;

import org.junit.jupiter.api.Test;

class OrderServiceTest {
    @Test
    void loadsOrderFromRepository() {}
}
`,
		"build/generated/Ignored.java": "package com.acme.app.gen; public class Ignored {}\n",
	})
	return dir
}

func TestBootstrapArchitectureJavaSpringRepo(t *testing.T) {
	t.Parallel()
	dir := setupJavaSpringBootstrapFixture(t)

	res, err := BootstrapArchitecture(dir, BootstrapOptions{})
	if err != nil {
		t.Fatalf("BootstrapArchitecture(Java): %v", err)
	}
	if !slices.Contains(res.Stack.BuildTools, "gradle") || !slices.Contains(res.Stack.Languages, "java") {
		t.Fatalf("expected gradle build tool and java language, got %+v", res.Stack)
	}

	var compIDs []string
	for _, c := range res.Architecture.Components {
		compIDs = append(compIDs, c.ID)
	}
	for _, want := range []string{"api", "repo", "service"} {
		if !slices.Contains(compIDs, want) {
			t.Fatalf("expected stripped Java package component %q in %v", want, compIDs)
		}
	}

	var decoded Architecture
	if err := decode(res.ArchitectureYAML, &decoded); err != nil {
		t.Fatalf("decode ArchitectureYAML: %v\n%s", err, res.ArchitectureYAML)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := decoded.Validate(root, map[string]bool{"core": true}); err != nil {
		t.Fatalf("Architecture.Validate(Java) failed: %v\n%s", err, res.ArchitectureYAML)
	}

	report, err := CheckReflexion(dir, decoded)
	if err != nil {
		t.Fatalf("CheckReflexion(Java) failed: %v", err)
	}
	if !report.OK || len(report.Divergences) != 0 || len(report.Absences) != 0 {
		t.Fatalf("expected strict Java reflexion pass, got ok=%v divergences=%+v absences=%+v", report.OK, report.Divergences, report.Absences)
	}
	if len(report.Convergences) < 2 {
		t.Fatalf("expected >= 2 converged Java import edges (api->service, service->repo), got %+v", report.Convergences)
	}

	pol := assertStrictPolicyYAML(t, res.PolicyYAML)
	if !slices.ContainsFunc(pol.DerivedPaths, func(r starterDerivedRule) bool {
		return slices.Contains(r.Paths, "build/") && strings.Contains(r.Regen, "./gradlew")
	}) {
		t.Fatalf("expected gradlew and build/ in starter policy.yaml, got:\n%s", res.PolicyYAML)
	}

	if len(res.Debt.OversizedFiles) != 1 || res.Debt.OversizedFiles[0].Path != "src/main/java/com/acme/app/repo/LegacyLedger.java" || res.Debt.OversizedFiles[0].Lines <= 600 {
		t.Fatalf("expected LegacyLedger.java (>600 lines) in debt report, got %+v", res.Debt.OversizedFiles)
	}
}

func TestBootstrapArchitectureDetectsCycles(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeBootstrapFixture(t, dir, map[string]string{
		"pyproject.toml":      "[project]\nname = \"demo\"\n",
		"src/alpha/a.py":      "from beta import b\ndef run_a():\n    return b.run_b()\n",
		"src/beta/b.py":       "from alpha import a\ndef run_b():\n    return a.run_a()\n",
		"tests/test_alpha.py": "def test_alpha_runs():\n    assert True\n",
	})

	res, err := BootstrapArchitecture(dir, BootstrapOptions{})
	if err != nil {
		t.Fatalf("BootstrapArchitecture(Python cycle): %v", err)
	}
	if len(res.Debt.Cycles) != 1 || !slices.Equal(res.Debt.Cycles[0], []string{"alpha", "beta"}) {
		t.Fatalf("expected dependency cycle [alpha beta], got %+v", res.Debt.Cycles)
	}
	report, err := CheckReflexion(dir, res.Architecture)
	if err != nil || !report.OK || len(report.Divergences) != 0 {
		t.Fatalf("expected reflexion pass for cyclic repo, err=%v report=%+v", err, report)
	}
}

func runBootstrapGitFixture(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...)
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"LC_ALL=C",
		"HOME=" + os.Getenv("HOME"),
		"GIT_TERMINAL_PROMPT=0",
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, out)
	}
}

func makeLargeJavaSource(pkg, className string, methods int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "package %s;\n\npublic class %s {\n", pkg, className)
	for i := range methods {
		fmt.Fprintf(&b, "    public int method%d() { return %d; }\n", i, i)
	}
	b.WriteString("}\n")
	return b.String()
}

func TestBootstrapArchitectureGitignoreAndToolingFilter(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeBootstrapFixture(t, dir, map[string]string{
		".gitignore":   "notes/\ntools/\n",
		".ctxignore":   "scratch/\n",
		"gradlew":      "#!/bin/sh\nexit 0\n",
		"build.gradle": "plugins { id 'java' }\n",
		"src/main/java/com/acme/app/api/OrderController.java":               "package com.acme.app.api;\nimport com.acme.app.service.OrderService;\npublic class OrderController {\n    private final OrderService service;\n    public OrderController(OrderService service) { this.service = service; }\n    public String getOrder() { return service.loadOrder(\"42\"); }\n}\n",
		"src/main/java/com/acme/app/service/OrderService.java":              "package com.acme.app.service;\nimport com.acme.app.repo.OrderRepository;\npublic class OrderService {\n    private final OrderRepository repo;\n    public OrderService(OrderRepository repo) { this.repo = repo; }\n    public String loadOrder(String id) { return repo.findById(id); }\n}\n",
		"src/main/java/com/acme/app/repo/OrderRepository.java":              "package com.acme.app.repo;\npublic class OrderRepository {\n    public String findById(String id) { return \"order-\" + id; }\n}\n",
		"src/test/java/com/acme/app/service/OrderServiceTest.java":          "package com.acme.app.service;\nimport org.junit.jupiter.api.Test;\nclass OrderServiceTest {\n    @Test\n    void loadsOrder() {}\n}\n",
		".claude/worktrees/agent-1/build.gradle":                            "plugins { id 'java' }\n",
		".claude/worktrees/agent-1/build.gradle.kts":                        "plugins { java }\n",
		".claude/worktrees/agent-1/src/main/java/com/acme/app/dup/Dup.java": "package com.acme.app.dup;\npublic class Dup {}\n",
		".agents/skills/foo/script.py":                                      "def run():\n    return 1\n",
		"_bmad/tool.py":                                                     "def helper():\n    return 2\n",
		"scratch/Tmp.java":                                                  "package com.acme.scratch;\npublic class Tmp {}\n",
		"notes/bench/Bench.java":                                            makeLargeJavaSource("com.acme.notes.bench", "Bench", 620),
		"tools/exp/Bench.java":                                              makeLargeJavaSource("com.acme.tools.exp", "Bench", 620),
		"build/generated/Gen.java":                                          "package com.acme.gen;\npublic class Gen {}\n",
		"generated-sources/Extra.java":                                      "package com.acme.gen;\npublic class Extra {}\n",
	})

	runBootstrapGitFixture(t, dir, "init")
	runBootstrapGitFixture(t, dir, "config", "user.name", "Test User")
	runBootstrapGitFixture(t, dir, "config", "user.email", "test@example.com")
	// Track real sources plus tooling/hidden dirs to verify both gitignore and post-filtering.
	runBootstrapGitFixture(t, dir, "add", ".gitignore", ".ctxignore", "gradlew", "build.gradle", "src", ".claude", ".agents", "_bmad", "scratch")
	runBootstrapGitFixture(t, dir, "commit", "-m", "initial")

	res, err := BootstrapArchitecture(dir, BootstrapOptions{})
	if err != nil {
		t.Fatalf("BootstrapArchitecture(git): %v", err)
	}
	if !slices.Equal(res.Stack.BuildTools, []string{"gradle"}) {
		t.Fatalf("unexpected build tools: %+v", res.Stack.BuildTools)
	}
	if !slices.Equal(res.Stack.Languages, []string{"java"}) {
		t.Fatalf("expected only java language, got %+v", res.Stack.Languages)
	}
	if !slices.Equal(res.Stack.Markers, []string{"build.gradle", "gradlew"}) {
		t.Fatalf("expected only root markers without .claude/worktrees, got %+v", res.Stack.Markers)
	}
	if res.Debt.TotalFiles != 4 || len(res.Debt.OversizedFiles) != 0 {
		t.Fatalf("expected 4 real Java files and 0 oversized, got total=%d oversized=%+v", res.Debt.TotalFiles, res.Debt.OversizedFiles)
	}
	var compIDs []string
	for _, c := range res.Architecture.Components {
		compIDs = append(compIDs, c.ID)
	}
	if !slices.Equal(compIDs, []string{"api", "repo", "service"}) {
		t.Fatalf("expected only [api repo service] components, got %v", compIDs)
	}

	pol := assertStrictPolicyYAML(t, res.PolicyYAML)
	for _, rule := range pol.DerivedPaths {
		for _, p := range rule.Paths {
			if strings.Contains(p, ".claude") || strings.Contains(p, ".agents") || strings.Contains(p, "_bmad") {
				t.Fatalf("derived_paths leaked excluded path %q in:\n%s", p, res.PolicyYAML)
			}
		}
	}

	var decoded Architecture
	if err := decode(res.ArchitectureYAML, &decoded); err != nil {
		t.Fatalf("decode ArchitectureYAML: %v\n%s", err, res.ArchitectureYAML)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := decoded.Validate(root, map[string]bool{"core": true}); err != nil {
		t.Fatalf("Architecture.Validate failed: %v\n%s", err, res.ArchitectureYAML)
	}
	report, err := CheckReflexion(dir, decoded)
	if err != nil || !report.OK || len(report.Divergences) != 0 || len(report.Absences) != 0 {
		t.Fatalf("expected strict reflexion pass, err=%v ok=%v div=%+v abs=%+v", err, report.OK, report.Divergences, report.Absences)
	}
}

func TestBootstrapArchitectureWalkFallbackSkipsHiddenAndToolingDirs(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeBootstrapFixture(t, dir, map[string]string{
		".ctxignore":                      "scratch/\n",
		"go.mod":                          "module example.com/clean\n\ngo 1.24\n",
		"internal/api/handler.go":         "package api\n\nfunc Ping() string { return \"ok\" }\n",
		".claude/worktrees/w1/go.mod":     "module example.com/dup\n",
		".claude/worktrees/w1/pkg/dup.go": "package pkg\nfunc Dup() {}\n",
		".agents/skills/foo/script.py":    "def run():\n    return 1\n",
		".codex/helper.py":                "def codex():\n    return 1\n",
		".github/scripts/check.py":        "def ci():\n    return 1\n",
		"_bmad/tool.py":                   "def bmad():\n    return 1\n",
		"out/gen/gen.go":                  "package gen\nfunc Gen() {}\n",
		"generated-sources/gen.go":        "package gen\nfunc Gen() {}\n",
		"scratch/tmp.go":                  "package scratch\nfunc Tmp() {}\n",
	})

	res, err := BootstrapArchitecture(dir, BootstrapOptions{})
	if err != nil {
		t.Fatalf("BootstrapArchitecture(walk fallback): %v", err)
	}
	if !slices.Equal(res.Stack.Markers, []string{"go.mod"}) {
		t.Fatalf("expected only root go.mod marker, got %+v", res.Stack.Markers)
	}
	if !slices.Equal(res.Stack.Languages, []string{"go"}) {
		t.Fatalf("expected only go language, got %+v", res.Stack.Languages)
	}
	if res.Debt.TotalFiles != 1 {
		t.Fatalf("expected 1 file in walk fallback, got %d", res.Debt.TotalFiles)
	}
	if len(res.Architecture.Components) != 1 || res.Architecture.Components[0].ID != "api" {
		t.Fatalf("expected single api component, got %+v", res.Architecture.Components)
	}
	report, err := CheckReflexion(dir, res.Architecture)
	if err != nil || !report.OK || len(report.Divergences) != 0 || len(report.Absences) != 0 {
		t.Fatalf("expected strict reflexion pass, err=%v report=%+v", err, report)
	}
}
