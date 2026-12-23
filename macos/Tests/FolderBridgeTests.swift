import Foundation
import JavaScriptCore
@testable import VernierShell

@main
struct FolderBridgeTests {
    static func main() {
        let harness = TestHarness()
        harness.run("accepts directories and resolves symlinks", testCanonicalFolder)
        harness.run("rejects missing paths, files and nonlocal URLs", testInvalidFolder)
        harness.run("round-trips special characters in picker and drop events", testEventScript)
        exit(harness.finish())
    }

    private static func testCanonicalFolder() throws {
        try withTempDir { root in
            let directory = root.appendingPathComponent("Target", isDirectory: true)
            let link = root.appendingPathComponent("Alias", isDirectory: true)
            try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: false)
            try FileManager.default.createSymbolicLink(at: link, withDestinationURL: directory)

            let direct = try XCTUnwrap(VernierFolderBridge.Folder(directory))
            let resolved = try XCTUnwrap(VernierFolderBridge.Folder(link))
            try XCTAssertTrue(direct.path.hasSuffix("/\(root.lastPathComponent)/Target"))
            try XCTAssertEqual(resolved.path, direct.path)
            try XCTAssertEqual(resolved.name, "Target")
        }
    }

    private static func testInvalidFolder() throws {
        try withTempDir { root in
            let file = root.appendingPathComponent("file.txt")
            let missing = root.appendingPathComponent("missing", isDirectory: true)
            let brokenLink = root.appendingPathComponent("broken-link")
            try Data().write(to: file)
            try FileManager.default.createSymbolicLink(at: brokenLink, withDestinationURL: missing)

            try XCTAssertNil(VernierFolderBridge.Folder(file))
            try XCTAssertNil(VernierFolderBridge.Folder(missing))
            try XCTAssertNil(VernierFolderBridge.Folder(brokenLink))
            let webURL = try XCTUnwrap(URL(string: "https://example.test/"))
            try XCTAssertNil(VernierFolderBridge.Folder(webURL))
            var remote = try XCTUnwrap(URLComponents(url: root, resolvingAgainstBaseURL: false))
            remote.host = "example.test"
            try XCTAssertNil(VernierFolderBridge.Folder(try XCTUnwrap(remote.url)))
        }
    }

    private static func testEventScript() throws {
        try withTempDir { root in
            let name = "Папка \"quote\" ' ` \\ \n\t\u{2028}\u{2029} \"); window.injected = true; (\""
            let directory = root.appendingPathComponent(name, isDirectory: true)
            try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: false)
            let folder = try XCTUnwrap(VernierFolderBridge.Folder(directory))
            let context = try XCTUnwrap(JSContext())
            context.evaluateScript("""
                function CustomEvent(type, options) { this.type = type; this.detail = options.detail; }
                var window = { count: 0, dispatchEvent(event) { this.count++; return event; } };
                """)

            for source: VernierFolderBridge.Source in [.picker, .drop] {
                let script = try XCTUnwrap(folder.eventScript(source: source))
                try XCTAssertFalse(script.contains("\u{2028}"))
                try XCTAssertFalse(script.contains("\u{2029}"))
                let event = context.evaluateScript(script)
                try XCTAssertNil(context.exception)
                try XCTAssertEqual(event?.forProperty("type").toString(), "vernier:folder-drop")
                let detail = event?.forProperty("detail")
                try XCTAssertEqual(detail?.forProperty("path").toString(), folder.path)
                try XCTAssertEqual(detail?.forProperty("name").toString(), name)
                try XCTAssertEqual(detail?.forProperty("source").toString(), source.rawValue)
            }
            try XCTAssertEqual(context.evaluateScript("window.count")?.toInt32(), 2)
            try XCTAssertTrue(context.evaluateScript("typeof window.injected === 'undefined'")?.toBool() == true)
        }
    }
}
