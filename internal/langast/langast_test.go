package langast

import (
	"testing"
)

func TestDetectAndClassifyPaths(t *testing.T) {
	t.Parallel()

	langCases := map[string]Language{
		"internal/desk/http.go":                                               LangGo,
		"web/src/components/ui/markdown.tsx":                                  LangTSX,
		"web/src/api/desk/commands.ts":                                        LangTS,
		"web/src/types/env.d.ts":                                              LangUnknown,
		"scripts/helper.mjs":                                                  LangJS,
		"order-gateway-service/src/main/java/ru/App.java":            LangJava,
		"service/src/main/kotlin/App.kt":                                      LangKotlin,
		"macos/Sources/DeskProcessManager.swift":                              LangSwift,
		"docs/print/check_guides.py":                                          LangPython,
		"crates/engine/src/lib.rs":                                            LangRust,
	}
	for path, want := range langCases {
		if got := DetectByPath(path); got != want {
			t.Errorf("DetectByPath(%q) = %q, want %q", path, got, want)
		}
	}

	for _, testPath := range []string{
		"internal/desk/http_test.go",
		"packages/ui/markdown.test.tsx",
		"service/src/test/java/ru/ProfileCompilerTest.java",
		"service/src/test/java/ru/ArchitectureArchTest.java",
		"service/src/integrationTest/java/ru/KafkaIT.java",
		"service/src/test/kotlin/ProfileSpec.kt",
		"macos/Tests/DeskProcessManagerTests.swift",
		"tools/test_parser.py",
		"crates/engine/tests/smoke.rs",
	} {
		if !IsTestPath(testPath) {
			t.Errorf("IsTestPath(%q) = false, want true", testPath)
		}
	}

	for _, prodPath := range []string{
		"internal/desk/http.go",
		"web/src/components/ui/markdown.tsx",
		"service/src/main/java/ru/ProfileCompiler.java",
		"macos/Sources/DeskProcessManager.swift",
		"tools/parser.py",
		"crates/engine/src/lib.rs",
	} {
		if IsTestPath(prodPath) {
			t.Errorf("IsTestPath(%q) = true, want false", prodPath)
		}
	}

	for _, marker := range []string{
		"go.mod", "web/tsconfig.json", "web/tsconfig.app.json", "web/package.json",
		"pom.xml", "build.gradle", "service/build.gradle.kts", "settings.gradle",
		"pyproject.toml", "Cargo.toml", "Package.swift",
	} {
		if !IsBuildMarker(marker) {
			t.Errorf("IsBuildMarker(%q) = false, want true", marker)
		}
	}
}

func TestHasSymbolPolyglot(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		file     string
		src      string
		wantHit  []string
		wantMiss []string
	}{
		{
			name: "java 21 class record nested method",
			file: "service/src/main/java/ru/ProfileCompiler.java",
			src: `package com.acme.orders;
public class ProfileCompiler {
    public record CompiledRule(String target) {
        public CompiledRule {
            if (target == null) throw new IllegalArgumentException();
        }
    }
    public CompiledRule compile(String yaml) {
        return new CompiledRule(yaml);
    }
    // public void commentedOut() {}
}
`,
			wantHit:  []string{"ProfileCompiler", "ProfileCompiler.compile", "compile", "CompiledRule", "ProfileCompiler.CompiledRule"},
			wantMiss: []string{"commentedOut", "MissingClass"},
		},
		{
			name: "typescript and tsx symbols",
			file: "web/src/components/ui/markdown.tsx",
			src: `export function MarkdownProse() { return null; }
export const MermaidBlock = () => null;
export class Parser {
  parse(input: string) { return input; }
}
// export function Ghost() {}
`,
			wantHit:  []string{"MarkdownProse", "MermaidBlock", "Parser", "Parser.parse"},
			wantMiss: []string{"Ghost", "Unknown"},
		},
		{
			name: "swift struct class and func",
			file: "macos/Sources/DeskProcessManager.swift",
			src: `import Foundation
final class DeskProcessManager {
    func startServer() {}
}
struct LaunchConfig {
    let port: Int
}
`,
			wantHit:  []string{"DeskProcessManager", "DeskProcessManager.startServer", "startServer", "LaunchConfig"},
			wantMiss: []string{"stopServer"},
		},
		{
			name: "kotlin class and fun",
			file: "service/src/main/kotlin/Engine.kt",
			src: `package ru.demo
class Engine {
    fun execute(id: String): Int = id.length
}
`,
			wantHit:  []string{"Engine", "Engine.execute", "execute"},
			wantMiss: []string{"missing"},
		},
		{
			name: "python class and def",
			file: "tools/transform.py",
			src: `class Compiler:
    def compile(self, data):
        return data

def top_level():
    return True
`,
			wantHit:  []string{"Compiler", "Compiler.compile", "top_level"},
			wantMiss: []string{"absent"},
		},
		{
			name: "rust struct and impl fn",
			file: "crates/engine/src/lib.rs",
			src: `pub struct Planner;
impl Planner {
    pub fn build(&self) -> usize { 1 }
}
pub fn free_fn() {}
`,
			wantHit:  []string{"Planner", "Planner::build", "Planner.build", "build", "free_fn"},
			wantMiss: []string{"missing_fn"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, sym := range tc.wantHit {
				ok, err := HasSymbol(tc.file, []byte(tc.src), sym)
				if err != nil {
					t.Fatalf("HasSymbol(%q, %q) error: %v", tc.file, sym, err)
				}
				if !ok {
					t.Errorf("HasSymbol(%q, %q) = false, want true", tc.file, sym)
				}
			}
			for _, sym := range tc.wantMiss {
				ok, err := HasSymbol(tc.file, []byte(tc.src), sym)
				if err != nil {
					t.Fatalf("HasSymbol(%q, %q) error: %v", tc.file, sym, err)
				}
				if ok {
					t.Errorf("HasSymbol(%q, %q) = true, want false", tc.file, sym)
				}
			}
		})
	}
}

func TestHasTestJava(t *testing.T) {
	t.Parallel()

	javaTest := `package com.acme.orders;
import org.junit.jupiter.api.*;
import org.junit.jupiter.params.ParameterizedTest;
import com.tngtech.archunit.junit.ArchTest;

class ProfileCompilerTest {
    @Test
    void compilesSingleRule() {}

    @ParameterizedTest
    void handlesMultipleBureaus(String b) {}

    @ArchTest
    static final ArchRule noCycles = slices().should().beFreeOfCycles();

    @Disabled("broken")
    @Test
    void skippedCase() {}

    void helperNotATest() {}

    @Nested
    class NestedCurrency {
        @Test
        void returnsEmptyWithoutRate() {}
    }

    @Disabled
    @Nested
    class DisabledNested {
        @Test
        void hiddenByClassDisabled() {}
    }
}
`
	for _, want := range []string{
		"compilesSingleRule",
		"ProfileCompilerTest.compilesSingleRule",
		"handlesMultipleBureaus",
		"noCycles",
		"returnsEmptyWithoutRate",
		"NestedCurrency.returnsEmptyWithoutRate",
		"ProfileCompilerTest.NestedCurrency.returnsEmptyWithoutRate",
	} {
		ok, err := HasTest("service/src/test/java/ru/ProfileCompilerTest.java", []byte(javaTest), want)
		if err != nil || !ok {
			t.Errorf("Java HasTest(%q) = (%v, %v), want (true, nil)", want, ok, err)
		}
	}
	for _, reject := range []string{"skippedCase", "helperNotATest", "hiddenByClassDisabled", "missing"} {
		ok, err := HasTest("service/src/test/java/ru/ProfileCompilerTest.java", []byte(javaTest), reject)
		if err != nil {
			t.Fatalf("Java HasTest(%q) unexpected err: %v", reject, err)
		}
		if ok {
			t.Errorf("Java HasTest(%q) = true, want false", reject)
		}
	}
}

func TestHasTestTSSwiftPythonRust(t *testing.T) {
	t.Parallel()

	tsTest := `import { test, it } from "vitest";
// test("commented", () => {});
test.skip("skipped", () => {});
it("renders mermaid", () => {});
test(
  'multiline title',
  () => {}
);
`
	for _, want := range []string{"renders mermaid", "multiline title"} {
		ok, err := HasTest("packages/ui/mermaid.test.tsx", []byte(tsTest), want)
		if err != nil || !ok {
			t.Errorf("TS HasTest(%q) = (%v, %v), want (true, nil)", want, ok, err)
		}
	}
	for _, reject := range []string{"commented", "skipped"} {
		ok, err := HasTest("packages/ui/mermaid.test.tsx", []byte(tsTest), reject)
		if err != nil || ok {
			t.Errorf("TS HasTest(%q) = (%v, %v), want (false, nil)", reject, ok, err)
		}
	}

	swiftTest := `import XCTest
final class DeskProcessManagerTests: XCTestCase {
    func testStartsBundledDesk() {}
    @Test func restartsCleanly() {}
    @Test(.disabled("wip")) func skippedSwift() {}
    func helper() {}
}
`
	for _, want := range []string{"testStartsBundledDesk", "DeskProcessManagerTests.testStartsBundledDesk", "restartsCleanly"} {
		ok, err := HasTest("macos/Tests/DeskProcessManagerTests.swift", []byte(swiftTest), want)
		if err != nil || !ok {
			t.Errorf("Swift HasTest(%q) = (%v, %v), want (true, nil)", want, ok, err)
		}
	}
	for _, reject := range []string{"skippedSwift", "helper"} {
		ok, err := HasTest("macos/Tests/DeskProcessManagerTests.swift", []byte(swiftTest), reject)
		if err != nil || ok {
			t.Errorf("Swift HasTest(%q) = (%v, %v), want (false, nil)", reject, ok, err)
		}
	}

	pyTest := `import pytest
def test_compiles_yaml():
    assert True

@pytest.mark.skip(reason="wip")
def test_skipped_py():
    assert True
`
	if ok, err := HasTest("tools/test_compiler.py", []byte(pyTest), "test_compiles_yaml"); err != nil || !ok {
		t.Errorf("Python active test = (%v, %v), want (true, nil)", ok, err)
	}
	if ok, err := HasTest("tools/test_compiler.py", []byte(pyTest), "test_skipped_py"); err != nil || ok {
		t.Errorf("Python skipped test = (%v, %v), want (false, nil)", ok, err)
	}

	rustTest := `#[test]
fn parses_manifest() {}

#[test]
#[ignore]
fn ignored_case() {}
`
	if ok, err := HasTest("crates/engine/tests/manifest_test.rs", []byte(rustTest), "parses_manifest"); err != nil || !ok {
		t.Errorf("Rust active test = (%v, %v), want (true, nil)", ok, err)
	}
	if ok, err := HasTest("crates/engine/tests/manifest_test.rs", []byte(rustTest), "ignored_case"); err != nil || ok {
		t.Errorf("Rust ignored test = (%v, %v), want (false, nil)", ok, err)
	}
}
