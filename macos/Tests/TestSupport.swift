import Foundation

struct TestFailure: Error, CustomStringConvertible {
    let message: String
    var description: String { message }
}

final class TestHarness {
    private var passed = 0
    private var failed = 0

    func run(_ name: String, _ body: () throws -> Void) {
        do {
            try body()
            passed += 1
            print("PASS \(name)")
        } catch {
            failed += 1
            fputs("FAIL \(name): \(error)\n", stderr)
        }
    }

    @MainActor
    func runMain(_ name: String, _ body: @MainActor () throws -> Void) {
        do {
            try body()
            passed += 1
            print("PASS \(name)")
        } catch {
            failed += 1
            fputs("FAIL \(name): \(error)\n", stderr)
        }
    }

    func finish() -> Int32 {
        print("Summary: \(passed) passed, \(failed) failed")
        return failed == 0 ? 0 : 1
    }
}

func XCTAssertTrue(
    _ condition: Bool,
    _ message: String = "expected true",
    file: StaticString = #fileID,
    line: UInt = #line
) throws {
    if !condition {
        throw TestFailure(message: "\(file):\(line): \(message)")
    }
}

func XCTAssertFalse(
    _ condition: Bool,
    _ message: String = "expected false",
    file: StaticString = #fileID,
    line: UInt = #line
) throws {
    if condition {
        throw TestFailure(message: "\(file):\(line): \(message)")
    }
}

func XCTAssertEqual<T: Equatable>(
    _ actual: T,
    _ expected: T,
    _ label: String = "",
    file: StaticString = #fileID,
    line: UInt = #line
) throws {
    if actual != expected {
        let prefix = label.isEmpty ? "" : "\(label): "
        throw TestFailure(message: "\(file):\(line): \(prefix)expected \(expected), got \(actual)")
    }
}

func XCTAssertNil<T>(
    _ value: T?,
    _ message: String = "expected nil",
    file: StaticString = #fileID,
    line: UInt = #line
) throws {
    if let value {
        throw TestFailure(message: "\(file):\(line): \(message) (got \(value))")
    }
}

func XCTUnwrap<T>(
    _ value: T?,
    _ message: String = "expected non-nil value",
    file: StaticString = #fileID,
    line: UInt = #line
) throws -> T {
    guard let value else {
        throw TestFailure(message: "\(file):\(line): \(message)")
    }
    return value
}

func makeIsolatedDefaults(prefix: String = "com.vernier.tests") -> (UserDefaults, String) {
    let suite = "\(prefix).\(UUID().uuidString)"
    let defaults = UserDefaults(suiteName: suite)!
    defaults.removePersistentDomain(forName: suite)
    return (defaults, suite)
}

func withTempDir(prefix: String = "vrn-macos-tests", _ body: (URL) throws -> Void) throws {
    let fm = FileManager.default
    let root = fm.temporaryDirectory.appendingPathComponent(
        "\(prefix)-\(UUID().uuidString)",
        isDirectory: true
    )
    try fm.createDirectory(at: root, withIntermediateDirectories: true)
    defer { try? fm.removeItem(at: root) }
    try body(root)
}
