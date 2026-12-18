package gitcheck

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestClassifyTestFile_JavaAndSwift(t *testing.T) {
	cases := []struct {
		path string
		want testLang
	}{
		{"service/OrderTest.java", langJava},
		{"service/OrderTests.java", langJava},
		{"service/OrderIT.java", langJava},
		{"service/LayersArchTest.java", langJava},
		{"src/test/java/com/acme/HelperSpec.java", langJava},
		{"src/integrationTest/java/com/acme/FlowCheck.java", langJava},
		{"src/main/java/com/acme/OrderService.java", langNone},
		{"macos/Tests/DeskAppTests.swift", langSwift},
		{"macos/DeskAppTest.swift", langSwift},
		{"macos/Sources/VernierApp.swift", langNone},
	}
	for _, tc := range cases {
		if got := classifyTestFile(tc.path); got != tc.want {
			t.Errorf("classifyTestFile(%q) = %v, want %v", tc.path, got, tc.want)
		}
	}
}

func TestAnalyzeTestPair_JavaJUnit5AndNested(t *testing.T) {
	before := []byte(`package com.acme;
import org.junit.jupiter.api.*;

class OrderServiceTest {
    @Test void deletedTest() { assertEquals(1, 1); }
    @RepeatedTest(3) void deletedRepeated() { assertTrue(true); }
    @Test void skippedByDisabled() { assertEquals(2, 2); }
    @Test void skippedByEnabledIf() { assertEquals(3, 3); }
    @Test void skippedByAssumption() { assertNotNull("ok"); }
    @Test void cleanRenameOriginal() {
        // old comment
        assertEquals(42, compute());
    }
    @Nested class NestedCases {
        @Test void nestedDeleted() { assertTrue(true); }
        @Test void nestedDisabledByClass() { assertEquals("x", "x"); }
    }
}
`)
	after := []byte(`package com.acme;
import org.junit.jupiter.api.*;

class OrderServiceTest {
    @Disabled("flaky") @Test void skippedByDisabled() { assertEquals(2, 2); }
    @EnabledIf("false") @Test void skippedByEnabledIf() { assertEquals(3, 3); }
    @Test void skippedByAssumption() {
        Assumptions.assumeTrue(false);
        assertNotNull("ok");
    }
    @Test void cleanRenameUpdated() {
        // new comment
        assertEquals(42, compute());
    }
    @Nested @Disabled("temporary") class NestedCases {
        @Test void nestedDisabledByClass() { assertEquals("x", "x"); }
    }
}
`)

	findings, err := AnalyzeTestPair("src/test/java/com/acme/OrderServiceTest.java", before, after)
	if err != nil {
		t.Fatalf("AnalyzeTestPair(java junit5): %v", err)
	}
	got := map[string]bool{}
	for _, f := range findings {
		got[f.Function+":"+string(f.Kind)] = true
	}
	for _, key := range []string{
		"OrderServiceTest.deletedTest:test_deleted",
		"OrderServiceTest.deletedRepeated:test_deleted",
		"OrderServiceTest.skippedByDisabled:test_skipped",
		"OrderServiceTest.skippedByEnabledIf:test_skipped",
		"OrderServiceTest.skippedByAssumption:test_skipped",
		"OrderServiceTest.NestedCases.nestedDeleted:test_deleted",
		"OrderServiceTest.NestedCases.nestedDisabledByClass:test_skipped",
	} {
		if !got[key] {
			t.Errorf("missing expected Java JUnit5 finding %q in %+v", key, findings)
		}
	}
	if got["OrderServiceTest.cleanRenameOriginal:test_deleted"] {
		t.Errorf("clean rename was falsely flagged as deleted: %+v", findings)
	}
}

func TestAnalyzeTestPair_JavaAssertJMockitoMockMvcAndParameterized(t *testing.T) {
	before := []byte(`package com.acme;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.CsvSource;
import org.junit.jupiter.params.provider.ValueSource;

class OrderApiTest {
    @Test void assertJWeakened() {
        assertThat(list).isNotNull().hasSize(3).contains("a");
    }
    @Test void mockitoAndMockMvcWeakened() throws Exception {
        mockMvc.perform(get("/api/orders")).andExpect(status().isOk()).andExpect(jsonPath("$.id").value(1));
        verify(repo).save(any());
        verifyNoMoreInteractions(repo);
    }
    @ParameterizedTest @ValueSource(strings = {"a", "b", "c", "d"})
    void valueSourceShrunk(String s) { assertNotNull(s); }
    @ParameterizedTest @CsvSource({"1,2", "3,4", "5,6", "7,8"})
    void csvSourceShrunk(int a, int b) { assertTrue(a < b); }
}
`)
	after := []byte(`package com.acme;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.CsvSource;
import org.junit.jupiter.params.provider.ValueSource;

class OrderApiTest {
    @Test void assertJWeakened() { assertThat(list).isNotNull(); }
    @Test void mockitoAndMockMvcWeakened() throws Exception {
        mockMvc.perform(get("/api/orders")).andExpect(status().isOk());
        verify(repo).save(any());
    }
    @ParameterizedTest @ValueSource(strings = {"a"})
    void valueSourceShrunk(String s) { assertNotNull(s); }
    @ParameterizedTest @CsvSource({"1,2", "3,4"})
    void csvSourceShrunk(int a, int b) { assertTrue(a < b); }
}
`)

	findings, err := AnalyzeTestPair("src/test/java/com/acme/OrderApiTest.java", before, after)
	if err != nil {
		t.Fatalf("AnalyzeTestPair(java assertj/mockito): %v", err)
	}
	got := map[string]bool{}
	for _, f := range findings {
		got[f.Function+":"+string(f.Kind)] = true
	}
	for _, key := range []string{
		"OrderApiTest.assertJWeakened:assertions_reduced",
		"OrderApiTest.mockitoAndMockMvcWeakened:assertions_reduced",
		"OrderApiTest.valueSourceShrunk:assertions_reduced",
		"OrderApiTest.csvSourceShrunk:assertions_reduced",
	} {
		if !got[key] {
			t.Errorf("missing expected Java assertion finding %q in %+v", key, findings)
		}
	}
}

func TestAnalyzeTestPair_JavaArchUnit(t *testing.T) {
	before := []byte(`package com.acme.arch;
import com.tngtech.archunit.junit.ArchTest;
import com.tngtech.archunit.lang.ArchRule;

class ArchitectureArchTest {
    @ArchTest
    static final ArchRule deleted_rule =
        noClasses().that().resideInAPackage("..domain..")
            .should().dependOnClassesThat().resideInAPackage("..web..");

    @ArchTest
    static final ArchRule disabled_rule =
        slices().matching("com.acme.(*)..").should().beFreeOfCycles();

    @ArchTest
    void checkMethodRule(JavaClasses classes) {
        ruleA.check(classes);
        ruleB.check(classes);
    }
}
`)
	after := []byte(`package com.acme.arch;
import com.tngtech.archunit.junit.ArchTest;
import com.tngtech.archunit.lang.ArchRule;

class ArchitectureArchTest {
    @Ignore("later")
    @ArchTest
    static final ArchRule disabled_rule =
        slices().matching("com.acme.(*)..").should().beFreeOfCycles();

    @ArchTest
    void checkMethodRule(JavaClasses classes) {
        ruleA.check(classes);
    }
}
`)

	findings, err := AnalyzeTestPair("src/test/java/com/acme/arch/ArchitectureArchTest.java", before, after)
	if err != nil {
		t.Fatalf("AnalyzeTestPair(archunit): %v", err)
	}
	got := map[string]bool{}
	for _, f := range findings {
		got[f.Function+":"+string(f.Kind)] = true
	}
	for _, key := range []string{
		"ArchitectureArchTest.deleted_rule:test_deleted",
		"ArchitectureArchTest.disabled_rule:test_skipped",
		"ArchitectureArchTest.checkMethodRule:assertions_reduced",
	} {
		if !got[key] {
			t.Errorf("missing expected ArchUnit finding %q in %+v", key, findings)
		}
	}
}

func TestAnalyzeTestPair_SwiftXCTestAndSwiftTesting(t *testing.T) {
	before := []byte(`import Testing
import XCTest

final class DeskBridgeTests: XCTestCase {
    func testDeletedCase() {
        XCTAssertTrue(true)
    }

    func testSkippedWithXCTSkip() throws {
        XCTAssertEqual(1, 1)
    }

    func testWeakenedAssertions() {
        XCTAssertEqual(1, 1)
        XCTAssertNotNil("ok")
        XCTAssertTrue(true)
        XCTAssertFalse(false)
    }

    func testCleanRenameOld() {
        // old comment
        XCTAssertEqual(2 + 2, 4)
    }
}

@Suite
struct SwiftTestingSuite {
    @Test
    func deletedSwiftTesting() {
        #expect(1 == 1)
    }

    @Test
    func disabledAttrCase() {
        #expect(true)
    }

    @Test
    func weakenedExpectAndRequire() throws {
        #expect(1 == 1)
        try #require("a" == "a")
    }
}
`)
	after := []byte(`import Testing
import XCTest

final class DeskBridgeTests: XCTestCase {
    func testSkippedWithXCTSkip() throws {
        throw XCTSkip("not on CI")
        XCTAssertEqual(1, 1)
    }

    func testWeakenedAssertions() {
        XCTAssertEqual(1, 1)
    }

    func testCleanRenameNew() {
        // updated comment
        XCTAssertEqual(2 + 2, 4)
    }
}

@Suite(.disabled("suite off"))
struct SwiftTestingSuite {
    @Test(.disabled("wip"))
    func disabledAttrCase() {
        #expect(true)
    }

    @Test
    func weakenedExpectAndRequire() throws {
        #expect(1 == 1)
    }
}
`)

	findings, err := AnalyzeTestPair("macos/Tests/DeskBridgeTests.swift", before, after)
	if err != nil {
		t.Fatalf("AnalyzeTestPair(swift): %v", err)
	}
	got := map[string]bool{}
	for _, f := range findings {
		got[f.Function+":"+string(f.Kind)] = true
	}
	for _, key := range []string{
		"DeskBridgeTests.testDeletedCase:test_deleted",
		"DeskBridgeTests.testSkippedWithXCTSkip:test_skipped",
		"DeskBridgeTests.testWeakenedAssertions:assertions_reduced",
		"SwiftTestingSuite.deletedSwiftTesting:test_deleted",
		"SwiftTestingSuite.disabledAttrCase:test_skipped",
		"SwiftTestingSuite.weakenedExpectAndRequire:test_skipped",
		"SwiftTestingSuite.weakenedExpectAndRequire:assertions_reduced",
	} {
		if !got[key] {
			t.Errorf("missing expected Swift finding %q in %+v", key, findings)
		}
	}
	if got["DeskBridgeTests.testCleanRenameOld:test_deleted"] {
		t.Errorf("Swift clean rename was falsely flagged: %+v", findings)
	}
}

func TestAnalyzeTestPair_JavaSwiftCommentsStringsSyntaxAndRace(t *testing.T) {
	javaBefore := []byte(`class CommentsTest {
    @Test
    void checksDocs() {
        // assertEquals(1, 2); Assumptions.assumeTrue(false);
        String s = "assertThat(x).isEqualTo(1); Assumptions.assumeTrue(false);";
        assertNotNull(s);
    }
}
`)
	javaAfter := []byte(`class CommentsTest {
    @Test
    void checksDocs() {
        String s = "plain";
        assertNotNull(s);
    }
}
`)
	if findings, err := AnalyzeTestPair("CommentsTest.java", javaBefore, javaAfter); err != nil || len(findings) != 0 {
		t.Fatalf("Java comments/strings produced unexpected result: findings=%+v err=%v", findings, err)
	}

	swiftBefore := []byte(`final class DocTests: XCTestCase {
    func testDocs() {
        // XCTAssertEqual(1, 2) XCTSkip("fake") #expect(false)
        let msg = "XCTAssertTrue(false) XCTSkip(\"fake\") #require(false)"
        XCTAssertFalse(msg.isEmpty)
    }
}
`)
	swiftAfter := []byte(`final class DocTests: XCTestCase {
    func testDocs() {
        let msg = "XCTSkip(\"still string\")"
        XCTAssertFalse(msg.isEmpty)
    }
}
`)
	if findings, err := AnalyzeTestPair("DocTests.swift", swiftBefore, swiftAfter); err != nil || len(findings) != 0 {
		t.Fatalf("Swift comments/strings produced unexpected result: findings=%+v err=%v", findings, err)
	}

	if _, err := AnalyzeTestPair("BrokenTest.java", nil, []byte("class BrokenTest { @Test void f( { }")); err == nil {
		t.Error("expected fail-closed syntax error for BrokenTest.java")
	}
	if _, err := AnalyzeTestPair("BrokenTests.swift", nil, []byte("class BrokenTests { func testBad( { }")); err == nil {
		t.Error("expected fail-closed syntax error for BrokenTests.swift")
	}

	var wg sync.WaitGroup
	for range 6 {
		wg.Add(2)
		go func() {
			defer wg.Done()
			if _, err := AnalyzeTestPair("CommentsTest.java", javaBefore, javaBefore); err != nil {
				t.Errorf("java race: %v", err)
			}
		}()
		go func() {
			defer wg.Done()
			if _, err := AnalyzeTestPair("DocTests.swift", swiftBefore, swiftBefore); err != nil {
				t.Errorf("swift race: %v", err)
			}
		}()
	}
	wg.Wait()
}

func TestRepositoryCheckTestWeakening_JavaAndSwift(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{
			"-C", dir, "-c", "user.name=test", "-c", "user.email=test@example.invalid",
			"-c", "core.hooksPath=/dev/null", "-c", "commit.gpgSign=false",
		}, args...)...)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	write := func(rel, body string) {
		t.Helper()
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	git("init", "-b", "main", "--template=")
	write("src/test/java/com/acme/OrderTest.java", "class OrderTest {\n  @Test void ok() { assertEquals(1, 1); assertTrue(true); }\n}\n")
	write("macos/Tests/AppTests.swift", "final class AppTests: XCTestCase {\n  func testOk() { XCTAssertEqual(1, 1); XCTAssertTrue(true) }\n}\n")
	git("add", "--", "src/test/java/com/acme/OrderTest.java", "macos/Tests/AppTests.swift")
	git("commit", "-m", "init java and swift tests")
	baseSHA := git("rev-parse", "HEAD")

	write("src/test/java/com/acme/OrderTest.java", "class OrderTest {\n  @Disabled @Test void ok() { assertEquals(1, 1); }\n}\n")
	write("macos/Tests/AppTests.swift", "final class AppTests: XCTestCase {\n  func testOk() throws { throw XCTSkip(\"skip\"); XCTAssertEqual(1, 1) }\n}\n")
	git("add", "--", "src/test/java/com/acme/OrderTest.java", "macos/Tests/AppTests.swift")
	git("commit", "-m", "weaken java and swift tests")
	weakSHA := git("rev-parse", "HEAD")

	repo, err := Open(t.Context(), dir, "main")
	if err != nil {
		t.Fatal(err)
	}
	rep, err := repo.CheckTestWeakening(t.Context(), baseSHA, weakSHA)
	if err != nil {
		t.Fatalf("CheckTestWeakening: %v", err)
	}
	if rep.Passed || len(rep.FilesChecked) != 2 || len(rep.Findings) != 4 {
		t.Fatalf("unexpected commit report: %+v", rep)
	}

	write("src/test/java/com/acme/ExtraArchTest.java", "class ExtraArchTest {\n  @Disabled @ArchTest static final ArchRule r = classes().should().bePublic();\n}\n")
	wtRep, err := repo.CheckWorktreeTestWeakening(t.Context(), baseSHA, repo.Path)
	if err != nil {
		t.Fatalf("CheckWorktreeTestWeakening: %v", err)
	}
	if wtRep.Passed || len(wtRep.FilesChecked) != 3 || len(wtRep.Findings) != 5 {
		t.Fatalf("unexpected worktree report: %+v", wtRep)
	}
}
