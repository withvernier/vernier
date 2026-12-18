package agentcli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func setupPolyglotCodeRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeRepoFiles(t, root, polyglotSpecFixtures())
	writeRepoFiles(t, root, polyglotSourceFixtures())
	return root
}

func writeRepoFiles(t *testing.T, root string, files map[string]string) {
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

func polyglotSpecFixtures() map[string]string {
	return map[string]string{
		"openspec/architecture.yaml": `system: {id: demo, name: Demo}
containers:
  - {id: backend, name: Backend}
  - {id: frontend, name: Frontend}
components:
  - id: billing-go
    name: Go Billing Engine
    container: backend
    code: [internal/billing]
    capabilities: [billing-core]
  - id: orders-java
    name: Spring Orders Service
    container: backend
    code: [service/src/main/java]
    capabilities: [orders-api]
  - id: web-ui
    name: React UI
    container: frontend
    code: [web/src]
    capabilities: [orders-api]
relations:
  - {from: web-ui, to: orders-java, label: HTTP API}
  - {from: orders-java, to: billing-go, label: Billing events}
traces: []
`,
		"openspec/specs/billing-core/spec.md": "# Billing Core\n\n## Requirements\n\n### Requirement: Calculate invoice total\nWhen calculating total, the system SHALL sum items.\n\n#### Scenario: Positive invoice\n- WHEN invoice is valid\n- THEN total is positive\n",
		"openspec/specs/orders-api/spec.md":   "# Orders API\n\n## Requirements\n\n### Requirement: Fetch orders\nWhen fetching orders, the system SHALL return order list.\n\n#### Scenario: Non-empty orders\n- WHEN orders exist\n- THEN list is returned\n",
		"docs/adr/ADR-0001-orders-spring.md": `---
status: accepted
affects_c4: [orders-java, web-ui]
capabilities: [orders-api]
---

# ADR-0001: Orders Spring Architecture

## Decision
Use Spring Boot 3 / Java 21 records for Orders API.
`,
	}
}

func polyglotSourceFixtures() map[string]string {
	return map[string]string{
		"internal/billing/invoice.go": `package billing

type Invoice struct {
	ID string
}

func CalculateTotal(inv Invoice) int {
	return len(inv.ID)
}
`,
		"internal/billing/invoice_test.go": `package billing

import "testing"

func TestCalculateTotal(t *testing.T) {
	if CalculateTotal(Invoice{ID: "INV-1"}) == 0 {
		t.Fatal("expected non-zero")
	}
}
`,
		"service/src/main/java/ru/OrderService.java": `package ru.demo.orders;

import org.springframework.stereotype.Service;

@Service
public class OrderService {
    public record OrderView(String id, long amount) {}

    public OrderView loadOrder(String id) {
        return new OrderView(id, 42);
    }
}
`,
		"service/src/main/java/ru/OrderController.java": `package ru.demo.orders;

import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.RestController;
import org.springframework.kafka.annotation.KafkaListener;

@RestController
public class OrderController {
    private final OrderService service;

    public OrderController(OrderService service) {
        this.service = service;
    }

    @GetMapping("/api/orders")
    public OrderService.OrderView getOrder(String id) {
        return service.loadOrder(id);
    }

    @KafkaListener(topics = "orders.events")
    public void onOrderEvent(String payload) {}
}
`,
		"service/src/test/java/ru/OrderServiceTest.java": `package ru.demo.orders;

class OrderServiceTest {
    void loadsOrder() {
        new OrderService().loadOrder("1");
    }
}
`,
		"web/src/api/orders.ts": `export interface OrderDto {
  id: string;
}

export function fetchOrders(): OrderDto[] {
  return [];
}
`,
		"web/src/components/OrderPanel.tsx": `import { fetchOrders, OrderDto } from "../api/orders";

export function OrderPanel() {
  const list: OrderDto[] = fetchOrders();
  return <section>{list.length}</section>;
}
`,
	}
}

func runCodeCLI(t *testing.T, args ...string) map[string]any {
	t.Helper()
	var out bytes.Buffer
	fullArgs := append([]string{"agent", "code"}, args...)
	if err := RunAgent(t.Context(), "vrn", fullArgs, strings.NewReader(""), &out); err != nil {
		t.Fatalf("vrn %v failed: %v\noutput: %s", fullArgs, err, out.String())
	}
	var decoded map[string]any
	if err := json.Unmarshal(out.Bytes(), &decoded); err != nil {
		t.Fatalf("unmarshal output of %v: %v\nraw: %s", fullArgs, err, out.String())
	}
	return decoded
}

func TestCodeCLIMapOutlineRefsAndImpactPolyglot(t *testing.T) {
	root := setupPolyglotCodeRepo(t)

	// 1. Help exits 0.
	var helpOut bytes.Buffer
	if err := RunAgent(t.Context(), "vrn", []string{"agent", "code", "--help"}, strings.NewReader(""), &helpOut); err != nil {
		t.Fatalf("vrn agent code --help failed: %v", err)
	}
	if !strings.Contains(helpOut.String(), "vrn agent code map") || !strings.Contains(helpOut.String(), "impact") {
		t.Fatalf("unexpected code help output:\n%s", helpOut.String())
	}

	// 2. code map across Go, Java 21 (Spring), TS/TSX with C4 grouping.
	mapRes := runCodeCLI(t, "map", "-dir", root, "-budget", "8192")
	mapText, _ := mapRes["text"].(string)
	for _, token := range []string{"internal/billing/invoice.go", "OrderController.java", "@RestController", "@KafkaListener", "OrderPanel.tsx", "c4=orders-java", "c4=billing-go", "c4=web-ui"} {
		if !strings.Contains(mapText, token) {
			t.Errorf("code map text missing %q:\n%s", token, mapText)
		}
	}

	// 3. code outline on Go, Java 21 Spring, TSX, and directory.
	javaOl := runCodeCLI(t, "outline", "service/src/main/java/ru/OrderController.java", "-dir", root)
	javaText, _ := javaOl["text"].(string)
	if !strings.Contains(javaText, "@RestController") || !strings.Contains(javaText, "@GetMapping") || !strings.Contains(javaText, "@KafkaListener") {
		t.Errorf("java outline missing Spring annotations:\n%s", javaText)
	}

	goOl := runCodeCLI(t, "outline", "internal/billing/invoice.go", "-dir", root)
	if goOl["package"] != "billing" || !strings.Contains(goOl["text"].(string), "CalculateTotal") {
		t.Errorf("unexpected go outline: %+v", goOl)
	}

	tsxOl := runCodeCLI(t, "outline", "web/src/components/OrderPanel.tsx", "-dir", root)
	if tsxOl["language"] != "tsx" || !strings.Contains(tsxOl["text"].(string), "OrderPanel") {
		t.Errorf("unexpected tsx outline: %+v", tsxOl)
	}

	dirOl := runCodeCLI(t, "outline", "web/src", "-dir", root)
	if cnt, _ := dirOl["count"].(float64); int(cnt) != 2 {
		t.Errorf("expected 2 files in web/src outline, got %v", dirOl["count"])
	}

	// 4. code refs across Go, Java 21, TS/TSX.
	javaRefs := runCodeCLI(t, "refs", "OrderService", "-dir", root)
	if tot, _ := javaRefs["total"].(float64); int(tot) < 3 {
		t.Errorf("expected >=3 refs for OrderService, got %+v", javaRefs)
	}

	tsRefs := runCodeCLI(t, "refs", "fetchOrders", "-dir", root)
	if tot, _ := tsRefs["total"].(float64); int(tot) < 2 {
		t.Errorf("expected >=2 refs for fetchOrders, got %+v", tsRefs)
	}

	goRefs := runCodeCLI(t, "refs", "CalculateTotal", "-dir", root)
	if tot, _ := goRefs["total"].(float64); int(tot) < 2 {
		t.Errorf("expected >=2 refs for CalculateTotal, got %+v", goRefs)
	}

	// 5. code impact with C4, OpenSpec, ADR, and active task collision detection.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/state" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"project": "demo",
			"data": map[string]any{
				"rev": 5,
				"tasks": []any{
					map[string]any{
						"id":   "VRN-99",
						"runs": []any{map[string]any{"id": 1, "part": "R1"}},
						"parts": []any{
							map[string]any{"key": "R1", "paths": []string{"service/src/main/java/ru/OrderController.java"}},
						},
					},
				},
			},
		})
	}))
	defer srv.Close()
	t.Setenv("VRN_PORT", strings.TrimPrefix(srv.URL, "http://127.0.0.1:"))

	impactRes := runCodeCLI(t, "impact", "service/src/main/java/ru/OrderService.java", "-dir", root)
	rawImpact, _ := json.Marshal(impactRes)
	impactJSON := string(rawImpact)
	for _, want := range []string{"orders-java", "orders-api", "ADR-0001", "web-ui", "billing-go", "OrderController.java", "VRN-99", "active_task_collisions", "collision_free_paths"} {
		if !strings.Contains(impactJSON, want) {
			t.Errorf("code impact missing %q in:\n%s", want, impactJSON)
		}
	}
}

func TestCodeCLICoverage(t *testing.T) {
	root := t.TempDir()
	writeRepoFiles(t, root, map[string]string{
		"src/source.ts":                "export function example() { return 1; }",
		"src/source.test.ts":           "example();",
		"web/src/api/generated/sdk.ts": "export const sdk = {};",
	})
	for _, tc := range []struct {
		args      []string
		indexed   float64
		truncated bool
	}{
		{[]string{"map", "-budget", "1"}, 1, true},
		{[]string{"refs", "example"}, 2, false},
		{[]string{"impact", "src/source.ts"}, 2, false},
	} {
		out := runCodeCLI(t, append(tc.args, "-dir", root)...)
		c, ok := out["coverage"].(map[string]any)
		if !ok || c["state"] != "observed" || c["indexed_files"] != tc.indexed || c["excluded_generated"] != float64(1) ||
			c["walk_incomplete"] != false || c["output_truncated"] != tc.truncated {
			t.Errorf("%v returned unexpected coverage: %v", tc.args, out["coverage"])
		}
	}
	broken := t.TempDir()
	writeRepoFiles(t, broken, map[string]string{"partial.ts": "export function {"})
	for _, args := range [][]string{{"map"}, {"refs", "absent"}, {"impact", "absent"}} {
		out := runCodeCLI(t, append(args, "-dir", broken)...)
		c := out["coverage"].(map[string]any)
		reasons, ok := c["reasons"].([]any)
		if c["state"] != "unknown" || !ok || len(reasons) != 1 || reasons[0] != "parse_error" {
			t.Errorf("%v returned unexpected coverage: %v", args, c)
		}
	}
}
