package langast

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func writeFixtureFiles(t *testing.T, root string, files map[string]string) {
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

func TestOutlinePolyglotGoJavaSpringAndTSX(t *testing.T) {
	t.Parallel()

	goSrc := `package billing

import "context"

type Invoice struct {
	ID string
}

type Processor interface {
	Charge(ctx context.Context, inv Invoice) error
}

func (i Invoice) Validate() bool {
	return i.ID != ""
}

func NewInvoice(id string) Invoice {
	return Invoice{ID: id}
}
`
	goOut, err := OutlineFile("internal/billing/invoice.go", []byte(goSrc))
	if err != nil {
		t.Fatalf("OutlineFile Go: %v", err)
	}
	if goOut.Package != "billing" || len(goOut.Imports) != 1 || goOut.Imports[0] != "context" {
		t.Fatalf("unexpected Go header: %+v", goOut)
	}
	if len(goOut.Symbols) != 3 {
		t.Fatalf("expected 3 top-level Go symbols, got %d: %+v", len(goOut.Symbols), goOut.Symbols)
	}
	if goOut.Symbols[0].Name != "Invoice" || len(goOut.Symbols[0].Children) != 1 || goOut.Symbols[0].Children[0].Qualified != "Invoice.Validate" {
		t.Fatalf("expected Invoice with Validate child method, got %+v", goOut.Symbols[0])
	}
	if txt := FormatOutlineText(goOut); !strings.Contains(txt, "L5-L7") || !strings.Contains(txt, "NewInvoice") {
		t.Fatalf("unexpected Go outline text:\n%s", txt)
	}

	javaSrc := `package com.acme.orders.api;

import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.RestController;
import org.springframework.kafka.annotation.KafkaListener;

@RestController
public class OrderController {
    public record OrderDto(String id, long amount) {
        public OrderDto {
            if (id == null) throw new IllegalArgumentException();
        }
    }

    public enum Status { OPEN, CLOSED }

    @GetMapping("/api/v1/orders")
    public OrderDto latest() {
        return new OrderDto("1", 100);
    }

    @KafkaListener(topics = "orders.events")
    public void onEvent(String payload) {}
}
`
	javaOut, err := OutlineFile("service/src/main/java/ru/OrderController.java", []byte(javaSrc))
	if err != nil {
		t.Fatalf("OutlineFile Java: %v", err)
	}
	if javaOut.Package != "com.acme.orders.api" || len(javaOut.Imports) != 3 {
		t.Fatalf("unexpected Java header: %+v", javaOut)
	}
	for _, wantAnn := range []string{"@RestController", "@GetMapping", "@KafkaListener"} {
		if !slices.Contains(javaOut.Annotations, wantAnn) {
			t.Errorf("Java annotations %v missing %q", javaOut.Annotations, wantAnn)
		}
	}
	if len(javaOut.Symbols) != 1 || javaOut.Symbols[0].Name != "OrderController" || len(javaOut.Symbols[0].Children) < 4 {
		t.Fatalf("expected OrderController with record/enum/methods, got %+v", javaOut.Symbols)
	}
	if txt := FormatOutlineText(javaOut); !strings.Contains(txt, "@RestController") || !strings.Contains(txt, "@KafkaListener") {
		t.Fatalf("expected Spring annotations in Java outline text:\n%s", txt)
	}

	tsxSrc := `import React from "react";
import { fetchOrders } from "../api/orders";

export interface OrderCardProps {
  title: string;
}

export const OrderBadge = ({ label }: { label: string }) => <span>{label}</span>;

export function OrderCard(props: OrderCardProps) {
  return <div>{props.title}</div>;
}
`
	tsxOut, err := OutlineFile("web/src/components/OrderCard.tsx", []byte(tsxSrc))
	if err != nil {
		t.Fatalf("OutlineFile TSX: %v", err)
	}
	if len(tsxOut.Imports) != 2 || !slices.Contains(tsxOut.Imports, "../api/orders") {
		t.Fatalf("unexpected TSX imports: %+v", tsxOut.Imports)
	}
	var names []string
	for _, s := range tsxOut.Symbols {
		names = append(names, s.Name+":"+s.Kind)
	}
	for _, want := range []string{"OrderCardProps:interface", "OrderBadge:func", "OrderCard:func"} {
		if !slices.Contains(names, want) {
			t.Errorf("TSX symbols %v missing %q", names, want)
		}
	}
}

func buildPolyglotFixtureRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeFixtureFiles(t, root, map[string]string{
		"go.mod": "module demo\n",
		"internal/billing/invoice.go": `package billing
type Invoice struct { ID string }
func CalculateTotal(inv Invoice) int { return len(inv.ID) }
`,
		"internal/billing/invoice_test.go": `package billing
import "testing"
func TestCalculateTotal(t *testing.T) {
	_ = CalculateTotal(Invoice{ID: "A1"})
}
`,
		"internal/api/handler.go": `package api
import "demo/internal/billing"
// CalculateTotal in comment must not count as a reference.
func Handle() int {
	return billing.CalculateTotal(billing.Invoice{ID: "B2"})
}
`,
		"service/src/main/java/ru/ProfileCompiler.java": `package ru.demo;
import org.springframework.stereotype.Service;
@Service
public class ProfileCompiler {
    public record CompiledRule(String target) {}
    public CompiledRule compile(String yaml) { return new CompiledRule(yaml); }
}
`,
		"service/src/main/java/ru/ProfileController.java": `package ru.demo;
import org.springframework.web.bind.annotation.RestController;
@RestController
public class ProfileController {
    private final ProfileCompiler compiler;
    public ProfileController(ProfileCompiler compiler) { this.compiler = compiler; }
    public ProfileCompiler.CompiledRule run(String y) { return compiler.compile(y); }
}
`,
		"service/src/test/java/ru/ProfileCompilerTest.java": `package ru.demo;
class ProfileCompilerTest {
    void compiles() { new ProfileCompiler().compile("a"); }
}
`,
		"web/src/api/orders.ts": `export interface OrderItem { id: string; }
export function fetchOrders(): OrderItem[] { return []; }
`,
		"web/src/components/OrderList.tsx": `import { fetchOrders, OrderItem } from "../api/orders";
export function OrderList() {
  const items: OrderItem[] = fetchOrders();
  return <div>{items.length}</div>;
}
`,
	})
	return root
}

func TestBuildRepoMapPolyglot(t *testing.T) {
	t.Parallel()
	root := buildPolyglotFixtureRepo(t)

	rm, err := BuildRepoMap(root, RepoMapOptions{
		Budget: 8192,
		ComponentResolver: func(rel string) string {
			switch {
			case strings.HasPrefix(rel, "internal/"):
				return "go-core"
			case strings.HasPrefix(rel, "service/"):
				return "java-svc"
			case strings.HasPrefix(rel, "web/"):
				return "ui"
			default:
				return ""
			}
		},
	})
	if err != nil {
		t.Fatalf("BuildRepoMap: %v", err)
	}
	if rm.TotalFiles != 6 || rm.IncludedFiles != 6 {
		t.Fatalf("expected 6 non-test files in RepoMap, got total=%d included=%d", rm.TotalFiles, rm.IncludedFiles)
	}
	if rm.Languages["go"] != 2 || rm.Languages["java"] != 2 || rm.Languages["ts"] != 1 || rm.Languages["tsx"] != 1 {
		t.Fatalf("unexpected language breakdown: %+v", rm.Languages)
	}
	if len(rm.ByComponent["java-svc"]) != 2 || len(rm.ByComponent["go-core"]) != 2 || len(rm.ByComponent["ui"]) != 2 {
		t.Fatalf("unexpected C4 component grouping: %+v", rm.ByComponent)
	}
	if !strings.Contains(rm.Text, "@Service") || !strings.Contains(rm.Text, "@RestController") || !strings.Contains(rm.Text, "c4=java-svc") {
		t.Fatalf("RepoMap text missing annotations/C4 tags:\n%s", rm.Text)
	}

	smallMap, err := BuildRepoMap(root, RepoMapOptions{Budget: 160})
	if err != nil {
		t.Fatalf("BuildRepoMap small budget: %v", err)
	}
	if !smallMap.Truncated || smallMap.IncludedFiles >= smallMap.TotalFiles {
		t.Fatalf("expected truncated RepoMap under tight budget, got truncated=%v included=%d/%d", smallMap.Truncated, smallMap.IncludedFiles, smallMap.TotalFiles)
	}
}

func TestFindRefsAndImpactPolyglot(t *testing.T) {
	t.Parallel()
	root := buildPolyglotFixtureRepo(t)

	goRefs, err := FindRefs(root, "CalculateTotal", "", 50)
	if err != nil {
		t.Fatalf("FindRefs Go: %v", err)
	}
	if len(goRefs.Definitions) != 1 || goRefs.Definitions[0].Path != "internal/billing/invoice.go" {
		t.Fatalf("unexpected Go definitions: %+v", goRefs.Definitions)
	}
	if len(goRefs.References) != 2 {
		t.Fatalf("expected exactly 2 Go references (handler + test, excluding comment), got %d: %+v", len(goRefs.References), goRefs.References)
	}

	javaRefs, err := FindRefs(root, "ProfileCompiler", "", 50)
	if err != nil {
		t.Fatalf("FindRefs Java: %v", err)
	}
	if len(javaRefs.Definitions) != 1 || len(javaRefs.References) < 3 {
		t.Fatalf("unexpected Java refs: defs=%+v refs=%+v", javaRefs.Definitions, javaRefs.References)
	}

	tsRefs, err := FindRefs(root, "fetchOrders", "", 50)
	if err != nil {
		t.Fatalf("FindRefs TS: %v", err)
	}
	if len(tsRefs.Definitions) != 1 || len(tsRefs.References) < 2 {
		t.Fatalf("unexpected TS refs: defs=%+v refs=%+v", tsRefs.Definitions, tsRefs.References)
	}

	goImpact, err := AnalyzeImpact(root, []string{"internal/billing/invoice.go"})
	if err != nil {
		t.Fatalf("AnalyzeImpact Go: %v", err)
	}
	if !slices.Contains(goImpact.RecommendedPaths, "internal/api/handler.go") || !slices.Contains(goImpact.ImpactedTests, "internal/billing/invoice_test.go") {
		t.Fatalf("unexpected Go impact: %+v", goImpact)
	}

	javaImpact, err := AnalyzeImpact(root, []string{"ProfileCompiler"})
	if err != nil {
		t.Fatalf("AnalyzeImpact Java symbol: %v", err)
	}
	if !slices.Contains(javaImpact.RecommendedPaths, "service/src/main/java/ru/ProfileController.java") || !slices.Contains(javaImpact.ImpactedTests, "service/src/test/java/ru/ProfileCompilerTest.java") {
		t.Fatalf("unexpected Java impact: %+v", javaImpact)
	}

	tsImpact, err := AnalyzeImpact(root, []string{"web/src/api/orders.ts"})
	if err != nil {
		t.Fatalf("AnalyzeImpact TS: %v", err)
	}
	if !slices.Contains(tsImpact.RecommendedPaths, "web/src/components/OrderList.tsx") {
		t.Fatalf("unexpected TS impact: %+v", tsImpact)
	}
}
