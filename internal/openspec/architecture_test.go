package openspec

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

const exampleC4 = `system: {id: project, name: Project}
people: [{id: user, name: User}]
external: [{id: git, name: Git}]
containers: [{id: server, name: Server}]
components:
  - {id: desk, name: Desk, container: server, code: [src], capabilities: [mail]}
relations:
  - {from: user, to: server, label: Reads mail}
  - {from: desk, to: git, label: Reads commits}
traces:
  - {component: desk, file: src/main.go, symbol: read, test: src/main_test.go#TestRead}
`

func sourceFixture(t *testing.T) *os.Root {
	t.Helper()
	dir := t.TempDir()
	for path, body := range map[string]string{
		"src/main.go": `package main
type Desk struct{}
// func missing() {}
func (d Desk) read() {}
`,
		"src/main_test.go": `package main
import tt "testing"
func TestRead(t *tt.T){}
func TestWrong(t *tt.B){}
func TestEmpty(){}
func Testlower(t *tt.T){}
func (d Desk) TestMethod(t *tt.T){}
// func TestComment(t *tt.T){}
`,
		"src-old/main.go": "package main\nfunc read(){}\n",
		"web/test/mail.test.tsx": `import { test } from "bun:test";
// test("old", () => {});
/*
test("comment", () => {});
*/
test.skip("skipped", () => {});
test("read mail", () => {});
test(
  'reply to all',
  () => {}
);
`,
	} {
		file := filepath.Join(dir, path)
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("src", filepath.Join(dir, "alias")); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	return root
}

func TestArchitecture(t *testing.T) {
	root := sourceFixture(t)
	capabilities := map[string]bool{"mail": true}
	var a Architecture
	decoder := yaml.NewDecoder(strings.NewReader(exampleC4))
	decoder.KnownFields(true)
	if err := decoder.Decode(&a); err != nil {
		t.Fatal(err)
	}
	if err := a.Validate(root, capabilities); err != nil {
		t.Fatal(err)
	}
	for _, via := range []string{"", "import", "embed", "http", "runtime", "messaging", "bridge"} {
		t.Run("valid via "+via, func(t *testing.T) {
			raw := exampleC4
			if via != "" {
				raw = strings.Replace(raw, "label: Reads mail", "via: "+via+", label: Reads mail", 1)
			}
			var decoded Architecture
			dec := yaml.NewDecoder(strings.NewReader(raw))
			dec.KnownFields(true)
			if err := dec.Decode(&decoded); err != nil {
				t.Fatalf("decode with via=%q failed: %v", via, err)
			}
			if err := decoded.Validate(root, capabilities); err != nil {
				t.Fatalf("validate with via=%q failed: %v", via, err)
			}
		})
	}
	for label, mutate := range map[string]func(*Architecture){
		"missing system":          func(a *Architecture) { a.System = Entity{} },
		"missing person":          func(a *Architecture) { a.People = nil },
		"missing external system": func(a *Architecture) { a.External = nil },
		"cross-level duplicate":   func(a *Architecture) { a.People[0].ID = a.Components[0].ID },
		"empty name":              func(a *Architecture) { a.System.Name = " " },
		"missing containers":      func(a *Architecture) { a.Containers = nil },
		"empty components":        func(a *Architecture) { a.Components = nil },
		"unknown container":       func(a *Architecture) { a.Components[0].Container = "git" },
		"unknown capability":      func(a *Architecture) { a.Components[0].Capabilities = []string{"unknown"} },
		"empty code":              func(a *Architecture) { a.Components[0].Code = nil },
		"missing path":            func(a *Architecture) { a.Components[0].Code = []string{"src", "missing"} },
		"unknown target":          func(a *Architecture) { a.Relations[0].To = "other" },
		"reflexive relationship":  func(a *Architecture) { a.Relations[0].To = a.Relations[0].From },
		"invalid relation via":    func(a *Architecture) { a.Relations[0].Via = "grpc" },
		"empty relationships":     func(a *Architecture) { a.Relations = nil },
		"empty traces":            func(a *Architecture) { a.Traces = nil },
		"unknown component":       func(a *Architecture) { a.Traces[0].Component = "server" },
		"file outside component":  func(a *Architecture) { a.Traces[0].File = "src-old/main.go" },
		"commented symbol":        func(a *Architecture) { a.Traces[0].Symbol = "missing" },
		"missing test":            func(a *Architecture) { a.Traces[0].Test = "src/main_test.go#TestAbsent" },
		"duplicate trace":         func(a *Architecture) { a.Traces = append(a.Traces, a.Traces[0]) },
	} {
		t.Run(label, func(t *testing.T) {
			var broken Architecture
			if err := yaml.Unmarshal([]byte(exampleC4), &broken); err != nil {
				t.Fatal(err)
			}
			mutate(&broken)
			if err := broken.Validate(root, capabilities); err == nil {
				t.Fatal("invalid manifest accepted")
			}
		})
	}
}

func TestCheckTest(t *testing.T) {
	root := sourceFixture(t)
	for _, ref := range []string{"src/main_test.go#TestRead", "web/test/mail.test.tsx#read mail", "web/test/mail.test.tsx#reply to all"} {
		if err := CheckTest(root, ref); err != nil {
			t.Fatal(err)
		}
	}
	for _, ref := range []string{
		"src/main_test.go", "src/main_test.go#", "src/main.go#read", "src/main_test.go#TestRe",
		"src/main_test.go#TestWrong", "src/main_test.go#TestEmpty", "src/main_test.go#Testlower",
		"src/main_test.go#TestMethod", "src/main_test.go#TestComment",
		"alias/main_test.go#TestRead", "src/../src/main_test.go#TestRead", "/src/main_test.go#TestRead",
		"web/test/mail.test.tsx#read", "web/test/mail.test.tsx#old",
		"web/test/mail.test.tsx#skipped", "web/test/mail.test.tsx#comment",
	} {
		if err := CheckTest(root, ref); err == nil {
			t.Errorf("accepted %q", ref)
		}
	}
}

func TestArchitectureValidateProvidesRemediation(t *testing.T) {
	root := sourceFixture(t)
	capabilities := map[string]bool{"mail": true}

	cases := []struct {
		name       string
		mutate     func(*Architecture)
		wantRuleID string
	}{
		{
			name:       "unknown container",
			mutate:     func(a *Architecture) { a.Components[0].Container = "missing-container" },
			wantRuleID: "arch.unknown-container",
		},
		{
			name:       "invalid relation",
			mutate:     func(a *Architecture) { a.Relations[0].To = "nonexistent" },
			wantRuleID: "arch.invalid-relation",
		},
		{
			name:       "invalid relation via",
			mutate:     func(a *Architecture) { a.Relations[0].Via = "soap" },
			wantRuleID: "arch.invalid-relation-via",
		},
		{
			name:       "missing trace test",
			mutate:     func(a *Architecture) { a.Traces[0].Test = "src/main_test.go#TestAbsent" },
			wantRuleID: "arch.missing-trace-test",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var broken Architecture
			if err := yaml.Unmarshal([]byte(exampleC4), &broken); err != nil {
				t.Fatal(err)
			}
			tc.mutate(&broken)
			err := broken.Validate(root, capabilities)
			if err == nil {
				t.Fatal("expected validation error")
			}
			rem, ok := ExtractRemediation(err)
			if !ok || rem == nil {
				t.Fatalf("expected structured Remediation on Architecture.Validate error, got %T: %v", err, err)
			}
			if rem.RuleID != tc.wantRuleID {
				t.Fatalf("RuleID = %q, want %q", rem.RuleID, tc.wantRuleID)
			}
			if rem.Violation == "" || rem.AllowedBoundary == "" || rem.RemediationHint == "" || rem.NextCmd != "vrn agent arch check" {
				t.Fatalf("incomplete remediation metadata: %+v", rem)
			}
		})
	}
}

func TestArchitecturePolyglotJavaTypeScriptAndSwiftTraces(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for rel, body := range map[string]string{
		"service/src/main/java/ru/Engine.java": `package ru;
public class Engine {
    public record Outcome(String status) {}
    public Outcome run() { return new Outcome("OK"); }
}
`,
		"service/src/test/java/ru/EngineTest.java": `package ru;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.Disabled;
import com.tngtech.archunit.junit.ArchTest;
class EngineTest {
    @Test void runsProfile() {}
    @ArchTest static final Object archRule = new Object();
    @Disabled @Test void skippedTest() {}
}
`,
		"packages/ui/card.tsx": `export const ActionCard = () => null;`,
		"packages/ui/card.test.tsx": `import { test } from "vitest";
test("renders card", () => {});
`,
		"macos/Sources/Shell.swift":    `final class Shell { func boot() {} }`,
		"macos/Tests/ShellTests.swift": `final class ShellTests { func testBoot() {} }`,
	} {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })

	manifest := `system: {id: poly, name: Poly}
people: [{id: dev, name: Dev}]
external: [{id: kafka, name: Kafka}]
containers: [{id: app, name: App}]
components:
  - {id: core, name: Core, container: app, code: [service/src/main/java/ru], capabilities: [transform]}
  - {id: ui, name: UI, container: app, code: [packages/ui], capabilities: [transform]}
  - {id: shell, name: Shell, container: app, code: [macos/Sources], capabilities: [transform]}
relations:
  - {from: dev, to: app, label: Uses}
  - {from: core, to: kafka, via: messaging, label: Consumes}
  - {from: shell, to: ui, via: bridge, label: Hosts}
traces:
  - {component: core, file: service/src/main/java/ru/Engine.java, symbol: Engine.run, test: service/src/test/java/ru/EngineTest.java#runsProfile}
  - {component: core, file: service/src/main/java/ru/Engine.java, symbol: Engine.Outcome, test: service/src/test/java/ru/EngineTest.java#archRule}
  - {component: ui, file: packages/ui/card.tsx, symbol: ActionCard, test: packages/ui/card.test.tsx#renders card}
  - {component: shell, file: macos/Sources/Shell.swift, symbol: Shell.boot, test: macos/Tests/ShellTests.swift#testBoot}
`
	var a Architecture
	dec := yaml.NewDecoder(strings.NewReader(manifest))
	dec.KnownFields(true)
	if err := dec.Decode(&a); err != nil {
		t.Fatal(err)
	}
	if err := a.Validate(root, map[string]bool{"transform": true}); err != nil {
		t.Fatalf("polyglot Architecture.Validate failed: %v", err)
	}
	if err := CheckTest(root, "service/src/test/java/ru/EngineTest.java#skippedTest"); err == nil {
		t.Fatal("expected @Disabled Java test to be rejected by CheckTest")
	}
}
