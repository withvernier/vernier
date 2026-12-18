package agentcli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func setupBootstrapGoRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	writeRepoFiles(t, dir, map[string]string{
		"go.mod": "module example.com/bootdemo\n\ngo 1.24\n",
		"cmd/app/main.go": `package main

import "example.com/bootdemo/internal/engine"

func main() {
	_ = engine.Run()
}
`,
		"internal/engine/engine.go": `package engine

func Run() string {
	return "ok"
}
`,
		"internal/engine/engine_test.go": `package engine

import "testing"

func TestRun(t *testing.T) {
	if Run() != "ok" {
		t.Fatal("unexpected")
	}
}
`,
		"openspec/specs/core/spec.md": "# core Specification\n\n## Purpose\n\nCore engine capability.\n\n## Requirements\n\n### Requirement: Run engine\n\nThe system SHALL execute engine.\n\n#### Scenario: Engine runs\n\n- **WHEN** engine is invoked\n- **THEN** ok is returned\n- Test: `internal/engine/engine_test.go#TestRun`\n",
		"docs/adr/README.md":          "# ADR\n",
	})
	return dir
}

func setupBootstrapJavaRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	writeRepoFiles(t, dir, map[string]string{
		"gradlew":          "#!/bin/sh\nexit 0\n",
		"build.gradle.kts": "plugins { java }\n",
		"src/main/java/com/acme/orders/api/OrderController.java": `package com.acme.orders.api;

import com.acme.orders.service.OrderService;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.RestController;

@RestController
public class OrderController {
    private final OrderService service;
    public OrderController(OrderService service) { this.service = service; }
    @GetMapping("/orders")
    public String list() { return service.load("1"); }
}
`,
		"src/main/java/com/acme/orders/service/OrderService.java": `package com.acme.orders.service;

import com.acme.orders.repo.OrderRepo;
import org.springframework.stereotype.Service;

@Service
public class OrderService {
    private final OrderRepo repo;
    public OrderService(OrderRepo repo) { this.repo = repo; }
    public String load(String id) { return repo.find(id); }
}
`,
		"src/main/java/com/acme/orders/repo/OrderRepo.java": `package com.acme.orders.repo;

public class OrderRepo {
    public String find(String id) { return "ord-" + id; }
}
`,
		"src/test/java/com/acme/orders/service/OrderServiceTest.java": `package com.acme.orders.service;

import org.junit.jupiter.api.Test;

class OrderServiceTest {
    @Test
    void loadsOrder() {}
}
`,
		"openspec/specs/core/spec.md": "# core Specification\n\n## Purpose\n\nOrders service capability.\n\n## Requirements\n\n### Requirement: Load orders\n\nThe system SHALL load orders through service.\n\n#### Scenario: Service loads order\n\n- **WHEN** an order id is requested\n- **THEN** repository returns the order\n- Test: `src/test/java/com/acme/orders/service/OrderServiceTest.java#loadsOrder`\n",
		"docs/adr/README.md":          "# ADR\n",
	})
	return dir
}

func TestArchBootstrap(t *testing.T) {
	t.Parallel()
	dir := setupBootstrapGoRepo(t)
	archPath := filepath.Join(dir, "openspec", "architecture.yaml")
	policyPath := filepath.Join(dir, ".vernier", "policy.yaml")

	t.Run("dry_run_outputs_json_without_writing_files", func(t *testing.T) {
		assertArchBootstrapDryRun(t, dir, archPath, policyPath)
	})
	t.Run("write_creates_valid_files_passing_strict_reflexion", func(t *testing.T) {
		assertArchBootstrapWriteAndReflexion(t, dir, archPath, policyPath)
	})
	t.Run("write_without_force_refuses_overwrite_and_preserves_existing", func(t *testing.T) {
		assertArchBootstrapRefusesOverwrite(t, dir, archPath)
	})
	t.Run("write_with_force_overwrites_existing_files", func(t *testing.T) {
		assertArchBootstrapForceOverwrite(t, dir, archPath)
	})
	t.Run("partial_existing_policy_prevents_writing_architecture", func(t *testing.T) {
		assertArchBootstrapPartialExisting(t)
	})
	t.Run("java21_spring_write_passes_strict_reflexion_and_detects_gradle", func(t *testing.T) {
		assertArchBootstrapJavaSpring(t)
	})
}

func assertArchBootstrapDryRun(t *testing.T, dir, archPath, policyPath string) {
	t.Helper()
	var out bytes.Buffer
	if err := RunAgent(context.Background(), "vrn agent", []string{"arch", "bootstrap", "-dir", dir}, strings.NewReader(""), &out); err != nil {
		t.Fatalf("dry-run arch bootstrap failed: %v\noutput: %s", err, out.String())
	}
	var payload struct {
		Written          bool             `json:"written"`
		ArchitectureYAML string           `json:"architecture_yaml"`
		PolicyYAML       string           `json:"policy_yaml"`
		Stack            map[string]any   `json:"stack"`
		Components       []map[string]any `json:"components"`
		Debt             map[string]any   `json:"debt"`
	}
	if err := json.Unmarshal(out.Bytes(), &payload); err != nil {
		t.Fatalf("invalid dry-run JSON: %v\nraw: %s", err, out.String())
	}
	if payload.Written {
		t.Fatalf("expected written=false on dry-run")
	}
	if !strings.Contains(payload.ArchitectureYAML, "components:") || !strings.Contains(payload.PolicyYAML, "version: 1") {
		t.Fatalf("expected architecture_yaml and policy_yaml in dry-run JSON, got %+v", payload)
	}
	if len(payload.Components) < 2 || payload.Stack == nil || payload.Debt == nil {
		t.Fatalf("expected stack, components, and debt in dry-run JSON, got %+v", payload)
	}
	if _, err := os.Stat(archPath); !os.IsNotExist(err) {
		t.Fatalf("dry-run must not write %s", archPath)
	}
	if _, err := os.Stat(policyPath); !os.IsNotExist(err) {
		t.Fatalf("dry-run must not write %s", policyPath)
	}
}

func assertArchBootstrapWriteAndReflexion(t *testing.T, dir, archPath, policyPath string) {
	t.Helper()
	var out bytes.Buffer
	if err := RunAgent(context.Background(), "vrn agent", []string{"arch", "bootstrap", "-dir", dir, "--write"}, strings.NewReader(""), &out); err != nil {
		t.Fatalf("arch bootstrap --write failed: %v\noutput: %s", err, out.String())
	}
	var payload struct {
		Written bool     `json:"written"`
		Files   []string `json:"files"`
	}
	if err := json.Unmarshal(out.Bytes(), &payload); err != nil {
		t.Fatalf("decode write JSON: %v", err)
	}
	if !payload.Written || len(payload.Files) != 2 {
		t.Fatalf("expected written=true with 2 files, got %+v", payload)
	}
	if _, err := os.Stat(archPath); err != nil {
		t.Fatalf("expected %s to exist: %v", archPath, err)
	}
	if _, err := os.Stat(policyPath); err != nil {
		t.Fatalf("expected %s to exist: %v", policyPath, err)
	}

	var checkOut bytes.Buffer
	if err := RunAgent(context.Background(), "vrn agent", []string{"arch", "check", "-reflexion", "-strict", "-dir", dir}, strings.NewReader(""), &checkOut); err != nil {
		t.Fatalf("arch check -reflexion -strict failed on bootstrapped repo: %v\noutput: %s", err, checkOut.String())
	}
	var checkPayload struct {
		OK bool `json:"ok"`
	}
	if err := json.Unmarshal(checkOut.Bytes(), &checkPayload); err != nil || !checkPayload.OK {
		t.Fatalf("expected strict reflexion ok=true, got %s", checkOut.String())
	}
}

func assertArchBootstrapRefusesOverwrite(t *testing.T, dir, archPath string) {
	t.Helper()
	const sentinel = "# sentinel-must-not-be-overwritten\n"
	if err := os.WriteFile(archPath, []byte(sentinel), 0o644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	err := RunAgent(context.Background(), "vrn agent", []string{"arch", "bootstrap", "-dir", dir, "--write"}, strings.NewReader(""), &out)
	if err == nil {
		t.Fatalf("expected error refusing overwrite without --force, got nil (output=%s)", out.String())
	}
	if !strings.Contains(err.Error(), "--force") {
		t.Fatalf("expected error mentioning --force, got: %v", err)
	}
	got, rerr := os.ReadFile(archPath)
	if rerr != nil {
		t.Fatal(rerr)
	}
	if string(got) != sentinel {
		t.Fatalf("existing architecture.yaml was modified without --force: got %q", string(got))
	}
}

func assertArchBootstrapForceOverwrite(t *testing.T, dir, archPath string) {
	t.Helper()
	var out bytes.Buffer
	if err := RunAgent(context.Background(), "vrn agent", []string{"arch", "bootstrap", "-dir", dir, "--write", "--force"}, strings.NewReader(""), &out); err != nil {
		t.Fatalf("arch bootstrap --write --force failed: %v\noutput: %s", err, out.String())
	}
	got, rerr := os.ReadFile(archPath)
	if rerr != nil {
		t.Fatal(rerr)
	}
	if !strings.Contains(string(got), "components:") {
		t.Fatalf("expected overwritten architecture.yaml with components, got:\n%s", string(got))
	}
}

func assertArchBootstrapPartialExisting(t *testing.T) {
	t.Helper()
	freshDir := setupBootstrapGoRepo(t)
	freshPolicy := filepath.Join(freshDir, ".vernier", "policy.yaml")
	freshArch := filepath.Join(freshDir, "openspec", "architecture.yaml")
	const existingPol = "version: 1\nprofile: strict\n"
	if err := os.MkdirAll(filepath.Dir(freshPolicy), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(freshPolicy, []byte(existingPol), 0o644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := RunAgent(context.Background(), "vrn agent", []string{"arch", "bootstrap", "-dir", freshDir, "--write"}, strings.NewReader(""), &out); err == nil {
		t.Fatalf("expected error when .vernier/policy.yaml already exists without --force")
	}
	if _, err := os.Stat(freshArch); !os.IsNotExist(err) {
		t.Fatalf("must not write %s when policy.yaml already exists without --force", freshArch)
	}
	got, err := os.ReadFile(freshPolicy)
	if err != nil || string(got) != existingPol {
		t.Fatalf("existing policy.yaml must remain untouched, got %q (err=%v)", string(got), err)
	}
}

func assertArchBootstrapJavaSpring(t *testing.T) {
	t.Helper()
	javaDir := setupBootstrapJavaRepo(t)
	var out bytes.Buffer
	if err := RunAgent(context.Background(), "vrn agent", []string{"arch", "bootstrap", "-dir", javaDir, "--write"}, strings.NewReader(""), &out); err != nil {
		t.Fatalf("java arch bootstrap --write failed: %v\noutput: %s", err, out.String())
	}
	var checkOut bytes.Buffer
	if err := RunAgent(context.Background(), "vrn agent", []string{"arch", "check", "-reflexion", "-strict", "-dir", javaDir}, strings.NewReader(""), &checkOut); err != nil {
		t.Fatalf("java arch check -reflexion -strict failed: %v\noutput: %s", err, checkOut.String())
	}
	var checkPayload struct {
		OK                bool `json:"ok"`
		ObservedEdges     int  `json:"observed_edges"`
		ConvergencesCount int  `json:"convergences_count"`
	}
	if err := json.Unmarshal(checkOut.Bytes(), &checkPayload); err != nil || !checkPayload.OK || checkPayload.ObservedEdges < 2 {
		t.Fatalf("expected Java strict reflexion pass with >=2 observed edges, got %s", checkOut.String())
	}
	polBytes, err := os.ReadFile(filepath.Join(javaDir, ".vernier", "policy.yaml"))
	if err != nil {
		t.Fatalf("read java policy.yaml: %v", err)
	}
	if !strings.Contains(string(polBytes), "./gradlew") || !strings.Contains(string(polBytes), "build/") {
		t.Fatalf("expected ./gradlew and build/ in java policy.yaml, got:\n%s", string(polBytes))
	}
}
